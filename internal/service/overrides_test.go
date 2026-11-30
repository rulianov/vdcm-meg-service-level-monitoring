package service

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func ovr(id, kind string, refs ...vdcm.Ref) ProgrammeOverride {
	return ProgrammeOverride{ID: id, Kind: kind, Refs: refs}
}

func withOv(carry bool, ovs ...ProgrammeOverride) Options {
	return Options{SplitProgrammes: true, CarryOnly: carry, Overrides: ovs}
}

func verdictOf(t *testing.T, vs []OverrideVerdict, id string) OverrideVerdict {
	t.Helper()
	for _, v := range vs {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("no verdict for %s in %+v", id, vs)
	return OverrideVerdict{}
}

// "Different programme" over shapes the narrow automatic rule leaves as ONE service: the override splits them.
func TestDifferentProgrammeSplitsWhatTheAutomaticRuleKeeps(t *testing.T) {
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	for name, mut := range map[string]func(*[]vdcm.Entity, *[]vdcm.Edge){
		"equal output names": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			for i := range *es {
				if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
					(*es)[i].Name = "Soccer"
				}
			}
		},
		"an ABR ladder (a profile) in one chain": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindProfile, "pr", "720p", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeContains, r(vdcm.KindProcessingService, "pOCI"), r(vdcm.KindProfile, "pr")))
		},
		"an unnamed output service": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			for i := range *es {
				if (*es)[i].NativeID == "oO2" {
					(*es)[i].Name = " "
				}
			}
		},
		"a pass-through output of the same input": func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
			*es = append(*es, e(vdcm.KindOutputService, "oP", "Raw", "", nil))
			*ed = append(*ed, edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "in"), r(vdcm.KindOutputService, "oP")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			es, ed := fanoutInventory(mut)
			for _, carry := range []bool{false, true} {
				auto := BuildWith(es, ed, Options{SplitProgrammes: true, CarryOnly: carry})
				if len(auto) != 1 {
					t.Fatalf("carry=%v: the automatic rule leaves this as one service: %s", carry, names(auto))
				}
				got, vs := BuildDetailed(es, ed, withOv(carry, ovr("o1", OverrideDifferent, pS, pO)))
				if len(got) < 2 {
					t.Fatalf("carry=%v: %d services after the override: %s", carry, len(got), names(got))
				}
				for _, c := range got {
					if c.Members[r(vdcm.KindInputService, "in")] != RoleInput || c.Members[r(vdcm.KindSource, "S")] != RoleSource {
						t.Errorf("%s: the shared input service and its source TS are members of every programme: %v", c.Name, c.Members)
					}
				}
				var holdsS, holdsO int
				for _, c := range got {
					if _, ok := c.Members[pS]; ok {
						holdsS++
					}
					if _, ok := c.Members[pO]; ok {
						holdsO++
					}
					if _, a := c.Members[pS]; a {
						if _, b := c.Members[pO]; b {
							t.Errorf("both processing services in %s", c.Name)
						}
					}
				}
				if holdsS != 1 || holdsO != 1 {
					t.Errorf("each processing service is in exactly one service: %d %d", holdsS, holdsO)
				}
				if v := verdictOf(t, vs, "o1"); v.Result != VerdictApplied || v.SplitAt != "in" {
					t.Errorf("verdict %+v", v)
				}
			}
		})
	}
}

// Named by output services or output TSs instead of processing services: the same.
func TestDifferentProgrammeResolvesOutputsAndTransportStreams(t *testing.T) {
	es, ed := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		for i := range *es {
			if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
				(*es)[i].Name = "Soccer"
			}
		}
	})
	for _, refs := range [][]vdcm.Ref{
		{r(vdcm.KindOutputService, "oS1"), r(vdcm.KindOutputService, "oO1")},
		{r(vdcm.KindOutputTS, "tS1"), r(vdcm.KindOutputTS, "tO2")},
		{r(vdcm.KindOutputTS, "tS2"), r(vdcm.KindOutputService, "oO1")},
	} {
		got := BuildWith(es, ed, withOv(false, ovr("o", OverrideDifferent, refs...)))
		if len(got) != 2 {
			t.Errorf("%v: %d services", refs, len(got))
		}
	}
}

