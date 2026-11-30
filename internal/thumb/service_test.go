package thumb

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
)

func fastLimits() Limits {
	return Limits{FetchTimeout: 2 * time.Second, PerDeviceRate: 1000, MinFresh: time.Second}
}

func wantReason(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("err = %v, want reason %s", err, code)
	}
}

func TestPositionsAvailabilityAndReasons(t *testing.T) {
	r := newRig(t, fastLimits())
	pos := r.positions()
	want := map[string]struct {
		supported bool
		reason    string
		scope     string
		side      string
		stage     int
	}{
		"a-src":  {true, "", ScopeService, SideInput, 1},
		"a-ots":  {true, "", ScopeService, SideOutput, 1},
		"b-src":  {true, "", ScopeStream, SideInput, 2},
		"b-http": {false, ReasonUnsupportedKind, ScopeStream, SideOutput, 2},
		"b-ltts": {false, ReasonUnsupportedKind, ScopeStream, SideOutput, 2},
		"c-src":  {false, ReasonDeviceUnreachable, ScopeStream, SideInput, 3},
	}
	if len(pos) != len(want) {
		t.Fatalf("%d positions, want %d: %+v", len(pos), len(want), pos)
	}
	for id, w := range want {
		p, ok := pos[id]
		if !ok {
			t.Fatalf("no position %s", id)
		}
		if p.Supported != w.supported || p.Reason != w.reason || p.Scope != w.scope || p.Side != w.side || p.Stage != w.stage {
			t.Errorf("%s = %+v, want %+v", id, p, w)
		}
		if !w.supported && p.ReasonText == "" {
			t.Errorf("%s has a reason but no text", id)
		}
	}
	if got := len(r.devs[devA].thumbRequests()) + len(r.devs[devB].thumbRequests()); got != 0 {
		t.Errorf("listing the positions took %d pictures", got)
	}
}

func TestEveryDeviceRequestCarriesRuntime(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.ipMode = "SourceIP_IP_UDP" })
	ctx := context.Background()
	for _, id := range []string{"a-src", "a-ots", "b-src"} {
		if _, err := r.svc.Image(ctx, "svc-1", id, false); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	// The exact queries, in the order the vDCM documentation lists the parameters. This is the
	// test that fails when a request goes out without runtime=true.
	wantA := map[string]bool{
		"stage=input&data-interface=Data1&ip=233.1.1.1&udp=5000&sourceIp=10.0.0.7&sid=7&runtime=true": true,
		"stage=output&data-interface=Data2&ip=234.1.1.1&udp=6000&vlanId=100&sid=7&runtime=true":       true,
	}
	for _, q := range r.devs[devA].queries() {
		if !wantA[q] {
			t.Errorf("device A got an unexpected query %q", q)
		}
		delete(wantA, q)
	}
	if len(wantA) != 0 {
		t.Errorf("device A never saw %v", wantA)
	}
	qb := r.devs[devB].queries()
	if len(qb) != 1 || qb[0] != "stage=input&data-interface=Local&ip=0.0.0.0&udp=26000&runtime=true" {
		t.Errorf("device B got %q", qb)
	}
	for id, d := range r.devs {
		for _, req := range d.thumbRequests() {
			if v, ok := req.URL.Query()["runtime"]; !ok || len(v) != 1 || v[0] != "true" {
				t.Errorf("%s: request %s has no runtime=true", id, req.URL)
			}
			if req.Method != http.MethodGet {
				t.Errorf("%s: %s %s", id, req.Method, req.URL)
			}
		}
	}
}

func TestSourceIPIsLeftOutInIPUDPMode(t *testing.T) {
	r := newRig(t, fastLimits())
	if _, err := r.svc.Image(context.Background(), "svc-1", "a-src", false); err != nil {
		t.Fatal(err)
	}
	q := r.devs[devA].queries()
	if len(q) != 1 || strings.Contains(q[0], "sourceIp") {
		t.Errorf("IP_UDP mode must not send sourceIp: %q", q)
	}
}

