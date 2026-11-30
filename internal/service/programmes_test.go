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

// The lab's Source device: one file input, input service "Soccer", processed by the processing services "Soccer" and "OCI"; each delivers
// two output services under its own name on its own output TSs (docs/DESIGN_PROGRAMME_LEVEL.md section 1).
func fanoutInventory(mutate func(es *[]vdcm.Entity, ed *[]vdcm.Edge)) ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "S", "SPRT.trp", "TSFILE", map[string]any{"channelId": ""}),
		e(vdcm.KindInputService, "in", "Soccer", "", map[string]any{"serviceId": 1}),
		e(vdcm.KindProcessingService, "pSoccer", "Soccer", "", nil),
		e(vdcm.KindProcessingService, "pOCI", "OCI", "", nil),
		e(vdcm.KindOutputTS, "tS1", "SRT :26006", "SRT", nil),
		e(vdcm.KindOutputTS, "tS2", "UDP 233.31.1.8:50000", "UDP", nil),
		e(vdcm.KindOutputTS, "tO1", "SRT :26015", "SRT", nil),
		e(vdcm.KindOutputTS, "tO2", "SRT :26016", "SRT", nil),
		e(vdcm.KindOutputService, "oS1", "Soccer", "", map[string]any{"sid": 1}),
		e(vdcm.KindOutputService, "oS2", "Soccer", "", map[string]any{"sid": 1}),
		e(vdcm.KindOutputService, "oO1", "OCI", "", map[string]any{"sid": 1}),
		e(vdcm.KindOutputService, "oO2", "OCI", "", map[string]any{"sid": 1}),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "in")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "in"), r(vdcm.KindProcessingService, "pSoccer")),
		edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "in"), r(vdcm.KindProcessingService, "pOCI")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindOutputService, "oS1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindOutputService, "oS2")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pOCI"), r(vdcm.KindOutputService, "oO1")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pOCI"), r(vdcm.KindOutputService, "oO2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "tS1"), r(vdcm.KindOutputService, "oS1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "tS2"), r(vdcm.KindOutputService, "oS2")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "tO1"), r(vdcm.KindOutputService, "oO1")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "tO2"), r(vdcm.KindOutputService, "oO2")),
	}
	if mutate != nil {
		mutate(&es, &ed)
	}
	return es, ed
}

func names(cs []Component) string {
	var n []string
	for _, c := range cs {
		n = append(n, c.Name)
	}
	sort.Strings(n)
	return strings.Join(n, ",")
}

func TestTheSourceDeviceOfTheLabIsTwoServicesWhenSplit(t *testing.T) {
	es, ed := fanoutInventory(nil)
	whole := BuildWith(es, ed, Options{})
	if len(whole) != 1 {
		t.Fatalf("without the split it is one component, as it always was: %d", len(whole))
	}
	for _, opt := range []Options{{SplitProgrammes: true}, {SplitProgrammes: true, CarryOnly: true, SplitLoopThrough: true}} {
		got := BuildWith(es, ed, opt)
		if len(got) != 2 || names(got) != "OCI,Soccer" {
			t.Fatalf("%+v: %d components %s", opt, len(got), names(got))
		}
		for _, c := range got {
			if c.Members[r(vdcm.KindInputService, "in")] != RoleInput || c.Members[r(vdcm.KindSource, "S")] != RoleSource {
				t.Errorf("%s: the shared input service and its source TS are members of every programme: %v", c.Name, c.Members)
			}
			want := map[string][]string{"Soccer": {"oS1", "oS2"}, "OCI": {"oO1", "oO2"}}[c.Name]
			var have []string
			for _, d := range c.Delivery {
				have = append(have, d.NativeID)
			}
			if !reflect.DeepEqual(have, want) {
				t.Errorf("%s delivers %v, want %v", c.Name, have, want)
			}
			other := map[string]string{"Soccer": "pOCI", "OCI": "pSoccer"}[c.Name]
			if _, in := c.Members[r(vdcm.KindProcessingService, other)]; in {
				t.Errorf("%s holds the processing service of the other programme", c.Name)
			}
			if c.Functions == nil {
				t.Errorf("%s has no functions", c.Name)
			}
		}
		// The anchors differ, and the smaller one is the anchor the merged component had.
		if got[0].Anchor == got[1].Anchor {
			t.Error("two programmes, one anchor")
		}
		merged := whole[0].Anchor
		if got[0].Anchor != merged && got[1].Anchor != merged {
			t.Errorf("neither programme keeps the anchor %s of the merged component: %s %s", merged, got[0].Anchor, got[1].Anchor)
		}
	}
}

