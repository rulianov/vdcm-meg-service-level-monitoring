package correlation

import (
	"testing"
	"time"
)

// The fixes of an internal note that is not part of this repository that are pure: S1 (stream ID and SSM source in the address key), S2 (an override
// wins), S3 (an established join survives a transient reason to fail), M1's rule (a name that differs in case or an operator's name
// does not veto the forward of a name twin).

func joinedBy(t *testing.T, s *scenario) bool {
	t.Helper()
	out := s.run()
	var srcs []string
	for _, e := range s.ents {
		if e.Kind == "source" {
			srcs = append(srcs, e.ID)
		}
	}
	return len(out.Services.Services) == 1 && len(out.Services.Services[0].VDCMs) == 2 && out.Services.Services[0].Twins == 1 && len(srcs) == 2
}

// S1: one SRT server can serve several channels on one port, told apart by the stream ID alone.
func TestNameTwinComparesTheStreamIDOfACaller(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"chan-1", "chan-1", true}, {"chan-1", "chan-2", false}, {"", "", true}, {"chan-1", "", false}} {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
		for _, d := range []struct{ dev, id string }{{"a", tc.a}, {"b", tc.b}} {
			src, _, _ := s.tsx(d.dev, "TSX", tsxOpt{mode: "Caller", host: "203.0.113.5", port: 9000})
			if d.id != "" {
				s.byID(src).Attrs["streamId"] = d.id
			}
		}
		if got := joinedBy(t, s); got != tc.want {
			t.Errorf("stream ids %q and %q: joined %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestNameTwinComparesTheSSMSourceOfAUDPInput(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"10.9.0.1", "10.9.0.1", true}, {"10.9.0.1", "10.9.0.2", false}, {"", "", true}, {"10.9.0.1", "", false}} {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
		for _, d := range []struct{ dev, sender string }{{"a", tc.a}, {"b", tc.b}} {
			src, _, _ := s.tsx(d.dev, "TSX", tsxOpt{proto: "UDP", host: "233.1.1.1", port: 5000})
			if d.sender != "" {
				s.byID(src).Attrs["sender"] = d.sender
			}
		}
		if got := joinedBy(t, s); got != tc.want {
			t.Errorf("senders %q and %q: joined %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// S2: an operator's same_service override is a verdict the name twin does not argue with.
func TestNameTwinYieldsToASameServiceOverride(t *testing.T) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	_, ia1, _ := s.tsx("a", "TSX", tsxOpt{})
	_, ib1, _ := s.tsx("b", "TSX", tsxOpt{})
	// a second, different service on b that the operator declares to be a's.
	_, ib2, _ := s.tsx("b", "OTHER", tsxOpt{port: 10002})
	s.ovr = []Override{{ID: "o1", Type: "same_service", EntityIDs: []string{ia1, ib2}}}
	out := s.run()
	if joined(out, ia1, ib1) {
		t.Fatalf("the name twin joined a1 and b1 although the operator joined a1 to b2: %v", serviceSummary(out))
	}
	if !joined(out, ia1, ib2) {
		t.Fatal("the override is gone")
	}
	// Without the override the name twin joins a1 and b1.
	s.ovr = nil
	if !joined(s.run(), ia1, ib1) {
		t.Fatal("no join without the override")
	}
}

// S3: a stored service already holds the two; a second service of the same name appearing on one device (a clone, a test copy) is
// ambiguous, but it does not tear the join apart.
func TestNameTwinKeepsAnEstablishedJoinWhenACloneAppears(t *testing.T) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	_, ia, _ := s.tsx("a", "TSX", tsxOpt{})
	_, ib, _ := s.tsx("b", "TSX", tsxOpt{})
	first := s.run()
	if !joined(first, ia, ib) {
		t.Fatal("no join to start from")
	}
	// The stored services as the first run left them.
	for i, x := range first.Services.Services {
		s.have = append(s.have, ExistingService{ID: "svc-" + string(rune('0'+i)), Anchor: x.Anchor, Name: x.Name, NameSource: "derived", CreatedAt: time.Unix(int64(100+i), 0), Members: x.Members})
	}
	// A clone of TSX on a, with another input: the name is now ambiguous on a.
	_, iaClone, _ := s.tsx("a", "TSX", tsxOpt{port: 10005})
	out := s.run()
	if !joined(out, ia, ib) {
		t.Fatalf("the established join fell apart when a clone appeared: %v", serviceSummary(out))
	}
	if joined(out, iaClone, ib) || joined(out, iaClone, ia) {
		t.Fatalf("the clone joined: %v", serviceSummary(out))
	}
	// Without the stored service the same snapshot joins nothing (ambiguous), so the stickiness is the stored join's.
	s.have = nil
	if joined(s.run(), ia, ib) {
		t.Fatal("ambiguous names must not join without a stored join")
	}
}

// S3: the input cannot be read for a cycle (the source lost its reception port): the stored join stays; a real change of input splits it.
func TestNameTwinKeepsAnEstablishedJoinWhileTheInputCannotBeRead(t *testing.T) {
	build := func(portB int) (*scenario, string, string) {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
		_, ia, _ := s.tsx("a", "TSX", tsxOpt{})
		src, ib, _ := s.tsx("b", "TSX", tsxOpt{})
		if portB == 0 {
			delete(s.byID(src).Attrs, "receptionPort") // partial attributes
		}
		return s, ia, ib
	}
	s, ia, ib := build(10000)
	first := s.run()
	var have []ExistingService
	for i, x := range first.Services.Services {
		have = append(have, ExistingService{ID: "svc-" + string(rune('0'+i)), Anchor: x.Anchor, Name: x.Name, NameSource: "derived", CreatedAt: time.Unix(int64(100+i), 0), Members: x.Members})
	}
	// The members of the stored services are by entity id: the new scenario must use the same ids (the builder is deterministic).
	s2, ia2, ib2 := build(0)
	if ia2 != ia || ib2 != ib {
		t.Fatal("the builder is not deterministic")
	}
	s2.have = have
	if !joined(s2.run(), ia, ib) {
		t.Fatal("partial attributes for a cycle split a healthy join")
	}
	s2.have = nil
	if joined(s2.run(), ia, ib) {
		t.Fatal("without a stored join nothing is joined when the input cannot be read")
	}
	// A real divergence of the input still splits it.
	s3 := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	s3.tsx("a", "TSX", tsxOpt{})
	s3.tsx("b", "TSX", tsxOpt{port: 10009})
	s3.have = have
	if joined(s3.run(), ia, ib) {
		t.Fatal("another port is another input: the join must go")
	}
}

// M1 (pure part): the rule that decides whether a voter is forwarded into the keeper.
func TestForwardVetoIgnoresCaseAndOperatorNamesForANameTwin(t *testing.T) {
	keeper := ExistingService{ID: "k", Name: "TSX", NameSource: "derived"}
	cases := []struct {
		voter ExistingService
		want  XService
		same  bool
	}{
		{ExistingService{Name: "TSX", NameSource: "derived"}, XService{Name: "TSX"}, true},
		{ExistingService{Name: "tsx", NameSource: "derived"}, XService{Name: "TSX"}, true},
		{ExistingService{Name: " Tsx ", NameSource: "derived"}, XService{Name: "TSX"}, true},
		{ExistingService{Name: "My TSX", NameSource: "operator"}, XService{Name: "TSX", NameTwins: 1}, true},
		{ExistingService{Name: "My TSX", NameSource: "operator"}, XService{Name: "TSX"}, false}, // not a name twin merge
		{ExistingService{Name: "Other", NameSource: "derived"}, XService{Name: "TSX", NameTwins: 1}, false},
	}
	for i, c := range cases {
		if got := sameForwardProgramme(c.voter, keeper, c.want); got != c.same {
			t.Errorf("case %d (%q): %v, want %v", i, c.voter.Name, got, c.same)
		}
	}
	op := ExistingService{ID: "k", Name: "Operator name", NameSource: "operator"}
	if !sameForwardProgramme(ExistingService{Name: "TSX", NameSource: "derived"}, op, XService{Name: "TSX", NameTwins: 2}) {
		t.Error("an operator's name on the keeper is the same programme for a name twin")
	}
}