func TestOnlyReadsReachTheDevice(t *testing.T) {
	r := newRig(t, fastLimits())
	for _, id := range []string{"a-src", "a-ots", "b-src"} {
		if _, err := r.svc.Image(context.Background(), "svc-1", id, false); err != nil {
			t.Fatal(err)
		}
	}
	for id, d := range r.devs {
		d.mu.Lock()
		for _, a := range d.all {
			if !strings.HasPrefix(a, "GET ") && a != "POST /api/authenticate" {
				t.Errorf("%s received %q", id, a)
			}
		}
		d.mu.Unlock()
	}
}

func TestCoalescingManyViewersOneCapture(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.delay = 150 * time.Millisecond })
	const viewers = 40
	var wg sync.WaitGroup
	errs := make(chan error, viewers)
	start := make(chan struct{})
	for i := 0; i < viewers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f, err := r.svc.Image(context.Background(), "svc-1", "a-src", false)
			if err == nil && len(f.Data) == 0 {
				err = errors.New("empty picture")
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Fatalf("%d viewers made %d captures, want 1", viewers, n)
	}
}

func TestOneViewerLeavingDoesNotCancelTheCaptureOfTheOthers(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.delay = 200 * time.Millisecond })
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := r.svc.Image(ctx, "svc-1", "a-src", false)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the viewer that left got %v", err)
		}
	}()
	time.Sleep(50 * time.Millisecond)
	done := make(chan error, 1)
	go func() { _, err := r.svc.Image(context.Background(), "svc-1", "a-src", false); done <- err }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	wg.Wait()
	if err := <-done; err != nil {
		t.Fatalf("the other viewer got %v", err)
	}
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Errorf("%d captures", n)
	}
}

func TestCacheTTLAndForcedRefresh(t *testing.T) {
	r := newRig(t, fastLimits()) // refreshSeconds 5, MinFresh 1 s
	ctx := context.Background()
	get := func(fresh bool) Frame {
		t.Helper()
		f, err := r.svc.Image(ctx, "svc-1", "a-src", fresh)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	f1 := get(false)
	get(false)
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Fatalf("two reads within the TTL made %d captures", n)
	}
	if f1.MaxAge != 5*time.Second || f1.Stale {
		t.Errorf("first frame max-age %v stale %v", f1.MaxAge, f1.Stale)
	}
	r.clock.Advance(500 * time.Millisecond)
	if f := get(true); f.CapturedAt != f1.CapturedAt {
		t.Error("a forced refresh half a second after a capture must not capture again")
	}
	r.clock.Advance(2 * time.Second)
	f3 := get(true)
	if n := r.devs[devA].thumbs.Load(); n != 2 || !f3.CapturedAt.After(f1.CapturedAt) {
		t.Fatalf("a forced refresh after MinFresh made %d captures", n)
	}
	r.clock.Advance(3 * time.Second) // 3 s after the forced capture: still valid
	get(false)
	if n := r.devs[devA].thumbs.Load(); n != 2 {
		t.Fatalf("the cache was not used: %d captures", n)
	}
	r.clock.Advance(3 * time.Second) // past the TTL
	get(false)
	if n := r.devs[devA].thumbs.Load(); n != 3 {
		t.Fatalf("an expired picture was served: %d captures", n)
	}
}

func TestSharedStreamSharesOneCapture(t *testing.T) {
	// Two services that show the same stream of the same device share the picture.
	r := newRig(t, fastLimits())
	r.paths.mu.Lock()
	other := r.paths.st
	other.ServiceID = "svc-2"
	r.paths.mu.Unlock()
	r2 := &fakePaths{st: other, facts: r.paths.facts}
	multi := &multiPaths{by: map[string]*fakePaths{"svc-1": r.paths, "svc-2": r2}}
	r.svc.Paths, r.svc.Facts = multi, multi
	for _, svc := range []string{"svc-1", "svc-2"} {
		if _, err := r.svc.Image(context.Background(), svc, "a-src", false); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Fatalf("%d captures for one stream", n)
	}
}

type multiPaths struct{ by map[string]*fakePaths }

func (m *multiPaths) Current(ctx context.Context, id string) (path.Stored, error) {
	p, ok := m.by[id]
	if !ok {
		return path.Stored{}, path.ErrNoService
	}
	return p.Current(ctx, id)
}