// The automatic split is a fan-out the operator wants joined: one programme.
func TestOneProgrammeJoinsAnAutomaticSplit(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	for _, carry := range []bool{false, true} {
		auto := BuildWith(es, ed, Options{SplitProgrammes: true, CarryOnly: carry})
		if len(auto) != 2 {
			t.Fatalf("setup: %d", len(auto))
		}
		got, vs := BuildDetailed(es, ed, withOv(carry, ovr("o1", OverrideOne, pS, pO)))
		if len(got) != 1 {
			t.Fatalf("carry=%v: one service: %s", carry, names(got))
		}
		whole := BuildWith(es, ed, Options{CarryOnly: carry})
		if !reflect.DeepEqual(whole, got) {
			t.Errorf("carry=%v: the same service as without the split: %s vs %s", carry, names(whole), names(got))
		}
		if v := verdictOf(t, vs, "o1"); v.Result != VerdictApplied {
			t.Errorf("verdict %+v", v)
		}
		// Naming the output services of two programmes does the same.
		got = BuildWith(es, ed, withOv(carry, ovr("o2", OverrideOne, r(vdcm.KindOutputService, "oS1"), r(vdcm.KindOutputService, "oO2"))))
		if len(got) != 1 {
			t.Errorf("output services: %d", len(got))
		}
	}
}

// One programme over components that are separate (here: two unrelated chains of one device) joins them.
func TestOneProgrammeJoinsSeparateComponents(t *testing.T) {
	es, ed := fanoutInventory(nil)
	es = append(es, e(vdcm.KindSource, "S2", "other", "UDP", nil), e(vdcm.KindInputService, "in2", "Other", "", map[string]any{"serviceId": 7}),
		e(vdcm.KindOutputService, "oX", "Other", "", map[string]any{"sid": 7}), e(vdcm.KindOutputTS, "tX", "UDP 1", "UDP", nil))
	ed = append(ed, edge(vdcm.EdgeContains, r(vdcm.KindSource, "S2"), r(vdcm.KindInputService, "in2")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "in2"), r(vdcm.KindOutputService, "oX")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "tX"), r(vdcm.KindOutputService, "oX")))
	if n := len(BuildWith(es, ed, Options{SplitProgrammes: true})); n != 3 {
		t.Fatalf("setup: %d", n)
	}
	got, vs := BuildDetailed(es, ed, withOv(false, ovr("o", OverrideOne, r(vdcm.KindOutputService, "oX"), r(vdcm.KindProcessingService, "pSoccer"))))
	if len(got) != 2 {
		t.Fatalf("%d: %s", len(got), names(got))
	}
	if verdictOf(t, vs, "o").Result != VerdictApplied {
		t.Errorf("%+v", vs)
	}
}

// Overrides that change nothing say so.
func TestOverridesThatChangeNothing(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	got, vs := BuildDetailed(es, ed, withOv(false, ovr("d", OverrideDifferent, pS, pO), ovr("n", OverrideDifferent, pS, r(vdcm.KindProcessingService, "gone"))))
	if len(got) != 2 {
		t.Fatalf("the automatic split stays: %d", len(got))
	}
	if v := verdictOf(t, vs, "d"); v.Result != VerdictAlready {
		t.Errorf("already separate: %+v", v)
	}
	if v := verdictOf(t, vs, "n"); v.Result != VerdictNoEntities {
		t.Errorf("an entity that does not exist: %+v", v)
	}
	// One programme where it already is one.
	es, ed = fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		for i := range *es {
			if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
				(*es)[i].Name = "Soccer"
			}
		}
	})
	_, vs = BuildDetailed(es, ed, withOv(false, ovr("o", OverrideOne, pS, pO)))
	if v := verdictOf(t, vs, "o"); v.Result != VerdictAlready {
		t.Errorf("already one: %+v", v)
	}
}