// Every shape that is one programme today stays one component.
func TestFanoutsThatAreOneProgrammeAreNotSplit(t *testing.T) {
	split := Options{SplitProgrammes: true}
	for name, mut := range map[string]func(*[]vdcm.Entity, *[]vdcm.Edge){
		"equal output names (a renamed processing service in front of the same outputs)": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			for i := range *es {
				if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
					(*es)[i].Name = "Soccer"
				}
			}
		},
		"a pass-through output of the same input": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindOutputService, "oP", "Raw", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "in"), r(vdcm.KindOutputService, "oP")))
		},
		"an unnamed output service": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			for i := range *es {
				if (*es)[i].NativeID == "oO2" {
					(*es)[i].Name = " "
				}
			}
		},
		"an ABR ladder (a profile) in one chain": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindProfile, "pr", "720p", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "pOCI"), r(vdcm.KindProfile, "pr")))
		},
		"a decode output": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindDecodeOutput, "dec", "SDI 1", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeProcesses, r(vdcm.KindProcessingService, "pOCI"), r(vdcm.KindDecodeOutput, "dec")))
		},
		"an alternate input of the same group": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindInputService, "alt", "Soccer ALT", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeAlternate, r(vdcm.KindInputService, "alt"), r(vdcm.KindProcessingService, "pOCI")))
		},
		"a second input into one processing service": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindInputService, "in2", "Other", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "in2"), r(vdcm.KindProcessingService, "pOCI")))
		},
		"an output service shared by both chains": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*ed = append(*ed, edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindOutputService, "oO1")))
		},
		"a packaged output TS": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindPackager, "pk", "pk", "", nil))
			*ed = append(*ed, edge(vdcm.EdgePackages, r(vdcm.KindPackager, "pk"), r(vdcm.KindOutputTS, "tO1")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			es, ed := fanoutInventory(mut)
			for _, opt := range []Options{split, {SplitProgrammes: true, CarryOnly: true}} {
				before := BuildWith(es, ed, Options{CarryOnly: opt.CarryOnly})
				after := BuildWith(es, ed, opt)
				if !reflect.DeepEqual(before, after) {
					t.Fatalf("%+v: the split changed a fan-out that is one programme: %s -> %s", opt, names(before), names(after))
				}
			}
		})
	}
}

// Three programmes, two of them with the same output names (one programme): two components.
func TestSplitCountsProgrammesNotProcessingServices(t *testing.T) {
	es, ed := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		*es = append(*es, e(vdcm.KindProcessingService, "pOCI2", "OCI backup chain", "", nil), e(vdcm.KindOutputService, "oO3", "OCI", "", nil))
		*ed = append(*ed, edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "in"), r(vdcm.KindProcessingService, "pOCI2")),
			edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pOCI2"), r(vdcm.KindOutputService, "oO3")))
	})
	got := BuildWith(es, ed, Options{SplitProgrammes: true})
	if len(got) != 2 {
		t.Fatalf("%d components: %s", len(got), names(got))
	}
	for _, c := range got {
		if c.Name == "OCI" && (len(c.Delivery) != 3 || c.Members[r(vdcm.KindProcessingService, "pOCI2")] != RoleProcessing) {
			t.Errorf("both chains with the output name OCI are one programme: %v", c.Delivery)
		}
	}
}

