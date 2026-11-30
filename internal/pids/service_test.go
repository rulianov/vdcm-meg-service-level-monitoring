package pids

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
)

// The exact answer for the owner's example. It is the contract with the page: change it only on purpose.
const goldenStructure = `{
  "entityId": "00000000-0000-0000-0000-0000000000a1", "kind": "source", "side": "input", "label": "label a1", "protocol": "UDP",
  "vdcmId": "dev-a", "vdcmName": "xCoder dev-a", "ts": {"onId": 1, "tsId": 1},
  "readAt": "2026-11-12T12:00:00Z", "cached": false, "stale": false,
  "programs": [{
    "sid": 1, "name": "ULTRA Champions League", "serviceEntityId": "00000000-0000-0000-0000-0000000000a4", "ofThisService": true,
    "pmt": {"pid": 480, "hex": "0x01E0", "pidProperty": null}, "pcr": {"pid": 481, "hex": "0x01E1", "pidProperty": null},
    "streams": [
      {"pid": 480, "hex": "0x01E0", "role": ["pmt"], "streamType": null, "languages": [], "componentTag": null, "scrambled": "unknown",
       "ecm": [], "sourcePid": null, "missingAtInput": null, "pidProperty": null, "alarmIds": []},
      {"pid": 201, "hex": "0x00C9", "role": ["audio"], "streamType": 129, "streamTypeHex": "0x81", "typeText": "Dolby Digital audio (AC-3)",
       "deviceType": "DVB_DolbyDigitalAudio", "languages": [{"code": "eng", "audioType": 0, "audioTypeText": "undefined"}],
       "componentTag": null, "scrambled": "clear", "ecm": [], "sourcePid": null, "missingAtInput": null, "pidProperty": null, "alarmIds": []},
      {"pid": 202, "hex": "0x00CA", "role": ["audio"], "streamType": 129, "streamTypeHex": "0x81", "typeText": "Dolby Digital audio (AC-3)",
       "deviceType": "DVB_DolbyDigitalAudio", "languages": [{"code": "spa", "audioType": 0, "audioTypeText": "undefined"}],
       "componentTag": null, "scrambled": "clear", "ecm": [], "sourcePid": null, "missingAtInput": null, "pidProperty": null, "alarmIds": []},
      {"pid": 481, "hex": "0x01E1", "role": ["pcr", "video"], "streamType": 2, "streamTypeHex": "0x02", "typeText": "MPEG-2 video",
       "deviceType": "MPEG2_Video", "languages": [], "componentTag": 1, "scrambled": "clear", "ecm": [], "sourcePid": null,
       "missingAtInput": null, "pidProperty": null, "alarmIds": []}],
    "ecm": []}],
  "unreferenced": [], "emm": [], "custom": [], "alarms": [], "warnings": []
}`

const goldenBitrates = `{
  "entityId": "00000000-0000-0000-0000-0000000000a1", "kind": "source", "vdcmId": "dev-a", "vdcmName": "xCoder dev-a",
  "observedAt": "2026-11-12T12:00:00Z", "cached": false, "stale": false, "unit": "Mbit/s", "since": "device reset",
  "pids": [
    {"pid": 481, "name": "PCR", "esType": "--", "current": 0, "avg": 0, "min": 0, "max": 0},
    {"pid": 481, "name": "ES", "esType": "MPEG-2 video", "current": 11.223, "avg": 10.644, "min": 7.912, "max": 12.371},
    {"pid": 201, "name": "ES", "esType": "Dolby Digital audio", "current": 0.384, "avg": 0.384, "min": 0.38, "max": 0.39},
    {"pid": 202, "name": "ES", "current": 0.192}],
  "total": {"current": 12, "avg": 11.8, "min": 11, "max": 12.5},
  "stuffing": {"current": 0.4, "avg": 0.4, "min": 0.3, "max": 0.9},
  "warnings": []
}`

func sameJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		var gb, wb bytes.Buffer
		_ = json.Indent(&gb, got, "", "  ")
		wj, _ := json.Marshal(w)
		_ = json.Indent(&wb, wj, "", "  ")
		t.Errorf("answer differs\n got:\n%s\nwant:\n%s", gb.String(), wb.String())
	}
}

func TestStructureAnswerIsTheOwnersExample(t *testing.T) {
	r := newRig(t, fastLimits())
	rec := get(r.mux(), "viewer", pidsURL(idSrc, "serviceId="+svcID))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	sameJSON(t, rec.Body.Bytes(), goldenStructure)
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("a live answer must not be kept by the browser: %q", cc)
	}
	if got := r.dev.requests(); !reflect.DeepEqual(got, []string{"GET /api/v2/Sources/00010000-0000-0009-0000-000000000001/Pids"}) {
		t.Errorf("device requests: %v", got)
	}
}

func TestBitratesAnswer(t *testing.T) {
	r := newRig(t, fastLimits())
	rec := get(r.mux(), "viewer", ratesURL(idSrc))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	sameJSON(t, rec.Body.Bytes(), goldenBitrates)
	if got := r.dev.requests(); !reflect.DeepEqual(got, []string{"GET /api/v2/Sources/00010000-0000-0009-0000-000000000001/Bitrates?includePids=true&includeServices=true&includeServicePids=true"}) {
		t.Errorf("device requests: %v", got)
	}
	// The structure was not asked for: the two reads are independent.
	if len(r.dev.requests()) != 1 {
		t.Errorf("%v", r.dev.requests())
	}
}

