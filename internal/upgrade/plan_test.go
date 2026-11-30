package upgrade

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func bp(b bool) *bool { return &b }

func pair(g, mainID, backupID string, mainActive *bool) []Device {
	var backupActive *bool
	if mainActive != nil {
		backupActive = bp(!*mainActive)
	}
	return []Device{
		{ID: mainID, Name: mainID, HAGroupID: g, HAGroupName: "pair-" + g, HAGroupMode: "active_standby", HARole: "main", NodeActive: mainActive, SWVersion: "26.1"},
		{ID: backupID, Name: backupID, HAGroupID: g, HAGroupName: "pair-" + g, HAGroupMode: "active_standby", HARole: "backup", NodeActive: backupActive, SWVersion: "26.1"},
	}
}

func waves(p Plan) map[string]int {
	m := map[string]int{}
	for _, t := range p.Targets {
		m[t.VDCMID] = t.Wave
	}
	return m
}

func target(p Plan, id string) Target {
	for _, t := range p.Targets {
		if t.VDCMID == id {
			return t
		}
	}
	return Target{}
}

func TestPlanHARollingStandbyFirstAndGateOnActive(t *testing.T) {
	p, err := BuildPlan(pair("g1", "m1", "b1", bp(true)), Options{Strategy: StrategyHARolling})
	if err != nil {
		t.Fatal(err)
	}
	w := waves(p)
	if w["b1"] != 0 || w["m1"] != 1 || p.Waves != 2 {
		t.Fatalf("waves = %v (%d), want backup 0, main 1", w, p.Waves)
	}
	if target(p, "b1").NeedsSwitchover || !target(p, "m1").NeedsSwitchover {
		t.Fatalf("only the active main needs the switch-over: %+v", p.Targets)
	}
}

func TestPlanHARollingFollowsActualActiveLeg(t *testing.T) {
	// The backup carries the services now (after a failover): the main is the standby and goes first.
	p, err := BuildPlan(pair("g1", "m1", "b1", bp(false)), Options{Strategy: StrategyHARolling})
	if err != nil {
		t.Fatal(err)
	}
	w := waves(p)
	if w["m1"] != 0 || w["b1"] != 1 {
		t.Fatalf("waves = %v, want the inactive main first", w)
	}
	if !target(p, "b1").NeedsSwitchover {
		t.Fatal("the active backup must be gated")
	}
}

func TestPlanUnknownStateBackupFirstWithWarning(t *testing.T) {
	p, err := BuildPlan(pair("g1", "m1", "b1", nil), Options{Strategy: StrategyHARolling})
	if err != nil {
		t.Fatal(err)
	}
	if w := waves(p); w["b1"] != 0 || w["m1"] != 1 {
		t.Fatalf("waves = %v", w)
	}
	if !target(p, "b1").NeedsSwitchover || !target(p, "m1").NeedsSwitchover {
		t.Fatal("with an unknown state both legs may be active and are gated")
	}
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "not known") {
		t.Fatalf("warnings = %v", p.Warnings)
	}
}

func TestPlanRollingBatchesNeverSplitAPairIntoOneBatch(t *testing.T) {
	devs := append(pair("g1", "m1", "b1", bp(true)), pair("g2", "m2", "b2", bp(true))...)
	devs = append(devs, Device{ID: "s1", Name: "s1"}, Device{ID: "s2", Name: "s2"})
	p, err := BuildPlan(devs, Options{Strategy: StrategyRolling, MaxUnavailable: 2})
	if err != nil {
		t.Fatal(err)
	}
	w := waves(p)
	// Stage 0: b1 b2 | s1 s2 ; stage 1: m1 m2.
	if w["b1"] != w["b2"] || w["m1"] != w["m2"] || w["b1"] >= w["m1"] {
		t.Fatalf("waves = %v", w)
	}
	if w["b1"] == w["m1"] || w["b2"] == w["m2"] {
		t.Fatalf("a pair in one batch: %v", w)
	}
	per := map[int]int{}
	for _, t2 := range p.Targets {
		per[t2.Wave]++
		if t2.NeedsSwitchover {
			t.Fatalf("rolling has no gate: %+v", t2)
		}
	}
	for wv, n := range per {
		if n > 2 {
			t.Fatalf("wave %d has %d devices, max 2", wv, n)
		}
	}
}

