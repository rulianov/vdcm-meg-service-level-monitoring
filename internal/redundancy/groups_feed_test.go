package redundancy

import (
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/redgroup"
)

// The owner rule "backup chain health": the alarms and their texts (docs/REDUNDANCY_DESIGN.md, rule table).

const gBlockAlarm = "Transcode Nova Tournament on Source alarm Service Loss (critical)"

func gFeed(health string, why ...string) *redgroup.LegFeed {
	return &redgroup.LegFeed{Health: health, Reasons: why, Service: "Nova Tournament", ServiceID: "nova",
		Nodes: []redgroup.LegFeedNode{
			{Kind: "input", EntityID: "n-in", VDCMID: "S", VDCMName: "Source", Label: "IN TSFILE", Health: "OK"},
			{Kind: "block", EntityID: "n-blk", VDCMID: "S", VDCMName: "Source", Label: "Transcode Nova Tournament", Sub: "transcode", Health: health},
			{Kind: "output", EntityID: "n-out", VDCMID: "S", VDCMName: "Source", Label: "OUT SRT :26010", Sub: "SRT", Health: "OK"}}}
}

func gWithFeed(lf redgroup.LegFacts, f *redgroup.LegFeed) redgroup.LegFacts {
	lf.Feed = f
	return lf
}

func TestBackupLostByItsFeedChain(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), gFeed("ALARM", gBlockAlarm))))
	if len(fs) != 1 {
		t.Fatalf("%v", names(fs))
	}
	f := fs[0]
	if f.Name != AlarmLost || f.Key != "lost|s-0:input_ts|s-1" || f.Severity != alarm.SevWarning || f.Condition().Category != alarm.CatRedundancy || f.EntityID != "s-1" {
		t.Fatalf("a lost backup uses the existing redundancy_lost alarm: %+v", f)
	}
	for _, want := range []string{"svc-s1", "Backup lost:", "IN s-1 on dev-A", `programme "Nova Tournament"`, "feed chain: " + gBlockAlarm} {
		if !strings.Contains(f.Subject, want) {
			t.Errorf("subject %q lacks %q", f.Subject, want)
		}
	}
	rs, _ := f.Detail["reasons"].([]string)
	if len(rs) != 1 || rs[0] != "feed chain: "+gBlockAlarm {
		t.Fatalf("reasons %v", rs)
	}
	sb := f.Detail["standby"].(map[string]any)
	if sb["programme"] != "Nova Tournament" || sb["feed"] == nil {
		t.Fatalf("the detail carries the programme and the chain: %+v", sb)
	}
	if f.Detail["state"] != "redundancy_lost" {
		t.Fatalf("%+v", f.Detail)
	}
}

func TestBackupDegradedAlarm(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	feed := gFeed("WARNING", "Transcode Nova Tournament on Source state WARNING")
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), feed)))
	if len(fs) != 1 {
		t.Fatalf("%v", names(fs))
	}
	f := fs[0]
	if f.Name != "redundancy_degraded" || f.Key != "degraded|s-0:input_ts|s-1" || f.Severity != alarm.SevWarning ||
		f.Condition().Category != alarm.CatRedundancy || f.EntityID != "s-1" || f.VDCMID != "A" || f.Level != "input_ts" {
		t.Fatalf("%+v", f)
	}
	if got := Prefix + f.Key; got != "red|degraded|s-0:input_ts|s-1" {
		t.Fatalf("the full key is below red|: %s", got)
	}
	for _, want := range []string{"svc-s1", "Backup degraded:", "IN s-1 on dev-A", `programme "Nova Tournament"`, "feed chain: Transcode Nova Tournament on Source state WARNING"} {
		if !strings.Contains(f.Subject, want) {
			t.Errorf("subject %q lacks %q", f.Subject, want)
		}
	}
	if f.Detail["state"] != "ok" || f.Detail["note"] == nil || !strings.Contains(f.Detail["note"].(string), "Backup #1 degraded") {
		t.Fatalf("the detail has the state and the note: %+v", f.Detail)
	}
	// it clears by itself: no finding once the chain is OK (the monitor reconciles the live red| alarms with the findings)
	fs = runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), gFeed("OK"))))
	if len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
}

