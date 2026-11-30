//go:build integration

package search

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func titles(r Response, kind string) string {
	g := group(r, kind)
	if g == nil {
		return ""
	}
	var out []string
	for _, i := range g.Items {
		out = append(out, i.Title)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func TestSearchRespectsTheDeviceTagFilter(t *testing.T) {
	e := setup(t)
	row := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := e.pool.QueryRow(t.Context(), sql, args...).Scan(&id); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
		return id
	}
	t.Cleanup(func() { e.exec(`TRUNCATE vdcm, service CASCADE`) })

	vA := row(`INSERT INTO vdcm (name, mgmt_host, tags) VALUES ('zq9 alpha','10.8.0.1','{Dallas,edge}') RETURNING id::text`)
	vB := row(`INSERT INTO vdcm (name, mgmt_host, tags) VALUES ('zq9 beta','10.8.0.2','{Austin}') RETURNING id::text`)
	row(`INSERT INTO vdcm (name, mgmt_host) VALUES ('zq9 gamma','10.8.0.3') RETURNING id::text`)
	eA := row(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1::uuid,'source','a','','{"sender":"zq9-dallas-sender"}') RETURNING id::text`, vA)
	eB := row(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1::uuid,'source','b','','{"sender":"zq9-austin-sender"}') RETURNING id::text`, vB)
	svc := func(name string, members ...string) {
		sid := row(`INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name)
		for _, m := range members {
			e.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, sid, m)
		}
	}
	svc("zq9 svc dallas", eA)
	svc("zq9 svc austin", eB)
	svc("zq9 svc span", eA, eB) // runs on devices with different tags
	svc("zq9 svc loose")        // no device at all
	now := time.Now()
	for _, a := range []struct{ name, vdcm string }{{"zq9 alarm dallas", vA}, {"zq9 alarm austin", vB}} {
		e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, state) VALUES ($1::uuid,'vdcm',$2,$3,'major',$4,'open')`,
			a.vdcm, a.name, a.name, now)
	}

	var all Response
	if code := e.get("zq9", "", &all); code != 200 || all.Filtered || len(all.DeviceTags) != 0 {
		t.Fatalf("unfiltered: %d filtered=%v", code, all.Filtered)
	}
	if titles(all, "service") != "zq9 svc austin,zq9 svc dallas,zq9 svc loose,zq9 svc span" || titles(all, "vdcm") != "zq9 alpha,zq9 beta,zq9 gamma" {
		t.Fatalf("unfiltered results: %+v", all.Groups)
	}

	for _, c := range []struct {
		extra                              string
		svcs, vdcms, addrs, alarms, labels string
	}{
		{"&deviceTag=dallas", "zq9 svc dallas,zq9 svc span", "zq9 alpha", "zq9-dallas-sender", "zq9 alarm dallas", "dallas"},
		{"&deviceTag=AUSTIN", "zq9 svc austin,zq9 svc span", "zq9 beta", "zq9-austin-sender", "zq9 alarm austin", "AUSTIN"},
		{"&deviceTag=%20Edge%20", "zq9 svc dallas,zq9 svc span", "zq9 alpha", "zq9-dallas-sender", "zq9 alarm dallas", "Edge"},
		{"&deviceTag=Dallas&deviceTag=Austin", "zq9 svc austin,zq9 svc dallas,zq9 svc span", "zq9 alpha,zq9 beta", "zq9-austin-sender,zq9-dallas-sender", "zq9 alarm austin,zq9 alarm dallas", "Austin,Dallas"},
		{"&deviceTag=none", "", "zq9 gamma", "", "", "none"},
		{"&deviceTag=Empty", "", "", "", "", "Empty"},
	} {
		var r Response
		if code := e.get("zq9", c.extra, &r); code != 200 {
			t.Fatalf("%s: %d", c.extra, code)
		}
		if !r.Filtered || strings.Join(r.DeviceTags, ",") != c.labels {
			t.Errorf("%s: filtered=%v deviceTags=%v", c.extra, r.Filtered, r.DeviceTags)
		}
		for kind, want := range map[string]string{"service": c.svcs, "vdcm": c.vdcms, "address": c.addrs, "alarm": c.alarms} {
			if got := titles(r, kind); got != want {
				t.Errorf("%s: %s = %q, want %q", c.extra, kind, got, want)
			}
		}
	}

	var r Response
	if code := e.get("zq9", "&deviceTag=Houston", &r); code != 200 || !r.Filtered || len(r.Groups) != 0 {
		t.Errorf("an unknown tag is not an error and finds nothing: %d %+v", code, r)
	}
	if code := e.get("zq9", "&location=Dallas", &r); code != 200 || r.Filtered {
		t.Errorf("the old location parameter filters nothing: %d filtered=%v", code, r.Filtered)
	}
	// A query that is too short is not searched, but still says it is filtered, so the UI can show the chip.
	var short Response
	if code := e.get("z", "&deviceTag=Dallas", &short); code != 200 || !short.Filtered || len(short.Groups) != 0 {
		t.Errorf("short query: %d %+v", code, short)
	}
}
