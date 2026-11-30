package correlation

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// P1 (docs/DESIGN_PROGRAMME_LEVEL.md section 8): the services of a linked stream are paired by a service id only when it is unique on both sides, by a
// name only when it is not generic and not shared; otherwise they stay unpaired and Explain says why.

func refs(sids []int, names ...string) []svcRef {
	var out []svcRef
	for i, n := range names {
		r := svcRef{seg: i, names: foldNames(n)}
		if i < len(sids) {
			r.sid = sids[i]
		}
		out = append(out, r)
	}
	return out
}

func TestSafePairingTable(t *testing.T) {
	type tc struct {
		name      string
		outs, ins []svcRef
		old, safe string
		refusals  []string
	}
	for _, c := range []tc{
		{"one on each side matches whatever it is called", refs([]int{3}, "Program 1"), refs([]int{9}, "Program 7"), "[[0 0]]", "[[0 0]]", nil},
		{"unique SIDs and names: unchanged", refs([]int{1, 2}, "News", "Sport"), refs([]int{2, 1}, "Sport", "News"), "[[1 0] [0 1]]", "[[1 0] [0 1]]", nil},
		{"remapped SIDs, real unique names: by name", refs([]int{1, 2}, "News", "Sport"), refs([]int{7, 8}, "Sport", "News"), "[[1 0] [0 1]]", "[[1 0] [0 1]]", nil},
		{"remapped SIDs and generic duplicated names: nothing is paired", refs([]int{1, 2}, "Program 1", "Program 1"), refs([]int{7, 8}, "Program 1", "Program 1"), "[[0 0] [1 1]]", "[]", []string{FateGenericName}},
		{"generic but unique names are still generic: not paired", refs([]int{1, 2}, "Program 1", "News"), refs([]int{7, 8}, "News", "Program 1"), "[[1 0] [0 1]]", "[[1 0]]", []string{FateGenericName}},
		{"same real name on two services of one side: not paired by that name", refs([]int{1, 2}, "Soccer", "Soccer"), refs([]int{7, 8}, "Soccer", "Tennis"), "[[0 0]]", "[]", []string{FateSharedName}},
		{"SID unique on both sides pairs even generic names", refs([]int{1, 2}, "Program 1", "Program 2"), refs([]int{2, 1}, "Program 2", "Program 1"), "[[1 0] [0 1]]", "[[1 0] [0 1]]", nil},
		{"SID duplicated on one side: not paired by the SID, unique names then do", refs([]int{1, 1}, "News", "Sport"), refs([]int{1, 5}, "Sport", "Other"), "[[0 0]]", "[[1 0]]", nil},
		{"SID duplicated and generic names: nothing", refs([]int{1, 1}, "Program 1", "Program 2"), refs([]int{1, 5}, "Program 1", "Program 9"), "[[0 0]]", "[]", []string{FateDuplicateSID}},
		{"MPTS to SPTS: the one service has a unique real name", refs([]int{1, 2, 3}, "News", "Sport", "Kids"), refs([]int{9}, "Sport"), "[[1 0]]", "[[1 0]]", nil},
		{"MPTS to SPTS: the one service has a generic name", refs([]int{1, 2, 3}, "Program 1", "Program 2", "Program 3"), refs([]int{9}, "Program 2"), "[[1 0]]", "[]", []string{FateGenericName}},
		{"SPTS to MPTS: unique real name", refs([]int{9}, "Sport"), refs([]int{1, 2}, "News", "Sport"), "[[0 1]]", "[[0 1]]", nil},
		{"SPTS to MPTS: its SID is unique in the MPTS", refs([]int{2}, "Program 5"), refs([]int{1, 2}, "Program 1", "Program 2"), "[[0 1]]", "[[0 1]]", nil},
		{"unnamed services are never paired by name", refs([]int{1, 2}, "", ""), refs([]int{7, 8}, "", ""), "[]", "[]", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			oldPairs := matchServices(c.outs, c.ins)
			if got := fmt.Sprint(oldPairs); got != c.old {
				t.Fatalf("the old rule: %s, want %s (the table describes it)", got, c.old)
			}
			safe, refused := matchServicesSafe(c.outs, c.ins)
			if got := fmt.Sprint(safe); got != c.safe {
				t.Fatalf("safe pairs %s, want %s (refused %+v)", got, c.safe, refused)
			}
			var fates []string
			for _, r := range refused {
				if !contains(fates, r.Fate) {
					fates = append(fates, r.Fate)
				}
			}
			for _, want := range c.refusals {
				if !contains(fates, want) {
					t.Errorf("refusals %v lack %s", fates, want)
				}
			}
			if len(c.refusals) == 0 && len(refused) > 0 {
				t.Errorf("unexpected refusals %+v", refused)
			}
			// Order independence of the safe pairing.
			r1, _ := matchServicesSafe(c.outs, c.ins)
			if fmt.Sprint(r1) != fmt.Sprint(safe) {
				t.Error("not deterministic")
			}
		})
	}
}