func (m *multiPaths) Facts(ctx context.Context, id string) (Facts, error) {
	return m.by[id].Facts(ctx, id)
}

func TestPerDeviceConcurrencyLimit(t *testing.T) {
	r := newRig(t, fastLimits())
	// Eight inputs on one device.
	st, f := labPath()
	hop := &st.Stages[0].Hops[0]
	hop.Inputs, hop.Outputs = nil, nil
	f.Members = nil
	for i := 0; i < 8; i++ {
		id := "src-" + string(rune('a'+i))
		hop.Inputs = append(hop.Inputs, node(id, devA, "source", id))
		f.Members = append(f.Members, member(id, devA, "source", map[string]any{"inputType": "TSFILE", "targetUdp": float64(25000 + i)}))
	}
	st.Stages = st.Stages[:1]
	r.paths.st, r.paths.facts = st, f
	r.setting(func(s *settingsAlias) { s.MaxPerDevice = 2 })
	r.devs[devA].set(func(d *fakeDevice) { d.delay = 60 * time.Millisecond })

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := r.svc.Image(context.Background(), "svc-1", id, false); err != nil {
				t.Errorf("%s: %v", id, err)
			}
		}("src-" + string(rune('a'+i)))
	}
	wg.Wait()
	if n := r.devs[devA].thumbs.Load(); n != 8 {
		t.Fatalf("%d captures, want 8", n)
	}
	if m := r.devs[devA].max; m > 2 || m < 1 {
		t.Fatalf("the device saw %d captures at once, limit is 2", m)
	}
}

func TestPerDeviceRateLimit(t *testing.T) {
	lim := fastLimits()
	lim.PerDeviceRate = 5 // burst 5, then 5 per second
	r := newRig(t, lim)
	st, f := labPath()
	hop := &st.Stages[0].Hops[0]
	hop.Inputs, hop.Outputs = nil, nil
	f.Members = nil
	for i := 0; i < 8; i++ {
		id := "src-" + string(rune('a'+i))
		hop.Inputs = append(hop.Inputs, node(id, devA, "source", id))
		f.Members = append(f.Members, member(id, devA, "source", map[string]any{"inputType": "TSFILE", "targetUdp": float64(25000 + i)}))
	}
	st.Stages = st.Stages[:1]
	r.paths.st, r.paths.facts = st, f
	begin := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := r.svc.Image(context.Background(), "svc-1", id, false); err != nil {
				t.Errorf("%s: %v", id, err)
			}
		}("src-" + string(rune('a'+i)))
	}
	wg.Wait()
	// 8 captures with a burst of 5: the last three wait for tokens (5/s), so at least ~0.4 s.
	if el := time.Since(begin); el < 400*time.Millisecond {
		t.Errorf("8 captures took %v: the per-second limit did not hold", el)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		set  func(*fakeDevice)
		want string
	}{
		{"device has no picture", func(d *fakeDevice) { d.status = 404 }, ReasonNoVideo},
		{"device failure", func(d *fakeDevice) { d.status = 500 }, ReasonFetchFailed},
		{"device busy", func(d *fakeDevice) { d.status = 429 }, ReasonBusy},
		{"account not allowed", func(d *fakeDevice) { d.status = 403 }, ReasonNotPermitted},
		{"not a picture", func(d *fakeDevice) { d.body = []byte(`{"error":"x"}`) }, ReasonFetchFailed},
		{"too slow", func(d *fakeDevice) { d.delay = 2 * time.Second }, ReasonTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lim := fastLimits()
			lim.FetchTimeout = 300 * time.Millisecond
			r := newRig(t, lim)
			r.devs[devA].set(tc.set)
			_, err := r.svc.Image(context.Background(), "svc-1", "a-src", false)
			wantReason(t, err, tc.want)
		})
	}
}

func TestUnreachableDeviceAndItsOtherPositionsAreLeftAlone(t *testing.T) {
	r := newRig(t, fastLimits())
	// The device is up when the positions are planned and then goes away.
	if _, err := r.svc.Positions(context.Background(), "svc-1"); err != nil {
		t.Fatal(err)
	}
	r.devs[devA].Close()
	_, err := r.svc.Image(context.Background(), "svc-1", "a-src", false)
	wantReason(t, err, ReasonDeviceUnreachable)
	// The other position of that device is not sent into the same timeout.
	begin := time.Now()
	_, err = r.svc.Image(context.Background(), "svc-1", "a-ots", false)
	wantReason(t, err, ReasonDeviceUnreachable)
	if time.Since(begin) > 500*time.Millisecond {
		t.Errorf("the second position waited %v", time.Since(begin))
	}
}