func TestEveryKindThatHasAListAsksTheRightPath(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	cases := []struct{ id, path string }{
		{idSrc, "/api/v2/Sources/00010000-0000-0009-0000-000000000001"},
		{idIS, "/api/v2/InputServices/00010000-0000-0009-0000-000100000001"},
		{idOTS, "/api/v2/OutputTSs/ots-1"},
		{idOS, "/api/v2/OutputServices/os-1"},
	}
	for _, tc := range cases {
		if rec := get(mux, "viewer", pidsURL(tc.id)); rec.Code != 200 {
			t.Fatalf("%s: %d %s", tc.id, rec.Code, rec.Body)
		}
		if rec := get(mux, "viewer", ratesURL(tc.id)); rec.Code != 200 {
			t.Fatalf("%s: %d %s", tc.id, rec.Code, rec.Body)
		}
	}
	var want []string
	for _, tc := range cases {
		q := "Bitrates?includePids=true"
		if tc.id == idSrc || tc.id == idOTS { // a TS asks for the three flags the API document names for Sources and OutputTSs
			q = "Bitrates?includePids=true&includeServices=true&includeServicePids=true"
		}
		want = append(want, "GET "+tc.path+"/Pids", "GET "+tc.path+"/"+q)
	}
	if got := r.dev.requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("device requests:\n got  %v\n want %v", got, want)
	}
	if s := decode[Structure](t, get(mux, "viewer", pidsURL(idOTS))); s.Side != SideOutput || s.Kind != "output_ts" {
		t.Errorf("side of an output TS: %+v", s)
	}
	if s := decode[Structure](t, get(mux, "viewer", pidsURL(idIS))); s.Side != SideInput || s.TS != nil {
		t.Errorf("an input service has no TS block: %+v", s)
	}
}

func TestErrors(t *testing.T) {
	type tc struct {
		name   string
		id     string
		setup  func(r *rig)
		status int
		code   string
		reads  int // device reads wanted (-1: do not care)
		limits func(*Limits)
	}
	setStatus := func(s int) func(*rig) {
		return func(r *rig) { r.dev.set(func(d *fakeDevice) { d.status["pids"], d.status["rates"] = s, s }) }
	}
	cases := []tc{
		{name: "unknown entity", id: idMissing, status: 404, code: ReasonNoEntity},
		{name: "not a UUID", id: "not-a-uuid", status: 404, code: ReasonNoEntity},
		{name: "processing service has no list", id: idProc, status: 404, code: ReasonNotSupported},
		{name: "loop-through output has no list", id: idLTTS, status: 404, code: ReasonNotSupported},
		{name: "disabled setting", id: idSrc, setup: func(r *rig) { r.setting(func(p *appsettingsPids) { p.Enabled = false }) }, status: 404, code: ReasonDisabled},
		{name: "device 404", id: idSrc, setup: setStatus(404), status: 404, code: ReasonNotSupported, reads: 1},
		{name: "device 410", id: idSrc, setup: setStatus(410), status: 404, code: ReasonNotSupported, reads: 1},
		{name: "device 405", id: idSrc, setup: setStatus(405), status: 404, code: ReasonNotSupported, reads: 1},
		{name: "device 403 (guest account)", id: idSrc, setup: setStatus(403), status: 502, code: ReasonNotPermitted, reads: 1},
		{name: "device 401 after the re-login", id: idSrc, setup: setStatus(401), status: 502, code: ReasonNotPermitted, reads: 2},
		{name: "device 409", id: idSrc, setup: setStatus(409), status: 502, code: ReasonConflict, reads: 1},
		{name: "device 429", id: idSrc, setup: setStatus(429), status: 429, code: ReasonBusy, reads: 1},
		{name: "device 503", id: idSrc, setup: setStatus(503), status: 429, code: ReasonBusy, reads: 1},
		{name: "device 500", id: idSrc, setup: setStatus(500), status: 502, code: ReasonFetchFailed, reads: 1},
		{name: "device 400", id: idSrc, setup: setStatus(400), status: 502, code: ReasonBadAnswer, reads: 1},
		{name: "device answers text", id: idSrc, setup: func(r *rig) {
			r.dev.set(func(d *fakeDevice) { d.body["pids"], d.body["rates"] = "<html>login</html>", "<html>login</html>" })
		}, status: 502, code: ReasonBadAnswer, reads: 1},
		{name: "device too slow", id: idSrc, setup: func(r *rig) { r.dev.set(func(d *fakeDevice) { d.delay = 3 * time.Second }) },
			status: 504, code: ReasonTimeout, reads: -1, limits: func(l *Limits) { l.FetchTimeout = 150 * time.Millisecond }},
		{name: "device does not answer at all", id: idGone, status: 502, code: ReasonDeviceUnreachable, reads: 0},
		{name: "device disabled in the registry", id: idOff, status: 502, code: ReasonDeviceUnreachable, reads: 0},
		{name: "REST down per the registry", id: idDown, status: 502, code: ReasonDeviceUnreachable, reads: 0},
		{name: "no read credential", id: idNoCred, status: 502, code: ReasonNoCredential, reads: 0},
	}
	for _, c := range cases {
		for _, u := range []func(string, ...string) string{pidsURL, ratesURL} {
			t.Run(c.name+" "+u("x")[len("/api/v1/entities/x"):], func(t *testing.T) {
				lim := fastLimits()
				if c.limits != nil {
					c.limits(&lim)
				}
				r := newRig(t, lim)
				if c.setup != nil {
					c.setup(r)
				}
				rec := get(r.mux(), "viewer", u(c.id))
				if rec.Code != c.status || problemCode(t, rec) != c.code {
					t.Fatalf("%d %s, want %d %s: %s", rec.Code, problemCode(t, rec), c.status, c.code, rec.Body)
				}
				if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
					t.Errorf("content type %q", ct)
				}
				if c.reads >= 0 {
					if got := len(r.dev.requests()); got != c.reads {
						t.Errorf("%d device reads, want %d: %v", got, c.reads, r.dev.requests())
					}
				}
				if c.status == 429 && rec.Header().Get("Retry-After") != "2" {
					t.Errorf("Retry-After %q", rec.Header().Get("Retry-After"))
				}
				if c.code == ReasonNotPermitted && !strings.Contains(rec.Body.String(), "REST user account with read access") {
					t.Errorf("the message must say what is needed: %s", rec.Body)
				}
			})
		}
	}
}

