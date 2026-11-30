package hostid

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

func TestCanon(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"VDCM-A.Example.COM", "vdcm-a.example.com", true},
		{"vdcm-a.example.com.", "vdcm-a.example.com", true},
		{"  host  ", "host", true},
		{"[2001:DB8::1]", "2001:db8::1", true},
		{"2001:0db8:0:0:0:0:0:1", "2001:db8::1", true},
		{"::ffff:192.168.0.1", "192.168.0.1", true},
		{"192.0.2.071", "192.0.2.71", true}, // decimal, not octal
		{"233.31.1.011", "233.31.1.11", true},
		{"fe80::1%eth0", "fe80::1", true},
		{"bücher.example", "xn--bcher-kva.example", true},
		{"BÜCHER.example.", "xn--bcher-kva.example", true},
		{"", "", false},
		{"a b", "", false},
		{"user@host", "", false},
		{"host/path", "", false},
		{"host?x=1", "", false},
		{"host:80", "", false},
		{"1.2.3.4:80", "", false},
		{"-bad.example", "", false},
		{"a..b", "", false},
		{"300.1.1.1", "300.1.1.1", false},
	}
	for _, c := range cases {
		got, ok := Canon(c.in)
		if ok != c.ok || (ok && got.Text != c.want) {
			t.Errorf("Canon(%q) = %q, %v; want %q, %v", c.in, got.Text, ok, c.want, c.ok)
		}
	}
	if h, _ := Canon("localhost"); !h.Local() || !h.Loopback {
		t.Error("localhost is loopback")
	}
	if h, _ := Canon("127.0.0.5"); !h.Local() {
		t.Error("127/8 is loopback")
	}
	if h, _ := Canon("0.0.0.0"); !h.Local() || !h.Unspecified {
		t.Error("0.0.0.0 is unspecified")
	}
	if h, _ := Canon("::"); !h.Unspecified {
		t.Error(":: is unspecified")
	}
	if h, _ := Canon("fe80::200:5eff:fe03:72ce"); !h.LinkLocal {
		t.Error("fe80 is link-local")
	}
	if h, _ := Canon("233.1.1.1"); !h.Multicast {
		t.Error("multicast")
	}
	if Text("not a host") != "not a host" || Key("HOST.") != "host" {
		t.Error("Text and Key")
	}
}

func TestSplitHostPort(t *testing.T) {
	for _, c := range []struct {
		in  string
		h   string
		p   int
		has bool
	}{
		{"host:80", "host", 80, true}, {"[::1]:9", "::1", 9, true}, {"1.2.3.4", "1.2.3.4", 0, false}, {"host", "host", 0, false},
		{"host:0", "host", 0, true}, {"host:x", "host", 0, true}, {"[::1]", "::1", 0, false}, {"::1", "::1", 0, false},
	} {
		h, p, has := SplitHostPort(c.in)
		if h != c.h || p != c.p || has != c.has {
			t.Errorf("SplitHostPort(%q) = %q %d %v", c.in, h, p, has)
		}
	}
	if JoinHostPort("::1", 5) != "[::1]:5" || JoinHostPort("a", 5) != "a:5" {
		t.Error("JoinHostPort")
	}
}

