//go:build integration

package timeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
)

// While a backup service is on air the raise and the clear of the alarms of its chain are items of the main service
// as well (the alarm_impact 'service' rows without a service_member, service.DerivedImpactSQL), each alarm once.
func TestAlarmItemsIncludeDerivedAlarms(t *testing.T) {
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
	tag := hex.EncodeToString(b)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	vid := one(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tld-"+tag, fmt.Sprintf("10.253.%d.5", b[0]))
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, "tld-"+tag+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid)
	})
	entity := func(native, name string) string {
		return one(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'source',$2,$3) RETURNING id::text`, vid, native, name)
	}
	ex, ey := entity("s1", "Main input"), entity("s2", "Chain input")
	main := one(`INSERT INTO service (name, anchor_key) VALUES ('Main', $1) RETURNING id::text`, "tld-"+tag+"-x")
	backup := one(`INSERT INTO service (name, anchor_key) VALUES ('Backup', $1) RETURNING id::text`, "tld-"+tag+"-y")
	exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid), ($3::uuid,$4::uuid)`, main, ex, backup, ey)

	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	var seq int
	alarmRow := func(entity, name string, min int) string {
		seq++
		id := one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, cleared_at, state)
			VALUES ($1::uuid,'vdcm',$2,$3,'major','other',$4::uuid,$5,$6,'cleared') RETURNING id::text`,
			vid, fmt.Sprintf("%s-%d", tag, seq), name, entity, at.Add(time.Duration(min)*time.Minute), at.Add(time.Duration(min+1)*time.Minute))
		for i, kind := range []string{"raised", "cleared"} {
			exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,'history','{}')`, id, at.Add(time.Duration(min+i)*time.Minute), kind)
		}
		// A late bound event (a service added to the alarm) is not an item.
		exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'bound','history','{"serviceAdded":true}')`, id, at.Add(time.Duration(min)*time.Minute))
		return id
	}
	impact := func(alarm, service, kind string) {
		exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)`, alarm, service, kind)
	}
	member := alarmRow(ex, "Member alarm", 1)
	chain := alarmRow(ey, "Chain alarm", 3)
	both := alarmRow(ex, "Both alarm", 5)
	redundant := alarmRow(ey, "Redundancy alarm", 7)
	impact(chain, main, "service")
	impact(both, main, "service")
	impact(redundant, main, "redundancy")

	items := func(svc string) []string {
		t.Helper()
		got, err := (&Builder{Pool: pool}).alarms(ctx, svc, sla.Span{From: at.Add(-time.Hour), To: at.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range got {
			out = append(out, it.AlarmID+" "+it.Sub)
		}
		slices.Sort(out)
		return out
	}
	want := func(ids ...string) []string {
		var out []string
		for _, id := range ids {
			out = append(out, id+" cleared", id+" raised")
		}
		slices.Sort(out)
		return out
	}
	if got := items(main); !slices.Equal(got, want(member, chain, both)) {
		t.Fatalf("main service: %v", got)
	}
	if got := items(backup); !slices.Equal(got, want(chain, redundant)) {
		t.Fatalf("backup service: %v", got)
	}
	exec(`DELETE FROM alarm_impact WHERE service_id=$1::uuid`, main)
	if got := items(main); !slices.Equal(got, want(member, both)) {
		t.Fatalf("main service when standby: %v", got)
	}
}
