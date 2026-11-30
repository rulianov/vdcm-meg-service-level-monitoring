//go:build integration

package path

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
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
		next(w, r)
	})
}

type itEnv struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	clk     *clock.Fake
	store   *Store
	mux     *http.ServeMux
	service string
	srcA    string // the first device's source
	vdcmA   string
	tag     string
}

func (e *itEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

func (e *itEnv) id(sql string, args ...any) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&id); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func (e *itEnv) get(query string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/services/"+e.service+"/path"+query, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code
}

func (e *itEnv) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// setup stores a service across two vDCMs: a gateway A (SRT in, UDP out)
// feeding a gateway B (UDP in, SRT out) over an auto link.
func setupIT(t *testing.T) *itEnv {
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
	clk := clock.NewFake(time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC))
	st := &Store{Pool: pool, Clock: clk}
	mux := http.NewServeMux()
	(&Handlers{Store: st, Auth: fakeGuard{}}).Register(mux)
	e := &itEnv{t: t, ctx: ctx, pool: pool, clk: clk, store: st, mux: mux, tag: tag}

	vdcm := func(name, host string) string {
		return e.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`, name+"-"+tag, host)
	}
	e.vdcmA = vdcm("path-a", "10.253."+itoa(int(b[0]))+"."+itoa(int(b[1])))
	vb := vdcm("path-b", "10.252."+itoa(int(b[1]))+"."+itoa(int(b[2])))
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, e.service)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{e.vdcmA, vb})
	})
	ent := func(v, kind, native, proto, attrs string) string {
		return e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb) RETURNING id::text`,
			v, kind, native, "News", proto, attrs)
	}
	edge := func(from, to, kind string) {
		e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,$3)`, from, to, kind)
	}
	gw := func(v, tag, inProto, inAddr, outProto, outAddr string) (src, ts string, all []string) {
		src = ent(v, "source", tag+"-src", inProto, `{"metricTS":"`+inAddr+`"}`)
		in := ent(v, "input_service", tag+"-in", "", `{}`)
		svc := ent(v, "output_service", tag+"-svc", "", `{"blocks":["passthrough","protocol_conversion"]}`)
		ts = ent(v, "output_ts", tag+"-ts", outProto, `{"metricTS":"`+outAddr+`"}`)
		edge(src, in, "contains")
		edge(in, svc, "routes")
		edge(ts, svc, "contains")
		return src, ts, []string{src, in, svc, ts}
	}
	srcA, tsA, allA := gw(e.vdcmA, "a"+tag, "SRT", ":25004", "UDP", "233.31.1.11:50000")
	srcB, _, allB := gw(vb, "b"+tag, "UDP", "233.31.1.11:50000", "SRT", ":34003")
	e.srcA = srcA
	e.service = e.id(`INSERT INTO service (name, anchor_key, functions, health) VALUES ($1,$2,'{passthrough}','OK') RETURNING id::text`, "path-it-"+tag, "xd:path-it-"+tag)
	for _, id := range append(allA, allB...) {
		e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, e.service, id)
	}
	e.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation) VALUES ($1::uuid,$2::uuid,'udp',0.95,'auto',$3::jsonb)`,
		tsA, srcB, `{"evidence":[{"rule":"udp","key":"udp:233.31.1.11:50000","confidence":0.9}],"resolution":"single","candidates":1}`)
	return e
}

