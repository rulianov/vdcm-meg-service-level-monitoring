package redundancy

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
)

func node(id, vdcm, label, role string, active bool) path.Node {
	return path.Node{Entity: path.EntityRef{EntityID: id, VDCMID: vdcm, VDCMName: "dev-" + vdcm, Label: label}, Health: path.HealthOK, Role: role, Active: active}
}

func hop(vdcm, leg string, active, reachable bool, in, out []path.Node) path.Hop {
	return path.Hop{VDCM: path.VDCMRef{ID: vdcm, Name: "dev-" + vdcm, Reachable: reachable}, Leg: leg, Active: active, Health: path.HealthOK,
		Inputs: in, Outputs: out, Blocks: []path.Block{{ID: "blk:passthrough:x", Type: path.BlockPassthrough}}}
}

func svc(id string, stages ...path.Stage) Service {
	return Service{ID: id, Name: "svc-" + id, Graph: path.Graph{Stages: stages}}
}

func stage(red string, hops ...path.Hop) path.Stage {
	return path.Stage{Index: 1, Redundancy: red, Hops: hops}
}

// inputBackup is one device with a main and a backup input; mainActive says
// which of them carries the service.
func inputBackup(id string, mainActive, backupActive, reachable bool) Service {
	h := hop("A", path.LegMain, true, reachable,
		[]path.Node{node("main-"+id, "A", "IN 233.1.1.1:5000", path.RoleMain, mainActive), node("bak-"+id, "A", "IN 233.1.1.2:5000", path.RoleBackup, backupActive)},
		[]path.Node{node("out-"+id, "A", "OUT 233.9.9.9:5000", path.RoleMain, true)})
	return svc(id, stage(path.RedNone, h))
}

func byName(fs []Finding, name string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Name == name {
			out = append(out, f)
		}
	}
	return out
}

func TestServiceWithoutRedundancyHasNoAlarm(t *testing.T) {
	h := hop("A", path.LegMain, true, false, []path.Node{node("in", "A", "IN :1", path.RoleMain, true)}, []path.Node{node("out", "A", "OUT :2", path.RoleMain, true)})
	facts := Facts{Alarms: map[string][]string{"in": {"alarm TS Loss (critical)"}}, Flags: map[string]map[string]float64{"in": {"Input_TSLoss": 1}}}
	if fs := Evaluate([]Service{svc("s", stage(path.RedNone, h))}, facts); len(fs) != 0 {
		t.Fatalf("a service with a single input and no HA partner got alarms: %+v", fs)
	}
}

func TestHealthyStandbyInputIsQuiet(t *testing.T) {
	if fs := Evaluate([]Service{inputBackup("s", true, false, true)}, Facts{}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
}

func TestStandbyInputUnhealthyRaisesRedundancyLost(t *testing.T) {
	cases := []struct {
		name  string
		facts Facts
		reach bool
		want  string
	}{
		{"alarm on the standby", Facts{Alarms: map[string][]string{"bak-s": {"alarm TS Loss (critical)"}}}, true, "TS Loss"},
		{"no signal flag", Facts{Flags: map[string]map[string]float64{"bak-s": {"Input_TSLoss": 1}}}, true, "Input_TSLoss"},
		{"device reports its backup lost", Facts{Flags: map[string]map[string]float64{"main-s": {"Input_BULoss": 1}}}, true, "Input_BULoss"},
		{"vDCM unreachable", Facts{}, false, "unreachable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := Evaluate([]Service{inputBackup("s", true, false, c.reach)}, c.facts)
			if len(fs) != 1 {
				t.Fatalf("%+v", fs)
			}
			f := fs[0]
			if f.Name != AlarmLost || f.Key != KeyLost+"bak-s" || f.EntityID != "bak-s" || f.VDCMID != "A" || f.Severity != alarm.SevWarning || f.Level != LevelInput {
				t.Fatalf("%+v", f)
			}
			if !strings.Contains(f.Subject, c.want) || !strings.Contains(f.Subject, "svc-s") {
				t.Fatalf("subject %q should name the service and the cause %q", f.Subject, c.want)
			}
			cond := f.Condition()
			if cond.Category != alarm.CatRedundancy || cond.EntityID != "bak-s" || cond.Key != f.Key {
				t.Fatalf("%+v", cond)
			}
		})
	}
}

