package redundancy

import (
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

var gNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

func gb(b bool) *bool { return &b }
func gp(i int) *int   { return &i }

func gOK() redgroup.LegFacts {
	return redgroup.LegFacts{Reachable: true, Loss: gb(false), FlagsAt: gNow.Add(-5 * time.Second)}
}
func gLoss() redgroup.LegFacts {
	return redgroup.LegFacts{Reachable: true, Loss: gb(true), FlagsAt: gNow.Add(-5 * time.Second)}
}
func gAlarm() redgroup.LegFacts {
	return redgroup.LegFacts{Reachable: true, Loss: gb(true), FlagsAt: gNow.Add(-5 * time.Second), Alarms: []string{"alarm TS Loss (critical)"}}
}
func gDown() redgroup.LegFacts { return redgroup.LegFacts{} }

// gTS is an input_ts group of owner id: a main (entity <id>-0) and n backups (<id>-1 ..) with Parent 0. active is the
// position the device says carries.
func gTS(id, mode, act string, n, active int) redgroup.Group {
	g := redgroup.Group{ID: id + "-0:input_ts", VDCMID: "A", OwnerEntityID: id + "-0", Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Policy: redgroup.Policy{Mode: mode, Activation: act}, ObservedAt: gNow.Add(-5 * time.Second)}
	for i := 0; i <= n; i++ {
		l := redgroup.Leg{EntityID: id + "-" + string(rune('0'+i)), Role: redgroup.RoleBackup, Index: i, Parent: gp(0), Active: gb(i == active)}
		if i == 0 {
			l.Role, l.Parent = redgroup.RoleMain, nil
		}
		g.Legs = append(g.Legs, l)
	}
	return g
}

// gService has one hop that carries the service, the groups, and one input node per leg for the labels.
func gService(id string, groups ...redgroup.Group) Service {
	h := path.Hop{VDCM: path.VDCMRef{ID: "A", Name: "dev-A", Reachable: true}, Leg: path.LegMain, Active: true, Health: path.HealthOK,
		Outputs: []path.Node{{Entity: path.EntityRef{EntityID: "out-" + id, VDCMID: "A", Label: "OUT :2"}, Role: path.RoleMain, Active: true}}}
	for _, g := range groups {
		h.Groups = append(h.Groups, rgroupOf(g))
		for _, l := range g.Legs {
			if l.EntityID != "" {
				h.Inputs = append(h.Inputs, path.Node{Entity: path.EntityRef{EntityID: l.EntityID, VDCMID: "A", Label: "IN " + l.EntityID}, Role: string(l.Role), Active: true})
			}
		}
	}
	return Service{ID: id, Name: "svc-" + id, Graph: path.Graph{Stages: []path.Stage{{Index: 1, Redundancy: path.RedNone, Hops: []path.Hop{h}}}}}
}

func gFacts(g redgroup.Group, legs ...redgroup.LegFacts) redgroup.GroupFacts {
	return redgroup.GroupFacts{Now: gNow, Group: g, Legs: legs}
}

// runGroups evaluates the groups and then the services, the way the engine does.
func runGroups(svcs []Service, gfs ...redgroup.GroupFacts) []Finding {
	return runGroupsWith(svcs, Facts{}, gfs...)
}

func runGroupsWith(svcs []Service, f Facts, gfs ...redgroup.GroupFacts) []Finding {
	st := map[string]redgroup.GroupState{}
	f.GroupFacts = map[string]redgroup.GroupFacts{}
	for _, gf := range gfs {
		st[gf.Group.ID] = redgroup.Evaluate(gf)
		f.GroupFacts[gf.Group.ID] = gf
	}
	return EvaluateGroups(svcs, st, f)
}

func names(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name+" "+f.Key)
	}
	return out
}

