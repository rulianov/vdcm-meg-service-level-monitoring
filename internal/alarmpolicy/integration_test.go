//go:build integration

package alarmpolicy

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
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

type auditRecord struct {
	Action, Target string
	Before, After  any
}

// guard is a test Authorizer: the role comes from X-Test-Role and audits are kept.
type guard struct {
	mu     sync.Mutex
	audits []auditRecord
}

func (g *guard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		switch {
		case role == "":
			w.WriteHeader(401)
		case !role.AtLeast(min):
			w.WriteHeader(403)
		default:
			next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "eng", Role: role})))
		}
	})
}

func (g *guard) Audit(_ context.Context, _ *auth.Principal, action, target string, before, after any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.audits = append(g.audits, auditRecord{action, target, before, after})
}

func (g *guard) actions() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, a := range g.audits {
		out = append(out, a.Action)
	}
	return out
}

type env struct {
	t     *testing.T
	pool  *pgxpool.Pool
	mux   *http.ServeMux
	g     *guard
	vdcm  string
	clk   *clock.Fake
	cache *alarm.PGOverrides
	ing   *alarm.Ingestor
	// reported is every alarm raised so far: the open set a reconcile is given.
	reported []vdcm.RawAlarm
}

func setup(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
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
		"p-"+tag, fmt.Sprintf("10.253.%d.%d", b[0], b[1])).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, vid+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, vid)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid)
		_, _ = pool.Exec(ctx, `DELETE FROM alarm_override`)
	})
	_, _ = pool.Exec(ctx, `DELETE FROM alarm_override`)

	var es []vdcm.Entity
	var ed []vdcm.Edge
	ref := func(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }
	ent := func(k vdcm.Kind, id, name, proto string, attrs map[string]any) vdcm.Entity {
		return vdcm.Entity{Kind: k, NativeID: id, Name: name, Protocol: proto, SwRef: "1-0-" + id + "--", Attrs: attrs}
	}
	for i := 1; i <= 3; i++ {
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
	if _, err := (&discovery.Applier{Pool: pool, Clock: clk}).Apply(ctx, vid, vdcm.Inventory{Entities: es, Edges: ed}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&service.Syncer{Pool: pool, Clock: clk}).Sync(ctx, vid); err != nil {
		t.Fatal(err)
	}

	cache := &alarm.PGOverrides{Pool: pool, Clock: clk}
	classes := alarm.NoSoak{}
	e := &env{t: t, pool: pool, g: &guard{}, vdcm: vid, clk: clk, cache: cache}
	e.ing = &alarm.Ingestor{Pool: pool, Clock: clk, Params: alarm.OverrideParams{Inner: classes, Overrides: cache}, Overrides: cache}
	e.mux = http.NewServeMux()
	(&Handlers{Service: &Service{Pool: pool, Clock: clk, Cache: cache}, Auth: e.g}).Register(e.mux)
	return e
}

// raise reports an alarm of the given kind on the source of channel n and refreshes the health.
func (e *env) raise(text string, typeID, channel int, severity string) {
	e.t.Helper()
	a := vdcm.RawAlarm{App: "XGRESS", Text: text, TypeID: typeID, Board: 1, Sub1: 65535, Sub2: channel, TSRef: 4294967295,
		Severity: severity, Status: "Open", Subject: "subject " + text,
		Detail: map[string][]string{"TS": {fmt.Sprintf("233.1.1.%d:50000", channel)}}}
	if _, err := e.ing.ReconcileOpen(context.Background(), e.vdcm, e.open(a)); err != nil {
		e.t.Fatal(err)
	}
	e.refresh()
}

// open returns the alarms already reported on this vDCM plus a, so that a reconcile does not clear the others.
func (e *env) open(a vdcm.RawAlarm) []vdcm.RawAlarm {
	e.reported = append(e.reported, a)
	return e.reported
}

func (e *env) refresh() {
	e.t.Helper()
	if _, err := (&service.HealthUpdater{Pool: e.pool, Clock: e.clk}).Refresh(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) health(channel int) string {
	e.t.Helper()
	var h string
	if err := e.pool.QueryRow(context.Background(), `SELECT health FROM service WHERE anchor_key LIKE $1 AND name = $2`, e.vdcm+":%", fmt.Sprintf("Channel %d", channel)).Scan(&h); err != nil {
		e.t.Fatal(err)
	}
	return h
}

func (e *env) alarmRow(name string) (severity, category string) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), `SELECT severity, category FROM alarm WHERE vdcm_id::text=$1 AND name=$2 AND state<>'cleared'`, e.vdcm, name).Scan(&severity, &category); err != nil {
		e.t.Fatalf("%s: %v", name, err)
	}
	return
}

