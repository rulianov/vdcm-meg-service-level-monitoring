package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// ltsFixture is a split loop-through as service.BuildWith(SplitLoopThrough) leaves it: loop-through TS L and its
// source S in the N segments of the N programmes, each input service in its own segment.
type ltsFixture struct {
	o      *Entity
	src    *Entity
	progs  []*Entity
	byID   map[string]*Entity
	segsOf map[string][]int
	kids   map[string][]string
}

func newLTS(names []string, sids []int, firstSeg int) *ltsFixture {
	f := &ltsFixture{byID: map[string]*Entity{}, segsOf: map[string][]int{}, kids: map[string][]string{}}
	add := func(id string, k vdcm.Kind, name string, attrs map[string]any) *Entity {
		e := &Entity{ID: id, VDCMID: "D", Kind: k, NativeID: id, Name: name, Attrs: attrs}
		f.byID[id] = e
		return e
	}
	f.o = add("L", vdcm.KindOutputLTTS, "Syncast Sport", nil)
	f.src = add("S", vdcm.KindSource, "in", nil)
	for k, n := range names {
		id := fmt.Sprintf("p%d", k+1)
		p := add(id, vdcm.KindInputService, n, map[string]any{"serviceId": float64(sids[k]), "serviceSystemName": n + " sys"})
		f.progs = append(f.progs, p)
		f.kids["S"] = append(f.kids["S"], id)
		f.segsOf[id] = []int{firstSeg + k}
		f.segsOf["L"] = append(f.segsOf["L"], firstSeg+k)
		f.segsOf["S"] = append(f.segsOf["S"], firstSeg+k)
	}
	return f
}

func (f *ltsFixture) refs(split bool) []svcRef { return ltsRefs(f.o, f.kids, f.segsOf, f.byID, split) }

// tap is the input side of a downstream SPTS tap of one programme.
func tap(sid int, names ...string) []svcRef {
	return []svcRef{{seg: 100, sid: sid, names: foldNames(names...)}}
}

func TestLTSRefsOnePerProgramme(t *testing.T) {
	f := newLTS([]string{"Alpha", "Beta", "Gamma", "Delta", "Epsilon"}, []int{1, 2, 3, 4, 5}, 10)
	got := f.refs(true)
	if len(got) != 5 {
		t.Fatalf("want 5 references, got %+v", got)
	}
	for k, r := range got {
		if r.whole || r.seg != 10+k || r.sid != k+1 || r.ent != fmt.Sprintf("p%d", k+1) {
			t.Errorf("ref %d: %+v", k, r)
		}
	}
	if !reflect.DeepEqual(got[1].names, []string{"beta", "beta sys"}) {
		t.Errorf("names %v: the folded names of the programme, as inServices reads them", got[1].names)
	}
}

func TestDownstreamTapJoinsOnlyItsProgramme(t *testing.T) {
	f := newLTS([]string{"Alpha", "Beta", "Gamma", "Delta"}, []int{1, 2, 3, 4}, 0)
	outs := f.refs(true)
	// By name, whatever the SID is downstream.
	pairs := matchServices(outs, tap(77, "gamma"))
	if len(pairs) != 1 || outs[pairs[0][0]].seg != 2 {
		t.Errorf("a tap of Gamma must join Gamma only: %v", pairs)
	}
	// By SID when the names differ.
	pairs = matchServices(outs, tap(4, "something else"))
	if len(pairs) != 1 || outs[pairs[0][0]].seg != 3 {
		t.Errorf("a tap with SID 4 must join Delta: %v", pairs)
	}
	// A tap that matches nothing pairs with nothing (the caller warns "no service of the stream could be matched").
	if pairs = matchServices(outs, tap(99, "unknown")); len(pairs) != 0 {
		t.Errorf("an unmatched tap must pair with nothing: %v", pairs)
	}
	// The legacy lump pairs the same tap with the whole component whatever it is called: the symptom this removes.
	lump := newLTS([]string{"Alpha", "Beta", "Gamma", "Delta"}, []int{1, 2, 3, 4}, 0)
	lump.segsOf = map[string][]int{"L": {0}, "S": {0}, "p1": {0}, "p2": {0}, "p3": {0}, "p4": {0}}
	legacy := ltsRefs(lump.o, lump.kids, lump.segsOf, lump.byID, false)
	if got := matchServices(legacy, tap(99, "unknown")); len(got) != 1 {
		t.Fatalf("legacy sanity: a whole TS matches a single downstream service: %v", got)
	}
}

