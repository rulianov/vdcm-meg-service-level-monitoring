//go:build integration

package query

import (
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

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

type fakeGuard struct{}

func (fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "t", Role: role})))
	})
}

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	mux  *http.ServeMux
	id   string
	tag  string
}

func (e *env) get(path string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s: %v\n%s", path, err, rec.Body)
		}
	}
	return rec.Code
}

func setup(t *testing.T) *env {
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
	tag := hex.EncodeToString(b)
	clk := clock.NewFake(time.Now())
	var vid string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, health) VALUES ($1,$2,8443,'up','OK') RETURNING id::text`,
		"q-"+tag, fmt.Sprintf("10.254.%d.%d", b[0], b[1])).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, vid+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, vid)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid)
	})

	ent := func(k vdcm.Kind, id, name, proto string, attrs map[string]any) vdcm.Entity {
		return vdcm.Entity{Kind: k, NativeID: id, Name: name, Protocol: proto, SwRef: "1-0-" + id + "--", Attrs: attrs}
	}
	var es []vdcm.Entity
	var ed []vdcm.Edge
	ref := func(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }
	// Six pass-through services, one source TS each.
	for i := 1; i <= 6; i++ {
		n := fmt.Sprint(i)
		es = append(es,
			ent(vdcm.KindSource, "s"+n, "", "UDP", map[string]any{"metricTS": "233.1.1." + n + ":50000"}),
			ent(vdcm.KindInputService, "i"+n, "Channel "+n, "", nil),
			ent(vdcm.KindOutputTS, "t"+n, "", "UDP", nil),
			ent(vdcm.KindOutputService, "o"+n, "Channel "+n, "", nil))
		ed = append(ed,
			vdcm.Edge{From: ref(vdcm.KindSource, "s"+n), To: ref(vdcm.KindInputService, "i"+n), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: ref(vdcm.KindOutputTS, "t"+n), To: ref(vdcm.KindOutputService, "o"+n), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: ref(vdcm.KindInputService, "i"+n), To: ref(vdcm.KindOutputService, "o"+n), Kind: vdcm.EdgeRoutes})
	}
	app := &discovery.Applier{Pool: pool, Clock: clk}
	if _, err := app.Apply(ctx, vid, vdcm.Inventory{Entities: es, Edges: ed}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&service.Syncer{Pool: pool, Clock: clk}).Sync(ctx, vid); err != nil {
		t.Fatal(err)
	}
	// Alarms: a P1 loss on channel 1's source, a P2 on channel 2's output, a node alarm.
	ing := &alarm.Ingestor{Pool: pool, Clock: clk, Params: alarm.NoSoak{}}
	mk := func(text string, typeID, ts int, sev string) vdcm.RawAlarm {
		return vdcm.RawAlarm{App: "XGRESS", Text: text, TypeID: typeID, Board: 1, Port: 0, TSRef: int64(ts), Sub1: 65535, Sub2: 65535,
			Severity: sev, Status: "Open", Subject: "subject " + text}
	}
	// sw_ref of source s1 is "1-0-s1--" in this synthetic data: bind through the TS label instead.
	a1 := mk("TS Loss", 55, 1, "Major")
	a1.Detail = map[string][]string{"TS": {"233.1.1.1:50000"}}
	a1.TSRef, a1.Sub1 = 4294967295, 65535
	a2 := mk("PTS Error", 933, 2, "Warning")
	a2.Detail = map[string][]string{"TS": {"233.1.1.2:50000"}}
	a2.TSRef = 4294967295
	node := vdcm.RawAlarm{App: "Node", Text: "Licensing Warning", TypeID: 847, Board: 0, Port: 65535, TSRef: 4294967295, Sub1: 65535, Sub2: 65535, Severity: "Warning", Status: "Open"}
	if res, err := ing.ReconcileOpen(ctx, vid, []vdcm.RawAlarm{a1, a2, node}); err != nil || res.Raised != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := (&service.HealthUpdater{Pool: pool, Clock: clk}).Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&Handlers{Pool: pool, Auth: fakeGuard{}, Clock: clk}).Register(mux)
	return &env{t: t, pool: pool, mux: mux, id: vid, tag: tag}
}

type svcList struct {
	Items []struct {
		ID, Name, Health string
		Functions        []string
		VDCMs            []struct{ ID, Name string }
		AlarmCount       int
		WorstIssue       *struct {
			Title, Severity string
			Where           struct{ Label, Kind string }
		}
	}
	Total      int
	NextCursor string
}

func TestServicesListFiltersAndOrder(t *testing.T) {
	e := setup(t)
	var all svcList
	if code := e.get("/api/v1/services?vdcmId="+e.id, &all); code != 200 || all.Total != 6 {
		t.Fatalf("%d total=%d", code, all.Total)
	}
	// Worst first: Channel 1 (ALARM), Channel 2 (WARNING), the rest OK.
	if all.Items[0].Name != "Channel 1" || all.Items[0].Health != "ALARM" || all.Items[1].Name != "Channel 2" || all.Items[1].Health != "WARNING" {
		t.Fatalf("%+v", all.Items[:2])
	}
	w := all.Items[0].WorstIssue
	if w == nil || w.Title != "TS Loss" || w.Severity != "critical" || w.Where.Kind != "source" {
		t.Fatalf("the worst issue names the alarm and where it is: %+v", w)
	}
	if all.Items[0].AlarmCount != 1 || all.Items[5].AlarmCount != 0 || all.Items[5].Health != "OK" {
		t.Fatalf("%+v", all.Items[5])
	}
	if len(all.Items[0].VDCMs) != 1 || all.Items[0].VDCMs[0].ID != e.id || !strings.Contains(strings.Join(all.Items[0].Functions, ","), "passthrough") {
		t.Fatalf("%+v", all.Items[0])
	}

	var bad svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&state=ALARM&state=WARNING", &bad)
	if bad.Total != 2 {
		t.Fatalf("state filter: %d", bad.Total)
	}
	var byTS svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&q=233.1.1.4:50000", &byTS)
	if byTS.Total != 1 || byTS.Items[0].Name != "Channel 4" {
		t.Fatalf("search by an address on the path: %+v", byTS)
	}
	var byName svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&q=channel%205", &byName)
	if byName.Total != 1 {
		t.Fatalf("search is case-insensitive: %d", byName.Total)
	}
	var byFn svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&function=transcode", &byFn)
	if byFn.Total != 0 {
		t.Fatalf("%d", byFn.Total)
	}
	var page1, page2 svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&limit=4", &page1)
	if len(page1.Items) != 4 || page1.NextCursor != "4" {
		t.Fatalf("%d %q", len(page1.Items), page1.NextCursor)
	}
	e.get("/api/v1/services?vdcmId="+e.id+"&limit=4&cursor="+page1.NextCursor, &page2)
	if len(page2.Items) != 2 || page2.NextCursor != "" || page2.Items[0].ID == page1.Items[0].ID {
		t.Fatalf("%+v", page2)
	}
	// An injection attempt is just a string.
	if code := e.get("/api/v1/services?q='%3B%20DROP%20TABLE%20service%3B--", nil); code != 200 {
		t.Fatalf("%d", code)
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id, nil); code != 200 {
		t.Fatal("the table must still exist")
	}
}

type groupList struct {
	Items []struct {
		Key, Name, Health string
		Count, AlarmCount int
		Services          []struct{ ID, Name, Health string }
	}
	Total      int
	NextCursor string
}

func TestServicesGroupedByChannel(t *testing.T) {
	e := setup(t)
	var plain groupList
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &plain); code != 200 || plain.Total != 6 || len(plain.Items) != 6 {
		t.Fatalf("%d total=%d items=%d", code, plain.Total, len(plain.Items))
	}
	if g := plain.Items[0]; g.Name != "Channel 1" || g.Health != "ALARM" || g.Count != 1 || g.AlarmCount == 0 {
		t.Fatalf("the alarmed channel comes first: %+v", g)
	}

	// Channels 2 and 3 are the same channel written differently, on two gateways.
	for name, ch := range map[string]string{"Channel 2": "News-HD", "Channel 3": "news hd"} {
		if _, err := e.pool.Exec(context.Background(), `UPDATE service SET channel_id=$1 WHERE name=$2 AND anchor_key LIKE $3`, ch, name, e.id+":%"); err != nil {
			t.Fatal(err)
		}
	}
	var grouped groupList
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &grouped)
	if grouped.Total != 5 || len(grouped.Items) != 5 {
		t.Fatalf("two spellings are one channel: total=%d items=%d", grouped.Total, len(grouped.Items))
	}
	var news *struct {
		Key, Name, Health string
		Count, AlarmCount int
		Services          []struct{ ID, Name, Health string }
	}
	for i := range grouped.Items {
		if grouped.Items[i].Key == "newshd" {
			news = &grouped.Items[i]
		}
	}
	if news == nil || news.Count != 2 || len(news.Services) != 2 || news.Health != "WARNING" || news.Name != "Channel 2" {
		t.Fatalf("both instances sit under the worst one: %+v", news)
	}

	// Paging is by channel: a channel is never split.
	var p1, p2 groupList
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel&limit=3", &p1)
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel&limit=3&cursor="+p1.NextCursor, &p2)
	if len(p1.Items) != 3 || p1.NextCursor != "3" || len(p2.Items) != 2 || p2.NextCursor != "" {
		t.Fatalf("%d %q %d %q", len(p1.Items), p1.NextCursor, len(p2.Items), p2.NextCursor)
	}

	// The filters decide which instances count.
	var warn groupList
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel&state=WARNING", &warn)
	if warn.Total != 1 || warn.Items[0].Count != 1 {
		t.Fatalf("only matching instances are listed: %+v", warn)
	}
}

func TestServicesGroupingFollowsTheSetting(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	mux := http.NewServeMux()
	store := &appsettings.Store{Pool: e.pool}
	(&Handlers{Pool: e.pool, Auth: fakeGuard{}, Clock: clock.Real{}, Settings: store}).Register(mux)
	e.mux = mux
	// Channels 2 and 3 share a Channel ID; channels 4 and 5 share a name but have no Channel ID.
	for _, q := range []struct{ name, ch string }{{"Channel 2", "News-HD"}, {"Channel 3", "news hd"}} {
		if _, err := e.pool.Exec(ctx, `UPDATE service SET channel_id=$1 WHERE name=$2 AND anchor_key LIKE $3`, q.ch, q.name, e.id+":%"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE service SET name='Same' WHERE name IN ('Channel 4','Channel 5') AND anchor_key LIKE $1`, e.id+":%"); err != nil {
		t.Fatal(err)
	}
	totals := func() int {
		var l groupList
		e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &l)
		return l.Total
	}
	for _, c := range []struct {
		groupBy string
		want    int
	}{
		{appsettings.GroupChannelID, 4},     // 6 services: News-HD pair, Same pair, two singles
		{appsettings.GroupChannelIDOnly, 5}, // only the News-HD pair merges
		{appsettings.GroupName, 5},          // only the Same pair merges
		{appsettings.GroupNone, 6},
	} {
		if err := store.SetServices(ctx, appsettings.Services{GroupBy: c.groupBy, NameFrom: appsettings.NameFromService}, "test"); err != nil {
			t.Fatal(err)
		}
		if got := totals(); got != c.want {
			t.Fatalf("groupBy %s: %d channels, want %d", c.groupBy, got, c.want)
		}
	}

	// A group is called by its Channel ID when the setting says so.
	if err := store.SetServices(ctx, appsettings.Services{GroupBy: appsettings.GroupChannelID, NameFrom: appsettings.NameFromChannelID}, "test"); err != nil {
		t.Fatal(err)
	}
	var l groupList
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &l)
	var names []string
	for _, g := range l.Items {
		names = append(names, g.Name)
	}
	if !slices.Contains(names, "News-HD") && !slices.Contains(names, "news hd") {
		t.Fatalf("the group takes its Channel ID as name: %v", names)
	}
	if slices.Contains(names, "Channel 2") {
		t.Fatalf("not the service name: %v", names)
	}

	// Without grouping every row is one service and carries its own name, even with the Channel ID naming still saved.
	if err := store.SetServices(ctx, appsettings.Services{GroupBy: appsettings.GroupNone, NameFrom: appsettings.NameFromChannelID}, "test"); err != nil {
		t.Fatal(err)
	}
	var none groupList
	e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &none)
	names = names[:0]
	for _, g := range none.Items {
		names = append(names, g.Name)
	}
	if !slices.Contains(names, "Channel 2") || !slices.Contains(names, "Channel 3") {
		t.Fatalf("ungrouped rows keep the service name: %v", names)
	}
	if slices.Contains(names, "News-HD") || slices.Contains(names, "news hd") {
		t.Fatalf("no Channel ID as a name without grouping: %v", names)
	}
}

