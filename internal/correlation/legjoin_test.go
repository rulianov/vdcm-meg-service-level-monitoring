package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// goldPlazaScenario is the lab's The Gold Plaza on a receiving device xc (docs/REDUNDANCY_DESIGN.md section 1): an SRT
// like main source A with a TS backup B that carries another programme (Nova), a processing service with the backup
// input service Jackpot, an output service whose alternate feeder is Soccer, and Soccer's own pass-through service.
// The device src sends all four programmes, every one with SID 1, on its own output TS. altName is the name of the
// programme the Jackpot input service carries and its sender sends.
type gpIDs struct {
	srcA, srcB, srcJ, srcS                   *Entity
	isA, isB, isJ, isS, proc, oGP, oSoc, ots *Entity
}

func goldPlazaScenario(jackpotName string) (*scenario, gpIDs) {
	s := newScenario().device("src", "10.0.0.1").device("xc", "10.0.1.1")
	var g gpIDs
	send := func(name string, grp string) {
		s.chain("src", name, 1, nil, []Key{udpOut(grp, 50000, "10.0.0.1")})
	}
	send("The Gold Plaza", "233.1.1.1")
	send(jackpotName, "233.1.1.2")
	send("Soccer", "233.1.1.3")
	send("Nova Tournament", "233.1.1.4")

	src := func(name, grp string, attrs map[string]any) *Entity {
		return s.add("xc", vdcm.KindSource, name, attrs, udpIn(grp, 50000, "10.0.0.1"))
	}
	is := func(name string, srcE *Entity) *Entity {
		e := s.add("xc", vdcm.KindInputService, name, map[string]any{"serviceId": float64(1), "serviceSystemName": name, "sourceId": srcE.NativeID})
		s.edge(srcE.ID, e.ID, vdcm.EdgeContains)
		return e
	}
	g.srcA = src("A", "233.1.1.1", nil)
	g.srcB = src("B", "233.1.1.4", map[string]any{"backupOf": g.srcA.NativeID})
	s.edge(g.srcA.ID, g.srcB.ID, vdcm.EdgeTSBackup)
	g.srcJ = src("J", "233.1.1.2", nil)
	g.srcS = src("S", "233.1.1.3", nil)
	g.isA = is("The Gold Plaza", g.srcA)
	g.isJ = is(jackpotName, g.srcJ)
	g.isS = is("Soccer", g.srcS)
	g.proc = s.add("xc", vdcm.KindProcessingService, "The Gold Plaza", nil)
	g.oGP = s.add("xc", vdcm.KindOutputService, "The Gold Plaza", map[string]any{"sid": float64(1)})
	gpTS := s.add("xc", vdcm.KindOutputTS, "SRT :26007", nil)
	g.oSoc = s.add("xc", vdcm.KindOutputService, "Soccer", map[string]any{"sid": float64(2)})
	socTS := s.add("xc", vdcm.KindOutputTS, "UDP :1", nil)
	s.edge(g.isA.ID, g.proc.ID, vdcm.EdgeProcesses)
	s.edge(g.proc.ID, g.oGP.ID, vdcm.EdgeRoutes)
	s.edge(gpTS.ID, g.oGP.ID, vdcm.EdgeContains)
	s.edge(g.isJ.ID, g.proc.ID, vdcm.EdgeBackup)   // the backup service of the processing service
	s.edge(g.isS.ID, g.oGP.ID, vdcm.EdgeAlternate) // the alternate feeder of the output service
	s.edge(g.isS.ID, g.oSoc.ID, vdcm.EdgeRoutes)   // Soccer's own pass-through
	s.edge(socTS.ID, g.oSoc.ID, vdcm.EdgeContains)
	return s, g
}

func (s *scenario) groupsSnapshot() Snapshot {
	snap := s.snapshot()
	snap.Model = anchorModelGroups
	return snap
}

func serviceHolding(t *testing.T, out Output, id string, roleWanted ...string) []XService {
	t.Helper()
	var xs []XService
	for _, x := range out.Services.Services {
		if r, ok := x.Members[id]; ok && (len(roleWanted) == 0 || r == roleWanted[0]) {
			xs = append(xs, x)
		}
	}
	return xs
}

func hasEntityNamed(s *scenario, x XService, kind vdcm.Kind, name, dev string) bool {
	for id := range x.Members {
		e := s.byID(id)
		if e != nil && e.Kind == kind && e.Name == name && e.VDCMID == dev {
			return true
		}
	}
	return false
}