func TestSplitKey(t *testing.T) {
	for _, c := range []struct {
		typ, val string
		attrs    map[string]string
		host     string
		port     int
		ok       bool
		rebuilt  string
	}{
		{"srt", "srt:a.example:10000", nil, "a.example", 10000, true, "srt:10.0.0.1:10000"},
		{"srt", "srt:[2001:db8::18e]:7900", nil, "2001:db8::18e", 7900, true, "srt:10.0.0.1:7900"},
		{"rist", "rist:1.2.3.4:5", nil, "1.2.3.4", 5, true, "rist:10.0.0.1:5"},
		{"udp", "udp:233.1.1.1:5000%12", nil, "233.1.1.1", 5000, true, "udp:10.0.0.1:5000%12"},
		{"udp", "udp:233.1.1.1:5000", nil, "233.1.1.1", 5000, true, "udp:10.0.0.1:5000"},
		{"zixi", "zixi:b.example:2077/stream", nil, "b.example", 2077, true, "zixi:10.0.0.1:2077/stream"},
		{"zixi", "zixi:stream", nil, "", 0, false, ""},
		{"rtmp", "rtmp:a.example/live/key", nil, "a.example", 0, true, "rtmp:10.0.0.1/live/key"},
		{"rtmp", "rtmp:a.example:1936/live/key", nil, "a.example", 1936, true, "rtmp:10.0.0.1:1936/live/key"},
		{"rtmp", "rtmp:key", map[string]string{"form": "stream_key"}, "", 0, false, ""},
		{"http_ts", "http_ts:http://localhost:8091/delta/x", nil, "localhost", 8091, true, "http_ts:http://10.0.0.1:8091/delta/x"},
		{"http_ts", "http_ts:https://h.example/p?q=1", nil, "h.example", 0, true, "http_ts:https://10.0.0.1/p?q=1"},
		{"abr_url", "abr_url:https://h.example:8443/a.mpd", nil, "h.example", 8443, true, "abr_url:https://10.0.0.1:8443/a.mpd"},
		{"srt", "udp:x:1", nil, "", 0, false, ""},
		{"channel_id", "channel_id:x", nil, "", 0, false, ""},
	} {
		p, ok := SplitKey(c.typ, c.val, c.attrs)
		if ok != c.ok {
			t.Errorf("SplitKey(%s) ok=%v", c.val, ok)
			continue
		}
		if !ok {
			continue
		}
		if p.Host != c.host || p.PortNum != c.port || p.Value("10.0.0.1") != c.rebuilt {
			t.Errorf("SplitKey(%s) = %+v rebuilt %q", c.val, p, p.Value("10.0.0.1"))
		}
		if p.Value(p.Host) != c.val {
			t.Errorf("SplitKey(%s): the value does not round trip: %q", c.val, p.Value(p.Host))
		}
	}
}

func devs() []Device {
	return []Device{
		{ID: "east", Host: "vdcm-gw-us-east.proj.cloud.example.io", Names: []string{"vdcm-gw-us-east.proj"}, Addrs: []string{"192.0.2.71", "fe80::1", "10.1.1.1"}},
		{ID: "west", Host: "VDCM-GW-US-WEST.proj.cloud.example.io.", Addrs: []string{"198.51.100.17", "fe80::1"}},
		{ID: "ip", Host: "10.9.9.9", Addrs: nil},
		{ID: "dupA", Host: "dup-a.example", Addrs: []string{"172.16.0.5"}},
		{ID: "dupB", Host: "dup-b.example", Addrs: []string{"172.16.0.5"}},
	}
}