func TestFailedCaptureIsNotRepeatedForEveryViewer(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.status = 500 })
	for i := 0; i < 5; i++ {
		_, err := r.svc.Image(context.Background(), "svc-1", "a-src", false)
		wantReason(t, err, ReasonFetchFailed)
	}
	if n := r.devs[devA].thumbs.Load(); n != 1 {
		t.Fatalf("%d captures for 5 viewers inside the error TTL", n)
	}
	r.clock.Advance(11 * time.Second) // ErrorTTL passed: asked again, and the device has recovered
	r.devs[devA].set(func(d *fakeDevice) { d.status = 200 })
	if _, err := r.svc.Image(context.Background(), "svc-1", "a-src", false); err != nil {
		t.Fatal(err)
	}
	if n := r.devs[devA].thumbs.Load(); n != 2 {
		t.Fatalf("%d captures", n)
	}
}

func TestStaleWhileError(t *testing.T) {
	r := newRig(t, fastLimits())
	ctx := context.Background()
	f1, err := r.svc.Image(ctx, "svc-1", "a-src", false)
	if err != nil {
		t.Fatal(err)
	}
	r.devs[devA].set(func(d *fakeDevice) { d.status = 500 })
	r.clock.Advance(6 * time.Second) // TTL over
	f2, err := r.svc.Image(ctx, "svc-1", "a-src", false)
	if err != nil {
		t.Fatalf("the last good picture should be served: %v", err)
	}
	if !f2.Stale || f2.CapturedAt != f1.CapturedAt || f2.MaxAge != 0 {
		t.Errorf("frame %+v", f2)
	}
	l, _ := r.svc.Positions(ctx, "svc-1")
	var last *Outcome
	for _, p := range l.Positions {
		if p.ID == "a-src" {
			last = p.Last
		}
	}
	if last == nil || last.OK || last.Reason != ReasonFetchFailed {
		t.Errorf("listing should report the failed capture, got %+v", last)
	}
	r.clock.Advance(3 * time.Minute) // older than StaleFor
	_, err = r.svc.Image(ctx, "svc-1", "a-src", false)
	wantReason(t, err, ReasonFetchFailed)
}

func TestKillSwitchSendsNothingToAnyDevice(t *testing.T) {
	r := newRig(t, fastLimits())
	r.setting(func(s *settingsAlias) { s.Enabled = false })
	l, err := r.svc.Positions(context.Background(), "svc-1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Enabled {
		t.Error("listing says enabled")
	}
	for _, p := range l.Positions {
		if p.Supported || (p.Reason != ReasonDisabled && p.Reason != ReasonUnsupportedKind) {
			t.Errorf("%s: %+v", p.ID, p)
		}
	}
	_, err = r.svc.Image(context.Background(), "svc-1", "a-src", false)
	wantReason(t, err, ReasonDisabled)
	for id, d := range r.devs {
		d.mu.Lock()
		n := len(d.all)
		d.mu.Unlock()
		if n != 0 {
			t.Errorf("%s was contacted %d times with the kill switch on", id, n)
		}
	}
}

func TestDeviceWithThumbnailsOffIsNotAsked(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.cfgEnable = false })
	pos := r.positions()
	if p := pos["a-src"]; p.Supported || p.Reason != ReasonDeviceDisabled {
		t.Errorf("a-src = %+v", p)
	}
	if p := pos["b-src"]; !p.Supported {
		t.Errorf("the other device is not affected: %+v", p)
	}
	_, err := r.svc.Image(context.Background(), "svc-1", "a-src", false)
	wantReason(t, err, ReasonDeviceDisabled)
	if n := r.devs[devA].thumbs.Load(); n != 0 {
		t.Errorf("%d pictures asked from a device whose thumbnails are off", n)
	}
}