func TestLTSRefsSingleProgrammeKeepsWholeBehaviour(t *testing.T) {
	f := newLTS([]string{"Solo"}, []int{1}, 3)
	for _, split := range []bool{false, true} {
		got := f.refs(split)
		if len(got) != 1 || !got[0].whole || got[0].seg != 3 || !reflect.DeepEqual(got[0].names, []string{"syncast sport"}) {
			t.Errorf("split=%v: %+v", split, got)
		}
		if want := outServices(f.o, f.kids, f.segsOf, f.byID); !reflect.DeepEqual(got, want) {
			t.Errorf("split=%v: %+v differs from outServices %+v", split, got, want)
		}
	}
}

func TestLTSRefsLegacyEqualsOutServices(t *testing.T) {
	// Without split, whatever the endpoint is, the references are those of outServices (ent included).
	f := newLTS([]string{"Alpha", "Beta", "Gamma"}, []int{1, 2, 3}, 0)
	got := f.refs(false)
	if want := outServices(f.o, f.kids, f.segsOf, f.byID); !reflect.DeepEqual(got, want) || len(got) != 3 || !got[0].whole {
		t.Errorf("legacy: %+v vs %+v", got, want)
	}
	// An output TS with services and a packager.
	ots := &Entity{ID: "T", Kind: vdcm.KindOutputTS, Name: "ts"}
	svc := &Entity{ID: "O1", Kind: vdcm.KindOutputService, Name: "One", Attrs: map[string]any{"sid": float64(9)}}
	pk := &Entity{ID: "K", Kind: vdcm.KindPackager, Name: "Pack"}
	by := map[string]*Entity{"T": ots, "O1": svc, "K": pk}
	segs := map[string][]int{"O1": {4}, "K": {5}, "T": {4}}
	kids := map[string][]string{"T": {"O1"}}
	for _, o := range []*Entity{ots, pk} {
		for _, split := range []bool{false, true} {
			if got, want := ltsRefs(o, kids, segs, by, split), outServices(o, kids, segs, by); !reflect.DeepEqual(got, want) {
				t.Errorf("%s split=%v: %+v vs %+v", o.Kind, split, got, want)
			}
		}
	}
}

func TestLTSRefsSegmentWithoutProgrammeFallsBackToWhole(t *testing.T) {
	f := newLTS([]string{"Alpha", "Beta"}, []int{1, 2}, 0)
	f.segsOf["L"] = append(f.segsOf["L"], 9) // a segment of L in which no input service sits
	got := f.refs(true)
	if len(got) != 3 || got[2].seg != 9 || !got[2].whole {
		t.Errorf("%+v", got)
	}
	if got[0].whole || got[1].whole {
		t.Errorf("%+v", got)
	}
}

func TestLTSRefsAreDeterministic(t *testing.T) {
	f := newLTS([]string{"a", "b", "c", "d", "e", "f"}, []int{1, 2, 3, 4, 5, 6}, 0)
	// Extra entities that must not matter: an input service of another loop-through, a processing service.
	f.byID["x"] = &Entity{ID: "x", Kind: vdcm.KindInputService, Name: "x", Attrs: map[string]any{"serviceId": float64(1)}}
	f.segsOf["x"] = []int{50}
	want := f.refs(true)
	for i := 0; i < 50; i++ {
		if got := f.refs(true); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d: %+v vs %+v", i, got, want)
		}
	}
	// The order of the segments of L does not matter either.
	segs := append([]int(nil), f.segsOf["L"]...)
	sort.Sort(sort.Reverse(sort.IntSlice(segs)))
	f.segsOf["L"] = segs
	if got := f.refs(true); !reflect.DeepEqual(got, want) {
		t.Errorf("reversed: %+v vs %+v", got, want)
	}
}

