package auditcfg

import (
	"context"
	"encoding/json"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/store"
)

func as(id int, name string, enable, nb bool) vdcm.AlarmSetting {
	return vdcm.AlarmSetting{ID: id, Name: name, Enabled: enable, Northbound: nb, Severity: "Major"}
}

func xgress(list ...vdcm.AlarmSetting) vdcm.AlarmSettings {
	return vdcm.AlarmSettings{Xgress: list}
}

func req(id int, name string) Item {
	return Item{AlarmID: id, Name: name, Scope: ScopeXgress, Enable: true, Northbound: true}
}

func profile(items ...Item) Profile { return Profile{ID: "p", Name: "test", Items: items} }

func TestAuditStatuses(t *testing.T) {
	two := 2
	for _, tc := range []struct {
		name       string
		settings   vdcm.AlarmSettings
		item       Item
		status     Status
		problems   []string
		remediable bool
	}{
		{"compliant", xgress(as(34, "PAT Error", true, true)), req(34, "PAT Error"), StatusCompliant, nil, false},
		{"northbound off", xgress(as(34, "PAT Error", true, false)), req(34, "PAT Error"), StatusNorthboundOff, []string{"northbound_off"}, true},
		{"disabled with northbound still on", xgress(as(34, "PAT Error", false, true)), req(34, "PAT Error"), StatusDisabled, []string{"disabled"}, true},
		{"disabled and northbound off", xgress(as(9, "PID Error", false, false)), req(9, "PID Error"), StatusDisabled, []string{"disabled", "northbound_off"}, true},
		{"missing", xgress(as(2, "Sync Byte Error", true, true)), req(34, "PAT Error"), StatusMissing, []string{"missing"}, false},
		{"same id, another name is not the alarm", xgress(as(34, "Something Else", true, true)), req(34, "PAT Error"), StatusMissing, []string{"missing"}, false},
		{"name ignores case and spacing", xgress(as(34, "  pat   ERROR ", true, true)), req(34, "PAT Error"), StatusCompliant, nil, false},
		{"item without a name matches by id", xgress(as(34, "PAT Error", true, false)), Item{AlarmID: 34, Scope: ScopeXgress, Enable: true, Northbound: true}, StatusNorthboundOff, []string{"northbound_off"}, true},
		{"the same id in another family is another alarm", vdcm.AlarmSettings{Xgress: nil, VMFP: []vdcm.AlarmSetting{as(34, "PAT Error", true, true)}}, req(34, "PAT Error"), StatusMissing, []string{"missing"}, false},
		{"family not read", vdcm.AlarmSettings{Missing: []vdcm.AlarmScope{vdcm.ScopeXgress}}, req(34, "PAT Error"), StatusUnknown, []string{"family_not_read"}, false},
		{"severity below minimum", xgress(vdcm.AlarmSetting{ID: 34, Name: "PAT Error", Enabled: true, Northbound: true, Severity: "Warning"}),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: true, Northbound: true, MinSeverity: "Minor"}, StatusSeverityLow, []string{"severity_below_min"}, false},
		{"severity at minimum", xgress(vdcm.AlarmSetting{ID: 34, Name: "PAT Error", Enabled: true, Northbound: true, Severity: "minor"}),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: true, Northbound: true, MinSeverity: "Minor"}, StatusCompliant, nil, false},
		{"an unknown severity is not judged", xgress(vdcm.AlarmSetting{ID: 34, Name: "PAT Error", Enabled: true, Northbound: true, Severity: "Catastrophic"}),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: true, Northbound: true, MinSeverity: "Minor"}, StatusCompliant, nil, false},
		{"debounce over the limit", xgress(vdcm.AlarmSetting{ID: 34, Name: "PAT Error", Enabled: true, Northbound: true, DebounceBegin: 5, DebounceEnd: 1}),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: true, Northbound: true, MaxDebounceBegin: &two, MaxDebounceEnd: &two}, StatusDebounce, []string{"debounce_begin_exceeded"}, false},
		{"flags and severity together keep the first reason as status", xgress(vdcm.AlarmSetting{ID: 34, Name: "PAT Error", Enabled: true, Northbound: false, Severity: "Information"}),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: true, Northbound: true, MinSeverity: "Minor"}, StatusNorthboundOff, []string{"northbound_off", "severity_below_min"}, true},
		{"an alarm that must be off but is on", xgress(as(34, "PAT Error", true, true)),
			Item{AlarmID: 34, Name: "PAT Error", Scope: ScopeXgress, Enable: false, Northbound: false}, StatusMismatch, []string{"enabled_unexpectedly", "northbound_unexpected"}, false},
		{"unknown scope in a profile", xgress(), Item{AlarmID: 1, Name: "x", Scope: "weird"}, StatusUnknown, []string{"unknown_scope"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Audit(tc.settings, profile(tc.item))
			if len(r.Findings) != 1 {
				t.Fatalf("findings: %+v", r.Findings)
			}
			f := r.Findings[0]
			if f.Status != tc.status || f.Remediable != tc.remediable {
				t.Fatalf("status %s remediable %v, want %s %v (%+v)", f.Status, f.Remediable, tc.status, tc.remediable, f)
			}
			if !reflect.DeepEqual(append([]string{}, f.Problems...), append([]string{}, tc.problems...)) {
				t.Fatalf("problems %v, want %v", f.Problems, tc.problems)
			}
			wantDrift := tc.status != StatusCompliant && tc.status != StatusUnknown
			if (r.Drifted == 1) != wantDrift || (r.Unknown == 1) != (tc.status == StatusUnknown) || (r.Compliant == 1) != (tc.status == StatusCompliant) {
				t.Fatalf("counts: %+v", r)
			}
		})
	}
}

