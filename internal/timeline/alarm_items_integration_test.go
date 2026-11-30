//go:build integration

package timeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
)

// A raise and its clear are two items of one alarm: same title with the PID, `sub` says raised or cleared.
func TestAlarmItemsSayWhichAlarmAndWhichEvent(t *testing.T) {
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	var vid, ent, svc, alarmID string
	one := func(dst *string, q string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	one(&vid, `INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tli-"+hex.EncodeToString(b), fmt.Sprintf("10.253.%d.7", b[0]))
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key=$1`, "tli-"+hex.EncodeToString(b))
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid)
	})
	one(&ent, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'source','s1','Input') RETURNING id::text`, vid)
	one(&svc, `INSERT INTO service (name, anchor_key) VALUES ('Svc', $1) RETURNING id::text`, "tli-"+hex.EncodeToString(b))
	if _, err := pool.Exec(ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, svc, ent); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	one(&alarmID, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, subject, detail, opened_at, cleared_at, state)
		VALUES ($1::uuid,'vdcm','XGRESS|933|1|0|1|65535|65535','PTS Error','minor','etr290_p2',$2::uuid,'Board 1, Port 1, TS 1','{"measureDetail":{"PID":["481"]}}',$3,$4,'cleared') RETURNING id::text`,
		vid, ent, at, at.Add(time.Second))
	for _, ev := range []struct {
		kind string
		at   time.Time
	}{{"raised", at}, {"cleared", at.Add(time.Second)}} {
		if _, err := pool.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,'history','{}')`, alarmID, ev.at, ev.kind); err != nil {
			t.Fatal(err)
		}
	}
	items, err := (&Builder{Pool: pool}).alarms(ctx, svc, sla.Span{From: at.Add(-time.Hour), To: at.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Sub != "raised" || items[1].Sub != "cleared" {
		t.Fatalf("%+v", items)
	}
	for _, it := range items {
		if it.Title != "PTS Error (PID 481)" || it.AlarmID != alarmID {
			t.Fatalf("both items name the same alarm and its PID: %+v", it)
		}
	}
}
