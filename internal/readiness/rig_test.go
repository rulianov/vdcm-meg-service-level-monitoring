package readiness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

const (
	guestLogin, guestPass = "guest", "guest-pass"
	adminLogin, adminPass = "admin", "admin-secret-pass"
	vdcmA                 = "11111111-1111-1111-1111-111111111111"
	vdcmB                 = "22222222-2222-2222-2222-222222222222"
	vdcmC                 = "33333333-3333-3333-3333-333333333333"
)

// fakeDevice is a vDCM with writable alarm settings, thumbnail switch and RestConfig. The "guest"
// account reads, "admin" also PATCHes, as on a real device.
type fakeDevice struct {
	*httptest.Server
	mu       sync.Mutex
	families map[string][]map[string]any
	thumb    map[string]any
	rest     map[string]any // nil: /api/RestConfig answers 404
	failGET  map[string]int // path -> status for the guest's GET
	requests []string       // "login METHOD URI"
	patches  []string       // "login PATCH path body"
	tokens   map[string]string
	logins   int
	// ignoreRest: a PATCH of RestConfig is accepted (202) but changes nothing.
	ignoreRest bool
	// restForbiddenForGuest: the read account may not read RestConfig.
	restForbiddenForGuest bool
	// gate, when set, holds back the first GET of the Node alarm family until it is closed;
	// gateHit is closed when that request arrives.
	gate, gateHit chan struct{}
	gateTaken     atomic.Bool
}

func alarmEntry(id int, name string, enable, nb bool) map[string]any {
	return map[string]any{"alarmID": id, "alarmName": name, "enable": enable, "enableNorthbound": nb,
		"debouncingBegin": 0, "debouncingEnd": 0, "severity": "Major", "disabled": []any{}}
}

