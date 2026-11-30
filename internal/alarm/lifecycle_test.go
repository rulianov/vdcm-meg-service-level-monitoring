package alarm

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// sim drives one Life with a fake clock the way the ingestion and the
// lifecycle tick do: observations arrive with a time, the tick runs on the
// clock.
type sim struct {
	t     *testing.T
	clk   *clock.Fake
	p     Params
	l     Life
	live  bool
	kinds []string // the events, in order
	prior []time.Time
}

func newSim(t *testing.T, p Params) *sim {
	return &sim{t: t, clk: clock.NewFake(time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)), p: p}
}

func (s *sim) note(fx []Effect) {
	for _, e := range fx {
		s.kinds = append(s.kinds, e.Kind)
	}
}

// raise is a raw raise now. A raise after the occurrence ended starts a new one
// that inherits the flap history, as the ingestion does.
func (s *sim) raise() {
	now := s.clk.Now()
	if !s.live || s.l.State == StateCleared {
		if s.live {
			s.prior = s.l.Times
		}
		l, fx := NewLife(now, s.p, s.prior)
		s.l, s.live = l, true
		s.note(fx)
		return
	}
	s.note(s.l.On(now, s.p))
}
func (s *sim) clear() { s.note(s.l.Off(s.clk.Now(), s.p)) }
func (s *sim) tick()  { s.note(s.l.Tick(s.clk.Now(), s.p)) }

// advance moves the clock in one-second steps and ticks, as the engine does.
func (s *sim) advance(d time.Duration) {
	for ; d > 0; d -= time.Second {
		s.clk.Advance(time.Second)
		s.tick()
	}
}

func (s *sim) want(state string) {
	s.t.Helper()
	if s.l.State != state {
		s.t.Fatalf("state = %s, want %s (events %v)", s.l.State, state, s.kinds)
	}
}

func (s *sim) wantEvents(kinds ...string) {
	s.t.Helper()
	if !reflect.DeepEqual(s.kinds, kinds) {
		s.t.Fatalf("events = %v, want %v", s.kinds, kinds)
	}
}

var (
	lossP  = classParams(0, 10) // loss: immediate, short hold
	slowP  = classParams(15, 15)
	soak5P = classParams(5, 15)
)

func TestLossRaisesAtOnceAndClearsAfterTheHold(t *testing.T) {
	s := newSim(t, lossP)
	s.raise()
	s.want(StateOpen)
	s.advance(20 * time.Second)
	s.clear()
	s.want(StateClearing) // still counts for health during the hold
	s.advance(9 * time.Second)
	s.want(StateClearing)
	s.advance(1 * time.Second)
	s.want(StateCleared)
	if got := s.l.ClearedAt; !got.Equal(time.Date(2026, 11, 6, 8, 0, 20, 0, time.UTC)) {
		t.Fatalf("cleared_at is the time of the raw clear, got %v", got)
	}
	s.wantEvents("raised", "cleared")
}

func TestBlipShorterThanTheRaiseSoakNeverOpens(t *testing.T) {
	for _, tc := range []struct {
		name  string
		p     Params
		hold  time.Duration
		state string
	}{
		{"2 s blip, 15 s soak", slowP, 2 * time.Second, StateCleared},
		{"2 s blip, 5 s soak", soak5P, 2 * time.Second, StateCleared},
		{"just inside the soak and lag", soak5P, 10 * time.Second, StateCleared},
		{"soak and lag have run out", soak5P, 11 * time.Second, StateClearing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSim(t, tc.p)
			s.raise()
			s.want(StateSoaking)
			s.clk.Advance(tc.hold) // the clear arrives before the tick promotes
			s.clear()
			s.want(tc.state)
			if tc.state == StateCleared {
				if !s.l.Suppressed {
					t.Fatal("a blip is a suppressed occurrence")
				}
				s.wantEvents("soaking", "blip")
			} else if s.l.Suppressed {
				t.Fatal("an alarm that outlived its soak is not a blip")
			}
		})
	}
}

func TestSoakPromotesToOpenOnlyAfterSoakAndObservationLag(t *testing.T) {
	s := newSim(t, soak5P)
	s.raise()
	s.advance(10 * time.Second)
	s.want(StateSoaking) // 5 s soak + 6 s lag
	s.advance(1 * time.Second)
	s.want(StateOpen)
	s.wantEvents("soaking", "raised")
}

func TestClearThenRaiseInsideTheHoldIsTheSameAlarm(t *testing.T) {
	s := newSim(t, soak5P)
	s.raise()
	s.advance(30 * time.Second)
	s.clear()
	s.advance(14 * time.Second)
	s.raise()
	s.want(StateOpen)
	s.advance(60 * time.Second)
	s.want(StateOpen)
	s.wantEvents("soaking", "raised", "flap") // one 'flap' note, no cleared/raised pair
}

func TestFlappingEverySecondTransitionKeepsOneAlarm(t *testing.T) {
	// A hold-down longer than the toggle period keeps the toggling in one
	// occurrence: 40 s up, 40 s down, clear hold 60 s.
	p := Params{RaiseSoak: 0, ClearSoak: 60 * time.Second, FlapCount: 5, FlapWindow: 10 * time.Minute, FlapHold: 5 * time.Minute}
	s := newSim(t, p)
	s.raise() // 1
	s.advance(40 * time.Second)
	s.clear() // 2
	s.advance(40 * time.Second)
	s.raise() // 3
	s.advance(40 * time.Second)
	s.clear() // 4
	s.want(StateClearing)
	s.advance(40 * time.Second)
	s.want(StateClearing)
	s.raise() // 5
	s.want(StateFlapping)
	if s.l.FlapCount != 5 {
		t.Fatalf("flap count = %d", s.l.FlapCount)
	}
	s.advance(40 * time.Second)
	s.clear() // 6, stays flapping and open
	s.want(StateFlapping)
	s.advance(40 * time.Second)
	s.raise() // 7
	s.want(StateFlapping)
	if s.l.FlapCount != 7 {
		t.Fatalf("flap count = %d", s.l.FlapCount)
	}
	s.wantEvents("raised", "flap", "flap_start")

	// 5 quiet minutes with the condition on: flapping ends, the alarm is open.
	s.advance(4*time.Minute + 59*time.Second)
	s.want(StateFlapping)
	s.advance(time.Second)
	s.want(StateOpen)
	s.wantEvents("raised", "flap", "flap_start", "flap_end")
}

