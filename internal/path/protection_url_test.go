package path

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// urlRGroup is the input_url group of a source with n distinct URLs (the first slots, as the adapter makes them), no state.
func urlRGroup(id string, subs ...string) RGroup {
	g := RGroup{ID: id, Level: redgroup.LevelInputURL, Selection: redgroup.SelectionSelect, Owner: "src"}
	for i, s := range subs {
		l := RLeg{Entity: "src", Sub: s, Role: "main", Parent: nil, Name: "http://cdn/" + s + "?token=***"}
		if i > 0 {
			zero := 0
			l.Role, l.Index, l.Parent = "backup", i, &zero
		}
		g.Legs = append(g.Legs, l)
	}
	return g
}

var allURLSubs = []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}

func singleHop(groups ...RGroup) Graph {
	return Graph{Stages: []Stage{{Index: 1, Hops: []Hop{{VDCM: VDCMRef{ID: "d", Name: "Dev", Reachable: true}, Leg: LegMain, Active: true, Health: "OK", Groups: groups}}}}}
}

func urlLayerOnly(t *testing.T, v *ProtectionView) {
	t.Helper()
	if len(v.Layers) != 1 {
		t.Fatalf("layers %+v", v.Layers)
	}
	if l := v.Layers[0]; l.Kind != LayerGroup || l.Level != "input_url" || l.Backups != 0 || l.Status != ProtectionNone || l.OnAir != OnAirUnknown {
		t.Errorf("the URL layer is passive: %+v", l)
	}
}

// A service whose only protection is its URL group: protected with four URLs (3 backups), none with fewer; never an onAir,
// no By, no device; the URL count is said.
func TestProtectionPureURLService(t *testing.T) {
	v := Protection(singleHop(urlRGroup("src:input_url", allURLSubs...)))
	if v == nil || v.Status != ProtectionProtected || v.Backups != 3 || v.OnAir != "" || len(v.By) != 0 || v.Mode != "" ||
		!reflect.DeepEqual(v.URLs, &ProtectionURLs{Configured: 4, Of: 4}) || len(v.Devices) != 0 {
		t.Fatalf("%+v", v)
	}
	urlLayerOnly(t, v)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	if _, has := top["onAir"]; has || !strings.Contains(string(b), `"urls":{"configured":4,"of":4}`) {
		t.Errorf("onAir is omitted and urls is {configured, of}: %s", b)
	}

	for n := 2; n <= 3; n++ {
		v := Protection(singleHop(urlRGroup("src:input_url", allURLSubs[:n]...)))
		if v == nil || v.Status != ProtectionNone || v.Backups != 0 || v.OnAir != "" || len(v.By) != 0 ||
			!reflect.DeepEqual(v.URLs, &ProtectionURLs{Configured: n, Of: 4}) || v.Devices == nil {
			t.Fatalf("%d URLs: %+v", n, v)
		}
		urlLayerOnly(t, v)
	}
	// One URL is not a group (the adapter emits none); a one-leg group counts 1 all the same.
	if v := Protection(singleHop(urlRGroup("src:input_url", "url:main"))); v.Status != ProtectionNone || v.URLs == nil || v.URLs.Configured != 1 || v.OnAir != "" {
		t.Errorf("%+v", v)
	}
}

// The state of an input_url group is never read: a state that says both_lost (an older build, an incident snapshot overlay)
// changes neither the status nor the chip.
func TestProtectionURLGroupStateIsIgnored(t *testing.T) {
	g := urlRGroup("src:input_url", allURLSubs...)
	g.State = groupState(redgroup.StateBothLost, true, []redgroup.LegState{{Pos: 0, Health: redgroup.LegLost}, {Pos: 1, Health: redgroup.LegLost, Carrying: true}})
	v := Protection(singleHop(g))
	if v.Status != ProtectionProtected || v.Backups != 3 || v.OnAir != "" || len(v.By) != 0 {
		t.Fatalf("%+v", v)
	}
	// Likewise the legs of its device carry no URL leg.
	if len(v.Devices) != 0 {
		t.Errorf("%+v", v.Devices)
	}
}

