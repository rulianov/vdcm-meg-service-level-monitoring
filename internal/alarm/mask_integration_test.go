//go:build integration

package alarm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// maskRig is two vDCMs with one source each, an ingestor and a monitor writer
// that consult a real mask cache.
type maskRig struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	clk    *clock.Fake
	cache  *mask.Cache
	svc    *mask.Service
	ing    *Ingestor
	mon    *Monitor
	vdcm   [2]string
	source [2]string
}

func newMaskRig(t *testing.T) *maskRig {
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
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	cache := &mask.Cache{Pool: pool, Clock: clk}
	r := &maskRig{t: t, ctx: ctx, pool: pool, clk: clk, cache: cache,
		svc: &mask.Service{Pool: pool, Clock: clk, Cache: cache}}
	r.ing = &Ingestor{Pool: pool, Clock: clk, Masker: cache}
	r.mon = &Monitor{Pool: pool, Clock: clk, Masker: cache}
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	for i := range r.vdcm {
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, tz_offset_s) VALUES ($1,$2,8443,0) RETURNING id::text`,
			fmt.Sprintf("msk-%s-%d", hex.EncodeToString(b), i), fmt.Sprintf("10.250.%d.%d", b[0], int(b[1])+i)).Scan(&r.vdcm[i]); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, attrs) VALUES ($1::uuid,'source','s1','1-65532-6--','{"metricTS":":25004"}') RETURNING id::text`,
			r.vdcm[i]).Scan(&r.source[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, id := range r.vdcm {
			_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, id)
		}
	})
	return r
}

func (r *maskRig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *maskRig) stored(i int) int {
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin='vdcm'`, r.vdcm[i])
}

func (r *maskRig) create(in mask.Input) mask.Created {
	r.t.Helper()
	res, err := r.svc.Create(r.ctx, in, "tester")
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.cache.Refresh(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	return res
}

func maskPID() vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "PID Error", Subject: "Board 1, Port 65533, TS 0.0.0.0:25004", TypeID: 9, Board: 1, Port: 65532,
		TSRef: 6, Sub1: 65535, Sub2: 65535, Severity: "Major", Status: "Open", DeviceTime: "2026/11/06 06:00:00",
		Detail: map[string][]string{"TS": {"0.0.0.0:25004"}, "PID": {"94"}}, Raw: []byte(`{"text":"PID Error"}`)}
}

func nine() *int { n := 9; return &n }

func TestIngestDropsMaskedAlarmsAndCountsThem(t *testing.T) {
	r := newMaskRig(t)
	open := []vdcm.RawAlarm{maskPID()}

	// Not masked yet: the alarm is stored.
	if res, err := r.ing.ReconcileOpen(r.ctx, r.vdcm[0], open); err != nil || res.Raised != 1 || res.Masked != 0 {
		t.Fatalf("before the mask: %+v %v", res, err)
	}
	// A mask for this vDCM closes it (reason masked) ...
	m := r.create(mask.Input{Selector: mask.Selector{AlarmID: nine(), PID: func() *int { n := 94; return &n }()},
		Scope: mask.Target{Kind: mask.ScopeVDCM, VDCMID: r.vdcm[0]}, Reason: "known"})
	if m.Closed != 1 {
		t.Fatalf("closed %d", m.Closed)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared'`, r.vdcm[0]); n != 0 {
		t.Fatalf("%d alarms still open", n)
	}
	// ... and the device keeps reporting it open: it is dropped on every poll, not stored again.
	for i := 0; i < 3; i++ {
		res, err := r.ing.ReconcileOpen(r.ctx, r.vdcm[0], open)
		if err != nil || res.Masked != 1 || res.Raised != 0 {
			t.Fatalf("poll %d: %+v %v", i, res, err)
		}
	}
	if n := r.stored(0); n != 1 {
		t.Fatalf("%d alarm rows for the vDCM, want only the one the mask closed", n)
	}
	// A history raise is dropped too, and a clear for it is ignored.
	res, err := r.ing.ApplyHistory(r.ctx, r.vdcm[0], []vdcm.RawAlarm{maskPID()})
	if err != nil || res.Masked != 1 {
		t.Fatalf("history: %+v %v", res, err)
	}
	clr := maskPID()
	clr.Status, clr.Severity = "Closed", "Cleared"
	if res, _ = r.ing.ApplyHistory(r.ctx, r.vdcm[0], []vdcm.RawAlarm{clr}); res.Ignored != 1 {
		t.Fatalf("clear of a masked alarm: %+v", res)
	}

	// The other vDCM is not covered, and a different PID on this one is not either.
	if res, _ := r.ing.ReconcileOpen(r.ctx, r.vdcm[1], open); res.Raised != 1 || res.Masked != 0 {
		t.Fatalf("other vDCM: %+v", res)
	}
	other := maskPID()
	other.Detail = map[string][]string{"TS": {"0.0.0.0:25004"}, "PID": {"95"}}
	other.Sub1 = 1 // a distinct identity
	if res, _ := r.ing.ReconcileOpen(r.ctx, r.vdcm[0], []vdcm.RawAlarm{other}); res.Raised != 1 || res.Masked != 0 {
		t.Fatalf("other PID: %+v", res)
	}

	// The hits are counted: 3 polls + 1 history raise.
	if err := r.cache.Flush(r.ctx); err != nil {
		t.Fatal(err)
	}
	if hits := r.count(`SELECT hits FROM alarm_mask WHERE id::text=$1`, m.Rule.ID); hits != 4 {
		t.Errorf("hits = %d, want 4", hits)
	}

	// Deleting the mask lets the next poll raise it again.
	if _, err := r.svc.Delete(r.ctx, m.Rule.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.cache.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	if res, _ := r.ing.ReconcileOpen(r.ctx, r.vdcm[0], open); res.Raised != 1 || res.Masked != 0 {
		t.Fatalf("after the mask is gone: %+v", res)
	}
}