// The two processing services share an output service: there is nothing to split at; say so, change nothing.
func TestDifferentProgrammeThatCannotBeHonoured(t *testing.T) {
	es, ed := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		*ed = append(*ed, edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindOutputService, "oO1")))
	})
	before := BuildWith(es, ed, Options{SplitProgrammes: true})
	got, vs := BuildDetailed(es, ed, withOv(false, ovr("o", OverrideDifferent, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI"))))
	if !reflect.DeepEqual(before, got) {
		t.Fatalf("an override that cannot be honoured changes nothing: %s -> %s", names(before), names(got))
	}
	v := verdictOf(t, vs, "o")
	if v.Result != VerdictNotPossible || !strings.Contains(v.Reason, "nothing to split at") {
		t.Errorf("%+v", v)
	}
}

// Contradicting overrides: the newer wins, the older says it was overridden, and removing the newer one brings the older one back.
func TestContradictingOverridesNewerWins(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	oldDiff := ovr("old", OverrideDifferent, pS, pO)
	newOne := ovr("new", OverrideOne, pO, pS)
	got, vs := BuildDetailed(es, ed, withOv(false, oldDiff, newOne))
	if len(got) != 1 {
		t.Fatalf("the newer one-programme wins: %s", names(got))
	}
	if v := verdictOf(t, vs, "old"); v.Result != VerdictOverridden || v.By != "new" {
		t.Errorf("old: %+v", v)
	}
	if v := verdictOf(t, vs, "new"); v.Result != VerdictApplied {
		t.Errorf("new: %+v", v)
	}
	// The other way round: a newer "different" over an older "one".
	got, vs = BuildDetailed(es, ed, withOv(false, ovr("older", OverrideOne, pS, pO), ovr("newer", OverrideDifferent, pS, pO)))
	if len(got) != 2 {
		t.Fatalf("the newer different-programme wins: %s", names(got))
	}
	if v := verdictOf(t, vs, "older"); v.Result != VerdictOverridden || v.By != "newer" {
		t.Errorf("older: %+v", v)
	}
	// Remove the newer: the older is honoured again.
	got, vs = BuildDetailed(es, ed, withOv(false, ovr("older", OverrideOne, pS, pO)))
	if len(got) != 1 || verdictOf(t, vs, "older").Result != VerdictApplied {
		t.Errorf("back to the older: %s %+v", names(got), vs)
	}
	// Contradiction through a chain of one-programme overrides.
	es3, ed3 := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		*es = append(*es, e(vdcm.KindProcessingService, "pThird", "Third", "", nil), e(vdcm.KindOutputService, "oT", "Third", "", nil))
		*ed = append(*ed, edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "in"), r(vdcm.KindProcessingService, "pThird")),
			edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "pThird"), r(vdcm.KindOutputService, "oT")))
	})
	pT := r(vdcm.KindProcessingService, "pThird")
	_, vs = BuildDetailed(es3, ed3, withOv(false, ovr("a", OverrideDifferent, pS, pT), ovr("b", OverrideOne, pS, pO), ovr("c", OverrideOne, pO, pT)))
	if v := verdictOf(t, vs, "a"); v.Result != VerdictOverridden {
		t.Errorf("a one-programme chain S~O~T contradicts S!=T: %+v", v)
	}
	// Two overrides of the same kind never contradict.
	_, vs = BuildDetailed(es, ed, withOv(false, ovr("x", OverrideDifferent, pS, pO), ovr("y", OverrideDifferent, pO, pS)))
	if verdictOf(t, vs, "x").Result == VerdictOverridden || verdictOf(t, vs, "y").Result == VerdictOverridden {
		t.Errorf("%+v", vs)
	}
}

// Without overrides, with overrides of other kinds, with the programme level switched off: the result is the one without the code.
func TestOverridesAreInertWhenTheyShouldBe(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	for _, carry := range []bool{false, true} {
		base := BuildWith(es, ed, Options{SplitProgrammes: true, CarryOnly: carry})
		if got := BuildWith(es, ed, withOv(carry)); !reflect.DeepEqual(base, got) {
			t.Error("an empty list changes nothing")
		}
		if got := BuildWith(es, ed, withOv(carry, ProgrammeOverride{ID: "x", Kind: "same_service", Refs: []vdcm.Ref{pS, pO}})); !reflect.DeepEqual(base, got) {
			t.Error("a kind the builder does not decide changes nothing")
		}
		off := Options{SplitProgrammes: false, CarryOnly: carry, Overrides: []ProgrammeOverride{ovr("o", OverrideOne, pS, pO)}}
		if got := BuildWith(es, ed, off); !reflect.DeepEqual(BuildWith(es, ed, Options{CarryOnly: carry}), got) {
			t.Error("with the programme level off the overrides are not applied")
		}
	}
}

// The result does not depend on the order of the entities, the edges or the refs of an override.
func TestOverridesAreOrderIndependent(t *testing.T) {
	es, ed := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		for i := range *es {
			if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
				(*es)[i].Name = "Soccer"
			}
		}
	})
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	want := fmt.Sprint(componentsSummary(BuildWith(es, ed, withOv(false, ovr("o", OverrideDifferent, pS, pO)))))
	rnd := rand.New(rand.NewSource(11))
	for i := 0; i < 40; i++ {
		e2 := append([]vdcm.Entity(nil), es...)
		d2 := append([]vdcm.Edge(nil), ed...)
		rnd.Shuffle(len(e2), func(a, b int) { e2[a], e2[b] = e2[b], e2[a] })
		rnd.Shuffle(len(d2), func(a, b int) { d2[a], d2[b] = d2[b], d2[a] })
		refs := []vdcm.Ref{pS, pO}
		if i%2 == 0 {
			refs = []vdcm.Ref{pO, pS}
		}
		if got := fmt.Sprint(componentsSummary(BuildWith(e2, d2, withOv(false, ovr("o", OverrideDifferent, refs...))))); got != want {
			t.Fatalf("round %d: %s != %s", i, got, want)
		}
	}
}