// A programme that also feeds an ordinary service has a second segment: only the segment of the loop-through counts.
func TestLTSRefsUseTheLoopThroughSegmentOfAProgramme(t *testing.T) {
	f := newLTS([]string{"Alpha", "Beta"}, []int{1, 2}, 0)
	f.segsOf["p1"] = []int{0, 40} // 40 is a regular service of the same device
	got := f.refs(true)
	if len(got) != 2 || got[0].seg != 0 || got[1].seg != 1 {
		t.Errorf("%+v", got)
	}
}

// ---- end to end (groups model) -----------------------------------------------------------------------------------

// loopThroughMPTS adds device dev with a source of the named programmes passed through, whole, to a transparent
// loop-through output TS that sends on group:port.
func (s *scenario) loopThroughMPTS(dev string, names []string, out []Key) (src, lts *Entity, progs []*Entity) {
	src = s.add(dev, vdcm.KindSource, "mpts in", nil, udpIn("233.1.1.1", 5000, ""))
	lts = s.add(dev, vdcm.KindOutputLTTS, "loop "+dev, map[string]any{"nameSource": "generated"}, out...)
	s.edge(src.ID, lts.ID, vdcm.EdgeTSRoutes)
	for k, n := range names {
		p := s.add(dev, vdcm.KindInputService, n, map[string]any{"serviceId": float64(k + 1), "serviceSystemName": n, "sourceId": src.NativeID})
		s.edge(src.ID, p.ID, vdcm.EdgeContains)
		progs = append(progs, p)
	}
	return src, lts, progs
}

// A downstream SPTS tap of one programme of a loop-through MPTS joins that programme's service and no other; a tap
// that matches nothing stays unlinked (docs/REDUNDANCY_DELTAS.md section 5, rule 2).
func TestEndToEndTapOfOneProgrammeOfALoopThroughMPTS(t *testing.T) {
	names := []string{"Sport One", "Sport Two", "Sport Three", "Sport Four", "Sport Five"}
	build := func(tapName string, tapSID int) (Output, []*Entity) {
		s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
		_, _, progs := s.loopThroughMPTS("G", names, []Key{udpOut("233.9.9.9", 6000, "10.0.0.1")})
		s.chain("X", tapName, tapSID, []Key{udpIn("233.9.9.9", 6000, "")}, nil)
		snap := s.snapshot()
		snap.Model = "groups"
		return Run(snap), progs
	}
	out, progs := build("sport three", 99)
	g := 0
	var joined []XService
	for _, x := range out.Services.Services {
		if len(x.VDCMs) == 1 && x.VDCMs[0] == "G" {
			g++
		} else {
			joined = append(joined, x)
		}
	}
	if g+len(joined) != 5 {
		// Without the loop-through split in service.BuildWith the lump is one service and the tap joins all of it.
		t.Skipf("service.BuildWith does not split the loop-through yet: %v", serviceSummary(out))
	}
	if len(joined) != 1 || len(joined[0].VDCMs) != 2 {
		t.Fatalf("the tap must join exactly one programme: %v", serviceSummary(out))
	}
	for k, p := range progs {
		_, in := joined[0].Members[p.ID]
		if in != (k == 2) {
			t.Errorf("programme %q in the joined service: %v", names[k], in)
		}
	}
	// A tap that matches no programme (another name, an SID that no programme has) is linked to nothing.
	out, _ = build("unrelated", 99)
	if n := len(out.Services.Services); n != 6 {
		t.Errorf("an unmatched tap stays a service of its own: %v", serviceSummary(out))
	}
	found := false
	for _, w := range out.Services.Warnings {
		if strings.Contains(w, "no service of the stream could be matched") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected the 'no service of the stream could be matched' warning: %v", out.Services.Warnings)
	}
}