func (e *env) do(method, path, role, ifMatch string, body any, out any) (int, http.Header) {
	e.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v\n%s", method, path, err, rec.Body)
		}
	}
	return rec.Code, rec.Header()
}

type entryBody struct {
	Entry struct {
		Key       string
		Name      string
		Mapped    bool
		Default   map[string]any
		Effective map[string]any
		Override  map[string]any
		Sources   map[string]string
		ETag      string
		Seen      *struct{ Total, Open int }
	}
	Reclassified int
	Changed      bool
}

func TestOverrideChangesHealthAndResetRestoresIt(t *testing.T) {
	e := setup(t)
	// PTS Error (933) is an ETR 290 P2 alarm: minor, not service-affecting. Channel 1 only warns.
	e.raise("PTS Error", 933, 1, "Warning")
	if h := e.health(1); h != "WARNING" {
		t.Fatalf("default: %s", h)
	}
	if sev, cat := e.alarmRow("PTS Error"); sev != "minor" || cat != "etr290_p2" {
		t.Fatalf("default classification: %s %s", sev, cat)
	}

	var got entryBody
	if code, h := e.do("GET", "/api/v1/alarm-policy/alarms/id:933", "engineer", "", nil, &got); code != 200 || h.Get("ETag") != `"r0"` || got.Entry.Override != nil || got.Entry.Name != "PTS Error" {
		t.Fatalf("%d %v %+v", code, h, got)
	}
	if got.Entry.Seen == nil || got.Entry.Seen.Open != 1 {
		t.Fatalf("seen: %+v", got.Entry.Seen)
	}

	// Without If-Match, with a stale one, as an operator, with bad values.
	body := map[string]any{"severity": "critical", "category": "loss", "raiseSoakS": 0}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", "", body, nil); code != 428 {
		t.Fatalf("If-Match is required: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r77"`, body, nil); code != 412 {
		t.Fatalf("stale ETag: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "operator", `"r0"`, body, nil); code != 403 {
		t.Fatalf("operators cannot edit: %d", code)
	}
	if code, _ := e.do("GET", "/api/v1/alarm-policy/alarms", "operator", "", nil, nil); code != 403 {
		t.Fatalf("operators cannot read: %d", code)
	}
	for _, bad := range []map[string]any{
		{"severity": "fatal"}, {"category": "nope"}, {"raiseSoakS": 601}, {"clearSoakS": -1}, {"flapCount": 1}, {"flapWindowS": 5},
		{"flapHoldS": 90000}, {"note": string(make([]byte, 501))}, {"enabled": false}, {},
	} {
		if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r0"`, bad, nil); code != 422 {
			t.Fatalf("%v: %d", bad, code)
		}
	}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r0"`, map[string]any{"severity": "major", "bogus": 1}, nil); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:0", "engineer", `"r0"`, body, nil); code != 400 {
		t.Fatalf("bad key: %d", code)
	}

	// The override: PTS Error is now a critical loss.
	var set entryBody
	code, hdr := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r0"`, body, &set)
	if code != 200 || !set.Changed || set.Reclassified != 1 {
		t.Fatalf("%d %+v", code, set)
	}
	if hdr.Get("ETag") == `"r0"` || hdr.Get("ETag") != set.Entry.ETag {
		t.Fatalf("the ETag moves: %v %v", hdr, set.Entry.ETag)
	}
	if set.Entry.Effective["severity"] != "critical" || set.Entry.Effective["category"] != "loss" || set.Entry.Effective["serviceAffecting"] != true ||
		set.Entry.Default["severity"] != "minor" || set.Entry.Sources["severity"] != "override" || set.Entry.Sources["clearSoakS"] != "default" {
		t.Fatalf("effective and default: %+v", set.Entry)
	}
	// The stored open alarm follows at once, so health follows with the next refresh.
	if sev, cat := e.alarmRow("PTS Error"); sev != "critical" || cat != "loss" {
		t.Fatalf("stored alarm reclassified: %s %s", sev, cat)
	}
	e.refresh()
	if h := e.health(1); h != "ALARM" {
		t.Fatalf("an override that makes it a critical loss puts the service in ALARM: %s", h)
	}
	var events int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM alarm_event ev JOIN alarm a ON a.id = ev.alarm_id
		WHERE a.vdcm_id::text=$1 AND ev.kind='severity_changed' AND ev.payload->>'previousSeverity' = 'minor'`, e.vdcm).Scan(&events)
	if events != 1 {
		t.Fatalf("the change is in the alarm's history: %d", events)
	}

	// New alarms of the kind are classified with the override too (the next channel).
	e.raise("PTS Error", 933, 2, "Warning")
	if h := e.health(2); h != "ALARM" {
		t.Fatalf("ingestion applies the override: %s", h)
	}

	// Same request again with the new ETag: nothing changes, nothing is audited twice.
	before := len(e.g.actions())
	var again entryBody
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", set.Entry.ETag, body, &again); code != 200 || again.Changed || len(e.g.actions()) != before {
		t.Fatalf("idempotent: %d %+v", code, again)
	}
	// A stale writer loses.
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r0"`, map[string]any{"severity": "warning"}, nil); code != 412 {
		t.Fatalf("stale: %d", code)
	}

	// The catalogue shows it.
	var list struct {
		Items []struct {
			Key      string
			Override map[string]any
			Mapped   bool
		}
		Total  int
		Bounds map[string]any
	}
	if code, _ := e.do("GET", "/api/v1/alarm-policy/alarms?source=override", "engineer", "", nil, &list); code != 200 || list.Total != 1 || list.Items[0].Key != "id:933" || list.Items[0].Override == nil {
		t.Fatalf("%d %+v", code, list)
	}
	if code, _ := e.do("GET", "/api/v1/alarm-policy/alarms?q=ts+loss", "engineer", "", nil, &list); code != 200 || list.Total < 1 || len(list.Bounds) == 0 {
		t.Fatalf("search: %d %+v", code, list)
	}
	if code, _ := e.do("GET", "/api/v1/alarm-policy/alarms?source=weird", "engineer", "", nil, nil); code != 400 {
		t.Fatalf("filter validation: %d", code)
	}

	// Disable keeps the row and applies the defaults.
	var off entryBody
	disable := map[string]any{"severity": "critical", "category": "loss", "enabled": false}
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", set.Entry.ETag, disable, &off); code != 200 || off.Entry.Effective["severity"] != "minor" || off.Entry.Override == nil || off.Reclassified != 2 {
		t.Fatalf("disabled: %d %+v", code, off)
	}
	if h := e.health(2); h == "ALARM" {
		e.refresh()
	}
	e.refresh()
	if h := e.health(1); h != "WARNING" {
		t.Fatalf("a disabled override does not apply: %s", h)
	}

	// Enable again, then reset.
	var on entryBody
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:933", "engineer", off.Entry.ETag, body, &on); code != 200 || on.Entry.Effective["severity"] != "critical" {
		t.Fatalf("enable: %d %+v", code, on)
	}
	e.refresh()
	if h := e.health(1); h != "ALARM" {
		t.Fatalf("enabled again: %s", h)
	}
	if code, _ := e.do("DELETE", "/api/v1/alarm-policy/alarms/id:933", "engineer", "", nil, nil); code != 428 {
		t.Fatalf("reset needs If-Match: %d", code)
	}
	if code, _ := e.do("DELETE", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r1"`, nil, nil); code != 412 {
		t.Fatalf("stale reset: %d", code)
	}
	var reset entryBody
	if code, _ := e.do("DELETE", "/api/v1/alarm-policy/alarms/id:933", "engineer", on.Entry.ETag, nil, &reset); code != 200 || reset.Entry.Override != nil ||
		reset.Entry.Effective["severity"] != "minor" || reset.Reclassified != 2 || reset.Entry.ETag != `"r0"` {
		t.Fatalf("reset: %d %+v", code, reset)
	}
	e.refresh()
	if h := e.health(1); h != "WARNING" {
		t.Fatalf("reset restores the default: %s", h)
	}
	if sev, cat := e.alarmRow("PTS Error"); sev != "minor" || cat != "etr290_p2" {
		t.Fatalf("stored alarm restored: %s %s", sev, cat)
	}
	// Resetting what has no override is fine and writes no audit record.
	n := len(e.g.actions())
	if code, _ := e.do("DELETE", "/api/v1/alarm-policy/alarms/id:933", "engineer", `"r0"`, nil, nil); code != 200 || len(e.g.actions()) != n {
		t.Fatalf("reset of nothing: %d", code)
	}

	// Audit: set, (disable), enable, reset, each with before and after.
	want := []string{"alarm_policy.override.set", "alarm_policy.override.set", "alarm_policy.override.set", "alarm_policy.override.reset"}
	if got := e.g.actions(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("audit actions %v", got)
	}
	if first := e.g.audits[0]; first.Before != nil || first.After == nil || first.Target != "alarm_override/id:933" {
		t.Fatalf("first audit: %+v", first)
	}
	if last := e.g.audits[3]; last.Before == nil {
		t.Fatalf("the reset audit has the override it removed: %+v", last)
	}
}

