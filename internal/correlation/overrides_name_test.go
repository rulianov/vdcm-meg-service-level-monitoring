package correlation

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/service"
)

func nameOf(out Output, id string) string {
	hs := holders(out, id)
	if len(hs) != 1 {
		return ""
	}
	return hs[0].Name
}

// The name of a one-programme override is the name of the service that holds its entities, whichever name the automatic rule gives it.
func TestOverrideNamesTheMergedService(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI") // automatic: two services
	base := g.s.run()
	autoOCI := nameOf(base, g.pOCI.ID)
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.oSoccer[0].ID, g.oOCI[1].ID}, ServiceName: "ESPORT"}}
	out := g.s.run()
	if nameOf(out, g.pSoccer.ID) != "ESPORT" || nameOf(out, g.pOCI.ID) != "ESPORT" || len(holders(out, g.pOCI.ID)) != 1 {
		t.Fatalf("the merged service is named: %v", serviceSummary(out))
	}
	// The service reaches device R (the lab's link from OCI's output): the name is the whole service's, not one device's part.
	if hs := holders(out, g.pOCI.ID); len(hs[0].VDCMs) != 2 {
		t.Errorf("the merged service spans both devices: %v", hs[0].VDCMs)
	}
	r := out.Services.OverrideResults["ov1"]
	if r.Result != service.VerdictApplied || !r.Named || r.Name != "ESPORT" || r.NameNote != "" {
		t.Errorf("result %+v", r)
	}
	if got := OverrideSentence(OverrideTypeOne, []string{"Soccer", "OCI"}, r); !strings.Contains(got, `named "ESPORT"`) || !strings.HasSuffix(got, ".") || strings.Contains(got, "..") {
		t.Errorf("sentence %q", got)
	}
	// The other service of the lab (device R) keeps its name, and the anchors are the automatic ones.
	for _, x := range out.Services.Services {
		if x.Name == "ESPORT" {
			continue
		}
		for _, y := range base.Services.Services {
			if y.Anchor == x.Anchor && y.Name != x.Name {
				t.Errorf("service %s was renamed %q -> %q", x.Anchor, y.Name, x.Name)
			}
		}
	}
	// Clearing the name gives the automatic name back.
	g.s.ovr[0].ServiceName = ""
	cleared := g.s.run()
	if nameOf(cleared, g.pOCI.ID) == "ESPORT" || nameOf(cleared, g.pOCI.ID) == "" {
		t.Errorf("cleared: %v", serviceSummary(cleared))
	}
	if r := cleared.Services.OverrideResults["ov1"]; r.Named || r.Name != "" {
		t.Errorf("cleared result %+v", r)
	}
	_ = autoOCI
}

// The override that the automatic rule agrees with ("nothing to do") still names the service.
func TestOverrideNamesAServiceTheAutomaticRuleAlreadyJoins(t *testing.T) {
	g := newFanoutLab("Soccer", "Soccer")
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}, ServiceName: "ESPORT"}}
	out := g.s.run()
	if r := out.Services.OverrideResults["ov1"]; r.Result != service.VerdictAlready || !r.Named {
		t.Fatalf("result %+v", r)
	}
	if nameOf(out, g.pSoccer.ID) != "ESPORT" {
		t.Errorf("%v", serviceSummary(out))
	}
}

// Two overrides that name one service: the newer wins, the older says so. A newer different-programme override beats a naming one.
func TestOverrideNamesNewerWinsAndContradictionNamesNothing(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{
		{ID: "old", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}, ServiceName: "OLD"},
		{ID: "new", Type: OverrideTypeOne, EntityIDs: []string{g.oSoccer[0].ID, g.oOCI[0].ID}, ServiceName: "NEW"},
	}
	out := g.s.run()
	if nameOf(out, g.pSoccer.ID) != "NEW" {
		t.Fatalf("%v", serviceSummary(out))
	}
	o, n := out.Services.OverrideResults["old"], out.Services.OverrideResults["new"]
	if o.Named || o.NameNote == "" || !strings.Contains(o.NameNote, "override new") || !n.Named {
		t.Errorf("old %+v new %+v", o, n)
	}
	if s := OverrideSentence(OverrideTypeOne, []string{"a", "b"}, o); !strings.Contains(s, `"OLD" is not used`) {
		t.Errorf("sentence %q", s)
	}

	g = newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{
		{ID: "old", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}, ServiceName: "ESPORT"},
		{ID: "new", Type: OverrideTypeDifferent, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}},
	}
	out = g.s.run()
	for _, x := range out.Services.Services {
		if x.Name == "ESPORT" {
			t.Errorf("an overridden override names nothing: %v", serviceSummary(out))
		}
	}
	if r := out.Services.OverrideResults["old"]; r.Result != service.VerdictOverridden || r.Named || !strings.Contains(OverrideSentence(OverrideTypeOne, nil, r), `"ESPORT" is not used`) {
		t.Errorf("%+v", r)
	}
}

// With the programme level switched off the overrides, and their names, are not used.
func TestOverrideNamesOffWithTheProgrammeSplit(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}, ServiceName: "ESPORT"}}
	snap := g.s.snapshot()
	snap.NoProgrammeSplit = true
	out := Run(snap)
	for _, x := range out.Services.Services {
		if x.Name == "ESPORT" {
			t.Errorf("switched off: %v", serviceSummary(out))
		}
	}
}

// A name never changes which services exist or how they are joined, only what one of them is called.
func TestOverrideNameChangesNoMembership(t *testing.T) {
	g := newFanoutLab("Soccer", "OCI")
	g.s.ovr = []Override{{ID: "ov1", Type: OverrideTypeOne, EntityIDs: []string{g.pSoccer.ID, g.pOCI.ID}}}
	plain := g.s.run()
	g.s.ovr[0].ServiceName = "ESPORT"
	withName := g.s.run()
	if len(plain.Services.Services) != len(withName.Services.Services) || len(plain.Links) != len(withName.Links) {
		t.Fatalf("%v vs %v", serviceSummary(plain), serviceSummary(withName))
	}
	for i := range plain.Services.Services {
		a, b := plain.Services.Services[i], withName.Services.Services[i]
		if a.Anchor != b.Anchor || len(a.Members) != len(b.Members) || a.ChannelID != b.ChannelID || strings.Join(a.Functions, ",") != strings.Join(b.Functions, ",") {
			t.Errorf("%s: %+v vs %+v", a.Anchor, a, b)
		}
	}
}
