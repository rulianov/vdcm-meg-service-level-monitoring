package redgroup

import (
	"encoding/json"
	"strings"
	"testing"
)

// The owner rule "backup chain health" (docs/REDUNDANCY_DESIGN.md, rule table): an external leg is judged by its own input
// and by the chain that feeds it on the sender device (LegFacts.Feed).

// feedOf is a feed chain of the given health with one reason line per name.
func feedOf(health string, why ...string) *LegFeed {
	f := &LegFeed{Health: health, Nodes: []LegFeedNode{
		{Kind: "input", EntityID: "n-in", VDCMID: "v2", VDCMName: "Source", Label: "IN TSFILE", Health: "OK"},
		{Kind: "block", EntityID: "n-blk", VDCMID: "v2", VDCMName: "Source", Label: "Transcode Nova Tournament", Sub: "transcode", Health: health},
		{Kind: "output", EntityID: "n-out", VDCMID: "v2", VDCMName: "Source", Label: "OUT SRT :26010", Sub: "SRT", Health: "OK"},
	}}
	f.Reasons = append(f.Reasons, why...)
	return f
}

const blockAlarm = "Transcode Nova Tournament on Source alarm Service Loss (critical)"

func withFeed(lf LegFacts, f *LegFeed) LegFacts {
	lf.Feed = f
	return lf
}

func hasReason(l LegState, sub string) bool {
	for _, r := range l.Reasons {
		if strings.Contains(r, sub) {
			return true
		}
	}
	return false
}

// A standby leg: the chain decides, whatever the mode is.
func TestFeedStandby(t *testing.T) {
	type row struct {
		name   string
		own    LegFacts
		feed   *LegFeed
		leg    LegHealth
		state  State
		health string
		issue  string
		reason string // a reason of the standby leg
	}
	rows := []row{
		{"chain OK: nothing changes", okLeg(), feedOf("OK"), LegOK, StateOK, "OK", "", ""},
		{"no chain known: as before", okLeg(), nil, LegOK, StateOK, "OK", "", ""},
		{"chain WARNING: degraded, group WARNING", okLeg(), feedOf("WARNING", "Transcode Nova Tournament on Source state WARNING"), LegDegraded, StateOK, "WARNING", BackupIssueDegraded,
			"feed chain: Transcode Nova Tournament on Source state WARNING"},
		{"chain ALARM: lost, redundancy_lost", okLeg(), feedOf("ALARM", blockAlarm), LegLost, StateRedundancyLost, "WARNING", BackupIssueLost, "feed chain: " + blockAlarm},
		{"chain ALARM on a standby that sees no signal: lost with both reasons", alarmLeg(), feedOf("ALARM", blockAlarm), LegLost, StateRedundancyLost, "WARNING", BackupIssueLost, "feed chain: " + blockAlarm},
		{"chain WARNING on a standby that is lost on its own input: stays lost", alarmLeg(), feedOf("WARNING", "x state WARNING"), LegLost, StateRedundancyLost, "WARNING", BackupIssueLost, "feed chain: x state WARNING"},
		{"chain UNKNOWN: not lost, not degraded, the reason says unknown", okLeg(), feedOf("UNKNOWN", "OUT SRT :26010 on Source unknown: the device does not answer"), LegOK, StateOK, "OK", "",
			"feed chain: OUT SRT :26010 on Source unknown: the device does not answer"},
		{"own input unknown and chain ALARM: lost", unkLeg(), feedOf("ALARM", blockAlarm), LegLost, StateRedundancyLost, "WARNING", BackupIssueLost, "feed chain: " + blockAlarm},
		{"own input unknown and chain WARNING: degraded", unkLeg(), feedOf("WARNING", "b state WARNING"), LegDegraded, StateOK, "WARNING", BackupIssueDegraded, "feed chain: b state WARNING"},
		{"chain ALARM without a reason line still says why", okLeg(), feedOf("ALARM"), LegLost, StateRedundancyLost, "WARNING", BackupIssueLost, "feed chain: chain health is ALARM"},
	}
	for _, mode := range []string{"Floating", "Revertive", "NonRevertive", "Mixed", ""} {
		for _, r := range rows {
			t.Run(mode+"/"+r.name, func(t *testing.T) {
				g := tsGroup(mode, "Always", 1, 0)
				st := Evaluate(factsOf(g, okLeg(), withFeed(r.own, r.feed)))
				l := st.Legs[1]
				if l.Health != r.leg || st.State != r.state || st.Health != r.health || st.BackupIssue != r.issue {
					t.Fatalf("leg %s state %s health %s issue %q; want %s %s %s %q\n%+v", l.Health, st.State, st.Health, st.BackupIssue, r.leg, r.state, r.health, r.issue, st)
				}
				if r.reason != "" && !hasReason(l, r.reason) {
					t.Fatalf("reasons %v, want %q", l.Reasons, r.reason)
				}
				if l.Feed != r.feed {
					t.Fatalf("the feed is part of the leg state whatever its health: %+v", l.Feed)
				}
				if st.Health == "ALARM" || st.State == StateBothLost {
					t.Fatalf("a standby alone never makes the group ALARM: %+v", st)
				}
				if st.Legs[0].Feed != nil {
					t.Fatal("the main has no feed")
				}
			})
		}
	}
}