// newDevice serves the ten alarms of the baseline profile in the Xgress family: the first three
// are off, the next two are enabled but not sent northbound, the rest are fine.
func newDevice(t *testing.T) *fakeDevice {
	t.Helper()
	var xg []map[string]any
	for i, it := range auditcfg.Baseline().Items {
		en, nb := true, true
		switch {
		case i < 3:
			en, nb = false, false
		case i < 5:
			nb = false
		}
		xg = append(xg, alarmEntry(it.AlarmID, it.Name, en, nb))
	}
	d := &fakeDevice{
		families: map[string][]map[string]any{
			"/api/v2/AlarmSettings/Node":   {alarmEntry(17, "No ECMG Connection Available", true, true)},
			"/api/v2/AlarmSettings/Xgress": xg,
			"/api/v2/AlarmSettings/vMFP":   {alarmEntry(4, "Link Loss", true, true)},
		},
		thumb:   map[string]any{"enable": false, "gopSize": 3, "pictureSize": 200},
		rest:    map[string]any{"ComponentHandling": "Manual", "ApiMetricsMode": "Disabled", "IGMP_Mode": "Managed", "GetCallsLogging": "OnlyLogLongOperations"},
		failGET: map[string]int{},
		tokens:  map[string]string{},
	}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDevice) serve(w http.ResponseWriter, r *http.Request) {
	if d.gate != nil && r.Method == http.MethodGet && r.URL.Path == "/api/v2/AlarmSettings/Node" && d.gateTaken.CompareAndSwap(false, true) {
		close(d.gateHit)
		<-d.gate
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.URL.Path == "/api/authenticate" && r.Method == http.MethodPost {
		var in struct{ Login, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if !(in.Login == guestLogin && in.Password == guestPass) && !(in.Login == adminLogin && in.Password == adminPass) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		d.logins++
		tok := fmt.Sprintf("Bearer %s-%d", in.Login, d.logins)
		d.tokens[tok] = in.Login
		_ = json.NewEncoder(w).Encode(map[string]string{"token": tok, "group": "Rest guest"})
		return
	}
	login, ok := d.tokens[r.Header.Get("Authorization")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	d.requests = append(d.requests, login+" "+r.Method+" "+r.URL.RequestURI())
	switch r.Method {
	case http.MethodGet:
		if st := d.failGET[r.URL.Path]; st != 0 && login == guestLogin {
			w.WriteHeader(st)
			return
		}
		if fam, ok := d.families[r.URL.Path]; ok {
			body := map[string]any{"alarms": fam}
			if strings.HasSuffix(r.URL.Path, "/Xgress") {
				body["alarmSettings"] = map[string]any{"generateAlarms": "GroomedOnly"}
			}
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		switch r.URL.Path {
		case "/api/v2/AppSettings/Node/Configuration/Thumbnail":
			_ = json.NewEncoder(w).Encode(map[string]any{"thumbnail": d.thumb})
			return
		case "/api/RestConfig":
			if d.rest == nil {
				break
			}
			if d.restForbiddenForGuest && login == guestLogin {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(d.rest)
			return
		}
	case http.MethodPatch:
		b, _ := io.ReadAll(r.Body)
		d.patches = append(d.patches, login+" PATCH "+r.URL.Path+" "+string(b))
		if login != adminLogin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/RestConfig" {
			var patch map[string]any
			_ = json.Unmarshal(b, &patch)
			if !d.ignoreRest {
				for k, v := range patch {
					d.rest[k] = v
				}
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var body struct {
			Alarms    []map[string]any `json:"alarms"`
			Thumbnail map[string]any   `json:"thumbnail"`
		}
		_ = json.Unmarshal(b, &body)
		for _, p := range body.Alarms {
			for _, a := range d.families[r.URL.Path] {
				if a["alarmID"].(int) == int(p["alarmID"].(float64)) {
					for _, k := range []string{"enable", "enableNorthbound"} {
						if v, ok := p[k]; ok {
							a[k] = v
						}
					}
				}
			}
		}
		for k, v := range body.Thumbnail {
			d.thumb[k] = v
		}
		_, _ = w.Write([]byte(`{}`))
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (d *fakeDevice) hostPort() (string, int) {
	u, _ := url.Parse(d.URL)
	h, p, _ := net.SplitHostPort(u.Host)
	n, _ := strconv.Atoi(p)
	return h, n
}

func (d *fakeDevice) patchLog() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.patches...)
}

func (d *fakeDevice) requestLog() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

func (d *fakeDevice) restMode() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, _ := d.rest["ApiMetricsMode"].(string)
	return s
}

func (d *fakeDevice) thumbEnabled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.thumb["enable"].(bool)
}

func (d *fakeDevice) alarmsOff() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, a := range d.families["/api/v2/AlarmSettings/Xgress"] {
		if !a["enable"].(bool) || !a["enableNorthbound"].(bool) {
			n++
		}
	}
	return n
}

// ---- registry, store ----------------------------------------------------------

type memRegistry struct {
	mu    sync.Mutex
	vdcms map[string]*registry.VDCM
	creds map[string]map[string]registry.StoredCred
}

func (m *memRegistry) Get(_ context.Context, id string) (*registry.VDCM, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.vdcms[id]; ok {
		c := *v
		return &c, nil
	}
	return nil, registry.ErrNotFound
}

func (m *memRegistry) Credential(_ context.Context, id, kind string) (*registry.StoredCred, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.creds[id][kind]; ok {
		return &c, nil
	}
	return nil, registry.ErrNotFound
}

func (m *memRegistry) edit(id string, f func(*registry.VDCM)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m.vdcms[id])
}

type memStore struct {
	mu      sync.Mutex
	profile auditcfg.Profile
	runs    map[string]*auditcfg.Stored
}

func (m *memStore) Profiles(context.Context) ([]auditcfg.Profile, error) {
	return []auditcfg.Profile{m.profile}, nil
}

func (m *memStore) Profile(_ context.Context, id string) (*auditcfg.Profile, error) {
	if m.profile.ID == "" || (id != "" && id != m.profile.ID) {
		return nil, auditcfg.ErrNotFound
	}
	c := m.profile
	return &c, nil
}

func (m *memStore) SaveResult(_ context.Context, vdcmID string, r auditcfg.Result, status auditcfg.RunStatus, trigger string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := at
	m.runs[vdcmID+"|"+r.ProfileID] = &auditcfg.Stored{VDCMID: vdcmID, ProfileID: r.ProfileID, ProfileName: r.ProfileName, Status: status,
		CheckedAt: &t, AttemptedAt: &t, Trigger: trigger, Required: r.Required, Compliant: r.Compliant, Drifted: r.Drifted,
		Unknown: r.Unknown, Facts: r.Facts, Findings: r.Findings}
	return nil
}

func (m *memStore) SaveError(_ context.Context, vdcmID, profileID, msg, trigger string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := at
	st := m.runs[vdcmID+"|"+profileID]
	if st == nil {
		st = &auditcfg.Stored{VDCMID: vdcmID, ProfileID: profileID, Findings: []auditcfg.Finding{}}
		m.runs[vdcmID+"|"+profileID] = st
	}
	st.Status, st.Error, st.AttemptedAt, st.Trigger = auditcfg.RunError, msg, &t, trigger
	return nil
}

func (m *memStore) Latest(_ context.Context, vdcmID, profileID string) (*auditcfg.Stored, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.runs[vdcmID+"|"+profileID]; ok {
		c := *st
		return &c, nil
	}
	return nil, auditcfg.ErrNotFound
}

func (m *memStore) LastAttempt(context.Context, string) (time.Time, auditcfg.RunStatus, bool, error) {
	return time.Time{}, "", false, nil
}

func (m *memStore) Summary(context.Context, string) ([]auditcfg.SummaryRow, error) { return nil, nil }

type memFacts struct {
	mu sync.Mutex
	m  map[string]MetricsFact
}

func (f *memFacts) Metrics(_ context.Context, id string) (*MetricsFact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if x, ok := f.m[id]; ok {
		return &x, nil
	}
	return nil, nil
}

func (f *memFacts) SaveMetrics(_ context.Context, id string, x MetricsFact) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[id] = x
	return nil
}

// ---- the rig ------------------------------------------------------------------

type auditRow struct {
	Actor, Action, Target string
	Before, After         map[string]any
}

type rig struct {
	t       *testing.T
	svc     *Service
	reg     *memRegistry
	store   *memStore
	facts   *memFacts
	devs    map[string]*fakeDevice
	keys    *crypto.Keyring
	mu      sync.Mutex
	audits  []auditRow
	changed []string // "id:item,item"
}

func (r *rig) auditRows(action string) []auditRow {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []auditRow
	for _, a := range r.audits {
		if action == "" || a.Action == action {
			out = append(out, a)
		}
	}
	return out
}

func (r *rig) changes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.changed...)
}

