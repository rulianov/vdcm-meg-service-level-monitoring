//go:build integration

package store

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

// Run with: VDCM_TEST_DATABASE_URL=postgres://... go test -tags=integration ./internal/store
// The database is wiped by this test; point it at a scratch database.
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return dsn
}

func TestMigrateRollbackMigrate(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := Rollback(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	if err := Rollback(ctx, dsn); err != nil {
		t.Fatalf("down migration: %v", err)
	}
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatalf("up again: %v", err)
	}
	v, pending, err := Current(ctx, dsn)
	if err != nil || v < 1 || pending {
		t.Fatalf("version %d pending %v err %v", v, pending, err)
	}
}

func TestEveryTableAcceptsARow(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	exec(`INSERT INTO ha_group (id, name, type) VALUES ('00000000-0000-0000-0000-0000000000a1','g','pair')`)
	exec(`INSERT INTO vdcm (id, name, mgmt_host, ha_group_id) VALUES ('00000000-0000-0000-0000-0000000000b1','v','10.0.0.1','00000000-0000-0000-0000-0000000000a1')`)
	exec(`INSERT INTO vdcm_credential (vdcm_id, kind, username, secret_enc) VALUES ('00000000-0000-0000-0000-0000000000b1','read','guest','k1:xx')`)
	exec(`INSERT INTO entity (id, vdcm_id, kind, native_id, sw_ref) VALUES ('00000000-0000-0000-0000-0000000000c1','00000000-0000-0000-0000-0000000000b1','source','n1','1-65532-6--')`)
	exec(`INSERT INTO entity (id, vdcm_id, kind, native_id) VALUES ('00000000-0000-0000-0000-0000000000c2','00000000-0000-0000-0000-0000000000b1','output_ts','n2')`)
	exec(`INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at) VALUES ('00000000-0000-0000-0000-0000000000c1','00000000-0000-0000-0000-0000000000b1','{"Input_TSLoss":0}',now(),now())`)
	exec(`UPDATE vdcm SET clock_skew_ms = -93952745225, clock_checked_at = now() WHERE id = '00000000-0000-0000-0000-0000000000b1'`)
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ('00000000-0000-0000-0000-0000000000c1','00000000-0000-0000-0000-0000000000c2','routes')`)
	exec(`INSERT INTO correlation_key (entity_id, key_type, key_value) VALUES ('00000000-0000-0000-0000-0000000000c1','udp','udp:233.1.1.1:50000')`)
	exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status) VALUES ('00000000-0000-0000-0000-0000000000c2','00000000-0000-0000-0000-0000000000c1','udp',0.9,'auto')`)
	exec(`INSERT INTO service (id, name) VALUES ('00000000-0000-0000-0000-0000000000d1','s')`)
	exec(`INSERT INTO service_member (service_id, entity_id) VALUES ('00000000-0000-0000-0000-0000000000d1','00000000-0000-0000-0000-0000000000c1')`)
	exec(`INSERT INTO service_path (service_id, version, graph) VALUES ('00000000-0000-0000-0000-0000000000d1',1,'{}')`)
	exec(`INSERT INTO hop (service_id, path_version, vdcm_id, stage, leg, active, health) VALUES ('00000000-0000-0000-0000-0000000000d1',1,'00000000-0000-0000-0000-0000000000b1',1,'main',true,'OK')`)
	exec(`INSERT INTO alarm (id, vdcm_id, origin, identity_key, name, severity, opened_at, state) VALUES ('00000000-0000-0000-0000-0000000000e1','00000000-0000-0000-0000-0000000000b1','vdcm','XGRESS|9|1|65532|6|65535|0','PID Error','major',now(),'open')`)
	exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ('00000000-0000-0000-0000-0000000000e1', now(), 'raised', 'history')`)
	exec(`INSERT INTO event (at, kind) VALUES (now(), 'discovery')`)
	exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ('service','00000000-0000-0000-0000-0000000000d1','OK', now())`)
	exec(`INSERT INTO audit_log (actor, action) VALUES ('t','test')`)
	exec(`INSERT INTO notification_channel (id, name, type) VALUES ('00000000-0000-0000-0000-0000000000f1','c','slack')`)
	exec(`INSERT INTO notification_delivery (channel_id, event, status) VALUES ('00000000-0000-0000-0000-0000000000f1','opened','queued')`)
	exec(`INSERT INTO outbox (topic, payload) VALUES ('t','{}')`)
	exec(`INSERT INTO lease (name, holder, expires_at) VALUES ('engine','a', now() + interval '15 seconds')`)

	// A second live alarm with the same identity must be rejected; a cleared one is allowed.
	if _, err := tx.ExecContext(ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, state)
		VALUES ('00000000-0000-0000-0000-0000000000b1','vdcm','XGRESS|9|1|65532|6|65535|0','PID Error','major',now(),'open')`); err == nil {
		t.Fatal("two live alarms with one identity must not be allowed")
	}
}

func TestDropOldPartitions(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("pgx", dsn)
	defer db.Close()
	// Create partitions 14 months back, then keep 13: exactly one is dropped.
	if _, err := db.ExecContext(ctx, `SELECT ensure_month_partitions('event', 14, 0)`); err != nil {
		t.Fatal(err)
	}
	var dropped int
	if err := db.QueryRowContext(ctx, `SELECT drop_old_partitions('event', 13)`).Scan(&dropped); err != nil {
		t.Fatal(err)
	}
	if dropped < 1 {
		t.Fatalf("dropped %d partitions, want at least 1", dropped)
	}
}

// Two monitor processes that start together (a split-role deployment, a restart overlap) must not both apply the
// migrations: without a lock the second one fails halfway ("duplicate key ... pg_proc_proname_args_nsp_index").
func TestConcurrentMigrateIsSerialised(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if err := Rollback(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	const n = 4
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { errs <- Migrate(ctx, dsn) }()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Errorf("concurrent Migrate: %v", err)
		}
	}
	if v, pending, err := Current(ctx, dsn); err != nil || v < 1 || pending {
		t.Fatalf("version %d pending %v err %v", v, pending, err)
	}
}
