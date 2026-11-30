package thumb

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
)

var jpeg = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xD9}

// fakeDevice is a TLS server that answers like a vDCM: it logs the monitor in, answers the
// thumbnail configuration and /Thumbnails, and records every request it gets.
type fakeDevice struct {
	*httptest.Server
	mu        sync.Mutex
	reqs      []*http.Request // thumbnail requests
	all       []string        // every request, "METHOD path"
	status    int             // answer for /Thumbnails (default 200)
	body      []byte
	delay     time.Duration
	cfgEnable bool
	ipMode    string
	cur, max  int32
	thumbs    atomic.Int32
}

func newDevice(t *testing.T) *fakeDevice {
	t.Helper()
	d := &fakeDevice{status: 200, body: jpeg, cfgEnable: true, ipMode: "IP_UDP"}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.all = append(d.all, r.Method+" "+r.URL.Path)
		d.mu.Unlock()
		switch r.URL.Path {
		case "/api/authenticate":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "Bearer t", "user": "guest", "group": "Rest guest"})
		case "/api/v2/AppSettings/Node/Configuration/Thumbnail":
			d.mu.Lock()
			en := d.cfgEnable
			d.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"thumbnail":{"enable":%v,"gopSize":3,"pictureSize":200}}`, en)
		case "/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode":
			d.mu.Lock()
			m := d.ipMode
			d.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"ipStreamCreationMode":%q}`, m)
		case "/Thumbnails":
			n := atomic.AddInt32(&d.cur, 1)
			defer atomic.AddInt32(&d.cur, -1)
			for {
				m := atomic.LoadInt32(&d.max)
				if n <= m || atomic.CompareAndSwapInt32(&d.max, m, n) {
					break
				}
			}
			d.thumbs.Add(1)
			d.mu.Lock()
			d.reqs = append(d.reqs, r.Clone(context.Background()))
			status, body, delay := d.status, d.body, d.delay
			d.mu.Unlock()
			if delay > 0 {
				select {
				case <-time.After(delay):
				case <-r.Context().Done():
					return
				}
			}
			if status != 200 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("device says no"))
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(body)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDevice) set(f func(*fakeDevice)) {
	d.mu.Lock()
	f(d)
	d.mu.Unlock()
}

func (d *fakeDevice) thumbRequests() []*http.Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*http.Request(nil), d.reqs...)
}

func (d *fakeDevice) queries() []string {
	var q []string
	for _, r := range d.thumbRequests() {
		q = append(q, r.URL.RawQuery)
	}
	return q
}

func (d *fakeDevice) client(t *testing.T) *vdcm.Client {
	t.Helper()
	u, _ := url.Parse(d.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	p, _ := strconv.Atoi(port)
	c, err := vdcm.NewClient(vdcm.Config{Host: host, Port: p, Login: "guest", Password: "guest", TLS: vdcm.TLSInsecure,
		Timeout: 3 * time.Second, RatePerSec: 1000, Burst: 1000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

// ---- fixture ----------------------------------------------------------------------------------

const (
	devA = "dev-a" // Xgress source and output, reachable
	devB = "dev-b" // SRT source, HTTP output
	devC = "dev-c" // not reachable
)

func node(id, vd, kind, label string) path.Node {
	return path.Node{Entity: path.EntityRef{EntityID: id, VDCMID: vd, Kind: kind, Label: label}, Role: path.RoleMain, Active: true, Health: path.HealthOK}
}

func member(id, vd string, kind vdcm.Kind, attrs map[string]any) path.Member {
	return path.Member{ID: id, VDCMID: vd, Kind: kind, NativeID: "n-" + id, Attrs: attrs}
}

// labPath: stage 1 on dev-a (Xgress in -> Xgress out), stage 2 on dev-b (SRT in -> HTTP out), stage 3 on
// dev-c (unreachable).
func labPath() (path.Stored, Facts) {
	g := path.Graph{Stages: []path.Stage{
		{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: devA, Name: "Gateway A", Reachable: true}, Leg: path.LegMain, Active: true,
			Inputs:  []path.Node{node("a-src", devA, "source", "IN 233.1.1.1:5000")},
			Blocks:  []path.Block{{ID: "blk", Type: path.BlockTranscode}},
			Outputs: []path.Node{node("a-ots", devA, "output_ts", "OUT 234.1.1.1:6000")}}}},
		{Index: 2, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: devB, Name: "Gateway B", Reachable: true}, Leg: path.LegMain, Active: true,
			Inputs:  []path.Node{node("b-src", devB, "source", "IN srt")},
			Outputs: []path.Node{node("b-http", devB, "output_ts", "OUT http"), node("b-ltts", devB, "output_ltts", "OUT loop")}}}},
		{Index: 3, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: devC, Name: "Gateway C", Reachable: false}, Leg: path.LegMain, Active: false,
			Inputs: []path.Node{node("c-src", devC, "source", "IN 235.1.1.1:7000")}}}},
	}}
	f := Facts{
		Members: []path.Member{
			member("a-src", devA, vdcm.KindSource, map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetIp": "233.1.1.1", "targetUdp": float64(5000), "vlanId": float64(0), "sender": "10.0.0.7,10.0.0.8"}),
			member("a-is", devA, vdcm.KindInputService, map[string]any{"serviceId": float64(7)}),
			member("a-ots", devA, vdcm.KindOutputTS, map[string]any{"outputType": "XGRESS", "interface": "Data2", "targetIp": "234.1.1.1", "targetUdp": float64(6000), "vlanId": float64(100)}),
			member("a-os", devA, vdcm.KindOutputService, map[string]any{"sid": float64(7)}),
			member("b-src", devB, vdcm.KindSource, map[string]any{"inputType": "SRT", "targetUdp": float64(26000)}),
			member("b-http", devB, vdcm.KindOutputTS, map[string]any{"outputType": "HTTP"}),
			member("b-ltts", devB, vdcm.KindOutputLTTS, map[string]any{"outputType": "XGRESS"}),
			member("c-src", devC, vdcm.KindSource, map[string]any{"inputType": "XGRESS", "interface": "Data1", "targetIp": "235.1.1.1", "targetUdp": float64(7000)}),
		},
		Edges: []path.DeviceEdge{
			{From: "a-src", To: "a-is", Kind: vdcm.EdgeContains},
			{From: "a-ots", To: "a-os", Kind: vdcm.EdgeContains},
		},
	}
	return path.Stored{ServiceID: "svc-1", Version: 4, ComputedAt: time.Unix(0, 0), Graph: g}, f
}

