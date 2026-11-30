package correlation

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// The lab's Source device (one input service, two processing services "Soccer" and "OCI", each delivering two output services) on device S, and
// a second device R whose input listens to one of OCI's outputs. oNames are the names of the two programmes' output services.
type fanoutLab struct {
	s                 *scenario
	pSoccer, pOCI     *Entity
	oSoccer, oOCI     []*Entity
	srcOCI, srcSoccer *Entity // the inputs of R
	isvc              *Entity
}

func newFanoutLab(socName, ociName string) *fanoutLab {
	s := newScenario().device("S", "10.0.0.1").device("R", "10.0.0.2")
	g := &fanoutLab{s: s}
	src := s.add("S", vdcm.KindSource, "SPRT.trp", nil)
	g.isvc = s.add("S", vdcm.KindInputService, "Soccer", map[string]any{"serviceId": float64(1), "sourceId": src.NativeID})
	g.pSoccer = s.add("S", vdcm.KindProcessingService, "Soccer", nil)
	g.pOCI = s.add("S", vdcm.KindProcessingService, "OCI", nil)
	s.edge(src.ID, g.isvc.ID, vdcm.EdgeContains)
	s.edge(g.isvc.ID, g.pSoccer.ID, vdcm.EdgeProcesses)
	s.edge(g.isvc.ID, g.pOCI.ID, vdcm.EdgeProcesses)
	mk := func(p *Entity, name string, outs *[]*Entity, group string, port int) {
		for i := 0; i < 2; i++ {
			ts := s.add("S", vdcm.KindOutputTS, "out", nil, udpOut(group, port+i, "10.0.0.1"))
			os := s.add("S", vdcm.KindOutputService, name, map[string]any{"sid": float64(1)})
			s.edge(p.ID, os.ID, vdcm.EdgeRoutes)
			s.edge(ts.ID, os.ID, vdcm.EdgeContains)
			*outs = append(*outs, os)
		}
	}
	mk(g.pSoccer, socName, &g.oSoccer, "233.1.1.1", 5000)
	mk(g.pOCI, ociName, &g.oOCI, "233.2.2.2", 6000)
	// R takes OCI's first output.
	rsrc := s.add("R", vdcm.KindSource, "from OCI", nil, udpIn("233.2.2.2", 6000, ""))
	ris := s.add("R", vdcm.KindInputService, ociName, map[string]any{"serviceId": float64(1), "sourceId": rsrc.NativeID})
	ro := s.add("R", vdcm.KindOutputService, ociName, map[string]any{"sid": float64(1)})
	rts := s.add("R", vdcm.KindOutputTS, "out", nil, udpOut("233.9.9.9", 7000, "10.0.0.2"))
	s.edge(rsrc.ID, ris.ID, vdcm.EdgeContains)
	s.edge(ris.ID, ro.ID, vdcm.EdgeRoutes)
	s.edge(rts.ID, ro.ID, vdcm.EdgeContains)
	g.srcOCI = rsrc
	return g
}

func holders(out Output, id string) []XService {
	var r []XService
	for _, x := range out.Services.Services {
		if _, ok := x.Members[id]; ok {
			r = append(r, x)
		}
	}
	return r
}

func TestOverrideDifferentProgrammeThroughTheEngine(t *testing.T) {
	g := newFanoutLab("Soccer", "Soccer") // the same output name: the automatic rule keeps it one service
	base := g.s.run()
	if n := len(holders(base, g.pSoccer.ID)); n != 1 || len(holders(base, g.pOCI.ID)) != 1 || holders(base, g.pSoccer.ID)[0].Anchor != holders(base, g.pOCI.ID)[0].Anchor {
		t.Fatalf("setup: one service holds both: %v", serviceSummary(base))
	}
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeDifferent, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}}}
	out := g.s.run()
	hs, ho := holders(out, g.pSoccer.ID), holders(out, g.pOCI.ID)
	if len(hs) != 1 || len(ho) != 1 || hs[0].Anchor == ho[0].Anchor {
		t.Fatalf("separate services: %v", serviceSummary(out))
	}
	// The input service and its source are in both.
	if len(holders(out, g.isvc.ID)) != 2 {
		t.Errorf("the shared input service is a member of both programmes")
	}
	r, ok := out.Services.OverrideResults["ov1"]
	if !ok || r.Result != service.VerdictApplied || r.VDCMID != "S" {
		t.Fatalf("result %+v", r)
	}
	// The link into R still joins the service that carries OCI's programme only.
	if len(out.Links) != 1 {
		t.Errorf("the link from OCI's output into R survives the split: %v", linkNames(out))
	}
	// The old rules of the engine are untouched: removing the override restores the automatic result byte for byte.
	g.s.ovr = nil
	again := g.s.run()
	if strings.Join(serviceSummary(again), "|") != strings.Join(serviceSummary(base), "|") {
		t.Errorf("removing the override restores the automatic result: %v vs %v", serviceSummary(again), serviceSummary(base))
	}
	if len(again.Services.OverrideResults) != 0 {
		t.Errorf("no results without overrides: %+v", again.Services.OverrideResults)
	}
}

