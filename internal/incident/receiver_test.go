package incident

import "testing"

// recv is the position of a receive-only input of a service.
func recv(svc string) []Position { return []Position{{ServiceID: svc, Active: true, Receiver: true}} }

func TestAlarmOnAReceiveOnlyInputHasReceiverImpactAndOpensNoIncident(t *testing.T) {
	in := Input{Positions: map[string][]Position{"rcv": recv("svc")},
		Alarms: []Alarm{mkAlarm("a", "rcv", "v1", "Input Loss", "loss", "critical", 0)}}
	r := Compute(in)
	a := r.Alarms["a"]
	if a.Impact != ImpactReceiver || a.Services["svc"] != ImpactReceiver || a.Role != RoleStandalone {
		t.Errorf("alarm %+v", a)
	}
	if len(r.Incidents) != 0 {
		t.Errorf("a lone receiver alarm opens no incident: %+v", r.Incidents)
	}
}

func TestReceiverAlarmFollowsAnUpstreamCause(t *testing.T) {
	// e0 (sender output, on the service's active path) loses its signal; the receiver downstream of it loses it
	// a moment later: one incident, the receiver's alarm consequential, the service hit at full impact by the root.
	in := Input{
		Upstream:  map[string][]Upstream{"rcv": {{EntityID: "e0", VDCMID: "v0", Depth: 1}}},
		Positions: map[string][]Position{"e0": active("svc"), "rcv": recv("svc")},
		Alarms: []Alarm{
			mkAlarm("root", "e0", "v0", "TS Loss", "loss", "critical", 0),
			mkAlarm("rx", "rcv", "v1", "Input Loss", "loss", "critical", 2),
		},
	}
	r := Compute(in)
	if len(r.Incidents) != 1 || r.Incidents[0].RootAlarmID != "root" || len(r.Incidents[0].Members) != 2 {
		t.Fatalf("incidents %+v", r.Incidents)
	}
	if r.Alarms["rx"].Role != RoleConsequential || r.Alarms["rx"].RootID != "root" || r.Alarms["rx"].Impact != ImpactReceiver {
		t.Errorf("receiver alarm %+v", r.Alarms["rx"])
	}
	if r.Incidents[0].Services["svc"] != ImpactService {
		t.Errorf("services %v", r.Incidents[0].Services)
	}
}

func TestReceiverAlarmUnderAStandbyUpstreamCauseStaysAWarning(t *testing.T) {
	// The root is on a standby leg of the service (redundancy impact): the incident is a warning, and so is the
	// receiver's part of it.
	in := Input{
		Upstream:  map[string][]Upstream{"rcv": {{EntityID: "e0", VDCMID: "v0", Depth: 1}}},
		Positions: map[string][]Position{"e0": {{ServiceID: "svc", Active: false}}, "rcv": recv("svc")},
		Alarms: []Alarm{
			mkAlarm("root", "e0", "v0", "TS Loss", "loss", "critical", 0),
			mkAlarm("rx", "rcv", "v1", "Input Loss", "loss", "critical", 1),
		},
	}
	r := Compute(in)
	if len(r.Incidents) != 1 || r.Incidents[0].Severity != "warning" || r.Incidents[0].Services["svc"] != ImpactRedundancy {
		t.Fatalf("incidents %+v", r.Incidents)
	}
}

func TestReceiverImpactCapsTheSeverityOfAnIncident(t *testing.T) {
	// The receiver's alarm is the only one that touches "other": it joins the incident of a root that affects
	// "svc" at full impact; for "other" it is a warning.
	in := Input{
		Upstream:  map[string][]Upstream{"rcv": {{EntityID: "e0", VDCMID: "v0", Depth: 1}}},
		Positions: map[string][]Position{"e0": active("svc"), "rcv": append(recv("other"), Position{ServiceID: "svc", Active: true, Receiver: true})},
		Alarms: []Alarm{
			mkAlarm("root", "e0", "v0", "TS Loss", "loss", "warning", 0),
			mkAlarm("rx", "rcv", "v1", "Input Loss", "loss", "critical", 1),
		},
	}
	r := Compute(in)
	if len(r.Incidents) != 1 {
		t.Fatalf("%+v", r.Incidents)
	}
	// "svc" is hit by the warning root at service impact; the critical receiver alarm counts for "other" and
	// "svc" only as a warning: the incident is not critical.
	if sev := r.Incidents[0].Severity; sev != "warning" {
		t.Errorf("severity %s, want warning", sev)
	}
	if r.Incidents[0].Services["other"] != ImpactReceiver {
		t.Errorf("services %v", r.Incidents[0].Services)
	}
}

func TestEntityThatIsReceiverInOneServiceAndLiveInAnotherHasServiceImpact(t *testing.T) {
	in := Input{Positions: map[string][]Position{"src": {{ServiceID: "a", Active: true, Receiver: true}, {ServiceID: "b", Active: true}}},
		Alarms: []Alarm{mkAlarm("x", "src", "v1", "Input Loss", "loss", "critical", 0)}}
	r := Compute(in)
	if r.Alarms["x"].Impact != ImpactService || r.Alarms["x"].Services["a"] != ImpactReceiver || r.Alarms["x"].Services["b"] != ImpactService {
		t.Errorf("%+v", r.Alarms["x"])
	}
	if len(r.Incidents) != 1 {
		t.Errorf("the live service has an incident: %+v", r.Incidents)
	}
}

func TestUnreachableReceiverDeviceAffectsTheServiceAsAReceiverOnly(t *testing.T) {
	in := Input{VDCMServices: map[string][]string{"v1": {"live"}}, VDCMReceivers: map[string][]string{"v1": {"fed"}},
		Alarms: []Alarm{unreachable("u", "v1", 0)}}
	r := Compute(in)
	a := r.Alarms["u"]
	if a.Services["live"] != ImpactService || a.Services["fed"] != ImpactReceiver {
		t.Errorf("%+v", a)
	}
	// A device that has only receivers opens no incident of its own for them.
	only := Compute(Input{VDCMReceivers: map[string][]string{"v1": {"fed"}}, Alarms: []Alarm{unreachable("u", "v1", 0)}})
	if len(only.Incidents) != 1 {
		// the unreachable alarm is a vDCM-level root and always an incident (it is the device's own failure)
		t.Errorf("incidents %+v", only.Incidents)
	}
	if only.Incidents[0].Services["fed"] != ImpactReceiver || only.Incidents[0].Severity != "warning" {
		t.Errorf("%+v", only.Incidents[0])
	}
}

func TestEffectiveSeverity(t *testing.T) {
	if effective("critical", ImpactReceiver) != "warning" || effective("critical", ImpactRedundancy) != "warning" || effective("critical", ImpactService) != "critical" {
		t.Error("effective severity")
	}
	if maxImpact(ImpactReceiver, ImpactRedundancy) != ImpactRedundancy || maxImpact(ImpactNone, ImpactReceiver) != ImpactReceiver || maxImpact(ImpactService, ImpactReceiver) != ImpactService {
		t.Error("impact order")
	}
}