func TestOverrideByNameForAnUnmappedAlarm(t *testing.T) {
	e := setup(t)
	// An alarm no table knows: category "other", from the device's severity (Warning), counts as a warning only.
	e.raise("Fan Speed Low", 4242, 3, "Warning")
	if sev, cat := e.alarmRow("Fan Speed Low"); sev != "warning" || cat != "other" {
		t.Fatalf("%s %s", sev, cat)
	}
	var list struct {
		Items []struct {
			Key    string
			Name   string
			Mapped bool
		}
	}
	if code, _ := e.do("GET", "/api/v1/alarm-policy/alarms?mapped=false&q=fan", "engineer", "", nil, &list); code != 200 || len(list.Items) != 1 || list.Items[0].Mapped || list.Items[0].Key != "id:4242" {
		t.Fatalf("an unmapped alarm is listed: %d %+v", code, list)
	}
	// A name key: the same alarm without an ID override matches by name.
	k := Key{Name: "fan speed low"}.String()
	var got entryBody
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/"+k, "engineer", `"r0"`, map[string]any{"severity": "major", "category": "equipment", "note": "fans matter here"}, &got); code != 200 || got.Reclassified != 1 {
		t.Fatalf("%d %+v", code, got)
	}
	if sev, cat := e.alarmRow("Fan Speed Low"); sev != "major" || cat != "equipment" {
		t.Fatalf("a name override reaches an alarm that has an ID: %s %s", sev, cat)
	}
	e.refresh()
	if h := e.health(3); h != "ALARM" {
		t.Fatalf("%s", h)
	}
	if code, _ := e.do("DELETE", "/api/v1/alarm-policy/alarms/"+k, "engineer", got.Entry.ETag, nil, nil); code != 200 {
		t.Fatalf("%d", code)
	}
	if sev, cat := e.alarmRow("Fan Speed Low"); sev != "warning" || cat != "other" {
		t.Fatalf("%s %s", sev, cat)
	}
}

