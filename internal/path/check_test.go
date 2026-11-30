package path

import (
	"bytes"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/appsettings"
)

// The path check (check.go, docs/DESIGN_PATH_PAIR_ROBUST.md section 9): the picture of two devices of one HA group that a label
// alone joined.

// labelledPair is two gateways of one pair (a/a or a/s) and a link from the output of the first to the input of the second that
// only a label supports: the stored link of the owner's lab.
func labelledPair(mode string, label bool, status string) (Input, gw, gw) {
	f := newFixture()
	f.device("v-1", "DGW east", inGroup("g", "main", bptr(true)))
	f.device("v-2", "DGW west", inGroup("g", "backup", bptr(true)))
	f.in.Groups = append(f.in.Groups, Group{ID: "g", Name: "oci", Type: "pair", SpareTotal: 1, Mode: mode})
	a := f.gateway("v-1", "a", "SRT", "listener :10000", "SRT", "listener :26000")
	b := f.gateway("v-2", "b", "SRT", "listener :10000", "SRT", "listener :26000")
	f.in.Links = append(f.in.Links, Link{ID: "l1", From: a.ts, To: b.src, Status: status, Confidence: 0.99, Key: "oci", Label: label})
	return f.in, a, b
}

func TestOwnerCasePairIsOneStageWithoutALink(t *testing.T) {
	for _, mode := range []string{"active_active", "active_standby"} {
		in, _, _ := labelledPair(mode, true, "auto")
		raw := Build(in)
		if len(raw.Stages) != 2 {
			t.Fatalf("mode %s: the unchecked build is the owner's picture, a chain of two stages, got %d", mode, len(raw.Stages))
		}
		g := BuildChecked(in)
		if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 2 || g.Stages[0].Redundancy != RedPair {
			t.Fatalf("mode %s: want one pair stage with both hops, got %+v", mode, g.Stages)
		}
		for _, e := range g.Edges {
			if strings.HasPrefix(e.ID, "x:") {
				t.Errorf("mode %s: a link between the two devices is drawn: %s", mode, e.ID)
			}
		}
		if len(g.Diagnostics) != 1 || g.Diagnostics[0].Code != DiagLinkSameGroupLabel || len(g.Diagnostics[0].Devices) != 2 {
			t.Fatalf("mode %s: diagnostics %+v", mode, g.Diagnostics)
		}
		for _, pm := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
			r := ProtectionReasons(g, pm)
			if mode == "active_active" && len(r) != 0 {
				t.Errorf("an active/active pair is never on backup (%s): %+v", pm, r)
			}
		}
		if mode == "active_active" && !g.Stages[0].ActiveActive() {
			t.Error("the stage must carry the active/active mode")
		}
	}
}

// The same pair, the link supported by a wire: a relay, drawn as the chain it is, with nothing to report.
func TestRelayByAWireStaysAChain(t *testing.T) {
	in, _, _ := labelledPair("active_standby", false, "auto")
	g := BuildChecked(in)
	if len(g.Stages) != 2 || len(g.Diagnostics) != 0 {
		t.Fatalf("stages %d diagnostics %+v", len(g.Stages), g.Diagnostics)
	}
	var x int
	for _, e := range g.Edges {
		if strings.HasPrefix(e.ID, "x:") {
			x++
		}
	}
	if x != 1 {
		t.Fatalf("the relay link is drawn once, got %d", x)
	}
}

// An operator's pin is a statement: a pinned label link between twins is drawn.
func TestPinnedLabelLinkInAPairIsDrawn(t *testing.T) {
	in, _, _ := labelledPair("active_standby", true, "pinned")
	if g := BuildChecked(in); len(g.Stages) != 2 || len(g.Diagnostics) != 0 {
		t.Fatalf("stages %d diagnostics %+v", len(g.Stages), g.Diagnostics)
	}
}

// A label chain between devices that are no pair is unchanged.
func TestLabelLinkBetweenUnrelatedDevicesIsUnchanged(t *testing.T) {
	f := newFixture()
	f.device("v-1", "A")
	f.device("v-2", "B")
	a := f.gateway("v-1", "a", "UDP", "233.1.1.1:5000", "UDP", "233.2.2.2:5000")
	b := f.gateway("v-2", "b", "UDP", "233.2.2.2:5000", "UDP", "233.3.3.3:5000")
	f.in.Links = append(f.in.Links, Link{ID: "l1", From: a.ts, To: b.src, Status: "auto", Confidence: 0.99, Key: "x", Label: true})
	g := BuildChecked(f.in)
	if len(g.Stages) != 2 || len(g.Diagnostics) != 0 {
		t.Fatalf("stages %d diagnostics %+v", len(g.Stages), g.Diagnostics)
	}
	if !reflect.DeepEqual(g.Stages, Build(f.in).Stages) {
		t.Fatal("the check changed a clean picture")
	}
}