func TestRunningOnBackupInputRaisesInfoAndNotLost(t *testing.T) {
	// The main input is down and the backup carries the service. The failed
	// main is for its own alarms; no redundancy_lost on top of it.
	facts := Facts{Alarms: map[string][]string{"main-s": {"alarm TS Loss (critical)"}}}
	fs := Evaluate([]Service{inputBackup("s", false, true, true)}, facts)
	if len(fs) != 1 || fs[0].Name != AlarmOnBackup {
		t.Fatalf("%+v", fs)
	}
	f := fs[0]
	if f.Severity != alarm.SevInfo || f.EntityID != "bak-s" || f.Key != KeyOnBackup+"bak-s" {
		t.Fatalf("%+v", f)
	}
	ah, ok := f.Detail["activeHop"].(map[string]any)
	if !ok || ah["vdcm"] != "dev-A" || ah["input"] != "IN 233.1.1.2:5000" {
		t.Fatalf("the active hop must be named in the detail: %+v", f.Detail)
	}
	if !strings.Contains(f.Subject, "backup input IN 233.1.1.2:5000") {
		t.Fatalf("subject %q", f.Subject)
	}
}

// labPair is the lab's redundant pair: a main hop and a backup-leg hop, each on its own device, both inputs per
// hop. mainActive/backupActive say which hop is active; mainOnBackup puts the main hop on its backup input and
// the backup-leg hop on its main input (the pair keeps its inputs opposite on purpose), else the other way round.
func labPair(id string, mainActive, backupActive, mainOnBackup bool) Service {
	in := func(vdcm, tag string, active, onBackup bool) []path.Node {
		return []path.Node{
			node("m-"+tag+id, vdcm, "IN main", path.RoleMain, active && !onBackup),
			node("b-"+tag+id, vdcm, "IN backup", path.RoleBackup, active && onBackup),
		}
	}
	return svc(id, stage(path.RedPair,
		hop("M", path.LegMain, mainActive, true, in("M", "M", mainActive, mainOnBackup), []path.Node{node("m-out-"+id, "M", "OUT :2", path.RoleMain, mainActive)}),
		hop("B", path.LegBackup, backupActive, true, in("B", "B", backupActive, !mainOnBackup), []path.Node{node("b-out-"+id, "B", "OUT :2", path.RoleMain, backupActive)})))
}

func TestRunningOnBackupMatchesProtectedRule(t *testing.T) {
	// running_on_backup is raised exactly when path.ProtectionReasons (the rule of service.protected) says the
	// service is protected, in every mode.
	pairOnBackup := svc("p", stage(path.RedPair,
		hop("M", path.LegMain, false, true, []path.Node{node("m-in", "M", "IN :1", path.RoleMain, false)}, []path.Node{node("m-out", "M", "OUT :2", path.RoleMain, false)}),
		hop("B", path.LegBackup, true, true, []path.Node{node("b-in", "B", "IN :1", path.RoleMain, true)}, []path.Node{node("b-out", "B", "OUT :2", path.RoleMain, true)})))
	services := []Service{
		inputBackup("a", true, false, true), inputBackup("b", false, true, true), pairOnBackup,
		labPair("l1", true, true, true), labPair("l2", true, true, false), labPair("l3", false, true, false), labPair("l4", true, false, false),
	}
	for _, mode := range []string{"", appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup, appsettings.ProtectionOff} {
		for _, s := range services {
			got := len(byName(Evaluate([]Service{s}, Facts{Protection: mode}), AlarmOnBackup)) > 0
			if want := path.Protected(s.Graph, mode); got != want {
				t.Fatalf("mode %q service %s: running_on_backup=%v but protected=%v", mode, s.ID, got, want)
			}
		}
	}
}

func TestLabHotStandbyIsQuietInFailover(t *testing.T) {
	cases := []struct {
		name                          string
		svc                           Service
		failover, anyBackup, wantOnBk bool
	}{
		{"main on its backup input, hot standby on main", labPair("a", true, true, true), true, true, true},
		{"main back on its main input, standby on its backup input", labPair("b", true, true, false), false, true, true},
		{"real failover", labPair("c", false, true, false), true, true, true},
		{"main leg alone", labPair("d", true, false, false), false, false, false},
	}
	for _, c := range cases {
		for _, m := range []struct {
			mode string
			want bool
		}{{appsettings.ProtectionFailover, c.failover}, {appsettings.ProtectionAnyBackup, c.anyBackup}, {appsettings.ProtectionOff, false}} {
			got := len(byName(Evaluate([]Service{c.svc}, Facts{Protection: m.mode}), AlarmOnBackup)) > 0
			if got != m.want {
				t.Errorf("%s, mode %s: running_on_backup=%v, want %v", c.name, m.mode, got, m.want)
			}
		}
	}
}

