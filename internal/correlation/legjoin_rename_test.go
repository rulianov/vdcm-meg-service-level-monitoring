package correlation

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// fiestaSwitchScenario is the FIESTA/Jackpot lab shape (2026-11-13). The Source device sends FIESTA and Jackpot. The
// xCoder takes FIESTA as the main input, Jackpot on the TS backup, loops the main TS through and has an output service
// fed by the main input that the device names outName: "FIESTA" while the main is on air, "Jackpot" once the backup
// carries (the output service follows the carrying leg, guide p.1003). Jackpot has no service of its own on the xCoder.
type fiestaSwitchIDs struct {
	fiesta, jeo             chainIDs
	srcMain, srcBackup      *Entity
	isFIESTA, isJeo, outSvc *Entity
	loopTS, outTS           *Entity
}

func fiestaSwitchScenario(outName string) (*scenario, fiestaSwitchIDs) {
	s := newScenario().device("src", "10.0.0.1").device("xc", "10.0.1.1")
	var g fiestaSwitchIDs
	g.fiesta = s.chain("src", "FIESTA", 1, nil, []Key{udpOut("233.30.1.3", 50000, "10.0.0.1")})
	g.jeo = s.chain("src", "Jackpot", 1, nil, []Key{udpOut("233.30.1.4", 50000, "10.0.0.1")})
	g.srcMain = s.add("xc", vdcm.KindSource, "UDP 233.30.1.3:50000", nil, udpIn("233.30.1.3", 50000, "10.0.0.1"))
	g.srcBackup = s.add("xc", vdcm.KindSource, "UDP 233.30.1.4:50000", map[string]any{"backupOf": g.srcMain.NativeID}, udpIn("233.30.1.4", 50000, "10.0.0.1"))
	is := func(name string, src *Entity) *Entity {
		e := s.add("xc", vdcm.KindInputService, name, map[string]any{"serviceId": float64(1), "serviceSystemName": name, "sourceId": src.NativeID})
		s.edge(src.ID, e.ID, vdcm.EdgeContains)
		return e
	}
	g.isFIESTA, g.isJeo = is("FIESTA", g.srcMain), is("Jackpot", g.srcBackup)
	s.edge(g.srcMain.ID, g.srcBackup.ID, vdcm.EdgeTSBackup)
	g.loopTS = s.add("xc", vdcm.KindOutputLTTS, "UDP 234.99.1.2:50000", nil, udpOut("234.99.1.2", 50000, "10.0.1.1"))
	s.edge(g.srcMain.ID, g.loopTS.ID, vdcm.EdgeTSRoutes)
	g.outSvc = s.add("xc", vdcm.KindOutputService, outName, map[string]any{"sid": float64(1)})
	g.outTS = s.add("xc", vdcm.KindOutputTS, "UDP 234.99.1.1:50000", nil, udpOut("234.99.1.1", 50000, "10.0.1.1"))
	s.edge(g.isFIESTA.ID, g.outSvc.ID, vdcm.EdgeRoutes)
	s.edge(g.outTS.ID, g.outSvc.ID, vdcm.EdgeContains)
	return s, g
}

// Regression (lab, 2026-11-13): when the backup TS took over, the device renamed the output service of FIESTA to
// "Jackpot", the leg join matched the Jackpot upstream against the owner's output service name and joined the
// Jackpot chain into FIESTA, so FIESTA's service was named Jackpot and held both chains.
func TestLegJoinDoesNotTakeTheBackupProgrammeForTheOwnersWhenTheOutputIsRenamed(t *testing.T) {
	for _, outName := range []string{"FIESTA", "Jackpot"} {
		s, g := fiestaSwitchScenario(outName)
		out := Run(s.groupsSnapshot())
		fiesta := serviceHolding(t, out, g.fiesta.osvc.ID)
		jeo := serviceHolding(t, out, g.jeo.osvc.ID)
		if len(fiesta) != 1 || len(jeo) != 1 {
			t.Fatalf("output %q: services %v", outName, serviceSummary(out))
		}
		if fiesta[0].Anchor == jeo[0].Anchor {
			t.Errorf("output %q: the Jackpot chain is joined into FIESTA: %v", outName, serviceSummary(out))
		}
		if fiesta[0].Name != "FIESTA" || jeo[0].Name != "Jackpot" {
			t.Errorf("output %q: names %q and %q", outName, fiesta[0].Name, jeo[0].Name)
		}
		if r := fiesta[0].Members[g.outSvc.ID]; r != service.RoleOutput {
			t.Errorf("output %q: the xCoder output service has role %q in FIESTA", outName, r)
		}
		if r := jeo[0].Members[g.srcBackup.ID]; r != service.RoleReceiver {
			t.Errorf("output %q: the backup TS is %q in Jackpot", outName, r)
		}
	}
}

// The stored lump of the lab (one service holding both chains, named Jackpot) must not keep itself alive through the
// stickiness of the programme: the backup's programme is the backup's, whatever is stored.
func TestStoredLumpOfTheBackupProgrammeIsSplit(t *testing.T) {
	s, g := fiestaSwitchScenario("Jackpot")
	first := Run(s.groupsSnapshot())
	members := map[string]string{}
	for _, x := range first.Services.Services {
		for id, role := range x.Members {
			if cur, ok := members[id]; !ok || role != service.RoleReceiver && role != service.RoleLeg {
				_ = cur
				members[id] = role
			}
		}
	}
	// A leg member is what makes a stored service count as written by the groups model.
	members[g.srcBackup.ID] = service.RoleLeg
	s.have = []ExistingService{{ID: "lump", Anchor: "src:" + g.fiesta.osvc.NativeID, Name: "Jackpot", NameSource: "derived", Members: members}}
	out := Run(s.groupsSnapshot())
	if a, b := serviceHolding(t, out, g.fiesta.osvc.ID), serviceHolding(t, out, g.jeo.osvc.ID); len(a) != 1 || len(b) != 1 || a[0].Anchor == b[0].Anchor {
		t.Fatalf("the lump survives: %v", serviceSummary(out))
	}
}
