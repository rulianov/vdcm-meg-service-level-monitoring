//go:build integration

package main

import (
	"context"
	"os"
	"testing"

	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/store"
)

// The SQL behind the system page runs against the real schema: reachability,
// the schema version, vDCM names, open alarms and the notification queue.
func TestSelfMonitorReadsTheRealDatabase(t *testing.T) {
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
	defer pool.Close()

	cfg := config.Default()
	sm := newSelfMonitor(cfg)
	sm.attachDB(pool, dsn)
	sm.svc.CacheFor = -1
	rep := sm.svc.Report(ctx)

	if !rep.Database.OK || rep.Database.SchemaVersion == nil || *rep.Database.SchemaVersion < 12 || rep.Database.MigrationsPending {
		t.Fatalf("database: %+v", rep.Database)
	}
	if rep.Alarms == nil {
		t.Fatal("the open-alarm query failed")
	}
	if !rep.Notifications.Available || rep.Notifications.Queue == nil {
		t.Fatalf("the notification queue table exists in this schema: %+v", rep.Notifications)
	}
	if len(rep.Roles) != 4 || len(rep.AbsentRoles) != 0 {
		t.Fatalf("roles: %v absent %v", rep.Roles, rep.AbsentRoles)
	}
	// Names for a vDCM that exists.
	if _, err := sm.svc.Names(ctx); err != nil {
		t.Fatalf("names: %v", err)
	}
	// Without the table the queue reads as "not available", not as an error of the report.
	if _, err := pool.Exec(ctx, `ALTER TABLE notification_delivery RENAME TO notification_delivery_hidden`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `ALTER TABLE notification_delivery_hidden RENAME TO notification_delivery`)
	}()
	rep = sm.svc.Report(ctx)
	if rep.Notifications.Available || rep.Status == "critical" {
		t.Fatalf("a missing queue is tolerated: %+v status %s", rep.Notifications, rep.Status)
	}
}
