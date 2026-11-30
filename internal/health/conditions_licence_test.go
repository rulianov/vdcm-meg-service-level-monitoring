package health

import (
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
)

func v2Licence(t *testing.T) {
	t.Helper()
	alarm.UseCatalogueV2.Store(true)
	t.Cleanup(func() { alarm.UseCatalogueV2.Store(false) })
}

func i64(v int64) *int64 { return &v }

var licenceNow = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

// licenceStateAlarm returns the licence_state condition of a state text, if any.
func licenceStateAlarm(l LicenceView) (alarm.Condition, bool) {
	for _, c := range licenceConditions(licenceNow, &SlowView{Licence: &l}) {
		if c.Key == KeyLicenceState {
			return c, true
		}
	}
	return alarm.Condition{}, false
}

func licenceHas(l LicenceView, key string) bool {
	for _, c := range licenceConditions(licenceNow, &SlowView{Licence: &l}) {
		if c.Key == key {
			return true
		}
	}
	return false
}

// With the switch off the licence alarms are the ones of v1, whatever the state text says (the guide's states
// included): any state but "authorized" is a warning, "compliance" and "unlicensed" are major.
func TestLicenceV1IsUnchangedWithTheSwitchOff(t *testing.T) {
	if alarm.UseCatalogueV2.Load() {
		t.Fatal("the switch must default to false")
	}
	for state, want := range map[string]alarm.Severity{
		"Evaluation Period Expired": alarm.SevWarning, "Authorization Expired": alarm.SevWarning, "Evaluation": alarm.SevWarning,
		"Temporary License": alarm.SevWarning, "outOfCompliance": alarm.SevMajor, "Out Of Compliance": alarm.SevMajor,
		"unlicensed": alarm.SevMajor, "something new": alarm.SevWarning,
	} {
		c, ok := licenceStateAlarm(LicenceView{State: state, OOCSecondsLeft: i64(3600)})
		if !ok || c.Severity != want || c.Category != alarm.CatLicence || c.Subject != "Licence state: "+state {
			t.Errorf("v1 %q = %+v %v, want %s", state, c, ok, want)
		}
	}
	for _, state := range []string{"authorized", "Authorized", ""} {
		if _, ok := licenceStateAlarm(LicenceView{State: state}); ok {
			t.Errorf("v1 %q raised a state alarm", state)
		}
	}
	// A container is not special in v1.
	if _, ok := licenceStateAlarm(LicenceView{State: "Evaluation Period Expired", DeployMode: "container"}); !ok {
		t.Error("v1 must not know deployMode")
	}
	// The lease alarm is for authorized only.
	if licenceHas(LicenceView{State: "Temporary License", EvalSecondsLeft: i64(3600)}, KeyLicenceLease) {
		t.Error("v1 lease alarm for a temporary licence")
	}
	if !licenceHas(LicenceView{State: "authorized", EvalSecondsLeft: i64(3600)}, KeyLicenceLease) {
		t.Error("v1 lease alarm missing")
	}
}

func TestLicenceStatesV2(t *testing.T) {
	v2Licence(t)
	type want struct {
		raised bool
		sev    alarm.Severity
		text   string // a substring of the subject
	}
	for _, tc := range []struct {
		name string
		l    LicenceView
		want want
	}{
		// The states of the guide, p.93-95, with the spellings of the GUI.
		{"evaluation expired", LicenceView{State: "Evaluation Period Expired"}, want{true, alarm.SevCritical, "output streaming is disabled"}},
		{"authorization expired", LicenceView{State: "Authorization Expired"}, want{true, alarm.SevMajor, "configuration changes are blocked"}},
		{"out of compliance, no countdown", LicenceView{State: "Out Of Compliance"}, want{true, alarm.SevWarning, ""}},
		{"out of compliance, 10 days", LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(10 * 86400)}, want{true, alarm.SevWarning, "10 days of out-of-compliance time left"}},
		{"out of compliance, 3 days", LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(3 * 86400)}, want{true, alarm.SevWarning, "3 days"}},
		{"out of compliance, under 2 days", LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(47 * 3600)}, want{true, alarm.SevMajor, "47 hours"}},
		{"out of compliance, 0 left", LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(0)}, want{true, alarm.SevMajor, "0 hours"}},
		{"evaluation", LicenceView{State: "Evaluation", EvalSecondsLeft: i64(5 * 86400)}, want{true, alarm.SevWarning, "5 days of evaluation left"}},
		{"evaluation, no time", LicenceView{State: "Evaluation"}, want{true, alarm.SevWarning, ""}},
		{"temporary", LicenceView{State: "Temporary License"}, want{}},
		{"authorized", LicenceView{State: "authorized"}, want{}},
		{"authorized, capitalised", LicenceView{State: "Authorized"}, want{}},
		{"no state", LicenceView{}, want{}},
		// Other spellings of the same states, as an API may give them.
		{"camel case", LicenceView{State: "evaluationPeriodExpired"}, want{true, alarm.SevCritical, ""}},
		{"underscores", LicenceView{State: "AUTHORIZATION_EXPIRED"}, want{true, alarm.SevMajor, ""}},
		{"compliance camel", LicenceView{State: "outOfCompliance"}, want{true, alarm.SevWarning, ""}},
		{"evaluation expired short", LicenceView{State: "evaluationExpired"}, want{true, alarm.SevCritical, ""}},
		{"temporary lowercase", LicenceView{State: "temporary"}, want{}},
		// What the monitor does not know keeps today's result.
		{"unknown spelling", LicenceView{State: "Frobnicated"}, want{true, alarm.SevWarning, "Frobnicated"}},
		{"unlicensed", LicenceView{State: "unlicensed"}, want{true, alarm.SevMajor, ""}},
	} {
		c, ok := licenceStateAlarm(tc.l)
		if ok != tc.want.raised {
			t.Errorf("%s: raised = %v (%+v)", tc.name, ok, c)
			continue
		}
		if !ok {
			continue
		}
		if c.Severity != tc.want.sev || c.Category != alarm.CatLicence || c.Name != "licence_state" || !strings.Contains(c.Subject, tc.want.text) {
			t.Errorf("%s: %+v, want %s containing %q", tc.name, c, tc.want.sev, tc.want.text)
		}
		if c.Detail["state"] != tc.l.State {
			t.Errorf("%s: detail %v", tc.name, c.Detail)
		}
	}
}

