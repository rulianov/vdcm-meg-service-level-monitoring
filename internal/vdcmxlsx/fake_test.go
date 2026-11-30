package vdcmxlsx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// memStore is an in-memory registry.BatchStore whose batches are atomic.
type memStore struct {
	mu     sync.Mutex
	seq    int
	vdcms  map[string]*registry.VDCM
	creds  map[string]map[string]registry.StoredCred
	groups []registry.HAGroup
	// failAt makes ApplyBatch fail at that operation index (-1: never).
	failAt  int
	batches int
	// pending are the HA membership changes of the operations of one call; they are applied together at its end,
	// the way PGStore does (correlation.ApplyMembershipTx).
	pending []correlation.MembershipChange
}

// applyHA judges and applies the pending membership changes together; on an error nothing is applied.
func (m *memStore) applyHA() error {
	changes := m.pending
	m.pending = nil
	if len(changes) == 0 {
		return nil
	}
	vs := make([]registry.VDCM, 0, len(m.vdcms))
	for _, v := range m.vdcms {
		vs = append(vs, *v)
	}
	res, err := correlation.ResolveMembership(registry.HAStateFrom(m.groups, vs), changes)
	if err != nil {
		return err
	}
	for id, a := range res.After {
		v := m.vdcms[id]
		v.HARole, v.HAGroupID = a.Role, nil
		if a.Group != "" {
			g := a.Group
			v.HAGroupID = &g
		}
	}
	return nil
}

func newMem() *memStore {
	return &memStore{vdcms: map[string]*registry.VDCM{}, creds: map[string]map[string]registry.StoredCred{}, failAt: -1,
		groups: []registry.HAGroup{{ID: "g-1", Name: "Pair A"}}}
}

func (m *memStore) create(v *registry.VDCM, read registry.CredInput, priv *registry.CredInput) error {
	for _, x := range m.vdcms {
		if x.MgmtHost == v.MgmtHost && x.RESTPort == v.RESTPort {
			return registry.ErrConflict
		}
	}
	m.seq++
	v.ID = fmt.Sprintf("v%d", m.seq)
	v.CreatedAt = time.Unix(1_700_000_000, 0)
	c := *v
	if c.Product == "" {
		c.Product = registry.ProductVDCM
	}
	if ch, ok := registry.CreateMembership(&c); ok {
		m.pending = append(m.pending, ch)
	}
	c.HAGroupID, c.HARole = nil, "standalone" // placed by applyHA
	c.Health, c.RESTState = "UNKNOWN", "unknown"
	c.ReadUser, c.HasReadPass = read.Username, true
	m.creds[v.ID] = map[string]registry.StoredCred{"read": {Username: read.Username, SecretEnc: read.SecretEnc}}
	if priv != nil {
		c.PrivUser, c.HasPrivPass = priv.Username, true
		m.creds[v.ID]["privileged"] = registry.StoredCred{Username: priv.Username, SecretEnc: priv.SecretEnc}
	}
	m.vdcms[v.ID] = &c
	return nil
}

func (m *memStore) Create(_ context.Context, v *registry.VDCM, read registry.CredInput, priv *registry.CredInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.create(v, read, priv); err != nil {
		m.pending = nil
		return err
	}
	if err := m.applyHA(); err != nil {
		delete(m.vdcms, v.ID)
		return err
	}
	return nil
}

func (m *memStore) Get(_ context.Context, id string) (*registry.VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.vdcms[id]; ok {
		c := *v
		return &c, nil
	}
	return nil, registry.ErrNotFound
}

func (m *memStore) List(_ context.Context, f registry.Filter) ([]registry.VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []registry.VDCM{}
	for i := 1; i <= m.seq; i++ {
		id := fmt.Sprintf("v%d", i)
		if v, ok := m.vdcms[id]; ok {
			if f.Product != "" && v.Product != f.Product {
				continue
			}
			if len(f.Tags) > 0 && !slices.ContainsFunc(v.Tags, func(t string) bool {
				return slices.ContainsFunc(f.Tags, func(w string) bool { return devicetag.Key(t) == devicetag.Key(w) })
			}) {
				continue
			}
			out = append(out, *v)
		}
	}
	return out, nil
}

func (m *memStore) update(id string, p registry.Patch) error {
	v, ok := m.vdcms[id]
	if !ok {
		return registry.ErrNotFound
	}
	if p.Name != nil {
		v.Name = *p.Name
	}
	if p.MgmtHost != nil {
		v.MgmtHost = *p.MgmtHost
	}
	if p.RESTPort != nil {
		v.RESTPort = *p.RESTPort
	}
	if p.MetricsSvcPort != nil {
		v.MetricsSvcPort = *p.MetricsSvcPort
	}
	if p.MetricsHostPort != nil {
		v.MetricsHostPort = *p.MetricsHostPort
	}
	if p.TLSMode != nil {
		v.TLSMode = *p.TLSMode
	}
	if p.TLSFingerprint != nil {
		v.TLSFingerprint = *p.TLSFingerprint
	}
	if ch, ok := registry.PatchMembership(id, p); ok {
		m.pending = append(m.pending, ch)
	}
	if p.Tags != nil {
		v.Tags = *p.Tags
	}
	if p.Enabled != nil {
		v.Enabled = *p.Enabled
	}
	if p.Product != nil {
		v.Product = *p.Product
	}
	upsert := func(kind string, c *registry.CredPatch) {
		if c == nil {
			return
		}
		cur := m.creds[id][kind]
		if c.Username != nil {
			cur.Username = *c.Username
		}
		if c.SecretEnc != nil {
			cur.SecretEnc = *c.SecretEnc
		}
		m.creds[id][kind] = cur
		if kind == "read" {
			v.ReadUser, v.HasReadPass = cur.Username, true
		} else {
			v.PrivUser, v.HasPrivPass = cur.Username, true
		}
	}
	upsert("read", p.Read)
	upsert("privileged", p.Priv)
	if p.RemovePriv {
		delete(m.creds[id], "privileged")
		v.PrivUser, v.HasPrivPass = "", false
	}
	return nil
}

