package service

import (
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestProgrammeBase(t *testing.T) {
	for in, want := range map[string]string{
		"AP_Bot [Video-1] (HLS)":     "ap_bot",
		"AP_Bot [Video-3] (DASH)":    "ap_bot",
		"hbx+ (HLS TS)":              "hbx+",
		"hbx+ (HLS MP4)":             "hbx+",
		"  Warden (1080p)  ":         "warden",
		"novax":                      "novax",
		"Show (live) [HD]":           "show",
		"Movie (A (B)) [x [y]]":      "movie",
		"(only qualifiers)":          "(only qualifiers)",
		"[a] (b)":                    "[a]",
		"Unbalanced (open":           "unbalanced (open",
		"Closed only)":               "closed only)",
		"The Gold Plaza":             "the gold plaza",
		"":                           "",
		"Name (1) tail":              "name (1) tail",
		"Sport 1 [Video-1] (2 of 3)": "sport 1",
	} {
		if got := ProgrammeBase(in); got != want {
			t.Errorf("ProgrammeBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProgrammeIdentityNeedsSIDOutputTSAndName(t *testing.T) {
	ts1, ts2 := vdcm.Ref{Kind: vdcm.KindOutputTS, NativeID: "T1"}, vdcm.Ref{Kind: vdcm.KindOutputTS, NativeID: "T2"}
	mk := func(name string, sid float64) vdcm.Entity {
		return e(vdcm.KindOutputService, name+"-id", name, "", map[string]any{"sid": sid})
	}
	good, nova, jeop := ProgrammeOfOutput(mk("The Gold Plaza", 1), ts1), ProgrammeOfOutput(mk("Nova Tournament", 1), ts1), ProgrammeOfOutput(mk("Jackpot", 1), ts1)
	// serviceId 1 for three programmes: SID alone is never an identity.
	for _, p := range [][2]Programme{{good, nova}, {good, jeop}, {nova, jeop}} {
		if SameProgramme(p[0], p[1]) || SameProgrammeSticky(p[0], p[1], false) {
			t.Errorf("%v and %v are not one programme (equal SID only)", p[0], p[1])
		}
	}
	if got := DistinctProgrammes([]Programme{good, nova, jeop, good}); len(got) != 3 {
		t.Errorf("distinct %v", got)
	}
	// The same programme on another output TS is another programme.
	if SameProgramme(good, ProgrammeOfOutput(mk("The Gold Plaza", 1), ts2)) {
		t.Errorf("another output TS")
	}
	if !SameProgramme(good, ProgrammeOfOutput(mk(" the gold plaza ", 1), ts1)) {
		t.Errorf("names fold")
	}
	// Input services read serviceId.
	in := ProgrammeOfInput(e(vdcm.KindInputService, "i", "X", "", map[string]any{"serviceId": 12}), ts1)
	if in.SID != 12 || in.Name != "x" || in.OutputTS != "T1" {
		t.Errorf("%+v", in)
	}
}

func TestSameProgrammeStickyAfterFailover(t *testing.T) {
	before := Programme{SID: 5, OutputTS: "T1", Name: "main feed"}
	after := Programme{SID: 5, OutputTS: "T1", Name: "backup feed"} // the outgoing service took the active leg's name
	if !SameProgrammeSticky(before, after, true) {
		t.Errorf("a member stays the same while the SID and the output TS are unchanged")
	}
	if SameProgrammeSticky(before, after, false) {
		t.Errorf("a first-time pairing with another name is refused")
	}
	if SameProgrammeSticky(before, Programme{SID: 6, OutputTS: "T1", Name: "backup feed"}, true) {
		t.Errorf("another SID is another programme")
	}
	if SameProgrammeSticky(before, Programme{SID: 5, OutputTS: "T2", Name: "backup feed"}, true) {
		t.Errorf("another output TS is another programme")
	}
	if SameProgrammeSticky(Programme{SID: 0, OutputTS: "T1", Name: "a"}, Programme{SID: 0, OutputTS: "T1", Name: "b"}, true) {
		t.Errorf("an unknown SID keeps nothing")
	}
	if !SameProgrammeSticky(before, before, false) {
		t.Errorf("equal programmes are the same")
	}
	if !SameProgrammeSticky(Programme{SID: 3, OutputTS: "T"}, Programme{SID: 3, OutputTS: "T"}, false) {
		t.Errorf("neither side has a name: the same SID is the identity (as in correlation.sameProgramme)")
	}
}

// ---- packager warning --------------------------------------------------------------------------------------------

// packagerShape: one packager packaging the output TSs of one transcoded programme, with the output services named
// svcNames (one per output TS).
func packagerShape(svcNames ...string) ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "", "UDP", nil),
		e(vdcm.KindInputService, "i", "Program 1", "", nil),
		e(vdcm.KindPackager, "pk", "pack", "", nil),
		e(vdcm.KindPackagerFormat, "f1", "", "HLS", map[string]any{"formatType": "HLS"}),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "i")),
		edge(vdcm.EdgeContains, r(vdcm.KindPackager, "pk"), r(vdcm.KindPackagerFormat, "f1")),
	}
	for k, n := range svcNames {
		ts, os := "T"+string(rune('1'+k)), "o"+string(rune('1'+k))
		es = append(es, e(vdcm.KindOutputTS, ts, "", "UDP", nil), e(vdcm.KindOutputService, os, n, "", nil))
		ed = append(ed,
			edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, ts), r(vdcm.KindOutputService, os)),
			edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "i"), r(vdcm.KindOutputService, os)),
			edge(vdcm.EdgePackages, r(vdcm.KindPackager, "pk"), r(vdcm.KindOutputTS, ts)))
	}
	return es, ed
}

