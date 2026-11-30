//go:build integration

package live

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type env struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
}

func setup(t *testing.T) *env {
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
	e := &env{t: t, ctx: ctx, pool: pool}
	e.exec(`SELECT ensure_month_partitions('alarm_event'::regclass, 2, 3)`)
	e.exec(`DELETE FROM outbox`)
	return e
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

func (e *env) id(sql string, args ...any) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(e.ctx, sql, args...).Scan(&id); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

// world creates a vDCM with an entity that belongs to a service.
type world struct{ vdcm, entity, service string }

func (e *env) world(tag string) world {
	w := world{}
	w.vdcm = e.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`, "live-"+tag, "10.250.0."+tag)
	w.entity = e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'output_ts',$2,'News','UDP','{}'::jsonb) RETURNING id::text`, w.vdcm, "live-"+tag)
	w.service = e.id(`INSERT INTO service (name, anchor_key, health) VALUES ($1,$2,'OK') RETURNING id::text`, "live-svc-"+tag, "live:"+tag)
	e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, w.service, w.entity)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM alarm WHERE vdcm_id::text=$1`, w.vdcm)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM service WHERE id::text=$1`, w.service)
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM vdcm WHERE id::text=$1`, w.vdcm)
	})
	return w
}

func types(evs []Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

func find(evs []Event, typ string) *Event {
	for i := range evs {
		if evs[i].Type == typ {
			return &evs[i]
		}
	}
	return nil
}

// Each source announces nothing at start and one event per later change, and
// does not repeat itself.
func TestDetectorAnnouncesChangesOnce(t *testing.T) {
	e := setup(t)
	w := e.world("1")
	d := newDetector()
	if evs, err := d.poll(e.ctx, e.pool, 0); err != nil || len(evs) != 0 {
		t.Fatalf("priming pass: %v %v", types(evs), err)
	}
	poll := func() []Event {
		t.Helper()
		evs, err := d.poll(e.ctx, e.pool, 0)
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("a quiet database produced %v", types(evs))
	}

	// An alarm is raised on the entity and later cleared.
	alarm := e.id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','k1','Signal lost','critical',$2::uuid, now(),'open') RETURNING id::text`, w.vdcm, w.entity)
	e.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'raised', 'history')`, alarm)
	evs := poll()
	got := find(evs, TypeAlarmOpened)
	if got == nil || got.VDCMID != w.vdcm || len(got.ServiceIDs) != 1 || got.ServiceIDs[0] != w.service {
		t.Fatalf("raised alarm: %v %+v", types(evs), got)
	}
	var data map[string]any
	_ = json.Unmarshal(got.Data, &data)
	if data["id"] != alarm || data["severity"] != "critical" || data["name"] != "Signal lost" {
		t.Fatalf("alarm data: %s", got.Data)
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("the same alarm event was announced twice: %v", types(evs))
	}
	e.exec(`UPDATE alarm SET state='cleared', cleared_at=now(), updated_at=now() WHERE id=$1::uuid`, alarm)
	e.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'cleared', 'history')`, alarm)
	if evs := poll(); find(evs, TypeAlarmCleared) == nil {
		t.Fatalf("cleared alarm: %v", types(evs))
	}

	// Service health, a new service, a retired one.
	e.exec(`UPDATE service SET health='ALARM', health_since=now() WHERE id=$1::uuid`, w.service)
	evs = poll()
	if h := find(evs, TypeServiceHealthChanged); h == nil || h.ServiceIDs[0] != w.service {
		t.Fatalf("service health: %v", types(evs))
	}
	extra := e.id(`INSERT INTO service (name, anchor_key, health) VALUES ('live-extra','live:extra','OK') RETURNING id::text`)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM service WHERE id::text=$1`, extra) })
	if evs := poll(); find(evs, TypeServiceAdded) == nil {
		t.Fatalf("new service: %v", types(evs))
	}
	e.exec(`UPDATE service SET retired_at=now() + interval '1 second', health='UNKNOWN' WHERE id=$1::uuid`, extra)
	if evs := poll(); find(evs, TypeServiceRetired) == nil {
		t.Fatalf("retired service: %v", types(evs))
	}
	if evs := poll(); len(evs) != 0 {
		t.Fatalf("service events repeated: %v", types(evs))
	}

	// vDCM health (a column with no timestamp: found by comparing snapshots).
	e.exec(`UPDATE vdcm SET health='ALARM' WHERE id=$1::uuid`, w.vdcm)
	evs = poll()
	vh := find(evs, TypeVDCMHealthChanged)
	if vh == nil || vh.VDCMID != w.vdcm {
		t.Fatalf("vdcm health: %v", types(evs))
	}
	_ = json.Unmarshal(vh.Data, &data)
	if data["health"] != "ALARM" || data["previous"] != "OK" {
		t.Fatalf("vdcm data: %s", vh.Data)
	}

	// Incident lifecycle.
	inc := e.id(`INSERT INTO incident (title, severity, state, opened_at, updated_at) VALUES ('Input lost','critical','open', now(), now()) RETURNING id::text`)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM incident WHERE id::text=$1`, inc) })
	e.exec(`INSERT INTO incident_service (incident_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, inc, w.service)
	if evs := poll(); find(evs, TypeIncidentOpened) == nil {
		t.Fatalf("incident opened: %v", types(evs))
	}
	e.exec(`UPDATE incident SET state='acknowledged', ack_by='x', ack_at=now(), updated_at=now() + interval '2 seconds' WHERE id=$1::uuid`, inc)
	evs = poll()
	if u := find(evs, TypeIncidentUpdated); u == nil || len(u.ServiceIDs) != 1 || u.ServiceIDs[0] != w.service {
		t.Fatalf("incident updated: %v", types(evs))
	}
	e.exec(`UPDATE incident SET state='resolved', resolved_at=now(), updated_at=now() + interval '4 seconds' WHERE id=$1::uuid`, inc)
	if evs := poll(); find(evs, TypeIncidentResolved) == nil {
		t.Fatalf("incident resolved: %v", types(evs))
	}

	// A new path version.
	e.exec(`INSERT INTO service_path (service_id, version, graph, computed_at, content_hash) VALUES ($1::uuid, 1, '{}'::jsonb, now() + interval '5 seconds', 'h1')`, w.service)
	if evs := poll(); find(evs, TypePathUpdated) == nil {
		t.Fatalf("path: %v", types(evs))
	}
}

// A late commit (a lower alarm_event id that becomes visible after a higher one) is still announced.
func TestDetectorSeesLateCommittedAlarmEvents(t *testing.T) {
	e := setup(t)
	w := e.world("2")
	alarm := e.id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','k2','Late','warning',$2::uuid, now(),'open') RETURNING id::text`, w.vdcm, w.entity)
	d := newDetector()
	if _, err := d.poll(e.ctx, e.pool, 1); err != nil {
		t.Fatal(err)
	}
	// Transaction A takes the lower id but commits last.
	txA, err := e.pool.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer txA.Rollback(e.ctx) //nolint:errcheck
	if _, err := txA.Exec(e.ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'raised', 'history')`, alarm); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'severity_changed', 'history')`, alarm)
	first, err := d.poll(e.ctx, e.pool, 1)
	if err != nil || len(first) != 1 {
		t.Fatalf("first poll: %v %v", types(first), err)
	}
	if err := txA.Commit(e.ctx); err != nil {
		t.Fatal(err)
	}
	second, err := d.poll(e.ctx, e.pool, 1)
	if err != nil || len(second) != 1 || second[0].Type != TypeAlarmOpened {
		t.Fatalf("the late commit was lost: %v %v", types(second), err)
	}
}

