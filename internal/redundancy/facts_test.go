package redundancy

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

func TestLossVerdict(t *testing.T) {
	fl := func(kv ...any) map[string]float64 {
		m := map[string]float64{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1].(float64)
		}
		return m
	}
	rows := []struct {
		name string
		sets []map[string]float64
		want string // "", "true", "false"
	}{
		{"no gauge", []map[string]float64{fl("Input_InBackup", 0.0)}, ""},
		{"nothing", nil, ""},
		{"TS loss", []map[string]float64{fl("Input_TSLoss", 1.0)}, "true"},
		{"TS fine", []map[string]float64{fl("Input_TSLoss", 0.0)}, "false"},
		{"service loss", []map[string]float64{fl("Input_Svc_Loss", 1.0)}, "true"},
		{"service not present", []map[string]float64{fl("Input_Svc_Present", 0.0)}, "true"},
		{"service present", []map[string]float64{fl("Input_Svc_Present", 1.0)}, "false"},
		{"service fine but its source in loss", []map[string]float64{fl("Input_Svc_Loss", 0.0, "Input_Svc_Present", 1.0), fl("Input_TSLoss", 1.0)}, "true"},
		{"all present and fine", []map[string]float64{fl("Input_Svc_Loss", 0.0, "Input_Svc_Present", 1.0), fl("Input_TSLoss", 0.0)}, "false"},
		{"only the parent has a gauge", []map[string]float64{{}, fl("Input_TSLoss", 0.0)}, "false"},
	}
	for _, r := range rows {
		got := lossVerdict(r.sets...)
		s := ""
		if got != nil {
			s = "false"
			if *got {
				s = "true"
			}
		}
		if s != r.want {
			t.Errorf("%s: %q, want %q", r.name, s, r.want)
		}
	}
}

func TestLegFactsOfUnknownsAreNeverLost(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	ents := map[string]entityInfo{
		"e1": {vdcm: "d1", kind: "source", protocol: "SRT", recvState: "Inactive", recvMode: "Auto"},
		"e2": {vdcm: "d2", kind: "source", removed: true},
		"e3": {vdcm: "d9", kind: "source"},
		"e4": {vdcm: "d3", kind: "source"},
		"is": {vdcm: "d1", kind: "input_service"},
		"sr": {vdcm: "d1", kind: "source", protocol: "UDP", recvState: "Active"},
	}
	devs := map[string]vdcmInfo{"d1": {reachable: true, nodeInactive: true}, "d2": {reachable: true}, "d3": {neverPolled: true}}
	flags := map[string]flagRow{"e1": {flags: map[string]float64{"Input_TSLoss": 1}, at: now}, "sr": {flags: map[string]float64{"Input_TSLoss": 0}, at: now.Add(-time.Minute)}}
	alarms := map[string][]string{"sr": {"alarm TS Loss (critical)"}}
	parents := map[string][]string{"is": {"sr"}}

	lf := legFactsOf("e1", ents, devs, flags, alarms, parents, "d1")
	if !lf.Reachable || lf.Loss == nil || !*lf.Loss || lf.Protocol != "SRT" || lf.ReceiveState != "Inactive" || lf.ReceiveMode != "Auto" || !lf.NodeInactive || !lf.FlagsAt.Equal(now) {
		t.Fatalf("%+v", lf)
	}
	if lf := legFactsOf("", ents, devs, flags, alarms, parents, "d1"); lf.Reachable || lf.Loss != nil {
		t.Fatalf("a virtual leg has no facts: %+v", lf)
	}
	for _, id := range []string{"e2", "e3", "nope"} {
		lf := legFactsOf(id, ents, devs, flags, alarms, parents, "d1")
		if !lf.Reachable || lf.Loss != nil || !lf.FlagsAt.IsZero() || len(lf.Alarms) != 0 {
			t.Fatalf("%s: removed or unknown entities and devices are unknown, not lost: %+v", id, lf)
		}
	}
	if lf := legFactsOf("e4", ents, devs, flags, alarms, parents, "d3"); !lf.Reachable || lf.Loss != nil {
		t.Fatalf("a device never polled is unknown: %+v", lf)
	}
	// an input service takes the alarms, the gauge and the protocol of its source
	lf = legFactsOf("is", ents, devs, flags, alarms, parents, "d1")
	if len(lf.Alarms) != 1 || lf.Protocol != "UDP" || lf.Loss == nil || *lf.Loss || !lf.FlagsAt.Equal(now.Add(-time.Minute)) || lf.ReceiveState != "Active" {
		t.Fatalf("%+v", lf)
	}
	h, _, _ := redgroup.LegHealthOf(redgroup.Group{Legs: []redgroup.Leg{{}}}, 0, legFactsOf("e2", ents, devs, flags, alarms, parents, "d1"), false)
	if h != redgroup.LegUnknown {
		t.Fatalf("%s", h)
	}
}

