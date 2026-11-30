package service

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// ---- fixtures ---------------------------------------------------------------------------------------------------

// mpts is a transparent loop-through of an MPTS: source S holding the named programmes, routed as a whole to the
// loop-through output TS L. Programme k has serviceId sidOf(k).
type mptsShape struct {
	src, lts string
	names    []string
	sids     []int
	backups  []string // native IDs of the TS backups of the source
	srcProto string
	outProto string
	ltsName  string
	ltsAttrs map[string]any
}

func (m mptsShape) build() ([]vdcm.Entity, []vdcm.Edge) {
	proto := func(p, d string) string {
		if p == "" {
			return d
		}
		return p
	}
	es := []vdcm.Entity{
		e(vdcm.KindSource, m.src, "in "+m.src, proto(m.srcProto, "UDP"), nil),
		e(vdcm.KindOutputLTTS, m.lts, m.ltsName, proto(m.outProto, "UDP"), m.ltsAttrs),
	}
	ed := []vdcm.Edge{edge(vdcm.EdgeTSRoutes, r(vdcm.KindSource, m.src), r(vdcm.KindOutputLTTS, m.lts))}
	for k, n := range m.names {
		id := fmt.Sprintf("%s-p%d", m.src, k+1)
		sid := k + 1
		if k < len(m.sids) {
			sid = m.sids[k]
		}
		es = append(es, e(vdcm.KindInputService, id, n, "", map[string]any{"serviceId": float64(sid)}))
		ed = append(ed, edge(vdcm.EdgeContains, r(vdcm.KindSource, m.src), r(vdcm.KindInputService, id)))
	}
	for _, b := range m.backups {
		es = append(es, e(vdcm.KindSource, b, "backup "+b, "UDP", nil))
		ed = append(ed, edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, m.src), r(vdcm.KindSource, b)))
	}
	return es, ed
}

func numbered(prefix string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf("%s %d", prefix, i))
	}
	return out
}

// labLoopThroughs are the three live-lab shapes: "Syncast Sport" 5, "Multisport" 4, "Halcyon Channel" 4 programmes.
func labLoopThroughs() ([]vdcm.Entity, []vdcm.Edge) {
	var es []vdcm.Entity
	var ed []vdcm.Edge
	for i, m := range []mptsShape{
		{src: "SA", lts: "LA", ltsName: "Syncast Sport", names: numbered("Sport", 5), ltsAttrs: map[string]any{"nameSource": "generated"}},
		{src: "SB", lts: "LB", ltsName: "Multisport", names: numbered("Multi", 4)},
		{src: "SC", lts: "LC", ltsName: "Halcyon Channel", names: numbered("Hall", 4), backups: []string{"SC-bk"}},
		{src: "SD", lts: "LD", ltsName: "Single", names: []string{"Only"}},
		{src: "SE", lts: "LE", ltsName: "Empty"},
	} {
		_ = i
		a, b := m.build()
		es = append(es, a...)
		ed = append(ed, b...)
	}
	return es, ed
}

func refMap(es []vdcm.Entity) map[vdcm.Ref]vdcm.Entity {
	m := map[vdcm.Ref]vdcm.Entity{}
	for _, x := range es {
		m[x.Ref()] = x
	}
	return m
}

func splitOpt() Options { return Options{CarryOnly: true, SplitLoopThrough: true} }

