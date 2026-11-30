package correlation

import (
	"strings"
	"testing"
)

func identityOf(t *testing.T, s *scenario, name string) ServiceIdentity {
	t.Helper()
	snap := s.snapshot()
	for _, si := range ServiceIdentities(snap, Run(snap)) {
		if si.Name == name {
			return si
		}
	}
	t.Fatalf("no service %q", name)
	return ServiceIdentity{}
}

func TestIdentityBasisOfAUniqueNameAndOfDuplicates(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	s.chain("A", "Soccer", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.2.2.2", 5000, "10.0.0.1")})
	s.chain("A", "Jackpot", 2, []Key{udpIn("233.1.1.2", 5000, "")}, []Key{udpOut("233.2.2.3", 5000, "10.0.0.1")})
	s.chain("B", "Jackpot", 3, []Key{udpIn("233.1.1.3", 5000, "")}, []Key{udpOut("233.2.2.4", 5000, "10.0.0.2")})
	if si := identityOf(t, s, "Soccer"); si.Basis != BasisName || !si.Reliable || si.Confidence != 0.80 {
		t.Errorf("%+v", si)
	}
	snap := s.snapshot()
	n := 0
	for _, si := range ServiceIdentities(snap, Run(snap)) {
		if si.Name == "Jackpot" {
			n++
			if si.Basis != BasisName || si.Reliable || !strings.Contains(strings.Join(si.Reasons, " "), "2 services") {
				t.Errorf("a name two services share is not a reliable identity: %+v", si)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d", n)
	}
}

func TestIdentityBasisOfChannelIDs(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1")
	c := s.chain("A", "News", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.2.2.2", 5000, "10.0.0.1"), chanKey(DirOut, "news")})
	c.ots.Attrs["channelId"] = "News"
	si := identityOf(t, s, "News")
	if si.Basis != BasisChannelID || si.Confidence != 0.95 || !si.Reliable {
		t.Errorf("a channel ID on the programme: %+v", si)
	}
	// A channel ID on a whole MPTS that two services read.
	m := newScenario().device("A", "10.0.0.1")
	src, ots := m.mpts("A", 2, []Key{udpIn("233.1.1.1", 5000, ""), chanKey(DirIn, "mux")}, []Key{udpOut("233.2.2.2", 5000, "10.0.0.1")},
		func(i int) int { return i + 1 }, func(i int) string { return []string{"One", "Two"}[i] })
	src.Attrs["channelId"] = "MUX"
	_ = ots
	snap := m.snapshot()
	for _, si := range ServiceIdentities(snap, Run(snap)) {
		if si.Basis != BasisChannelID || si.Reliable || !strings.Contains(strings.Join(si.Reasons, " "), "whole transport stream") {
			t.Errorf("a channel ID on a whole MPTS names the stream, not the programme: %+v", si)
		}
	}
}

func TestIdentityOfAGeneratedName(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1")
	s.chain("A", "Program 3847 @ file.ts", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.2.2.2", 5000, "10.0.0.1")})
	si := identityOf(t, s, "Program 3847 @ file.ts")
	if si.Basis != BasisGeneric || si.Reliable || !si.Generated {
		t.Errorf("%+v", si)
	}
}

func TestIdentitiesAreSortedLeastReliableFirstAndDeterministic(t *testing.T) {
	snap := typedSnapshot(loadCorpus(t, "whole_lab"), "groups")
	a := ServiceIdentities(snap, Run(snap))
	for i := 1; i < len(a); i++ {
		if a[i].Confidence < a[i-1].Confidence {
			t.Fatalf("not sorted at %d", i)
		}
	}
	b := ServiceIdentities(rngShuffle(snap, 5), Run(rngShuffle(snap, 5)))
	if len(a) != len(b) {
		t.Fatal("two lengths")
	}
	for i := range a {
		if a[i].Anchor != b[i].Anchor || a[i].Basis != b[i].Basis || a[i].Confidence != b[i].Confidence {
			t.Fatalf("%d: %+v vs %+v", i, a[i], b[i])
		}
	}
}
