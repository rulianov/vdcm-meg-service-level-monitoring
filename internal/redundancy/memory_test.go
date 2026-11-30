package redundancy

import (
	"testing"
	"time"

	"vdcm-monitor/internal/redgroup"
)

// stateOf is a group state with the given carrying leg and per-leg health.
func stateOf(id string, known bool, active int, health ...redgroup.LegHealth) redgroup.GroupState {
	st := redgroup.GroupState{GroupID: id, Active: []int{active}, ActiveKnown: known}
	for i, h := range health {
		st.Legs = append(st.Legs, redgroup.LegState{Pos: i, Health: h, Carrying: i == active})
	}
	return st
}

func TestCauseOfAChange(t *testing.T) {
	const L, K = redgroup.LegLost, redgroup.LegOK
	t0 := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	step := func(m *memory, at time.Duration, st redgroup.GroupState) (redgroup.GroupState, bool) {
		ch, _ := m.observe(t0.Add(at), &st)
		return st, ch
	}

	t.Run("no history is unknown", func(t *testing.T) {
		var m memory
		st, ch := step(&m, 0, stateOf("g", true, 1, K, K))
		if ch || st.Cause != CauseUnknown {
			t.Fatalf("%+v %v", st, ch)
		}
		// no change: the cause stays unknown
		st, ch = step(&m, 15*time.Second, stateOf("g", true, 1, K, K))
		if ch || st.Cause != CauseUnknown {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("the carrying leg failed: failure", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 0, K, K))
		step(&m, 15*time.Second, stateOf("g", true, 0, L, K)) // loss seen, switch not yet
		st, ch := step(&m, 30*time.Second, stateOf("g", true, 1, L, K))
		if !ch || st.Cause != CauseFailure {
			t.Fatalf("%+v %v", st, ch)
		}
		// the cause sticks until the next change
		st, ch = step(&m, 45*time.Second, stateOf("g", true, 1, K, K))
		if ch || st.Cause != CauseFailure {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("the loss and the switch in one cycle", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 0, K, K))
		st, ch := step(&m, 15*time.Second, stateOf("g", true, 1, L, K))
		if !ch || st.Cause != CauseFailure {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("a leg that recovered within the window still explains the change", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 0, K, K))
		step(&m, 15*time.Second, stateOf("g", true, 0, L, K))
		st, ch := step(&m, 30*time.Second, stateOf("g", true, 1, K, K))
		if !ch || st.Cause != CauseFailure {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("a loss older than 60 s does not", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 0, K, K))
		step(&m, 15*time.Second, stateOf("g", true, 0, L, K))
		step(&m, 30*time.Second, stateOf("g", true, 0, K, K))
		step(&m, 45*time.Second, stateOf("g", true, 0, K, K))
		step(&m, 60*time.Second, stateOf("g", true, 0, K, K))
		step(&m, 75*time.Second, stateOf("g", true, 0, K, K))
		step(&m, 90*time.Second, stateOf("g", true, 0, K, K))
		st, ch := step(&m, 105*time.Second, stateOf("g", true, 1, K, K))
		if !ch || st.Cause != CauseOther {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("healthy to healthy (a revert or a manual switch) is other", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 1, K, K))
		st, ch := step(&m, 15*time.Second, stateOf("g", true, 0, K, K))
		if !ch || st.Cause != CauseOther {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("unknown carrying leg is no change", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("g", true, 0, K, K))
		st, ch := step(&m, 15*time.Second, stateOf("g", false, 0, K, K))
		if ch || st.Cause != CauseUnknown {
			t.Fatalf("%+v", st)
		}
		_, ch = step(&m, 30*time.Second, stateOf("g", true, 1, K, K))
		if ch {
			t.Fatal("the leg before was not known: no change is claimed")
		}
	})
	t.Run("groups are independent and forgotten", func(t *testing.T) {
		var m memory
		step(&m, 0, stateOf("a", true, 0, K, K))
		step(&m, 0, stateOf("b", true, 0, K, K))
		_, ch := step(&m, 15*time.Second, stateOf("a", true, 1, L, K))
		_, chb := step(&m, 15*time.Second, stateOf("b", true, 0, K, K))
		if !ch || chb {
			t.Fatal("only a changed")
		}
		m.forgetExcept(map[string]redgroup.GroupState{"b": {}})
		st, _ := step(&m, 30*time.Second, stateOf("a", true, 0, K, K))
		if st.Cause != CauseUnknown {
			t.Fatalf("a was forgotten, so it has no history: %+v", st)
		}
	})
}

func TestConflictDuration(t *testing.T) {
	var m memory
	t0 := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	obs := func(at time.Duration, conflict bool) time.Duration {
		st := stateOf("g", true, 0, redgroup.LegOK)
		st.Conflict = conflict
		_, d := m.observe(t0.Add(at), &st)
		return d
	}
	if obs(0, true) != 0 {
		t.Fatal("starts at zero")
	}
	if d := obs(2*time.Minute, true); d != 2*time.Minute {
		t.Fatal(d)
	}
	if d := obs(6*time.Minute, true); d <= redgroup.ConflictAlarmAfter {
		t.Fatal(d)
	}
	if obs(7*time.Minute, false) != 0 {
		t.Fatal("cleared")
	}
	if d := obs(8*time.Minute, true); d != 0 {
		t.Fatalf("a new conflict starts again, got %s", d)
	}
}

func TestDuringSpliceFlagIsKeptUntilTheNextChange(t *testing.T) {
	const K = redgroup.LegOK
	t0 := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	var m memory
	obs := func(at time.Duration, active int) bool {
		st := stateOf("g", true, active, K, K)
		ch, _ := m.observe(t0.Add(at), &st)
		return ch
	}
	obs(0, 0)
	if !obs(15*time.Second, 1) {
		t.Fatal("changed")
	}
	m.setDuringSplice("g", true)
	obs(30*time.Second, 1)
	obs(45*time.Second, 1)
	if !m.spliceFlags()["g"] {
		t.Fatal("kept while the carrying leg stays")
	}
	obs(60*time.Second, 0) // the next change
	if m.spliceFlags()["g"] {
		t.Fatal("a new change resets it")
	}
	m.setDuringSplice("unknown group", true) // no memory of it: ignored
}

func TestDuringSplice(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	g := gTS("s", "Floating", "", 1, 1)
	svcs := []Service{gService("s1", g), gService("s2", gTS("o", "Floating", "", 1, 1))}
	changed := map[string]bool{g.ID: true, "o-0:input_ts": true}
	ch := func(state string, since, observed time.Duration) map[string][]redgroup.SpliceState {
		return map[string][]redgroup.SpliceState{"s1": {{ServiceEntityID: "x", State: state, Since: now.Add(-since), ObservedAt: now.Add(-observed)}}}
	}
	if got := duringSplice(now, svcs, changed, ch("insertion", time.Hour, time.Second)); !got[g.ID] || got["o-0:input_ts"] || len(got) != 1 {
		t.Fatalf("insertion: only the group of the splicing service %+v", got)
	}
	if got := duringSplice(now, svcs, changed, ch("primary", 5*time.Second, time.Second)); !got[g.ID] {
		t.Fatalf("a state change within 10 s counts %+v", got)
	}
	if got := duringSplice(now, svcs, changed, ch("primary", time.Minute, time.Second)); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if got := duringSplice(now, svcs, changed, ch("insertion", time.Hour, 10*time.Minute)); len(got) != 0 {
		t.Fatalf("an old insertion state is not trusted: %+v", got)
	}
	if got := duringSplice(now, svcs, map[string]bool{}, ch("insertion", 0, 0)); len(got) != 0 {
		t.Fatalf("nothing changed: %+v", got)
	}
	if got := duringSplice(now, svcs, changed, nil); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if ids := changedServices(svcs, map[string]bool{"o-0:input_ts": true}); len(ids) != 1 || ids[0] != "s2" {
		t.Fatalf("%v", ids)
	}
}