// An old stored group may repeat a sub: the URLs are counted by their sub, once each.
func TestProtectionURLCountIsDistinctSubs(t *testing.T) {
	g := urlRGroup("src:input_url", "url:main", "url:backup", "url:backup")
	if v := Protection(singleHop(g)); v.URLs.Configured != 2 {
		t.Errorf("%+v", v.URLs)
	}
}

func tsGroup(st *redgroup.GroupState, backups int) RGroup {
	g := RGroup{ID: "src:input_ts", Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect, Policy: redgroup.Policy{Mode: "Floating"}, State: st,
		Legs: []RLeg{{Entity: "d-a", Role: "main"}}}
	for i := 1; i <= backups; i++ {
		g.Legs = append(g.Legs, RLeg{Entity: "d-b", Role: "backup", Index: i})
	}
	return g
}

// A TS group next to the URL group: the chip, the status and the backups are the TS group's. The three backups of the URL
// group are not added, and its URL legs are not legs of the device.
func TestProtectionMixedURLAndTSGroup(t *testing.T) {
	ts := tsGroup(groupState(redgroup.StateOnBackup, true, legsAB(true, redgroup.LegOK)), 1)
	g := singleHop(ts, urlRGroup("src:input_url", allURLSubs...))
	g.Stages[0].Hops[0].Inputs = []Node{{Entity: EntityRef{EntityID: "d-a", Label: "IN 233.1.1.1:5000"}}, {Entity: EntityRef{EntityID: "d-b", Label: "IN 233.1.1.2:5000"}}}
	v := Protection(g)
	if v.Status != ProtectionProtected || v.Backups != 1 || v.OnAir != OnAirBackup || v.Mode != "Floating" ||
		!reflect.DeepEqual(v.By, []string{"Dev: backup input 233.1.1.2:5000"}) || !reflect.DeepEqual(v.URLs, &ProtectionURLs{Configured: 4, Of: 4}) {
		t.Fatalf("%+v", v)
	}
	if len(v.Layers) != 2 || v.Layers[0].Level != "input_ts" || v.Layers[1].Level != "input_url" || v.Layers[1].Backups != 0 {
		t.Errorf("layers %+v", v.Layers)
	}
	if d := device(t, v, "Dev"); len(d.Legs) != 2 || d.Input != OnAirBackup {
		t.Errorf("only the TS legs: %+v", d)
	}

	// The TS group on its main with a lost backup is degraded whatever the URL group is.
	ts.State = groupState(redgroup.StateRedundancyLost, false, legsAB(false, redgroup.LegLost))
	g = singleHop(ts, urlRGroup("src:input_url", allURLSubs[:2]...))
	if v := Protection(g); v.Status != ProtectionDegraded || v.Backups != 1 || v.OnAir != OnAirMain || v.URLs.Configured != 2 {
		t.Errorf("%+v", v)
	}
	// A TS group with no state is unknown; four URLs do not make it protected.
	ts.State = nil
	if v := Protection(singleHop(ts, urlRGroup("src:input_url", allURLSubs...))); v.Status != ProtectionUnknown || v.OnAir != OnAirUnknown {
		t.Errorf("%+v", v)
	}
}

// An HA pair with the URL group on its main: the standby device is the protection (1 backup), the URL group adds nothing.
func TestProtectionURLWithHADeviceLayer(t *testing.T) {
	g := Graph{Stages: []Stage{{Index: 1, Redundancy: "1:1", Hops: []Hop{
		{VDCM: VDCMRef{ID: "a", Name: "Enc A", Reachable: true}, Leg: LegMain, Active: true, Health: "OK", Groups: []RGroup{urlRGroup("src:input_url", allURLSubs...)}},
		{VDCM: VDCMRef{ID: "b", Name: "Enc B", Reachable: true}, Leg: LegBackup, Active: false, Health: "OK", Groups: []RGroup{urlRGroup("src:input_url", allURLSubs...)}},
	}}}}
	v := Protection(g)
	if v.Status != ProtectionProtected || v.Backups != 1 || v.OnAir != OnAirMain || len(v.By) != 0 || v.URLs.Configured != 4 {
		t.Fatalf("%+v", v)
	}
	if len(v.Layers) != 2 || v.Layers[0].Kind != LayerDevice || v.Layers[1].Level != "input_url" {
		t.Errorf("layers %+v", v.Layers)
	}
	// The backup device carries: on backup, from the device layer alone.
	g.Stages[0].Hops[0].Active, g.Stages[0].Hops[1].Active = false, true
	if v := Protection(g); v.OnAir != OnAirBackup || !reflect.DeepEqual(v.By, []string{"backup device Enc B"}) || v.Backups != 1 {
		t.Errorf("%+v", v)
	}
	// Three URLs: the HA pair is protected all the same.
	g = Graph{Stages: []Stage{{Index: 1, Redundancy: "1:1", Hops: []Hop{
		{VDCM: VDCMRef{ID: "a", Name: "Enc A", Reachable: true}, Leg: LegMain, Active: true, Health: "OK", Groups: []RGroup{urlRGroup("src:input_url", allURLSubs[:3]...)}},
		{VDCM: VDCMRef{ID: "b", Name: "Enc B", Reachable: true}, Leg: LegBackup, Active: false, Health: "OK"},
	}}}}
	if v := Protection(g); v.Status != ProtectionProtected || v.Backups != 1 || v.URLs.Configured != 3 {
		t.Errorf("%+v", v)
	}
}

