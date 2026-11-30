package pids

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// The owner's example (docs/DESIGN_PID_LIST.md section 2.2): one programme, PMT 480, PCR 481, ES 201 and 202
// Dolby Digital (eng, spa), ES 481 MPEG-2 video, no unreferenced and no EMM PIDs.
const ownerPIDs = `{
  "services": [{
    "serviceUUID": "00010000-0000-0009-0000-000100000001", "inputSID": 1, "serviceName": "ULTRA Champions League",
    "pmt": 480, "pcr": 481, "ecm": [],
    "es": [
      {"pid": 201, "componentTag": 255, "streamType": 129, "streamTypeDescr": "DVB_DolbyDigitalAudio", "scrambled": false,
       "language": [{"langCode": "ENG", "audioType": 0}], "ecm": []},
      {"pid": 202, "componentTag": 255, "streamType": 129, "streamTypeDescr": "DVB_DolbyDigitalAudio", "scrambled": false,
       "language": [{"langCode": "SPA", "audioType": 0}], "ecm": []},
      {"pid": 481, "componentTag": 1, "streamType": 2, "streamTypeDescr": "MPEG2_Video", "scrambled": false, "language": [], "ecm": []}
    ]}],
  "emm_pids": [], "unref_pids": []
}`

const ownerRates = `{"totalBitrates": [12.0, 11.8, 11.0, 12.5], "stuffingBitrates": [0.4, 0.4, 0.3, 0.9],
  "pidBitrates": [
    {"pid": 481, "name": "PCR", "esType": "--", "bitrates": [0.0, 0.0, 0.0, 0.0]},
    {"pid": 481, "name": "ES", "esType": "MPEG-2 video", "bitrates": [11.223, 10.644, 7.912, 12.371]},
    {"pid": 201, "name": "ES", "esType": "Dolby Digital audio", "bitrates": ["0.384", "0.384", "0.38", "0.39"]},
    {"pid": 202, "name": "ES", "bitrates": [0.192]}]}`

// Entity ids (the handlers want UUIDs).
const (
	idSrc     = "00000000-0000-0000-0000-0000000000a1" // source on device A
	idSrc2    = "00000000-0000-0000-0000-0000000000a2" // second source on device A
	idSrc3    = "00000000-0000-0000-0000-0000000000a3" // third source on device A
	idIS      = "00000000-0000-0000-0000-0000000000a4" // its input service
	idOTS     = "00000000-0000-0000-0000-0000000000a5" // output TS on device A
	idOS      = "00000000-0000-0000-0000-0000000000a6" // output service on device A
	idProc    = "00000000-0000-0000-0000-0000000000a7" // processing service (no list)
	idLTTS    = "00000000-0000-0000-0000-0000000000a8" // loop-through output (no list)
	idOff     = "00000000-0000-0000-0000-0000000000b1" // source on a disabled device
	idDown    = "00000000-0000-0000-0000-0000000000b2" // source on a device whose REST API is down
	idNoCred  = "00000000-0000-0000-0000-0000000000b3" // source on a device without a read credential
	idGone    = "00000000-0000-0000-0000-0000000000b4" // source on a device that does not answer at all
	idMissing = "00000000-0000-0000-0000-0000000000ff" // no such entity
	svcID     = "00000000-0000-0000-0000-0000000000c1" // the monitor service the window is opened from
	svcOther  = "00000000-0000-0000-0000-0000000000c2"
)

const (
	devA    = "dev-a"
	devOff  = "dev-off"
	devDown = "dev-down"
	devNoC  = "dev-nocred"
	devGone = "dev-gone"
)

// fakeDevice is a TLS server that answers like a vDCM: it logs the monitor in, answers the PID and bit rate reads from
// canned bodies, and records every request it gets.
type fakeDevice struct {
	*httptest.Server
	mu      sync.Mutex
	all     []string // "METHOD uri", the login included
	reads   atomic.Int32
	cur     int32
	max     int32
	status  map[string]int    // by "pids" or "rates": answer status (default 200)
	body    map[string]string // by "pids" or "rates"
	delay   time.Duration
	hold    chan struct{} // when set, reads block until it is closed
	login   int
	byEntry map[string]string // path -> body, overrides body (per entity)
}