func TestInvalidQuery(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	for _, u := range []string{pidsURL(idSrc, "fresh=2"), pidsURL(idSrc, "fresh=yes"), ratesURL(idSrc, "fresh=x"), pidsURL(idSrc, "serviceId=nope"),
		pidsURL(idSrc, "serviceId='")} {
		if rec := get(mux, "viewer", u); rec.Code != 400 {
			t.Errorf("%s: %d", u, rec.Code)
		}
	}
	for _, u := range []string{pidsURL(idSrc, "fresh=1"), pidsURL(idSrc, "fresh=true"), pidsURL(idSrc, "fresh=0"), pidsURL(idSrc, "fresh=false"),
		ratesURL(idSrc, "fresh=1"), pidsURL(idSrc, "serviceId="+svcID), pidsURL(idSrc, "unknown=1")} {
		if rec := get(mux, "viewer", u); rec.Code != 200 {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body)
		}
	}
	if len(r.dev.requests()) == 0 {
		t.Error("the valid requests reached the device")
	}
}

func TestRoles(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	for _, target := range []string{pidsURL(idSrc), ratesURL(idSrc)} {
		for role, want := range map[string]int{"": 401, "viewer": 200, "operator": 200, "engineer": 200, "admin": 200} {
			if got := get(mux, role, target).Code; got != want {
				t.Errorf("%s as %q: %d, want %d", target, role, got, want)
			}
		}
	}
	// The routes ask for the viewer role and nothing higher.
	g := fakeGuard{min: map[string]auth.Role{}}
	m2 := http.NewServeMux()
	(&Handlers{Service: r.svc, Auth: g}).Register(m2)
	get(m2, "viewer", pidsURL(idSrc))
	get(m2, "viewer", ratesURL(idSrc))
	if g.min["pids"] != auth.RoleViewer || g.min["bitrates"] != auth.RoleViewer {
		t.Errorf("minimum roles: %v", g.min)
	}
	// An anonymous request never reaches a device.
	r2 := newRig(t, fastLimits())
	get(r2.mux(), "", pidsURL(idSrc))
	if len(r2.dev.requests()) != 0 {
		t.Error("anonymous request reached the device")
	}
	// Only GET is routed.
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		req := httptestRequest(m, pidsURL(idSrc))
		rec := serve(mux, req)
		if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
}

func TestCacheHitMissAndFresh(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	read := func(u string) (cached bool) {
		t.Helper()
		rec := get(mux, "viewer", u)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", u, rec.Code, rec.Body)
		}
		var b struct{ Cached, Stale bool }
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		if b.Stale {
			t.Fatal("stale")
		}
		return b.Cached
	}
	// Structure: 30 s.
	if read(pidsURL(idSrc)) {
		t.Fatal("the first read is not cached")
	}
	r.clock.Advance(10 * time.Second)
	if !read(pidsURL(idSrc)) {
		t.Fatal("a viewer 10 s later is served the held answer")
	}
	if n := len(r.dev.requests()); n != 1 {
		t.Fatalf("%d device reads, want 1", n)
	}
	// fresh=1 inside MinFresh of the last read is bounded; after it, it asks the device.
	r.clock.Advance(25 * time.Second) // 35 s after the read: expired
	if read(pidsURL(idSrc)) {
		t.Fatal("after 30 s the device is asked again")
	}
	if n := len(r.dev.requests()); n != 2 {
		t.Fatalf("%d device reads, want 2", n)
	}
	if !read(pidsURL(idSrc, "fresh=1")) {
		t.Fatal("fresh=1 right after a read is bounded by MinFresh (1 s) and served from it")
	}
	r.clock.Advance(1500 * time.Millisecond)
	if read(pidsURL(idSrc, "fresh=1")) {
		t.Fatal("fresh=1 after MinFresh asks the device")
	}
	if n := len(r.dev.requests()); n != 3 {
		t.Fatalf("%d device reads, want 3", n)
	}
	// Bit rates: 5 s, a cache of their own.
	if read(ratesURL(idSrc)) {
		t.Fatal("first bit rate read")
	}
	r.clock.Advance(3 * time.Second)
	if !read(ratesURL(idSrc)) {
		t.Fatal("3 s later the bit rates are held")
	}
	r.clock.Advance(3 * time.Second)
	if read(ratesURL(idSrc)) {
		t.Fatal("6 s later the bit rates are read again")
	}
	if n := len(r.dev.requests()); n != 5 {
		t.Fatalf("%d device reads, want 5: %v", n, r.dev.requests())
	}
	// The structure is still held at that moment (7.5 s after its last read): the bit rate refresh did not touch it.
	if !read(pidsURL(idSrc)) {
		t.Fatal("a bit rate refresh must not refresh the structure")
	}
	// Another entity has its own entry.
	if read(pidsURL(idSrc2)) {
		t.Fatal("another entity is not served from this one's answer")
	}
}

func TestStaleOnError(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	first := decode[Structure](t, get(mux, "viewer", pidsURL(idSrc)))
	r.dev.set(func(d *fakeDevice) { d.status["pids"] = 500 })
	r.clock.Advance(40 * time.Second)
	rec := get(mux, "viewer", pidsURL(idSrc))
	if rec.Code != 200 {
		t.Fatalf("the last good answer is served when the read fails: %d %s", rec.Code, rec.Body)
	}
	s := decode[Structure](t, rec)
	if !s.Stale || !s.ReadAt.Equal(first.ReadAt) || len(s.Programs) != 1 {
		t.Fatalf("stale %v readAt %v (first %v)", s.Stale, s.ReadAt, first.ReadAt)
	}
	n := len(r.dev.requests())
	// A failed read is not repeated for every viewer within ErrorTTL (10 s).
	r.clock.Advance(5 * time.Second)
	if s := decode[Structure](t, get(mux, "viewer", pidsURL(idSrc))); !s.Stale {
		t.Fatal("still stale")
	}
	if got := len(r.dev.requests()); got != n {
		t.Fatalf("the failing device was asked again within the back-off: %d, was %d", got, n)
	}
	// After ErrorTTL it is asked again; the device recovers and the answer is fresh.
	r.dev.set(func(d *fakeDevice) { d.status["pids"] = 0 })
	r.clock.Advance(10 * time.Second)
	if s := decode[Structure](t, get(mux, "viewer", pidsURL(idSrc))); s.Stale || s.Cached {
		t.Fatalf("recovered: %+v", s)
	}
	// Two minutes without a good read: the failure is reported.
	r.dev.set(func(d *fakeDevice) { d.status["pids"] = 500 })
	r.clock.Advance(31 * time.Second)
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 200 {
		t.Fatalf("still within two minutes: %d", rec.Code)
	}
	r.clock.Advance(3 * time.Minute)
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 502 || problemCode(t, rec) != ReasonFetchFailed {
		t.Fatalf("after two minutes the error shows: %d %s", rec.Code, rec.Body)
	}
	// The same for bit rates, with their own memory.
	r.dev.set(func(d *fakeDevice) { d.status["rates"] = 500 })
	get(mux, "viewer", ratesURL(idSrc)) // failing from the start: an error
	r.dev.set(func(d *fakeDevice) { d.status["rates"] = 0 })
	r.clock.Advance(11 * time.Second)
	if rec := get(mux, "viewer", ratesURL(idSrc)); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	r.dev.set(func(d *fakeDevice) { d.status["rates"] = 500 })
	r.clock.Advance(6 * time.Second)
	if b := decode[Bitrates](t, get(mux, "viewer", ratesURL(idSrc))); !b.Stale || len(b.PIDs) != 4 {
		t.Fatalf("stale bit rates: %+v", b)
	}
}