func withPrefix(cs []Component, prefix string) []Component {
	var out []Component
	for _, c := range cs {
		if strings.HasPrefix(c.Anchor, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// ---- the split ---------------------------------------------------------------------------------------------------

func TestSplitLoopThroughLabShapes(t *testing.T) {
	es, ed := labLoopThroughs()
	got := loopThroughWith(refMap(es), ed, splitOpt())
	for _, tc := range []struct {
		lts   string
		n     int
		names []string
	}{
		{"LA", 5, numbered("Sport", 5)}, {"LB", 4, numbered("Multi", 4)}, {"LC", 4, numbered("Hall", 4)},
	} {
		cs := withPrefix(got, "ltts:"+tc.lts+":")
		if len(cs) != tc.n {
			t.Fatalf("%s: want %d components, got %d (%v)", tc.lts, tc.n, len(cs), anchors(got))
		}
		var names []string
		for _, c := range cs {
			names = append(names, c.Name)
			if !reflect.DeepEqual(c.Delivery, []vdcm.Ref{r(vdcm.KindOutputLTTS, tc.lts)}) {
				t.Errorf("%s: delivery %v, want the one loop-through TS", c.Anchor, c.Delivery)
			}
			if c.Members[r(vdcm.KindOutputLTTS, tc.lts)] != RoleOutputTS {
				t.Errorf("%s: the loop-through TS must be an output_ts member: %v", c.Anchor, c.Members)
			}
			if !reflect.DeepEqual(c.Functions, []string{"passthrough"}) {
				t.Errorf("%s: functions %v", c.Anchor, c.Functions)
			}
		}
		sort.Strings(names)
		if !reflect.DeepEqual(names, tc.names) {
			t.Errorf("%s: names %v, want the programme names %v", tc.lts, names, tc.names)
		}
	}
	// A single programme and an empty source keep the legacy anchor.
	for _, a := range []string{"ltts:LD", "ltts:LE"} {
		byAnchor(t, got, a)
	}
	if len(got) != 5+4+4+2 {
		t.Fatalf("components: %v", anchors(got))
	}
}

func TestSplitComponentMembers(t *testing.T) {
	es, ed := labLoopThroughs()
	got := loopThroughWith(refMap(es), ed, splitOpt())
	c := byAnchor(t, got, "ltts:LC:SC-p2")
	want := map[vdcm.Ref]string{
		r(vdcm.KindOutputLTTS, "LC"):      RoleOutputTS,
		r(vdcm.KindSource, "SC"):          RoleSource,
		r(vdcm.KindInputService, "SC-p2"): RoleInput,
		r(vdcm.KindSource, "SC-bk"):       RoleLeg,
	}
	if !reflect.DeepEqual(c.Members, want) {
		t.Errorf("members %v, want %v", c.Members, want)
	}
	if !reflect.DeepEqual(c.Legs, map[vdcm.Ref]string{r(vdcm.KindSource, "SC-bk"): "ts_backup"}) {
		t.Errorf("legs %v", c.Legs)
	}
	// An alarm on the source or the loop-through TS reaches all N; one on a programme reaches only its component.
	reach := map[vdcm.Ref]int{}
	for _, c := range withPrefix(got, "ltts:LC:") {
		for m := range c.Members {
			reach[m]++
		}
	}
	for ref, n := range reach {
		wantN := 1
		if ref.Kind == vdcm.KindSource || ref.Kind == vdcm.KindOutputLTTS {
			wantN = 4
		}
		if n != wantN {
			t.Errorf("%v is in %d components, want %d", ref, n, wantN)
		}
	}
	// The legacy backup treatment (no CarryOnly): a backup TS is a source member.
	got = loopThroughWith(refMap(es), ed, Options{SplitLoopThrough: true})
	c = byAnchor(t, got, "ltts:LC:SC-p2")
	if c.Members[r(vdcm.KindSource, "SC-bk")] != RoleSource || c.Legs != nil {
		t.Errorf("without CarryOnly the TS backup is a source member: %v %v", c.Members, c.Legs)
	}
}

func TestSplitNameAndChannel(t *testing.T) {
	m := mptsShape{src: "S", lts: "L", ltsName: "Gateway", names: []string{"Alpha", "", "Gamma"}, sids: []int{7, 8, 9},
		ltsAttrs: map[string]any{"channelId": "ch-L"}}
	es, ed := m.build()
	// Alpha has its own channel; the unnamed programme falls back to "<L name>#<serviceId>".
	for i := range es {
		if es[i].NativeID == "S-p1" {
			es[i].Attrs["channelId"] = "ch-alpha"
		}
	}
	for i := range es {
		if es[i].NativeID == "S" {
			es[i].Attrs = map[string]any{"channelId": "ch-S"}
		}
	}
	got := loopThroughWith(refMap(es), ed, splitOpt())
	a, b, c := byAnchor(t, got, "ltts:L:S-p1"), byAnchor(t, got, "ltts:L:S-p2"), byAnchor(t, got, "ltts:L:S-p3")
	if a.Name != "Alpha" || a.ChannelID != "ch-alpha" {
		t.Errorf("a: %q %q", a.Name, a.ChannelID)
	}
	if b.Name != "Gateway#8" || b.ChannelID != "ch-L" {
		t.Errorf("b: %q %q (name falls back to L#serviceId, channel to L's)", b.Name, b.ChannelID)
	}
	if c.Name != "Gamma" || c.ChannelID != "ch-L" {
		t.Errorf("c: %q %q", c.Name, c.ChannelID)
	}
	// Channel of the source when neither programme nor L has one.
	m.ltsAttrs = nil
	es, ed = m.build()
	for i := range es {
		if es[i].NativeID == "S" {
			es[i].Attrs = map[string]any{"channelId": "ch-S"}
		}
	}
	got = loopThroughWith(refMap(es), ed, splitOpt())
	if c := byAnchor(t, got, "ltts:L:S-p3"); c.ChannelID != "ch-S" {
		t.Errorf("channel %q, want the source's", c.ChannelID)
	}
}

func TestSplitProtocolConversion(t *testing.T) {
	m := mptsShape{src: "S", lts: "L", ltsName: "G", names: numbered("p", 2), srcProto: "SRT", outProto: "UDP"}
	es, ed := m.build()
	for _, c := range loopThroughWith(refMap(es), ed, splitOpt()) {
		if !reflect.DeepEqual(c.Functions, []string{"passthrough", "protocol_conversion"}) {
			t.Errorf("%s: %v", c.Anchor, c.Functions)
		}
	}
}

// ---- legacy unchanged --------------------------------------------------------------------------------------------

func TestLoopThroughWithoutFlagsIsLegacy(t *testing.T) {
	es, ed := labLoopThroughs()
	by := refMap(es)
	if got, want := loopThroughWith(by, ed, Options{}), loopThrough(by, ed, Options{}); !reflect.DeepEqual(got, want) {
		t.Errorf("zero Options must be the legacy loopThrough")
	}
	// Single and empty sources are the legacy component whatever the flags are.
	legacy := loopThrough(by, ed, splitOpt())
	for _, a := range []string{"ltts:LD", "ltts:LE"} {
		if !reflect.DeepEqual(byAnchor(t, loopThroughWith(by, ed, splitOpt()), a), byAnchor(t, legacy, a)) {
			t.Errorf("%s differs from the legacy component", a)
		}
	}
}

func TestLumpWithoutSplitWarns(t *testing.T) {
	es, ed := labLoopThroughs()
	by := refMap(es)
	got := loopThroughWith(by, ed, Options{CarryOnly: true})
	if len(got) != 5 {
		t.Fatalf("without the split there is one component per loop-through: %v", anchors(got))
	}
	c := byAnchor(t, got, "ltts:LA")
	if len(c.Warnings) != 1 || c.Warnings[0] != "loop-through unions 5 programmes: sport 1, sport 2, sport 3, sport 4, sport 5" {
		t.Errorf("warnings %v", c.Warnings)
	}
	if len(byAnchor(t, got, "ltts:LD").Warnings) != 0 {
		t.Errorf("a single programme is no union")
	}
	// Legacy model: no warnings.
	for _, c := range loopThroughWith(by, ed, Options{}) {
		if len(c.Warnings) != 0 {
			t.Errorf("legacy %s has warnings %v", c.Anchor, c.Warnings)
		}
	}
	// Two input services with one identity are not a union of programmes.
	m := mptsShape{src: "S", lts: "L", names: []string{"Same", "Same"}, sids: []int{4, 4}}
	es2, ed2 := m.build()
	_ = es2
	for _, c := range loopThroughWith(refMap(es2), ed2, Options{CarryOnly: true}) {
		if len(c.Warnings) != 0 {
			t.Errorf("one identity: %v", c.Warnings)
		}
	}
}

func TestSplitIsIndependentOfInputOrder(t *testing.T) {
	es, ed := labLoopThroughs()
	want := render(loopThroughWith(refMap(es), ed, splitOpt()))
	rng := rand.New(rand.NewSource(13))
	for i := 0; i < 30; i++ {
		es2 := append([]vdcm.Entity(nil), es...)
		ed2 := append([]vdcm.Edge(nil), ed...)
		rng.Shuffle(len(es2), func(a, b int) { es2[a], es2[b] = es2[b], es2[a] })
		rng.Shuffle(len(ed2), func(a, b int) { ed2[a], ed2[b] = ed2[b], ed2[a] })
		if got := render(loopThroughWith(refMap(es2), ed2, splitOpt())); got != want {
			t.Fatalf("shuffle %d changed the result:\n%s\nwant\n%s", i, got, want)
		}
	}
}

// ---- through BuildWith -------------------------------------------------------------------------------------------

// splitThroughBuild is true once build.go calls loopThroughWith (the hook WP13 asks for in its report). Until then
// the BuildWith tests below skip instead of failing.
func splitThroughBuild() bool {
	es, ed := (mptsShape{src: "S", lts: "L", names: numbered("p", 2)}).build()
	for _, c := range BuildWith(es, ed, splitOpt()) {
		if strings.HasPrefix(c.Anchor, "ltts:L:") {
			return true
		}
	}
	return false
}

func TestBuildWithSplitLoopThroughLab(t *testing.T) {
	if !splitThroughBuild() {
		t.Skip("build.go does not call loopThroughWith yet")
	}
	es, ed := labLoopThroughs()
	for _, opt := range []Options{splitOpt(), {SplitLoopThrough: true}} {
		got := BuildWith(es, ed, opt)
		for lts, n := range map[string]int{"LA": 5, "LB": 4, "LC": 4} {
			cs := withPrefix(got, "ltts:"+lts+":")
			if len(cs) != n {
				t.Errorf("%+v: %s has %d components, want %d", opt, lts, len(cs), n)
			}
		}
		if !sort.SliceIsSorted(got, func(i, j int) bool { return got[i].Anchor < got[j].Anchor }) {
			t.Errorf("components must be sorted by anchor")
		}
	}
	// Without the flag the lump stays.
	got := BuildWith(es, ed, Options{CarryOnly: true})
	if len(withPrefix(got, "ltts:LA:")) != 0 || len(withPrefix(got, "ltts:LA")) != 1 {
		t.Errorf("no split without SplitLoopThrough: %v", anchors(got))
	}
	// And the legacy model is Build.
	if render(BuildWith(es, ed, Options{})) != render(Build(es, ed)) {
		t.Errorf("BuildWith(Options{}) is not Build")
	}
}