func TestServicesReportTheProtectedFlag(t *testing.T) {
	e := setup(t)
	if _, err := e.pool.Exec(context.Background(), `UPDATE service SET protected = true WHERE name = 'Channel 6' AND anchor_key LIKE $1`, e.id+":%"); err != nil {
		t.Fatal(err)
	}
	var l struct {
		Items []struct {
			Name      string
			Protected bool
		}
	}
	e.get("/api/v1/services?vdcmId="+e.id, &l)
	got := map[string]bool{}
	for _, it := range l.Items {
		got[it.Name] = it.Protected
	}
	if !got["Channel 6"] || got["Channel 1"] {
		t.Fatalf("the list says which services run on a backup: %v", got)
	}
}

func TestOverview(t *testing.T) {
	e := setup(t)
	var ov struct {
		Services  map[string]int
		VDCMs     map[string]int
		Alarms    map[string]int
		Unhealthy struct {
			Items []struct{ Name, Health string }
			Total int
		}
		Activity []struct{ Kind, Text, VDCMID, VDCMName string }
	}
	if code := e.get("/api/v1/overview", &ov); code != 200 {
		t.Fatalf("%d", code)
	}
	if ov.Services["ALARM"] < 1 || ov.Services["WARNING"] < 1 || ov.Services["total"] < 6 {
		t.Fatalf("%+v", ov.Services)
	}
	if ov.Unhealthy.Total < 2 || ov.Unhealthy.Items[0].Health != "ALARM" {
		t.Fatalf("the worst service comes first: %+v", ov.Unhealthy)
	}
	if ov.VDCMs["total"] < 1 || ov.Alarms["open"] < 3 {
		t.Fatalf("%+v %+v", ov.VDCMs, ov.Alarms)
	}
	kinds := map[string]bool{}
	for _, a := range ov.Activity {
		kinds[a.Kind] = true
	}
	if !kinds["alarm.raised"] {
		t.Fatalf("activity should include raised alarms: %+v", ov.Activity)
	}
	for _, a := range ov.Activity {
		if a.VDCMID == e.id && a.VDCMName != "q-"+e.tag {
			t.Fatalf("an entry names the vDCM that produced it, got %q: %+v", a.VDCMName, a)
		}
	}
}