func TestOwners(t *testing.T) {
	tb := Build(devs(), map[string]Resolution{
		"public.example":  {Addrs: []string{"192.0.2.71"}, State: StateOK},
		"two.example":     {Addrs: []string{"192.0.2.71", "198.51.100.17"}, State: StateOK},
		"gone.example":    {State: StateNegative},
		"stale.example":   {Addrs: []string{"198.51.100.17"}, State: StateStale},
		"pending.example": {State: StatePending},
		"alien.example":   {Addrs: []string{"203.0.113.9"}, State: StateOK},
	})
	check := func(host string, want []string, via string) {
		t.Helper()
		o := tb.OwnerOf(host)
		if !reflect.DeepEqual(o.Devices, want) || (via != "" && o.Via != via) {
			t.Errorf("OwnerOf(%q) = %+v; want %v via %s", host, o, want, via)
		}
	}
	check("192.0.2.71", []string{"east"}, ViaIP)
	check("198.51.100.17", []string{"west"}, ViaIP)
	check("10.9.9.9", []string{"ip"}, ViaIP) // a registered IP is the device's address
	check("172.16.0.5", []string{"dupA", "dupB"}, ViaIP)
	check("fe80::1", nil, "") // link-local never owns
	check("vdcm-gw-us-east.proj.cloud.example.io", []string{"east"}, ViaRegistered)
	check("VDCM-GW-US-EAST.proj.cloud.example.io.", []string{"east"}, ViaRegistered)
	check("vdcm-gw-us-west.proj.cloud.example.io", []string{"west"}, ViaRegistered)
	check("vdcm-gw-us-east.proj", []string{"east"}, ViaAlias)
	check("public.example", []string{"east"}, ViaDNS)
	check("two.example", []string{"east", "west"}, ViaDNS)
	check("stale.example", []string{"west"}, ViaDNS)
	check("gone.example", nil, "")
	check("pending.example", nil, "")
	check("alien.example", nil, "")
	check("localhost", nil, "")
	check("127.0.0.1", nil, "")
	check("nonsense host", nil, "")
	if tb.OwnerOf("172.16.0.5").Unique() != "" || tb.OwnerOf("192.0.2.71").Unique() != "east" {
		t.Error("Unique")
	}
	// A short name is the first label of a registered FQDN, when it is unique.
	check("vdcm-gw-us-east", []string{"east"}, ViaShort)
}

func TestForms(t *testing.T) {
	tb := Build(devs(), map[string]Resolution{"public.example": {Addrs: []string{"203.0.113.9"}, State: StateOK}, "gone.example": {State: StateNegative}})
	addrs := func(fs []Form) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Addr)
		}
		return out
	}
	if got := addrs(tb.Forms("vdcm-gw-us-east.proj.cloud.example.io", "")); !reflect.DeepEqual(got, []string{"10.1.1.1", "192.0.2.71"}) {
		t.Errorf("a registered name stands for every (non link-local) address of the device: %v", got)
	}
	if got := addrs(tb.Forms("public.example", "")); !reflect.DeepEqual(got, []string{"203.0.113.9"}) {
		t.Errorf("a resolved name: %v", got)
	}
	if got := tb.Forms("gone.example", ""); got != nil {
		t.Errorf("an unresolved name stands for nothing: %v", got)
	}
	if got := tb.Forms("192.0.2.71", ""); got != nil {
		t.Errorf("an IP stands for itself only: %v", got)
	}
	if got := addrs(tb.Forms("localhost", "west")); !reflect.DeepEqual(got, []string{"198.51.100.17"}) {
		t.Errorf("a loopback host stands for the device's own addresses: %v", got)
	}
	if got := tb.Forms("localhost", "nobody"); got != nil {
		t.Errorf("a loopback host on an unknown device: %v", got)
	}
	// Two devices with the same name: both are the answer, deterministically.
	dup := Build([]Device{{ID: "b", Host: "same.example", Addrs: []string{"10.0.0.2"}}, {ID: "a", Host: "same.example", Addrs: []string{"10.0.0.1"}}}, nil)
	if got := addrs(dup.Forms("same.example", "")); !reflect.DeepEqual(got, []string{"10.0.0.1", "10.0.0.2"}) {
		t.Errorf("duplicate name: %v", got)
	}
	e := tb.Explain("vdcm-gw-us-east.proj.cloud.example.io.")
	if e.Kind != "name" || e.Via != ViaRegistered || len(e.Devices) != 1 || e.Devices[0] != "east" {
		t.Errorf("Explain: %+v", e)
	}
	if e := tb.Explain("gone.example"); e.State != StateNegative || len(e.Notes) == 0 {
		t.Errorf("Explain unresolved: %+v", e)
	}
	if e := tb.Explain("a b"); e.Kind != "invalid" {
		t.Errorf("Explain invalid: %+v", e)
	}
}

