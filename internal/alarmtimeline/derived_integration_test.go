//go:build integration

package alarmtimeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// While a backup service is on air the alarms of its chain are on the timeline of the main service as well: the
// alarm_impact 'service' rows the incident engine writes without a service_member (service.DerivedImpactSQL).
func TestIntegrationIntervalsIncludeDerivedAlarms(t *testing.T) {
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
	vid := one(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tld-"+tag, fmt.Sprintf("10.253.%d.3", b[0]))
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

	base := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	var seq int
	alarmRow := func(entity, name string, min int) string {
		seq++
		return one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
			VALUES ($1::uuid,'vdcm',$2,$3,'major','other',$4::uuid,$5,'open') RETURNING id::text`,
			vid, fmt.Sprintf("%s-%d", tag, seq), name, entity, base.Add(time.Duration(min)*time.Minute))
	}
	impact := func(alarm, service, kind string) {
		exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)`, alarm, service, kind)
	}
	alarmRow(ex, "Member alarm", 1)
	chain := alarmRow(ey, "Chain alarm", 2)
	both := alarmRow(ex, "Both alarm", 3)
	redundant := alarmRow(ey, "Redundancy alarm", 4)
	impact(chain, main, "service")
	impact(both, main, "service") // the entity is a member too: one interval
	impact(redundant, main, "redundancy")

	s := &Service{Store: PGStore{Pool: pool}, Clock: clock.NewFake(base.Add(time.Hour))}
	timeline := func(svc string, limit int) *Response {
		t.Helper()
		resp, err := s.Timeline(ctx, Request{Kind: ScopeService, ID: svc, From: base.Add(-time.Hour), To: base.Add(2 * time.Hour), Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	names := func(r *Response) []string {
		var out []string
		for _, it := range r.Intervals {
			out = append(out, it.Name)
		}
		slices.Sort(out)
		return out
	}
	r := timeline(main, 0)
	if got := names(r); !slices.Equal(got, []string{"Both alarm", "Chain alarm", "Member alarm"}) || r.Total != 3 {
		t.Fatalf("main service: %v total %d", got, r.Total)
	}
	// The backup service keeps its own alarms (the redundancy one belongs to its entity); a derived row does not move them.
	if got := names(timeline(backup, 0)); !slices.Equal(got, []string{"Chain alarm", "Redundancy alarm"}) {
		t.Fatalf("backup service: %v", got)
	}
	// The count of the cut is the same set: each alarm once.
	r = timeline(main, 2)
	if len(r.Intervals) != 2 || r.Total != 3 || !r.Truncated {
		t.Fatalf("cut to 2: %d intervals, total %d, truncated %v", len(r.Intervals), r.Total, r.Truncated)
	}
	// Without the derived rows the main service is back to its members.
	exec(`DELETE FROM alarm_impact WHERE service_id=$1::uuid`, main)
	if got := names(timeline(main, 0)); !slices.Equal(got, []string{"Both alarm", "Member alarm"}) {
		t.Fatalf("main service when standby: %v", got)
	}
}