var adminP = &auth.Principal{Username: "alice", Role: auth.RoleAdmin}
var engineerP = &auth.Principal{Username: "erin", Role: auth.RoleEngineer}

func newRig(t *testing.T) *rig {
	t.Helper()
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	prof := auditcfg.Baseline()
	prof.ID = "p1"
	r := &rig{t: t, keys: keys, devs: map[string]*fakeDevice{},
		reg:   &memRegistry{vdcms: map[string]*registry.VDCM{}, creds: map[string]map[string]registry.StoredCred{}},
		store: &memStore{profile: prof, runs: map[string]*auditcfg.Stored{}}, facts: &memFacts{m: map[string]MetricsFact{}}}
	for id, name := range map[string]string{vdcmA: "MUX 01", vdcmB: "MUX 02"} {
		r.addDevice(id, name, true)
	}

	var cmu sync.Mutex
	clients := map[string]*vdcm.Client{}
	readClient := func(ctx context.Context, id string) (*vdcm.Client, error) {
		cmu.Lock()
		defer cmu.Unlock()
		if c, ok := clients[id]; ok {
			return c, nil
		}
		v, err := r.reg.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		cred, err := r.reg.Credential(ctx, id, "read")
		if err != nil {
			return nil, fmt.Errorf("%w: no read credential", vdcm.ErrAuth)
		}
		pw, err := keys.Decrypt(cred.SecretEnc)
		if err != nil {
			return nil, err
		}
		c, err := vdcm.NewClient(vdcm.Config{Host: v.MgmtHost, Port: v.RESTPort, Login: cred.Username, Password: pw,
			TLS: vdcm.TLSInsecure, RatePerSec: 1000, Burst: 1000, Backoff: time.Millisecond})
		if err != nil {
			return nil, err
		}
		clients[id] = c
		return c, nil
	}
	privileged := auditcfg.PrivilegedWriters(r.reg, keys)
	au := &auditcfg.Service{
		Store: r.store, Registry: r.reg,
		Reader: func(ctx context.Context, id string) (auditcfg.SettingsReader, error) { return readClient(ctx, id) },
		Writer: func(ctx context.Context, v *registry.VDCM) (auditcfg.SettingsWriter, error) {
			w, err := privileged(ctx, v)
			if err != nil {
				return nil, err
			}
			if vw, ok := w.(*vdcm.Writer); ok {
				vw.VerifyDelay, vw.VerifyAttempts = time.Millisecond, 3 // the 202 read-back, without waiting seconds
			}
			return w, nil
		},
	}
	r.svc = &Service{
		Audit: au, Registry: r.reg,
		Probe: &MetricsProbe{Store: r.facts, Reader: func(ctx context.Context, id string) (ConfigReader, error) { return readClient(ctx, id) }},
		Record: func(_ context.Context, p *auth.Principal, action, target string, before, after any) {
			conv := func(v any) map[string]any {
				b, _ := json.Marshal(v)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				return m
			}
			row := auditRow{Actor: "system", Action: action, Target: target, Before: conv(before), After: conv(after)}
			if p != nil {
				row.Actor = p.Username
			}
			r.mu.Lock()
			r.audits = append(r.audits, row)
			r.mu.Unlock()
		},
		OnChange: func(id string, items []Item) {
			r.mu.Lock()
			defer r.mu.Unlock()
			var names []string
			for _, it := range items {
				names = append(names, string(it))
			}
			r.changed = append(r.changed, id+":"+strings.Join(names, ","))
		},
	}
	au.AfterRun = r.svc.Probe.AfterAudit
	return r
}