// Two api replicas: one feed publishes (the other waits for the lock), both
// hubs receive the same events with the same seq, and a hub started later
// loads the recent outbox so that a client can resume against it.
func TestFeedAndBridgeAcrossReplicas(t *testing.T) {
	e := setup(t)
	w := e.world("3")
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()

	hubA, hubB := NewHub(Config{}, clock.Real{}), NewHub(Config{}, clock.Real{})
	for _, h := range []*Hub{hubA, hubB} {
		b := &Bridge{Pool: e.pool, Hub: h, Interval: 5 * time.Second}
		go b.Run(ctx)
	}
	// Two feeds compete for the advisory lock.
	for i := 0; i < 2; i++ {
		go (&Feed{Pool: e.pool, Interval: 100 * time.Millisecond}).Run(ctx)
	}
	time.Sleep(1500 * time.Millisecond) // let them prime

	waitFor := func(h *Hub, n int) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second) // well under the 5 s fallback poll: NOTIFY did it
		for h.Stats().Published < int64(n) {
			if time.Now().After(deadline) {
				var rows int
				var maxSeq int64
				_ = e.pool.QueryRow(e.ctx, `SELECT count(*), coalesce(max(seq),0) FROM outbox`).Scan(&rows, &maxSeq)
				t.Fatalf("hub has %d events, want %d (outbox: %d rows, max seq %d; hub last %d)", h.Stats().Published, n, rows, maxSeq, h.Last())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	// The feed that took the lock announced itself (feed.resync); the vDCM change is the second event.
	waitFor(hubA, 1)
	waitFor(hubB, 1)
	e.exec(`UPDATE vdcm SET health='WARNING' WHERE id=$1::uuid`, w.vdcm)
	waitFor(hubA, 2)
	waitFor(hubB, 2)
	if a, b := hubA.Last(), hubB.Last(); a != b || a == 0 {
		t.Fatalf("replicas disagree on seq: %d vs %d", a, b)
	}
	var rows int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM outbox WHERE key=$1`, TypeVDCMHealthChanged).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox holds %d vdcm events (%v), want 1: only one feed may publish", rows, err)
	}
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM outbox WHERE key=$1`, TypeFeedResync).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox holds %d feed.resync events (%v), want 1: only the feed that leads announces itself", rows, err)
	}

	// A replica that starts later knows the recent events and can serve a resume.
	late := NewHub(Config{}, clock.Real{})
	if err := (&Bridge{Pool: e.pool, Hub: late}).Load(ctx); err != nil {
		t.Fatal(err)
	}
	if late.Last() != hubA.Last() || late.Stats().Buffered != 2 {
		t.Fatalf("late replica: last %d buffered %d, want %d and 2", late.Last(), late.Stats().Buffered, hubA.Last())
	}
	c := newConn(late, nil, "u", "viewer")
	c.subs[1] = Subscription{Topic: TopicVDCMs}
	if err := late.register(c); err != nil {
		t.Fatal(err)
	}
	if !late.replay(c, late.Last()-1) || len(c.out) != 1 {
		t.Fatalf("resume against the late replica queued %d events, want 1", len(c.out))
	}
	if late.replay(c, late.Last()-100) {
		t.Fatal("a seq below the loaded range must ask for resync")
	}
}