func TestFailingDeviceIsLeftAloneForTenSeconds(t *testing.T) {
	r := newRig(t, func() Limits { l := fastLimits(); l.FetchTimeout = 150 * time.Millisecond; return l }())
	mux := r.mux()
	r.dev.set(func(d *fakeDevice) { d.delay = 3 * time.Second })
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 504 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	reads := len(r.dev.requests())
	// Another entity of the same device is not sent into the same timeout.
	r.clock.Advance(3 * time.Second)
	rec := get(mux, "viewer", pidsURL(idSrc2))
	if rec.Code != 504 || problemCode(t, rec) != ReasonTimeout {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := len(r.dev.requests()); got != reads {
		t.Fatalf("the device was asked again inside the back-off: %d, was %d", got, reads)
	}
	// After the back-off a healthy device is read again.
	r.dev.set(func(d *fakeDevice) { d.delay = 0 })
	r.svc.lim.FetchTimeout = 5 * time.Second
	r.clock.Advance(10 * time.Second)
	if rec := get(mux, "viewer", pidsURL(idSrc2)); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// An unreachable device the same way: one attempt, then none for 10 s.
	rec = get(mux, "viewer", pidsURL(idGone))
	if rec.Code != 502 || problemCode(t, rec) != ReasonDeviceUnreachable {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	r.clock.Advance(2 * time.Second)
	if rec = get(mux, "viewer", ratesURL(idGone)); rec.Code != 502 || problemCode(t, rec) != ReasonDeviceUnreachable {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestViewersShareOneDeviceRead(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	hold := make(chan struct{})
	r.dev.set(func(d *fakeDevice) { d.hold = hold })
	const viewers = 12
	var wg sync.WaitGroup
	codes := make([]int, viewers)
	for i := 0; i < viewers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = get(mux, "viewer", pidsURL(idSrc)).Code
		}()
	}
	waitFor(t, func() bool { return r.dev.reads.Load() >= 1 })
	time.Sleep(100 * time.Millisecond) // let the others arrive
	close(hold)
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Errorf("viewer %d: %d", i, c)
		}
	}
	if n := r.dev.reads.Load(); n != 1 {
		t.Fatalf("%d viewers made %d device reads, want 1", viewers, n)
	}
	// A viewer who gave up does not cancel the read the others wait for.
	r2 := newRig(t, fastLimits())
	hold2 := make(chan struct{})
	r2.dev.set(func(d *fakeDevice) { d.hold = hold2 })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := r2.svc.Structure(ctx, idSrc, "", false); done <- err }()
	waitFor(t, func() bool { return r2.dev.reads.Load() >= 1 })
	other := make(chan error, 1)
	go func() { _, err := r2.svc.Structure(context.Background(), idSrc, "", false); other <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the viewer that left: %v", err)
	}
	close(hold2)
	if err := <-other; err != nil {
		t.Fatalf("the viewer that stayed: %v", err)
	}
	if n := r2.dev.reads.Load(); n != 1 {
		t.Fatalf("%d device reads", n)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting")
}

// At most two reads run on a device at the same time, however many entities are looked at.
func TestAtMostTwoReadsAtATimePerDevice(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	hold := make(chan struct{})
	r.dev.set(func(d *fakeDevice) { d.hold = hold })
	ids := []string{idSrc, idSrc2, idSrc3, idOTS, idOS, idIS}
	var wg sync.WaitGroup
	codes := make([]int, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = get(mux, "viewer", pidsURL(id)).Code
		}()
	}
	waitFor(t, func() bool { return r.dev.reads.Load() >= 2 })
	time.Sleep(150 * time.Millisecond)
	if n := r.dev.reads.Load(); n != 2 {
		t.Fatalf("%d reads started while 2 may run", n)
	}
	// Let them through one by one: the rest follow.
	close(hold)
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Errorf("%s: %d", ids[i], c)
		}
	}
	if m := r.dev.max; m > 2 {
		t.Fatalf("%d reads ran at the same time", m)
	}
	if n := r.dev.reads.Load(); n != int32(len(ids)) {
		t.Fatalf("%d reads", n)
	}
}

// When no slot frees up in time the answer is 429 busy with Retry-After, and the device is not touched.
func TestBusyWhenTheGateIsFull(t *testing.T) {
	r := newRig(t, func() Limits { l := fastLimits(); l.FetchTimeout = 200 * time.Millisecond; return l }())
	r.svc.init()
	g := r.svc.gate(devA)
	if err := g.Acquire(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if err := g.Acquire(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	rec := get(r.mux(), "viewer", pidsURL(idSrc))
	if rec.Code != 429 || problemCode(t, rec) != ReasonBusy || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, rec.Header())
	}
	if len(r.dev.requests()) != 0 {
		t.Fatal("a full gate means no request to the device")
	}
	g.Release()
	g.Release()
	r.svc.lim.FetchTimeout = 5 * time.Second // the first login and TLS handshake of a loaded machine take longer than 200 ms
	r.clock.Advance(3 * time.Second)         // past the short busy memory (2 s, the Retry-After)
	if rec := get(r.mux(), "viewer", pidsURL(idSrc)); rec.Code != 200 {
		t.Fatalf("after the slots are free again: %d %s", rec.Code, rec.Body)
	}
}