// The same on a real link: device A sends an MPTS, device B takes it. Everything else in the snapshot is the same; the switch decides.
func addMPTS(s *scenario, dev string, in, out []Key, sids []int, outSIDs []int, names []string) (src, ots *Entity) {
	src = s.add(dev, vdcm.KindSource, "mpts in", nil, in...)
	ots = s.add(dev, vdcm.KindOutputTS, "mpts out", nil, out...)
	for i, name := range names {
		isvc := s.add(dev, vdcm.KindInputService, name, map[string]any{"serviceId": float64(sids[i]), "serviceSystemName": name, "sourceId": src.NativeID})
		osvc := s.add(dev, vdcm.KindOutputService, name, map[string]any{"sid": float64(outSIDs[i])})
		s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
		s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
		s.edge(isvc.ID, osvc.ID, vdcm.EdgeRoutes)
	}
	return src, ots
}

// mptsLink: A's MPTS (output services outSIDs/outNames) feeds B's source (input services inSIDs/inNames).
func mptsLink(t *testing.T, outSIDs []int, outNames []string, inSIDs []int, inNames []string) (*scenario, *Entity, *Entity) {
	t.Helper()
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	_, ots := addMPTS(s, "A", []Key{udpIn("233.7.7.7", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, outSIDs, outSIDs, outNames)
	src, _ := addMPTS(s, "B", []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.2.2.2", 5000, "10.0.0.2")}, inSIDs, inSIDs, inNames)
	return s, s.byID(ots.ID), s.byID(src.ID)
}

func crossDeviceServices(out Output) int {
	n := 0
	for _, x := range out.Services.Services {
		if len(x.VDCMs) > 1 {
			n++
		}
	}
	return n
}

func TestMPTSLinkWithGenericDuplicatedNamesPairsNothing(t *testing.T) {
	// A's MPTS has two services "Program 1" with SIDs 1 and 2; B's has "Program 1" twice with SIDs 7 and 8 (remapped): the old rule paired them by
	// order, joining programmes that nothing says belong together.
	s, ots, src := mptsLink(t, []int{1, 2}, []string{"Program 1", "Program 1"}, []int{7, 8}, []string{"Program 1", "Program 1"})
	snap := s.snapshot()
	out := Run(snap)
	if hasLink(out, ots.ID, src.ID) == nil {
		t.Fatalf("the stream is still linked: %v", linkNames(out))
	}
	if crossDeviceServices(out) != 0 {
		t.Fatalf("programmes were joined by a generic duplicated name: %v", serviceSummary(out))
	}
	// Explain says why.
	ex, ok := Explain(snap, src.ID)
	if !ok || len(ex.Links) != 1 {
		t.Fatalf("explain: %v %d", ok, len(ex.Links))
	}
	fates := map[string]bool{}
	for _, u := range ex.Links[0].Unpaired {
		fates[u.Fate] = true
	}
	if !fates[FateGenericName] && !fates[FateSharedName] {
		t.Fatalf("explain does not say why: %+v", ex.Links[0])
	}
	if !strings.Contains(strings.Join(ex.Summary, " "), "were not paired") {
		t.Fatalf("summary: %v", ex.Summary)
	}
	// Switched off: the old pairing.
	snap.NoSafePairing = true
	old := Run(snap)
	if crossDeviceServices(old) == 0 {
		t.Fatal("with the switch off the old pairing joins them")
	}
}

func TestMPTSLinkPairsBySIDWhenUniqueAndByNameWhenSIDsRepeat(t *testing.T) {
	// SIDs unique on both sides: paired by SID although the names are generic.
	s, _, _ := mptsLink(t, []int{1, 2}, []string{"Program 1", "Program 2"}, []int{1, 2}, []string{"Program 1", "Program 2"})
	out := s.run()
	if joined := crossDeviceServices(out); joined != 2 {
		t.Fatalf("unique SIDs pair the two programmes: %d cross-device services: %v", joined, serviceSummary(out))
	}
	// SIDs repeated on one side, names real and unique: paired by name, never by the repeated SID.
	s, _, _ = mptsLink(t, []int{1, 1}, []string{"News", "Sport"}, []int{1, 1}, []string{"Sport", "News"})
	out = s.run()
	if joined := crossDeviceServices(out); joined != 2 {
		t.Fatalf("repeated SIDs and real names pair by name: %d: %v", joined, serviceSummary(out))
	}
}

func TestSafePairingExplainIsRedacted(t *testing.T) {
	const sentinel = "SENTINEL-SECRET-VALUE"
	s, _, src := mptsLink(t, []int{1, 2}, []string{"Program 1", "Program 1"}, []int{7, 8}, []string{"Program 1", "Program 1"})
	for i := range s.ents {
		if s.ents[i].Kind == "input_service" {
			s.ents[i].Name = "Program 1"
			s.ents[i].Attrs["serviceUserName"] = "http://h.example/x?token=" + sentinel
		}
	}
	ex, _ := Explain(s.snapshot(), src.ID)
	b, _ := json.Marshal(ex)
	if strings.Contains(string(b), sentinel) {
		t.Fatalf("explain shows a secret: %s", b)
	}
}

// ---- S1: the safe rule only prevents NEW pairings ----------------------------------------------------------------------------

// storedFrom is what the monitor has stored after a run: one service per computed one, with its members.
func storedFrom(out Output) []ExistingService {
	var have []ExistingService
	for k, x := range out.Services.Services {
		m := map[string]string{}
		for id, r := range x.Members {
			m[id] = r
		}
		have = append(have, ExistingService{ID: fmt.Sprintf("st%d", k), Anchor: x.Anchor, Name: x.Name, NameSource: "derived", CreatedAt: time.Date(2026, 1, 1+k, 0, 0, 0, 0, time.UTC), Members: m})
	}
	return have
}

func splitEvents(p ServicePlan) int {
	n := 0
	for _, e := range p.Events {
		if e.Change == "split" {
			n++
		}
	}
	return n
}

// Services joined by the old rule on a generic, shared or repeated name or id stay joined on the first run of the new rule: nothing is created,
// nothing is retired, no split event. Without the stored services the new rule joins nothing, so the stickiness is what keeps them.
func TestEstablishedJoinSurvivesTheStricterRule(t *testing.T) {
	type fx struct {
		name                 string
		outSIDs, inSIDs      []int
		outNames, inNames    []string
		oldJoined, newJoined int // cross-device services without stored services: the old rule, the new rule
	}
	for _, f := range []fx{
		{"generic unique names, remapped ids", []int{1, 2}, []int{7, 8}, []string{"Program 1", "Program 2"}, []string{"Program 1", "Program 2"}, 2, 0},
		{"generic duplicated names, remapped ids", []int{1, 2}, []int{7, 8}, []string{"Program 1", "Program 1"}, []string{"Program 1", "Program 1"}, 2, 0},
		{"shared real names, remapped ids", []int{1, 2}, []int{7, 8}, []string{"Sport", "Sport"}, []string{"Sport", "Sport"}, 2, 0},
		{"ids repeated on both sides, same real names", []int{1, 1}, []int{1, 1}, []string{"News", "Sport"}, []string{"News", "Sport"}, 2, 2},
		{"unique ids, generic names (never affected)", []int{1, 2}, []int{1, 2}, []string{"Program 1", "Program 2"}, []string{"Program 1", "Program 2"}, 2, 2},
	} {
		t.Run(f.name, func(t *testing.T) {
			s, _, _ := mptsLink(t, f.outSIDs, f.outNames, f.inSIDs, f.inNames)
			snap := s.snapshot()
			snap.NoSafePairing = true
			old := Run(snap)
			if got := crossDeviceServices(old); got != f.oldJoined {
				t.Fatalf("setup: the old rule joins %d, want %d", got, f.oldJoined)
			}
			snap.NoSafePairing = false
			if got := crossDeviceServices(Run(snap)); got != f.newJoined {
				t.Fatalf("the new rule without stored services joins %d, want %d", got, f.newJoined)
			}
			snap.Services = storedFrom(old)
			out := Run(snap)
			if got := crossDeviceServices(out); got != f.oldJoined {
				t.Errorf("over the stored services the joins stay: %d, want %d", got, f.oldJoined)
			}
			if len(out.Plan.Create) != 0 || len(out.Plan.Retire) != 0 || splitEvents(out.Plan) != 0 {
				t.Errorf("first run of the new rule over what the old rule stored: create %d retire %d split events %d", len(out.Plan.Create), len(out.Plan.Retire), splitEvents(out.Plan))
			}
			for _, e := range out.Plan.Events {
				t.Errorf("an event: %+v", e)
			}
		})
	}
}

// The runtime trigger: a second service of the same name appears on one side. The join that exists stays; the new service stays unpaired and
// Explain says why. A real change that contradicts the stored pair (the name changes) still splits.
func TestEstablishedJoinKeepsWhenASecondServiceOfTheSameNameAppears(t *testing.T) {
	build := func(inNames []string, inSIDs []int) (*scenario, *Entity) {
		s, _, src := mptsLink(t, []int{1, 2}, []string{"News", "Sport"}, inSIDs, inNames)
		return s, src
	}
	s, _ := build([]string{"News", "Sport"}, []int{7, 8})
	first := s.run()
	if crossDeviceServices(first) != 2 {
		t.Fatalf("setup: News and Sport are joined: %v", serviceSummary(first))
	}
	stored := storedFrom(first)

	// B gets a second "Sport".
	s2, src := build([]string{"News", "Sport", "Sport"}, []int{7, 8, 9})
	snap := s2.snapshot()
	snap.Services = nil
	if got := crossDeviceServices(Run(snap)); got >= 2 {
		t.Fatalf("new stricter rule from scratch must not join both: %d", got)
	}
	// The entities of the stored services belong to the first scenario; carry the stored membership over by name of the entity ids, which are the
	// same for the services both scenarios share (ids are numbered in the order they were added, A first, then B's first two services).
	snap.Services = storedFor(t, stored, s, s2)
	out := Run(snap)
	if got := crossDeviceServices(out); got != 2 {
		t.Fatalf("the two joins that exist stay: %d (%v)", got, serviceSummary(out))
	}
	for _, p := range out.Plan.Create {
		if len(p.VDCMs) > 1 {
			t.Errorf("the new service is not joined: %+v", p.Anchor)
		}
	}
	// Only the new programme is created (it shares the MPTS with the others, so its split events name the shared stream); nothing is retired.
	if len(out.Plan.Create) != 1 || len(out.Plan.Retire) != 0 || len(out.Plan.Keep) != 2 {
		t.Errorf("the two joined services are kept, one new service is created: keep %d create %d retire %d", len(out.Plan.Keep), len(out.Plan.Create), len(out.Plan.Retire))
	}
	ex, ok := Explain(snap, src.ID)
	if !ok || len(ex.Links) != 1 {
		t.Fatalf("explain: %v", ok)
	}
	l := ex.Links[0]
	hasShared := false
	for _, u := range l.Unpaired {
		if u.Fate == FateSharedName {
			hasShared = true
		}
	}
	if !hasShared || len(l.Kept) == 0 {
		t.Fatalf("explain says which pair stays and which new service was not paired: unpaired %+v kept %+v", l.Unpaired, l.Kept)
	}
	if !strings.Contains(strings.Join(ex.Summary, " "), "stay paired") || !strings.Contains(strings.Join(ex.Summary, " "), "were not paired") {
		t.Errorf("summary: %v", ex.Summary)
	}

	// A real change contradicting the stored pair: B's second service is renamed "Weather" and the first one "Sport 2": nothing matches by name or id
	// any more, the join splits (the old rule would have split it too).
	s3, _ := build([]string{"News", "Cartoons"}, []int{7, 8})
	snap3 := s3.snapshot()
	snap3.Services = storedFor(t, stored, s, s3)
	if got := crossDeviceServices(Run(snap3)); got != 1 {
		t.Errorf("a renamed service no longer matches and splits off: %d joined services", got)
	}
}

// storedFor maps stored services of scenario `from` onto the entities of scenario `to` (both built by mptsLink: the entity ids are numbered in
// the order the entities were added, so the first scenario's ids exist in the second).
func storedFor(t *testing.T, stored []ExistingService, from, to *scenario) []ExistingService {
	t.Helper()
	have := map[string]bool{}
	for _, e := range to.ents {
		have[e.ID] = true
	}
	var out []ExistingService
	for _, st := range stored {
		m := map[string]string{}
		for id, r := range st.Members {
			if have[id] {
				m[id] = r
			}
		}
		st.Members = m
		out = append(out, st)
	}
	return out
}