// A clean path keeps its content hash: the check adds nothing to a graph it has nothing to say about.
func TestCheckLeavesACleanGraphByteIdentical(t *testing.T) {
	in := scenarioActiveActive("active_active", noop, noop)
	if got, want := encode(t, BuildChecked(in)), encode(t, Build(in)); string(got) != string(want) {
		t.Fatalf("the checked graph differs from the built one")
	}
	g, err := Checked(in, func(i Input) (Graph, error) { return Build(i), nil })
	if err != nil || g.Diagnostics != nil {
		t.Fatalf("%v %+v", err, g.Diagnostics)
	}
}

// Two devices of a pair with a third device between them: the builder shares one stage between twins that no link joins, so
// the picture can never split a pair (the check would report it: pair_split).
func TestAPairIsNeverSplitOverStages(t *testing.T) {
	f := newFixture()
	f.device("v-1", "E", inGroup("g", "main", bptr(true)))
	f.device("v-2", "C")
	f.device("v-3", "W", inGroup("g", "backup", bptr(true)))
	f.in.Groups = append(f.in.Groups, Group{ID: "g", Name: "pp", Type: "pair", SpareTotal: 1})
	e := f.gateway("v-1", "e", "UDP", "233.1.1.1:5000", "UDP", "233.2.2.2:5000")
	c := f.gateway("v-2", "c", "UDP", "233.2.2.2:5000", "UDP", "233.3.3.3:5000")
	w := f.gateway("v-3", "w", "UDP", "233.3.3.3:5000", "UDP", "233.4.4.4:5000")
	f.in.Links = append(f.in.Links, Link{ID: "l1", From: e.ts, To: c.src, Status: "auto", Confidence: 0.99, Key: "udp:233.2.2.2:5000"},
		Link{ID: "l2", From: c.ts, To: w.src, Status: "auto", Confidence: 0.99, Key: "udp:233.3.3.3:5000"})
	g := BuildChecked(f.in)
	stage := map[string]int{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			stage[h.VDCM.ID] = st.Index
		}
	}
	if stage["v-1"] != stage["v-3"] {
		t.Fatalf("the two devices of the pair are at stages %d and %d", stage["v-1"], stage["v-3"])
	}
	for _, d := range g.Diagnostics {
		if d.Code == DiagPairSplit {
			t.Fatalf("%+v", d)
		}
	}
}