func TestEnsureGroupsFillsAPathThatLacksThem(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	other := gTS("o", "Floating", "Always", 1, 0)
	other.VDCMID = "Z"
	owners := map[string][]string{g.OwnerEntityID: {"s1"}, other.OwnerEntityID: {"s1"}}
	// a legacy path: a hop of device A, no groups
	legacy := Service{ID: "s1", Name: "svc", Graph: path.Graph{Stages: []path.Stage{{Index: 1, Redundancy: path.RedNone, Hops: []path.Hop{
		{VDCM: path.VDCMRef{ID: "A", Name: "dev-A", Reachable: true}, Active: true}}}}}}
	out := ensureGroups([]Service{legacy}, []redgroup.Group{g, other}, owners, map[string]string{"Z": "dev-Z"})
	if len(legacy.Graph.Stages) != 1 || len(legacy.Graph.Stages[0].Hops[0].Groups) != 0 {
		t.Fatal("the loaded service is not modified")
	}
	st := out[0].Graph.Stages
	if len(st) != 2 || len(st[0].Hops[0].Groups) != 1 || st[0].Hops[0].Groups[0].ID != g.ID {
		t.Fatalf("%+v", st)
	}
	if st[1].Hops[0].VDCM.ID != "Z" || st[1].Hops[0].VDCM.Name != "dev-Z" || !st[1].Hops[0].Active || len(st[1].Hops[0].Groups) != 1 {
		t.Fatalf("a group of a device the path does not have gets a synthetic hop: %+v", st[1])
	}
	// a path that already holds the group keeps it; a standby hop gets nothing; another service's owner is not added
	held := gService("s1", g)
	again := ensureGroups([]Service{held}, []redgroup.Group{g}, owners, nil)
	if len(again[0].Graph.Stages[0].Hops[0].Groups) != 1 {
		t.Fatalf("%+v", again[0].Graph.Stages[0].Hops[0].Groups)
	}
	standby := Service{ID: "s1", Graph: path.Graph{Stages: []path.Stage{{Hops: []path.Hop{{VDCM: path.VDCMRef{ID: "A"}, Active: false}}}}}}
	if out := ensureGroups([]Service{standby}, []redgroup.Group{g}, owners, nil); len(out[0].Graph.Stages) != 1 || len(out[0].Graph.Stages[0].Hops[0].Groups) != 0 {
		t.Fatalf("%+v", out[0].Graph.Stages)
	}
	if out := ensureGroups([]Service{{ID: "s9"}}, []redgroup.Group{g}, owners, nil); len(out[0].Graph.Stages) != 0 {
		t.Fatalf("%+v", out[0].Graph.Stages)
	}
	// the RGroup keeps the order and the fields of the legs
	rg := rgroupOf(g)
	if rg.ID != g.ID || len(rg.Legs) != 2 || rg.Legs[1].Entity != "s-1" || rg.Legs[1].Parent == nil || *rg.Legs[1].Parent != 0 || rg.Legs[0].Active != true || rg.Owner != "s-0" {
		t.Fatalf("%+v", rg)
	}
}

func TestShadowCompareFindings(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	svcs := []Service{gService("s1", g)}
	gf := gFacts(g, gOK(), gAlarm())
	st := map[string]redgroup.GroupState{g.ID: redgroup.Evaluate(gf)}
	f := Facts{GroupFacts: map[string]redgroup.GroupFacts{g.ID: gf}}
	groups := EvaluateGroups(svcs, st, f)
	if len(groups) != 1 {
		t.Fatalf("%v", names(groups))
	}
	// the legacy model raised the same alarm on the standby entity, with its own key
	legacy := []Finding{{Name: AlarmLost, Key: KeyLost + "s-1", EntityID: "s-1", Services: []ServiceRef{{ID: "s1"}}},
		{Name: AlarmOnBackup, Key: KeyOnBackup + "s-0", EntityID: "s-0"}}
	recs := ShadowCompare(gNow, legacy, groups, st, f)
	var alarmChanges, stateChanges []string
	for _, r := range recs {
		switch r.Scope {
		case "alarm":
			alarmChanges = append(alarmChanges, r.Change+" "+r.Detail["name"].(string))
		case "state":
			stateChanges = append(stateChanges, r.Change+" "+r.Subject)
		}
	}
	if len(alarmChanges) != 2 || alarmChanges[0] != "same redundancy_lost" || alarmChanges[1] != "clear running_on_backup" {
		t.Fatalf("%v", alarmChanges)
	}
	// the legacy model had running_on_backup on a leg entity too, so the group differs
	if len(stateChanges) != 1 || stateChanges[0] != "differs "+g.ID {
		t.Fatalf("%v", stateChanges)
	}
	// same alarms of the legs: the group agrees
	recs = ShadowCompare(gNow, legacy[:1], groups, st, f)
	if recs[len(recs)-1].Scope != "state" || recs[len(recs)-1].Change != "same" {
		t.Fatalf("%+v", recs)
	}
	// a clean group with a legacy alarm that the group model would not raise
	st2 := map[string]redgroup.GroupState{g.ID: redgroup.Evaluate(gFacts(g, gOK(), gOK()))}
	recs = ShadowCompare(gNow, legacy[:1], nil, st2, f)
	if recs[0].Change != "clear" || recs[len(recs)-1].Change != "differs" {
		t.Fatalf("%+v", recs)
	}
	// deterministic, and JSON lines can be written
	a, _ := json.Marshal(ShadowCompare(gNow, legacy, groups, st, f))
	b, _ := json.Marshal(ShadowCompare(gNow, legacy, groups, st, f))
	if string(a) != string(b) {
		t.Fatal("not deterministic")
	}
}

func TestWriteShadowOnlyOnChange(t *testing.T) {
	// the hash of the records ignores the time of the run: an unchanged comparison writes nothing. (Exercised through the
	// records only: with no pool the write itself is not reached when nothing changed or nothing is there.)
	e := &Engine{}
	if err := e.writeShadow(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	r1 := []redgroup.ShadowRecord{{RunAt: gNow, Scope: "alarm", Subject: "x", Change: "same"}}
	r2 := []redgroup.ShadowRecord{{RunAt: gNow.Add(time.Minute), Scope: "alarm", Subject: "x", Change: "same"}}
	e.lastShadow = shadowSum(r1)
	if err := e.writeShadow(context.Background(), r2); err != nil {
		t.Fatalf("same records at another time must not be written (the nil pool would panic): %v", err)
	}
}
