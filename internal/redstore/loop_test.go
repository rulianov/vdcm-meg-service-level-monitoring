package redstore

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

type fakeReader struct {
	mu    sync.Mutex
	state vdcm.RedundancyState
	err   error
	calls int
}

func (f *fakeReader) Redundancy(ctx context.Context) (vdcm.RedundancyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.state, f.err
}

type applied struct {
	id       string
	groups   []vdcm.Group
	complete bool
	now      time.Time
}

type rig struct {
	clk      *clock.Fake
	rd       *fakeReader
	loops    *Loops
	applies  []applied
	res      StateResult
	applyErr error
	triggers []string
	every    time.Duration
	readerFn func(ctx context.Context, id string) (Reader, error)
}

func newLoopRig() *rig {
	r := &rig{clk: clock.NewFake(t0), rd: &fakeReader{}, every: 30 * time.Second}
	r.rd.state = vdcm.RedundancyState{Groups: labGroups(), GroupsComplete: true}
	r.loops = &Loops{
		Store:  &Store{Clock: r.clk},
		Reader: func(ctx context.Context, id string) (Reader, error) { return r.reader(ctx, id) },
		Every:  func(context.Context) time.Duration { return r.every },
		Trigger: func(id string) {
			r.triggers = append(r.triggers, id)
		},
		apply: func(ctx context.Context, id string, g []vdcm.Group, c bool, now time.Time) (StateResult, error) {
			r.applies = append(r.applies, applied{id, g, c, now})
			return r.res, r.applyErr
		},
		spread: func(string, time.Duration) time.Duration { return 0 },
	}
	return r
}

func (r *rig) reader(ctx context.Context, id string) (Reader, error) {
	if r.readerFn != nil {
		return r.readerFn(ctx, id)
	}
	return r.rd, nil
}

func (r *rig) tick(id string) { r.loops.runOnce(context.Background(), id) }

func TestLoopRunsEveryEveryNotEveryTick(t *testing.T) {
	r := newLoopRig()
	r.tick("v1")
	if len(r.applies) != 1 || r.applies[0].id != "v1" || !r.applies[0].complete || len(r.applies[0].groups) != 2 {
		t.Fatalf("%+v", r.applies)
	}
	// the collector ticks every 5 s; nothing runs until 30 s have passed
	for i := 0; i < 5; i++ {
		r.clk.Advance(Tick)
		r.tick("v1")
	}
	if len(r.applies) != 1 || r.rd.calls != 1 {
		t.Fatalf("ran %d times inside 25 s", r.rd.calls)
	}
	r.clk.Advance(Tick)
	r.tick("v1")
	if len(r.applies) != 2 {
		t.Fatalf("must run at 30 s, ran %d", len(r.applies))
	}
	// the setting is read at every run; the run booked under the old value still happens at 60 s, then the period is 60 s
	r.every = time.Minute
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if len(r.applies) != 3 {
		t.Fatalf("%d", len(r.applies))
	}
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if len(r.applies) != 3 {
		t.Fatal("a longer period holds the run back")
	}
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if len(r.applies) != 4 {
		t.Fatalf("%d", len(r.applies))
	}
}

func TestLoopDefaultsTo30s(t *testing.T) {
	r := newLoopRig()
	r.loops.Every = nil
	if got := r.loops.every(context.Background()); got != 30*time.Second {
		t.Fatal(got)
	}
	r.loops.Every = func(context.Context) time.Duration { return 0 }
	if got := r.loops.every(context.Background()); got != 30*time.Second {
		t.Fatal(got)
	}
}

