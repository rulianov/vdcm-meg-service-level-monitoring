//go:build integration

package readiness

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/store"
)

// The whole flow on the real stores: migration 00020, the seeded default alarm profile, the stored
// audit result and the stored RestConfig fact, against a fake device.
func TestReadinessOnPostgres(t *testing.T) {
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
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('readiness-it', '10.252.1.1', 8443) RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = $1`, id)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE action IN ('vdcm.enable_monitoring')`)
	})

	r := newRig(t)
	r.addDevice(id, "readiness-it", true)
	r.svc.Audit.Store = auditcfg.NewPGStore(pool)
	r.svc.Probe.Store = PGStore{Pool: pool}
	v := r.vdcm(id)

	st, err := r.svc.Status(ctx, v)
	if err != nil || st.Overall != StateUnknown {
		t.Fatalf("%+v %v", st, err)
	}
	chk, err := r.svc.Check(ctx, v)
	if err != nil || chk.Overall != StateNeedsEnable {
		t.Fatalf("%+v %v", chk, err)
	}
	var mode string
	var readable bool
	if err := pool.QueryRow(ctx, `SELECT api_metrics_mode, readable FROM vdcm_metrics_exposure WHERE vdcm_id::text = $1`, id).Scan(&mode, &readable); err != nil || mode != "Disabled" || !readable {
		t.Fatalf("stored fact: %q %v %v", mode, readable, err)
	}
	if a := itemByName(chk.Items, ItemAlarms); a.State != StateNeedsEnable || !strings.Contains(a.Reason, "5 of 10") {
		t.Fatalf("alarms against the seeded profile: %+v", a)
	}

	res, err := r.svc.Enable(ctx, adminP, v, enableAll("integration"))
	if err != nil || res.Status != "done" || res.Readiness == nil || res.Readiness.Overall != StateOK {
		t.Fatalf("%+v %v", res, err)
	}
	if err := pool.QueryRow(ctx, `SELECT api_metrics_mode FROM vdcm_metrics_exposure WHERE vdcm_id::text = $1`, id).Scan(&mode); err != nil || mode != "DataPreloadAndParse" {
		t.Fatalf("stored fact after the switch-on: %q %v", mode, err)
	}

	// A failed read is stored as such; a vDCM that does not exist is ignored; a removed vDCM takes its fact along.
	if err := (PGStore{Pool: pool}).SaveMetrics(ctx, id, MetricsFact{CheckedAt: time.Now(), Readable: false, Error: strings.Repeat("e", 900)}); err != nil {
		t.Fatal(err)
	}
	f, err := (PGStore{Pool: pool}).Metrics(ctx, id)
	if err != nil || f == nil || f.Readable || len(f.Error) != 500 {
		t.Fatalf("%+v %v", f, err)
	}
	if err := (PGStore{Pool: pool}).SaveMetrics(ctx, "99999999-9999-9999-9999-999999999999", MetricsFact{CheckedAt: time.Now(), Readable: true}); err != nil {
		t.Fatalf("an unknown vDCM must be ignored: %v", err)
	}
	if f, err := (PGStore{Pool: pool}).Metrics(ctx, "99999999-9999-9999-9999-999999999999"); err != nil || f != nil {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = $1`, id); err != nil {
		t.Fatal(err)
	}
	if f, _ := (PGStore{Pool: pool}).Metrics(ctx, id); f != nil {
		t.Fatalf("the fact outlived the vDCM: %+v", f)
	}
}