func TestStandbyLost(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gAlarm()))
	if len(fs) != 1 {
		t.Fatalf("%v", names(fs))
	}
	f := fs[0]
	if f.Name != AlarmLost || f.Key != "lost|s-0:input_ts|s-1" || f.EntityID != "s-1" || f.VDCMID != "A" || f.Severity != alarm.SevWarning {
		t.Fatalf("%+v", f)
	}
	if f.Condition().Category != alarm.CatRedundancy || f.Level != "input_ts" {
		t.Fatalf("%+v", f.Condition())
	}
	d := f.Detail
	if d["level"] != "input_ts" || d["groupId"] != "s-0:input_ts" || d["mode"] != "Floating" || d["activation"] != "Always" || d["state"] != "redundancy_lost" {
		t.Fatalf("%+v", d)
	}
	sb, ok := d["standby"].(map[string]any)
	if !ok || sb["vdcm"] != "dev-A" || sb["vdcmId"] != "A" || sb["input"] != "IN s-1" || sb["entityId"] != "s-1" || sb["role"] != "backup" {
		t.Fatalf("the legacy standby key must stay: %+v", d)
	}
	if legs, ok := d["legs"].([]map[string]any); !ok || len(legs) != 2 || legs[1]["health"] != "lost" || legs[0]["carrying"] != true {
		t.Fatalf("legs %+v", d["legs"])
	}
	if sv, ok := d["services"].([]ServiceRef); !ok || len(sv) != 1 || sv[0].ID != "s1" || d["serviceCount"] != 1 {
		t.Fatalf("services %+v", d["services"])
	}
	if rs, _ := d["reasons"].([]string); len(rs) != 1 || !strings.Contains(rs[0], "TS Loss") {
		t.Fatalf("reasons %+v", d["reasons"])
	}
	if !strings.Contains(f.Subject, "svc-s1") || !strings.Contains(f.Subject, "IN s-1") || !strings.Contains(f.Subject, "TS Loss") {
		t.Fatalf("subject %q", f.Subject)
	}
}

func TestStandbyLostByGaugeAndByDevice(t *testing.T) {
	g := gTS("s", "Revertive", "", 1, 0)
	for name, bak := range map[string]redgroup.LegFacts{"gauge": gLoss(), "device unreachable": gDown()} {
		fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), bak))
		if len(fs) != 1 || fs[0].Name != AlarmLost {
			t.Errorf("%s: %v", name, names(fs))
		}
	}
}

func TestMainLostAndStandbyCarries(t *testing.T) {
	// Floating: the former main is still lost: redundancy_lost on it (a state fact) and running_on_backup, because the
	// group has no redundancy left.
	g := gTS("s", "Floating", "Always", 1, 1)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gAlarm(), gOK()))
	if got := names(fs); len(got) != 2 || got[1] != "redundancy_lost lost|s-0:input_ts|s-0" || got[0] != "running_on_backup backup|s-0:input_ts" {
		t.Fatalf("%v", got)
	}
	onb, lost := fs[0], fs[1]
	if lost.EntityID != "s-0" || lost.Detail["standby"].(map[string]any)["role"] != "main" || !strings.Contains(lost.Subject, "main IN s-0") {
		t.Fatalf("%+v", lost)
	}
	if onb.Severity != alarm.SevInfo || onb.EntityID != "s-1" || onb.Condition().Category != alarm.CatRedundancy {
		t.Fatalf("%+v", onb)
	}
	ah := onb.Detail["activeHop"].(map[string]any)
	if ah["vdcm"] != "dev-A" || ah["input"] != "IN s-1" || ah["entityId"] != "s-1" || ah["leg"] != path.LegMain {
		t.Fatalf("activeHop %+v", ah)
	}
	pr := onb.Detail["primary"].([]map[string]any)
	if len(pr) != 1 || pr[0]["input"] != "IN s-0" || pr[0]["active"] != false {
		t.Fatalf("primary %+v", pr)
	}
	if !strings.Contains(onb.Subject, "runs on its backup IN s-1 on dev-A") || !strings.Contains(onb.Subject, "Floating") {
		t.Fatalf("subject %q", onb.Subject)
	}
}

func TestOnBackupByMode(t *testing.T) {
	rows := []struct {
		mode string
		n    int
		act  int
		want int // findings
	}{
		{"Floating", 1, 1, 0},
		{"NonRevertive", 1, 1, 0},
		{"", 1, 1, 0},
		{"Revertive", 1, 1, 1},
		{"Mixed", 3, 1, 0},
		{"Mixed", 3, 2, 0},
		{"Mixed", 3, 3, 1},
		{"Floating", 7, 7, 0},
		{"Revertive", 7, 5, 1},
	}
	for _, r := range rows {
		g := gTS("s", r.mode, "", r.n, r.act)
		var legs []redgroup.LegFacts
		for i := 0; i <= r.n; i++ {
			legs = append(legs, gOK())
		}
		fs := runGroups([]Service{gService("s1", g)}, gFacts(g, legs...))
		if len(fs) != r.want {
			t.Errorf("%s n=%d active=%d: %v", r.mode, r.n, r.act, names(fs))
			continue
		}
		if r.want == 1 {
			if fs[0].Name != AlarmOnBackup || fs[0].EntityID != "s-"+string(rune('0'+r.act)) {
				t.Errorf("%s n=%d active=%d: %+v", r.mode, r.n, r.act, fs[0])
			}
			if r.mode == "Mixed" && fs[0].Detail["fallback"] != true {
				t.Errorf("the fallback leg is flagged: %+v", fs[0].Detail)
			}
		}
	}
}