func TestOverrideOneProgrammeThroughTheEngine(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI") // automatic: two services
	base := g.s.run()
	if holders(base, g.pSoccer.ID)[0].Anchor == holders(base, g.pOCI.ID)[0].Anchor {
		t.Fatalf("setup: the automatic rule splits: %v", serviceSummary(base))
	}
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.oSoccer[0].ID, g.oOCI[1].ID}}}
	out := g.s.run()
	if hs, ho := holders(out, g.pSoccer.ID), holders(out, g.pOCI.ID); len(hs) != 1 || len(ho) != 1 || hs[0].Anchor != ho[0].Anchor {
		t.Fatalf("one service: %v", serviceSummary(out))
	}
	// The operator override is in Explain, in a sentence and as a note, for an input of a service it concerns.
	ex, ok := Explain(g.s.snapshot(), g.srcOCI.ID)
	if !ok || len(ex.Overrides) != 1 {
		t.Fatalf("explain: %v %+v", ok, ex.Overrides)
	}
	n := ex.Overrides[0]
	if n.Result != service.VerdictApplied || !strings.Contains(n.Sentence, "operator override") || !strings.Contains(strings.Join(ex.Summary, " "), "operator override") {
		t.Errorf("note %+v summary %v", n, ex.Summary)
	}
}

// A contradiction: the newer override wins, Explain says which.
func TestOverrideConflictIsShownInExplain(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{
		{ID: "old", Type: OverrideTypeDifferent, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}},
		{ID: "new", Type: OverrideTypeOne, EntityIDs: []string{g.pOCI.ID, g.pSoccer.ID}},
	}
	out := g.s.run()
	if r := out.Services.OverrideResults["old"]; r.Result != service.VerdictOverridden || r.By != "new" {
		t.Fatalf("old: %+v", r)
	}
	if r := out.Services.OverrideResults["new"]; r.Result != service.VerdictApplied {
		t.Fatalf("new: %+v", r)
	}
	ex, _ := Explain(g.s.snapshot(), g.srcOCI.ID)
	var sentences []string
	for _, n := range ex.Overrides {
		sentences = append(sentences, n.Sentence)
	}
	all := strings.Join(sentences, "\n")
	if !strings.Contains(all, "override new") || !strings.Contains(all, "not applied") {
		t.Errorf("explain does not say who wins:\n%s", all)
	}
}

// With the programme level switched off, the overrides are not applied.
func TestOverridesOffWithTheProgrammeSplit(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}}}
	snap := g.s.snapshot()
	snap.NoProgrammeSplit = true
	out := Run(snap)
	if len(out.Services.OverrideResults) != 0 {
		t.Errorf("no results: %+v", out.Services.OverrideResults)
	}
	snap.Overrides = nil
	if got, want := strings.Join(serviceSummary(out), "|"), strings.Join(serviceSummary(Run(snap)), "|"); got != want {
		t.Errorf("switched off, the override changes nothing: %s vs %s", got, want)
	}
}

// Overrides of the older kinds are untouched by this code.
func TestOlderOverrideKindsStillWork(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{{ID: "x", Type: "same_service", EntityIDs: []string{g.oSoccer[0].ID, g.oOCI[0].ID}}}
	out := g.s.run()
	if hs, ho := holders(out, g.pSoccer.ID), holders(out, g.pOCI.ID); len(hs) != 1 || len(ho) != 1 || hs[0].Anchor != ho[0].Anchor {
		t.Fatalf("same_service joins the two programme segments: %v", serviceSummary(out))
	}
	if len(out.Services.OverrideResults) != 0 {
		t.Errorf("same_service has no programme verdict")
	}
}
