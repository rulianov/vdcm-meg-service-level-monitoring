package health

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// The native ids are those of the recordings of 203.0.113.103 (an ABR service,
// a linear transcode service and a packager); the entity ids are made up.
var lab125 = []ProcEntity{
	{ID: "e-abr", NativeID: "aecda312-be0a-4716-85f7-cd4e8a3d1785", Kind: "processing_service", Family: "abr", Name: "Warden ABR"},
	{ID: "e-lin", NativeID: "ad837ccb-3585-4f82-9123-37127fbe40b1", Kind: "processing_service", Family: "linear_transcode", Name: "Linear"},
	{ID: "e-pkg", NativeID: "00010000-0001-0000-0000-000000000000", Kind: "packager", Name: "ru"},
	{ID: "e-dec", NativeID: "60e7a083-b5d5-4d8f-8427-e433756bd498", Kind: "processing_service", Family: "decode", Name: "Decode"},
}

func lister(es []ProcEntity) EntityLister {
	return func(context.Context, string) ([]ProcEntity, error) { return es, nil }
}

func TestStatusPaths(t *testing.T) {
	for _, c := range []struct {
		e    ProcEntity
		want string
	}{
		{lab125[0], "/api/v3/ABRServices/aecda312-be0a-4716-85f7-cd4e8a3d1785/Status?openAlarms=FromLevel"},
		{lab125[1], "/api/v2/LinearTranscodeServices/ad837ccb-3585-4f82-9123-37127fbe40b1/Status?openAlarms=FromLevel"},
		{lab125[2], "/api/v2/Packagers/00010000-0001-0000-0000-000000000000/Status?openAlarms=FromLevel"},
		{ProcEntity{Kind: "processing_service", Family: "abr_encode", NativeID: "x"}, "/api/v3/ABREncodeServices/x/Status?openAlarms=FromLevel"},
	} {
		if got, _, ok := statusPath(c.e); !ok || got != c.want {
			t.Errorf("%s: %q, want %q", c.e.Family+c.e.Kind, got, c.want)
		}
	}
	if _, _, ok := statusPath(ProcEntity{Kind: "processing_service", Family: "mystery"}); ok {
		t.Error("an unknown family got a status path")
	}
	// A native id cannot smuggle a path or a query into the request.
	if got, _, _ := statusPath(ProcEntity{Kind: "packager", NativeID: "a/../b?x=1"}); strings.Contains(got, "/../") || strings.Count(got, "?") != 1 {
		t.Errorf("unescaped native id: %q", got)
	}
}

// Real status answers of the lab device through the real adapter client.
func TestPollerReadsTheRecordedStatuses(t *testing.T) {
	c := labServer(t, "203.0.113.103")
	rec := &Recorder{Clock: clock.NewFake(t0)}
	p := &ProcessingPoller{List: lister(lab125), Recorder: rec, Clock: clock.NewFake(t0), PerTick: 10}
	src := func(context.Context, string) (StatusGetter, error) { return c, nil }
	if err := p.Tick(t.Context(), "v1", src); err != nil {
		t.Fatal(err)
	}
	app := rec.Input(t.Context(), "v1").App
	if app == nil || len(app.Processing) != 4 {
		t.Fatalf("processing = %+v", app)
	}
	by := map[string]ProcessingStatus{}
	for _, s := range app.Processing {
		by[s.EntityID] = s
	}
	abr := by["e-abr"]
	if abr.Error != "" || abr.InputPresent == nil || !*abr.InputPresent || abr.ProcessingActive == nil || !*abr.ProcessingActive || *abr.ServiceLoss {
		t.Errorf("ABR status = %+v", abr)
	}
	pkg := by["e-pkg"]
	if pkg.Error != "" || len(pkg.Publish) != 1 || pkg.Publish[0].Format != "DASH_ISO" || pkg.Publish[0].Publish != "Enabled" || pkg.InputPresent != nil {
		t.Errorf("packager status = %+v", pkg)
	}
	// 203.0.113.103 answers 403 on the decode services to this account in the
	// recordings; here the recording of the decode status belongs to another
	// device, so it simply is not found: the failure is per service.
	if by["e-dec"].Error == "" {
		t.Errorf("a status that cannot be read must say so: %+v", by["e-dec"])
	}
	// Nothing in the recorded state is wrong, so no alarm follows.
	for _, s := range app.Processing {
		if len(processingConditions(s)) != 0 {
			t.Errorf("%s: unexpected alarms %v", s.Name, processingConditions(s))
		}
	}
}

// fakeGetter counts requests and answers with a healthy status, except for
// the services named in bad.
type fakeGetter struct {
	mu    sync.Mutex
	paths []string
	bad   map[string]string // path substring -> body
	err   error
}

func (g *fakeGetter) GetJSON(_ context.Context, path string, v any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paths = append(g.paths, path)
	if g.err != nil {
		return g.err
	}
	body := `{"processing":{"inputPresent":true,"processingActive":true,"serviceLoss":false}}`
	for sub, b := range g.bad {
		if strings.Contains(path, sub) {
			body = b
		}
	}
	return decodeJSON(body, v)
}

