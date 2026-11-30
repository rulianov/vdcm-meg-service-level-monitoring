package redundancy

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
)

// aaPair is a main/backup pair of two devices, as one stage of a service. aa marks the stage as an active/active
// pair (the stored graph carries haGroup.mode for exactly those). mainOK/backupOK say whether each device is
// reachable and carries the service; an unreachable device is not active.
func aaPair(id string, aa bool, mainActive, backupActive, mainReach, backupReach bool) Service {
	st := stage(path.RedPair,
		hop("M", path.LegMain, mainActive, mainReach, []path.Node{node("m-in-"+id, "M", "IN :1", path.RoleMain, mainActive)}, []path.Node{node("m-out-"+id, "M", "OUT :2", path.RoleMain, mainActive)}),
		hop("B", path.LegBackup, backupActive, backupReach, []path.Node{node("b-in-"+id, "B", "IN :1", path.RoleMain, backupActive)}, []path.Node{node("b-out-"+id, "B", "OUT :2", path.RoleMain, backupActive)}))
	st.HAGroup = &path.GroupRef{ID: "g", Name: "pair", Type: "pair"}
	if aa {
		st.HAGroup.Mode = path.HAModeActiveActive
	}
	return svc(id, st)
}

// The pair that showed the warning: the backup leg is active. As active/standby it is running on its backup; as
// active/active it is the normal state and nothing is raised.
func TestActiveActiveBackupLegActiveRaisesNothing(t *testing.T) {
	for _, mode := range []string{"", appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		// Main not carrying, backup active: the partner is lost, but nothing is "running on its backup".
		if fs := Evaluate([]Service{aaPair("s", true, false, true, true, true)}, Facts{Protection: mode}); len(byName(fs, AlarmOnBackup)) != 0 {
			t.Fatalf("mode %q: running_on_backup in an active/active pair: %+v", mode, fs)
		}
		asStandby := aaPair("s", false, false, true, true, true)
		if got := byName(Evaluate([]Service{asStandby}, Facts{Protection: mode}), AlarmOnBackup); len(got) != 1 {
			t.Fatalf("mode %q: the same fixture as active/standby must still run on its backup: %+v", mode, got)
		}
	}
	// Both carrying and healthy: quiet in every mode, with or without the main's leg.
	for _, mode := range []string{"", appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if fs := Evaluate([]Service{aaPair("s", true, true, true, true, true)}, Facts{Protection: mode}); len(fs) != 0 {
			t.Fatalf("mode %q: two healthy active devices must be quiet: %+v", mode, fs)
		}
	}
	// As active/standby the same two-active fixture is a hot standby: quiet in failover, running on backup in any_backup.
	if fs := Evaluate([]Service{aaPair("s", false, true, true, true, true)}, Facts{Protection: appsettings.ProtectionAnyBackup}); len(byName(fs, AlarmOnBackup)) != 1 {
		t.Fatalf("%+v", fs)
	}
}