// A degraded leg counts as not lost for the state selection and for the switch; a lost one does not.
func TestFeedDegradedCountsAsNotLost(t *testing.T) {
	// main lost, the standby is degraded: the main is lost and the backup carries or is due to carry, not both_lost
	g := tsGroup("Floating", "", 1, 0)
	st := Evaluate(factsOf(g, alarmLeg(), withFeed(okLeg(), feedOf("WARNING", "w"))))
	if st.State != StateCarryingLost || st.Health != "WARNING" || st.BackupIssue != "" {
		t.Fatalf("carrying_lost, the standby issue is not added on top of it: %+v", st)
	}
	// the same with the standby lost by its feed: both_lost
	st = Evaluate(factsOf(g, alarmLeg(), withFeed(okLeg(), feedOf("ALARM", blockAlarm))))
	if st.State != StateBothLost || st.Health != "ALARM" || st.BackupIssue != "" {
		t.Fatalf("%+v", st)
	}
	// LegImpact: a degraded standby is not a healthy partner of the carrying leg
	g = tsGroup("Floating", "", 1, 0)
	st = Evaluate(factsOf(g, okLeg(), withFeed(okLeg(), feedOf("WARNING", "w"))))
	if LegImpact(g, st, 0) != ImpactService {
		t.Fatalf("an alarm on the carrying leg is a service impact whatever the standby is: %s", LegImpact(g, st, 0))
	}
	if LegImpact(g, st, 1) != ImpactRedundancy {
		t.Fatalf("an alarm on a degraded standby while the main is healthy is redundancy: %s", LegImpact(g, st, 1))
	}
}