// annotated builds with BuildWith and then applies annotatePackagers to freshly cleared components, so it holds
// whether or not build.go already calls it.
func annotated(es []vdcm.Entity, ed []vdcm.Edge, opt Options) []Component {
	cs := BuildWith(es, ed, opt)
	for i := range cs {
		cs[i].Warnings = nil
	}
	annotatePackagers(cs, refMap(es), ed, opt)
	return cs
}

func warningsOf(cs []Component) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Warnings...)
	}
	return out
}

func TestPackagerWarnsWhenItServesSeveralProgrammes(t *testing.T) {
	es, ed := packagerShape("Alpha (HLS)", "Beta (HLS)", "Alpha [Video-2] (DASH)")
	cs := annotated(es, ed, Options{CarryOnly: true})
	if len(cs) != 1 {
		t.Fatalf("the packager unions the three output services: %d components", len(cs))
	}
	want := []string{"packager unions 2 programmes: alpha, beta (packager pack)"}
	if got := warningsOf(cs); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings %v, want %v", got, want)
	}
	// SplitLoopThrough alone is the groups model too; the legacy model stays silent.
	if got := warningsOf(annotated(es, ed, Options{SplitLoopThrough: true})); len(got) != 1 {
		t.Errorf("split: %v", got)
	}
	if got := warningsOf(annotated(es, ed, Options{})); len(got) != 0 {
		t.Errorf("legacy must not warn: %v", got)
	}
}