func newDevice(t *testing.T) *fakeDevice {
	t.Helper()
	d := &fakeDevice{status: map[string]int{}, body: map[string]string{"pids": ownerPIDs, "rates": ownerRates}, byEntry: map[string]string{}}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.all = append(d.all, r.Method+" "+r.URL.RequestURI())
		d.mu.Unlock()
		if r.URL.Path == "/api/authenticate" {
			d.mu.Lock()
			d.login++
			d.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "Bearer t", "user": "rest", "group": "Rest user"})
			return
		}
		kind := ""
		switch {
		case strings.HasSuffix(r.URL.Path, "/Pids"):
			kind = "pids"
		case strings.HasSuffix(r.URL.Path, "/Bitrates"):
			kind = "rates"
		default:
			w.WriteHeader(404)
			return
		}
		n := atomic.AddInt32(&d.cur, 1)
		defer atomic.AddInt32(&d.cur, -1)
		for {
			m := atomic.LoadInt32(&d.max)
			if n <= m || atomic.CompareAndSwapInt32(&d.max, m, n) {
				break
			}
		}
		d.reads.Add(1)
		d.mu.Lock()
		status, body, delay, hold := d.status[kind], d.body[kind], d.delay, d.hold
		if b, ok := d.byEntry[r.URL.Path]; ok {
			body = b
		}
		d.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if status != 0 && status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("device says no"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDevice) set(f func(*fakeDevice)) {
	d.mu.Lock()
	f(d)
	d.mu.Unlock()
}

// requests are the reads (not the login) the device saw.
func (d *fakeDevice) requests() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, l := range d.all {
		if !strings.Contains(l, "/api/authenticate") {
			out = append(out, l)
		}
	}
	return out
}

func (d *fakeDevice) client(t *testing.T) *vdcm.Client {
	t.Helper()
	u, _ := url.Parse(d.URL)
	return clientFor(t, u.Host)
}

