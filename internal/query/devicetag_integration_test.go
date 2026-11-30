//go:build integration

package query

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// tagEnv is a small world with two tags and a device without one:
//
//	Dallas: d1, d2 (d2 spells the tag in another case)     Austin: d3     Empty: no device     (untagged): d4
//	S1 on d1 (ALARM, tag premium)       S2 on d3 (WARNING)      S3 on d2 + d3 (OK, spans both, tags Premium and lab)
//	S4 on d4 (ALARM)
//	alarms: aD on d1, aB on d3, aN on d4 (all open), aX cleared on d1
//	incidents: I1 root aD affects S1;  I2 root aB affects S3 (so it reaches Dallas through S3);  I3 root aN affects S4
type tagEnv struct {
	t    *testing.T
	pool *pgxpool.Pool
	mux  *http.ServeMux
	tag  string

	dallas, austin, empty string            // tags (unique per run)
	dev                   map[string]string // d1..d4 -> id
	svc                   map[string]string // S1..S4 -> id
	alarm                 map[string]string // aD aB aN aX -> id
	inc                   map[string]string // I1..I3 -> id
}

func newTagEnv(t *testing.T) *tagEnv {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	e := &tagEnv{t: t, pool: pool, tag: hex.EncodeToString(b), dev: map[string]string{},
		svc: map[string]string{}, alarm: map[string]string{}, inc: map[string]string{}}
	e.dallas, e.austin, e.empty = "Dallas-"+e.tag, "Austin-"+e.tag, "Empty-"+e.tag
	mux := http.NewServeMux()
	(&Handlers{Pool: pool, Auth: fakeGuard{}, Clock: clock.Real{}}).Register(mux)
	e.mux = mux

	id := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	t.Cleanup(func() {
		for _, sid := range e.svc {
			_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, sid)
		}
		for _, iid := range e.inc {
			_, _ = pool.Exec(ctx, `DELETE FROM incident WHERE id::text=$1`, iid)
		}
		for _, did := range e.dev {
			_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, did)
		}
	})
	dev := func(key, host string, tags ...string) {
		tags = append([]string{}, tags...) // the column is NOT NULL: no tags is {}, not NULL
		e.dev[key] = id(`INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, health, tags) VALUES ($1,$2,8443,'up','OK',$3) RETURNING id::text`,
			key+"-"+e.tag, fmt.Sprintf("10.253.%d.%d", b[0], b[1])+host, tags)
	}
	dev("d1", "1", e.dallas, "edge-"+e.tag)
	dev("d2", "2", strings.ToUpper(e.dallas)) // the same tag in another case
	dev("d3", "3", e.austin)
	dev("d4", "4")
	ent := map[string]string{}
	for k, did := range e.dev {
		ent[k] = id(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'source',$2,$3) RETURNING id::text`, did, "n-"+k, "Src "+k)
	}
	svc := func(key, health, channel string, tags []string, members ...string) {
		e.svc[key] = id(`INSERT INTO service (name, health, channel_id, tags, anchor_key) VALUES ($1,$2,$3,$4,$5) RETURNING id::text`,
			key+"-"+e.tag, health, channel, tags, e.dev["d1"]+":tag-"+key)
		for _, m := range members {
			exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, e.svc[key], ent[m])
		}
	}
	svc("S1", "ALARM", "chan-"+e.tag, []string{"premium"}, "d1")
	svc("S2", "WARNING", "chan-"+e.tag, []string{}, "d3")
	svc("S3", "OK", "", []string{"Premium", "lab"}, "d2", "d3")
	svc("S4", "ALARM", "", []string{}, "d4")
	now := time.Now()
	alarm := func(key, dkey, state string) {
		var cleared any
		if state == "cleared" {
			cleared = now.Add(-time.Minute)
		}
		e.alarm[key] = id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, cleared_at, state)
			VALUES ($1::uuid,'vdcm',$2,$3,'major',$4::uuid,$5,$6,$7) RETURNING id::text`,
			e.dev[dkey], "k-"+key+"-"+e.tag, "Alarm "+key, ent[dkey], now.Add(-time.Hour), cleared, state)
		if state != "cleared" {
			exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid,$2,'raised','history')`, e.alarm[key], now.Add(-time.Minute))
		}
	}
	alarm("aD", "d1", "open")
	alarm("aB", "d3", "open")
	alarm("aN", "d4", "open")
	alarm("aX", "d1", "cleared")
	alarm("aE", "d2", "open")
	inc := func(key, root string, services ...string) {
		e.inc[key] = id(`INSERT INTO incident (title, severity, state, opened_at, root_alarm_id) VALUES ($1,'major','open',$2,$3::uuid) RETURNING id::text`,
			"Inc "+key+"-"+e.tag, now.Add(-30*time.Minute), e.alarm[root])
		for _, s := range services {
			exec(`INSERT INTO incident_service (incident_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, e.inc[key], e.svc[s])
		}
		exec(`UPDATE alarm SET incident_id=$1::uuid, role='root' WHERE id=$2::uuid`, e.inc[key], e.alarm[root])
	}
	inc("I1", "aD", "S1")
	inc("I2", "aB", "S3")
	inc("I3", "aN", "S4")
	return e
}