// addDevice registers a vDCM with its own fake device.
func (r *rig) addDevice(id, name string, withPriv bool) *fakeDevice {
	r.t.Helper()
	d := newDevice(r.t)
	r.devs[id] = d
	host, port := d.hostPort()
	v := &registry.VDCM{ID: id, Name: name, MgmtHost: host, RESTPort: port, TLSMode: registry.TLSInsecure, Enabled: true,
		RESTState: "up", ReadUser: guestLogin, HasReadPass: true}
	enc := func(p string) string {
		s, err := r.keys.Encrypt(crypto.Secret(p))
		if err != nil {
			r.t.Fatal(err)
		}
		return s
	}
	r.reg.mu.Lock()
	defer r.reg.mu.Unlock()
	r.reg.creds[id] = map[string]registry.StoredCred{"read": {Username: guestLogin, SecretEnc: enc(guestPass)}}
	if withPriv {
		v.PrivUser, v.HasPrivPass = adminLogin, true
		r.reg.creds[id]["privileged"] = registry.StoredCred{Username: adminLogin, SecretEnc: enc(adminPass)}
	}
	r.reg.vdcms[id] = v
	return d
}

func (r *rig) vdcm(id string) *registry.VDCM {
	r.t.Helper()
	v, err := r.reg.Get(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return v
}

func itemByName(items []ItemState, it Item) ItemState {
	for _, x := range items {
		if x.Item == it {
			return x
		}
	}
	return ItemState{}
}

func resultOf(rs []ItemResult, it Item) ItemResult {
	for _, x := range rs {
		if x.Item == it {
			return x
		}
	}
	return ItemResult{}
}

type registryVDCM = registry.VDCM