func TestOverrideNeverStopsRecording(t *testing.T) {
	e := setup(t)
	// The weakest classification there is: info severity, the longest raise soak.
	var got entryBody
	if code, _ := e.do("PUT", "/api/v1/alarm-policy/alarms/id:55", "admin", `"r0"`, map[string]any{"severity": "info", "category": "other", "raiseSoakS": 600}, &got); code != 200 {
		t.Fatalf("%d", code)
	}
	e.raise("TS Loss", 55, 1, "Critical")
	var n int
	_ = e.pool.QueryRow(context.Background(), `SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='TS Loss'`, e.vdcm).Scan(&n)
	if n != 1 {
		t.Fatalf("the alarm is stored whatever the override says: %d", n)
	}
	var state string
	_ = e.pool.QueryRow(context.Background(), `SELECT state FROM alarm WHERE vdcm_id::text=$1 AND name='TS Loss'`, e.vdcm).Scan(&state)
	if state != "soaking" {
		t.Fatalf("held for the raise soak, but there: %s", state)
	}
	// The cache refreshes on its own too, without Invalidate (another process wrote the row).
	if _, err := e.pool.Exec(context.Background(), `UPDATE alarm_override SET severity='major' WHERE type_id=55`); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(6 * time.Second)
	if o, ok := e.cache.Lookup(context.Background(), 55, ""); !ok || *o.Severity != alarm.SevMajor {
		t.Fatalf("the cache refreshes within its TTL: %+v %v", o, ok)
	}
}