// The reported bug (D1): Jackpot and Soccer, the alternates of The Gold Plaza, are other programmes; their upstream
// segments must not become part of The Gold Plaza, although SID 1 is everywhere. Legacy joins them all.
func TestJackpotAndSoccerUpstreamDoNotJoinTheGoldPlaza(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")

	legacy := s.run()
	var widest int
	for _, x := range legacy.Services.Services {
		if len(x.Segments) > widest {
			widest = len(x.Segments)
		}
	}
	if widest < 4 {
		t.Fatalf("the legacy model no longer shows the over-broad service (widest %d segments): %v", widest, serviceSummary(legacy))
	}

	out := Run(s.groupsSnapshot())
	gp := serviceHolding(t, out, g.oGP.ID)
	if len(gp) != 1 {
		t.Fatalf("The Gold Plaza in %d services: %v", len(gp), serviceSummary(out))
	}
	x := gp[0]
	if x.Name != "The Gold Plaza" || len(x.Segments) != 2 || !reflect.DeepEqual(x.VDCMs, []string{"src", "xc"}) {
		t.Errorf("The Gold Plaza: %q segments %v devices %v", x.Name, x.Segments, x.VDCMs)
	}
	for _, name := range []string{"Jackpot", "Soccer", "Nova Tournament"} {
		if hasEntityNamed(s, x, vdcm.KindOutputService, name, "src") || hasEntityNamed(s, x, vdcm.KindInputService, name, "src") {
			t.Errorf("the upstream segment of %s joined The Gold Plaza", name)
		}
	}
	if !hasEntityNamed(s, x, vdcm.KindOutputService, "The Gold Plaza", "src") {
		t.Errorf("the main upstream is not in The Gold Plaza")
	}
	// The legs are legs, not carry members.
	for _, e := range []*Entity{g.srcB, g.srcJ, g.srcS, g.isJ, g.isS} {
		if r := x.Members[e.ID]; r != service.RoleLeg {
			t.Errorf("%s %s has role %q in The Gold Plaza, want leg", e.Kind, e.Name, r)
		}
	}
	// Jackpot and Nova are services of their own, with the standby input as a receiver; Soccer is its own service
	// with its pass-through chain and its input as a normal member.
	for name, ins := range map[string]*Entity{"Jackpot": g.srcJ, "Nova Tournament": g.srcB} {
		var own []XService
		for _, y := range out.Services.Services {
			if y.Name == name {
				own = append(own, y)
			}
		}
		if len(own) != 1 || own[0].Members[ins.ID] != service.RoleReceiver || len(own[0].VDCMs) != 1 {
			t.Errorf("%s: %d services, role of its standby input %q", name, len(own), func() string {
				if len(own) == 1 {
					return own[0].Members[ins.ID]
				}
				return ""
			}())
		}
	}
	soc := serviceHolding(t, out, g.oSoc.ID)
	if len(soc) != 1 || soc[0].Name != "Soccer" || soc[0].Members[g.srcS.ID] != service.RoleSource || len(soc[0].VDCMs) != 2 || len(serviceHolding(t, out, g.oGP.ID, "")) != 0 {
		t.Errorf("Soccer: %v", soc)
	}
	if n := len(out.Services.Services); n != 4 {
		t.Errorf("%d services, want 4 (The Gold Plaza, Jackpot, Soccer, Nova): %v", n, serviceSummary(out))
	}
	// Both standby programmes were judged: the programme is another one.
	got := map[string]string{}
	for _, v := range out.Services.Programmes {
		got[strings.Join(v.Legs, ",")] = v.Programme
	}
	for _, e := range []*Entity{g.srcJ, g.srcS, g.srcB} {
		found := false
		for k, p := range got {
			if strings.Contains(k, e.ID) {
				found = true
				if p != "other" {
					t.Errorf("programme of %s = %s, want other", e.Name, p)
				}
			}
		}
		if !found {
			t.Errorf("no programme verdict for %s: %v", e.Name, got)
		}
	}
}

// An alternate that carries the SAME programme (same name) is a parallel upstream: it joins the owner's service, there is
// no other service and no relation.
func TestAlternateOfTheSameProgrammeJoinsTheOwner(t *testing.T) {
	s, g := goldPlazaScenario("The Gold Plaza")
	out := Run(s.groupsSnapshot())
	gp := serviceHolding(t, out, g.oGP.ID)
	if len(gp) != 1 {
		t.Fatalf("%v", serviceSummary(out))
	}
	// Two senders of the programme (the main's and the alternate's) in one service, in parallel.
	n := 0
	for id, r := range gp[0].Members {
		if e := s.byID(id); e.VDCMID == "src" && e.Kind == vdcm.KindOutputService && e.Name == "The Gold Plaza" && r == service.RoleOutput {
			n++
		}
	}
	if n != 2 {
		t.Errorf("senders of the programme in The Gold Plaza: %d, want 2 (%v)", n, serviceSummary(out))
	}
	var verdict string
	for _, v := range out.Services.Programmes {
		if contains(v.Legs, g.srcJ.ID) {
			verdict = v.Programme
		}
	}
	if verdict != "same" {
		t.Errorf("verdict %q, want same", verdict)
	}
	for _, y := range out.Services.Services {
		if y.Members[g.srcJ.ID] == service.RoleReceiver {
			t.Errorf("the alternate's input is a receiver of %s although it joined", y.Name)
		}
	}
}

