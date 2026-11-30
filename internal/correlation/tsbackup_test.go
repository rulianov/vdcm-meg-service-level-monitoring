package correlation

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// backupSourceScenario is the lab shape of the Pylon channels. Two encoders send one multicast group, told apart
// by the sender address; the gateway names the main encoder on input A and the backup encoder on input B, a TS
// backup of A. A loop-through service holds the input service of A, a service that routes to an HTTP output holds
// the input service of B (the device may route from either), so no single input service reaches both. backupName
// is the programme the backup encoder sends.
func backupSourceScenario(backupName string) (*scenario, map[string]string) {
	s := newScenario().device("e1", "10.0.0.1").device("e2", "10.0.0.2").device("gw", "10.0.0.9")
	ids := map[string]string{}
	enc := func(dev, sender, name string) {
		c := s.chain(dev, name, 1, []Key{plainKey("udp", DirIn, "udp:239.9.9.9:1")}, []Key{udpOut("234.1.3.1", 50000, sender)})
		ids[dev+"-out"] = c.ots.ID
	}
	enc("e1", "10.0.0.1", "Sport")
	enc("e2", "10.0.0.2", backupName)
	// Gateway: sources A and B, TS backup A -> B.
	a := s.add("gw", vdcm.KindSource, "A", map[string]any{"targetIp": "234.1.3.1"}, udpIn("234.1.3.1", 50000, "10.0.0.1"))
	b := s.add("gw", vdcm.KindSource, "B", map[string]any{"targetIp": "234.1.3.1", "backupOf": a.NativeID}, udpIn("234.1.3.1", 50000, "10.0.0.2"))
	s.edge(a.ID, b.ID, vdcm.EdgeTSBackup)
	inA := s.add("gw", vdcm.KindInputService, "Sport", map[string]any{"serviceId": float64(1), "serviceSystemName": "Sport", "sourceId": a.NativeID})
	inB := s.add("gw", vdcm.KindInputService, backupName, map[string]any{"serviceId": float64(1), "serviceSystemName": backupName, "sourceId": b.NativeID})
	s.edge(a.ID, inA.ID, vdcm.EdgeContains)
	s.edge(b.ID, inB.ID, vdcm.EdgeContains)
	lt := s.add("gw", vdcm.KindOutputLTTS, "SRT :26002", nil)
	s.edge(a.ID, lt.ID, vdcm.EdgeTSRoutes)
	ots := s.add("gw", vdcm.KindOutputTS, "HTTP :0", nil)
	osvc := s.add("gw", vdcm.KindOutputService, "Sport", map[string]any{"sid": float64(1)})
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	s.edge(inB.ID, osvc.ID, vdcm.EdgeRoutes)
	ids["A"], ids["B"], ids["inA"], ids["inB"] = a.ID, b.ID, inA.ID, inB.ID
	return s, ids
}

func devicesOf(x XService) string { return strings.Join(x.VDCMs, ",") }

// The main and the backup encoder, the loop-through service and the HTTP service of the gateway are ONE service,
// whichever input service the gateway routes from.
func TestBackupSourceJoinsTheServiceOfTheMainSender(t *testing.T) {
	s, ids := backupSourceScenario("Sport")
	out := s.run()
	lm := linkMap(out)
	for _, c := range [][2]string{{"e1-out", "A"}, {"e2-out", "B"}} {
		l, ok := lm[ids[c[0]]+" -> "+ids[c[1]]]
		if !ok || l.Status != StatusAuto || l.Explanation.Resolution != "single" || l.Explanation.Sender == nil || l.Explanation.Sender.State != "output" {
			t.Fatalf("link %v: %+v (sender decides, one candidate each)", c, l)
		}
	}
	if n := len(out.Services.Services); n != 1 {
		t.Fatalf("services = %d (%v), want one", n, serviceSummary(out))
	}
	x := out.Services.Services[0]
	if devicesOf(x) != "e1,e2,gw" || x.Stages != 2 || len(x.Segments) != 4 {
		t.Errorf("service on %s, %d stages, segments %v", devicesOf(x), x.Stages, x.Segments)
	}
	if x.Receivers != 0 {
		t.Errorf("receivers = %d, the backup input is no receive-only branch", x.Receivers)
	}
	if len(out.Services.Warnings) != 0 {
		t.Errorf("warnings %v", out.Services.Warnings)
	}
}

