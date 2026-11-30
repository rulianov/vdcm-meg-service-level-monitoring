//go:build integration

package mask

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type world struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	svc  *Service

	vdcm                           map[string]string // A, B, C, D -> id
	ent                            map[string]string // name -> id
	s1, s2                         string            // services
	alarmA, alarmB, alarmC, alarmD string            // PID Error on the sources
	lossA, tsLossB                 string            // TS Loss on A-src, status-derived ts_loss on B-src
}

func newWorld(t *testing.T) *world {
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
	w := &world{t: t, ctx: ctx, pool: pool, clk: clock.NewFake(time.Now().UTC().Truncate(time.Second)),
		vdcm: map[string]string{}, ent: map[string]string{}}
	w.svc = &Service{Pool: pool, Clock: w.clk}

	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	for i, n := range []string{"A", "B", "C", "D"} {
		w.vdcm[n] = w.one(`INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
			"mask-"+tag+"-"+n, fmt.Sprintf("10.251.%d.%d", b[0], int(b[1])+i))
	}
	t.Cleanup(func() {
		for _, id := range w.vdcm {
			_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, id)
		}
		for _, id := range []string{w.s1, w.s2} {
			_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, id)
		}
	})
	add := func(name, vdcmName, kind, swRef string) {
		w.ent[name] = w.one(`INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,$2,$3,$4,$3) RETURNING id::text`,
			w.vdcm[vdcmName], kind, name+"-"+tag, swRef)
	}
	add("A-src", "A", "source", "1-1-1--")
	add("A-ots", "A", "output_ts", "")
	add("B-src", "B", "source", "1-2-2--")
	add("B-isvc", "B", "input_service", "")
	add("C-src", "C", "source", "1-3-3--")
	add("D-src", "D", "source", "1-4-4--")

	// A feeds B (a link); S1 is the service of the chain, S2 a service on C alone.
	w.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status) VALUES ($1::uuid,$2::uuid,'udp_group',0.9,'auto')`,
		w.ent["A-ots"], w.ent["B-src"])
	w.s1 = w.one(`INSERT INTO service (name) VALUES ($1) RETURNING id::text`, "chain-"+tag)
	w.s2 = w.one(`INSERT INTO service (name) VALUES ($1) RETURNING id::text`, "solo-"+tag)
	for _, e := range []string{"A-src", "A-ots", "B-src", "B-isvc"} {
		w.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, w.s1, w.ent[e])
	}
	w.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, w.s2, w.ent["C-src"])

	pid := func(vd, ent string) string {
		return w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, app, severity, category, entity_id, detail, opened_at, state)
			VALUES ($1::uuid,'vdcm',$2,'PID Error',9,'XGRESS','major','etr290_p1',$3::uuid,
			 '{"measureDetail":{"PID":["4001"],"TS":["0.0.0.0:25007"]}}',now(),'open') RETURNING id::text`,
			w.vdcm[vd], "XGRESS|9|1|"+ent+"|10|65535|65535", w.ent[ent+"-src"])
	}
	w.alarmA, w.alarmB, w.alarmC, w.alarmD = pid("A", "A"), pid("B", "B"), pid("C", "C"), pid("D", "D")
	w.lossA = w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, app, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','XGRESS|55|1|1|1|65535|65535','TS Loss',55,'XGRESS','critical','loss',$2::uuid,now(),'open') RETURNING id::text`,
		w.vdcm["A"], w.ent["A-src"])
	w.tsLossB = w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, detail, opened_at, state)
		VALUES ($1::uuid,'monitor','status|ts_loss|in|:25004|','ts_loss','critical','loss',$2::uuid,'{"gauge":"Input_TSLoss","ts":":25004"}',now(),'open') RETURNING id::text`,
		w.vdcm["B"], w.ent["B-src"])
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.ctx, sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) one(sql string, args ...any) (s string) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.ctx, sql, args...).Scan(&s); err != nil {
		w.t.Fatal(err)
	}
	return
}

func (w *world) state(alarmID string) (state, reason string) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.ctx, `SELECT state, clear_reason FROM alarm WHERE id::text=$1`, alarmID).Scan(&state, &reason); err != nil {
		w.t.Fatal(err)
	}
	return
}

func (w *world) wantOpen(want map[string]bool) {
	w.t.Helper()
	for id, open := range want {
		st, _ := w.state(id)
		if (st != "cleared") != open {
			w.t.Errorf("alarm %s: state %q, want open=%v", id, st, open)
		}
	}
}

func pidSel() Selector { return Selector{AlarmID: ip(9)} }

func TestCreateSourceMaskClosesCorrelatedAlarmsAndExplainsIt(t *testing.T) {
	w := newWorld(t)
	in := Input{Selector: pidSel(), Scope: Target{Kind: ScopeSource, EntityID: w.ent["A-src"]}, Reason: "known bad feed"}

	dry, err := w.svc.DryRun(w.ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if dry.OpenAlarms != 2 {
		t.Fatalf("dry run: %d open alarms, want 2 (A and B)", dry.OpenAlarms)
	}
	hit := map[string]int{}
	for _, e := range dry.Entities {
		hit[e.EntityID] = e.Alarms
	}
	if len(hit) != 2 || hit[w.ent["A-src"]] != 1 || hit[w.ent["B-src"]] != 1 {
		t.Errorf("dry run entities: %+v", dry.Entities)
	}
	if dry.Scope.EntityCount != 4 || len(dry.Scope.VDCMs) != 2 {
		t.Errorf("dry run scope: %+v (want the 4 entities of the chain on 2 vDCMs)", dry.Scope)
	}
	w.wantOpen(map[string]bool{w.alarmA: true, w.alarmB: true}) // a dry run changes nothing

	res, err := w.svc.Create(w.ctx, in, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if res.Closed != dry.OpenAlarms {
		t.Errorf("closed %d, the dry run promised %d", res.Closed, dry.OpenAlarms)
	}
	w.wantOpen(map[string]bool{w.alarmA: false, w.alarmB: false, w.alarmC: true, w.alarmD: true, w.lossA: true, w.tsLossB: true})
	st, reason := w.state(w.alarmB)
	if st != "cleared" || reason != "masked" {
		t.Errorf("closed alarm: state=%q reason=%q", st, reason)
	}
	var maskedBy, detailMask string
	if err := w.pool.QueryRow(w.ctx, `SELECT masked_by::text, detail->'maskedBy'->>'reason' FROM alarm WHERE id::text=$1`, w.alarmB).Scan(&maskedBy, &detailMask); err != nil {
		t.Fatal(err)
	}
	if maskedBy != res.Rule.ID || detailMask != "known bad feed" {
		t.Errorf("masked_by=%q detail reason=%q", maskedBy, detailMask)
	}
	var n int
	if err := w.pool.QueryRow(w.ctx, `SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1 AND kind='cleared' AND source='rule' AND payload->>'maskId'=$2`,
		w.alarmB, res.Rule.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("history rows for the closure: %d, %v", n, err)
	}
}

func TestVDCMScopeAndEntityNarrowing(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Create(w.ctx, Input{Selector: Selector{Name: "pid error", PID: ip(4001)},
		Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["C"]}, Reason: "C is a test box"}, "tester"); err != nil {
		t.Fatal(err)
	}
	w.wantOpen(map[string]bool{w.alarmC: false, w.alarmA: true, w.alarmB: true, w.alarmD: true})

	// A PID that is not in the alarm does not match.
	if _, err := w.svc.Create(w.ctx, Input{Selector: Selector{AlarmID: ip(9), PID: ip(1234)},
		Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["D"]}, Reason: "other pid"}, "tester"); err != nil {
		t.Fatal(err)
	}
	w.wantOpen(map[string]bool{w.alarmD: true})

	// One entity of a vDCM only.
	if _, err := w.svc.Create(w.ctx, Input{Selector: Selector{AlarmID: ip(55)},
		Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["A"], EntityID: w.ent["A-src"]}, Reason: "x"}, "tester"); err != nil {
		t.Fatal(err)
	}
	w.wantOpen(map[string]bool{w.lossA: false, w.alarmA: true})

	// An entity of another vDCM is refused.
	_, err := w.svc.Create(w.ctx, Input{Selector: pidSel(), Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["A"], EntityID: w.ent["B-src"]}, Reason: "x"}, "tester")
	if !errors.Is(err, ErrBadReference) {
		t.Errorf("entity of another vDCM: %v", err)
	}
}

func TestServiceScopeCatchesStatusDerivedAlias(t *testing.T) {
	w := newWorld(t)
	res, err := w.svc.Create(w.ctx, Input{Selector: Selector{AlarmID: ip(55)}, Scope: Target{Kind: ScopeService, ServiceID: w.s1}, Reason: "loss on a test feed"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if res.Closed != 2 {
		t.Errorf("closed %d, want the device TS Loss on A and the status-derived ts_loss on B", res.Closed)
	}
	w.wantOpen(map[string]bool{w.lossA: false, w.tsLossB: false, w.alarmA: true, w.alarmB: true})
}

func TestUpdateEnableDisableDeleteAndSweep(t *testing.T) {
	w := newWorld(t)
	res, err := w.svc.Create(w.ctx, Input{Selector: pidSel(), Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["C"]}, Reason: "x"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, after, closed, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{Enabled: &off}); err != nil || closed != 0 || after.Enabled {
		t.Fatalf("disable: %+v closed=%d err=%v", after, closed, err)
	}
	// While disabled the sweeper leaves a new alarm alone.
	again := w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','XGRESS|9|9|9|9|65535|65535','PID Error',9,'major','etr290_p1',$2::uuid,now(),'open') RETURNING id::text`, w.vdcm["C"], w.ent["C-src"])
	// (The sweeper covers every mask in the database; tests of other packages may share it, so check this alarm only.)
	if _, err := w.svc.Sweep(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.wantOpen(map[string]bool{again: true})
	// Enabling closes what is open now.
	on := true
	if _, _, closed, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{Enabled: &on}); err != nil || closed != 1 {
		t.Fatalf("enable: closed=%d err=%v", closed, err)
	}
	w.wantOpen(map[string]bool{again: false})

	// A stray alarm stored by a collector that did not know the mask yet is swept.
	stray := w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','XGRESS|9|8|8|8|65535|65535','PID Error',9,'major','etr290_p1',$2::uuid,now(),'open') RETURNING id::text`, w.vdcm["C"], w.ent["C-src"])
	if n, err := w.svc.Sweep(w.ctx); err != nil || n < 1 {
		t.Fatalf("sweep: %d, %v", n, err)
	}
	w.wantOpen(map[string]bool{stray: false})

	// Expiry: an expired mask is not in force, and cannot be created in the past.
	soon := w.clk.Now().Add(time.Minute)
	if _, _, _, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{ExpiresAt: &soon}); err != nil {
		t.Fatal(err)
	}
	w.clk.Advance(2 * time.Minute)
	late := w.one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','XGRESS|9|7|7|7|65535|65535','PID Error',9,'major','etr290_p1',$2::uuid,now(),'open') RETURNING id::text`, w.vdcm["C"], w.ent["C-src"])
	_, _ = w.svc.Sweep(w.ctx)
	w.wantOpen(map[string]bool{late: true}) // an expired mask closes nothing
	got, _ := w.svc.store().Get(w.ctx, res.Rule.ID)
	if got.Status(w.clk.Now()) != StatusExpired {
		t.Errorf("status %q", got.Status(w.clk.Now()))
	}
	zero := time.Time{}
	if _, after, _, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{ExpiresAt: &zero}); err != nil || after.ExpiresAt != nil {
		t.Errorf("removing the expiry: %+v %v", after, err)
	}

	// Delete: the closed alarms stay closed and keep their explanation.
	if _, err := w.svc.Delete(w.ctx, res.Rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Delete(w.ctx, res.Rule.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if st, reason := w.state(stray); st != "cleared" || reason != "masked" {
		t.Errorf("after deleting the mask: %q %q", st, reason)
	}
}

func TestCacheMasksNewObservationsAndCountsHits(t *testing.T) {
	w := newWorld(t)
	res, err := w.svc.Create(w.ctx, Input{Selector: pidSel(), Scope: Target{Kind: ScopeSource, EntityID: w.ent["A-src"]}, Reason: "known"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	c := &Cache{Pool: w.pool, Clock: w.clk}
	if err := c.Refresh(w.ctx); err != nil {
		t.Fatal(err)
	}
	on := func(vd, ent string) Observation {
		return FromRaw(w.vdcm[vd], w.ent[ent], pidError("4001", "25007"))
	}
	if id, ok := c.Masked(on("B", "B-src")); !ok || id != res.Rule.ID {
		t.Errorf("the correlated source on B was not masked: %q %v", id, ok)
	}
	if _, ok := c.Masked(on("C", "C-src")); ok {
		t.Error("the unrelated source on C was masked")
	}
	c.Masked(on("A", "A-src"))
	if err := c.Flush(w.ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := w.svc.store().Get(w.ctx, res.Rule.ID)
	if got.Hits != 2 || got.LastHitAt == nil {
		t.Errorf("hits=%d last=%v, want 2", got.Hits, got.LastHitAt)
	}
	var daily int
	if err := w.pool.QueryRow(w.ctx, `SELECT coalesce(sum(hits),0) FROM alarm_mask_hit_daily WHERE mask_id::text=$1`, res.Rule.ID).Scan(&daily); err != nil || daily != 2 {
		t.Errorf("daily hits %d, %v", daily, err)
	}
	// A new member of the chain is covered once the scope is expanded again: not at every refresh, but within ExpandEvery.
	late := w.one(`INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,'input_service','late',' ','late') RETURNING id::text`, w.vdcm["B"])
	w.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, w.s1, late)
	if err := c.Refresh(w.ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Masked(FromRaw(w.vdcm["B"], late, pidError("1", "1"))); ok {
		t.Error("the scope was expanded again at once: that costs queries every refresh")
	}
	w.clk.Advance(DefaultExpandEvery + time.Second)
	if err := c.Refresh(w.ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Masked(FromRaw(w.vdcm["B"], late, pidError("1", "1"))); !ok {
		t.Error("a member added to the chain is still not covered after the scope was expanded again")
	}
	// A rule disabled elsewhere stops masking at the next refresh.
	off := false
	_, _, _, _ = w.svc.Update(w.ctx, res.Rule.ID, Patch{Enabled: &off})
	_ = c.Refresh(w.ctx)
	if _, ok := c.Masked(on("B", "B-src")); ok {
		t.Error("a disabled mask still masks after a refresh")
	}
}

func TestScopeReferencesAreChecked(t *testing.T) {
	w := newWorld(t)
	const missing = "0a1b2c3d-0000-4000-8000-000000000099"
	for _, sc := range []Target{
		{Kind: ScopeSource, EntityID: missing},
		{Kind: ScopeVDCM, VDCMID: missing},
		{Kind: ScopeService, ServiceID: missing},
	} {
		if _, err := w.svc.Create(w.ctx, Input{Selector: pidSel(), Scope: sc, Reason: "x"}, "tester"); !errors.Is(err, ErrBadReference) {
			t.Errorf("scope %+v: %v", sc, err)
		}
		if _, err := w.svc.DryRun(w.ctx, Input{Selector: pidSel(), Scope: sc}); !errors.Is(err, ErrBadReference) {
			t.Errorf("dry run of %+v: %v", sc, err)
		}
	}
}

// ---- HTTP ---------------------------------------------------------------------

type openAuth struct{ audits []string }

func (a *openAuth) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }
func (a *openAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, _, _ any) {
	a.audits = append(a.audits, action+" "+target)
}

func TestHTTPCreateDryRunPatchDelete(t *testing.T) {
	w := newWorld(t)
	au := &openAuth{}
	mux := http.NewServeMux()
	(&Handlers{Service: w.svc, Auth: au}).Register(mux)
	do := func(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, rd))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}
	body := map[string]any{"selector": map[string]any{"alarmId": 9}, "scope": map[string]any{"kind": "source", "entityId": w.ent["A-src"]}, "reason": "known"}

	rec, out := do("POST", "/api/v1/alarm-masks/dry-run", body)
	if rec.Code != 200 || out["openAlarms"].(float64) != 2 {
		t.Fatalf("dry run: %d %v", rec.Code, out)
	}
	rec, out = do("POST", "/api/v1/alarm-masks", body)
	if rec.Code != 201 || out["closedAlarms"].(float64) != 2 {
		t.Fatalf("create: %d %v", rec.Code, out)
	}
	id := out["mask"].(map[string]any)["id"].(string)
	if out["mask"].(map[string]any)["status"] != "active" {
		t.Errorf("status: %v", out["mask"])
	}
	rec, out = do("GET", "/api/v1/alarm-masks", nil)
	items := out["items"].([]any)
	if rec.Code != 200 || len(items) < 1 {
		t.Fatalf("list: %d %v", rec.Code, out)
	}
	refs := items[0].(map[string]any)["scopeRefs"].(map[string]any)
	if refs["entityName"] == "" || refs["entityKind"] != "source" {
		t.Errorf("scope refs: %v", refs)
	}

	// Validation: no reason, bad scope.
	rec, out = do("POST", "/api/v1/alarm-masks", map[string]any{"selector": map[string]any{"alarmId": 9}, "scope": map[string]any{"kind": "vdcm"}})
	if rec.Code != 422 || len(out["errors"].([]any)) != 2 {
		t.Errorf("invalid create: %d %v", rec.Code, out)
	}
	// Unknown field is rejected.
	if rec, _ = do("POST", "/api/v1/alarm-masks", map[string]any{"bogus": 1}); rec.Code != 400 {
		t.Errorf("unknown field: %d", rec.Code)
	}

	// PATCH: null removes the expiry, a time sets it, empty body is refused.
	rec, _ = do("PATCH", "/api/v1/alarm-masks/"+id, map[string]any{"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if rec.Code != 200 {
		t.Fatalf("patch expiry: %d %s", rec.Code, rec.Body)
	}
	rec, out = do("PATCH", "/api/v1/alarm-masks/"+id, map[string]any{"expiresAt": nil, "reason": "still known"})
	if rec.Code != 200 || out["mask"].(map[string]any)["expiresAt"] != nil || out["mask"].(map[string]any)["reason"] != "still known" {
		t.Errorf("patch null expiry: %d %v", rec.Code, out)
	}
	if rec, _ = do("PATCH", "/api/v1/alarm-masks/"+id, map[string]any{}); rec.Code != 400 {
		t.Errorf("empty patch: %d", rec.Code)
	}
	if rec, _ = do("PATCH", "/api/v1/alarm-masks/0a1b2c3d-0000-4000-8000-000000000099", map[string]any{"enabled": false}); rec.Code != 404 {
		t.Errorf("patch missing: %d", rec.Code)
	}
	if rec, _ = do("DELETE", "/api/v1/alarm-masks/"+id, nil); rec.Code != 204 {
		t.Errorf("delete: %d", rec.Code)
	}
	if rec, _ = do("DELETE", "/api/v1/alarm-masks/"+id, nil); rec.Code != 404 {
		t.Errorf("delete again: %d", rec.Code)
	}
	want := []string{"alarm_mask.create " + id, "alarm_mask.update " + id, "alarm_mask.update " + id, "alarm_mask.delete " + id}
	if fmt.Sprint(au.audits) != fmt.Sprint(want) {
		t.Errorf("audit trail %v, want %v", au.audits, want)
	}
}

func TestEditSelectorAndScope(t *testing.T) {
	w := newWorld(t)
	// A mask that covers vDCM A's PID alarm only.
	res, err := w.svc.Create(w.ctx, Input{Selector: pidSel(), Scope: Target{Kind: ScopeVDCM, VDCMID: w.vdcm["A"]}, Reason: "known"}, "tester")
	if err != nil {
		t.Fatal(err)
	}
	w.wantOpen(map[string]bool{w.alarmA: false, w.alarmB: true})
	// Edited to vDCM B: B's alarm is closed now, and the mask keeps its ID and reason.
	_, after, closed, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{Scope: &Target{Kind: ScopeVDCM, VDCMID: w.vdcm["B"]}})
	if err != nil || closed != 1 {
		t.Fatalf("closed=%d err=%v", closed, err)
	}
	if after.ID != res.Rule.ID || after.Reason != "known" || after.Scope.VDCMID != w.vdcm["B"] {
		t.Fatalf("after %+v", after)
	}
	w.wantOpen(map[string]bool{w.alarmB: false})
	// A selector that names another alarm replaces the old one.
	_, after, _, err = w.svc.Update(w.ctx, res.Rule.ID, Patch{Selector: &Selector{AlarmID: ip(55)}})
	if err != nil || after.Selector.AlarmID == nil || *after.Selector.AlarmID != 55 || after.Selector.PID != nil {
		t.Fatalf("selector %+v err=%v", after.Selector, err)
	}
	// Bad input is refused and changes nothing.
	if _, _, _, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{Selector: &Selector{}}); err == nil {
		t.Error("an empty selector was accepted")
	}
	if _, _, _, err := w.svc.Update(w.ctx, res.Rule.ID, Patch{Scope: &Target{Kind: ScopeVDCM, VDCMID: "00000000-0000-0000-0000-000000000000"}}); !errors.Is(err, ErrBadReference) {
		t.Errorf("unknown vDCM: %v", err)
	}
}