// The result does not depend on the order of the entities and edges.
func TestSplitIsOrderIndependent(t *testing.T) {
	es, ed := fanoutInventory(nil)
	want := fmt.Sprint(componentsSummary(BuildWith(es, ed, Options{SplitProgrammes: true})))
	rnd := rand.New(rand.NewSource(3))
	for i := 0; i < 40; i++ {
		e2 := append([]vdcm.Entity(nil), es...)
		d2 := append([]vdcm.Edge(nil), ed...)
		rnd.Shuffle(len(e2), func(a, b int) { e2[a], e2[b] = e2[b], e2[a] })
		rnd.Shuffle(len(d2), func(a, b int) { d2[a], d2[b] = d2[b], d2[a] })
		if got := fmt.Sprint(componentsSummary(BuildWith(e2, d2, Options{SplitProgrammes: true}))); got != want {
			t.Fatalf("round %d: %s != %s", i, got, want)
		}
	}
}

func componentsSummary(cs []Component) []string {
	var out []string
	for _, c := range cs {
		var m []string
		for ref, role := range c.Members {
			m = append(m, string(ref.Kind)+":"+ref.NativeID+":"+role)
		}
		sort.Strings(m)
		out = append(out, c.Anchor+"|"+c.Name+"|"+strings.Join(m, ","))
	}
	sort.Strings(out)
	return out
}

func TestFallbackNames(t *testing.T) {
	for _, c := range []struct {
		in    string
		want  string
		isGen bool
	}{
		{"Program 3847", "Program 3847 @ SPRT.trp", true},
		{"program 1", "program 1 @ SPRT.trp", true},
		{"Service01", "Service01 @ SPRT.trp", true},
		{"Program", "Program @ SPRT.trp", true},
		{"Soccer", "Soccer", false},
		{"Programme Guide", "Programme Guide", false},
		{"Skiff Cinema 24", "Skiff Cinema 24", false},
	} {
		if IsGenericName(c.in) != c.isGen {
			t.Errorf("IsGenericName(%q) = %v", c.in, !c.isGen)
		}
		es := []vdcm.Entity{
			e(vdcm.KindSource, "S", "SPRT.trp", "TSFILE", nil),
			e(vdcm.KindInputService, "in", c.in, "", nil),
			e(vdcm.KindOutputService, "o", c.in, "", map[string]any{"sid": 7}),
		}
		ed := []vdcm.Edge{edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "in")), edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "in"), r(vdcm.KindOutputService, "o"))}
		off := BuildWith(es, ed, Options{})
		on := BuildWith(es, ed, Options{FallbackNames: true})
		if off[0].Name != c.in && !(strings.TrimSpace(c.in) == "") {
			t.Errorf("without the switch the name is as picked: %q", off[0].Name)
		}
		if on[0].Name != c.want {
			t.Errorf("%q: got %q want %q", c.in, on[0].Name, c.want)
		}
		if on[0].Anchor != off[0].Anchor {
			t.Errorf("the anchor, which is the identity, must not depend on the name")
		}
	}
	// A name that is the anchor (no name at all): "Service <sid> @ <source>".
	es := []vdcm.Entity{e(vdcm.KindSource, "S", "233.1.1.1:5000", "UDP", nil), e(vdcm.KindOutputService, "o1", "", "", map[string]any{"sid": 7})}
	ed := []vdcm.Edge{edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "in"), r(vdcm.KindOutputService, "o1"))}
	es = append(es, e(vdcm.KindInputService, "in", "", "", nil))
	ed = append(ed, edge(vdcm.EdgeContains, r(vdcm.KindSource, "S"), r(vdcm.KindInputService, "in")))
	if got := BuildWith(es, ed, Options{FallbackNames: true}); len(got) != 1 || got[0].Name != "Service 7 @ 233.1.1.1:5000" {
		t.Errorf("%+v", got)
	}
}

func TestGeneratedBase(t *testing.T) {
	for in, want := range map[string]struct {
		base string
		ok   bool
	}{
		"Program 5 @ fileA.ts":  {"Program 5", true},
		"Service 7 @ 233.1.1.1": {"Service 7", true},
		"News @ 6":              {"News @ 6", false},
		"Soccer":                {"Soccer", false},
		" @ x":                  {" @ x", false},
	} {
		if b, ok := GeneratedBase(in); b != want.base || ok != want.ok {
			t.Errorf("GeneratedBase(%q) = %q, %v", in, b, ok)
		}
	}
}