func TestBuildIsOrderIndependent(t *testing.T) {
	a := Build(devs(), nil)
	d := devs()
	for i, j := 0, len(d)-1; i < j; i, j = i+1, j-1 {
		d[i], d[j] = d[j], d[i]
	}
	b := Build(d, nil)
	for _, h := range []string{"192.0.2.71", "172.16.0.5", "vdcm-gw-us-east.proj", "vdcm-gw-us-east", "10.9.9.9"} {
		if !reflect.DeepEqual(a.OwnerOf(h), b.OwnerOf(h)) || !reflect.DeepEqual(a.Forms(h, "east"), b.Forms(h, "east")) {
			t.Errorf("%s differs with the order of the devices", h)
		}
	}
}

func TestDigest(t *testing.T) {
	a := map[string]Resolution{"x": {Addrs: []string{"1.1.1.1", "2.2.2.2"}, State: StateOK}, "y": {State: StateNegative}}
	b := map[string]Resolution{"y": {State: StatePending}, "x": {Addrs: []string{"2.2.2.2", "1.1.1.1"}, State: StateStale}}
	if Digest(a, nil) != Digest(b, nil) || Digest(a, nil) == "" || Digest(nil, nil) != "" {
		t.Error("equal usable answers, equal digests, whatever the state, the order and the entries that have none")
	}
	b["x"] = Resolution{Addrs: []string{"2.2.2.2"}, State: StateOK}
	if Digest(a, nil) == Digest(b, nil) {
		t.Error("different answers, different digests")
	}
}

// S2 of an internal note that is not part of this repository: only what a device can be reached by moves the digest.
func TestDigestIgnoresWhatNoDeviceCanMatch(t *testing.T) {
	devs := []Device{{ID: "a", Host: "gw.example.com", Addrs: []string{"10.0.0.1"}}}
	dns := map[string]Resolution{
		"gw.example.com":  {Addrs: []string{"203.0.113.10"}, State: StateOK},
		"cdn.example.net": {Addrs: []string{"198.51.100.1"}, State: StateOK},
		"other.example":   {Addrs: []string{"10.0.0.1", "198.51.100.9"}, State: StateOK},
	}
	rel := RelevanceOf(devs, dns)
	base := Digest(dns, rel)
	if base == "" {
		t.Fatal("no digest")
	}
	rot := map[string]Resolution{}
	for k, v := range dns {
		rot[k] = v
	}
	rot["cdn.example.net"] = Resolution{Addrs: []string{"198.51.100.2", "198.51.100.3"}, State: StateOK}
	rot["other.example"] = Resolution{Addrs: []string{"10.0.0.1", "198.51.100.77"}, State: StateOK}
	if Digest(rot, rel) != base {
		t.Error("a rotating CDN name, or the unowned addresses of a name, moved the digest")
	}
	rot["gw.example.com"] = Resolution{Addrs: []string{"203.0.113.11"}, State: StateOK}
	if Digest(rot, rel) == base {
		t.Error("the answer of a name a device is registered under must move it")
	}
	// A name that starts to resolve to an address a device owns matters.
	rot2 := map[string]Resolution{"gw.example.com": dns["gw.example.com"], "new.example": {Addrs: []string{"10.0.0.1"}, State: StateOK}}
	if Digest(rot2, rel) == Digest(map[string]Resolution{"gw.example.com": dns["gw.example.com"]}, rel) {
		t.Error("a name that resolves to an owned address must move it")
	}
}

// ---- resolver with a fake DNS -------------------------------------------------------------------------------------------

type fakeDNS struct {
	mu    sync.Mutex
	ans   map[string][]string
	err   map[string]error
	calls map[string]int
	delay time.Duration
}

func (f *fakeDNS) lookup(ctx context.Context, h string) ([]string, error) {
	f.mu.Lock()
	f.calls[h]++
	a, e, d := f.ans[h], f.err[h], f.delay
	f.mu.Unlock()
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if e != nil {
		return nil, e
	}
	return a, nil
}