func (e *tagEnv) req(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, rdr)
	r.Header.Set("X-Test-Role", "operator")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	return rec.Code, rec.Body.Bytes()
}

func (e *tagEnv) get(path string, out any) int {
	e.t.Helper()
	code, body := e.req("GET", path, nil)
	if out != nil && code == 200 {
		if err := json.Unmarshal(body, out); err != nil {
			e.t.Fatalf("%s: %v\n%s", path, err, body)
		}
	}
	return code
}

// q builds a query string from repeated deviceTag values.
func q(vals ...string) string {
	var p []string
	for _, v := range vals {
		p = append(p, "deviceTag="+strings.ReplaceAll(v, " ", "%20"))
	}
	return strings.Join(p, "&")
}

// names maps ids back to the keys of the world (S1, aD, I2 ...) and keeps only those of this run, sorted.
func (e *tagEnv) keys(ids []string, of map[string]string) string {
	rev := map[string]string{}
	for k, v := range of {
		rev[v] = k
	}
	var out []string
	for _, id := range ids {
		if k, ok := rev[id]; ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

type svcPage struct {
	Items []struct {
		ID         string
		DeviceTags []string
		VDCMs      []struct {
			Name string
			Tags []string
		}
	}
	Total int
}

func (p svcPage) ids() []string {
	var out []string
	for _, i := range p.Items {
		out = append(out, i.ID)
	}
	return out
}

func TestServicesDeviceTagFilter(t *testing.T) {
	e := newTagEnv(t)
	check := func(query, want string) {
		t.Helper()
		var p svcPage
		if code := e.get("/api/v1/services?limit=500&"+query, &p); code != 200 {
			t.Fatalf("%s: %d", query, code)
		}
		if got := e.keys(p.ids(), e.svc); got != want {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
	check(q(e.dallas), "S1,S3")                           // S3 has a device (d2) with the tag, spelt in another case
	check(q(strings.ToUpper(e.dallas)), "S1,S3")          // any case
	check(q("  "+strings.ToLower(e.dallas)+" "), "S1,S3") // trimmed
	check(q(e.austin), "S2,S3")                           // ... and one with Austin: a service spanning two tags is in both
	check(q("edge-"+e.tag), "S1")                         // a second tag of d1
	check(q(e.dallas, e.austin), "S1,S2,S3")              // values are ORed, and S3 is listed once
	check(q(e.empty), "")                                 // a tag no device carries: nothing, and not an error
	check(q(e.dallas)+"&state=ALARM", "S1")               // combined with the other filters
	check(q(e.dallas)+"&tag=premium", "S1,S3")            // the SERVICE tag filter is another thing, case-insensitive
	check("tag=PREMIUM", "S1,S3")                         // ... also without a device tag
	check("tag=lab", "S3")                                // exact tag
	check("tag=lab&tag=premium&"+q(e.austin), "S3")       // several service tags are ORed, then narrowed by device tag
	check("tag=none-such&"+q(e.dallas), "")               // no match
	check("tag=%20Lab%20", "S3")                          // trimmed
	check("location="+e.dallas, "S1,S2,S3,S4")            // the old parameter is gone: it filters nothing
	var none svcPage
	e.get("/api/v1/services?limit=500&"+q("none"), &none)
	if got := e.keys(none.ids(), e.svc); got != "S4" {
		t.Errorf("none: %q, want S4 (other tests' services may be listed too)", got)
	}
	var both svcPage
	e.get("/api/v1/services?limit=500&"+q("none", e.austin), &both)
	if got := e.keys(both.ids(), e.svc); got != "S2,S3,S4" {
		t.Errorf("none + Austin: %q", got)
	}

	// The full service health counts: S3 is shown under Dallas with the devices and tags of both.
	var dp svcPage
	e.get("/api/v1/services?"+q(e.dallas), &dp)
	for _, it := range dp.Items {
		if it.ID != e.svc["S3"] {
			continue
		}
		if !slices.Equal(it.DeviceTags, []string{e.austin, strings.ToUpper(e.dallas)}) {
			t.Errorf("S3 deviceTags %v: the sorted, de-duplicated union (d2 spells Dallas in capitals, and S3 has no other spelling)", it.DeviceTags)
		}
		if len(it.VDCMs) != 2 || len(it.VDCMs[0].Tags) == 0 || len(it.VDCMs[1].Tags) == 0 {
			t.Errorf("each device carries its tags: %+v", it.VDCMs)
		}
	}
}

func TestUnknownDeviceTagMatchesNothingAndIsNotAnError(t *testing.T) {
	e := newTagEnv(t)
	for _, p := range []string{"/api/v1/services?limit=500", "/api/v1/services?group=channel", "/api/v1/alarms?state=all", "/api/v1/incidents?state=all"} {
		var page struct {
			Items []json.RawMessage
			Total int
		}
		if code := e.get(p+"&"+q("Houston-"+e.tag), &page); code != 200 || len(page.Items) != 0 || page.Total != 0 {
			t.Errorf("%s: %d %d items total %d, want 200 and nothing", p, code, len(page.Items), page.Total)
		}
		if code := e.get(p+"&"+q("Houston-"+e.tag, e.austin), &page); code != 200 || len(page.Items) == 0 {
			t.Errorf("%s: an unknown tag next to a known one still selects the known one: %d %d", p, code, len(page.Items))
		}
	}
	var ov struct {
		Services map[string]int
		VDCMs    map[string]int `json:"vdcms"`
		Alarms   map[string]int
	}
	if code := e.get("/api/v1/overview?"+q("Houston-"+e.tag), &ov); code != 200 || ov.Services["total"] != 0 || ov.VDCMs["total"] != 0 || ov.Alarms["open"] != 0 {
		t.Errorf("overview of an unknown tag: %d %+v", code, ov)
	}
	// Too many values are the only 400.
	var many []string
	for i := 0; i < 51; i++ {
		many = append(many, fmt.Sprintf("t%d", i))
	}
	if code, body := e.req("GET", "/api/v1/alarms?"+q(many...), nil); code != 400 || !strings.Contains(string(body), "deviceTag") {
		t.Errorf("too many values: %d %s", code, body)
	}
}

type chanGroup struct {
	Key        string
	Count      int
	DeviceTags []string
	Services   []struct{ ID string }
}

type chanPage struct {
	Items []chanGroup
	Total int
}

// instances finds the group that holds S1 or S2 and returns its count, device tags and the S1/S2 instances in it.
func (e *tagEnv) instances(p chanPage) (count int, locs, ids []string) {
	for _, g := range p.Items {
		for _, s := range g.Services {
			if s.ID == e.svc["S1"] || s.ID == e.svc["S2"] {
				ids = append(ids, s.ID)
			}
		}
		if len(ids) > 0 {
			count = g.Count
			locs = g.DeviceTags
			return
		}
	}
	return
}

func TestServicesGroupedByChannelRespectDeviceTag(t *testing.T) {
	e := newTagEnv(t)
	// S1 (Dallas) and S2 (Austin) are two instances of one channel. S1's device also carries an edge tag.
	var all, dallas chanPage
	if code := e.get("/api/v1/services?group=channel&limit=500", &all); code != 200 {
		t.Fatal(code)
	}
	if code := e.get("/api/v1/services?group=channel&limit=500&"+q(e.dallas), &dallas); code != 200 {
		t.Fatal(code)
	}
	if c, locs, ids := e.instances(all); c != 2 || len(ids) != 2 || !slices.Equal(locs, []string{e.austin, e.dallas, "edge-" + e.tag}) {
		t.Errorf("unfiltered: the channel has both instances: %d %v %v", c, locs, ids)
	}
	if c, locs, ids := e.instances(dallas); c != 1 || len(ids) != 1 || ids[0] != e.svc["S1"] || !slices.Equal(locs, []string{e.dallas, "edge-" + e.tag}) {
		t.Errorf("Dallas: only the instance on a Dallas device is counted: %d %v %v", c, locs, ids)
	}
}

func TestAlarmsDeviceTagFilter(t *testing.T) {
	e := newTagEnv(t)
	check := func(query, want string) {
		t.Helper()
		var p struct {
			Items []struct {
				ID         string
				DeviceTags []string
			}
			Total int
		}
		if code := e.get("/api/v1/alarms?limit=500&"+query, &p); code != 200 {
			t.Fatalf("%s: %d", query, code)
		}
		var ids []string
		for _, i := range p.Items {
			ids = append(ids, i.ID)
		}
		if got := e.keys(ids, e.alarm); got != want {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
		if strings.Contains(query, "deviceTag=") && !strings.Contains(query, "none") && p.Total != len(p.Items) {
			t.Errorf("%s: total %d for %d items", query, p.Total, len(p.Items))
		}
		for _, i := range p.Items {
			if i.ID == e.alarm["aD"] && !slices.Equal(i.DeviceTags, []string{e.dallas, "edge-" + e.tag}) {
				t.Errorf("an alarm names its device's tags: %+v", i.DeviceTags)
			}
		}
	}
	check(q(e.dallas), "aD,aE") // aE is on d2, whose tag differs in case only
	check(q(e.dallas)+"&state=all", "aD,aE,aX")
	check(q(e.austin), "aB")
	check(q(e.dallas, e.austin), "aB,aD,aE")
	check(q(strings.ToUpper(e.austin), "edge-"+e.tag), "aB,aD")
	check(q(e.empty), "")
	check(q("none"), "aN")
	check(q("NONE", e.austin), "aB,aN")
	check(q(e.dallas)+"&severity=critical", "")

	var one struct {
		DeviceTags []string
		Alarm      struct{ DeviceTags []string }
	}
	if code := e.get("/api/v1/alarms/"+e.alarm["aB"], &one); code != 200 || !slices.Equal(one.DeviceTags, []string{e.austin}) || len(one.Alarm.DeviceTags) != 1 {
		t.Errorf("alarm detail: %d %+v", code, one)
	}
	_, raw := e.req("GET", "/api/v1/alarms/"+e.alarm["aN"], nil)
	if !strings.Contains(string(raw), `"deviceTags":[]`) || strings.Contains(string(raw), `"locations"`) {
		t.Errorf("an alarm of an untagged device has deviceTags: [] and no locations: %s", raw)
	}
}

func TestIncidentsDeviceTagFilter(t *testing.T) {
	e := newTagEnv(t)
	// List items carry deviceTags too (one batched query for the page): I1 is on d1, I2 spans d3 and d2, I3 is untagged.
	var list struct {
		Items []struct {
			ID         string
			DeviceTags []string
		}
	}
	if code := e.get("/api/v1/incidents?limit=500", &list); code != 200 {
		t.Fatal(code)
	}
	wantTags := map[string][]string{
		e.inc["I1"]: {e.dallas, "edge-" + e.tag},
		e.inc["I2"]: {e.austin, strings.ToUpper(e.dallas)},
		e.inc["I3"]: {},
	}
	seen := 0
	for _, it := range list.Items {
		if w, ok := wantTags[it.ID]; ok {
			seen++
			if it.DeviceTags == nil || !slices.Equal(it.DeviceTags, w) {
				t.Errorf("incident %s deviceTags %#v, want %v", it.ID, it.DeviceTags, w)
			}
		}
	}
	if seen != 3 {
		t.Errorf("saw %d of our 3 incidents", seen)
	}

	check := func(query, want string) {
		t.Helper()
		var p struct {
			Items []struct{ ID string }
			Total int
		}
		if code := e.get("/api/v1/incidents?limit=500&"+query, &p); code != 200 {
			t.Fatalf("%s: %d", query, code)
		}
		var ids []string
		for _, i := range p.Items {
			ids = append(ids, i.ID)
		}
		if got := e.keys(ids, e.inc); got != want {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
	check(q(e.dallas), "I1,I2") // I2's root is on an Austin device, but it affects S3, which runs on a Dallas device
	check(q(e.austin), "I2")
	check(q(e.dallas, e.austin), "I1,I2")
	check(q("none"), "I3")
	check(q(e.empty), "")
	check(q(e.dallas)+"&q=Inc", "I1,I2") // with the text search, which joins the root alarm

	var d struct{ DeviceTags []string }
	if code := e.get("/api/v1/incidents/"+e.inc["I2"], &d); code != 200 {
		t.Fatal(code)
	}
	if !slices.Equal(d.DeviceTags, []string{e.austin, strings.ToUpper(e.dallas)}) {
		t.Errorf("I2 spans both tags: %v", d.DeviceTags)
	}
	d.DeviceTags = nil
	_, raw := e.req("GET", "/api/v1/incidents/"+e.inc["I3"], nil)
	if !strings.Contains(string(raw), `"deviceTags":[]`) || strings.Contains(string(raw), `"locations"`) {
		t.Errorf("I3 is untagged: %s", raw)
	}
}

func TestServiceDetailHasDeviceTags(t *testing.T) {
	e := newTagEnv(t)
	var d struct {
		DeviceTags []string
		Service    struct{ DeviceTags []string }
	}
	if code := e.get("/api/v1/services/"+e.svc["S3"], &d); code != 200 {
		t.Fatal(code)
	}
	if !slices.Equal(d.DeviceTags, []string{e.austin, strings.ToUpper(e.dallas)}) || !slices.Equal(d.Service.DeviceTags, d.DeviceTags) {
		t.Errorf("%+v", d)
	}
}

func TestOverviewDeviceTagFilter(t *testing.T) {
	e := newTagEnv(t)
	type ov struct {
		Services  map[string]int
		VDCMs     map[string]int `json:"vdcms"`
		Alarms    map[string]int
		Unhealthy struct {
			Items  []struct{ ID string }
			Total  int
			Groups []struct{ Lead struct{ ID string } }
		}
		Activity []struct {
			AlarmID string
			VDCMID  string
		}
	}
	var dallas, austin, empty, all ov
	for tag, dst := range map[string]*ov{e.dallas: &dallas, e.austin: &austin, e.empty: &empty} {
		if code := e.get("/api/v1/overview?"+q(tag), dst); code != 200 {
			t.Fatalf("%s: %d", tag, code)
		}
	}
	// Dallas: S1 (ALARM) and S3 (OK); two devices; two open alarms (aD, aE).
	if dallas.Services["total"] != 2 || dallas.Services["ALARM"] != 1 || dallas.Services["OK"] != 1 || dallas.Services["WARNING"] != 0 {
		t.Errorf("Dallas services %v", dallas.Services)
	}
	if dallas.VDCMs["total"] != 2 || dallas.Alarms["open"] != 2 {
		t.Errorf("Dallas devices %v alarms %v", dallas.VDCMs, dallas.Alarms)
	}
	if got := e.keys(itemIDs(dallas.Unhealthy.Items), e.svc); got != "S1" || dallas.Unhealthy.Total != 1 {
		t.Errorf("Dallas unhealthy %q total %d", got, dallas.Unhealthy.Total)
	}
	if len(dallas.Unhealthy.Groups) != 1 || dallas.Unhealthy.Groups[0].Lead.ID != e.svc["S1"] {
		t.Errorf("Dallas groups %+v", dallas.Unhealthy.Groups)
	}
	for _, a := range dallas.Activity {
		if a.AlarmID == e.alarm["aB"] || a.AlarmID == e.alarm["aN"] {
			t.Errorf("activity of another place in Dallas: %+v", a)
		}
	}
	if !slices.ContainsFunc(dallas.Activity, func(a struct{ AlarmID, VDCMID string }) bool { return a.AlarmID == e.alarm["aD"] }) {
		t.Errorf("the alarm of Dallas is in its activity: %+v", dallas.Activity)
	}
	// Austin: S2 (WARNING) and S3 (OK; shown with its full health although only d3 is in Austin).
	if austin.Services["total"] != 2 || austin.Services["WARNING"] != 1 || austin.Services["OK"] != 1 || austin.VDCMs["total"] != 1 || austin.Alarms["open"] != 1 {
		t.Errorf("Austin %+v", austin)
	}
	// S3 counts for both tags: the per-tag counts add up to more than the whole.
	if dallas.Services["total"]+austin.Services["total"] <= 3 {
		t.Error("expected overlap")
	}
	if empty.Services["total"] != 0 || empty.VDCMs["total"] != 0 || empty.Alarms["open"] != 0 || len(empty.Unhealthy.Items) != 0 || len(empty.Activity) != 0 {
		t.Errorf("an unused tag shows nothing: %+v", empty)
	}
	// Without the filter everything of this run is counted.
	e.get("/api/v1/overview", &all)
	if all.Services["total"] < 4 || all.Alarms["open"] < 4 {
		t.Errorf("unfiltered %+v", all)
	}
}

func itemIDs(items []struct{ ID string }) []string {
	var out []string
	for _, i := range items {
		out = append(out, i.ID)
	}
	return out
}

func TestAckMatchingHonoursTheDeviceTag(t *testing.T) {
	e := newTagEnv(t)
	code, body := e.req("POST", "/api/v1/alarms/ack-matching", map[string]any{"filter": map[string][]string{"deviceTag": {e.dallas}, "state": {"open"}}, "dryRun": true})
	var dry struct {
		Matching int
		Sample   []struct{ ID string }
	}
	_ = json.Unmarshal(body, &dry)
	if code != 200 || dry.Matching != 2 || len(dry.Sample) != 2 {
		t.Fatalf("a bulk acknowledge under Dallas reaches only the alarms of those devices (aD and aE): %d %s", code, body)
	}
	for _, s := range dry.Sample {
		if s.ID != e.alarm["aD"] && s.ID != e.alarm["aE"] {
			t.Errorf("an alarm outside the tag: %s", body)
		}
	}
	code, body = e.req("POST", "/api/v1/incidents/ack-matching", map[string]any{"filter": map[string][]string{"deviceTag": {e.austin}}, "dryRun": true})
	_ = json.Unmarshal(body, &dry)
	if code != 200 || dry.Matching != 1 || dry.Sample[0].ID != e.inc["I2"] {
		t.Fatalf("incidents: %d %s", code, body)
	}
	code, body = e.req("POST", "/api/v1/alarms/ack-matching", map[string]any{"filter": map[string][]string{"deviceTag": {"Houston-" + e.tag}}, "dryRun": true})
	_ = json.Unmarshal(body, &dry)
	if code != 200 || dry.Matching != 0 {
		t.Errorf("an unknown tag matches nothing and acknowledges nothing: %d %s", code, body)
	}
	if code, _ := e.req("POST", "/api/v1/alarms/ack-matching", map[string]any{"filter": map[string][]string{"location": {e.dallas}}, "dryRun": true}); code != 422 {
		t.Errorf("the old location filter is not a filter any more: %d", code)
	}
}

// The filtered queries stay index-friendly: with 10,000 services and 200 devices (an eighth of the services on
// devices with the tag) the filtered pages come back quickly. EXPLAIN shows the plan if this ever gets slow.
func TestDeviceTagFilterAtScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	e := newTagEnv(t)
	ctx := context.Background()
	big := "Big-" + e.tag
	t.Cleanup(func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, "scale-"+e.tag+":%")
		_, _ = e.pool.Exec(ctx, `DELETE FROM vdcm WHERE name LIKE $1`, "scale-"+e.tag+"-%")
	})
	// 200 devices, 25 of them with the tag; 50 entities each; 10,000 services of one entity each.
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO vdcm (name, mgmt_host, rest_port, tags)
		SELECT 'scale-'||$1||'-'||g, '10.'||(g/250)||'.'||(g%250)||'.1', 8443, CASE WHEN g < 25 THEN ARRAY[$2] ELSE '{}'::text[] END FROM generate_series(0,199) g`, e.tag, big); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO entity (vdcm_id, kind, native_id, name)
		SELECT v.id, 'source', 'e'||g, 'e'||g FROM vdcm v CROSS JOIN generate_series(1,50) g WHERE v.name LIKE 'scale-'||$1||'-%'`, e.tag); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO service (name, health, anchor_key)
		SELECT 'svc-'||g||'-'||$1, CASE WHEN g % 20 = 0 THEN 'ALARM' ELSE 'OK' END, 'scale-'||$1||':'||g FROM generate_series(1,10000) g`, e.tag); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO service_member (service_id, entity_id)
		SELECT s.id, x.id FROM (SELECT id, row_number() OVER (ORDER BY name) rn FROM service WHERE anchor_key LIKE 'scale-'||$1||':%') s
		JOIN (SELECT id, row_number() OVER (ORDER BY id) rn FROM entity e WHERE e.vdcm_id IN (SELECT id FROM vdcm WHERE name LIKE 'scale-'||$1||'-%')) x
		  ON x.rn = s.rn`, e.tag); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `ANALYZE service; ANALYZE service_member; ANALYZE entity; ANALYZE vdcm`); err != nil {
		t.Fatal(err)
	}
	name := big
	for _, p := range []string{"/api/v1/services?" + q(name), "/api/v1/services?group=channel&" + q(name), "/api/v1/overview?" + q(name), "/api/v1/alarms?" + q(name), "/api/v1/incidents?" + q(name)} {
		start := time.Now()
		if code := e.get(p, nil); code != 200 {
			t.Fatalf("%s: %d", p, code)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s took %v", p, d)
		} else {
			t.Logf("%s: %v", p, d.Round(time.Millisecond))
		}
	}
}