func TestKillSwitch(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	reads := len(r.dev.requests())
	r.setting(func(p *appsettingsPids) { p.Enabled = false })
	for _, u := range []string{pidsURL(idSrc), ratesURL(idSrc), pidsURL(idMissing)} {
		rec := get(mux, "viewer", u)
		if rec.Code != 404 || problemCode(t, rec) != ReasonDisabled {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body)
		}
	}
	if len(r.dev.requests()) != reads {
		t.Error("a switched-off feature makes no device request, not even from the cache path")
	}
	if rec := get(mux, "", pidsURL(idSrc)); rec.Code != 401 {
		t.Errorf("anonymous: %d", rec.Code)
	}
	// Switched on again: the next request after the setting's TTL works.
	r.setting(func(p *appsettingsPids) { p.Enabled = true })
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// A setting that cannot be read leaves the last value (and a first read defaults to on).
	r.svc.Settings = func(context.Context) (appsettingsPids, error) { return appsettingsPids{}, errors.New("db down") }
	r.clock.Advance(time.Minute)
	if rec := get(mux, "viewer", pidsURL(idSrc)); rec.Code != 200 {
		t.Fatalf("a database that cannot be read keeps the last value: %d", rec.Code)
	}
}

func TestAlarmJoin(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	t0 := r.clock.Now()
	r.alarms.alarms[idSrc] = []Alarm{
		{ID: "a-77", EntityID: idSrc, Name: "CC Error", Severity: "major", State: "open", Since: t0, PIDs: []string{"481"}},
		{ID: "a-78", EntityID: idIS, Name: "PID Error", Severity: "minor", State: "flapping", Since: t0, PIDs: []string{"0x1E0", "202"}},
		{ID: "a-79", EntityID: idSrc, Name: "UDP Stream Loss", Severity: "critical", State: "open", Since: t0, PIDs: nil},
		{ID: "a-80", EntityID: idSrc, Name: "CC Error", Severity: "major", State: "open", Since: t0, PIDs: []string{"999"}},
	}
	s := decode[Structure](t, get(mux, "viewer", pidsURL(idSrc)))
	if len(s.Alarms) != 4 {
		t.Fatalf("alarms %+v", s.Alarms)
	}
	for _, a := range s.Alarms {
		if a.PIDs == nil {
			t.Errorf("pids must be [] not null: %+v", a)
		}
	}
	by := map[int][]string{}
	for _, st := range s.Programs[0].Streams {
		by[st.PID] = st.AlarmIDs
	}
	want := map[int][]string{480: {"a-78"}, 201: {}, 202: {"a-78"}, 481: {"a-77"}}
	if !reflect.DeepEqual(by, want) {
		t.Errorf("alarm ids per PID: %v, want %v", by, want)
	}
	if len(s.Warnings) != 0 {
		t.Errorf("warnings %v", s.Warnings)
	}
	// The join is read on every request, also for a held structure: a new alarm shows at once, with no device call.
	reads := len(r.dev.requests())
	r.alarms.alarms[idSrc] = append(r.alarms.alarms[idSrc], Alarm{ID: "a-81", Name: "PID Error", Severity: "major", State: "open", Since: t0, PIDs: []string{"201"}})
	s = decode[Structure](t, get(mux, "viewer", pidsURL(idSrc)))
	if !s.Cached || len(s.Programs[0].Streams[1].AlarmIDs) != 1 || s.Programs[0].Streams[1].AlarmIDs[0] != "a-81" {
		t.Errorf("held structure with a new alarm: cached=%v %+v", s.Cached, s.Programs[0].Streams[1])
	}
	if len(r.dev.requests()) != reads {
		t.Error("the alarm join made a device call")
	}
	// The alarm store failing leaves the structure and says so.
	r.alarms.err = errors.New("db down")
	rec := get(mux, "viewer", pidsURL(idSrc))
	s = decode[Structure](t, rec)
	if rec.Code != 200 || len(s.Programs) != 1 || len(s.Alarms) != 0 || !reflect.DeepEqual(s.Warnings, []string{"alarms_unavailable"}) {
		t.Fatalf("%d %+v %v", rec.Code, s.Alarms, s.Warnings)
	}
	// The bit rate answer carries no alarms and does not ask the alarm store.
	calls := r.alarms.calls
	get(mux, "viewer", ratesURL(idSrc))
	if r.alarms.calls != calls {
		t.Error("bit rates must not join alarms")
	}
}

func TestServiceLinks(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	// The service the window was opened from owns this programme.
	s := decode[Structure](t, get(mux, "viewer", pidsURL(idSrc, "serviceId="+svcID)))
	if p := s.Programs[0]; p.ServiceEntityID != idIS || !p.OfThisService {
		t.Errorf("%+v", p)
	}
	// Another service: the programme is linked but is not "of this service".
	s = decode[Structure](t, get(mux, "viewer", pidsURL(idSrc)))
	if p := s.Programs[0]; p.ServiceEntityID != idIS || p.OfThisService {
		t.Errorf("no serviceId: %+v", p)
	}
	// An input service entity is its own programme.
	s = decode[Structure](t, get(mux, "viewer", pidsURL(idIS)))
	if p := s.Programs[0]; p.ServiceEntityID != idIS || !p.OfThisService {
		t.Errorf("input service: %+v", p)
	}
	// Matching by SID when the device sends no service UUID.
	r.dev.set(func(d *fakeDevice) {
		d.body["pids"] = `{"services": [{"inputSID": 1, "pmt": 10, "es": []}, {"inputSID": 2, "pmt": 20, "es": []}]}`
	})
	r.clock.Advance(time.Minute)
	s = decode[Structure](t, get(mux, "viewer", pidsURL(idSrc, "serviceId="+svcID)))
	if len(s.Programs) != 2 || s.Programs[0].ServiceEntityID != idIS || !s.Programs[0].OfThisService || s.Programs[1].ServiceEntityID != "" || s.Programs[1].OfThisService {
		t.Errorf("by SID: %+v", s.Programs)
	}
	// A failing lookup only drops the links.
	r.ents.relErr = errors.New("db down")
	r.clock.Advance(time.Minute)
	rec := get(mux, "viewer", pidsURL(idSrc))
	s = decode[Structure](t, rec)
	if rec.Code != 200 || len(s.Programs) != 2 || !reflect.DeepEqual(s.Warnings, []string{"services_unavailable"}) {
		t.Errorf("%d %v", rec.Code, s.Warnings)
	}
}