func TestLoopDevicesAreIndependentAndSpread(t *testing.T) {
	r := newLoopRig()
	r.loops.spread = nil // the real hash
	if a, b := r.loops.offset("device-a", 30*time.Second), r.loops.offset("device-b", 30*time.Second); a == b || a >= 30*time.Second || b >= 30*time.Second {
		t.Fatalf("offsets %v %v: devices must start at different moments inside one period", a, b)
	}
	ids := map[time.Duration]bool{}
	for _, id := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"} {
		ids[r.loops.offset(id, 30*time.Second)] = true
	}
	if len(ids) < 8 {
		t.Fatalf("poor spread: %d distinct offsets of 12", len(ids))
	}
	// first sight does not run before the offset
	r.loops.spread = func(string, time.Duration) time.Duration { return 12 * time.Second }
	r.tick("v1")
	r.tick("v2")
	if len(r.applies) != 0 {
		t.Fatal("first run is delayed by the offset")
	}
	r.clk.Advance(10 * time.Second)
	r.tick("v1")
	if len(r.applies) != 0 {
		t.Fatal("still early")
	}
	r.clk.Advance(5 * time.Second)
	r.tick("v1")
	r.tick("v2")
	if len(r.applies) != 2 {
		t.Fatalf("%d", len(r.applies))
	}
}

func TestLoopErrorsAreSkippedAndWriteNothing(t *testing.T) {
	r := newLoopRig()
	r.rd.err = vdcm.ErrUnreachable
	r.tick("v1")
	if len(r.applies) != 0 {
		t.Fatal("an unreachable device must leave the stored state alone")
	}
	if !r.loops.dev["v1"].failing {
		t.Fatal("failure not noted")
	}
	// retried at the next period, not at the next tick
	r.clk.Advance(Tick)
	r.tick("v1")
	if r.rd.calls != 1 {
		t.Fatalf("calls %d: a failing device must not be hammered", r.rd.calls)
	}
	r.rd.err = nil
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if len(r.applies) != 1 || r.loops.dev["v1"].failing {
		t.Fatal("recovery")
	}
	// no reader, a reader error, a nil reader and a store error are all skipped
	r.clk.Advance(30 * time.Second)
	r.readerFn = func(context.Context, string) (Reader, error) { return nil, errors.New("not registered") }
	r.tick("v1")
	r.clk.Advance(30 * time.Second)
	r.readerFn = func(context.Context, string) (Reader, error) { return nil, nil }
	r.tick("v1")
	r.clk.Advance(30 * time.Second)
	r.readerFn = nil
	r.applyErr = errors.New("db down")
	r.tick("v1")
	if len(r.applies) != 2 { // the failing store call was attempted once
		t.Fatalf("%d", len(r.applies))
	}
	r.loops.Reader = nil
	r.clk.Advance(30 * time.Second)
	r.tick("v1") // must not panic
}

func TestLoopWithoutGroupsWritesNothing(t *testing.T) {
	r := newLoopRig()
	r.rd.state = vdcm.RedundancyState{}
	r.tick("v1")
	if len(r.applies) != 0 {
		t.Fatal("no groups, nothing to write (and nothing deleted)")
	}
}

func TestLoopStampsTheTimeOfTheAnswer(t *testing.T) {
	r := newLoopRig()
	r.rd.state.GroupsComplete = false
	r.tick("v1")
	if r.applies[0].complete || !r.applies[0].now.Equal(t0) {
		t.Fatalf("%+v", r.applies[0])
	}
}

