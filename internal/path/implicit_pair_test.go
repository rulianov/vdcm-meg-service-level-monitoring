package path

import (
	"testing"

	"vdcm-monitor/internal/appsettings"
)

// declaredRole sets vdcm.ha_role on a device that is in no HA group (the lab's MUX 01 and MUX 02: the
// operator named the roles but never accepted the suggested group).
func declaredRole(role string, active *bool) func(*Device) {
	return func(d *Device) { d.Role, d.NodeActive = role, active }
}

// muxPair is the lab shape: a transcoder feeds the multicast 232.2.1.0:49410 to MUX 01 (main) and MUX 02
// (backup), neither in an HA group.
func muxPair(main, backup func(*Device)) Input {
	f := newFixture()
	f.device("v-x", "xCoder 01")
	f.device("v-1", "MUX 01", main)
	f.device("v-2", "MUX 02", backup)
	x := f.gateway("v-x", "x", "UDP", "233.31.1.10:50000", "UDP", "232.2.1.0:49410")
	m1 := f.gateway("v-1", "m1", "UDP", "232.2.1.0:49410", "UDP", "232.1.1.99:49410")
	m2 := f.gateway("v-2", "m2", "UDP", "232.2.1.0:49410", "UDP", "232.1.1.99:49410")
	f.link("l-1", x.ts, m1.src, "auto", "udp:232.2.1.0:49410", false)
	f.link("l-2", x.ts, m2.src, "auto", "udp:232.2.1.0:49410", false)
	return f.in
}

func hopOf(t *testing.T, g Graph, stage int, name string) Hop {
	t.Helper()
	for _, st := range g.Stages {
		if st.Index != stage {
			continue
		}
		for _, h := range st.Hops {
			if h.VDCM.Name == name {
				return h
			}
		}
	}
	t.Fatalf("no hop %s at stage %d in %+v", name, stage, g.Stages)
	return Hop{}
}

func stageOf(t *testing.T, g Graph, idx int) Stage {
	t.Helper()
	for _, st := range g.Stages {
		if st.Index == idx {
			return st
		}
	}
	t.Fatalf("no stage %d", idx)
	return Stage{}
}

// The backup MUX is a parallel branch of the same stage: labelled backup, standby while the main carries
// the service, and the stage is a pair although no HA group exists.
func TestImplicitPairShowsTheBackupAsStandby(t *testing.T) {
	g := Build(muxPair(declaredRole("main", bptr(true)), declaredRole("backup", bptr(false))))
	st := stageOf(t, g, 2)
	if len(st.Hops) != 2 {
		t.Fatalf("stage 2 has %d hops, want MUX 01 and MUX 02", len(st.Hops))
	}
	if st.Redundancy != RedPair || st.HAGroup != nil {
		t.Errorf("stage redundancy = %q group %v, want a pair without a group", st.Redundancy, st.HAGroup)
	}
	m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02")
	if m1.Leg != LegMain || !m1.Active || m2.Leg != LegBackup || m2.Active {
		t.Errorf("MUX 01 %s active=%v, MUX 02 %s active=%v; want main active and backup standby", m1.Leg, m1.Active, m2.Leg, m2.Active)
	}
	if st.Hops[0].VDCM.Name != "MUX 01" {
		t.Errorf("the main leg comes first, got %s", st.Hops[0].VDCM.Name)
	}
	for _, in := range m2.Inputs {
		if in.Active {
			t.Errorf("the input %s of a standby hop is drawn active", in.Entity.Label)
		}
	}
	if r := ProtectionReasons(g, appsettings.ProtectionFailover); len(r) != 0 {
		t.Errorf("a backup that is merely standby makes the service protected: %+v", r)
	}
	// The link into the standby branch is drawn standby, the main one is active.
	for _, e := range g.Edges {
		if e.LinkID == "l-2" && e.Active {
			t.Errorf("the link to the standby MUX 02 is active")
		}
		if e.LinkID == "l-1" && !e.Active {
			t.Errorf("the link to MUX 01 is not active")
		}
	}
}

// A failure on the backup branch stays on the backup branch: the main hop and the first stages are OK.
func TestImplicitPairKeepsTheBackupHealthApart(t *testing.T) {
	in := muxPair(declaredRole("main", bptr(true)), declaredRole("backup", bptr(false)))
	in.Alarms = append(in.Alarms, Alarm{EntityID: "m2-src", Category: "loss", Severity: "critical"})
	g := Build(in)
	if h := hopOf(t, g, 2, "MUX 01").Health; h != HealthOK {
		t.Errorf("MUX 01 = %s, want OK", h)
	}
	m2 := hopOf(t, g, 2, "MUX 02")
	if m2.Health != HealthAlarm {
		t.Errorf("MUX 02 = %s, want its own ALARM", m2.Health)
	}
	for _, name := range []string{"xCoder 01"} {
		if h := hopOf(t, g, 1, name).Health; h != HealthOK {
			t.Errorf("%s = %s, want OK", name, h)
		}
	}
	if m2.Active {
		t.Error("the failing backup is not standby")
	}
}

