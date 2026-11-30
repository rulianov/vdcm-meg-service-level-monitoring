//go:build integration

package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
)

// fakePaths answers the protection view by service id, as path.Store.Protections does for the live paths.
type fakePaths map[string]*path.ProtectionView

func (f fakePaths) Protections(_ context.Context, ids []string) (map[string]*path.ProtectionView, error) {
	out := map[string]*path.ProtectionView{}
	for _, id := range ids {
		if v, ok := f[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func (k *mergeKit) withPaths(p ProtectionSource) *http.ServeMux {
	mux := http.NewServeMux()
	(&Handlers{Pool: k.e.pool, Auth: fakeGuard{}, Clock: clock.NewFake(time.Now()), Paths: p}).Register(mux)
	return mux
}

func (k *mergeKit) getJSON(mux *http.ServeMux, url string, out any) {
	k.t.Helper()
	req := httptest.NewRequest("GET", url, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		k.t.Fatalf("%s: %d %s", url, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		k.t.Fatal(err)
	}
}

type redundancyRow struct {
	ID, Name    string
	MemberCount int
	Names       []string
	Redundancy  *struct {
		Status, OnAir string
		Backups       int
		By            []string
		Devices       []struct {
			Name, Role, Input string
			Carrying          bool
		}
	}
}

// The service view says whether the service is protected and on which leg, from the protection view of its live path; a
// row without a view has no `redundancy` field; the service with no Paths source (an old deployment) has none at all.
func TestServiceListAndDetailCarryTheProtectionView(t *testing.T) {
	k := newKit(t)
	one := k.str(`SELECT id::text FROM service WHERE name='Channel 1' AND anchor_key LIKE $1`, k.e.id+":%")
	two := k.str(`SELECT id::text FROM service WHERE name='Channel 2' AND anchor_key LIKE $1`, k.e.id+":%")
	view := &path.ProtectionView{Status: path.ProtectionProtected, Backups: 2, OnAir: path.OnAirBackup, By: []string{"MUX 01: backup input 233.33.1.2:50000"},
		Layers: []path.ProtectionLayer{}, Devices: []path.ProtectionDevice{
			{ID: "d1", Name: "MUX 01", Role: path.LegMain, Carrying: true, Input: path.OnAirBackup, Health: "WARNING"},
			{ID: "d2", Name: "MUX 02", Role: path.LegBackup, Health: "WARNING"}}}
	mux := k.withPaths(fakePaths{one: view})

	var list struct{ Items []redundancyRow }
	k.getJSON(mux, "/api/v1/services?vdcmId="+k.e.id, &list)
	got := map[string]redundancyRow{}
	for _, it := range list.Items {
		got[it.ID] = it
	}
	r := got[one]
	if r.Redundancy == nil || r.Redundancy.OnAir != "backup" || r.Redundancy.Status != "protected" || r.Redundancy.Backups != 2 || len(r.Redundancy.Devices) != 2 {
		t.Fatalf("list row: %+v", r)
	}
	if r.Redundancy.Devices[0].Name != "MUX 01" || !r.Redundancy.Devices[0].Carrying || r.Redundancy.Devices[1].Role != "backup" {
		t.Fatalf("devices: %+v", r.Redundancy.Devices)
	}
	if got[two].Redundancy != nil {
		t.Fatalf("a service with no view has no field: %+v", got[two])
	}
	var raw struct{ Items []map[string]json.RawMessage }
	k.getJSON(mux, "/api/v1/services?vdcmId="+k.e.id, &raw)
	for _, it := range raw.Items {
		var id string
		_ = json.Unmarshal(it["id"], &id)
		if _, has := it["redundancy"]; has != (id == one) {
			t.Errorf("service %s: redundancy present = %v", id, has)
		}
	}

	var detail struct{ Service redundancyRow }
	k.getJSON(mux, "/api/v1/services/"+one, &detail)
	if detail.Service.Redundancy == nil || detail.Service.Redundancy.By[0] != "MUX 01: backup input 233.33.1.2:50000" {
		t.Fatalf("detail: %+v", detail.Service)
	}

	// No Paths source: nothing is added and nothing breaks.
	var plain struct{ Items []map[string]json.RawMessage }
	k.getJSON(k.withPaths(nil), "/api/v1/services?vdcmId="+k.e.id, &plain)
	for _, it := range plain.Items {
		if _, has := it["redundancy"]; has {
			t.Fatalf("no source, no field: %v", it)
		}
	}
}

// A merged service folds the views of its members, and it is named after the member that holds the redundancy group (the
// main), however the other members vote.
func TestMergedServiceIsNamedAfterItsMainAndFoldsTheProtection(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	shared := k.entity("input_service", "Shared input")
	owner := k.entity("output_service", "Main owner")
	main := k.service("HD MPEG4 02", "OK", nil, map[string]string{shared: "input", owner: "output"})
	b1 := k.service("Wickmart", "OK", nil, map[string]string{shared: "input"})
	b2 := k.service("Wickmart", "OK", nil, map[string]string{shared: "input"})
	// Without a group on any member: two of three say Wickmart.
	var l unitList
	k.e.get("/api/v1/services?vdcmId="+k.e.id+"&q=Wickmart", &l)
	gid := minID(main, b1, b2)
	if u := k.find(l, gid); u == nil || u.Name != "Wickmart" || u.MemberCount != 3 {
		t.Fatalf("without a main the most frequent name wins: %+v", l.Items)
	}
	// The main service holds the redundancy group of its owner entity: it names the merged service.
	if _, err := k.e.pool.Exec(ctx, `INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection) VALUES ($1,$2::uuid,$3::uuid,'out_alternate','select')`,
		owner+":out_alternate", k.e.id, owner); err != nil {
		t.Fatal(err)
	}
	l = unitList{}
	k.e.get("/api/v1/services?vdcmId="+k.e.id+"&q=Wickmart", &l)
	u := k.find(l, gid)
	if u == nil || u.Name != "HD MPEG4 02" || len(u.Names) != 1 || u.Names[0] != "Wickmart" {
		t.Fatalf("the main names the merged service: %+v", l.Items)
	}
	// Sorting and the channel grouping use the same name (the SQL mirror of the rule).
	var all unitList
	k.e.get("/api/v1/services?vdcmId="+k.e.id, &all)
	if x := k.find(all, gid); x == nil || x.Name != "HD MPEG4 02" {
		t.Fatalf("%+v", x)
	}

	// The members' protection views fold into one.
	mux := k.withPaths(fakePaths{
		main: {Status: path.ProtectionProtected, Backups: 1, OnAir: path.OnAirMain, Layers: []path.ProtectionLayer{}, Devices: []path.ProtectionDevice{{ID: "d1", Name: "MUX 01", Role: "main", Carrying: true}}},
		b1:   {Status: path.ProtectionDegraded, Backups: 1, OnAir: path.OnAirBackup, By: []string{"x"}, Layers: []path.ProtectionLayer{}, Devices: []path.ProtectionDevice{{ID: "d2", Name: "MUX 02", Role: "backup"}}},
	})
	var merged struct{ Items []redundancyRow }
	k.getJSON(mux, "/api/v1/services?vdcmId="+k.e.id+"&q=Wickmart", &merged)
	for _, it := range merged.Items {
		if it.ID == gid {
			if it.Redundancy == nil || it.Redundancy.Status != "degraded" || it.Redundancy.OnAir != "backup" || len(it.Redundancy.Devices) != 2 {
				t.Fatalf("folded: %+v", it.Redundancy)
			}
			return
		}
	}
	t.Fatalf("merged row not found: %+v", merged.Items)
}