// The monitor switches the thumbnail service of a device on (internal/readiness): the listing
// must ask the device again at once, not after the five minutes it remembers the switch.
func TestInvalidateDeviceMakesTheNextListingAskAgain(t *testing.T) {
	r := newRig(t, fastLimits())
	r.devs[devA].set(func(d *fakeDevice) { d.cfgEnable = false })
	if p := r.positions()["a-src"]; p.Supported || p.Reason != ReasonDeviceDisabled {
		t.Fatalf("a-src = %+v", p)
	}
	r.devs[devA].set(func(d *fakeDevice) { d.cfgEnable = true })
	r.clock.Advance(20 * time.Second) // the 15 s plan memory ends, the 5 min device memory does not
	if p := r.positions()["a-src"]; p.Supported {
		t.Fatalf("the switch is remembered for five minutes: %+v", p)
	}
	r.svc.InvalidateDevice(devA)
	if p := r.positions()["a-src"]; !p.Supported {
		t.Fatalf("after the invalidation a-src = %+v", p)
	}
	r.svc.InvalidateDevice("no-such-device") // harmless
}

func TestUnreachableHopIsNotContacted(t *testing.T) {
	r := newRig(t, fastLimits())
	_, err := r.svc.Image(context.Background(), "svc-1", "c-src", false)
	wantReason(t, err, ReasonDeviceUnreachable)
}

func TestUnknownServiceAndPosition(t *testing.T) {
	r := newRig(t, fastLimits())
	if _, err := r.svc.Image(context.Background(), "nope", "a-src", false); !errors.Is(err, path.ErrNoService) {
		t.Errorf("unknown service: %v", err)
	}
	if _, err := r.svc.Image(context.Background(), "svc-1", "nope", false); !errors.Is(err, ErrNoPosition) {
		t.Errorf("unknown position: %v", err)
	}
	_, err := r.svc.Image(context.Background(), "svc-1", "b-http", false)
	wantReason(t, err, ReasonUnsupportedKind)
}

func TestPlanIsRememberedBriefly(t *testing.T) {
	r := newRig(t, fastLimits())
	for i := 0; i < 10; i++ {
		r.positions()
	}
	if r.paths.calls != 1 {
		t.Errorf("the path was read %d times for 10 listings", r.paths.calls)
	}
	r.clock.Advance(20 * time.Second)
	r.positions()
	if r.paths.calls != 2 {
		t.Errorf("the path was read %d times after the plan expired", r.paths.calls)
	}
}

func TestCacheIsBounded(t *testing.T) {
	lim := fastLimits()
	lim.CacheEntries = 3
	r := newRig(t, lim)
	st, f := labPath()
	hop := &st.Stages[0].Hops[0]
	hop.Inputs, hop.Outputs = nil, nil
	f.Members = nil
	for i := 0; i < 10; i++ {
		id := "src-" + string(rune('a'+i))
		hop.Inputs = append(hop.Inputs, node(id, devA, "source", id))
		f.Members = append(f.Members, member(id, devA, "source", map[string]any{"inputType": "TSFILE", "targetUdp": float64(25000 + i)}))
	}
	st.Stages = st.Stages[:1]
	r.paths.st, r.paths.facts = st, f
	for i := 0; i < 10; i++ {
		if _, err := r.svc.Image(context.Background(), "svc-1", "src-"+string(rune('a'+i)), false); err != nil {
			t.Fatal(err)
		}
		r.clock.Advance(time.Millisecond)
	}
	r.svc.mu.Lock()
	n := len(r.svc.pics)
	r.svc.mu.Unlock()
	if n > 3 {
		t.Errorf("%d pictures kept, limit 3", n)
	}
}

func TestNothingOfTheDeviceLeaksIntoTheListing(t *testing.T) {
	r := newRig(t, fastLimits())
	l, _ := r.svc.Positions(context.Background(), "svc-1")
	for _, d := range r.devs {
		u, _ := url.Parse(d.URL)
		raw := mustJSON(t, l)
		if strings.Contains(raw, u.Host) || strings.Contains(raw, "guest") || strings.Contains(raw, "runtime") || strings.Contains(raw, "data-interface") {
			t.Errorf("the listing exposes device details: %s", raw)
		}
	}
}