func (f *fakeDNS) set(h string, a ...string) {
	f.mu.Lock()
	f.ans[h], f.err[h] = a, nil
	f.mu.Unlock()
}
func (f *fakeDNS) fail(h string)  { f.mu.Lock(); f.err[h] = errors.New("servfail"); f.mu.Unlock() }
func (f *fakeDNS) n(h string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[h] }

func newRes() (*Resolver, *fakeDNS, *clock.Fake) {
	f := &fakeDNS{ans: map[string][]string{}, err: map[string]error{}, calls: map[string]int{}}
	clk := clock.NewFake(time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC))
	return &Resolver{Lookup: f.lookup, Clock: clk}, f, clk
}

func TestResolverPositiveNegativeAndStale(t *testing.T) {
	r, dns, clk := newRes()
	ctx := context.Background()
	dns.set("a.example", "10.0.0.1")
	r.Observe([]string{"A.example.", "10.1.1.1", "localhost", "bad host", "b.example"})
	if tb := r.Table(); len(tb) != 2 || tb["a.example"].State != StatePending {
		t.Fatalf("pending before the first lookup, IPs and junk ignored: %+v", tb)
	}
	if !r.Step(ctx) {
		t.Fatal("the first answers change the table")
	}
	tb := r.Table()
	if tb["a.example"].State != StateOK || !reflect.DeepEqual(tb["a.example"].Addrs, []string{"10.0.0.1"}) {
		t.Fatalf("a: %+v", tb["a.example"])
	}
	if tb["b.example"].State != StateNegative {
		t.Fatalf("b does not resolve: %+v", tb["b.example"])
	}
	// Nothing is due before the TTL.
	clk.Advance(20 * time.Second)
	if r.Step(ctx) || dns.n("a.example") != 1 {
		t.Error("answers are cached for the TTL (at least 30 s)")
	}
	// The negative answer is asked again after a minute, the positive after ten.
	clk.Advance(50 * time.Second)
	r.Step(ctx)
	if dns.n("b.example") != 2 || dns.n("a.example") != 1 {
		t.Errorf("negative TTL: a=%d b=%d", dns.n("a.example"), dns.n("b.example"))
	}
	dns.set("b.example", "10.0.0.2")
	clk.Advance(3 * time.Minute) // back-off after two failures is 2 minutes
	if !r.Step(ctx) || r.Table()["b.example"].State != StateOK {
		t.Errorf("b resolves later: %+v", r.Table()["b.example"])
	}
	// The outage: the last good answer stays usable as stale.
	dns.fail("a.example")
	clk.Advance(11 * time.Minute)
	r.Step(ctx)
	if got := r.Table()["a.example"]; got.State != StateStale || !reflect.DeepEqual(got.Addrs, []string{"10.0.0.1"}) {
		t.Errorf("stale-if-error: %+v", got)
	}
	clk.Advance(7 * time.Hour)
	r.Expire()
	r.Step(ctx)
	if got := r.Table()["a.example"]; got.State != StateNegative || len(got.Addrs) != 0 {
		t.Errorf("after StaleFor the answer is gone: %+v", got)
	}
	dns.set("a.example", "10.0.0.1")
	r.Expire()
	r.Step(ctx)
	if got := r.Table()["a.example"]; got.State != StateOK {
		t.Errorf("recovers: %+v", got)
	}
}

