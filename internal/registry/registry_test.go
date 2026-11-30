package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/platform/crypto"
)

// ---- fakes ------------------------------------------------------------------

type memStore struct {
	mu     sync.Mutex
	seq    int
	vdcms  map[string]*VDCM
	creds  map[string]map[string]StoredCred
	groups map[string]bool
}

func newMem() *memStore {
	return &memStore{vdcms: map[string]*VDCM{}, creds: map[string]map[string]StoredCred{}, groups: map[string]bool{"g1": true}}
}

func (m *memStore) Create(_ context.Context, v *VDCM, read CredInput, priv *CredInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.vdcms {
		if x.MgmtHost == v.MgmtHost && x.RESTPort == v.RESTPort {
			return ErrConflict
		}
	}
	m.seq++
	v.ID = fmt.Sprintf("v%d", m.seq)
	v.CreatedAt = time.Unix(1_700_000_000, 0)
	c := *v
	intent, hasIntent := createMembership(&c)
	c.HAGroupID, c.HARole = nil, "standalone" // placed below
	c.Health, c.RESTState = "UNKNOWN", "unknown"
	c.ReadUser, c.HasReadPass = read.Username, true
	m.creds[v.ID] = map[string]StoredCred{"read": {read.Username, read.SecretEnc}}
	if priv != nil {
		c.PrivUser, c.HasPrivPass = priv.Username, true
		m.creds[v.ID]["privileged"] = StoredCred{priv.Username, priv.SecretEnc}
	}
	m.vdcms[v.ID] = &c
	if hasIntent {
		if err := m.applyHA(intent); err != nil {
			delete(m.vdcms, v.ID)
			return err
		}
	}
	return nil
}