func TestBothLost(t *testing.T) {
	g := gTS("s", "Floating", "", 1, 0)
	svcs := []Service{gService("s1", g)}
	// by gauge only (northbound alarms disabled): redundancy_exhausted, critical, loss, bound to the owner
	fs := runGroups(svcs, gFacts(g, gLoss(), gLoss()))
	if len(fs) != 1 {
		t.Fatalf("%v", names(fs))
	}
	f := fs[0]
	if f.Name != AlarmExhausted || f.Key != "exhausted|s-0:input_ts" || f.EntityID != "s-0" || f.Severity != alarm.SevCritical || f.Condition().Category != alarm.CatLoss {
		t.Fatalf("%+v", f)
	}
	if !strings.Contains(f.Subject, "every leg of its input backup is lost") || f.Detail["state"] != "both_lost" {
		t.Fatalf("%q %+v", f.Subject, f.Detail)
	}
	// a loss-family alarm on a leg is lost evidence too: raised (the alarm itself is the leg's own, this says nothing is left)
	for _, legs := range [][2]redgroup.LegFacts{{gAlarm(), gLoss()}, {gAlarm(), gAlarm()}} {
		if fs := runGroups(svcs, gFacts(g, legs[0], legs[1])); len(fs) != 1 || fs[0].Name != AlarmExhausted {
			t.Fatalf("%v", names(fs))
		}
	}
	// the lost legs do not also raise redundancy_lost, and running_on_backup is silent while nothing carries well
	g1 := gTS("s", "Revertive", "", 1, 1)
	if fs := runGroups([]Service{gService("s1", g1)}, gFacts(g1, gLoss(), gLoss())); len(fs) != 1 || fs[0].Name != AlarmExhausted {
		t.Fatalf("%v", names(fs))
	}
}

func TestDeviceUnreachable(t *testing.T) {
	// A device that is down makes every leg of every group on it lost, only because it does not answer. The monitor's
	// own vdcm_unreachable alarm covers that: no critical group alarm, however many groups the device has.
	var gs []redgroup.Group
	var svcs []Service
	var gfs []redgroup.GroupFacts
	for _, id := range []string{"a", "b", "c"} {
		g := gTS(id, "Floating", "", 1, 0)
		gs = append(gs, g)
		svcs = append(svcs, gService("s-"+id, g))
		gfs = append(gfs, gFacts(g, gDown(), gDown()))
	}
	if fs := runGroups(svcs, gfs...); len(fs) != 0 {
		t.Fatalf("a device that is down raised %v", names(fs))
	}
	// the state is still both_lost: the evidence only decides the alarm
	if st := redgroup.Evaluate(gfs[0]); st.State != redgroup.StateBothLost || st.Legs[0].Reasons[0] != redgroup.ReasonUnreachable {
		t.Fatalf("%+v", st)
	}
	// One leg lost by an alarm and the other on an unreachable device: the lost evidence is real, so it is raised
	// (an alarm bound to a leg and a down device cannot both be explained by the device alone).
	g := gs[0]
	for _, legs := range [][2]redgroup.LegFacts{{gAlarm(), gDown()}, {gDown(), gAlarm()}, {gLoss(), gDown()}} {
		fs := runGroups(svcs[:1], gFacts(g, legs[0], legs[1]))
		if len(fs) != 1 || fs[0].Name != AlarmExhausted {
			t.Fatalf("%v", names(fs))
		}
		if rs, _ := fs[0].Detail["reasons"].([]string); len(rs) != 2 {
			t.Fatalf("both legs are explained: %+v", fs[0].Detail["reasons"])
		}
	}
	// A hop that does not carry the service (the standby device of an HA pair) is not judged at all.
	s := gService("s1", g)
	s.Graph.Stages[0].Hops[0].Active = false
	if fs := runGroups([]Service{s}, gFacts(g, gLoss(), gLoss())); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
}

func TestBackupChainIssueOnStandbyGivesNothing(t *testing.T) {
	// The upstream backup service has a problem while on standby: the alarm is bound to an entity of another device that
	// is not a leg of the group, so the leg facts stay healthy and nothing is raised (owner decision).
	g := gTS("s", "Floating", "Always", 1, 0)
	f := Facts{Alarms: map[string][]string{"upstream-out": {"alarm Output TS Loss (critical)"}}, VDCMAlarms: map[string][]string{"B": {"alarm x (major)"}}}
	if fs := runGroupsWith([]Service{gService("s1", g)}, f, gFacts(g, gOK(), gOK())); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
}