func TestSourceMaskCoversTheCorrelatedSourceOnAnotherVDCM(t *testing.T) {
	r := newMaskRig(t)
	// The two sources are in one service (the correlation joined them).
	var svc string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name) VALUES ('mask-chain') RETURNING id::text`).Scan(&svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM service WHERE id::text=$1`, svc) })
	for _, e := range r.source {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, svc, e); err != nil {
			t.Fatal(err)
		}
	}
	r.create(mask.Input{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeSource, EntityID: r.source[0]}, Reason: "bad feed"})
	for i := range r.vdcm {
		res, err := r.ing.ReconcileOpen(r.ctx, r.vdcm[i], []vdcm.RawAlarm{maskPID()})
		if err != nil || res.Masked != 1 || res.Raised != 0 {
			t.Fatalf("vDCM %d: %+v %v", i, res, err)
		}
		if n := r.stored(i); n != 0 {
			t.Fatalf("vDCM %d stored %d alarms", i, n)
		}
	}
}

func TestMonitorConditionsAreMasked(t *testing.T) {
	r := newMaskRig(t)
	gauges := []Gauge{{Type: "Input_TSLoss", TS: ":25004"}}
	reconcile := func() MonitorResult {
		t.Helper()
		ix, err := LoadEntityIndex(r.ctx, r.pool, r.vdcm[0])
		if err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(15 * time.Second)
		res, err := r.mon.Reconcile(r.ctx, r.vdcm[0], Scope{Prefix: StatusPrefix, Source: "status"}, StatusConditions(ix, gauges))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	// A mask for the device's TS Loss (alarm 55) also covers the status-derived ts_loss.
	m := r.create(mask.Input{Selector: mask.Selector{AlarmID: func() *int { n := 55; return &n }()},
		Scope: mask.Target{Kind: mask.ScopeVDCM, VDCMID: r.vdcm[0]}, Reason: "lab TS is unplugged"})
	for i := 0; i < RaiseObservations+2; i++ {
		if res := reconcile(); res.Raised != 0 {
			t.Fatalf("evaluation %d raised %+v", i, res)
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin='monitor'`, r.vdcm[0]); n != 0 {
		t.Fatalf("%d monitor alarms stored", n)
	}
	// Without the mask the alarm is raised after the usual number of observations.
	if _, err := r.svc.Delete(r.ctx, m.Rule.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.cache.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	raised := 0
	for i := 0; i < RaiseObservations; i++ {
		raised += reconcile().Raised
	}
	if raised != 1 {
		t.Fatalf("raised %d after the mask was removed, want 1", raised)
	}
}