// 200 processing services on one vDCM stay under the request budget: five
// requests per tick whatever the count, and every service is visited.
func TestPollerBudgetWithTwoHundredServices(t *testing.T) {
	var es []ProcEntity
	for i := 0; i < 200; i++ {
		es = append(es, ProcEntity{ID: fmt.Sprintf("e%03d", i), NativeID: fmt.Sprintf("n%03d", i), Kind: "processing_service", Family: "linear_transcode", Name: fmt.Sprintf("svc%03d", i)})
	}
	clk := clock.NewFake(t0)
	rec := &Recorder{Clock: clk}
	g := &fakeGetter{bad: map[string]string{"n137": `{"processing":{"inputPresent":false,"processingActive":true,"serviceLoss":false}}`}}
	p := &ProcessingPoller{List: lister(es), Recorder: rec, Clock: clk}
	src := func(context.Context, string) (StatusGetter, error) { return g, nil }

	ticks := 200 / DefaultPerTick
	for i := 0; i < ticks; i++ {
		before := len(g.paths)
		if err := p.Tick(t.Context(), "v1", src); err != nil {
			t.Fatal(err)
		}
		if n := len(g.paths) - before; n != DefaultPerTick {
			t.Fatalf("tick %d made %d requests, want %d", i, n, DefaultPerTick)
		}
		clk.Advance(ProcessingTick)
	}
	seen := map[string]bool{}
	for _, path := range g.paths {
		seen[path] = true
	}
	if len(seen) != 200 {
		t.Errorf("%d distinct services visited in %d ticks (%s), want all 200", len(seen), ticks, time.Duration(ticks)*ProcessingTick)
	}
	rate := float64(DefaultPerTick) / ProcessingTick.Seconds()
	if rate > 0.5 {
		t.Errorf("status polling costs %.2f requests/s, budget 0.5", rate)
	}
	app := rec.Input(t.Context(), "v1").App
	if len(app.Processing) != 200 {
		t.Fatalf("items = %d", len(app.Processing))
	}
	desired := appConditions(app)
	if len(desired) != 1 || desired[0].Name != "processing_input_missing" || desired[0].EntityID != "e137" {
		t.Errorf("alarms = %+v, want only the missing input of svc137", desired)
	}
}

func TestPollerFailuresArePerServiceAndFatalOnesStop(t *testing.T) {
	clk := clock.NewFake(t0)
	rec := &Recorder{Clock: clk}
	es := []ProcEntity{lab125[0], lab125[3]}
	p := &ProcessingPoller{List: lister(es), Recorder: rec, Clock: clk}

	// 403 on one service (guest account on the decode services): reported, the others go on.
	g := &fakeGetter{}
	src403 := func(context.Context, string) (StatusGetter, error) {
		return getterFunc(func(ctx context.Context, path string, v any) error {
			if strings.Contains(path, "DecodeServices") {
				return fmt.Errorf("%w: GET %s", vdcm.ErrForbidden, path)
			}
			return g.GetJSON(ctx, path, v)
		}), nil
	}
	if err := p.Tick(t.Context(), "v1", src403); err != nil {
		t.Fatal(err)
	}
	items := rec.Input(t.Context(), "v1").App.Processing
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	for _, s := range items {
		switch s.Family {
		case "decode":
			if !strings.Contains(s.Error, "403") {
				t.Errorf("decode error = %q", s.Error)
			}
			if len(processingConditions(s)) != 0 {
				t.Error("an unreadable status must not raise an alarm")
			}
		case "abr":
			if s.Error != "" {
				t.Errorf("abr = %+v", s)
			}
		}
	}

	// An unreachable device stops the tick and keeps the earlier statuses.
	down := func(context.Context, string) (StatusGetter, error) {
		return getterFunc(func(context.Context, string, any) error { return fmt.Errorf("%w: refused", vdcm.ErrUnreachable) }), nil
	}
	if err := p.Tick(t.Context(), "v1", down); err == nil {
		t.Error("an unreachable device must fail the tick")
	}
	if got := len(rec.Input(t.Context(), "v1").App.Processing); got != 2 {
		t.Errorf("statuses after a failed tick = %d, want the 2 kept", got)
	}
}

type getterFunc func(ctx context.Context, path string, v any) error

func (f getterFunc) GetJSON(ctx context.Context, path string, v any) error { return f(ctx, path, v) }

// A service whose entity is gone drops out of the list.
func TestPollerForgetsRemovedServices(t *testing.T) {
	clk := clock.NewFake(t0)
	rec := &Recorder{Clock: clk}
	es := []ProcEntity{lab125[0], lab125[1]}
	p := &ProcessingPoller{List: func(context.Context, string) ([]ProcEntity, error) { return es, nil }, Recorder: rec, Clock: clk, PerTick: 10}
	g := &fakeGetter{}
	src := func(context.Context, string) (StatusGetter, error) { return g, nil }
	if err := p.Tick(t.Context(), "v1", src); err != nil {
		t.Fatal(err)
	}
	es = es[:1]
	clk.Advance(2 * listTTL)
	if err := p.Tick(t.Context(), "v1", src); err != nil {
		t.Fatal(err)
	}
	if got := rec.Input(t.Context(), "v1").App.Processing; len(got) != 1 || got[0].EntityID != "e-abr" {
		t.Errorf("items = %+v", got)
	}
}

func decodeJSON(s string, v any) error { return json.Unmarshal([]byte(s), v) }