// The carrying leg: only the existing rules decide the group; a degraded carrying leg is a note.
func TestFeedCarryingLeg(t *testing.T) {
	t.Run("signal present: a chain ALARM does not make the carrying leg lost, a degraded note only", func(t *testing.T) {
		for _, mode := range []string{"Floating", "NonRevertive", "Revertive"} {
			g := tsGroup(mode, "", 1, 1)
			st := Evaluate(factsOf(g, okLeg(), withFeed(okLeg(), feedOf("ALARM", blockAlarm))))
			l := st.Legs[1]
			if l.Health != LegDegraded || !l.Carrying || st.State == StateCarryingLost || st.State == StateBothLost || st.BackupIssue != "" {
				t.Fatalf("%s: %+v", mode, st)
			}
			if !strings.Contains(st.Note, "The carrying leg #1 is degraded: feed chain: "+blockAlarm) {
				t.Fatalf("%s: note %q", mode, st.Note)
			}
			if mode == "Revertive" && st.Health != "WARNING" || mode != "Revertive" && st.Health != "OK" {
				t.Fatalf("%s: the mode decides the health, the note does not change it: %+v", mode, st)
			}
		}
	})
	t.Run("chain WARNING: a note only", func(t *testing.T) {
		g := tsGroup("Floating", "", 1, 1)
		st := Evaluate(factsOf(g, okLeg(), withFeed(okLeg(), feedOf("WARNING", "b state WARNING"))))
		if st.State != StateOnBackup || st.Health != "OK" || st.BackupIssue != "" || !strings.Contains(st.Note, "Floating: running on backup #1") ||
			!strings.Contains(st.Note, "The carrying leg #1 is degraded: feed chain: b state WARNING") {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("no gauge for the carrying leg and a chain ALARM: lost, the existing carrying_lost rule", func(t *testing.T) {
		g := tsGroup("Floating", "", 1, 1)
		st := Evaluate(factsOf(g, okLeg(), withFeed(unkLeg(), feedOf("ALARM", blockAlarm))))
		if st.State != StateCarryingLost || st.Health != "WARNING" || st.Legs[1].Health != LegLost || st.BackupIssue != "" {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("carrying leg lost by the chain, the main lost too: both_lost", func(t *testing.T) {
		g := tsGroup("Floating", "", 1, 1)
		st := Evaluate(factsOf(g, alarmLeg(), withFeed(unkLeg(), feedOf("ALARM", blockAlarm))))
		if st.State != StateBothLost || st.Health != "ALARM" {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("the carrying leg's chain UNKNOWN: unchanged", func(t *testing.T) {
		g := tsGroup("Floating", "", 1, 1)
		st := Evaluate(factsOf(g, okLeg(), withFeed(okLeg(), feedOf("UNKNOWN", "n unknown"))))
		if st.Legs[1].Health != LegOK || st.BackupIssue != "" || !hasReason(st.Legs[1], "n unknown") {
			t.Fatalf("%+v", st)
		}
	})
}

// With three backups: one lost or degraded standby is a warning although redundancy remains.
func TestFeedThreeBackups(t *testing.T) {
	g := tsGroup("Floating", "", 3, 0)
	rows := []struct {
		name   string
		legs   [4]LegFacts
		state  State
		health string
		issue  string
	}{
		{"one standby degraded", [4]LegFacts{okLeg(), okLeg(), withFeed(okLeg(), feedOf("WARNING", "w")), okLeg()}, StateOK, "WARNING", BackupIssueDegraded},
		{"one standby lost by its chain, redundancy remains", [4]LegFacts{okLeg(), okLeg(), withFeed(okLeg(), feedOf("ALARM", "a")), okLeg()}, StateOK, "WARNING", BackupIssueLost},
		{"one lost, one degraded: lost wins", [4]LegFacts{okLeg(), withFeed(okLeg(), feedOf("WARNING", "w")), okLeg(), withFeed(okLeg(), feedOf("ALARM", "a"))}, StateOK, "WARNING", BackupIssueLost},
		{"all standbys degraded: still not lost", [4]LegFacts{okLeg(), withFeed(okLeg(), feedOf("WARNING", "w")), withFeed(okLeg(), feedOf("WARNING", "w")), withFeed(okLeg(), feedOf("WARNING", "w"))}, StateOK, "WARNING", BackupIssueDegraded},
		{"all standbys lost by their chains", [4]LegFacts{okLeg(), withFeed(okLeg(), feedOf("ALARM", "a")), withFeed(okLeg(), feedOf("ALARM", "a")), withFeed(okLeg(), feedOf("ALARM", "a"))}, StateRedundancyLost, "WARNING", BackupIssueLost},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			st := Evaluate(factsOf(g, r.legs[:]...))
			if st.State != r.state || st.Health != r.health || st.BackupIssue != r.issue {
				t.Fatalf("%+v", st)
			}
		})
	}
	// the standby that carries is not a standby: the former main, healthy or lost, is no backup issue
	g = tsGroup("Floating", "", 1, 1)
	st := Evaluate(factsOf(g, alarmLeg(), okLeg()))
	if st.BackupIssue != "" {
		t.Fatalf("the main being lost while the backup carries is not a backup issue: %+v", st)
	}
}

// An idle standby (activation Auto) is still judged by the chain that feeds it.
func TestFeedIdleStandby(t *testing.T) {
	idle := LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh(), Protocol: "SRT", ReceiveState: "Inactive", ReceiveMode: "Auto"}
	g := tsGroup("Floating", "Auto", 1, 0)
	st := Evaluate(factsOf(g, okLeg(), idle))
	if st.Legs[1].Health != LegOK || !st.Legs[1].Idle || st.BackupIssue != "" {
		t.Fatalf("an idle standby is fine: %+v", st)
	}
	st = Evaluate(factsOf(g, okLeg(), withFeed(idle, feedOf("WARNING", "w"))))
	if st.Legs[1].Health != LegDegraded || !st.Legs[1].Idle || st.BackupIssue != BackupIssueDegraded || st.Health != "WARNING" {
		t.Fatalf("%+v", st)
	}
	st = Evaluate(factsOf(g, okLeg(), withFeed(idle, feedOf("ALARM", "a"))))
	if st.Legs[1].Health != LegLost || st.Legs[1].Idle || st.State != StateRedundancyLost || st.BackupIssue != BackupIssueLost {
		t.Fatalf("a chain that is dead is a lost backup even while the standby is idle: %+v", st)
	}
}

// Service alternates: the backup of a processing service is another service's programme (Jackpot).
func TestFeedServiceAlternate(t *testing.T) {
	g := svcGroup("Floating")
	f := factsOf(g, okLeg(), withFeed(okLeg(), feedOf("ALARM", "j")), okLeg(), okLeg(), LegFacts{})
	st := Evaluate(f)
	if st.Legs[1].Health != LegLost || st.State != StateRedundancyLost || st.BackupIssue != BackupIssueLost || st.Health != "WARNING" {
		t.Fatalf("%+v", st)
	}
	// the alternate chain is not on air: nothing of it is judged, its feed is shown
	f = factsOf(g, okLeg(), okLeg(), okLeg(), withFeed(okLeg(), feedOf("ALARM", "j")), LegFacts{})
	st = Evaluate(f)
	if st.Legs[3].Health != LegNA || st.BackupIssue != "" || st.State != StateOK || st.Legs[3].Feed == nil {
		t.Fatalf("%+v", st)
	}
}

// Merge groups keep their semantics; the feed is on the leg state.
func TestFeedMergeGroups(t *testing.T) {
	g := mergeGroup()
	rows := []struct {
		name   string
		legs   [2]LegFacts
		state  State
		health string
		leg1   LegHealth
		note   string
		issue  string
	}{
		{"chain WARNING: degraded counts as not lost, a note", [2]LegFacts{okLeg(), withFeed(okLeg(), feedOf("WARNING", "w"))}, StateOK, "OK", LegDegraded, "A merge leg is degraded: feed chain: w", ""},
		{"chain ALARM, signal there: degraded, not lost", [2]LegFacts{okLeg(), withFeed(okLeg(), feedOf("ALARM", "a"))}, StateOK, "OK", LegDegraded, "A merge leg is degraded: feed chain: a", ""},
		{"chain ALARM, no gauge: lost, redundancy_lost as for any lost merge leg", [2]LegFacts{okLeg(), withFeed(unkLeg(), feedOf("ALARM", "a"))}, StateRedundancyLost, "WARNING", LegLost, "", ""},
		{"both chains ALARM, no gauge: both_lost", [2]LegFacts{withFeed(unkLeg(), feedOf("ALARM", "a")), withFeed(unkLeg(), feedOf("ALARM", "a"))}, StateBothLost, "ALARM", LegLost, "", ""},
		{"chain UNKNOWN: unchanged", [2]LegFacts{okLeg(), withFeed(okLeg(), feedOf("UNKNOWN", "u"))}, StateOK, "OK", LegOK, "", ""},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			st := Evaluate(factsOf(g, r.legs[0], r.legs[1]))
			if st.State != r.state || st.Health != r.health || st.Legs[1].Health != r.leg1 || st.Note != r.note || st.BackupIssue != r.issue {
				t.Fatalf("%+v", st)
			}
			if st.OnBackup || st.Protected || st.Legs[1].Feed == nil {
				t.Fatalf("%+v", st)
			}
		})
	}
}

// LegHealthOf applies the feed too.
func TestFeedLegHealthOf(t *testing.T) {
	g := tsGroup("Floating", "", 1, 0)
	h, _, why := LegHealthOf(g, 1, withFeed(okLeg(), feedOf("ALARM", "a")), false)
	if h != LegLost || len(why) != 1 || why[0] != "feed chain: a" {
		t.Fatalf("%s %v", h, why)
	}
	h, _, _ = LegHealthOf(g, 1, withFeed(okLeg(), feedOf("WARNING", "w")), false)
	if h != LegDegraded {
		t.Fatalf("%s", h)
	}
	// n/a stays n/a
	g = svcGroup("Floating")
	if h, _, _ := LegHealthOf(g, 3, withFeed(okLeg(), feedOf("ALARM", "a")), false); h != LegNA {
		t.Fatalf("an alternate not on air is not judged: %s", h)
	}
	if h, _, _ := LegHealthOf(g, 0, withFeed(LegFacts{Reachable: true, NodeInactive: true}, feedOf("ALARM", "a")), true); h != LegNA {
		t.Fatalf("an inactive node is not judged: %s", h)
	}
}

// The JSON of a leg with a feed is what web/src/api/path.ts says: nodes, health, reasons; the service names stay out.
func TestFeedJSONContract(t *testing.T) {
	f := feedOf("ALARM", blockAlarm)
	f.Service, f.ServiceID = "Nova Tournament", "svc-1"
	g := tsGroup("Floating", "Always", 1, 0)
	st := Evaluate(factsOf(g, okLeg(), withFeed(okLeg(), f)))
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		BackupIssue string `json:"backupIssue"`
		Legs        []struct {
			Health string `json:"health"`
			Feed   *struct {
				Nodes []map[string]any `json:"nodes"`
				Heal  string           `json:"health"`
				Why   []string         `json:"reasons"`
				Svc   string           `json:"service"`
			} `json:"feed"`
		} `json:"legs"`
	}
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.BackupIssue != "lost" || len(back.Legs) != 2 || back.Legs[0].Feed != nil || back.Legs[1].Feed == nil {
		t.Fatalf("%s", raw)
	}
	fd := back.Legs[1].Feed
	if fd.Heal != "ALARM" || len(fd.Why) != 1 || fd.Svc != "" || len(fd.Nodes) != 3 || strings.Contains(string(raw), "svc-1") {
		t.Fatalf("%s", raw)
	}
	n := fd.Nodes[1]
	for _, k := range []string{"kind", "entityId", "vdcmId", "vdcmName", "label", "sub", "health"} {
		if _, ok := n[k]; !ok {
			t.Fatalf("node without %s: %v", k, n)
		}
	}
	if len(n) != 7 || n["kind"] != "block" || n["health"] != "ALARM" {
		t.Fatalf("%v", n)
	}
	// no feed: the field is absent, and backupIssue too
	st = Evaluate(factsOf(g, okLeg(), okLeg()))
	raw, _ = json.Marshal(st)
	if strings.Contains(string(raw), "feed") || strings.Contains(string(raw), "backupIssue") {
		t.Fatalf("%s", raw)
	}
}

// Property: a feed never makes a group ALARM unless the group is both_lost, never marks a carrying leg's group
// carrying_lost on a gauge that says the signal is there, and Evaluate stays deterministic.
func TestFeedNeverAlarmsOnItsOwn(t *testing.T) {
	healths := []string{"OK", "WARNING", "ALARM", "UNKNOWN"}
	own := []LegFacts{okLeg(), lossLeg(), alarmLeg(), unkLeg(), downLeg()}
	for _, hb := range healths {
		for _, hm := range healths {
			for _, ob := range own {
				for _, om := range own {
					for active := 0; active <= 1; active++ {
						g := tsGroup("Floating", "", 1, active)
						mk := func(lf LegFacts, h string) LegFacts {
							if h == "OK" {
								return withFeed(lf, feedOf("OK"))
							}
							return withFeed(lf, feedOf(h, "r"))
						}
						st := Evaluate(factsOf(g, mk(om, hm), mk(ob, hb)))
						if st.Health == "ALARM" && st.State != StateBothLost {
							t.Fatalf("%+v", st)
						}
						if st.State == StateBothLost && (st.Legs[0].Health != LegLost || st.Legs[1].Health != LegLost) {
							t.Fatalf("%+v", st)
						}
						if st.BackupIssue != "" && (st.Health != "WARNING" || st.State == StateCarryingLost || st.State == StateBothLost) {
							t.Fatalf("%+v", st)
						}
						carrier := st.Legs[active]
						if carrier.Health == LegLost && ownGaugeOK(active, ob, om) {
							t.Fatalf("a carrying leg with a good gauge is never lost by a feed: %+v", st)
						}
					}
				}
			}
		}
	}
}

func ownGaugeOK(active int, ob, om LegFacts) bool {
	lf := om
	if active == 1 {
		lf = ob
	}
	return lf.Reachable && lf.Loss != nil && !*lf.Loss && len(lf.Alarms) == 0
}
