package auditcfg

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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// fakeDevice is a vDCM with readable and writable alarm settings. It has two
// accounts: "guest" may read, "admin" may also PATCH, as on a real device
// where a Rest guest cannot write.
type fakeDevice struct {
	*httptest.Server
	mu       sync.Mutex
	families map[string][]map[string]any // by REST path
	options  map[string]map[string]any   // alarmSettings member by REST path
	thumb    map[string]any
	failGET  map[string]int // REST path -> status to answer
	requests []string       // METHOD URI
	patches  []devicePatch
	tokens   map[string]string // token -> login
	logins   int

	ignoreWrites bool
}

type devicePatch struct {
	Login string
	Path  string
	Body  string
}

const (
	guestLogin, guestPass = "guest", "guest-pass"
	adminLogin, adminPass = "admin", "admin-secret-pass"
)

var allFamilies = []string{"/api/v2/AlarmSettings/Node", "/api/v2/AlarmSettings/Xgress", "/api/v2/AlarmSettings/vMFP"}

func alarmEntry(id int, name string, enable, nb bool) map[string]any {
	return map[string]any{"alarmID": id, "alarmName": name, "enable": enable, "enableNorthbound": nb,
		"debouncingBegin": 0, "debouncingEnd": 0, "severity": "Major", "disabled": []any{}}
}