func TestFlappingAcrossOccurrencesAndLeavingByClear(t *testing.T) {
	// The documented case: toggling every 40 s with the default clear hold of
	// 15 s. Each occurrence clears before the next raise, the flap history is
	// carried over and the fifth transition starts the flapping.
	s := newSim(t, classParams(0, 15))
	s.raise() // 1
	s.advance(40 * time.Second)
	s.clear() // 2
	s.advance(40 * time.Second)
	s.want(StateCleared)
	s.raise() // 3: new occurrence, history carried
	s.want(StateOpen)
	s.advance(40 * time.Second)
	s.clear() // 4
	s.advance(40 * time.Second)
	s.want(StateCleared)
	s.raise() // 5
	s.want(StateFlapping)
	if s.l.FlapCount != 5 {
		t.Fatalf("flap count = %d", s.l.FlapCount)
	}
	// It goes off and stays off: after the quiet 5 minutes it is clearing and then cleared.
	s.advance(40 * time.Second)
	s.clear()
	s.want(StateFlapping)
	s.advance(5*time.Minute - time.Second)
	s.want(StateFlapping)
	s.advance(time.Second)
	s.want(StateClearing)
	s.advance(15 * time.Second)
	s.want(StateCleared)
	if want := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC).Add(200 * time.Second); !s.l.ClearedAt.Equal(want) {
		t.Fatalf("cleared_at = %v, want the time of the last raw clear %v", s.l.ClearedAt, want)
	}
	last := s.kinds[len(s.kinds)-3:]
	if !reflect.DeepEqual(last, []string{"flap_start", "flap_end", "cleared"}) {
		t.Fatalf("events = %v", s.kinds)
	}
}

func TestBlipsCountTowardsFlapping(t *testing.T) {
	// The lab's PTS Discontinuity: up for 2 s every 20 s, 15 s raise soak. No
	// occurrence opens; the third one is flapping.
	s := newSim(t, slowP)
	for i := 0; i < 2; i++ {
		s.raise()
		s.want(StateSoaking)
		s.advance(2 * time.Second)
		s.clear()
		s.want(StateCleared)
		s.advance(18 * time.Second)
	}
	s.raise()
	s.want(StateFlapping) // transitions 1..4 from the two blips, the fifth is this raise
	s.advance(2 * time.Second)
	s.clear()
	s.want(StateFlapping)
	s.wantEvents("soaking", "blip", "soaking", "blip", "flap_start")
	for _, e := range s.kinds {
		if e == "raised" || e == "cleared" {
			t.Fatalf("a flapping alarm that never held for its soak must not produce raise/clear events: %v", s.kinds)
		}
	}
}

func TestOldTransitionsFallOutOfTheWindow(t *testing.T) {
	s := newSim(t, classParams(0, 5))
	for i := 0; i < 2; i++ { // 4 transitions
		s.raise()
		s.advance(10 * time.Second)
		s.clear()
		s.advance(10 * time.Second)
	}
	s.advance(11 * time.Minute) // everything is older than the 10 minute window
	s.raise()
	s.want(StateOpen)
}

func TestParamsOverridePerClass(t *testing.T) {
	// Critical loss: immediate. Info-grade alarms soak longer.
	if p := DefaultParams(CatLoss); p.RaiseSoak != 0 || p.ClearSoak != 10*time.Second {
		t.Fatalf("loss: %+v", p)
	}
	if p := DefaultParams(CatETR290P2); p.RaiseSoak != 15*time.Second {
		t.Fatalf("p2: %+v", p)
	}
	if p := DefaultParams("no-such-category"); p.RaiseSoak != 15*time.Second || p.FlapCount != 5 {
		t.Fatalf("fallback: %+v", p)
	}
	one, two := 3, 7
	p := partial{raise: &one, flapCount: &two}.apply(classParams(15, 15))
	if p.RaiseSoak != 3*time.Second || p.ClearSoak != 15*time.Second || p.FlapCount != 7 {
		t.Fatalf("partial override: %+v", p)
	}
}

func TestLifeDoesNotRecordNoOps(t *testing.T) {
	l, _ := NewLife(time.Unix(100, 0), lossP, nil)
	if fx := l.On(time.Unix(101, 0), lossP); fx != nil || len(l.Times) != 1 {
		t.Fatal("a raise for an alarm whose condition is on changes nothing")
	}
	l.Off(time.Unix(110, 0), lossP)
	if fx := l.Off(time.Unix(111, 0), lossP); fx != nil || len(l.Times) != 2 {
		t.Fatal("a clear for an alarm whose condition is off changes nothing")
	}
	if !strings.Contains(IsActiveStates(), StateClearing) {
		t.Fatal("clearing alarms count")
	}
}

// IsActiveStates lists the states that count, for the test above.
func IsActiveStates() string {
	var out []string
	for _, s := range []string{StateSoaking, StateOpen, StateFlapping, StateClearing, StateCleared} {
		if IsActive(s) {
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}