func TestPlanBulkNeedsAcknowledgement(t *testing.T) {
	devs := pair("g1", "m1", "b1", bp(true))
	_, err := BuildPlan(devs, Options{Strategy: StrategyBulk})
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Field != "acknowledgeOnAir" {
		t.Fatalf("err = %v", err)
	}
	p, err := BuildPlan(devs, Options{Strategy: StrategyBulk, AcknowledgeOnAir: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Waves != 1 {
		t.Fatalf("bulk waves = %d", p.Waves)
	}
	all := strings.Join(p.Warnings, "\n")
	if !strings.Contains(all, "off air") || !strings.Contains(all, "Both devices of pair-g1") {
		t.Fatalf("warnings = %v", p.Warnings)
	}
}

func TestPlanSingleAndValidation(t *testing.T) {
	if _, err := BuildPlan([]Device{{ID: "a"}, {ID: "b"}}, Options{Strategy: StrategySingle}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("two devices with single: %v", err)
	}
	if _, err := BuildPlan([]Device{{ID: "a"}, {ID: "a"}}, Options{Strategy: StrategyRolling}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := BuildPlan(nil, Options{Strategy: StrategyRolling}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := BuildPlan([]Device{{ID: "a"}}, Options{Strategy: "yolo"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("strategy: %v", err)
	}
	p, err := BuildPlan([]Device{{ID: "a", Name: "A", SWVersion: "1"}}, Options{Strategy: StrategySingle})
	if err != nil || len(p.Targets) != 1 || p.Targets[0].HARole != "standalone" || p.Targets[0].VersionBefore != "1" {
		t.Fatalf("plan = %+v, %v", p, err)
	}
}

func TestPlanLonePairMemberWarns(t *testing.T) {
	devs := pair("g1", "m1", "b1", bp(true))[:1] // only the active main
	p, err := BuildPlan(devs, Options{Strategy: StrategyHARolling})
	if err != nil {
		t.Fatal(err)
	}
	if !target(p, "m1").NeedsSwitchover || !strings.Contains(strings.Join(p.Warnings, "\n"), "partner is not in this job") {
		t.Fatalf("plan = %+v", p)
	}
}

func TestPlanActiveActiveNoGate(t *testing.T) {
	devs := pair("g1", "m1", "b1", bp(true))
	for i := range devs {
		devs[i].HAGroupMode = "active_active"
		devs[i].NodeActive = bp(true)
	}
	p, err := BuildPlan(devs, Options{Strategy: StrategyHARolling})
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range p.Targets {
		if tg.NeedsSwitchover {
			t.Fatalf("active/active pair gated: %+v", tg)
		}
	}
	if w := waves(p); w["m1"] == w["b1"] {
		t.Fatalf("active/active legs in one wave: %v", w)
	}
}

// The preview is sent as JSON and read by the page as lists: a plan with nothing to warn about must say [], never null
// (the page read null.length and fell over, so no plan could be previewed or created).
func TestPlanJSONHasNoNullLists(t *testing.T) {
	for _, st := range []Strategy{StrategySingle, StrategyHARolling, StrategyBulk} {
		devs := []Device{{ID: "a", Name: "a", NodeActive: bp(true)}}
		o := Options{Strategy: st, AcknowledgeOnAir: true}
		p, err := BuildPlan(devs, o)
		if err != nil {
			t.Fatalf("%s: %v", st, err)
		}
		b, _ := json.Marshal(p)
		if strings.Contains(string(b), "null") {
			t.Errorf("%s: the plan has a null list: %s", st, b)
		}
	}
}