// The sticky rule: the device renames the outgoing programme after a switch; an upstream output service that is already
// a member of the stored service of the owner stays the same programme while the SID is equal. Without the stored
// membership, or with another SID, it is another programme. SID 1 alone never joins.
func TestSameProgrammeIsSticky(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")
	var jeoOut *Entity // the output service of the sender of Jackpot
	for i := range s.ents {
		if e := &s.ents[i]; e.VDCMID == "src" && e.Kind == vdcm.KindOutputService && e.Name == "Jackpot" {
			jeoOut = e
		}
	}
	// The sender renames its output service to a name that is neither the owner's nor one that only a leg carries
	// (the leg input service on the xCoder stays "Jackpot": that programme is the backup's, see legjoin.go legOnly).
	jeoOut.Name = "Breaking News"
	snap := s.groupsSnapshot()
	joined := func(snap Snapshot) bool {
		out := Run(snap)
		return len(serviceHolding(t, out, jeoOut.ID, "")) == 0 && func() bool {
			for _, x := range serviceHolding(t, out, g.oGP.ID) {
				if _, ok := x.Members[jeoOut.ID]; ok {
					return true
				}
			}
			return false
		}()
	}
	if joined(snap) {
		t.Fatalf("Jackpot joined The Gold Plaza on the SID alone")
	}
	// The stored service of The Gold Plaza already holds the upstream output service of Jackpot (it joined while the
	// programme carried the name of The Gold Plaza, then the name moved on).
	first := Run(s.groupsSnapshot())
	var stored []ExistingService
	for _, x := range first.Services.Services {
		if _, ok := x.Members[g.oGP.ID]; ok {
			m := map[string]string{}
			for k, v := range x.Members {
				m[k] = v
			}
			m[jeoOut.ID] = service.RoleOutput
			stored = append(stored, ExistingService{ID: "stored-gp", Anchor: x.Anchor, Name: x.Name, Members: m})
		}
	}
	snap.Services = stored
	if !joined(snap) {
		t.Errorf("an upstream service already in the stored service did not stay the same programme")
	}
	// Another SID breaks the stickiness.
	s.byID(jeoOut.ID).Attrs["sid"] = float64(7)
	for i := range snap.Entities {
		if snap.Entities[i].ID == jeoOut.ID {
			snap.Entities[i].Attrs = map[string]any{"sid": float64(7)}
		}
	}
	if joined(snap) {
		t.Errorf("a different SID stayed the same programme")
	}
}

// Overrides keep working in the groups model: never_merge keeps a same-programme join apart, same_service joins what
// the operator says even across other programmes, also through a leg.
func TestOverridesInTheGroupsModel(t *testing.T) {
	s, g := goldPlazaScenario("The Gold Plaza") // the alternate joins by programme
	var altOut *Entity
	for i := range s.ents {
		if e := &s.ents[i]; e.VDCMID == "src" && e.Kind == vdcm.KindOutputService && e.Name == "The Gold Plaza" && e.NativeID != "" {
			altOut = e
		}
	}
	_ = altOut
	var senders []*Entity
	for i := range s.ents {
		if e := &s.ents[i]; e.VDCMID == "src" && e.Kind == vdcm.KindOutputService && e.Name == "The Gold Plaza" {
			senders = append(senders, e)
		}
	}
	if len(senders) != 2 {
		t.Fatalf("senders %d", len(senders))
	}
	snap := s.groupsSnapshot()
	snap.Overrides = []Override{{ID: "nm", Type: "never_merge", EntityIDs: []string{senders[0].ID, senders[1].ID}}}
	out := Run(snap)
	for _, x := range out.Services.Services {
		if _, a := x.Members[senders[0].ID]; a {
			if _, b := x.Members[senders[1].ID]; b {
				t.Errorf("never_merge did not keep the two senders apart: %v", serviceSummary(out))
			}
		}
	}

	// same_service on a leg input and an unrelated service: the leg stands for the service it is a leg of.
	s2, g2 := goldPlazaScenario("Jackpot")
	var jeoOut *Entity
	for i := range s2.ents {
		if e := &s2.ents[i]; e.VDCMID == "src" && e.Kind == vdcm.KindOutputService && e.Name == "Jackpot" {
			jeoOut = e
		}
	}
	snap2 := s2.groupsSnapshot()
	snap2.Overrides = []Override{{ID: "ss", Type: "same_service", EntityIDs: []string{g2.isJ.ID, jeoOut.ID}}}
	out2 := Run(snap2)
	gp := serviceHolding(t, out2, g2.oGP.ID)
	if len(gp) != 1 {
		t.Fatalf("%v", serviceSummary(out2))
	}
	if _, ok := gp[0].Members[jeoOut.ID]; !ok {
		t.Errorf("same_service on a leg input did not join the sender of Jackpot to the service the leg belongs to: %v", serviceSummary(out2))
	}
	_ = g
}