func TestAutoIdleStandbyGivesNothing(t *testing.T) {
	g := gTS("s", "Floating", "Auto", 1, 0)
	idle := redgroup.LegFacts{Reachable: true, Loss: gb(true), FlagsAt: gNow, Protocol: "SRT", ReceiveState: "Inactive", ReceiveMode: "On"}
	if fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), idle)); len(fs) != 0 {
		t.Fatalf("an idle SRT standby is not lost: %v", names(fs))
	}
	// UDP with activation Auto is not Auto-capable: a real loss
	udp := redgroup.LegFacts{Reachable: true, Loss: gb(true), FlagsAt: gNow, Protocol: "UDP"}
	if fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), udp)); len(fs) != 1 || fs[0].Name != AlarmLost {
		t.Fatalf("%v", names(fs))
	}
	// MUX 02: an HA backup node, SRT sources Auto and Inactive, node inactive
	mux := redgroup.LegFacts{Reachable: true, Loss: gb(true), FlagsAt: gNow, Protocol: "SRT", ReceiveState: "Inactive", ReceiveMode: "Auto", NodeInactive: true}
	g2 := gTS("m", "Floating", "Always", 1, -1)
	for i := range g2.Legs {
		g2.Legs[i].Active = nil
	}
	if fs := runGroups([]Service{gService("s2", g2)}, gFacts(g2, mux, mux)); len(fs) != 0 {
		t.Fatalf("an inactive node says nothing: %v", names(fs))
	}
}

func TestAlternatesNeverRaiseRedundancyAlarms(t *testing.T) {
	mk := func(active ...int) redgroup.Group {
		g := redgroup.Group{ID: "p:svc_alternate", VDCMID: "A", OwnerEntityID: "p", Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect,
			Policy: redgroup.Policy{Mode: "Revertive"}, ObservedAt: gNow.Add(-5 * time.Second),
			Legs: []redgroup.Leg{
				{EntityID: "main", Role: redgroup.RoleMain},
				{EntityID: "alt", Role: redgroup.RoleAlternate, Index: 1},
				{EntityID: "", Role: redgroup.RoleVirtual, Index: 2},
			}}
		for i := range g.Legs {
			g.Legs[i].Active = gb(false)
		}
		for _, a := range active {
			g.Legs[a].Active = gb(true)
		}
		return g
	}
	// main on air, the alternate is gone: n/a, nothing
	g := mk(0)
	if fs := runGroups([]Service{gService("s", g)}, gFacts(g, gOK(), gAlarm(), redgroup.LegFacts{})); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// the alternate is on air (Revertive: a backup would be a WARNING): switched is information only
	g = mk(1)
	if fs := runGroups([]Service{gService("s", g)}, gFacts(g, gAlarm(), gOK(), redgroup.LegFacts{})); len(fs) != 0 {
		t.Fatalf("a switched alternate raises nothing: %v", names(fs))
	}
	// a virtual alternate on air
	g = mk(2)
	if fs := runGroups([]Service{gService("s", g)}, gFacts(g, gOK(), gOK(), redgroup.LegFacts{})); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
}

func TestFlap(t *testing.T) {
	// A standby that toggles: the finding follows each evaluation exactly (alarm.Monitor debounces it).
	g := gTS("s", "Floating", "Always", 1, 0)
	svcs := []Service{gService("s1", g)}
	want := []int{0, 1, 0, 1, 1, 0}
	for i, w := range want {
		bak := gOK()
		if w == 1 {
			bak = gAlarm()
		}
		if fs := runGroups(svcs, gFacts(g, gOK(), bak)); len(fs) != w {
			t.Fatalf("evaluation %d: %v", i, names(fs))
		}
	}
}

func TestSharedBackupInTwoGroups(t *testing.T) {
	// One backup entity "shared" is a backup of two mains: each group has its own alarm.
	g1 := gTS("a", "Floating", "Always", 1, 0)
	g2 := gTS("b", "Floating", "Always", 1, 0)
	g1.Legs[1].EntityID, g2.Legs[1].EntityID = "shared", "shared"
	svcs := []Service{gService("s1", g1), gService("s2", g2)}
	fs := runGroups(svcs, gFacts(g1, gOK(), gAlarm()), gFacts(g2, gOK(), gAlarm()))
	if got := names(fs); len(got) != 2 || got[0] != "redundancy_lost lost|a-0:input_ts|shared" || got[1] != "redundancy_lost lost|b-0:input_ts|shared" {
		t.Fatalf("%v", got)
	}
	if fs[0].Services[0].ID != "s1" || fs[1].Services[0].ID != "s2" || len(fs[0].Services) != 1 {
		t.Fatalf("each alarm lists its own service: %+v %+v", fs[0].Services, fs[1].Services)
	}
	// the backup of group a carries; group b still has its main
	g1b := gTS("a", "Revertive", "", 1, 1)
	g1b.Legs[1].EntityID = "shared"
	fs = runGroups(svcs, gFacts(g1b, gOK(), gOK()), gFacts(g2, gOK(), gOK()))
	if got := names(fs); len(got) != 1 || got[0] != "running_on_backup backup|a-0:input_ts" || fs[0].EntityID != "shared" {
		t.Fatalf("%v", got)
	}
}