// The oocTimeLeft countdown goes into the detail of a compliance alarm, and a state alarm escalates as it runs out.
func TestLicenceOutOfComplianceCountdown(t *testing.T) {
	v2Licence(t)
	c, _ := licenceStateAlarm(LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(86400)})
	if c.Detail["oocSecondsLeft"] != int64(86400) {
		t.Errorf("detail = %v", c.Detail)
	}
	// At exactly LeaseWarning it is still a warning; under it, major.
	at, _ := licenceStateAlarm(LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(int64(LeaseWarning / time.Second))})
	under, _ := licenceStateAlarm(LicenceView{State: "Out Of Compliance", OOCSecondsLeft: i64(int64(LeaseWarning/time.Second) - 1)})
	if at.Severity != alarm.SevWarning || under.Severity != alarm.SevMajor {
		t.Errorf("at the limit %s, under it %s", at.Severity, under.Severity)
	}
	// The sentinel the adapter decodes to nil (outside compliance) is no countdown, and authorized has no alarm
	// whatever the countdown says.
	if _, ok := licenceStateAlarm(LicenceView{State: "authorized", OOCSecondsLeft: i64(3600)}); ok {
		t.Error("authorized with a countdown raised a state alarm")
	}
}

// A DCM in a container needs no licence: nothing is raised, whatever the state or the end of the licence file.
func TestLicenceContainersNeedNone(t *testing.T) {
	v2Licence(t)
	end := licenceNow.Add(-24 * time.Hour)
	for _, mode := range []string{"container", "Container"} {
		l := LicenceView{DeployMode: mode, State: "Evaluation Period Expired", ExpiresAt: &end, EvalSecondsLeft: i64(60)}
		if got := licenceConditions(licenceNow, &SlowView{Licence: &l}); len(got) != 0 {
			t.Errorf("%s: %+v", mode, got)
		}
	}
	for _, mode := range []string{"bareMetal", "virtualized", ""} {
		l := LicenceView{DeployMode: mode, State: "Evaluation Period Expired", ExpiresAt: &end}
		got := licenceConditions(licenceNow, &SlowView{Licence: &l})
		if len(got) != 2 {
			t.Errorf("%q needs a licence: %+v", mode, got)
		}
	}
}

// The lease alarm: little time left on an authorized or a temporary licence.
func TestLicenceLeaseV2(t *testing.T) {
	v2Licence(t)
	for _, tc := range []struct {
		state string
		left  int64
		want  bool
	}{
		{"authorized", 36 * 3600, true},
		{"authorized", 30 * 86400, false},
		{"Temporary License", 36 * 3600, true},
		{"Temporary License", 30 * 86400, false},
		{"Evaluation", 36 * 3600, false}, // the state alarm already carries the time left
		{"Evaluation Period Expired", 0, false},
	} {
		if got := licenceHas(LicenceView{State: tc.state, EvalSecondsLeft: i64(tc.left)}, KeyLicenceLease); got != tc.want {
			t.Errorf("%s with %d s left: lease alarm = %v", tc.state, tc.left, got)
		}
	}
	// A temporary licence has no state alarm of its own even when the lease alarm is raised.
	l := LicenceView{State: "Temporary License", EvalSecondsLeft: i64(3600)}
	if _, ok := licenceStateAlarm(l); ok {
		t.Error("temporary raised a state alarm")
	}
}

// The expiry of the licence file is the same in v1 and v2.
func TestLicenceExpiryIsTheSameInBothVersions(t *testing.T) {
	end := licenceNow.Add(3 * 24 * time.Hour)
	l := LicenceView{State: "authorized", ExpiresAt: &end, Type: "timeLimited"}
	v1 := licenceConditions(licenceNow, &SlowView{Licence: &l})
	v2Licence(t)
	v2 := licenceConditions(licenceNow, &SlowView{Licence: &l})
	if len(v1) != 1 || len(v2) != 1 || v1[0].Key != KeyLicenceExpiry || v1[0].Severity != v2[0].Severity || v1[0].Subject != v2[0].Subject {
		t.Errorf("v1 %+v, v2 %+v", v1, v2)
	}
}

// The lab licences (authorized, bare metal) raise nothing in either version through Conditions.
func TestLabLicencesRaiseNothingInEitherVersion(t *testing.T) {
	for _, on := range []bool{false, true} {
		alarm.UseCatalogueV2.Store(on)
		for _, ip := range labDevices {
			in := labInput(t, ip)
			desired, _ := Conditions(in, DefaultThresholds())
			for _, c := range desired {
				if c.Category == alarm.CatLicence && c.Key != KeyLicenceExpiry {
					t.Errorf("switch %v, %s: %+v", on, ip, c)
				}
			}
		}
	}
	alarm.UseCatalogueV2.Store(false)
}