// The model flag is a no-op for everything that is not groups: shadow and legacy and "" give one result, the groups model
// differs only on a scenario with legs.
func TestOnlyGroupsChangesTheResult(t *testing.T) {
	s, _ := goldPlazaScenario("Jackpot")
	sum := func(model string) string {
		snap := s.snapshot()
		snap.Model = model
		o := Run(snap)
		var b []string
		for _, x := range o.Services.Services {
			b = append(b, fmt.Sprintf("%s|%s|%v|%d", x.Anchor, x.Name, x.Segments, len(x.Members)))
		}
		sort.Strings(b)
		return strings.Join(b, "\n")
	}
	if sum("") != sum("legacy") || sum("") != sum("shadow") || sum("") != sum("nonsense") {
		t.Errorf("a model other than groups changed the result")
	}
	if sum("") == sum(anchorModelGroups) {
		t.Errorf("groups did not change the result")
	}
}

// Reconcile matches a stored service by the legacy anchor when the groups model gives it another: the identity of the
// service survives the flip (WP8 reads XService.LegacyAnchor).
func TestLegacyAnchorKeepsTheStoredIdentity(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")
	legacy := s.run()
	var old XService
	for _, x := range legacy.Services.Services {
		if _, ok := x.Members[g.oGP.ID]; ok {
			old = x
		}
	}
	if old.Anchor == "" || old.LegacyAnchor != old.Anchor {
		t.Fatalf("legacy anchor %q / %q", old.Anchor, old.LegacyAnchor)
	}
	have := []ExistingService{{ID: "gp-1", Anchor: old.Anchor, Name: old.Name, NameSource: "derived", Members: old.Members}}
	snap := s.groupsSnapshot()
	snap.Services = have
	out := Run(snap)
	var kept *Update
	for i := range out.Plan.Keep {
		if _, ok := out.Plan.Keep[i].Want.Members[g.oGP.ID]; ok {
			kept = &out.Plan.Keep[i]
		}
	}
	if kept == nil || kept.Existing.ID != "gp-1" {
		t.Fatalf("The Gold Plaza did not keep the stored identity: %+v", out.Plan)
	}
	// The wide legacy service is split: the other programmes are created, nobody is retired without a forward.
	for _, r := range out.Plan.Retire {
		t.Errorf("retired %+v", r)
	}
	if len(out.Plan.Create) != 3 {
		t.Errorf("created %d services, want Jackpot, Soccer and Nova", len(out.Plan.Create))
	}
}

// Explain, groups model: a standby leg whose sender carries another programme says so.
func TestExplainNamesTheLegOwner(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")
	snap := s.groupsSnapshot()
	ex, ok := Explain(snap, g.srcJ.ID)
	if !ok || len(ex.Links) != 1 {
		t.Fatalf("explain: %+v ok=%v", ex, ok)
	}
	l := ex.Links[0]
	if l.Result != "receiver" && l.Result != "not_joined" {
		t.Errorf("result %q", l.Result)
	}
	if l.Result == "not_joined" && !strings.Contains(l.Reason, "standby leg of The Gold Plaza") {
		t.Errorf("reason %q", l.Reason)
	}
	if ex.Class != ClassUnresolved {
		t.Errorf("class %s, want the legacy 'backup that carries another programme' class", ex.Class)
	}
	// The same-programme alternate is joined.
	s2, g2 := goldPlazaScenario("The Gold Plaza")
	ex2, _ := Explain(s2.groupsSnapshot(), g2.srcJ.ID)
	if ex2.Class != ClassResolved || len(ex2.Links) != 1 || ex2.Links[0].Result != "joined" {
		t.Errorf("same programme: class %s links %+v", ex2.Class, ex2.Links)
	}
}