func TestOneGroupInTwoServicesIsOneAlarm(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	fs := runGroups([]Service{gService("s1", g), gService("s2", g)}, gFacts(g, gOK(), gAlarm()))
	if len(fs) != 1 || len(fs[0].Services) != 2 || fs[0].Detail["serviceCount"] != 2 {
		t.Fatalf("%+v", fs)
	}
	if !strings.Contains(fs[0].Subject, "Service svc-s1 and 1 more") {
		t.Fatalf("%q", fs[0].Subject)
	}
}

func TestSeveralGroupsInOneHopAreIndependent(t *testing.T) {
	// The Gold Plaza: an input TS group, a service alternate group and an output alternate group. A lost standby of one
	// is not a "primary active" of another.
	in := gTS("a", "Floating", "Always", 1, 0)
	out := redgroup.Group{ID: "o:out_alternate", VDCMID: "A", OwnerEntityID: "o", Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect,
		ObservedAt: gNow.Add(-5 * time.Second), Legs: []redgroup.Leg{
			{EntityID: "proc", Role: redgroup.RoleMain, Active: gb(true)},
			{EntityID: "soccer", Role: redgroup.RoleBackup, Index: 1, Parent: gp(0), Active: gb(false)}}}
	fs := runGroups([]Service{gService("s1", in, out)}, gFacts(in, gOK(), gOK()), gFacts(out, gOK(), gAlarm()))
	if got := names(fs); len(got) != 1 || got[0] != "redundancy_lost lost|o:out_alternate|soccer" {
		t.Fatalf("%v", got)
	}
	if fs[0].Detail["level"] != "out_alternate" || fs[0].Level != "out_alternate" {
		t.Fatalf("%+v", fs[0])
	}
}

func TestMergeGroupFindings(t *testing.T) {
	g := redgroup.Group{ID: "s:input_merge", VDCMID: "A", OwnerEntityID: "s", Level: redgroup.LevelInputMerge, Selection: redgroup.SelectionMerge,
		ObservedAt: gNow, Legs: []redgroup.Leg{{EntityID: "s", Role: redgroup.RoleMain}, {EntityID: "s", Role: redgroup.RoleBackup, Sub: "backup_socket", Index: 1, Parent: gp(0)}}}
	svcs := []Service{gService("s1", g)}
	// alarm 795 on the owner: one stream not received
	gf := gFacts(g, gOK(), gOK())
	gf.MergeLost = true
	fs := runGroups(svcs, gf)
	if len(fs) != 1 || fs[0].Name != AlarmLost || fs[0].Key != "lost|s:input_merge|s|merge" || fs[0].EntityID != "s" {
		t.Fatalf("%+v", fs)
	}
	if rs, _ := fs[0].Detail["reasons"].([]string); len(rs) != 1 || rs[0] != "at least one stream not received (alarm 795)" {
		t.Fatalf("%+v", fs[0].Detail)
	}
	if !strings.Contains(fs[0].Subject, "merge leg") {
		t.Fatalf("%q", fs[0].Subject)
	}
	// both received: nothing, and a merge group never runs on backup
	if fs := runGroups(svcs, gFacts(g, gOK(), gOK())); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// both lost by gauge: exhausted; both on a device that is down: not
	if fs := runGroups(svcs, gFacts(g, gLoss(), gLoss())); len(fs) != 1 || fs[0].Name != AlarmExhausted {
		t.Fatalf("%v", names(fs))
	}
	if fs := runGroups(svcs, gFacts(g, gDown(), gDown())); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// one leg lost by its own fact: that leg's alarm with its sub in the key
	if fs := runGroups(svcs, gFacts(g, gOK(), gAlarm())); len(fs) != 1 || fs[0].Key != "lost|s:input_merge|s|backup_socket" {
		t.Fatalf("%+v", fs)
	}
}