func TestServiceDetailAndAlarms(t *testing.T) {
	e := setup(t)
	var list svcList
	e.get("/api/v1/services?vdcmId="+e.id+"&state=ALARM", &list)
	id := list.Items[0].ID

	var detail struct {
		Members []struct{ Role, Kind, Label string }
	}
	if code := e.get("/api/v1/services/"+id, &detail); code != 200 || len(detail.Members) != 4 {
		t.Fatalf("%d %+v", code, detail)
	}
	var issues struct {
		Items []struct{ Name, Severity, Category string }
	}
	e.get("/api/v1/services/"+id+"/issues", &issues)
	if len(issues.Items) != 1 || issues.Items[0].Name != "TS Loss" || issues.Items[0].Category != "loss" {
		t.Fatalf("%+v", issues)
	}
	if e.get("/api/v1/services/00000000-0000-0000-0000-000000000000", nil) != 404 || e.get("/api/v1/services/not-a-uuid/issues", nil) != 404 {
		t.Fatal("unknown services are 404, not 500")
	}

	var open struct {
		Items []struct {
			ID, Name, State string
			Subject         struct{ Label, VDCMName string }
			Services        []struct{ Name string }
		}
		Total int
	}
	e.get("/api/v1/alarms?vdcmId="+e.id, &open)
	if open.Total != 3 || open.Items[0].Name != "TS Loss" {
		t.Fatalf("critical alarms first: %+v", open)
	}
	for _, a := range open.Items {
		if a.Name == "Licensing Warning" && a.Subject.Label != a.Subject.VDCMName {
			t.Fatalf("a node alarm belongs to the vDCM: %+v", a.Subject)
		}
	}
	if len(open.Items[0].Services) != 1 || open.Items[0].Services[0].Name != "Channel 1" {
		t.Fatalf("the list names the affected services: %+v", open.Items[0].Services)
	}
	var unbound struct{ Total int }
	e.get("/api/v1/alarms?vdcmId="+e.id+"&bound=false", &unbound)
	if unbound.Total != 1 {
		t.Fatalf("one alarm belongs to the vDCM itself: %d", unbound.Total)
	}
	var sev struct{ Total int }
	e.get("/api/v1/alarms?vdcmId="+e.id+"&severity=critical", &sev)
	if sev.Total != 1 {
		t.Fatalf("%d", sev.Total)
	}
	var one struct {
		Alarm struct {
			Name     string
			Services []struct{ Name string }
		}
		Events []struct{ Kind, Source string }
	}
	if code := e.get("/api/v1/alarms/"+open.Items[0].ID, &one); code != 200 || len(one.Events) == 0 || one.Events[0].Kind != "raised" {
		t.Fatalf("%d %+v", code, one)
	}
	if len(one.Alarm.Services) != 1 || one.Alarm.Services[0].Name != "Channel 1" {
		t.Fatalf("an alarm lists the services it affects: %+v", one.Alarm.Services)
	}
	if e.get("/api/v1/alarms?state=bogus", nil) != 400 || e.get("/api/v1/alarms?from=yesterday", nil) != 400 {
		t.Fatal("bad filters are 400")
	}
	var ents struct{ Total int }
	e.get("/api/v1/vdcms/"+e.id+"/entities?kind=source", &ents)
	if ents.Total != 6 {
		t.Fatalf("%d", ents.Total)
	}
}

func TestReadAPIRequiresALogin(t *testing.T) {
	e := setup(t)
	for _, p := range []string{"/api/v1/overview", "/api/v1/services", "/api/v1/alarms"} {
		req := httptest.NewRequest("GET", p, nil)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
}