func TestAuditCountsAndOrder(t *testing.T) {
	s := xgress(as(2, "Sync Byte Error", true, true), as(3, "CC Error", true, false), as(9, "PID Error", false, false))
	r := Audit(s, profile(req(9, "PID Error"), req(2, "Sync Byte Error"), req(3, "CC Error"), req(34, "PAT Error")))
	if r.Required != 4 || r.Compliant != 1 || r.Drifted != 3 || r.Unknown != 0 {
		t.Fatalf("%+v", r)
	}
	var ids []int
	for _, f := range r.Findings {
		ids = append(ids, f.AlarmID)
	}
	if !reflect.DeepEqual(ids, []int{9, 2, 3, 34}) {
		t.Fatalf("findings must follow the profile: %v", ids)
	}
	if got := len(r.DriftedFindings()); got != 3 {
		t.Fatalf("drifted findings = %d", got)
	}
	// Pure: the same inputs, the same output.
	if r2 := Audit(s, profile(req(9, "PID Error"), req(2, "Sync Byte Error"), req(3, "CC Error"), req(34, "PAT Error"))); !reflect.DeepEqual(r, r2) {
		t.Fatal("Audit is not deterministic")
	}
}

func TestAuditOptionsAndFacts(t *testing.T) {
	yes, no := true, false
	s := xgress(as(2, "Sync Byte Error", true, true))
	s.XgressOptions = &vdcm.XgressOptions{GenerateAlarms: "GroomedOnly"}
	s.Thumbnail = &vdcm.ThumbnailConfig{Enabled: false}
	s.NodeOptions = &vdcm.NodeAlarmOptions{SendNorthbound: false}

	p := profile(req(2, "Sync Byte Error"))
	p.Options = Options{ThumbnailEnabled: &yes, GenerateAlarms: "All"}
	r := Audit(s, p)
	if r.Required != 3 || r.Compliant != 1 || r.Drifted != 2 {
		t.Fatalf("%+v", r)
	}
	th, ga := r.Findings[1], r.Findings[2]
	if th.Scope != ScopeThumbnail || th.Status != StatusMismatch || !th.Remediable || *th.Actual.ThumbnailEnabled {
		t.Errorf("thumbnail: %+v", th)
	}
	if ga.Scope != ScopeOptions || ga.Status != StatusMismatch || ga.Remediable || ga.Actual.GenerateAlarms != "GroomedOnly" {
		t.Errorf("generateAlarms: %+v", ga)
	}
	if r.Facts.GenerateAlarms != "GroomedOnly" || r.Facts.ThumbnailEnabled == nil || *r.Facts.ThumbnailEnabled ||
		r.Facts.NodeSendNorthbound == nil || *r.Facts.NodeSendNorthbound || len(r.Facts.Notes) != 1 {
		t.Errorf("facts: %+v", r.Facts)
	}

	// Expectations that hold, and options that could not be read.
	p.Options = Options{ThumbnailEnabled: &no, GenerateAlarms: "groomedonly"}
	if r := Audit(s, p); r.Drifted != 0 || r.Compliant != 3 {
		t.Errorf("%+v", r)
	}
	if r := Audit(xgress(as(2, "Sync Byte Error", true, true)), p); r.Unknown != 2 || r.Drifted != 0 {
		t.Errorf("unreadable options must be unknown: %+v", r)
	}
	// Options not asked for by the profile are facts only.
	if r := Audit(s, profile(req(2, "Sync Byte Error"))); r.Required != 1 {
		t.Errorf("%+v", r)
	}
}

func TestAuditAllFamiliesUnreadableIsAllUnknown(t *testing.T) {
	r := Audit(vdcm.AlarmSettings{Missing: vdcm.AlarmScopes}, Baseline())
	if r.Required != 10 || r.Unknown != 10 || r.Drifted != 0 || r.Compliant != 0 {
		t.Fatalf("%+v", r)
	}
	if !reflect.DeepEqual(r.Facts.MissingFamilies, []string{"node", "xgress", "vmfp"}) {
		t.Fatalf("%v", r.Facts.MissingFamilies)
	}
}

// ---- the seeded profile ------------------------------------------------------