func TestOutputSideAnswer(t *testing.T) {
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) {
		d.body["pids"] = `{"services": [{"serviceUUID": "os-1", "outputSID": 7, "serviceName": "Out",
		  "pmtPid": {"pid": 110, "pidProperty": 1}, "pcrPid": {"pid": 111, "pidProperty": 1},
		  "es": [{"pid": 111, "sourcePid": 401, "streamType": 27, "streamTypeDescr": "MPEG_H264_Video", "pidProperty": 21},
		         {"pid": 159, "sourcePid": 400, "streamType": 15, "streamTypeDescr": "MPEG_AAC_Audio_ADTS", "pidProperty": 0, "language": [{"langCode": "FRA"}]}]}],
		 "emm_pids": [{"pid": null, "caSystem_id": 168, "source": {"sourceId": "s-1", "pid": 109}}],
		 "unref_pids": [{"pid": 120, "source": {"sourceId": "s-1", "pid": 117}}],
		 "custom_service_pids": [{"outputSID": 7, "streamType": 134, "preferredOutputPid": 700}]}`
	})
	s := decode[Structure](t, get(r.mux(), "viewer", pidsURL(idOTS, "serviceId="+svcID)))
	if s.Side != SideOutput || len(s.Programs) != 1 || s.TS != nil {
		t.Fatalf("%+v", s)
	}
	p := s.Programs[0]
	if *p.SID != 7 || p.ServiceEntityID != idOS || !p.OfThisService {
		t.Errorf("link by the device's service id: %+v", p)
	}
	if len(p.Streams) != 3 || p.Streams[1].Scrambled != Descrambled || *p.Streams[1].SourcePID != 401 || *p.Streams[1].MissingAtInput ||
		!*p.Streams[2].MissingAtInput || p.Streams[2].Languages[0].Code != "fra" {
		t.Errorf("streams %+v", p.Streams)
	}
	if len(s.EMM) != 1 || s.EMM[0].PID != nil || *s.EMM[0].Source.PID != 109 || len(s.Unreferenced) != 1 || *s.Unreferenced[0].PID != 120 ||
		len(s.Custom) != 1 || *s.Custom[0].PID != 700 {
		t.Errorf("emm %+v unref %+v custom %+v", s.EMM, s.Unreferenced, s.Custom)
	}
}

func TestEmptyAndOddDeviceAnswers(t *testing.T) {
	for _, body := range []string{`{}`, `[]`, `null`, `{"services": []}`, `{"services": [{"id": "x"}]}`, `"text"`, `{"services": [null, 3, {"es": "x"}]}`} {
		r := newRig(t, fastLimits())
		r.dev.set(func(d *fakeDevice) { d.body["pids"] = body })
		rec := get(r.mux(), "viewer", pidsURL(idSrc))
		s := decode[Structure](t, rec)
		if rec.Code != 200 || len(s.Programs) != 0 || s.Programs == nil || s.Alarms == nil || s.Warnings == nil {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "null,") && strings.Contains(rec.Body.String(), `"programs":null`) {
			t.Errorf("%s: programs is null", body)
		}
	}
	// An entry that cannot be used is dropped and the answer says so.
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) {
		d.body["pids"] = `{"services": [{"inputSID": 1, "es": [{"pid": 70000}, {"pid": 5, "streamType": 2}]}]}`
		d.body["rates"] = `{"pidBitrates": [{"name": "x"}, {"pid": 5, "bitrates": [1, 2, 3, 4]}]}`
	})
	s := decode[Structure](t, get(r.mux(), "viewer", pidsURL(idSrc)))
	if len(s.Programs[0].Streams) != 1 || !reflect.DeepEqual(s.Warnings, []string{"ignored_entries"}) {
		t.Errorf("%+v %v", s.Programs, s.Warnings)
	}
	b := decode[Bitrates](t, get(r.mux(), "viewer", ratesURL(idSrc)))
	if len(b.PIDs) != 1 || !reflect.DeepEqual(b.Warnings, []string{"ignored_entries"}) || b.Total != nil || b.Stuffing != nil || b.Payload != nil {
		t.Errorf("%+v", b)
	}
}

func TestBitratesTolerance(t *testing.T) {
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) {
		d.body["rates"] = `{"payloadBitrates": ["[2.1, 3.5, 6.454, 23.111]"], "pidBitrates": [
		  {"pid": "17", "name": "ES", "bitrates": ["2.1", "3.5", "6.454", "23.111"]},
		  {"pid": 17, "name": "PCR"},
		  {"pid": 18, "bitrates": [1]}]}`
	})
	rec := get(r.mux(), "viewer", ratesURL(idSrc))
	b := decode[Bitrates](t, rec)
	if rec.Code != 200 || len(b.PIDs) != 3 || b.PIDs[0].PID != 17 || *b.PIDs[0].Max != 23.111 || b.PIDs[1].Current != nil || *b.PIDs[2].Current != 1 || b.PIDs[2].Avg != nil {
		t.Fatalf("%d %+v", rec.Code, b)
	}
	if b.Payload == nil || *b.Payload.Current != 2.1 || b.Total != nil {
		t.Errorf("payload %+v total %+v", b.Payload, b.Total)
	}
	// A figure that is absent is absent in the JSON, a zero is a zero.
	if !strings.Contains(rec.Body.String(), `{"pid":17,"name":"PCR"}`) || !strings.Contains(rec.Body.String(), `{"pid":18,"current":1}`) {
		t.Errorf("%s", rec.Body)
	}
}