func TestPackagerLadderWithDifferentNamesIsNotAWarning(t *testing.T) {
	// ABR ladders carry different names (lab AP_Bot and hbx+): one base, no warning, no veto.
	for _, names := range [][]string{
		{"AP_Bot [Video-1] (HLS)", "AP_Bot [Video-2] (HLS)", "AP_Bot [Video-3] (HLS)"},
		{"hbx+ (HLS TS)", "hbx+ (DASH)"},
		// The names of the lab packagers, as the device sends them (reference/captures/203.0.113.103).
		{"AP_Bot [Video-1] (1280x720p59.94 @ 4000 kbps)", "AP_Bot [Video-2] (1280x720p29.97 @ 3000 kbps)", "AP_Bot [Video-3] (768x432p29.97 @ 1400 kbps)"},
		{"hbx+ (1280x720p59.94 @ 1500 kbps) (MR)", "hbx+ (1920x1080p29.97 @ 6000 kbps) (MR)"},
		{"Warden (1920x1080p29.97 @ 4000 kbps) (MR)"}, {"novax (1920x1080p29.97 @ 6000 kbps) (MR)"},
		{"novax"},
		{"Warden (1080p)", "Warden (720p)"},
	} {
		es, ed := packagerShape(names...)
		cs := annotated(es, ed, Options{CarryOnly: true})
		if len(cs) != 1 || len(warningsOf(cs)) != 0 {
			t.Errorf("%v: %d components, warnings %v", names, len(cs), warningsOf(cs))
		}
	}
}

func TestPackagerWarningIsIndependentOfInputOrder(t *testing.T) {
	es, ed := packagerShape("Alpha (HLS)", "Beta (HLS)", "Gamma (HLS)", "Beta (DASH)")
	want := warningsOf(annotated(es, ed, Options{CarryOnly: true}))
	if len(want) != 1 || !strings.HasPrefix(want[0], "packager unions 3 programmes: alpha, beta, gamma") {
		t.Fatalf("%v", want)
	}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 30; i++ {
		es2 := append([]vdcm.Entity(nil), es...)
		ed2 := append([]vdcm.Edge(nil), ed...)
		rng.Shuffle(len(es2), func(a, b int) { es2[a], es2[b] = es2[b], es2[a] })
		rng.Shuffle(len(ed2), func(a, b int) { ed2[a], ed2[b] = ed2[b], ed2[a] })
		if got := warningsOf(annotated(es2, ed2, Options{CarryOnly: true})); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffle %d: %v, want %v", i, got, want)
		}
	}
}

// The whole-lab corpus is sanitised: each distinct service name became one "prog-NN" word, so the "[Video-1] (...)"
// structure that makes the live lab's AP_Bot and hbx+ ladders one base name each is gone (a ladder of three names
// reads as three programmes). The live lab has 0 warnings (checked on the raw names above); on the corpus exactly the
// two multi-name packagers warn, and nothing else does. The test pins that, so a change of the rule shows.
func TestWholeLabCorpusWarnsOnlyForMultiNamePackagers(t *testing.T) {
	names, ents, edges := corpusDevices(t)
	var got []string
	for _, dev := range names {
		for _, opt := range []Options{{CarryOnly: true}, splitOpt()} {
			cs := annotated(ents[dev], edges[dev], opt)
			if opt.SplitLoopThrough {
				for _, w := range warningsOf(cs) {
					got = append(got, dev+": "+w)
				}
			}
			// Single-programme loop-throughs keep their legacy anchors and components (the corpus has no MPTS source).
			by := refMap(ents[dev])
			g, w := loopThroughWith(by, edges[dev], opt), loopThrough(by, edges[dev], opt)
			sort.Slice(w, func(i, j int) bool { return w[i].Anchor < w[j].Anchor })
			if !reflect.DeepEqual(g, w) {
				t.Errorf("%s %+v: the split changed a lab loop-through", dev, opt)
			}
		}
		if dev != "dev-13" {
			if w := warningsOf(annotated(ents[dev], edges[dev], splitOpt())); len(w) != 0 {
				t.Errorf("%s: unexpected warnings %v", dev, w)
			}
		}
	}
	want := []string{
		"dev-13: packager unions 2 programmes: prog-229, prog-230 (packager prog-220)",
		"dev-13: packager unions 3 programmes: prog-232, prog-233, prog-234 (packager prog-40)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("warnings %v, want %v", got, want)
	}
	// The legacy model never warns.
	for _, dev := range names {
		if w := warningsOf(annotated(ents[dev], edges[dev], Options{})); len(w) != 0 {
			t.Errorf("legacy %s: %v", dev, w)
		}
	}
}