func (m *memStore) Get(_ context.Context, id string) (*VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.vdcms[id]; ok {
		c := *v
		return &c, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) List(context.Context, Filter) ([]VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []VDCM{}
	for _, v := range m.vdcms {
		out = append(out, *v)
	}
	return out, nil
}

func (m *memStore) Update(_ context.Context, id string, p Patch) (*VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vdcms[id]
	if !ok {
		return nil, ErrNotFound
	}
	if ch, ok := p.membership(id); ok {
		if err := m.applyHA(ch); err != nil {
			return nil, err
		}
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
	if p.Enabled != nil {
		v.Enabled = *p.Enabled
	}
	if p.TLSMode != nil {
		v.TLSMode = *p.TLSMode
	}
	if p.TLSFingerprint != nil {
		v.TLSFingerprint = *p.TLSFingerprint
	}
	if p.Read != nil {
		c := m.creds[id]["read"]
		if p.Read.Username != nil {
			c.Username, v.ReadUser = *p.Read.Username, *p.Read.Username
		}
		if p.Read.SecretEnc != nil {
			c.SecretEnc = *p.Read.SecretEnc
		}
		m.creds[id]["read"] = c
	}
	if p.Priv != nil {
		c := m.creds[id]["privileged"]
		if p.Priv.Username != nil {
			c.Username, v.PrivUser = *p.Priv.Username, *p.Priv.Username
		}
		if p.Priv.SecretEnc != nil {
			c.SecretEnc = *p.Priv.SecretEnc
		}
		m.creds[id]["privileged"] = c
		v.HasPrivPass = true
	}
	if p.RemovePriv {
		delete(m.creds[id], "privileged")
		v.PrivUser, v.HasPrivPass = "", false
	}
	c := *v
	return &c, nil
}

func (m *memStore) SoftDelete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.vdcms[id]; !ok {
		return ErrNotFound
	}
	delete(m.vdcms, id)
	return nil
}

func (m *memStore) Credential(_ context.Context, id, kind string) (*StoredCred, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.creds[id][kind]; ok {
		return &c, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) HAGroupExists(_ context.Context, id string) (bool, error) {
	return m.groups[id], nil
}

// haState is the membership state of the fake: the groups of m.groups (all pairs, named by their id) and the devices.
func (m *memStore) haState() correlation.HAState {
	var gs []HAGroup
	for id, ok := range m.groups {
		if ok {
			gs = append(gs, HAGroup{ID: id, Name: id, Type: correlation.HAPair})
		}
	}
	vs := make([]VDCM, 0, len(m.vdcms))
	for _, v := range m.vdcms {
		vs = append(vs, *v)
	}
	return HAStateFrom(gs, vs)
}

func (m *memStore) HAState(context.Context) (correlation.HAState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.haState(), nil
}

// applyHA places a device the way PGStore does (the one membership writer).
func (m *memStore) applyHA(ch correlation.MembershipChange) error {
	res, err := correlation.ResolveMembership(m.haState(), []correlation.MembershipChange{ch})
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

type fakeTester struct{ got []TestTarget }

func (f *fakeTester) Test(_ context.Context, t TestTarget) TestResult {
	f.got = append(f.got, t)
	return TestResult{OK: true, Steps: []Step{{Name: "login", OK: true}}, DeviceName: "dev", Fingerprint: "ab"}
}

type rig struct {
	t       *testing.T
	store   *memStore
	auth    *fakeAuth
	tester  *fakeTester
	keys    *crypto.Keyring
	mux     *http.ServeMux
	h       *Handlers
	changes int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, store: newMem(), auth: &fakeAuth{}, tester: &fakeTester{}, keys: keys, mux: http.NewServeMux()}
	r.h = &Handlers{Store: r.store, Keys: keys, Auth: r.auth, Tester: r.tester,
		Fingerprint: func(context.Context, string, int) (string, error) { return strings.Repeat("ab", 32), nil },
		OnChange:    func() { r.changes++ }}
	r.h.Register(r.mux)
	return r
}

func (r *rig) do(role, method, path string, body any) *httptest.ResponseRecorder {
	r.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func valid() map[string]any {
	return map[string]any{
		"name": "Source 01", "mgmtHost": "192.0.2.103",
		"credentials": map[string]any{"read": map[string]any{"username": "guest", "password": "very-secret-pass"}},
	}
}

// ---- tests ------------------------------------------------------------------

func TestCreateAppliesDefaultsAndPinsCertificate(t *testing.T) {
	r := newRig(t)
	rec := r.do("engineer", "POST", "/api/v1/vdcms", valid())
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var b vdcmBody
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	if b.RESTPort != 8443 || b.MetricsServicePort != 9123 || b.MetricsHostPort != 9103 || b.TLS.Mode != "pinned" ||
		b.HA.Role != "standalone" || !b.Enabled {
		t.Fatalf("defaults: %+v", b)
	}
	if b.TLS.Fingerprint != strings.Repeat("ab", 32) {
		t.Fatalf("the certificate should have been pinned on first use: %q", b.TLS.Fingerprint)
	}
	if rec.Header().Get("Location") != "/api/v1/vdcms/"+b.ID {
		t.Fatal("Location header")
	}
	if r.changes != 1 {
		t.Fatalf("collectors must be told about the change: %d", r.changes)
	}
}

func TestPasswordIsEncryptedAtRestAndNeverReturned(t *testing.T) {
	r := newRig(t)
	req := valid()
	req["credentials"].(map[string]any)["privileged"] = map[string]any{"username": "admin", "password": "another-secret-pass"}
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, secret := range []string{"very-secret-pass", "another-secret-pass"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("response leaks %q", secret)
		}
	}
	var b vdcmBody
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	if !b.Credentials.Read.PasswordSet || b.Credentials.Read.Username != "guest" || b.Credentials.Privileged == nil || !b.Credentials.Privileged.PasswordSet {
		t.Fatalf("credentials summary: %+v", b.Credentials)
	}

	stored, _ := r.store.Credential(context.Background(), b.ID, "read")
	if strings.Contains(stored.SecretEnc, "very-secret-pass") || !strings.HasPrefix(stored.SecretEnc, "k1:") {
		t.Fatalf("the database must hold ciphertext: %q", stored.SecretEnc)
	}
	if pw, err := r.keys.Decrypt(stored.SecretEnc); err != nil || pw.Reveal() != "very-secret-pass" {
		t.Fatalf("ciphertext must decrypt to the password: %v", err)
	}
	for _, a := range r.auth.audits {
		if strings.Contains(a, "very-secret-pass") || strings.Contains(a, "another-secret-pass") || strings.Contains(a, "k1:") {
			t.Fatalf("audit entry leaks a secret: %s", a)
		}
	}
	// Reads never return it either.
	for _, path := range []string{"/api/v1/vdcms", "/api/v1/vdcms/" + b.ID} {
		if body := r.do("viewer", "GET", path, nil).Body.String(); strings.Contains(body, "secret") || strings.Contains(body, "k1:") {
			t.Fatalf("GET %s leaks credentials: %s", path, body)
		}
	}
}

func TestValidation(t *testing.T) {
	r := newRig(t)
	mod := func(f func(map[string]any)) map[string]any { m := valid(); f(m); return m }
	for name, body := range map[string]map[string]any{
		"url as host":   mod(func(m map[string]any) { m["mgmtHost"] = "https://10.0.0.1/" }),
		"path in host":  mod(func(m map[string]any) { m["mgmtHost"] = "10.0.0.1/admin" }),
		"empty host":    mod(func(m map[string]any) { m["mgmtHost"] = "" }),
		"bad port":      mod(func(m map[string]any) { m["restPort"] = 70000 }),
		"bad tls mode":  mod(func(m map[string]any) { m["tls"] = map[string]any{"mode": "off"} }),
		"bad finger":    mod(func(m map[string]any) { m["tls"] = map[string]any{"mode": "pinned", "fingerprint": "xyz"} }),
		"no credential": mod(func(m map[string]any) { delete(m, "credentials") }),
		"no password":   mod(func(m map[string]any) { m["credentials"] = map[string]any{"read": map[string]any{"username": "u"}} }),
		"bad ha role":   mod(func(m map[string]any) { m["ha"] = map[string]any{"role": "king"} }),
		"unknown group": mod(func(m map[string]any) { m["ha"] = map[string]any{"groupId": "nope", "role": "main"} }),
		"unknown field": mod(func(m map[string]any) { m["isAdmin"] = true }),
	} {
		if rec := r.do("engineer", "POST", "/api/v1/vdcms", body); rec.Code != 422 && rec.Code != 400 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if len(r.store.vdcms) != 0 {
		t.Fatal("invalid requests must store nothing")
	}
}

func TestTargetsThatCouldAttackTheMonitorAreRefused(t *testing.T) {
	r := newRig(t)
	for _, host := range []string{"127.0.0.1", "127.0.0.53", "::1", "169.254.169.254", "0.0.0.0", "224.0.0.1", "fe80::1"} {
		req := valid()
		req["mgmtHost"] = host
		if rec := r.do("engineer", "POST", "/api/v1/vdcms", req); rec.Code != 422 || !strings.Contains(rec.Body.String(), "not_allowed") {
			t.Errorf("%s: %d %s", host, rec.Code, rec.Body)
		}
		if rec := r.do("engineer", "POST", "/api/v1/vdcms/test", req); rec.Code != 422 {
			t.Errorf("test endpoint, %s: %d", host, rec.Code)
		}
	}
	if len(r.tester.got) != 0 {
		t.Fatal("the tester must never be asked to connect to a blocked address")
	}
	r.h.AllowLoopback = true // simulator and development
	req := valid()
	req["mgmtHost"] = "127.0.0.1"
	if rec := r.do("engineer", "POST", "/api/v1/vdcms", req); rec.Code != 201 {
		t.Fatalf("loopback should be allowed when enabled: %d %s", rec.Code, rec.Body)
	}
	req["mgmtHost"] = "169.254.169.254"
	if rec := r.do("engineer", "POST", "/api/v1/vdcms", req); rec.Code != 422 {
		t.Fatal("link-local (cloud metadata) must stay blocked even then")
	}
}

func TestDuplicateAddressIsRejected(t *testing.T) {
	r := newRig(t)
	if rec := r.do("engineer", "POST", "/api/v1/vdcms", valid()); rec.Code != 201 {
		t.Fatal(rec.Body)
	}
	if rec := r.do("engineer", "POST", "/api/v1/vdcms", valid()); rec.Code != 409 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestRoles(t *testing.T) {
	r := newRig(t)
	if rec := r.do("", "GET", "/api/v1/vdcms", nil); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	if rec := r.do("viewer", "GET", "/api/v1/vdcms", nil); rec.Code != 200 {
		t.Fatalf("viewer may list: %d", rec.Code)
	}
	for _, role := range []string{"viewer", "operator"} {
		for _, rt := range [][2]string{{"POST", "/api/v1/vdcms"}, {"POST", "/api/v1/vdcms/test"}, {"PATCH", "/api/v1/vdcms/x"},
			{"DELETE", "/api/v1/vdcms/x"}, {"POST", "/api/v1/vdcms/x/test"}, {"POST", "/api/v1/vdcms/x/discover"}} {
			if rec := r.do(role, rt[0], rt[1], valid()); rec.Code != 403 {
				t.Errorf("%s %s %s: %d, want 403", role, rt[0], rt[1], rec.Code)
			}
		}
	}
}

func TestUpdateKeepsPasswordUnlessReplaced(t *testing.T) {
	r := newRig(t)
	var b vdcmBody
	_ = json.Unmarshal(r.do("engineer", "POST", "/api/v1/vdcms", valid()).Body.Bytes(), &b)
	before, _ := r.store.Credential(context.Background(), b.ID, "read")

	rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"name": "Renamed", "enabled": false})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	after, _ := r.store.Credential(context.Background(), b.ID, "read")
	if after.SecretEnc != before.SecretEnc {
		t.Fatal("editing other fields must not touch the password")
	}

	rec = r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"credentials": map[string]any{"read": map[string]any{"password": "new-secret-pass"}}})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	after, _ = r.store.Credential(context.Background(), b.ID, "read")
	if pw, _ := r.keys.Decrypt(after.SecretEnc); pw.Reveal() != "new-secret-pass" || after.Username != "guest" {
		t.Fatal("the password should be replaced and the user name kept")
	}
	if strings.Contains(rec.Body.String(), "new-secret-pass") {
		t.Fatal("response leaks the new password")
	}
	if r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"mgmtHost": "http://x"}).Code != 422 {
		t.Fatal("an invalid host must be refused on update too")
	}
	if r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"mgmtHost": "127.0.0.1"}).Code != 422 {
		t.Fatal("a blocked target must be refused on update too")
	}
	if r.do("engineer", "PATCH", "/api/v1/vdcms/missing", map[string]any{"name": "x"}).Code != 404 {
		t.Fatal("unknown id")
	}
}