func TestPathVersioningAndHistory(t *testing.T) {
	e := setupIT(t)
	type resp struct {
		ServiceID  string    `json:"serviceId"`
		Version    int       `json:"version"`
		ComputedAt time.Time `json:"computedAt"`
		Stages     []Stage   `json:"stages"`
		Edges      []Edge    `json:"edges"`
	}

	// 1. Missing: computed on demand.
	var v1 resp
	if code := e.get("", &v1); code != 200 {
		t.Fatalf("first get: %d", code)
	}
	t0 := e.clk.Now()
	if v1.Version != 1 || v1.ServiceID != e.service || len(v1.Stages) != 2 || !v1.ComputedAt.Equal(t0) {
		t.Fatalf("v1: %+v", v1)
	}
	if h := v1.Stages[0].Hops[0]; h.Health != HealthOK || h.Inputs[0].Entity.Label != "IN SRT :25004" || h.VDCM.Name != "path-a-"+e.tag {
		t.Errorf("hop: %+v", h)
	}
	var cross *Edge
	for i := range v1.Edges {
		if v1.Edges[i].LinkID != "" {
			cross = &v1.Edges[i]
		}
	}
	if cross == nil || cross.Label != "233.31.1.11:50000" || !cross.Active || cross.Ambiguous {
		t.Fatalf("cross edge: %+v", cross)
	}
	if n := e.count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND path_version=1`, e.service); n != 2 {
		t.Errorf("hop rows = %d, want 2", n)
	}

	// 2. No churn: recomputing identical input writes nothing, however often.
	for i := 0; i < 3; i++ {
		e.clk.Advance(time.Minute)
		var again resp
		if code := e.get("", &again); code != 200 || again.Version != 1 || !again.ComputedAt.Equal(t0) {
			t.Fatalf("recompute %d: %d %+v", i, code, again)
		}
	}
	if res, err := e.store.Refresh(e.ctx, nil); err != nil || res.Created != 0 {
		t.Fatalf("refresh all: %+v %v", res, err)
	}
	if n := e.count(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, e.service); n != 1 {
		t.Fatalf("versions = %d, want 1", n)
	}

	// 3. An alarm changes the path: version 2, with the root cause marked.
	e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,'TS Loss','critical','loss',$3::uuid,$4,'open')`, e.vdcmA, "k-"+e.tag, e.srcA, e.clk.Now())
	e.clk.Advance(time.Minute)
	t1 := e.clk.Now()
	var v2 resp
	if code := e.get("", &v2); code != 200 || v2.Version != 2 || !v2.ComputedAt.Equal(t1) {
		t.Fatalf("v2: %d %+v", code, v2)
	}
	if in := v2.Stages[0].Hops[0].Inputs[0]; !in.RootCause || in.Health != HealthAlarm || in.AlarmCount != 1 {
		t.Errorf("root: %+v", in)
	}
	if in := v2.Stages[1].Hops[0].Inputs[0]; in.RootCause || in.AffectedBy != "" || in.Health != HealthOK {
		t.Errorf("downstream input has no alarm and is not marked: %+v", in)
	}
	if n := e.count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND path_version=2 AND health='ALARM'`, e.service); n != 1 {
		t.Errorf("alarmed hop rows = %d, want 1", n)
	}

	// 4. History.
	var hist resp
	if code := e.get("?version=1", &hist); code != 200 || hist.Version != 1 || hist.Stages[0].Hops[0].Health != HealthOK {
		t.Errorf("?version=1: %d %+v", code, hist)
	}
	for _, tc := range []struct {
		at      time.Time
		code    int
		version int
	}{
		{t0, 200, 1},
		{t0.Add(30 * time.Second), 200, 1},
		{t1.Add(-time.Second), 200, 1},
		{t1, 200, 2},
		{t1.Add(24 * time.Hour), 200, 2},
		{t0.Add(-time.Second), 404, 0},
	} {
		var r resp
		code := e.get("?at="+url.QueryEscape(tc.at.Format(time.RFC3339)), &r)
		if code != tc.code || r.Version != tc.version {
			t.Errorf("at %s: %d version %d, want %d version %d", tc.at.Format(time.RFC3339), code, r.Version, tc.code, tc.version)
		}
	}
	if code := e.get("?version=99", nil); code != 404 {
		t.Errorf("?version=99: %d", code)
	}
	for _, q := range []string{"?version=x", "?version=0", "?at=yesterday", "?version=1&at=" + url.QueryEscape(t0.Format(time.RFC3339))} {
		if code := e.get(q, nil); code != 400 {
			t.Errorf("%s: %d, want 400", q, code)
		}
	}

	// 5. The alarm clears: a third version, equal in content to the first one
	// but a version of its own, because the latest was different.
	e.exec(`UPDATE alarm SET state='cleared', cleared_at=$2 WHERE entity_id::text=$1`, e.srcA, e.clk.Now())
	e.clk.Advance(time.Minute)
	var v3 resp
	if code := e.get("", &v3); code != 200 || v3.Version != 3 || v3.Stages[0].Hops[0].Health != HealthOK {
		t.Fatalf("v3: %d %+v", code, v3)
	}
	h1, h3 := e.id(`SELECT content_hash FROM service_path WHERE service_id::text=$1 AND version=1`, e.service),
		e.id(`SELECT content_hash FROM service_path WHERE service_id::text=$1 AND version=3`, e.service)
	if h1 != h3 {
		t.Errorf("clearing the alarm must restore the first graph: %s vs %s", h1, h3)
	}

	// 6. Unknown service, unauthenticated, and the engine loop.
	req := httptest.NewRequest("GET", "/api/v1/services/00000000-0000-0000-0000-000000000000/path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 404 || rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Errorf("unknown service: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	req = httptest.NewRequest("GET", "/api/v1/services/not-a-uuid/path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec = httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("malformed id: %d", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/v1/services/"+e.service+"/path", nil)
	rec = httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("no session: %d", rec.Code)
	}

	// A retired service keeps its history; it is no longer recomputed.
	e.exec(`UPDATE service SET retired_at=now() WHERE id::text=$1`, e.service)
	e.exec(`UPDATE alarm SET state='open', cleared_at=NULL WHERE entity_id::text=$1`, e.srcA)
	e.clk.Advance(time.Minute)
	var old resp
	if code := e.get("", &old); code != 200 || old.Version != 3 {
		t.Errorf("retired service: %d %+v", code, old)
	}
}

func TestEngineRunsAndStops(t *testing.T) {
	e := setupIT(t)
	eng := &Engine{Store: e.store, Settle: time.Millisecond}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { eng.Run(ctx, time.Hour); close(done) }()
	deadline := time.Now().Add(20 * time.Second)
	for e.count(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, e.service) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the engine did not compute the path")
		}
		time.Sleep(100 * time.Millisecond)
	}
	eng.Trigger() // must not block or change anything
	eng.Trigger()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the engine did not stop")
	}
	if n := e.count(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, e.service); n != 1 {
		t.Errorf("versions = %d, want 1", n)
	}
}