func clientFor(t *testing.T, hostport string) *vdcm.Client {
	t.Helper()
	host, port, _ := net.SplitHostPort(hostport)
	p, _ := strconv.Atoi(port)
	c, err := vdcm.NewClient(vdcm.Config{Host: host, Port: p, Login: "rest", Password: "rest", TLS: vdcm.TLSInsecure,
		Timeout: 3 * time.Second, RatePerSec: 1000, Burst: 1000, MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// ---- entities and alarms ---------------------------------------------------

type fakeEntities struct {
	mu       sync.Mutex
	ents     map[string]Entity
	related  map[string]Related
	relErr   error
	relCalls int
}

func (f *fakeEntities) Entity(_ context.Context, id string) (Entity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.ents[id]
	if !ok {
		return Entity{}, ErrNoEntity
	}
	return e, nil
}

func (f *fakeEntities) Related(_ context.Context, id, serviceID string) (Related, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relCalls++
	if f.relErr != nil {
		return Related{}, f.relErr
	}
	r := f.related[id]
	if serviceID == svcID {
		r.Members = map[string]bool{idIS: true, idOS: true}
	}
	return r, nil
}

type fakeAlarms struct {
	mu     sync.Mutex
	alarms map[string][]Alarm
	err    error
	calls  int
}

func (f *fakeAlarms) OpenAlarms(_ context.Context, id string) ([]Alarm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]Alarm(nil), f.alarms[id]...), nil
}

func ent(id, vd, kind, native string) Entity {
	return Entity{ID: id, VDCMID: vd, VDCMName: "xCoder " + vd, Kind: kind, NativeID: native, Label: "label " + id[len(id)-2:], Protocol: "UDP", DeviceEnabled: true, RESTState: "up"}
}

func ip(v int) *int { return &v }

// ---- the rig ---------------------------------------------------------------

type rig struct {
	t      *testing.T
	svc    *Service
	clock  *clock.Fake
	dev    *fakeDevice
	ents   *fakeEntities
	alarms *fakeAlarms
	cfg    atomic.Pointer[appsettings.Pids]
	// opens counts reader requests per vDCM.
	opens sync.Map
}

func fastLimits() Limits {
	return Limits{FetchTimeout: 2 * time.Second, PerDeviceRate: 1000, PerDeviceConcurrency: 2}
}

func newRig(t *testing.T, lim Limits) *rig {
	t.Helper()
	r := &rig{t: t, clock: clock.NewFake(time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)), dev: newDevice(t)}
	def := appsettings.DefaultPids()
	r.cfg.Store(&def)
	src := ent(idSrc, devA, "source", "00010000-0000-0009-0000-000000000001")
	src.ONID, src.TSID = ip(1), ip(1)
	off, down := ent(idOff, devOff, "source", "s-off"), ent(idDown, devDown, "source", "s-down")
	off.DeviceEnabled, down.RESTState = false, "down"
	r.ents = &fakeEntities{
		ents: map[string]Entity{
			idSrc: src, idSrc2: ent(idSrc2, devA, "source", "src-2"), idSrc3: ent(idSrc3, devA, "source", "src-3"),
			idIS:  ent(idIS, devA, "input_service", "00010000-0000-0009-0000-000100000001"),
			idOTS: ent(idOTS, devA, "output_ts", "ots-1"), idOS: ent(idOS, devA, "output_service", "os-1"),
			idProc: ent(idProc, devA, "processing_service", "ps-1"), idLTTS: ent(idLTTS, devA, "output_ltts", "lt-1"),
			idOff: off, idDown: down,
			idNoCred: ent(idNoCred, devNoC, "source", "s-nc"), idGone: ent(idGone, devGone, "source", "s-gone"),
		},
		related: map[string]Related{
			idSrc: {Children: []Child{{EntityID: idIS, NativeID: "00010000-0000-0009-0000-000100000001", SID: ip(1)}}},
			idOTS: {Children: []Child{{EntityID: idOS, NativeID: "os-1", SID: ip(7)}}},
		},
	}
	r.alarms = &fakeAlarms{alarms: map[string][]Alarm{}}
	dead := closedAddr(t)
	client := r.dev.client(t)
	r.svc = &Service{
		Entities: r.ents, Alarms: r.alarms, Limits: lim, Clock: r.clock,
		Settings: func(context.Context) (appsettings.Pids, error) { return *r.cfg.Load(), nil },
		Readers: func(_ context.Context, id string) (Reader, error) {
			n, _ := r.opens.LoadOrStore(id, new(atomic.Int32))
			n.(*atomic.Int32).Add(1)
			switch id {
			case devA:
				return client, nil
			case devNoC:
				return nil, fmt.Errorf("%w: none stored", ErrNoCredential)
			case devGone:
				return clientFor(t, dead), nil
			}
			return nil, errors.New("no such device in the rig")
		},
	}
	return r
}

// closedAddr is an address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func (r *rig) setting(f func(*appsettings.Pids)) {
	v := *r.cfg.Load()
	f(&v)
	r.cfg.Store(&v)
	r.clock.Advance(time.Minute) // let the service re-read the setting
}

type fakeGuard struct{ min map[string]auth.Role }

func (g fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.min != nil {
			g.min[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]] = min
		}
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

func (r *rig) mux() *http.ServeMux {
	mux := http.NewServeMux()
	(&Handlers{Service: r.svc, Auth: fakeGuard{}}).Register(mux)
	return mux
}

func get(mux *http.ServeMux, role, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func pidsURL(id string, q ...string) string {
	u := "/api/v1/entities/" + id + "/pids"
	if len(q) > 0 {
		u += "?" + strings.Join(q, "&")
	}
	return u
}

func ratesURL(id string, q ...string) string {
	u := "/api/v1/entities/" + id + "/pids/bitrates"
	if len(q) > 0 {
		u += "?" + strings.Join(q, "&")
	}
	return u
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return v
}

// problemCode is errors[0].code of a problem document.
func problemCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		Errors []struct{ Code string } `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || len(p.Errors) == 0 {
		t.Fatalf("not a problem document with a code: %v %s", err, rec.Body)
	}
	return p.Errors[0].Code
}

type appsettingsPids = appsettings.Pids

func httptestRequest(method, target string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("X-Test-Role", "admin")
	return req
}

func serve(mux *http.ServeMux, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}