// newFakeDevice serves the given Xgress alarms (and tiny Node and vMFP lists).
func newFakeDevice(t *testing.T, xgress []map[string]any) *fakeDevice {
	t.Helper()
	d := &fakeDevice{
		families: map[string][]map[string]any{
			"/api/v2/AlarmSettings/Node":   {alarmEntry(17, "No ECMG Connection Available", true, true)},
			"/api/v2/AlarmSettings/Xgress": xgress,
			"/api/v2/AlarmSettings/vMFP":   {alarmEntry(4, "Link Loss", true, true)},
		},
		options: map[string]map[string]any{
			"/api/v2/AlarmSettings/Node":   {"sendNorthbound": true},
			"/api/v2/AlarmSettings/Xgress": {"generateAlarms": "GroomedOnly", "patErrorInterval": 1000},
		},
		thumb:   map[string]any{"enable": false, "gopSize": 3, "pictureSize": 200},
		failGET: map[string]int{},
		tokens:  map[string]string{},
	}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDevice) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, r.Method+" "+r.URL.RequestURI())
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
		group := "Rest guest"
		if in.Login == adminLogin {
			group = "Rest admin"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": tok, "group": group})
		return
	}
	login, ok := d.tokens[r.Header.Get("Authorization")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if st := d.failGET[r.URL.Path]; st != 0 {
			w.WriteHeader(st)
			return
		}
		if fam, ok := d.families[r.URL.Path]; ok {
			body := map[string]any{"alarms": fam}
			if o := d.options[r.URL.Path]; o != nil {
				body["alarmSettings"] = o
			}
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		if r.URL.Path == "/api/v2/AppSettings/Node/Configuration/Thumbnail" {
			_ = json.NewEncoder(w).Encode(map[string]any{"thumbnail": d.thumb})
			return
		}
	case http.MethodPatch:
		b, _ := io.ReadAll(r.Body)
		d.patches = append(d.patches, devicePatch{Login: login, Path: r.URL.Path, Body: string(b)})
		if login != adminLogin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if d.ignoreWrites {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		var body struct {
			Alarms    []map[string]any `json:"alarms"`
			Thumbnail map[string]any   `json:"thumbnail"`
		}
		_ = json.Unmarshal(b, &body)
		for _, p := range body.Alarms {
			for _, a := range d.families[r.URL.Path] {
				if int(a["alarmID"].(int)) == int(p["alarmID"].(float64)) {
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

// alarm returns "enable/northbound" of an alarm as the device holds it.
func (d *fakeDevice) alarm(scope string, id int) (enable, nb bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range d.families["/api/v2/AlarmSettings/"+scope] {
		if a["alarmID"].(int) == id {
			return a["enable"].(bool), a["enableNorthbound"].(bool)
		}
	}
	panic("no such alarm")
}

func (d *fakeDevice) set(scope string, id int, enable, nb bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range d.families["/api/v2/AlarmSettings/"+scope] {
		if a["alarmID"].(int) == id {
			a["enable"], a["enableNorthbound"] = enable, nb
		}
	}
}

func (d *fakeDevice) patchLog() []devicePatch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]devicePatch(nil), d.patches...)
}

func (d *fakeDevice) hostPort() (string, int) {
	u, _ := url.Parse(d.URL)
	h, p, _ := net.SplitHostPort(u.Host)
	n, _ := strconv.Atoi(p)
	return h, n
}

// ---- capture-backed device ---------------------------------------------------

var labDevices = []string{"192.0.2.103", "203.0.113.104", "192.0.2.101", "203.0.113.103", "192.0.2.100"}

// captureDir finds reference/captures/<ip>, skipping the test when the captures
// are not available (they are not committed).
func captureDir(t *testing.T, ip string) string {
	t.Helper()
	p := filepath.Join("..", "..", "reference", "captures", ip)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("lab capture not available: %s", p)
	}
	return p
}

// newCaptureDevice serves the captured alarm settings and thumbnail
// configuration of a lab device (with the same write behaviour as the other fake).
func newCaptureDevice(t *testing.T, ip string) *fakeDevice {
	t.Helper()
	dir := captureDir(t, ip)
	d := newFakeDevice(t, nil)
	for scope, file := range map[string]string{"Node": "api_v2_AlarmSettings_Node", "Xgress": "api_v2_AlarmSettings_Xgress", "vMFP": "api_v2_AlarmSettings_vMFP"} {
		raw, err := os.ReadFile(filepath.Join(dir, file+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Alarms        []map[string]any `json:"alarms"`
			AlarmSettings map[string]any   `json:"alarmSettings"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil {
			t.Fatal(err)
		}
		for _, a := range body.Alarms { // the fake compares IDs as ints
			n, _ := a["alarmID"].(json.Number).Int64()
			a["alarmID"] = int(n)
		}
		d.families["/api/v2/AlarmSettings/"+scope] = body.Alarms
		d.options["/api/v2/AlarmSettings/"+scope] = body.AlarmSettings
	}
	raw, err := os.ReadFile(filepath.Join(dir, "api_v2_AppSettings_Node_Configuration_Thumbnail.json"))
	if err != nil {
		t.Fatal(err)
	}
	var th struct {
		Thumbnail map[string]any `json:"thumbnail"`
	}
	_ = json.Unmarshal(raw, &th)
	d.thumb = th.Thumbnail
	return d
}

// ---- registry and credentials -----------------------------------------------

type memRegistry struct {
	mu    sync.Mutex
	vdcms map[string]*registry.VDCM
	creds map[string]map[string]registry.StoredCred
}

func newMemRegistry() *memRegistry {
	return &memRegistry{vdcms: map[string]*registry.VDCM{}, creds: map[string]map[string]registry.StoredCred{}}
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

func testKeys(t *testing.T) *crypto.Keyring {
	t.Helper()
	k, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// add registers the device as a vDCM; withPriv stores the privileged credential.
func (m *memRegistry) add(t *testing.T, keys *crypto.Keyring, d *fakeDevice, id, name string, withPriv bool) *registry.VDCM {
	t.Helper()
	host, port := d.hostPort()
	v := &registry.VDCM{ID: id, Name: name, MgmtHost: host, RESTPort: port, TLSMode: registry.TLSInsecure, Enabled: true,
		ReadUser: guestLogin, HasReadPass: true}
	m.mu.Lock()
	defer m.mu.Unlock()
	enc := func(p string) string {
		s, err := keys.Encrypt(crypto.Secret(p))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	m.creds[id] = map[string]registry.StoredCred{"read": {Username: guestLogin, SecretEnc: enc(guestPass)}}
	if withPriv {
		v.PrivUser, v.HasPrivPass = adminLogin, true
		m.creds[id]["privileged"] = registry.StoredCred{Username: adminLogin, SecretEnc: enc(adminPass)}
	}
	m.vdcms[id] = v
	return v
}

// readerFor opens a read-only session with the stored read credential, the way
// monitor.ClientPool does.
func readerFor(reg *memRegistry, keys *crypto.Keyring) ReaderSource {
	var mu sync.Mutex
	clients := map[string]*vdcm.Client{}
	return func(ctx context.Context, id string) (SettingsReader, error) {
		mu.Lock()
		defer mu.Unlock()
		if c, ok := clients[id]; ok {
			return c, nil
		}
		v, err := reg.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		cred, err := reg.Credential(ctx, id, "read")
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
}

// ---- memory store and drift sink ----------------------------------------------

type memStore struct {
	mu       sync.Mutex
	profiles []Profile
	runs     map[string]*Stored // vdcm|profile
	saves    int
}

func newMemStore(profiles ...Profile) *memStore {
	m := &memStore{runs: map[string]*Stored{}}
	for i, p := range profiles {
		if p.ID == "" {
			p.ID = fmt.Sprintf("p%d", i+1)
		}
		m.profiles = append(m.profiles, p)
	}
	return m
}

func (m *memStore) Profiles(context.Context) ([]Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Profile(nil), m.profiles...), nil
}

func (m *memStore) Profile(_ context.Context, id string) (*Profile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.profiles {
		if (id == "" && p.IsDefault) || (id != "" && p.ID == id) {
			c := p
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *memStore) SaveResult(_ context.Context, vdcmID string, r Result, status RunStatus, trigger string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves++
	t := at
	m.runs[vdcmID+"|"+r.ProfileID] = &Stored{VDCMID: vdcmID, ProfileID: r.ProfileID, ProfileName: r.ProfileName, Status: status,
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
		st = &Stored{VDCMID: vdcmID, ProfileID: profileID, Findings: []Finding{}}
		m.runs[vdcmID+"|"+profileID] = st
	}
	st.Status, st.Error, st.AttemptedAt, st.Trigger = RunError, msg, &t, trigger
	return nil
}

func (m *memStore) Latest(_ context.Context, vdcmID, profileID string) (*Stored, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.runs[vdcmID+"|"+profileID]; ok {
		c := *st
		return &c, nil
	}
	return nil, ErrNotFound
}

func (m *memStore) LastAttempt(_ context.Context, vdcmID string) (time.Time, RunStatus, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Stored
	for k, st := range m.runs {
		if strings.HasPrefix(k, vdcmID+"|") && (best == nil || st.AttemptedAt.After(*best.AttemptedAt)) {
			best = st
		}
	}
	if best == nil {
		return time.Time{}, "", false, nil
	}
	return *best.AttemptedAt, best.Status, true, nil
}

func (m *memStore) Summary(_ context.Context, profileID string) ([]SummaryRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SummaryRow
	for _, st := range m.runs {
		if st.ProfileID == profileID {
			out = append(out, SummaryRow{VDCMID: st.VDCMID, Name: st.VDCMID, Status: st.Status, CheckedAt: st.CheckedAt, AttemptedAt: st.AttemptedAt,
				Required: st.Required, Compliant: st.Compliant, Drifted: st.Drifted, Unknown: st.Unknown, Error: st.Error})
		}
	}
	return out, nil
}

type driftLog struct {
	mu      sync.Mutex
	raised  map[string]Drift
	cleared int
	calls   []string
}

func newDriftLog() *driftLog { return &driftLog{raised: map[string]Drift{}} }

func (d *driftLog) Raise(_ context.Context, id string, x Drift) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.raised[id] = x
	d.calls = append(d.calls, "raise "+x.Message())
	return nil
}

func (d *driftLog) Clear(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.raised, id)
	d.cleared++
	d.calls = append(d.calls, "clear")
	return nil
}

func collectorTarget(id string) collector.Target {
	return collector.Target{ID: id, Name: id, Enabled: true}
}