func TestResolverAntiFlap(t *testing.T) {
	r, dns, clk := newRes()
	ctx := context.Background()
	var changes atomic.Int32
	r.OnChange = func() { changes.Add(1) }
	dns.set("lb.example", "10.0.0.1")
	r.Observe([]string{"lb.example"})
	r.Step(ctx)
	if changes.Load() != 1 {
		t.Fatalf("changes = %d", changes.Load())
	}
	// One odd answer, then the old one again: nothing changes.
	dns.set("lb.example", "10.0.0.9")
	clk.Advance(11 * time.Minute)
	if r.Step(ctx) {
		t.Error("a single differing answer does not change the table")
	}
	if got := r.Table()["lb.example"].Addrs; !reflect.DeepEqual(got, []string{"10.0.0.1"}) {
		t.Errorf("old answer kept: %v", got)
	}
	dns.set("lb.example", "10.0.0.1")
	clk.Advance(20 * time.Second)
	r.Step(ctx)
	if changes.Load() != 1 {
		t.Errorf("flap changed the table: %d", changes.Load())
	}
	// A real change is seen twice and then taken.
	dns.set("lb.example", "10.0.0.7", "10.0.0.6")
	clk.Advance(11 * time.Minute)
	r.Step(ctx)
	clk.Advance(20 * time.Second)
	if !r.Step(ctx) {
		t.Error("the second sighting takes the change")
	}
	if got := r.Table()["lb.example"].Addrs; !reflect.DeepEqual(got, []string{"10.0.0.6", "10.0.0.7"}) {
		t.Errorf("sorted answer: %v", got)
	}
}

func TestResolverNeverBlocksObserveOrTable(t *testing.T) {
	r, dns, _ := newRes()
	dns.delay = 5 * time.Second
	r.Timeout = 50 * time.Millisecond
	dns.set("slow.example", "10.0.0.1")
	start := time.Now()
	r.Observe([]string{"slow.example"})
	_ = r.Table()
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("Observe and Table wait for DNS")
	}
	// A lookup that times out is a failure, not a hang.
	start = time.Now()
	r.Step(context.Background())
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("a lookup is bounded by its timeout, took %v", d)
	}
	if got := r.Table()["slow.example"].State; got != StateNegative {
		t.Errorf("timeout is a failed lookup: %s", got)
	}
}

func TestResolverBounds(t *testing.T) {
	r, dns, _ := newRes()
	r.MaxNames, r.Workers = 3, 2
	var names []string
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		names = append(names, n+".example")
		dns.set(n+".example", "10.0.0.1")
	}
	r.Observe(names)
	if len(r.Table()) != 3 {
		t.Errorf("MaxNames: %d", len(r.Table()))
	}
	var maxIn, in atomic.Int32
	r.Lookup = func(ctx context.Context, h string) ([]string, error) {
		n := in.Add(1)
		for {
			m := maxIn.Load()
			if n <= m || maxIn.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		in.Add(-1)
		return []string{"10.0.0.1"}, nil
	}
	r.Step(context.Background())
	if maxIn.Load() > 2 {
		t.Errorf("Workers: %d lookups at once", maxIn.Load())
	}
}

func TestResolverConcurrent(t *testing.T) {
	r, dns, clk := newRes()
	dns.set("x.example", "10.0.0.1")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				r.Observe([]string{"x.example", "y.example"})
				_ = r.Table()
				if j%10 == 0 {
					r.Step(context.Background())
					clk.Advance(time.Minute)
				}
			}
		}()
	}
	wg.Wait()
}

func TestNamesIn(t *testing.T) {
	got := NamesIn([]string{"B.example.", "a.example", "1.2.3.4", "localhost", "b.example", "bad host", "[::1]"})
	if !reflect.DeepEqual(got, []string{"a.example", "b.example"}) {
		t.Errorf("%v", got)
	}
}

func TestDNSOfADevicesOwnNameIsItsAddress(t *testing.T) {
	d := []Device{
		{ID: "gw", Host: "gw.cloud.example", Addrs: []string{"192.0.2.71"}},
		{ID: "o1", Host: "o1.example"}, {ID: "o2", Host: "o2.example"},
	}
	tb := Build(d, map[string]Resolution{
		"gw.cloud.example": {Addrs: []string{"203.0.113.10"}, State: StateOK},
		"o1.example":       {Addrs: []string{"203.0.113.50"}, State: StateOK},
		"o2.example":       {Addrs: []string{"203.0.113.50"}, State: StateStale},
	})
	if got := tb.OwnerOf("203.0.113.10"); !reflect.DeepEqual(got.Devices, []string{"gw"}) {
		t.Errorf("the public address of a gateway is its own: %+v", got)
	}
	if got := tb.OwnerOf("203.0.113.50"); got.Unique() != "" || len(got.Devices) != 2 {
		t.Errorf("a virtual address belongs to both and so to neither alone: %+v", got)
	}
	var fs []string
	for _, f := range tb.Forms("gw.cloud.example", "") {
		fs = append(fs, f.Addr)
	}
	if !reflect.DeepEqual(fs, []string{"192.0.2.71", "203.0.113.10"}) {
		t.Errorf("forms: %v", fs)
	}
}