func (m *memStore) Update(_ context.Context, id string, p registry.Patch) (*registry.VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.update(id, p); err != nil {
		m.pending = nil
		return nil, err
	}
	if err := m.applyHA(); err != nil {
		return nil, err
	}
	c := *m.vdcms[id]
	return &c, nil
}

func (m *memStore) SoftDelete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.vdcms, id)
	return nil
}

func (m *memStore) Credential(_ context.Context, id, kind string) (*registry.StoredCred, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.creds[id][kind]; ok {
		return &c, nil
	}
	return nil, registry.ErrNotFound
}

func (m *memStore) HAState(context.Context) (correlation.HAState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	vs := make([]registry.VDCM, 0, len(m.vdcms))
	for _, v := range m.vdcms {
		vs = append(vs, *v)
	}
	return registry.HAStateFrom(m.groups, vs), nil
}

func (m *memStore) HAGroupExists(_ context.Context, id string) (bool, error) {
	for _, g := range m.groups {
		if g.ID == id {
			return true, nil
		}
	}
	return false, nil
}

func (m *memStore) HAGroups(context.Context) ([]registry.HAGroup, error) { return m.groups, nil }

func (m *memStore) ApplyBatch(_ context.Context, ops []registry.BatchOp) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batches++
	// Snapshot for the rollback.
	saved := map[string]registry.VDCM{}
	savedCreds := map[string]map[string]registry.StoredCred{}
	for id, v := range m.vdcms {
		saved[id] = *v
		savedCreds[id] = map[string]registry.StoredCred{}
		for k, c := range m.creds[id] {
			savedCreds[id][k] = c
		}
	}
	seq := m.seq
	for i, op := range ops {
		var err error
		switch {
		case m.failAt == i:
			err = fmt.Errorf("injected failure")
		case op.Create != nil:
			err = m.create(op.Create.V, op.Create.Read, op.Create.Priv)
		case op.Update != nil:
			err = m.update(op.Update.ID, op.Update.Patch)
		}
		if err != nil {
			m.pending = nil
			m.vdcms, m.creds, m.seq = map[string]*registry.VDCM{}, map[string]map[string]registry.StoredCred{}, seq
			for id, v := range saved {
				c := v
				m.vdcms[id] = &c
				m.creds[id] = savedCreds[id]
			}
			return &registry.BatchError{Index: i, Err: err}
		}
	}
	if err := m.applyHA(); err != nil {
		m.vdcms, m.creds, m.seq = map[string]*registry.VDCM{}, map[string]map[string]registry.StoredCred{}, seq
		for id, v := range saved {
			c := v
			m.vdcms[id] = &c
			m.creds[id] = savedCreds[id]
		}
		return &registry.BatchError{Index: 0, Err: err}
	}
	return nil
}

// fakeAuth lets a test pick the caller's role with the X-Test-Role header.
type fakeAuth struct {
	mu     sync.Mutex
	audits []string
}

func (f *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tester", Role: role})))
	})
}

func (f *fakeAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, before, after any) {
	b, _ := json.Marshal([]any{before, after})
	f.mu.Lock()
	f.audits = append(f.audits, action+" "+target+" "+string(b))
	f.mu.Unlock()
}

type rig struct {
	t       *testing.T
	store   *memStore
	auth    *fakeAuth
	keys    *crypto.Keyring
	mux     *http.ServeMux
	h       *Handlers
	changes int
	pinMu   sync.Mutex
	pinned  []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, store: newMem(), auth: &fakeAuth{}, keys: keys, mux: http.NewServeMux()}
	reg := &registry.Handlers{Store: r.store, Keys: keys, Auth: r.auth,
		Fingerprint: func(_ context.Context, host string, _ int) (string, error) {
			r.pinMu.Lock()
			r.pinned = append(r.pinned, host)
			r.pinMu.Unlock()
			if host == "10.0.0.66" {
				return "", fmt.Errorf("connection refused")
			}
			return strings.Repeat("ab", 32), nil
		},
		OnChange: func() { r.changes++ }}
	r.h = &Handlers{Reg: reg, Auth: r.auth, Now: func() time.Time { return time.Date(2026, 11, 6, 10, 30, 0, 0, time.UTC) }}
	r.h.Register(r.mux)
	return r
}

func (r *rig) do(role, method, path string, body []byte, contentType string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

// seed registers a device directly in the store.
func (r *rig) seed(name, host string, port int, user, pass string) *registry.VDCM {
	r.t.Helper()
	enc, err := r.keys.Encrypt(crypto.Secret(pass))
	if err != nil {
		r.t.Fatal(err)
	}
	v := &registry.VDCM{Name: name, MgmtHost: host, RESTPort: port, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: registry.TLSPinned, TLSFingerprint: strings.Repeat("cd", 32), HARole: "standalone", Tags: []string{"lab"}, Enabled: true,
		DeviceName: "dev-" + name, SWVersion: "4.2"}
	if err := r.store.Create(context.Background(), v, registry.CredInput{Username: user, SecretEnc: enc}, nil); err != nil {
		r.t.Fatal(err)
	}
	return v
}