// A URL-only member that comes first does not hide what a later member says (it took the first member's empty OnAir for good).
func TestMergeProtectionURLOnlyMemberFirst(t *testing.T) {
	url := Protection(singleHop(urlRGroup("src:input_url", allURLSubs...)))
	if url.OnAir != "" {
		t.Fatalf("%+v", url)
	}
	main := Protection(labGraph(okLab()))
	o := okLab()
	o.mux1 = groupState(redgroup.StateOnBackup, true, legsAB(true, redgroup.LegOK))
	back := Protection(labGraph(o))

	if m := MergeProtection([]*ProtectionView{url, main}); m.OnAir != OnAirMain || m.Status != ProtectionProtected || m.Backups != 3 {
		t.Errorf("main after URL only: %+v", m)
	}
	m := MergeProtection([]*ProtectionView{url, main, back})
	if m.OnAir != OnAirBackup || len(m.By) != 1 || m.URLs == nil || m.URLs.Configured != 4 {
		t.Errorf("backup after URL only: %+v", m)
	}
	if m := MergeProtection([]*ProtectionView{url, url}); m.OnAir != "" || m.Status != ProtectionProtected || m.URLs == nil {
		t.Errorf("only URL members say nothing: %+v", m)
	}
	// The first URLs are kept; a later member's do not replace them, and the merged value is a copy.
	three := Protection(singleHop(urlRGroup("src2:input_url", allURLSubs[:3]...)))
	m = MergeProtection([]*ProtectionView{url, three})
	if m.URLs.Configured != 4 {
		t.Errorf("%+v", m.URLs)
	}
	m.URLs.Configured = 1
	if url.URLs.Configured != 4 {
		t.Error("the merge changed its input")
	}
	// A URL-only member (1 URL, none) after a main member with a URL group: the URLs of the one that has them stay.
	if m := MergeProtection([]*ProtectionView{main, url}); m.URLs == nil || m.URLs.Configured != 4 || m.OnAir != OnAirMain {
		t.Errorf("%+v", m)
	}
}

// The serving store gives an input_url group no state, even when it has facts; the other groups of the hop get theirs.
func TestSetGroupStatesSkipsURLGroups(t *testing.T) {
	url := urlRGroup("src:input_url", allURLSubs...)
	ts := tsGroup(nil, 1)
	g := singleHop(ts, url)
	facts := map[string]redgroup.GroupFacts{
		url.ID: {Group: redgroup.Group{ID: url.ID, Level: redgroup.LevelInputURL, Legs: []redgroup.Leg{{Role: redgroup.RoleMain}, {Role: redgroup.RoleBackup}}}},
		ts.ID:  {Group: redgroup.Group{ID: ts.ID, Level: redgroup.LevelInputTS, Legs: []redgroup.Leg{{Role: redgroup.RoleMain}, {Role: redgroup.RoleBackup}}}},
	}
	setGroupStates(&g, facts)
	groups := g.Stages[0].Hops[0].Groups
	if groups[0].State == nil {
		t.Error("the TS group has no state")
	}
	if groups[1].State != nil {
		t.Errorf("the URL group has a state: %+v", groups[1].State)
	}
}