func TestDeleteIsSoftAndAudited(t *testing.T) {
	r := newRig(t)
	var b vdcmBody
	_ = json.Unmarshal(r.do("engineer", "POST", "/api/v1/vdcms", valid()).Body.Bytes(), &b)
	if rec := r.do("engineer", "DELETE", "/api/v1/vdcms/"+b.ID, nil); rec.Code != 204 {
		t.Fatalf("%d", rec.Code)
	}
	if r.do("viewer", "GET", "/api/v1/vdcms/"+b.ID, nil).Code != 404 {
		t.Fatal("a removed vDCM must be gone from the API")
	}
	joined := strings.Join(r.auth.audits, "\n")
	for _, want := range []string{"vdcm.create", "vdcm.delete"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing audit %s in %s", want, joined)
		}
	}
	if r.changes != 2 {
		t.Fatalf("changes = %d", r.changes)
	}
}

func TestTestEndpoints(t *testing.T) {
	r := newRig(t)
	rec := r.do("engineer", "POST", "/api/v1/vdcms/test", valid())
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := r.tester.got[0]; got.Host != "192.0.2.103" || got.RESTPort != 8443 || got.Password.Reveal() != "very-secret-pass" {
		t.Fatalf("%+v", got)
	}
	if len(r.store.vdcms) != 0 {
		t.Fatal("testing a definition must not save it")
	}

	var b vdcmBody
	_ = json.Unmarshal(r.do("engineer", "POST", "/api/v1/vdcms", valid()).Body.Bytes(), &b)
	r.tester.got = nil
	if rec := r.do("engineer", "POST", "/api/v1/vdcms/"+b.ID+"/test", nil); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := r.tester.got[0]; got.Password.Reveal() != "very-secret-pass" || got.Username != "guest" || got.Fingerprint != strings.Repeat("ab", 32) {
		t.Fatalf("the stored credential must be decrypted for the test: %+v", got)
	}
	if strings.Contains(r.do("engineer", "POST", "/api/v1/vdcms/"+b.ID+"/test", nil).Body.String(), "very-secret-pass") {
		t.Fatal("the test result must not contain the password")
	}
}

func TestDiscoverTrigger(t *testing.T) {
	r := newRig(t)
	var b vdcmBody
	_ = json.Unmarshal(r.do("engineer", "POST", "/api/v1/vdcms", valid()).Body.Bytes(), &b)
	if rec := r.do("engineer", "POST", "/api/v1/vdcms/"+b.ID+"/discover", nil); rec.Code != 503 {
		t.Fatalf("without a discovery service: %d", rec.Code)
	}
	var asked string
	r.h.Discover = func(_ context.Context, id string) error { asked = id; return nil }
	if rec := r.do("engineer", "POST", "/api/v1/vdcms/"+b.ID+"/discover", nil); rec.Code != 202 || asked != b.ID {
		t.Fatalf("%d %q", rec.Code, asked)
	}
}

func TestValidHost(t *testing.T) {
	for h, want := range map[string]bool{
		"192.0.2.103": true, "vdcm-01.lab.example": true, "::1": true, "a": true,
		"": false, "http://x": false, "x/y": false, "x y": false, "-bad.example": false, "user@host": false, "host:8443": false,
	} {
		if got := ValidHost(h); got != want {
			t.Errorf("ValidHost(%q) = %v, want %v", h, got, want)
		}
	}
}