// The real answer of the lab's output TS: the top level holds the system PIDs only. They are served as rows, the payload
// is the TS figure, and there is no warning: the device did send per-PID rows.
const labOutputTSRates = `{"outputTSUuid": "x", "payloadBitrates": [12.823104, 10.378213, 0.006016, 16.244704],
  "stuffingBitrates": [7.176896, 9.621787, 3.755296, 19.993984], "pidBitrates": [
  {"pid": 0, "name": "PAT", "bitrates": [0.003008, 0.003166, 0.003008, 0.004512]},
  {"pid": 1, "name": "CAT", "bitrates": [0.003008, 0.003166, 0.003008, 0.004512]},
  {"pid": 17, "name": "SDTa", "bitrates": [0.001504, 0.000761, 0, 0.001504]}]}`

func TestBitratesOfTheLabOutputTS(t *testing.T) {
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) { d.body["rates"] = labOutputTSRates })
	rec := get(r.mux(), "viewer", ratesURL(idOTS))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	b := decode[Bitrates](t, rec)
	if len(b.PIDs) != 3 || b.PIDs[0].PID != 0 || b.PIDs[0].Name != "PAT" || *b.PIDs[2].Avg != 0.000761 || *b.PIDs[2].Min != 0 {
		t.Errorf("rows %+v", b.PIDs)
	}
	if b.Payload == nil || *b.Payload.Current != 12.823104 || *b.Payload.Max != 16.244704 || b.Total != nil {
		t.Errorf("payload %+v total %+v", b.Payload, b.Total)
	}
	if b.Stuffing == nil || *b.Stuffing.Current != 7.176896 || b.Warnings == nil || len(b.Warnings) != 0 {
		t.Errorf("stuffing %+v warnings %v", b.Stuffing, b.Warnings)
	}
	want := "GET /api/v2/OutputTSs/ots-1/Bitrates?includePids=true&includeServices=true&includeServicePids=true"
	if got := r.dev.requests(); !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("device requests %v", got)
	}
}

// The same output TS when the ES rates are nested under serviceBitrates[].pidBitrates: all rows are served, system PIDs first.
func TestBitratesOutputTSWithNestedESRows(t *testing.T) {
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) {
		d.body["rates"] = `{"payloadBitrates": [12.8, 10.3, 0.006, 16.2], "pidBitrates": [{"pid": 0, "name": "PAT", "bitrates": [0.003, 0.003, 0.003, 0.004]}],
		  "serviceBitrates": [{"serviceName": "ULTRA", "pidBitrates": [
		    {"pid": 481, "name": "PCR", "esType": "--", "bitrates": [0, 0, 0, 0]},
		    {"pid": 481, "name": "ES", "esType": "MPEG-2 video", "bitrates": [11.2, 10.6, 7.9, 12.3]},
		    {"pid": 201, "name": "ES", "esType": "AC3 audio", "bitrates": [0.192, 0.192, 0.188, 0.196]}]}]}`
	})
	b := decode[Bitrates](t, get(r.mux(), "viewer", ratesURL(idOTS)))
	if len(b.PIDs) != 4 || b.PIDs[0].PID != 0 || b.PIDs[2].ESType != "MPEG-2 video" || *b.PIDs[2].Current != 11.2 || len(b.Warnings) != 0 {
		t.Errorf("%+v", b)
	}
}

// A Source answers with the PID rates nested in serviceBitrates[] only: they are served, joined with the totals.
func TestBitratesFromNestedServiceRows(t *testing.T) {
	r := newRig(t, fastLimits())
	r.dev.set(func(d *fakeDevice) {
		d.body["rates"] = `{"totalBitrates": [20, 19.9, 19.8, 20.1], "stuffingBitrates": [9.8, 9.8, 9.7, 9.9], "serviceBitrates": [
		  {"serviceName": "One", "pidBitrates": [{"pid": 481, "name": "ES", "esType": "H264 video", "bitrates": [1.5, 1.4, 1, 2]}]}]}`
	})
	b := decode[Bitrates](t, get(r.mux(), "viewer", ratesURL(idSrc)))
	if len(b.PIDs) != 1 || b.PIDs[0].PID != 481 || b.PIDs[0].ESType != "H264 video" || *b.PIDs[0].Current != 1.5 || len(b.Warnings) != 0 {
		t.Errorf("%+v", b)
	}
}