func TestStateUnknownAfterFiveMinutesOfConflict(t *testing.T) {
	g := gTS("s", "Floating", "", 3, 0)
	gf := gFacts(g, gOK(), gOK(), gOK(), gOK())
	gf.InBackup, gf.InBackupAt = gb(true), gNow.Add(-time.Second) // the gauge is newer than REST and says in backup
	svcs := []Service{gService("s1", g)}
	st := redgroup.Evaluate(gf)
	if !st.Conflict {
		t.Fatalf("%+v", st)
	}
	f := Facts{GroupFacts: map[string]redgroup.GroupFacts{g.ID: gf}}
	for _, d := range []time.Duration{0, time.Minute, redgroup.ConflictAlarmAfter} {
		f.ConflictFor = map[string]time.Duration{g.ID: d}
		for _, fd := range EvaluateGroups(svcs, map[string]redgroup.GroupState{g.ID: st}, f) {
			if fd.Name == AlarmStateUnknown {
				t.Fatalf("not yet after %s", d)
			}
		}
	}
	f.ConflictFor = map[string]time.Duration{g.ID: redgroup.ConflictAlarmAfter + time.Second}
	var got *Finding
	for _, fd := range EvaluateGroups(svcs, map[string]redgroup.GroupState{g.ID: st}, f) {
		if fd.Name == AlarmStateUnknown {
			c := fd
			got = &c
		}
	}
	if got == nil || got.Key != "unknown|s-0:input_ts" || got.Severity != alarm.SevInfo || got.EntityID != "s-0" || got.Condition().Category != alarm.CatRedundancy {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got.Subject, "disagree") {
		t.Fatalf("%q", got.Subject)
	}
}

func TestDuringSpliceDetail(t *testing.T) {
	g := gTS("s", "Revertive", "", 1, 1)
	svcs := []Service{gService("s1", g)}
	fs := runGroupsWith(svcs, Facts{DuringSplice: map[string]bool{g.ID: true}}, gFacts(g, gOK(), gOK()))
	if len(fs) != 1 || fs[0].Detail["duringSplice"] != true || fs[0].Detail["spliceNote"] != SpliceNote {
		t.Fatalf("%+v", fs)
	}
	if !strings.Contains(fs[0].Subject, SpliceNote) {
		t.Fatalf("%q", fs[0].Subject)
	}
	fs = runGroups(svcs, gFacts(g, gOK(), gOK()))
	if _, has := fs[0].Detail["duringSplice"]; has {
		t.Fatalf("%+v", fs[0].Detail)
	}
}

func TestEvaluateGroupsSkipsWhatItCannotJudge(t *testing.T) {
	g := gTS("s", "Floating", "Always", 1, 0)
	svc := gService("s1", g)
	// no state for the group: skipped
	if fs := EvaluateGroups([]Service{svc}, nil, Facts{}); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// a receive-only stage
	ro := gService("s2", g)
	ro.Graph.Stages[0].ReceiveOnly = true
	if fs := runGroups([]Service{ro}, gFacts(g, gOK(), gAlarm())); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// a group the facts do not know (a path ahead of the store): findings, no panic
	st := map[string]redgroup.GroupState{g.ID: redgroup.Evaluate(gFacts(g, gOK(), gAlarm()))}
	if fs := EvaluateGroups([]Service{svc}, st, Facts{}); len(fs) != 1 || fs[0].VDCMID != "A" || fs[0].Detail["groupId"] != g.ID {
		t.Fatalf("%+v", fs)
	}
}

func TestDeviceLevelIsKeptUnchanged(t *testing.T) {
	// An HA pair whose standby device is down, and a pool without a spare: the device level gives the same findings as
	// before, with the same keys; the input level of the legacy model is not run.
	p := pair("hp", false, false)
	legacy := Evaluate([]Service{p}, Facts{})
	groups := EvaluateGroups([]Service{p}, nil, Facts{})
	if len(legacy) != 1 || len(groups) != 1 || legacy[0].Key != groups[0].Key || legacy[0].Level != LevelDevice || groups[0].Subject != legacy[0].Subject {
		t.Fatalf("%+v vs %+v", legacy, groups)
	}
	// An input backup node (legacy roles, no groups) raises nothing in the group model: the groups decide.
	s := inputBackup("s", true, false, true)
	if fs := EvaluateGroups([]Service{s}, nil, Facts{Alarms: map[string][]string{"bak-s": {"alarm TS Loss (critical)"}}}); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	if fs := Evaluate([]Service{s}, Facts{Alarms: map[string][]string{"bak-s": {"alarm TS Loss (critical)"}}}); len(fs) != 1 {
		t.Fatal("legacy unchanged")
	}
}

func TestSeveralBackupsLabelsAndEntities(t *testing.T) {
	g := gTS("s", "Revertive", "", 3, 2)
	fs := runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gOK(), gOK(), gOK()))
	if len(fs) != 1 || fs[0].EntityID != "s-2" {
		t.Fatalf("%+v", fs)
	}
	ah := fs[0].Detail["activeHop"].(map[string]any)
	if ah["input"] != "IN s-2" {
		t.Fatalf("%+v", ah)
	}
	// two backups lost out of three: redundancy_lost per lost leg
	g = gTS("s", "Revertive", "", 3, 0)
	fs = runGroups([]Service{gService("s1", g)}, gFacts(g, gOK(), gAlarm(), gAlarm(), gOK()))
	if got := names(fs); len(got) != 2 || got[0] != "redundancy_lost lost|s-0:input_ts|s-1" || got[1] != "redundancy_lost lost|s-0:input_ts|s-2" {
		t.Fatalf("%v", got)
	}
}