// S2: one failed lookup between two good ones changes nothing the correlation computes.
func TestResolverTransientFailureDoesNotTellAnyone(t *testing.T) {
	r, dns, clk := newRes()
	var changes atomic.Int32
	r.OnChange = func() { changes.Add(1) }
	dns.set("gw.example", "10.0.0.1")
	r.Observe([]string{"gw.example"})
	r.Step(context.Background())
	if changes.Load() != 1 {
		t.Fatalf("first answer: %d", changes.Load())
	}
	before := Digest(r.Table(), nil)
	dns.fail("gw.example")
	clk.Advance(11 * time.Minute)
	r.Step(context.Background()) // ok -> stale
	dns.set("gw.example", "10.0.0.1")
	clk.Advance(2 * time.Minute)
	r.Step(context.Background()) // stale -> ok
	if changes.Load() != 1 || Digest(r.Table(), nil) != before {
		t.Fatalf("a failed lookup in between told the engine: %d changes", changes.Load())
	}
	// A name that never resolved and keeps failing is silent too (pending -> negative).
	r.Observe([]string{"nope.example"})
	r.Step(context.Background())
	if changes.Load() != 1 {
		t.Fatalf("a negative answer told the engine: %d", changes.Load())
	}
}

// S8: a round-robin name keeps changing its answer; the table must not keep the first one for ever.
func TestResolverRotatingNameBecomesTheUnion(t *testing.T) {
	r, dns, clk := newRes()
	dns.set("rr.example", "10.0.0.1")
	r.Observe([]string{"rr.example"})
	r.Step(context.Background())
	clk.Advance(11 * time.Minute) // the first answer expires
	answers := [][]string{{"10.0.0.2"}, {"10.0.0.3"}, {"10.0.0.4"}, {"10.0.0.2"}, {"10.0.0.5"}}
	for _, a := range answers {
		dns.set("rr.example", a...)
		clk.Advance(20 * time.Second)
		r.Step(context.Background())
	}
	got := r.Table()["rr.example"].Addrs
	for _, want := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Fatalf("the union misses %s: %v", want, got)
		}
	}
	// Once rotating, an answer inside the union changes nothing and the digest is stable.
	var changes atomic.Int32
	r.OnChange = func() { changes.Add(1) }
	before := Digest(r.Table(), nil)
	dns.set("rr.example", "10.0.0.2")
	clk.Advance(11 * time.Minute)
	r.Step(context.Background())
	if changes.Load() != 0 || Digest(r.Table(), nil) != before {
		t.Fatalf("an answer inside the union moved the table")
	}
}

// S8: the answers of a large table are applied and announced per chunk.
func TestResolverAnnouncesPerChunk(t *testing.T) {
	r, dns, _ := newRes()
	r.Chunk = 3
	var names []string
	for i := 0; i < 8; i++ {
		n := fmt.Sprintf("h%d.example", i)
		names = append(names, n)
		dns.set(n, fmt.Sprintf("10.0.0.%d", i+1))
	}
	r.Observe(names)
	var calls atomic.Int32
	r.OnChange = func() { calls.Add(1) }
	r.Step(context.Background())
	if calls.Load() != 3 { // 3 + 3 + 2
		t.Fatalf("OnChange %d times for 8 names in chunks of 3, want 3", calls.Load())
	}
}