// A device that answers 200 with the totals and no per-PID row at all (the capture of a Source's
// Bitrates?includeServices=true): the totals are served, pids is [], the warning says so, and the debug log names the
// members of the answer, never a value.
func TestBitratesWithoutPIDRowsWarns(t *testing.T) {
	var buf lockedBuffer
	r := newRig(t, fastLimits())
	r.svc.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.dev.set(func(d *fakeDevice) {
		d.body["rates"] = `{"sourceUuid": "secret-looking-value", "totalBitrates": [20.000192, 19.986307, 0.0, 20.000192],
		  "stuffingBitrates": [2.80496, 7.237292, 0.0, 19.894912],
		  "serviceBitrates": [{"inputServiceUuid": "x", "serviceName": "Soccer", "bitrates": [17.1, 12.7, 0.08, 19.6]}]}`
	})
	rec := get(r.mux(), "viewer", ratesURL(idSrc))
	b := decode[Bitrates](t, rec)
	if rec.Code != 200 || b.PIDs == nil || len(b.PIDs) != 0 || !strings.Contains(rec.Body.String(), `"pids":[]`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !reflect.DeepEqual(b.Warnings, []string{"no_pid_rates"}) {
		t.Errorf("warnings %v", b.Warnings)
	}
	if b.Total == nil || *b.Total.Current != 20.000192 || b.Stuffing == nil || *b.Stuffing.Max != 19.894912 {
		t.Errorf("total %+v stuffing %+v", b.Total, b.Stuffing)
	}
	out := buf.String()
	if !strings.Contains(out, "serviceBitrates,sourceUuid,stuffingBitrates,totalBitrates") || strings.Contains(out, "secret-looking-value") {
		t.Errorf("debug log: %s", out)
	}
	// With rows the warning is absent (TestBitratesAnswer holds the golden).
	r.dev.set(func(d *fakeDevice) { d.body["rates"] = ownerRates })
	r.clock.Advance(time.Minute)
	if b := decode[Bitrates](t, get(r.mux(), "viewer", ratesURL(idSrc))); len(b.Warnings) != 0 {
		t.Errorf("warnings %v", b.Warnings)
	}
}

// Everything the service sends to a device is a GET of the PID paths: no PUT, no Reset, no other query than
// includePids=true or full=true (an input TS and an output TS add includeServices=true and includeServicePids=true), and the Reader the service holds has no method that could do otherwise.
func TestOnlyReadsReachTheDevice(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	for _, id := range []string{idSrc, idIS, idOTS, idOS, idProc, idLTTS, idMissing, idOff, idDown, idNoCred} {
		get(mux, "viewer", pidsURL(id, "fresh=1"))
		get(mux, "viewer", ratesURL(id, "fresh=1"))
		r.clock.Advance(time.Minute)
	}
	r.dev.set(func(d *fakeDevice) { d.body["pids"] = `{"services": [{"id": "x"}]}` }) // makes the adapter repeat with full=true
	get(mux, "viewer", pidsURL(idSrc, "fresh=1"))
	re := regexp.MustCompile(`^GET /api/v2/((Sources|OutputTSs)/[A-Za-z0-9-]+/(Pids(\?full=true)?|Bitrates\?includePids=true&includeServices=true&includeServicePids=true)|(InputServices|OutputServices)/[A-Za-z0-9-]+/(Pids|Bitrates\?includePids=true))$`)
	reqs := r.dev.requests()
	if len(reqs) < 8 {
		t.Fatalf("the battery made %d requests: %v", len(reqs), reqs)
	}
	for _, line := range reqs {
		if !re.MatchString(line) {
			t.Errorf("request outside the read-only PID paths: %s", line)
		}
		if strings.Contains(line, "Reset") || strings.Contains(line, "Bulk") || !strings.HasPrefix(line, "GET ") {
			t.Errorf("forbidden request: %s", line)
		}
	}
	r.dev.mu.Lock()
	for _, line := range r.dev.all {
		if strings.HasPrefix(line, "POST ") && !strings.Contains(line, "/api/authenticate") {
			t.Errorf("a POST other than the login: %s", line)
		}
		if strings.HasPrefix(line, "PUT ") || strings.HasPrefix(line, "PATCH ") || strings.HasPrefix(line, "DELETE ") {
			t.Errorf("a write: %s", line)
		}
	}
	r.dev.mu.Unlock()

	// The Reader interface the service uses offers the two reads and nothing else.
	rt := reflect.TypeOf((*Reader)(nil)).Elem()
	var names []string
	for i := 0; i < rt.NumMethod(); i++ {
		names = append(names, rt.Method(i).Name)
	}
	if !reflect.DeepEqual(names, []string{"PIDBitrates", "PIDs"}) {
		t.Errorf("Reader methods: %v", names)
	}
	var _ Reader = (*vdcm.Client)(nil)
}

// Nothing in the logs says a password, a token or a device address with credentials.
func TestLogsHoldNoSecrets(t *testing.T) {
	var buf lockedBuffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := newRig(t, fastLimits())
	r.svc.Log = log
	r.alarms.err = errors.New("db down")
	r.ents.relErr = errors.New("db down")
	mux := r.mux()
	for _, st := range []int{403, 404, 409, 429, 500} {
		r.dev.set(func(d *fakeDevice) { d.status["pids"], d.status["rates"] = st, st })
		get(mux, "viewer", pidsURL(idSrc, "fresh=1"))
		get(mux, "viewer", ratesURL(idSrc, "fresh=1"))
		r.clock.Advance(time.Minute)
	}
	get(mux, "viewer", pidsURL(idGone))
	r.dev.set(func(d *fakeDevice) { d.status["pids"] = 0 })
	r.clock.Advance(time.Minute)
	get(mux, "viewer", pidsURL(idSrc))
	out := buf.String()
	if out == "" {
		t.Fatal("expected some debug lines")
	}
	for _, secret := range []string{"Bearer", "password", "Password", "token", "Authorization", "rest:rest"} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q:\n%s", secret, out)
		}
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestInvalidateDeviceForgetsWhatIsHeld(t *testing.T) {
	r := newRig(t, fastLimits())
	mux := r.mux()
	get(mux, "viewer", pidsURL(idSrc))
	get(mux, "viewer", ratesURL(idSrc))
	r.svc.InvalidateDevice(devA)
	get(mux, "viewer", pidsURL(idSrc))
	get(mux, "viewer", ratesURL(idSrc))
	if n := len(r.dev.requests()); n != 4 {
		t.Errorf("%d device reads, want 4", n)
	}
}

func TestCacheStaysBounded(t *testing.T) {
	r := newRig(t, func() Limits { l := fastLimits(); l.CacheEntries = 3; return l }())
	r.svc.init()
	for i := 0; i < 10; i++ {
		id := idSrc
		if i%2 == 1 {
			id = idSrc2
		}
		_, _ = r.svc.Structure(context.Background(), id, "", true)
		r.clock.Advance(2 * time.Second)
	}
	r.svc.structs.mu.Lock()
	n := len(r.svc.structs.m)
	r.svc.structs.mu.Unlock()
	if n > 3 {
		t.Errorf("%d entries kept, limit 3", n)
	}
}

func TestReasonTextAndStatus(t *testing.T) {
	codes := map[string]int{ReasonDisabled: 404, ReasonNoEntity: 404, ReasonNotSupported: 404, ReasonBusy: 429, ReasonTimeout: 504,
		ReasonDeviceUnreachable: 502, ReasonNoCredential: 502, ReasonNotPermitted: 502, ReasonConflict: 502, ReasonBadAnswer: 502, ReasonFetchFailed: 502}
	for code, want := range codes {
		if got := StatusOf(code); got != want {
			t.Errorf("%s: %d, want %d", code, got, want)
		}
		if ReasonText(code) == "" || ReasonText(code) == ReasonText("nothing") {
			t.Errorf("%s has no text", code)
		}
	}
}