func TestOnBackupLegUnknown(t *testing.T) {
	// the gauge says in backup, the device state is stale and there are three backups: running_on_backup names no leg
	g := gTS("s", "Revertive", "", 3, 0)
	g.ObservedAt = gNow.Add(-time.Hour)
	gf := gFacts(g, gOK(), gOK(), gOK(), gOK())
	gf.InBackup, gf.InBackupAt = gb(true), gNow.Add(-time.Second)
	fs := runGroups([]Service{gService("s1", g)}, gf)
	if len(fs) != 1 || fs[0].Name != AlarmOnBackup || fs[0].EntityID != "s-0" {
		t.Fatalf("%+v", fs)
	}
	if ah := fs[0].Detail["activeHop"].(map[string]any); ah["legUnknown"] != true {
		t.Fatalf("%+v", ah)
	}
	if !strings.Contains(fs[0].Subject, "leg is not known") {
		t.Fatalf("%q", fs[0].Subject)
	}
}

// TestGoldPlazaLab is the lab's The Gold Plaza on xCoder 01 (docs/REDUNDANCY_DESIGN.md section 4): an input TS group
// (Floating, Always), a service alternate group (NonRevertive, the backup is Jackpot) and an output alternate group
// (policy unknown, the backup is Soccer). Each is its own group with its own carrying leg.
func TestGoldPlazaLab(t *testing.T) {
	in := redgroup.Group{ID: "3c67f8ad:input_ts", VDCMID: "A", OwnerEntityID: "3c67f8ad", Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Policy: redgroup.Policy{Mode: "Floating", Activation: "Always"}, ObservedAt: gNow.Add(-5 * time.Second), Legs: []redgroup.Leg{
			{EntityID: "3c67f8ad", Role: redgroup.RoleMain, Active: gb(true)},
			{EntityID: "2aa85af3", Role: redgroup.RoleBackup, Index: 1, Parent: gp(0), Active: gb(false)}}}
	svcAlt := redgroup.Group{ID: "d2232363:svc_alternate", VDCMID: "A", OwnerEntityID: "d2232363", Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect,
		Policy: redgroup.Policy{Mode: "NonRevertive"}, ObservedAt: gNow.Add(-5 * time.Second), Legs: []redgroup.Leg{
			{EntityID: "73f8b692", Role: redgroup.RoleMain, Active: gb(true)},
			{EntityID: "1234f57e", Role: redgroup.RoleBackup, Index: 1, Parent: gp(0), Active: gb(false)}}}
	outAlt := redgroup.Group{ID: "478f53c0:out_alternate", VDCMID: "A", OwnerEntityID: "478f53c0", Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect,
		ObservedAt: gNow.Add(-5 * time.Second), Legs: []redgroup.Leg{
			{EntityID: "31f3187a", Role: redgroup.RoleMain, Active: gb(true)},
			{EntityID: "6703f434", Role: redgroup.RoleBackup, Index: 1, Parent: gp(0), Active: gb(false)}}}
	flip := func(g redgroup.Group, pos int) redgroup.Group {
		legs := append([]redgroup.Leg(nil), g.Legs...)
		for i := range legs {
			legs[i].Active = gb(i == pos)
		}
		g.Legs = legs
		return g
	}
	svcs := func(gs ...redgroup.Group) []Service { return []Service{gService("tgp", gs...)} }
	ok2 := func(g redgroup.Group) redgroup.GroupFacts { return gFacts(g, gOK(), gOK()) }

	if fs := runGroups(svcs(in, svcAlt, outAlt), ok2(in), ok2(svcAlt), ok2(outAlt)); len(fs) != 0 {
		t.Fatalf("all three groups healthy: %v", names(fs))
	}
	// Jackpot takes over (NonRevertive) and everything is healthy: OK with a note, no alarm
	sw := flip(svcAlt, 1)
	if fs := runGroups(svcs(in, sw, outAlt), ok2(in), ok2(sw), ok2(outAlt)); len(fs) != 0 {
		t.Fatalf("%v", names(fs))
	}
	// Soccer carries the output and its policy is unknown: no judgement
	so := flip(outAlt, 1)
	if fs := runGroups(svcs(in, svcAlt, so), ok2(in), ok2(svcAlt), ok2(so)); len(fs) != 0 {
		t.Fatalf("mode not reported: %v", names(fs))
	}
	if st := redgroup.Evaluate(ok2(so)); st.Note != "Redundancy mode not reported by the device: running on backup #1." || st.Health != "OK" {
		t.Fatalf("%+v", st)
	}
	// Soccer (the standby of the output) has no signal while the processed output carries: one alarm, on the output group
	fs := runGroups(svcs(in, svcAlt, outAlt), ok2(in), ok2(svcAlt), gFacts(outAlt, gOK(), gLoss()))
	if got := names(fs); len(got) != 1 || got[0] != "redundancy_lost lost|478f53c0:out_alternate|6703f434" {
		t.Fatalf("%v", got)
	}
	// Jackpot is the main's standby and is lost, Soccer is fine: only the service alternate group speaks
	fs = runGroups(svcs(in, svcAlt, outAlt), ok2(in), gFacts(svcAlt, gOK(), gAlarm()), ok2(outAlt))
	if got := names(fs); len(got) != 1 || got[0] != "redundancy_lost lost|d2232363:svc_alternate|1234f57e" {
		t.Fatalf("%v", got)
	}
}