func TestBaselineHasExactlyTheTenRequiredAlarms(t *testing.T) {
	want := map[int]string{2: "Sync Byte Error", 3: "CC Error", 9: "PID Error", 32: "Unreferenced Pid Error", 34: "PAT Error",
		35: "PMT Error", 55: "TS Loss", 929: "Transport Error", 933: "PTS Error", 934: "CAT Error"}
	b := Baseline()
	if len(b.Items) != len(want) {
		t.Fatalf("%d items", len(b.Items))
	}
	for _, it := range b.Items {
		if want[it.AlarmID] != it.Name || it.Scope != ScopeXgress || !it.Enable || !it.Northbound || it.MinSeverity != "" {
			t.Errorf("unexpected item %+v", it)
		}
		delete(want, it.AlarmID)
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
	for _, it := range b.Items {
		if it.AlarmID == 945 || strings.Contains(strings.ToLower(it.Name), "srt") {
			t.Errorf("SRT connection loss must not be required: %+v", it)
		}
	}
}

// The migration seeds the profile as JSON; it must say what Baseline() says.
func TestMigrationSeedMatchesBaseline(t *testing.T) {
	raw, err := fs.ReadFile(store.Migrations(), "migrations/00005_alarm_settings_audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)'(\[\s*\{.*?\}\s*\])'::jsonb`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("no seed JSON in the migration")
	}
	var seeded []Item
	if err := json.Unmarshal(m[1], &seeded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seeded, Baseline().Items) {
		t.Fatalf("migration seed differs from Baseline():\n%+v\n%+v", seeded, Baseline().Items)
	}
	if !strings.Contains(string(raw), "'"+BaselineName+"'") {
		t.Fatal("profile name differs")
	}
}

// ---- the lab captures (skipped when reference/captures is absent) ---------------

// Acceptance of M6-08: the baseline reports exactly the drift of
// docs/OPEN_QUESTIONS.md §2.2 (F-1), read through the adapter from the captured
// payloads.
func TestBaselineAgainstTheLabCaptures(t *testing.T) {
	// For the three devices of the F-1 table the status of every alarm is fixed.
	type states map[int]string
	f1 := map[string]states{
		"192.0.2.103":   {2: "on", 3: "on", 9: "off", 34: "nb off", 35: "nb off", 55: "nb off", 929: "nb off", 933: "off", 934: "nb off", 32: "off"},
		"192.0.2.101":   {2: "on", 3: "on", 9: "on", 34: "nb off", 35: "nb off", 55: "nb off", 929: "nb off", 933: "nb off", 934: "nb off", 32: "nb off"},
		"203.0.113.104": {2: "on", 3: "on", 9: "on", 34: "on", 35: "on", 55: "nb off", 929: "nb off", 933: "nb off", 934: "nb off", 32: "off"},
	}
	// Computed from the same captures for the two devices outside the F-1 table.
	drift := map[string]int{"192.0.2.103": 8, "192.0.2.101": 7, "203.0.113.104": 5, "203.0.113.103": 4, "192.0.2.100": 9}
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			d := newCaptureDevice(t, ip)
			reg, keys := newMemRegistry(), testKeys(t)
			reg.add(t, keys, d, "v1", ip, false)
			settings, err := mustReader(t, readerFor(reg, keys), "v1").AlarmSettings(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			r := Audit(settings, Baseline())
			if r.Required != 10 || r.Drifted != drift[ip] || r.Compliant != 10-drift[ip] || r.Unknown != 0 {
				t.Fatalf("%s: drifted %d of %d (compliant %d), want %d", ip, r.Drifted, r.Required, r.Compliant, drift[ip])
			}
			for _, f := range r.Findings {
				if f.AlarmID == 945 || strings.Contains(strings.ToLower(f.Name), "srt") {
					t.Errorf("SRT connection loss was reported: %+v", f)
				}
				if f.Status == StatusMissing {
					t.Errorf("a required alarm is missing on %s: %+v", ip, f)
				}
			}
			if want, ok := f1[ip]; ok {
				for _, f := range r.Findings {
					got := "on"
					switch f.Status {
					case StatusDisabled:
						got = "off"
					case StatusNorthboundOff:
						got = "nb off"
					case StatusCompliant:
					default:
						got = string(f.Status)
					}
					// F-1 writes "off" for an alarm that is disabled (with or without northbound).
					if got != want[f.AlarmID] {
						t.Errorf("%s alarm %d (%s): %s, F-1 says %s", ip, f.AlarmID, f.Name, got, want[f.AlarmID])
					}
				}
			}
			if r.Facts.GenerateAlarms != "GroomedOnly" {
				t.Errorf("generateAlarms = %q", r.Facts.GenerateAlarms)
			}
			if r.Facts.ThumbnailEnabled == nil {
				t.Errorf("thumbnail state not read")
			}
		})
	}
}

func mustReader(t *testing.T, src ReaderSource, id string) SettingsReader {
	t.Helper()
	r, err := src(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
