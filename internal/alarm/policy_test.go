package alarm

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestClassifyTheBriefsETR290Alarms(t *testing.T) {
	for _, tc := range []struct {
		name   string
		typeID int
		cat    Category
		sev    Severity
		svc    bool
	}{
		{"Sync Byte Error", 2, CatETR290P1, SevMajor, true},
		{"CC Error", 3, CatETR290P1, SevMajor, true},
		{"PAT Error", 34, CatETR290P1, SevMajor, true},
		{"PMT Error", 35, CatETR290P1, SevMajor, true},
		{"PID Error", 9, CatETR290P1, SevMajor, true},
		{"TS Loss", 55, CatLoss, SevCritical, true}, // the brief's "TS Sync Loss" (decision C-8)
		{"Transport Error", 929, CatETR290P2, SevMinor, false},
		{"PTS Error", 933, CatETR290P2, SevMinor, false},
		{"CAT Error", 934, CatETR290P2, SevMinor, false},
		{"Unreferenced Pid Error", 32, CatETR290P3, SevWarning, false},
		{"Audio Input Loss", 561, CatAV, SevMajor, true},
		{"Licensing Warning", 847, CatLicence, SevWarning, false},
		{"Service loss at output", 73, CatLoss, SevCritical, true},
	} {
		got := Classify(vdcm.RawAlarm{Text: tc.name, TypeID: tc.typeID, Severity: "Major"})
		if got.Category != tc.cat || got.Severity != tc.sev || got.ServiceAffecting != tc.svc {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

func TestClassifyFallbacks(t *testing.T) {
	// An unknown ID falls back to the name, then to the vDCM's own severity.
	if got := Classify(vdcm.RawAlarm{Text: "Packager Brand New Alarm", TypeID: 99999}); got.Category != CatPackager || !got.ServiceAffecting {
		t.Fatalf("%+v", got)
	}
	got := Classify(vdcm.RawAlarm{Text: "Something Nobody Has Seen", TypeID: 99998, Severity: "Minor"})
	if got.Category != CatOther || got.Severity != SevMinor || got.ServiceAffecting {
		t.Fatalf("unknown alarms keep the vDCM severity and are not service-affecting: %+v", got)
	}
	for in, want := range map[string]Severity{"Critical": SevCritical, "Major": SevMajor, "Minor": SevMinor, "Warning": SevWarning,
		"Indeterminate": SevWarning, "Information": SevInfo, "": SevInfo, "Novel": SevInfo} {
		if got := FromVDCMSeverity(in); got != want {
			t.Errorf("%q -> %s, want %s", in, got, want)
		}
	}
}

func TestParseDeviceTime(t *testing.T) {
	got, ok := ParseDeviceTime("2026/11/05 21:41:23", -8*3600)
	if !ok || !got.Equal(time.Date(2026, 11, 6, 5, 41, 23, 0, time.UTC)) {
		t.Fatalf("PST 21:41 is 05:41 UTC the next day: %v %v", got, ok)
	}
	if _, ok := ParseDeviceTime("not a time", 0); ok {
		t.Fatal("garbage must not parse")
	}
	if _, ok := ParseDeviceTime("", 0); ok {
		t.Fatal("empty must not parse")
	}
}
