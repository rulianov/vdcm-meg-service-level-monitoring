//go:build integration

package reports

import (
	"slices"
	"strings"
	"testing"
)

// tagWorld tags the rig's device and adds: a service on a device tagged Austin, one that runs on a device of each
// kind, and one on a device without tags.
//
//	vA (the rig's): Dallas, Edge     vB: Austin     vN: no tag
//	sA (the rig's) on vA     sB on vB     sS on vA + vB (spans both)     sN on vN
type tagWorld struct {
	vA, vB, vN     string // devices
	sA, sB, sS, sN string // services
}

func newTagWorld(r *rig) tagWorld {
	w := tagWorld{vA: r.vdcm, sA: r.svc}
	r.exec(`UPDATE vdcm SET tags=$2 WHERE id=$1::uuid`, w.vA, []string{"Dallas-" + r.tag, "Edge-" + r.tag})
	w.vB = r.id(`INSERT INTO vdcm (name, mgmt_host, tags) VALUES ($1,$2,$3) RETURNING id::text`, "repB-"+r.tag, "10.249.0.2", []string{"Austin-" + r.tag})
	w.vN = r.id(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "repN-"+r.tag, "10.249.0.3")
	ent := func(vdcm, native string) string {
		return r.id(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service',$2,$2) RETURNING id::text`, vdcm, native)
	}
	svc := func(name string, entities ...string) string {
		id := r.id(`INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name+"-"+r.tag)
		for _, e := range entities {
			r.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'output')`, id, e)
		}
		return id
	}
	eB, eN := ent(w.vB, "nb"), ent(w.vN, "nn")
	w.sB = svc("Austin svc", eB)
	w.sS = svc("Spanning svc", r.entity, eB)
	w.sN = svc("Loose svc", eN)
	r.t.Cleanup(func() {
		for _, s := range []string{w.sB, w.sS, w.sN} {
			_, _ = r.pool.Exec(r.ctx, `DELETE FROM service WHERE id::text=$1`, s)
			_, _ = r.pool.Exec(r.ctx, `DELETE FROM state_interval WHERE subject_id::text=$1`, s)
		}
		for _, v := range []string{w.vB, w.vN} {
			_, _ = r.pool.Exec(r.ctx, `DELETE FROM vdcm WHERE id::text=$1`, v)
		}
		_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET tags='{}' WHERE id::text=$1`, w.vA)
	})
	return w
}

type availResp struct {
	GroupBy string `json:"groupBy"`
	Items   []struct {
		Key       string
		Name      string
		Count     int
		ServiceID string
		VDCMID    string
	}
	Totals struct{ Count int }
	Notes  []string
}

func (a availResp) rows() map[string]int {
	m := map[string]int{}
	for _, i := range a.Items {
		m[i.Key] = i.Count
	}
	return m
}

func (a availResp) serviceIDs() []string {
	var out []string
	for _, i := range a.Items {
		out = append(out, i.ServiceID)
	}
	slices.Sort(out)
	return out
}

const week = "from=2026-11-02&to=2026-11-03"

func TestAvailabilityGroupedByDeviceTag(t *testing.T) {
	r := newRig(t)
	w := newTagWorld(r)
	r.set(r.at(20, 0))
	dallas, edge, austin := "Dallas-"+r.tag, "Edge-"+r.tag, "Austin-"+r.tag
	kd, ke, ka := strings.ToLower(dallas), strings.ToLower(edge), strings.ToLower(austin)

	var all availResp
	if code, body := r.get("/api/v1/reports/availability?groupBy=deviceTag&"+week, "", &all); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	got := all.rows()
	// Rows of other tests' data may be present (services without tags); look at ours.
	if got[kd] != 2 || got[ke] != 2 || got[ka] != 2 || got["none"] < 1 {
		t.Errorf("rows %v: Dallas and Edge have the rig's service and the spanning one, Austin its own and the spanning one", got)
	}
	names := map[string]string{}
	for _, i := range all.Items {
		names[i.Key] = i.Name
	}
	if names[kd] != dallas || names[ke] != edge || names[ka] != austin || names["none"] != "Untagged" {
		t.Errorf("names %v", names)
	}
	if !slices.ContainsFunc(all.Notes, func(n string) bool {
		return strings.Contains(n, "more than one tag") && strings.Contains(n, "more than the total")
	}) {
		t.Errorf("a service in several tag rows is counted in each and the report says so: %v", all.Notes)
	}
	var plain availResp
	r.get("/api/v1/reports/availability?groupBy=service&"+week, "", &plain)
	if all.Totals.Count != plain.Totals.Count {
		t.Errorf("the totals count every service once: %d vs %d", all.Totals.Count, plain.Totals.Count)
	}
	sum := 0
	for _, n := range got {
		sum += n
	}
	if sum <= all.Totals.Count {
		t.Errorf("the rows add up to more than the total (%d rows vs %d): devices count in every tag", sum, all.Totals.Count)
	}

	// With a filter only its tags are rows, and only services that have a device with them are counted.
	var d availResp
	if code, _ := r.get("/api/v1/reports/availability?groupBy=deviceTag&"+week+"&deviceTag="+strings.ToUpper(dallas), "", &d); code != 200 {
		t.Fatal(code)
	}
	if rows := d.rows(); len(rows) != 1 || rows[kd] != 2 || d.Totals.Count != 2 {
		t.Errorf("Dallas only (the filter is case-insensitive; Edge is not a row although the device carries it): %v totals %d", rows, d.Totals.Count)
	}
	var both availResp
	r.get("/api/v1/reports/availability?groupBy=deviceTag&"+week+"&deviceTag="+dallas+"&deviceTag="+strings.ToUpper(austin), "", &both)
	if rows := both.rows(); len(rows) != 2 || both.Totals.Count != 3 {
		t.Errorf("Dallas and Austin: %v totals %d (the spanning service once)", rows, both.Totals.Count)
	}
	var none availResp
	r.get("/api/v1/reports/availability?groupBy=deviceTag&"+week+"&deviceTag=none", "", &none)
	if _, ok := none.rows()["none"]; !ok || len(none.rows()) != 1 {
		t.Errorf("none: only the Untagged row: %v", none.rows())
	}
	var unknown availResp
	if code, body := r.get("/api/v1/reports/availability?groupBy=deviceTag&"+week+"&deviceTag=Houston-"+r.tag, "", &unknown); code != 200 || len(unknown.Items) != 0 || unknown.Totals.Count != 0 {
		t.Errorf("an unknown tag is not an error and matches nothing: %d %s", code, body)
	}

	// Filtering by service, device and the other reports.
	var byService availResp
	r.get("/api/v1/reports/availability?groupBy=service&"+week+"&deviceTag="+austin, "", &byService)
	if ids := byService.serviceIDs(); !slices.Equal(ids, sorted(w.sB, w.sS)) {
		t.Errorf("Austin services: %v", ids)
	}
	var byDevice availResp
	r.get("/api/v1/reports/availability?groupBy=vdcm&"+week+"&deviceTag="+dallas, "", &byDevice)
	if len(byDevice.Items) != 1 || byDevice.Items[0].VDCMID != w.vA {
		t.Errorf("Dallas devices: %+v", byDevice.Items)
	}
	for _, p := range []string{"/api/v1/reports/top-offenders?", "/api/v1/reports/failovers?", "/api/v1/reports/availability.csv?groupBy=deviceTag&"} {
		if code, body := r.get(p+week+"&deviceTag="+dallas, "", nil); code != 200 {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
	if code, _ := r.get("/api/v1/reports/availability?groupBy=location&"+week, "", nil); code != 400 {
		t.Errorf("groupBy=location is gone: %d", code)
	}
	if code, _ := r.get("/api/v1/reports/availability?groupBy=floor&"+week, "", nil); code != 400 {
		t.Errorf("unknown groupBy: %d", code)
	}
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}
