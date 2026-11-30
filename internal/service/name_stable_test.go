package service

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// outputAlternate is the lab case of the owner report (an internal note that is not part of this repository G5, guide p.1003): an output
// service whose main input is "HD MPEG4 02" and whose backup input is "Wickmart". outName is the name the device gives
// the output service at that moment: after a switch to the backup it carries the name of the service that is on air.
func outputAlternate(outName string) ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "SM", "", "UDP", nil), e(vdcm.KindInputService, "main", "HD MPEG4 02", "", nil),
		e(vdcm.KindSource, "SB", "", "UDP", nil), e(vdcm.KindInputService, "bk", "Wickmart", "", nil),
		e(vdcm.KindOutputTS, "O", "", "UDP", nil), e(vdcm.KindOutputService, "out", outName, "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SM"), r(vdcm.KindInputService, "main")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SB"), r(vdcm.KindInputService, "bk")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "main"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeBackup, r(vdcm.KindInputService, "bk"), r(vdcm.KindOutputService, "out")),
	}
	return es, ed
}

// The regression of the owner report: the service keeps the name of its main when the device renames the output service
// after the backup input that carries, and gets the same name back when the main carries again.
func TestServiceNameDoesNotFollowTheCarryingLeg(t *testing.T) {
	for _, tc := range []struct{ phase, outName string }{
		{"main on air", "HD MPEG4 02"},
		{"switched to the backup: the device renames the output", "Wickmart"},
		{"the output name is folded differently", "  wickmart "},
		{"back on the main", "HD MPEG4 02"},
	} {
		es, ed := outputAlternate(tc.outName)
		cs := carry(es, ed)
		if len(cs) != 1 {
			t.Fatalf("%s: %v", tc.phase, anchors(cs))
		}
		if cs[0].Name != "HD MPEG4 02" {
			t.Errorf("%s: name %q, want the main's", tc.phase, cs[0].Name)
		}
	}
}

// A service that first appears while it is already on its backup is named after its main too.
func TestServiceFirstSeenOnBackupIsNamedAfterItsMain(t *testing.T) {
	es, ed := outputAlternate("Wickmart")
	if got := carry(es, ed)[0].Name; got != "HD MPEG4 02" {
		t.Errorf("name %q", got)
	}
}

// What stays as it was: the legacy model (no legs), an operator-chosen output name that no leg carries, a processing
// service named like a leg, and a backup that carries the same name as the main.
func TestLegNameRuleLeavesOtherNamesAlone(t *testing.T) {
	es, ed := outputAlternate("Wickmart")
	if got := Build(es, ed); len(got) != 1 || got[0].Name != "Wickmart" {
		t.Errorf("legacy model keeps the output name: %+v", got)
	}
	es, ed = outputAlternate("Prime Time")
	if got := carry(es, ed)[0].Name; got != "Prime Time" {
		t.Errorf("an output name that no leg carries still names the service: %q", got)
	}

	// A processing service is the operator's name for the channel, even when a backup input is called the same.
	es = append(es[:0:0], es...)
	es = append(es, e(vdcm.KindProcessingService, "p", "Wickmart", "", nil))
	ed = append(ed[:0:0], ed...)
	ed = append(ed, edge(vdcm.EdgeProcesses, r(vdcm.KindInputService, "main"), r(vdcm.KindProcessingService, "p")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindProcessingService, "p"), r(vdcm.KindOutputService, "out")))
	if got := carry(es, ed); len(got) != 1 || got[0].Name != "Wickmart" {
		t.Errorf("a processing service keeps its name: %+v", got)
	}

	// The backup input has the same name as the main: nothing is leg-only, the output name is a normal candidate.
	es, ed = outputAlternate("Same")
	for i := range es {
		if es[i].NativeID == "main" || es[i].NativeID == "bk" {
			es[i].Name = "Same"
		}
	}
	if got := carry(es, ed)[0].Name; got != "Same" {
		t.Errorf("name %q", got)
	}
}

// tsBackupOutput is the FIESTA case of the lab (2026-11-13): the main input FIESTA has the TS backup 233.30.1.4 that carries
// the programme Jackpot (an input service of the backup TS, which is no member of FIESTA's service), and an output service
// that the device names outName.
func tsBackupOutput(outName string) ([]vdcm.Entity, []vdcm.Edge) {
	es := []vdcm.Entity{
		e(vdcm.KindSource, "SM", "UDP 233.30.1.3:50000", "UDP", nil), e(vdcm.KindInputService, "main", "FIESTA", "", nil),
		e(vdcm.KindSource, "SB", "UDP 233.30.1.4:50000", "UDP", nil), e(vdcm.KindInputService, "bk", "Jackpot", "", nil),
		e(vdcm.KindOutputTS, "O", "UDP 234.99.1.1:50000", "UDP", nil), e(vdcm.KindOutputService, "out", outName, "", nil),
	}
	ed := []vdcm.Edge{
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SM"), r(vdcm.KindInputService, "main")),
		edge(vdcm.EdgeContains, r(vdcm.KindSource, "SB"), r(vdcm.KindInputService, "bk")),
		edge(vdcm.EdgeContains, r(vdcm.KindOutputTS, "O"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeRoutes, r(vdcm.KindInputService, "main"), r(vdcm.KindOutputService, "out")),
		edge(vdcm.EdgeTSBackup, r(vdcm.KindSource, "SM"), r(vdcm.KindSource, "SB")),
	}
	return es, ed
}

// A TS backup is a leg of the service: the programmes on it are its backup's, so the output service that the device
// renames to the programme on the backup does not name the service (it did: "Jackpot" for FIESTA, lab 2026-11-13).
func TestServiceNameDoesNotFollowTheProgrammeOnTheBackupTS(t *testing.T) {
	for _, outName := range []string{"FIESTA", "Jackpot", " jackpot "} {
		es, ed := tsBackupOutput(outName)
		cs := carry(es, ed)
		if len(cs) != 1 || cs[0].Name != "FIESTA" {
			t.Errorf("output %q: %+v", outName, cs)
		}
	}
	// Legacy model: the backup TS is a source of the one service, nothing is a leg, the output name still wins.
	es, ed := tsBackupOutput("Jackpot")
	if got := Build(es, ed); len(got) != 1 || got[0].Name != "Jackpot" {
		t.Errorf("legacy model: %+v", got)
	}
	// An output name that no leg carries is a normal candidate.
	es, ed = tsBackupOutput("Prime Time")
	if got := carry(es, ed)[0].Name; got != "Prime Time" {
		t.Errorf("name %q", got)
	}
}