func TestDegradedAndLostTogether(t *testing.T) {
	g := gTS("s", "Floating", "Always", 2, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(),
		gWithFeed(gOK(), gFeed("ALARM", gBlockAlarm)), gWithFeed(gOK(), gFeed("WARNING", "w state WARNING"))))
	got := names(fs)
	if len(fs) != 2 || got[0] != "redundancy_degraded degraded|s-0:input_ts|s-2" || got[1] != "redundancy_lost lost|s-0:input_ts|s-1" {
		t.Fatalf("%v", got)
	}
}

func TestDegradedCarryingLegIsNotAlarmed(t *testing.T) {
	// The backup carries and its chain is in WARNING: a note on the group, no alarm of this kind.
	g := gTS("s", "Floating", "Always", 1, 1)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), gFeed("WARNING", "w state WARNING"))))
	for _, f := range fs {
		if f.Name == AlarmDegraded || f.Name == AlarmLost {
			t.Fatalf("a degraded carrying leg adds a note only: %v", names(fs))
		}
	}
}

func TestDegradedStandbyBehindALostCarryingLeg(t *testing.T) {
	// carrying_lost: the standby issue is not added on top of it
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gAlarm(), gWithFeed(gOK(), gFeed("WARNING", "w state WARNING"))))
	for _, f := range fs {
		if f.Name == AlarmDegraded {
			t.Fatalf("%v", names(fs))
		}
	}
	// both lost: the exhausted alarm, nothing else
	fs = runGroups([]Service{gService("s1", g)}, gFacts(g, gAlarm(), gWithFeed(gOK(), gFeed("ALARM", gBlockAlarm))))
	if len(fs) != 1 || fs[0].Name != AlarmExhausted {
		t.Fatalf("%v", names(fs))
	}
	if rs, _ := fs[0].Detail["reasons"].([]string); !strings.Contains(strings.Join(rs, "|"), "IN s-1: feed chain: "+gBlockAlarm) {
		t.Fatalf("the exhausted alarm lists the failing block of the backup's chain: %v", rs)
	}
}

func TestFeedUnknownRaisesNothing(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), gFeed("UNKNOWN", "OUT on Source unknown: the device does not answer"))))
	if len(fs) != 0 {
		t.Fatalf("a chain whose device does not answer is no loss: %v", names(fs))
	}
}

func TestMergeLegDegradedRaisesNoDegradedAlarm(t *testing.T) {
	g := redgroup.Group{ID: "m-0:input_merge", VDCMID: "A", OwnerEntityID: "m-0", Level: redgroup.LevelInputMerge, Selection: redgroup.SelectionMerge,
		ObservedAt: gNow.Add(-5 * time.Second), Legs: []redgroup.Leg{{EntityID: "m-0", Role: redgroup.RoleMain}, {EntityID: "m-1", Role: redgroup.RoleBackup, Sub: "backup_socket", Index: 1, Parent: gp(0)}}}
	fs := runGroups([]Service{gService("m1", g)}, gFacts(g, gOK(), gWithFeed(gOK(), gFeed("WARNING", "w state WARNING"))))
	if len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// a merge leg lost by its chain (no gauge) raises redundancy_lost as any lost merge leg does, worded as a merge leg
	fs = runGroups([]Service{gService("m1", g)}, gFacts(g, gOK(), gWithFeed(redgroup.LegFacts{Reachable: true}, gFeed("ALARM", gBlockAlarm))))
	if len(fs) != 1 || fs[0].Name != AlarmLost || !strings.Contains(fs[0].Subject, "merge leg") {
		t.Fatalf("%v", names(fs))
	}
}

func TestLostByOwnInputKeepsItsWording(t *testing.T) {
	// no feed: the backup is lost on its own input, and the subject says Backup lost without a programme
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gAlarm()))
	if len(fs) != 1 || !strings.Contains(fs[0].Subject, "Backup lost:") || strings.Contains(fs[0].Subject, "programme") {
		t.Fatalf("%v %q", names(fs), fs[0].Subject)
	}
}