// When nothing is in the outbox the floor is the newest seq ever handed out.
func TestLoadWithEmptyOutboxUsesTheSequence(t *testing.T) {
	e := setup(t)
	if err := Append(e.ctx, e.pool, []Event{{Type: TypeAlarmOpened}, {Type: TypeAlarmOpened}}); err != nil {
		t.Fatal(err)
	}
	var last int64
	_ = e.pool.QueryRow(e.ctx, `SELECT max(seq) FROM outbox`).Scan(&last)
	e.exec(`DELETE FROM outbox`)
	h := NewHub(Config{}, clock.Real{})
	if err := (&Bridge{Pool: e.pool, Hub: h}).Load(e.ctx); err != nil {
		t.Fatal(err)
	}
	if h.Last() != last {
		t.Fatalf("floor = %d, want the sequence's last value %d", h.Last(), last)
	}
}

// Rows in the outbox that are not events of this package are passed over.
func TestBridgeSkipsForeignRows(t *testing.T) {
	e := setup(t)
	e.exec(`INSERT INTO outbox (topic, key, payload) VALUES ('other','x','{"hello":1}'::jsonb)`)
	if err := Append(e.ctx, e.pool, []Event{{Type: TypeIncidentOpened}}); err != nil {
		t.Fatal(err)
	}
	h := NewHub(Config{}, clock.Real{})
	b := &Bridge{Pool: e.pool, Hub: h}
	if err := b.Poll(e.ctx); err != nil {
		t.Fatal(err)
	}
	if h.Stats().Published != 1 {
		t.Fatalf("published %d, want only our event", h.Stats().Published)
	}
}

// While a backup service is on air the alarms of its chain also reach the clients that watch the main service: the
// derived services (alarm_impact 'service' without a service_member) are part of the event's service ids.
func TestAlarmEventsCarryTheDerivedServices(t *testing.T) {
	e := setup(t)
	w := e.world("3")
	main := e.id(`INSERT INTO service (name, anchor_key, health) VALUES ('live-svc-main-3','live:main3','OK') RETURNING id::text`)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM service WHERE id::text=$1`, main) })
	d := newDetector()
	if _, err := d.poll(e.ctx, e.pool, 0); err != nil {
		t.Fatal(err)
	}
	alarm := e.id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','k3','Output lost','major',$2::uuid, now(),'open') RETURNING id::text`, w.vdcm, w.entity)
	e.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'raised', 'engine')`, alarm)
	evs, err := d.poll(e.ctx, e.pool, 0)
	if got := find(evs, TypeAlarmOpened); err != nil || got == nil || len(got.ServiceIDs) != 1 || got.ServiceIDs[0] != w.service {
		t.Fatalf("before the backup is on air: %v %+v %v", types(evs), got, err)
	}
	// The engine derives the main service and says so with a 'bound' event; a redundancy row is not a derived service.
	e.exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, alarm, main)
	e.exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, alarm, w.service)
	e.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid, now(), 'bound', 'engine', jsonb_build_object('serviceAdded', $2::text))`, alarm, main)
	evs, err = d.poll(e.ctx, e.pool, 0)
	got := find(evs, TypeAlarmUpdated)
	if err != nil || got == nil {
		t.Fatalf("bound: %v %v", types(evs), err)
	}
	ids := append([]string(nil), got.ServiceIDs...)
	sort.Strings(ids)
	want := []string{w.service, main}
	sort.Strings(want)
	if len(ids) != 2 || ids[0] != want[0] || ids[1] != want[1] {
		t.Errorf("service ids = %v, want the member and the derived service once each (%v)", ids, want)
	}
}
