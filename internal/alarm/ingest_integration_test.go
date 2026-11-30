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
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	ing  *Ingestor
	clk  *clock.Fake
	id   string
	src  string
}

func newRig(t *testing.T) *rig {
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
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))}
	r.ing = &Ingestor{Pool: pool, Clock: r.clk, Params: NoSoak{}}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, tz_offset_s) VALUES ($1,$2,8443,-28800) RETURNING id::text`,
		"alm-"+hex.EncodeToString(b), fmt.Sprintf("10.252.%d.%d", b[0], b[1])).Scan(&r.id); err != nil {
		t.Fatal(err)
	}
	// One source entity for binding.
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, attrs) VALUES ($1::uuid,'source','s1','1-65532-6--','{"metricTS":":25004"}') RETURNING id::text`, r.id).Scan(&r.src); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id) })
	return r
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func pidError(status, severity, devTime string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "PID Error", Subject: "Board 1, Port 65533, TS 0.0.0.0:25004", TypeID: 9, Board: 1, Port: 65532,
		TSRef: 6, Sub1: 65535, Sub2: 65535, Severity: severity, Status: status, DeviceTime: devTime,
		Detail: map[string][]string{"TS": {"0.0.0.0:25004"}, "PID": {"94"}}, Raw: []byte(`{"text":"PID Error"}`)}
}

func TestRaiseBindClearAndReplay(t *testing.T) {
	r := newRig(t)
	raise, clear := pidError("Open", "Major", "2026/11/05 22:00:00"), pidError("Closed", "Cleared", "2026/11/05 22:00:30")

	res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise})
	if err != nil || res.Raised != 1 || res.Bound != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	var ent, sev, cat string
	var opened time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT entity_id::text, severity, category, opened_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&ent, &sev, &cat, &opened)
	if ent != r.src || sev != "major" || cat != "etr290_p1" {
		t.Fatalf("bound to %s, %s/%s", ent, sev, cat)
	}
	if want := time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC); !opened.Equal(want) {
		t.Fatalf("22:00 PST is 06:00 UTC: got %v", opened)
	}

	// ALM-05: the same history page replayed on every poll creates nothing.
	for i := 0; i < 5; i++ {
		res, err = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise})
		if err != nil || res.Raised != 0 {
			t.Fatalf("replay %d: %+v %v", i, res, err)
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 1 {
		t.Fatalf("replaying history created %d alarms", n)
	}

	res, err = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{clear})
	if err != nil || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	// A replayed clear, and a clear for something never raised, change nothing.
	res, _ = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{clear, clear})
	if res.Cleared != 0 || res.Ignored != 2 {
		t.Fatalf("%+v", res)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state='cleared' AND NOT clear_inferred`, r.id); n != 1 {
		t.Fatalf("cleared alarms = %d", n)
	}

	// The same condition coming back is a new occurrence, and a raise+clear+raise batch works in order.
	res, err = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise, clear, raise})
	if err != nil || res.Raised != 2 || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 3 {
		t.Fatalf("occurrences = %d, want 3", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared'`, r.id); n != 1 {
		t.Fatal("exactly one live alarm per identity")
	}
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`, r.id); n < 5 {
		t.Fatalf("raise and clear events missing: %d", n)
	}
}

func TestOpenSetReconcile(t *testing.T) {
	r := newRig(t)
	open := pidError("Open", "Major", "2026/11/06 06:00:00") // the open set carries the query time here

	res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open})
	if err != nil || res.Raised != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	var opened time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT opened_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&opened)
	if !opened.Equal(r.clk.Now()) {
		t.Fatalf("an alarm first seen in the open set is dated at first sight, not by its query-time generationTime: %v", opened)
	}
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open})
	if res.Raised != 0 {
		t.Fatalf("%+v", res)
	}

	// Gone from the open set: one miss keeps it, the second clears it as inferred.
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 0 || r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state='open'`, r.id) != 1 {
		t.Fatalf("one miss must not clear: %+v", res)
	}
	// Back in the set: the miss counter resets.
	_, _ = r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open})
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 0 {
		t.Fatalf("misses must be consecutive: %+v", res)
	}
	r.clk.Advance(time.Minute)
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 1 {
		t.Fatalf("two consecutive misses clear: %+v", res)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state='cleared' AND clear_inferred`, r.id); n != 1 {
		t.Fatal("the clear must be marked inferred")
	}
}

func TestSeverityChangeAndNodeAlarm(t *testing.T) {
	r := newRig(t)
	node := vdcm.RawAlarm{App: "Node", Text: "Licensing Warning", TypeID: 847, Board: 0, Port: 65535, TSRef: 4294967295, Sub1: 65535, Sub2: 65535,
		Severity: "Warning", Status: "Open"}
	res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{node})
	if err != nil || res.OnVDCM != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND entity_id IS NULL AND category='licence'`, r.id); n != 1 {
		t.Fatal("a node alarm belongs to the vDCM (no entity)")
	}
	// A different vDCM severity does not change the classified severity of a known alarm ID.
	node.Severity = "Major"
	if res, _ = r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{node}); res.Refreshed != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestFloodOf2000Alarms(t *testing.T) {
	r := newRig(t)
	var msgs []vdcm.RawAlarm
	for i := 0; i < 2000; i++ {
		a := pidError("Open", "Major", "2026/11/05 22:00:00")
		a.TSRef, a.Subject = int64(1000+i), fmt.Sprintf("Board 1, Port 65533, TS 0.0.0.0:%d", 30000+i)
		msgs = append(msgs, a)
	}
	start := time.Now()
	res, err := r.ing.ApplyHistory(r.ctx, r.id, msgs)
	if err != nil || res.Raised != 2000 {
		t.Fatalf("%+v %v", res, err)
	}
	t.Logf("2000 alarms ingested in %v", time.Since(start).Round(time.Millisecond))
	if time.Since(start) > 20*time.Second {
		t.Fatalf("too slow: %v", time.Since(start))
	}
	res, _ = r.ing.ApplyHistory(r.ctx, r.id, msgs)
	if res.Raised != 0 || res.Ignored != 2000 {
		t.Fatalf("replaying the flood: %+v", res)
	}
}