type fakePaths struct {
	mu    sync.Mutex
	st    path.Stored
	facts Facts
	calls int
}

func (p *fakePaths) Current(_ context.Context, id string) (path.Stored, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if id != p.st.ServiceID {
		return path.Stored{}, path.ErrNoService
	}
	return p.st, nil
}

func (p *fakePaths) Facts(context.Context, string) (Facts, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.facts, nil
}

type rig struct {
	t     *testing.T
	svc   *Service
	clock *clock.Fake
	paths *fakePaths
	devs  map[string]*fakeDevice
	cfg   atomic.Pointer[appsettings.Thumbnails]
	// opened counts reader requests per vDCM.
	opened sync.Map
}

// newRig builds a service over fake devices for dev-a and dev-b (dev-c has none: it is unreachable).
func newRig(t *testing.T, lim Limits) *rig {
	t.Helper()
	st, f := labPath()
	r := &rig{t: t, clock: clock.NewFake(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)), paths: &fakePaths{st: st, facts: f},
		devs: map[string]*fakeDevice{devA: newDevice(t), devB: newDevice(t)}}
	def := appsettings.DefaultThumbnails()
	r.cfg.Store(&def)
	clients := map[string]*vdcm.Client{}
	for id, d := range r.devs {
		clients[id] = d.client(t)
	}
	r.svc = &Service{
		Paths: r.paths, Facts: r.paths, Limits: lim, Clock: r.clock,
		Settings: func(context.Context) (appsettings.Thumbnails, error) { return *r.cfg.Load(), nil },
		Readers: func(_ context.Context, id string) (Reader, error) {
			c, ok := clients[id]
			if !ok {
				return nil, fmt.Errorf("%w: no such device", vdcm.ErrUnreachable)
			}
			return c, nil
		},
	}
	return r
}

func (r *rig) setting(f func(*appsettings.Thumbnails)) {
	v := *r.cfg.Load()
	f(&v)
	r.cfg.Store(&v)
	r.clock.Advance(time.Minute) // let the service re-read the setting
}

func (r *rig) positions() map[string]Position {
	r.t.Helper()
	l, err := r.svc.Positions(context.Background(), "svc-1")
	if err != nil {
		r.t.Fatal(err)
	}
	m := map[string]Position{}
	for _, p := range l.Positions {
		m[p.ID] = p
	}
	return m
}

func totalThumbs(r *rig) int {
	n := 0
	for _, d := range r.devs {
		n += int(d.thumbs.Load())
	}
	return n
}

type settingsAlias = appsettings.Thumbnails

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