// The backup takes over: it reports Active and the main reports Inactive (or does not answer).
func TestImplicitPairFailover(t *testing.T) {
	for name, main := range map[string]func(*Device){
		"main inactive":    declaredRole("main", bptr(false)),
		"main unreachable": func(d *Device) { declaredRole("main", nil)(d); d.Reachable = false },
	} {
		t.Run(name, func(t *testing.T) {
			g := Build(muxPair(main, declaredRole("backup", bptr(true))))
			m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02")
			if m1.Active || !m2.Active || m2.Leg != LegBackup {
				t.Fatalf("MUX 01 active=%v, MUX 02 active=%v leg=%s; want the backup to carry", m1.Active, m2.Active, m2.Leg)
			}
			r := ProtectionReasons(g, appsettings.ProtectionFailover)
			if len(r) != 1 || r[0].Kind != ReasonBackupLeg {
				t.Errorf("reasons = %+v, want the service to run on the backup leg", r)
			}
		})
	}
}

// Nothing reports its activation: the main is taken as active, the backup as standby.
func TestImplicitPairWithoutActivationReports(t *testing.T) {
	g := Build(muxPair(declaredRole("main", nil), declaredRole("backup", nil)))
	if m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02"); !m1.Active || m2.Active {
		t.Errorf("MUX 01 active=%v, MUX 02 active=%v, want true and false", m1.Active, m2.Active)
	}
}

// Both report Active (a split brain, or live-live): both are shown active, as in a group.
func TestImplicitPairLiveLive(t *testing.T) {
	ll := func(role string) func(*Device) {
		return func(d *Device) { declaredRole(role, bptr(true))(d); d.HARole = "LiveLive" }
	}
	g := Build(muxPair(ll("main"), ll("backup")))
	if m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02"); !m1.Active || !m2.Active {
		t.Errorf("MUX 01 active=%v, MUX 02 active=%v, want both", m1.Active, m2.Active)
	}
}

// Only what the operator declared and the devices report counts. Nothing is invented for a device that
// declares no role, and a second receiver of the stream without a declared role stays an active branch.
func TestImplicitPairNeedsDeclaredRoles(t *testing.T) {
	standalone := func(d *Device) { d.NodeActive = bptr(false) } // role stays standalone
	g := Build(muxPair(declaredRole("main", bptr(true)), standalone))
	st := stageOf(t, g, 2)
	if st.Redundancy != RedNone {
		t.Errorf("redundancy = %q, want none: only one device declared a role", st.Redundancy)
	}
	if m2 := hopOf(t, g, 2, "MUX 02"); !m2.Active || m2.Leg != LegMain {
		t.Errorf("an undeclared device is its own active main leg, got %s active=%v", m2.Leg, m2.Active)
	}
	// Two declared mains are no pair; each is judged by what it reports.
	g = Build(muxPair(declaredRole("main", bptr(true)), declaredRole("main", bptr(false))))
	if st := stageOf(t, g, 2); st.Redundancy != RedNone {
		t.Errorf("two mains: redundancy = %q, want none", st.Redundancy)
	}
	if m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02"); !m1.Active || m2.Active {
		t.Errorf("MUX 01 active=%v, MUX 02 active=%v, want true and false (own report)", m1.Active, m2.Active)
	}
}

// A declared backup whose main is not part of the service still says what it is: standby when it reports
// so, active when it reports Active or says nothing.
func TestLoneDeclaredBackup(t *testing.T) {
	cases := map[string]struct {
		active *bool
		want   bool
	}{"inactive": {bptr(false), false}, "active": {bptr(true), true}, "unknown": {nil, true}}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture()
			f.device("v-2", "MUX 02", declaredRole("backup", c.active))
			f.gateway("v-2", "m2", "UDP", "232.2.1.0:49410", "UDP", "232.1.1.99:49410")
			g := Build(f.in)
			if h := hopOf(t, g, 1, "MUX 02"); h.Active != c.want || h.Leg != LegBackup {
				t.Errorf("active=%v leg=%s, want active=%v on the backup leg", h.Active, h.Leg, c.want)
			}
			if st := stageOf(t, g, 1); st.Redundancy != RedNone {
				t.Errorf("a single hop is no pair, got %q", st.Redundancy)
			}
		})
	}
}

// A device in a group keeps the group rules; a standalone device reporting Inactive stays active.
func TestStandaloneDeviceIsNotStandby(t *testing.T) {
	f := newFixture()
	f.device("v-1", "Gateway", func(d *Device) { d.NodeActive = bptr(false) })
	f.gateway("v-1", "g", "UDP", "232.2.1.0:49410", "UDP", "232.1.1.99:49410")
	if h := hopOf(t, Build(f.in), 1, "Gateway"); !h.Active {
		t.Error("a standalone device is active")
	}
}
