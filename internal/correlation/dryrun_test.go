package correlation

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// groupsOfGoldPlaza are the stored groups of the lab shape (A.1 rule 9): the TS group of the main source, the backup
// service of the processing service, the pass-through alternate of the output service.
func groupsOfGoldPlaza(g gpIDs) []redgroup.Group {
	p0 := 0
	return []redgroup.Group{
		{ID: g.srcA.ID + ":input_ts", OwnerEntityID: g.srcA.ID, Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect, Legs: []redgroup.Leg{
			{EntityID: g.srcA.ID, Role: redgroup.RoleMain}, {EntityID: g.srcB.ID, Role: redgroup.RoleBackup, Index: 1, Parent: &p0}}},
		{ID: g.proc.ID + ":svc_alternate", OwnerEntityID: g.proc.ID, Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect, Legs: []redgroup.Leg{
			{EntityID: g.isA.ID, Role: redgroup.RoleMain}, {EntityID: g.isJ.ID, Role: redgroup.RoleBackup, Index: 1, Parent: &p0}}},
		{ID: g.oGP.ID + ":out_alternate", OwnerEntityID: g.oGP.ID, Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect, Legs: []redgroup.Leg{
			{EntityID: g.proc.ID, Role: redgroup.RoleMain}, {EntityID: g.isS.ID, Role: redgroup.RoleAlternate, Index: 1, Parent: &p0}}},
	}
}

func storedOf(out Output) []ExistingService {
	var st []ExistingService
	for i, x := range out.Services.Services {
		st = append(st, ExistingService{ID: "s" + string(rune('a'+i)), Anchor: x.Anchor, Name: x.Name, NameSource: "derived", Members: x.Members,
			CreatedAt: time.Unix(int64(i), 0)})
	}
	return st
}

func relKeys(rs []relRow, name map[string]string) []string {
	var out []string
	for _, r := range rs {
		out = append(out, name[r.Main]+">"+name[r.Backup]+":"+r.Kind+":"+r.LegRole)
	}
	sort.Strings(out)
	return out
}

// The relations of the legacy membership are the ts_backup one only (the pollution guard: the legacy service holds the
// standby sources itself); the groups membership adds one for the backup service and one for the output alternate, and
// no relation joins The Gold Plaza and the other programmes' services any other way.
func TestDeriveRelationsLegacyAndGroups(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")
	groups := groupsOfGoldPlaza(g)
	legacy := s.run()
	var before []relSvc
	name := map[string]string{}
	for _, st := range storedOf(legacy) {
		before = append(before, relSvc{ID: st.ID, Name: st.Name, Members: st.Members})
		name[st.ID] = st.Name
	}
	got := relKeys(deriveRelations(s.ents, s.edges, groups, before), name)
	if want := []string{"The Gold Plaza>Nova Tournament:ts_backup:backup"}; !reflect.DeepEqual(got, want) {
		t.Errorf("legacy relations %v, want %v", got, want)
	}
	out := Run(s.groupsSnapshot())
	var after []relSvc
	name = map[string]string{}
	for _, st := range storedOf(out) {
		after = append(after, relSvc{ID: st.ID, Name: st.Name, Members: st.Members})
		name[st.ID] = st.Name
	}
	got = relKeys(deriveRelations(s.ents, s.edges, groups, after), name)
	want := []string{
		"The Gold Plaza>Jackpot:svc_backup:backup",
		"The Gold Plaza>Nova Tournament:ts_backup:backup",
		"The Gold Plaza>Soccer:out_alternate:alternate",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups relations %v, want %v", got, want)
	}
	// Roles the SQL excludes: a service that holds the standby as a carry member has no relation of that group.
	for i := range after {
		if after[i].Name == "The Gold Plaza" {
			m := map[string]string{}
			for k, v := range after[i].Members {
				m[k] = v
			}
			m[g.srcJ.ID] = service.RoleSource
			after[i].Members = m
		}
	}
	for _, r := range deriveRelations(s.ents, s.edges, groups, after) {
		if r.Kind == service.RelKindSvcBackup {
			t.Errorf("a relation although the owner's service carries the standby source: %+v", r)
		}
	}
}

func TestShadowRecordsOfTheGoldPlazaSplit(t *testing.T) {
	s, g := goldPlazaScenario("Jackpot")
	groups := groupsOfGoldPlaza(g)
	legacy := s.run()
	stored := storedOf(legacy)
	snap := s.groupsSnapshot()
	snap.Services = stored
	out := Run(snap)
	now := time.Date(2026, 11, 12, 6, 0, 0, 0, time.UTC)
	recs := shadowRecords(now, snap, groups, stored, out.Plan)

	count := map[string]int{}
	by := map[string]map[string]bool{}
	for _, r := range recs {
		count[r.Scope+"/"+r.Change]++
		if by[r.Scope+"/"+r.Change] == nil {
			by[r.Scope+"/"+r.Change] = map[string]bool{}
		}
		by[r.Scope+"/"+r.Change][r.Subject] = true
		if !r.RunAt.Equal(now) {
			t.Errorf("run time %v", r.RunAt)
		}
	}
	want := map[string]int{"membership/keep": 1, "membership/same": 1, "membership/create": 2, "relation/add": 2, "relation/same": 1}
	if !reflect.DeepEqual(count, want) {
		t.Errorf("records %v, want %v\n%+v", count, want, recs)
	}
	if !by["membership/create"]["Jackpot"] || !by["membership/create"]["Soccer"] || !by["membership/keep"]["The Gold Plaza"] || !by["membership/same"]["Nova Tournament"] {
		t.Errorf("membership records %v", by)
	}
	for _, r := range recs {
		if r.Scope == "membership" && r.Change == "keep" && (r.ServiceID == "" || r.Detail["membersBefore"].(int) <= r.Detail["membersAfter"].(int)) {
			t.Errorf("keep record %+v: the wide service shrinks and has an id", r)
		}
		if r.Scope == "relation" && r.Change == "add" && !strings.HasPrefix(r.Subject, "The Gold Plaza -> ") {
			t.Errorf("relation %+v", r)
		}
	}
	// Equal input, equal records and key; a different result has a different key.
	again := shadowRecords(now.Add(time.Hour), snap, groups, stored, Run(snap).Plan)
	if recordsKey(recs) != recordsKey(again) {
		t.Errorf("the key depends on the time or on the run")
	}
	if recordsKey(recs) == recordsKey(recs[1:]) {
		t.Errorf("the key ignores a record")
	}
	// A retirement with and without a forward.
	plan := ServicePlan{Retire: []Retirement{{ID: stored[0].ID, ForwardTo: stored[1].ID}, {ID: stored[1].ID}}}
	r2 := shadowRecords(now, snap, nil, stored, plan)
	var chg []string
	for _, r := range r2 {
		if r.Scope == "membership" {
			chg = append(chg, r.Change)
		}
	}
	sort.Strings(chg)
	if !reflect.DeepEqual(chg, []string{"forward", "retire"}) {
		t.Errorf("retire records %v", chg)
	}
}