func TestActiveActivePartnerLost(t *testing.T) {
	for _, c := range []struct {
		name     string
		svc      Service
		facts    Facts
		wantLost string // entity of the device that is lost, "" for none
		why      string
	}{
		{"main unreachable", aaPair("s", true, false, true, false, true), Facts{}, "m-out-s", "unreachable"},
		{"backup unreachable", aaPair("s", true, true, false, true, false), Facts{}, "b-out-s", "unreachable"},
		{"backup has a device alarm", aaPair("s", true, true, true, true, true), Facts{VDCMAlarms: map[string][]string{"B": {"alarm vdcm_not_ready (major)"}}}, "b-out-s", "vdcm_not_ready"},
		{"main has an entity alarm", aaPair("s", true, true, true, true, true), Facts{Alarms: map[string][]string{"m-in-s": {"alarm TS Loss (critical)"}}}, "m-out-s", "TS Loss"},
		{"main reachable but not carrying", aaPair("s", true, false, true, true, true), Facts{}, "m-out-s", "not carrying"},
		{"both healthy", aaPair("s", true, true, true, true, true), Facts{}, "", ""},
		{"both unreachable: no partner is left to name", aaPair("s", true, false, false, false, false), Facts{}, "", ""},
		{"both with an alarm: no partner is left to name", aaPair("s", true, true, true, true, true), Facts{VDCMAlarms: map[string][]string{"M": {"x (major)"}, "B": {"y (major)"}}}, "", ""},
	} {
		fs := Evaluate([]Service{c.svc}, c.facts)
		if c.wantLost == "" {
			if len(fs) != 0 {
				t.Errorf("%s: %+v", c.name, fs)
			}
			continue
		}
		if len(fs) != 1 {
			t.Errorf("%s: %+v", c.name, fs)
			continue
		}
		f := fs[0]
		if f.Name != AlarmLost || f.Level != LevelDevice || f.EntityID != c.wantLost || f.Severity != alarm.SevWarning || f.Key != KeyLost+c.wantLost {
			t.Errorf("%s: %+v", c.name, f)
		}
		if aa, _ := f.Detail["activeActive"].(bool); !aa {
			t.Errorf("%s: the detail does not say active/active: %+v", c.name, f.Detail)
		}
		if !strings.Contains(f.Subject, "one of the two active devices") || !strings.Contains(f.Subject, c.why) {
			t.Errorf("%s: subject %q", c.name, f.Subject)
		}
		if strings.Contains(f.Subject, "would take it off air") {
			t.Errorf("%s: the active/standby wording leaked: %q", c.name, f.Subject)
		}
	}
}

// The same facts for an active/standby pair keep today's findings.
func TestActiveStandbyFindingsUnchanged(t *testing.T) {
	// Standby device down, main carries: redundancy_lost as before, with its old wording.
	fs := Evaluate([]Service{aaPair("s", false, true, false, true, false)}, Facts{})
	if len(fs) != 1 || fs[0].Name != AlarmLost || !strings.Contains(fs[0].Subject, "would take it off air") {
		t.Fatalf("%+v", fs)
	}
	if _, ok := fs[0].Detail["activeActive"]; ok {
		t.Fatalf("%+v", fs[0].Detail)
	}
}

// An input of an active/active pair that runs on its backup input is still running_on_backup (input level).
func TestActiveActiveKeepsInputBackup(t *testing.T) {
	st := stage(path.RedPair,
		hop("M", path.LegMain, true, true, []path.Node{node("m-in", "M", "IN main", path.RoleMain, false), node("m-bk", "M", "IN backup", path.RoleBackup, true)}, []path.Node{node("m-out", "M", "OUT :2", path.RoleMain, true)}),
		hop("B", path.LegBackup, true, true, []path.Node{node("b-in", "B", "IN main", path.RoleMain, true), node("b-bk", "B", "IN backup", path.RoleBackup, false)}, []path.Node{node("b-out", "B", "OUT :2", path.RoleMain, true)}))
	st.HAGroup = &path.GroupRef{ID: "g", Type: "pair", Mode: path.HAModeActiveActive}
	fs := Evaluate([]Service{svc("s", st)}, Facts{})
	got := byName(fs, AlarmOnBackup)
	if len(got) != 1 || got[0].Level != LevelInput || got[0].EntityID != "m-bk" {
		t.Fatalf("%+v", fs)
	}
	if len(byName(fs, AlarmLost)) != 0 {
		t.Fatalf("%+v", fs)
	}
	// A device alarm on the partner on top: both findings, independently.
	fs = Evaluate([]Service{svc("s", st)}, Facts{VDCMAlarms: map[string][]string{"B": {"alarm (major)"}}})
	if len(byName(fs, AlarmOnBackup)) != 1 || len(byName(fs, AlarmLost)) != 1 {
		t.Fatalf("%+v", fs)
	}
}
