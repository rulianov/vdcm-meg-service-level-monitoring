package path

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
)

// backupSource is the lab shape of the Pylon channels: two encoders send the same multicast, the gateway takes
// the main encoder on input A and the backup encoder on input B (a ts_backup of A, told apart by the sender
// address). The correlation (§7.3 step 4a) puts both encoders into the service, at stage 1.
func backupSource(enc1, enc2 func(*Device), activeB *bool) Input {
	noop := func(*Device) {}
	if enc1 == nil {
		enc1 = noop
	}
	if enc2 == nil {
		enc2 = noop
	}
	f := newFixture()
	f.device("v-e1", "xCoder 01", enc1)
	f.device("v-e2", "xCoder 02", enc2)
	f.device("v-g", "DGW 01")
	e1 := f.gateway("v-e1", "e1", "SRT", ":25002", "UDP", "234.1.3.1:50000")
	e2 := f.gateway("v-e2", "e2", "SRT", ":25002", "UDP", "234.1.3.1:50000")
	g := f.gateway("v-g", "g", "UDP", "234.1.3.1:50000 (Data1)", "SRT", ":26002")
	// The backup TS of the gateway: a second source and its input service, both in the segment through the TS backup.
	f.member(Member{ID: "g-srcB", VDCMID: "v-g", Kind: vdcm.KindSource, NativeID: "g-srcB", Protocol: "UDP", Role: "source",
		Attrs: map[string]any{"metricTS": "234.1.3.1:50000"}})
	f.edge(g.src, "g-srcB", vdcm.EdgeTSBackup, activeB)
	f.link("l-a", e1.ts, g.src, "auto", "udp:234.1.3.1:50000", false)
	f.link("l-b", e2.ts, "g-srcB", "auto", "udp:234.1.3.1:50000", false)
	return f.in
}

func TestBackupSourceIsTheBackupLegOfStageOne(t *testing.T) {
	g := Build(backupSource(nil, nil, bptr(false)))
	if len(g.Unresolved) != 0 {
		t.Errorf("unresolved markers on a fully matched service: %+v", g.Unresolved)
	}
	st := stageOf(t, g, 1)
	if len(st.Hops) != 2 {
		t.Fatalf("stage 1 holds %d hops, want both encoders", len(st.Hops))
	}
	e1, e2 := hopOf(t, g, 1, "xCoder 01"), hopOf(t, g, 1, "xCoder 02")
	if e1.Leg != LegMain || e2.Leg != LegBackup {
		t.Errorf("legs %s / %s, want main / backup", e1.Leg, e2.Leg)
	}
	if st.Hops[0].VDCM.Name != "xCoder 01" {
		t.Errorf("the main leg comes first, got %s", st.Hops[0].VDCM.Name)
	}
	gw := hopOf(t, g, 2, "DGW 01")
	roles := map[string]string{}
	for _, n := range gw.Inputs {
		roles[n.Entity.EntityID] = n.Role
	}
	if roles["g-src"] != RoleMain || roles["g-srcB"] != RoleBackup {
		t.Errorf("input roles %v", roles)
	}
	for _, e := range g.Edges {
		switch e.LinkID {
		case "l-a":
			if !e.Active {
				t.Errorf("the link of the main encoder is not active")
			}
		case "l-b":
			if e.Active {
				t.Errorf("the link of the backup encoder is active while the gateway takes the main input")
			}
		}
	}
	if r := ProtectionReasons(g, appsettings.ProtectionFailover); len(r) != 0 {
		t.Errorf("a hot standby backup source makes the service protected: %+v", r)
	}
}

// The gateway switched to the backup TS: the service runs on its backup input, so it is protected.
func TestBackupSourceTakenByTheGatewayIsProtected(t *testing.T) {
	g := Build(backupSource(nil, nil, bptr(true)))
	if r := ProtectionReasons(g, appsettings.ProtectionFailover); len(r) != 1 || r[0].Kind != ReasonBackupInput {
		t.Errorf("reasons %+v, want the backup input", r)
	}
}

// A device that declares a role keeps it, whatever the inputs say: here the operator called xCoder 02 the main.
func TestBackupSourceKeepsDeclaredRoles(t *testing.T) {
	g := Build(backupSource(declaredRole("backup", bptr(true)), declaredRole("main", bptr(true)), bptr(false)))
	if h := hopOf(t, g, 1, "xCoder 01"); h.Leg != LegBackup {
		t.Errorf("xCoder 01 leg %s, want the declared backup", h.Leg)
	}
	if h := hopOf(t, g, 1, "xCoder 02"); h.Leg != LegMain {
		t.Errorf("xCoder 02 leg %s, want the declared main", h.Leg)
	}
}

// Two senders that both feed main inputs (a mixer taking two programmes) are not backups of each other.
func TestTwoMainSendersStayMain(t *testing.T) {
	in := backupSource(nil, nil, nil)
	in.Edges = nil
	for _, e := range backupSource(nil, nil, nil).Edges {
		if e.Kind != vdcm.EdgeTSBackup {
			in.Edges = append(in.Edges, e)
		}
	}
	g := Build(in)
	for _, name := range []string{"xCoder 01", "xCoder 02"} {
		if h := hopOf(t, g, 1, name); h.Leg != LegMain {
			t.Errorf("%s leg %s without a TS backup, want main", name, h.Leg)
		}
	}
}