// A backup TS that carries ANOTHER programme (same SID, different name) is not a backup source of the service: the
// single-service shortcut must not pair them. The branch stays receive-only, as before.
func TestBackupCarryingAnotherProgrammeDoesNotMerge(t *testing.T) {
	s, ids := backupSourceScenario("Jackpot")
	out := s.run()
	var names []string
	for _, x := range out.Services.Services {
		names = append(names, fmt.Sprintf("%s:%s", x.Name, devicesOf(x)))
	}
	sort.Strings(names)
	for _, x := range out.Services.Services {
		if strings.Contains(devicesOf(x), "e1") && strings.Contains(devicesOf(x), "e2") {
			t.Fatalf("the other programme of e2 joined the service of e1: %v", names)
		}
	}
	if len(out.Services.Services) < 2 {
		t.Errorf("services %v, the two programmes stay separate", names)
	}
	_ = ids
}

// Without a ts_backup edge nothing changes: the second link only reaches the segment of its own input service.
func TestNoTSBackupNoGroup(t *testing.T) {
	s, _ := backupSourceScenario("Sport")
	var edges []Edge
	for _, e := range s.edges {
		if e.Kind != vdcm.EdgeTSBackup {
			edges = append(edges, e)
		}
	}
	s.edges = edges
	out := s.run()
	if n := len(out.Services.Services); n < 2 {
		t.Errorf("services = %d, without a TS backup the encoder of input B stays a service of its own", n)
	}
}

// A backup input fed by an unresolved (ambiguous) sender joins nothing.
func TestBackupSourceNeedsAResolvedLink(t *testing.T) {
	s, ids := backupSourceScenario("Sport")
	s.byID(ids["B"]).Keys = []Key{udpIn("234.1.3.1", 50000, "")} // no sender: both encoders could feed it
	s.byID(ids["A"]).Keys = []Key{udpIn("234.1.3.1", 50000, "")}
	out := s.run()
	for _, l := range out.Links {
		if l.To == ids["B"] && l.Status != StatusAmbiguous {
			t.Fatalf("link into B = %s, want ambiguous without a sender", l.Status)
		}
	}
	for _, x := range out.Services.Services {
		if strings.Contains(devicesOf(x), "e1") && strings.Contains(devicesOf(x), "e2") {
			t.Errorf("an ambiguous link joined both encoders: %v", serviceSummary(out))
		}
	}
}

// Explain says which key matched, why the other encoder was dropped, and that the backup TS pairs the programme.
func TestExplainBackupInput(t *testing.T) {
	s, ids := backupSourceScenario("Sport")
	ex, ok := Explain(s.snapshot(), ids["B"])
	if !ok {
		t.Fatal("no explanation for a source")
	}
	if ex.Class != ClassResolved || ex.Trace.Resolution != "single" {
		t.Errorf("class %s resolution %s", ex.Class, ex.Trace.Resolution)
	}
	fate := map[string]string{}
	for _, c := range ex.Trace.Candidates {
		fate[c.Output] = c.Fate
	}
	if fate[ids["e2-out"]] != "kept" || fate[ids["e1-out"]] != "sender_other" {
		t.Errorf("fates %v: the sender must keep e2 and drop e1", fate)
	}
	if ex.TSBackup == nil || ex.TSBackup.Role != "backup" || ex.TSBackup.Main != ids["A"] {
		t.Errorf("tsBackup %+v", ex.TSBackup)
	}
	if len(ex.Links) != 1 || ex.Links[0].Result != "joined" || ex.Links[0].Method != "backup_group" {
		t.Errorf("service step %+v", ex.Links)
	}
	if len(ex.Trace.Named) != 1 || ex.Trace.Named[0] != "10.0.0.2" {
		t.Errorf("named %v", ex.Trace.Named)
	}
}

