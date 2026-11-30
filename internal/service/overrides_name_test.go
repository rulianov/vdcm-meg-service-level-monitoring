package service

import (
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func named(o ProgrammeOverride, name string) ProgrammeOverride {
	o.Name = name
	return o
}

func TestCleanServiceName(t *testing.T) {
	for in, want := range map[string]string{"ESPORT": "ESPORT", "  ESPORT HD  ": "ESPORT HD", "Café ñ 日本": "Café ñ 日本", strings.Repeat("é", 120): strings.Repeat("é", 120)} {
		if got, err := CleanServiceName(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for name, in := range map[string]string{
		"empty": "", "blank": " \t ", "121 characters": strings.Repeat("é", 121), "a line break inside": "ESPORT\nHD", "a tab inside": "ESPORT\tHD",
		"NUL": "ES\x00PN", "escape": "ES\x1bPN", "line separator": "ES PN", "invalid UTF-8": "ES\xffPN",
	} {
		if got, err := CleanServiceName(in); err == nil {
			t.Errorf("%s: accepted as %q", name, got)
		}
	}
}

// The name of a one-programme override is the name of the service that holds its entities; the builder's own names are not touched.
func TestNameComponentsOneProgramme(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	for _, carry := range []bool{false, true} {
		o := named(ovr("o1", OverrideOne, pS, pO), "ESPORT")
		comps, vs := BuildDetailed(es, ed, withOv(carry, o))
		if len(comps) != 1 || comps[0].Name == "ESPORT" {
			t.Fatalf("carry=%v: the builder keeps the automatic name: %s", carry, names(comps))
		}
		auto := comps[0].Name
		out := NameComponents(comps, []ProgrammeOverride{o}, vs)
		if comps[0].Name != "ESPORT" || !out["o1"].Named {
			t.Errorf("carry=%v: %s %+v", carry, names(comps), out)
		}
		if comps[0].Anchor == "" || comps[0].Name == auto {
			t.Errorf("anchor kept, name changed: %+v", comps[0])
		}
		// Without a name nothing changes.
		comps, vs = BuildDetailed(es, ed, withOv(carry, ovr("o1", OverrideOne, pS, pO)))
		if out := NameComponents(comps, []ProgrammeOverride{ovr("o1", OverrideOne, pS, pO)}, vs); out != nil || comps[0].Name != auto {
			t.Errorf("no name, no change: %s %+v", names(comps), out)
		}
	}
}

// An override that changes nothing (the automatic rule keeps the programmes in one service) still names that service.
func TestNameComponentsWhenTheAutomaticRuleAlreadyJoins(t *testing.T) {
	es, ed := fanoutInventory(func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
		for i := range *es {
			if (*es)[i].NativeID == "oO1" || (*es)[i].NativeID == "oO2" {
				(*es)[i].Name = "Soccer"
			}
		}
	})
	o := named(ovr("o1", OverrideOne, r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")), "ESPORT")
	comps, vs := BuildDetailed(es, ed, withOv(true, o))
	if verdictOf(t, vs, "o1").Result != VerdictAlready {
		t.Fatalf("setup: %+v", vs)
	}
	NameComponents(comps, []ProgrammeOverride{o}, vs)
	if len(comps) != 1 || comps[0].Name != "ESPORT" {
		t.Errorf("%s", names(comps))
	}
}

// A service is not named by an override that does not own it: the override's entities in two services, an override that a newer one beats,
// the programme level off.
func TestNameComponentsLeavesOtherServicesAlone(t *testing.T) {
	es, ed := fanoutInventory(nil)
	pS, pO := r(vdcm.KindProcessingService, "pSoccer"), r(vdcm.KindProcessingService, "pOCI")
	// Different programmes newer than the one-programme override: the naming one is overridden.
	oneNamed := named(ovr("old", OverrideOne, pS, pO), "ESPORT")
	diff := ovr("new", OverrideDifferent, pS, pO)
	comps, vs := BuildDetailed(es, ed, withOv(true, oneNamed, diff))
	before := names(comps)
	out := NameComponents(comps, []ProgrammeOverride{oneNamed, diff}, vs)
	if names(comps) != before || out["old"].Named {
		t.Errorf("an overridden override names nothing: %s %+v", names(comps), out)
	}
	// Programme level off: the builder ignores the overrides, so there are no verdicts and nothing is named.
	comps = BuildWith(es, ed, Options{CarryOnly: true, Overrides: []ProgrammeOverride{oneNamed}})
	if out := NameComponents(comps, []ProgrammeOverride{oneNamed}, nil); strings.Contains(names(comps), "ESPORT") || out["old"].Named {
		t.Errorf("switched off: %s %+v", names(comps), out)
	}
}

func TestAssignOverrideNamesRules(t *testing.T) {
	set := func(keys ...string) map[string]bool {
		m := map[string]bool{}
		for _, k := range keys {
			m[k] = true
		}
		return m
	}
	targets := []map[string]bool{set("a", "b", "in"), set("c", "d", "in"), set("e")}
	app := func(id, name string, keys ...string) NameCandidate {
		return NameCandidate{ID: id, Name: name, Keys: keys, Result: VerdictApplied}
	}

	names, out := AssignOverrideNames([]NameCandidate{app("o1", "AB", "a", "b")}, targets)
	if !reflect.DeepEqual(names, map[int]string{0: "AB"}) || !out["o1"].Named {
		t.Errorf("one service: %v %+v", names, out)
	}
	// Entities in two services: nothing is named, and the outcome says why.
	names, out = AssignOverrideNames([]NameCandidate{app("o1", "AC", "a", "c")}, targets)
	if len(names) != 0 || out["o1"].Named || !strings.Contains(out["o1"].Reason, "different services") {
		t.Errorf("two services: %v %+v", names, out)
	}
	// An entity that is in two services (a shared input service) does not decide by itself; with another entity it narrows down.
	names, out = AssignOverrideNames([]NameCandidate{app("o1", "IN", "in", "a")}, targets)
	if names[0] != "IN" || !out["o1"].Named {
		t.Errorf("narrowed: %v %+v", names, out)
	}
	names, out = AssignOverrideNames([]NameCandidate{app("o1", "IN", "in", "in")}, targets)
	if len(names) != 0 || !strings.Contains(out["o1"].Reason, "several services") {
		t.Errorf("ambiguous: %v %+v", names, out)
	}
	// An entity that is in no service is not held against the override; none at all names nothing.
	names, _ = AssignOverrideNames([]NameCandidate{app("o1", "AB", "a", "gone")}, targets)
	if names[0] != "AB" {
		t.Errorf("a missing entity: %v", names)
	}
	names, out = AssignOverrideNames([]NameCandidate{app("o1", "X", "gone", "gone2")}, targets)
	if len(names) != 0 || out["o1"].Reason == "" {
		t.Errorf("no entity in a service: %v %+v", names, out)
	}
	// Two overrides name one service: the newer (later in the list) wins, the older says so.
	names, out = AssignOverrideNames([]NameCandidate{app("old", "OLD", "a", "b"), app("new", "NEW", "b", "in")}, targets)
	if names[0] != "NEW" || out["old"].Named || out["old"].By != "new" || !out["new"].Named {
		t.Errorf("newer wins: %v %+v", names, out)
	}
	// Two overrides name two services: both are used.
	names, _ = AssignOverrideNames([]NameCandidate{app("o1", "ONE", "a", "b"), app("o2", "TWO", "c", "d")}, targets)
	if names[0] != "ONE" || names[1] != "TWO" {
		t.Errorf("two services: %v", names)
	}
	// An override that is not applied names nothing, whatever it holds.
	for _, res := range []string{VerdictOverridden, VerdictNotPossible, VerdictNoEntities, ""} {
		names, out = AssignOverrideNames([]NameCandidate{{ID: "o", Name: "X", Keys: []string{"a", "b"}, Result: res}}, targets)
		if len(names) != 0 || out["o"].Named {
			t.Errorf("%q: %v %+v", res, names, out)
		}
	}
	// The same input gives the same answer.
	want, _ := AssignOverrideNames([]NameCandidate{app("old", "OLD", "a", "b"), app("new", "NEW", "b", "in")}, targets)
	for i := 0; i < 20; i++ {
		if got, _ := AssignOverrideNames([]NameCandidate{app("old", "OLD", "a", "b"), app("new", "NEW", "b", "in")}, targets); !reflect.DeepEqual(got, want) {
			t.Fatal("not deterministic")
		}
	}
}