func TestLoopMismatchTriggersDiscoveryWithBackoff(t *testing.T) {
	r := newLoopRig()
	r.res = StateResult{Mismatched: []string{"g1"}}
	r.tick("v1")
	if !reflect.DeepEqual(r.triggers, []string{"v1"}) {
		t.Fatalf("%v", r.triggers)
	}
	// still different 30 s later: at most one discovery per 2 minutes
	for _, d := range []time.Duration{30, 30, 30} {
		r.clk.Advance(d * time.Second)
		r.tick("v1")
	}
	if len(r.triggers) != 1 {
		t.Fatalf("%d triggers inside 2 minutes", len(r.triggers))
	}
	r.clk.Advance(30 * time.Second) // 2 minutes
	r.tick("v1")
	if len(r.triggers) != 2 {
		t.Fatalf("%d", len(r.triggers))
	}
	// the same difference survived a discovery: the gap doubles (4 minutes), then 8, ... up to 30
	gaps := []time.Duration{}
	last := r.clk.Now()
	for i := 0; i < 600 && len(gaps) < 6; i++ {
		r.clk.Advance(30 * time.Second)
		n := len(r.triggers)
		r.tick("v1")
		if len(r.triggers) > n {
			gaps = append(gaps, r.clk.Now().Sub(last))
			last = r.clk.Now()
		}
	}
	want := []time.Duration{4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	if !reflect.DeepEqual(gaps, want) {
		t.Fatalf("gaps %v, want %v", gaps, want)
	}
	// a different difference starts again at 2 minutes
	r.res = StateResult{Mismatched: []string{"g2"}}
	r.clk.Advance(30 * time.Minute)
	r.tick("v1")
	n := len(r.triggers)
	r.clk.Advance(2 * time.Minute)
	r.tick("v1")
	if len(r.triggers) != n+1 {
		t.Fatal("a new difference resets the gap")
	}
	// no difference clears the memory
	r.res = StateResult{}
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if d := r.loops.dev["v1"]; d.gap != 0 || d.signature != "" {
		t.Fatalf("%+v", d)
	}
}

func TestLoopMismatchWithoutTriggerIsHarmless(t *testing.T) {
	r := newLoopRig()
	r.loops.Trigger = nil
	r.res = StateResult{Mismatched: []string{"g1"}}
	r.tick("v1") // must not panic
}

func TestFactoryRegistersOneLoop(t *testing.T) {
	r := newLoopRig()
	loops := r.loops.Factory()(collector.Target{ID: "v9", Enabled: true})
	if len(loops) != 1 || loops[0].Name != "redundancy_state" || loops[0].Interval != 5*time.Second || loops[0].Class != "" || loops[0].Timeout <= 0 {
		t.Fatalf("%+v", loops)
	}
	if err := loops[0].Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.applies) != 1 || r.applies[0].id != "v9" {
		t.Fatalf("%+v", r.applies)
	}
	// errors never fail the loop (no back-off, no breaker)
	r.rd.err = errors.New("boom")
	r.clk.Advance(time.Minute)
	if err := loops[0].Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// RunNow reads and stores at once, inside the period, without moving the schedule; OnChange fires only when a stored
// flag changed (the carrying leg moved), from the regular run and from RunNow alike.
func TestRunNowReadsInsideThePeriodAndTellsWhenTheCarryingLegMoved(t *testing.T) {
	r := newLoopRig()
	var changed []string
	r.loops.OnChange = func(id string) { changed = append(changed, id) }
	r.tick("v1") // the regular run books the next one 30 s ahead
	if len(r.applies) != 1 || len(changed) != 0 {
		t.Fatalf("first run: %d applies, changed %v", len(r.applies), changed)
	}
	r.clk.Advance(2 * time.Second)
	r.res = StateResult{Updated: 2, Changed: 1}
	moved, err := r.loops.RunNow(context.Background(), "v1")
	if err != nil || !moved || len(r.applies) != 2 || !reflect.DeepEqual(changed, []string{"v1"}) {
		t.Fatalf("RunNow: moved=%v err=%v applies=%d changed=%v", moved, err, len(r.applies), changed)
	}
	// The schedule is the one the regular run booked: nothing at +5 s, a run at +30 s.
	r.res = StateResult{Updated: 2}
	r.clk.Advance(Tick)
	r.tick("v1")
	if len(r.applies) != 2 {
		t.Fatalf("RunNow moved the schedule: %d applies", len(r.applies))
	}
	r.clk.Advance(30 * time.Second)
	r.tick("v1")
	if len(r.applies) != 3 || len(changed) != 1 {
		t.Fatalf("regular run: %d applies, changed %v", len(r.applies), changed)
	}
	// A device that cannot be read is an error the caller sees, and nothing is stored.
	r.rd.err = errors.New("down")
	if moved, err := r.loops.RunNow(context.Background(), "v1"); err == nil || moved || len(r.applies) != 3 {
		t.Fatalf("unreadable device: moved=%v err=%v applies=%d", moved, err, len(r.applies))
	}
}