func TestExplainNamesWhyAnotherProgrammeIsNotJoined(t *testing.T) {
	s, ids := backupSourceScenario("Jackpot")
	ex, _ := Explain(s.snapshot(), ids["B"])
	if len(ex.Links) != 1 {
		t.Fatalf("links %+v", ex.Links)
	}
	// Direct pairing (single service on each side) still joins the HTTP segment; the other segment, of the main input
	// service, is not reached through the group because the programmes differ.
	if ex.Links[0].Method == "backup_group" {
		t.Errorf("a backup TS that carries another programme was paired by the group")
	}
	exA, _ := Explain(s.snapshot(), ids["A"])
	if exA.Class != ClassResolved && exA.Class != ClassUnresolved {
		t.Errorf("class of A %s", exA.Class)
	}
}

// The FIESTA/Jackpot shape: the backup input of the device carries another programme, which is the backup service of
// the programme of the main input. The reason says so plainly; for the main input it only names the programmes.
func TestNotJoinedReasonNamesTheBackupService(t *testing.T) {
	ents := []Entity{
		{ID: "a", VDCMID: "d", Kind: vdcm.KindSource}, {ID: "b", VDCMID: "d", Kind: vdcm.KindSource},
		{ID: "ia", VDCMID: "d", Kind: vdcm.KindInputService, Name: "FIESTA"}, {ID: "ib", VDCMID: "d", Kind: vdcm.KindInputService, Name: "Jackpot"},
	}
	byID := map[string]*Entity{}
	for i := range ents {
		byID[ents[i].ID] = &ents[i]
	}
	children := map[string][]string{"a": {"ia"}, "b": {"ib"}}
	tsb := newTSGroups(ents, []Edge{{From: "a", To: "b", Kind: vdcm.EdgeTSBackup}})
	outs := []svcRef{{names: []string{"Jackpot"}}}
	ins := []svcRef{{names: []string{"Jackpot"}}}

	got := notJoinedReason(outs, ins, children, byID["b"], byID, tsb)
	for _, want := range []string{
		"this is a different programme: the sender carries Jackpot, which is the backup service of FIESTA",
		"TS-backup group whose input services (FIESTA, Jackpot)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("backup input: %q lacks %q", got, want)
		}
	}
	got = notJoinedReason(outs, ins, children, byID["a"], byID, tsb)
	if !strings.Contains(got, "this is a different programme: the sender carries Jackpot;") || strings.Contains(got, "backup service of") {
		t.Errorf("main input: %q", got)
	}
}

func TestExplainOriginAndNotASource(t *testing.T) {
	s, ids := backupSourceScenario("Sport")
	ex, ok := Explain(s.snapshot(), s.byID(s.ents[0].ID).ID) // the source of encoder e1
	if !ok || ex.Class != ClassOrigin || ex.Trace.Resolution != "none" {
		t.Errorf("origin: %+v ok=%v", ex.Class, ok)
	}
	if _, ok := Explain(s.snapshot(), ids["e1-out"]); ok {
		t.Errorf("an output is not an input")
	}
}

func TestClassifyCountsEveryInputOnce(t *testing.T) {
	s, _ := backupSourceScenario("Sport")
	snap := s.snapshot()
	classes := Classify(snap, Run(snap))
	sources := 0
	for _, e := range snap.Entities {
		if e.Kind == vdcm.KindSource {
			sources++
		}
	}
	if len(classes) != sources {
		t.Errorf("classified %d of %d sources", len(classes), sources)
	}
	c := ClassCounts(classes)
	if c[ClassResolved] != 2 || c[ClassOrigin] != 2 {
		t.Errorf("counts %v, want two resolved gateway inputs and two origins", c)
	}
}