func TestLinkCycleIsReported(t *testing.T) {
	f := newFixture()
	f.device("v-1", "A")
	f.device("v-2", "B")
	a := f.gateway("v-1", "a", "UDP", "233.1.1.1:5000", "UDP", "233.2.2.2:5000")
	b := f.gateway("v-2", "b", "UDP", "233.2.2.2:5000", "UDP", "233.1.1.1:5000")
	f.in.Links = append(f.in.Links, Link{ID: "l1", From: a.ts, To: b.src, Status: "auto", Confidence: 0.99, Key: "udp:233.2.2.2:5000"},
		Link{ID: "l2", From: b.ts, To: a.src, Status: "auto", Confidence: 0.99, Key: "udp:233.1.1.1:5000"})
	g := BuildChecked(f.in)
	found := false
	for _, d := range g.Diagnostics {
		if d.Code == DiagLinkCycle {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
}

// The check is as deterministic as the build: the order of the input slices changes nothing.
func TestCheckedGraphIsOrderIndependent(t *testing.T) {
	in, _, _ := labelledPair("active_active", true, "auto")
	want := encode(t, BuildChecked(in))
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 30; i++ {
		if got := encode(t, BuildChecked(shuffled(in, r))); string(got) != string(want) {
			t.Fatalf("round %d: the checked graph depends on the order of the input", i)
		}
	}
}

// The groups model draws the same picture.
func TestCheckedGroupsModelDrawsThePairToo(t *testing.T) {
	in, _, _ := labelledPair("active_active", true, "auto")
	in.Model = appsettings.ModelGroups
	g, err := Checked(in, BuildGroups)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 2 || len(g.Diagnostics) != 1 {
		t.Fatalf("stages %d diagnostics %+v", len(g.Stages), g.Diagnostics)
	}
}

// The pictures of the owner's case as goldens, built by the checked builder (the web tests draw them).
func checkedScenarios() map[string]func() Input {
	return map[string]func() Input{
		"checked_label_pair_active_active": func() Input { in, _, _ := labelledPair("active_active", true, "auto"); return in },
		"checked_label_pair_standby":       func() Input { in, _, _ := labelledPair("active_standby", true, "auto"); return in },
		"checked_relay_pair":               func() Input { in, _, _ := labelledPair("active_standby", false, "auto"); return in },
		"checked_pair_with_sibling":        pairWithSibling,
		// an internal note that is not part of this repository: the links the fixed engine stores, and the links the old engine stored.
		"checked_eunet_chain":        func() Input { in, _ := eunetInput(false, true); return in },
		"checked_eunet_stored_links": func() Input { in, _ := eunetInput(true, true); return in },
		// an internal note that is not part of this repository: the chain after the owner's loopback on xCoder-03, and the service the loopback starts.
		"checked_eunet_loopback_chain":  func() Input { in, _ := eunetLoopbackChain(); return in },
		"checked_eunet_loopback_return": func() Input { in, _ := eunetLoopbackService(); return in },
		// section 9 of the same doc: an SRT loopback (both pictures) and an HLS input that pulls its own packager's publish URL.
		"checked_loopback_srt_chain":    func() Input { in, _ := srtLoopbackInputs(); return in },
		"checked_loopback_srt_return":   func() Input { _, in := srtLoopbackInputs(); return in },
		"checked_loopback_abr_packager": func() Input { in, _ := abrLoopbackInputs(); return in },
	}
}

func TestGoldenCheckedPaths(t *testing.T) {
	for name, mk := range checkedScenarios() {
		t.Run(name, func(t *testing.T) {
			got := encode(t, BuildChecked(mk()))
			file := "testdata/" + name + ".golden.json"
			if *update {
				if err := os.WriteFile(file, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/path -update)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from %s (run with -update to accept)\n%s", name, file, got)
			}
		})
	}
}

// S4 of an internal note that is not part of this repository: a stage of a pair can also hold a device that is not in the pair (a sibling fed by the same
// output). Then, and only then, the stage lists the devices of the group, so that nothing gives the sibling the pair's badge.
func pairWithSibling() Input {
	f := newFixture()
	f.device("v-0", "Source")
	f.device("v-1", "DGW east", inGroup("g", "main", bptr(true)))
	f.device("v-2", "DGW west", inGroup("g", "backup", bptr(true)))
	f.device("v-3", "xCoder")
	f.in.Groups = append(f.in.Groups, Group{ID: "g", Name: "oci", Type: "pair", SpareTotal: 1, Mode: "active_active"})
	u := f.gateway("v-0", "u", "UDP", "233.0.0.1:5000", "UDP", "233.9.9.9:5000")
	a := f.gateway("v-1", "a", "SRT", "listener :10000", "SRT", "listener :26000")
	b := f.gateway("v-2", "b", "SRT", "listener :10000", "SRT", "listener :26000")
	x := f.gateway("v-3", "x", "UDP", "233.9.9.9:5000", "UDP", "233.8.8.8:5000")
	for i, in := range []string{a.src, b.src, x.src} {
		f.in.Links = append(f.in.Links, Link{ID: "l" + string(rune('1'+i)), From: u.ts, To: in, Status: "auto", Confidence: 0.99, Key: "udp:233.9.9.9:5000"})
	}
	return f.in
}

func TestPairStageThatHoldsANonMemberListsTheGroupDevices(t *testing.T) {
	g := BuildChecked(pairWithSibling())
	if len(g.Stages) != 2 || len(g.Stages[1].Hops) != 3 {
		t.Fatalf("stages %+v", g.Stages)
	}
	gr := g.Stages[1].HAGroup
	if gr == nil || gr.Mode != HAModeActiveActive || len(gr.Devices) != 2 || gr.Devices[0] != "v-1" || gr.Devices[1] != "v-2" {
		t.Fatalf("group %+v", gr)
	}
	if !gr.Has("v-1") || !gr.Has("v-2") || gr.Has("v-3") {
		t.Fatalf("Has: %+v", gr)
	}
	// Without the sibling the stage lists no devices and every hop is a member.
	pure := BuildChecked(scenarioActiveActive("active_active", noop, noop))
	if pure.Stages[0].HAGroup.Devices != nil || !pure.Stages[0].HAGroup.Has("anything") {
		t.Fatalf("a stage of members alone must not change: %+v", pure.Stages[0].HAGroup)
	}
	if strings.Contains(string(encode(t, pure)), `"devices"`) {
		t.Fatal("the stored graph of a pair of members alone must not change")
	}
}

// The owner's rule (a stream ID, a URL token, an RTMP stream key is never shown): a path with findings never carries what the members hold in those
// places, in the diagnostics or anywhere else.
func TestDiagnosticsNeverCarryASecret(t *testing.T) {
	const sentinel = "SENTINEL-SECRET-VALUE"
	in, _, _ := labelledPair("active_active", true, "auto")
	for i := range in.Members {
		m := &in.Members[i]
		if m.Attrs == nil {
			m.Attrs = map[string]any{}
		}
		for _, k := range []string{"streamId", "passphrase", "streamKey", "destinationUrl", "url", "serverUrls"} {
			m.Attrs[k] = sentinel
		}
	}
	g := BuildChecked(in)
	if len(g.Diagnostics) == 0 {
		t.Fatal("no diagnostics to look at")
	}
	if b := encode(t, g); strings.Contains(string(b), sentinel) {
		t.Fatalf("the path carries a secret: %s", b)
	}
}