func TestOffModeKeepsRedundancyLost(t *testing.T) {
	// Mode off silences running_on_backup only; a standby that is not healthy is still redundancy_lost.
	facts := Facts{Protection: appsettings.ProtectionOff, Alarms: map[string][]string{"bak-s": {"alarm TS Loss (critical)"}}}
	fs := Evaluate([]Service{inputBackup("s", true, false, true)}, facts)
	if len(fs) != 1 || fs[0].Name != AlarmLost {
		t.Fatalf("%+v", fs)
	}
	if fs := Evaluate([]Service{inputBackup("s", false, true, true)}, Facts{Protection: appsettings.ProtectionOff}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
}

func pair(id string, standbyReachable, standbyActive bool) Service {
	return svc(id, stage(path.RedPair,
		hop("M", path.LegMain, true, true, []path.Node{node("m-in-"+id, "M", "IN :1", path.RoleMain, true)}, []path.Node{node("m-out-"+id, "M", "OUT :2", path.RoleMain, true)}),
		hop("B", path.LegBackup, standbyActive, standbyReachable, []path.Node{node("b-in-"+id, "B", "IN :1", path.RoleMain, standbyActive)}, []path.Node{node("b-out-"+id, "B", "OUT :2", path.RoleMain, standbyActive)})))
}

func TestStandbyDeviceDown(t *testing.T) {
	fs := Evaluate([]Service{pair("s", false, false)}, Facts{})
	if len(fs) != 1 {
		t.Fatalf("%+v", fs)
	}
	f := fs[0]
	if f.Name != AlarmLost || f.Level != LevelDevice || f.EntityID != "b-out-s" || f.VDCMID != "B" {
		t.Fatalf("the alarm belongs to the standby device's output: %+v", f)
	}
	if healthy := Evaluate([]Service{pair("s", true, false)}, Facts{}); len(healthy) != 0 {
		t.Fatalf("a healthy standby device must be quiet: %+v", healthy)
	}
	// A device alarm on the standby's own vDCM counts too.
	f2 := Evaluate([]Service{pair("s", true, false)}, Facts{VDCMAlarms: map[string][]string{"B": {"alarm vdcm_not_ready (major)"}}})
	if len(f2) != 1 || f2[0].Name != AlarmLost {
		t.Fatalf("%+v", f2)
	}
}

func TestDeviceFailoverIsRunningOnBackupOnly(t *testing.T) {
	// The main device is gone, the backup carries the service.
	s := svc("s", stage(path.RedPair,
		hop("M", path.LegMain, false, false, []path.Node{node("m-in", "M", "IN :1", path.RoleMain, false)}, []path.Node{node("m-out", "M", "OUT :2", path.RoleMain, false)}),
		hop("B", path.LegBackup, true, true, []path.Node{node("b-in", "B", "IN :1", path.RoleMain, true)}, []path.Node{node("b-out", "B", "OUT :2", path.RoleMain, true)})))
	fs := Evaluate([]Service{s}, Facts{})
	if len(fs) != 1 || fs[0].Name != AlarmOnBackup || fs[0].Level != LevelDevice || fs[0].EntityID != "b-out" || fs[0].VDCMID != "B" {
		t.Fatalf("%+v", fs)
	}
	ah := fs[0].Detail["activeHop"].(map[string]any)
	if ah["vdcm"] != "dev-B" || ah["leg"] != path.LegBackup {
		t.Fatalf("%+v", ah)
	}
}

func TestPoolWithoutSpare(t *testing.T) {
	mk := func(spares int) Service {
		st := stage(path.RedPool, hop("P1", path.LegPool, true, true, []path.Node{node("i", "P1", "IN :1", path.RoleMain, true)}, []path.Node{node("o", "P1", "OUT :2", path.RoleMain, true)}))
		st.HAGroup = &path.GroupRef{ID: "g", Name: "pool-1", Type: "pool", Spares: spares, SpareTotal: 2}
		return svc("s", st)
	}
	if fs := Evaluate([]Service{mk(1)}, Facts{}); len(fs) != 0 {
		t.Fatalf("a pool with a spare must be quiet: %+v", fs)
	}
	fs := Evaluate([]Service{mk(0)}, Facts{})
	if len(fs) != 1 || fs[0].Name != AlarmLost || fs[0].Level != LevelPool || fs[0].EntityID != "o" {
		t.Fatalf("%+v", fs)
	}
	if !strings.Contains(fs[0].Subject, "no spare") {
		t.Fatalf("subject %q", fs[0].Subject)
	}
}

func TestSharedStandbyIsOneAlarmListingEveryService(t *testing.T) {
	mk := func(id string) Service {
		h := hop("A", path.LegMain, true, true,
			[]path.Node{node("main", "A", "IN :1", path.RoleMain, true), node("bak", "A", "IN :2", path.RoleBackup, false)},
			[]path.Node{node("out-"+id, "A", "OUT :"+id, path.RoleMain, true)})
		return svc(id, stage(path.RedNone, h))
	}
	var svcs []Service
	for _, id := range []string{"3", "1", "2"} {
		svcs = append(svcs, mk(id))
	}
	fs := Evaluate(svcs, Facts{Flags: map[string]map[string]float64{"bak": {"Input_TSLoss": 1}}})
	if len(fs) != 1 {
		t.Fatalf("one standby entity, one alarm: %+v", fs)
	}
	if got := fs[0].Detail["serviceCount"]; got != 3 {
		t.Fatalf("serviceCount %v", got)
	}
	refs := fs[0].Detail["services"].([]ServiceRef)
	if refs[0].ID != "1" || refs[2].ID != "3" {
		t.Fatalf("services must be sorted: %+v", refs)
	}
	if !strings.Contains(fs[0].Subject, "svc-1 and 2 more") {
		t.Fatalf("%q", fs[0].Subject)
	}
}

func TestSeveralStandbyLegsAreSeparateAlarms(t *testing.T) {
	h := hop("A", path.LegMain, true, true,
		[]path.Node{node("main", "A", "IN :1", path.RoleMain, true), node("alt", "A", "IN :2", path.RoleAlternate, false), node("bak", "A", "IN :3", path.RoleBackup, false)},
		[]path.Node{node("out", "A", "OUT :9", path.RoleMain, true)})
	s := svc("s", stage(path.RedNone, h))
	facts := Facts{Alarms: map[string][]string{"alt": {"alarm TS Loss (critical)"}}}
	fs := Evaluate([]Service{s}, facts)
	if len(fs) != 1 || fs[0].EntityID != "alt" {
		t.Fatalf("only the unhealthy leg: %+v", fs)
	}
	facts.Alarms["bak"] = []string{"alarm Input Loss (critical)"}
	fs = Evaluate([]Service{s}, facts)
	if len(fs) != 2 || fs[0].Key != KeyLost+"alt" || fs[1].Key != KeyLost+"bak" {
		t.Fatalf("both legs, in key order: %+v", fs)
	}
}

func TestNoStandbyWhenNothingCarriesTheService(t *testing.T) {
	// Both legs down: the service is off air, which the loss alarms report.
	s := inputBackup("s", false, false, true)
	if fs := Evaluate([]Service{s}, Facts{Flags: map[string]map[string]float64{"bak-s": {"Input_TSLoss": 1}}}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
}

func TestMergedInputsHaveNoStandby(t *testing.T) {
	h := hop("A", path.LegMain, true, true,
		[]path.Node{node("a", "A", "IN :1", path.RoleMerged, true), node("b", "A", "IN :2", path.RoleMerged, true)},
		[]path.Node{node("out", "A", "OUT :9", path.RoleMain, true)})
	if fs := Evaluate([]Service{svc("s", stage(path.RedNone, h))}, Facts{Flags: map[string]map[string]float64{"b": {"Input_TSLoss": 1}}}); len(fs) != 0 {
		t.Fatalf("%+v", fs)
	}
}

func TestCandidatesListsEntitiesAndVDCMs(t *testing.T) {
	ents, vdcms := Candidates([]Service{pair("s", true, false)})
	if len(ents) != 4 || len(vdcms) != 2 || vdcms[0] != "B" || vdcms[1] != "M" {
		t.Fatalf("%v %v", ents, vdcms)
	}
	for _, e := range ents {
		if strings.HasPrefix(e, "blk:") {
			t.Fatalf("derived blocks are not entities: %v", ents)
		}
	}
}