// gURL is an input_url group of owner id: every leg is the owner entity (as the adapter makes it), no leg states an activity.
func gURL(id string, n int) redgroup.Group {
	g := redgroup.Group{ID: id + "-0:input_url", VDCMID: "A", OwnerEntityID: id + "-0", Level: redgroup.LevelInputURL, Selection: redgroup.SelectionSelect,
		ObservedAt: gNow.Add(-5 * time.Second)}
	for i, sub := range []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}[:n] {
		l := redgroup.Leg{EntityID: id + "-0", RawID: "src", Sub: sub, Role: redgroup.RoleBackup, Index: i, Parent: gp(0)}
		if i == 0 {
			l.Role, l.Parent = redgroup.RoleMain, nil
		}
		g.Legs = append(g.Legs, l)
	}
	return g
}

// An input_url group never raises an alarm: not when the source is lost (every leg is lost: both_lost, redundancy_exhausted
// before), not when a leg is said to carry, not when the engine hands it a state that says anything at all.
func TestURLGroupRaisesNothing(t *testing.T) {
	g := gURL("s", 4)
	svcs := []Service{gService("s1", g)}
	lost := []redgroup.LegFacts{gAlarm(), gAlarm(), gAlarm(), gAlarm()}
	if fs := runGroups(svcs, gFacts(g, lost...)); len(fs) != 0 {
		t.Fatalf("lost source: %v", names(fs))
	}
	if st := redgroup.Evaluate(gFacts(g, lost...)); st.State != "" || st.BackupIssue != "" || st.Protected || st.OnBackup || len(st.Legs) != 0 || st.Health != "" {
		t.Errorf("not evaluated: %+v", st)
	}
	// A leg that states it carries (not a thing the device does for URLs) changes nothing.
	g.Legs[2].Active = gb(true)
	if fs := runGroups(svcs, gFacts(g, gOK(), gOK(), gOK(), gOK())); len(fs) != 0 {
		t.Fatalf("on backup: %v", names(fs))
	}
	// Whatever the state map holds for it: the worst states, a conflict for an hour, protected.
	hostile := redgroup.GroupState{GroupID: g.ID, State: redgroup.StateBothLost, Protected: true, OnBackup: true, Conflict: true, BackupIssue: redgroup.BackupIssueLost,
		Active: []int{2}, ActiveKnown: true, Legs: []redgroup.LegState{
			{Pos: 0, Role: redgroup.RoleMain, Health: redgroup.LegLost, Reasons: []string{"alarm TS Loss (critical)"}},
			{Pos: 1, Role: redgroup.RoleBackup, Health: redgroup.LegOK, Chain: 0},
			{Pos: 2, Role: redgroup.RoleBackup, Health: redgroup.LegLost, Carrying: true, Reasons: []string{"alarm TS Loss (critical)"}},
		}}
	f := Facts{GroupFacts: map[string]redgroup.GroupFacts{g.ID: gFacts(g, lost...)}, ConflictFor: map[string]time.Duration{g.ID: time.Hour}}
	if fs := EvaluateGroups(svcs, map[string]redgroup.GroupState{g.ID: hostile}, f); len(fs) != 0 {
		t.Fatalf("hostile state: %v", names(fs))
	}
	// Other groups of the same hop are judged as before.
	ts := gTS("t", "Floating", "", 1, 0)
	svc := gService("s2", g, ts)
	if fs := runGroups([]Service{svc}, gFacts(g, lost...), gFacts(ts, gOK(), gLoss())); len(fs) != 1 || fs[0].Name != AlarmLost || !strings.Contains(fs[0].Key, "t-0:input_ts") {
		t.Fatalf("%v", names(fs))
	}
}
