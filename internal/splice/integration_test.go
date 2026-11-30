//go:build integration

package splice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/timeline"
)

// fakeReader stands in for a vDCM client. It records every call.
type fakeReader struct {
	mu         sync.Mutex
	cfg        map[string]vdcm.SpliceConfig // by native id; a missing id is "not offered"
	cfgErr     map[string]error
	status     map[string]vdcm.DpiStatus // a missing id is "not offered"
	statusErr  map[string]error
	cfgCalls   []string
	stateCalls []string
	inflight   atomic.Int32
	maxInfl    atomic.Int32
	delay      time.Duration
}

func newFakeReader() *fakeReader {
	return &fakeReader{cfg: map[string]vdcm.SpliceConfig{}, cfgErr: map[string]error{},
		status: map[string]vdcm.DpiStatus{}, statusErr: map[string]error{}}
}

func (f *fakeReader) enter() {
	n := f.inflight.Add(1)
	for {
		m := f.maxInfl.Load()
		if n <= m || f.maxInfl.CompareAndSwap(m, n) {
			break
		}
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
}

func (f *fakeReader) SpliceConfig(_ context.Context, id string) (vdcm.SpliceConfig, bool, error) {
	f.enter()
	defer f.inflight.Add(-1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfgCalls = append(f.cfgCalls, id)
	if err := f.cfgErr[id]; err != nil {
		return vdcm.SpliceConfig{}, false, err
	}
	c, ok := f.cfg[id]
	return c, ok, nil
}

func (f *fakeReader) DpiStatus(_ context.Context, id string) (vdcm.DpiStatus, bool, error) {
	f.enter()
	defer f.inflight.Add(-1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stateCalls = append(f.stateCalls, id)
	if err := f.statusErr[id]; err != nil {
		return vdcm.DpiStatus{}, false, err
	}
	s, ok := f.status[id]
	return s, ok, nil
}

func (f *fakeReader) set(id, source string, errCode int, next int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[id] = vdcm.DpiStatus{Source: source, SourceRaw: source, Error: errCode, NextSpliceInterval: next, AdServers: []string{"192.0.2.12:1112"}}
}

func (f *fakeReader) counts() (cfg, state int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.cfgCalls), len(f.stateCalls)
}

func (f *fakeReader) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfgCalls, f.stateCalls = nil, nil
}

func (f *fakeReader) source() ReaderSource {
	return func(context.Context, string) (Reader, error) { return f, nil }
}

type rig struct {
	t    *testing.T
	ctx  context.Context
	dsn  string
	pool *pgxpool.Pool
	vdcm string
	clk  *clock.Fake
	rd   *fakeReader
}

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return d
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d := dsn(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	r := &rig{t: t, ctx: ctx, dsn: d, pool: pool, clk: clock.NewFake(time.Now().UTC().Truncate(time.Second)), rd: newFakeReader()}
	err = pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_state, svc_metrics_state, host_metrics_state, health)
		VALUES ($1,$2,'up','up','up','OK') RETURNING id::text`, fmt.Sprintf("splice-it-%d", time.Now().UnixNano()),
		fmt.Sprintf("10.251.%d.%d", time.Now().UnixNano()%250, time.Now().UnixNano()/7%250)).Scan(&r.vdcm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, r.vdcm)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.vdcm)
	})
	return r
}

// outSvc inserts an output service entity and returns its id; its native id is name.
func (r *rig) outSvc(name string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service',$2,$2) RETURNING id::text`,
		r.vdcm, name).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *rig) discoverer() *Discoverer {
	return &Discoverer{Q: r.pool, Reader: r.rd.source(), Clock: r.clk}
}

func (r *rig) poller(perTick int) *Poller {
	return &Poller{Q: r.pool, Reader: r.rd.source(), PerTick: perTick, Clock: r.clk}
}

type row struct {
	mode, lss, state, name string
	paused                 bool
	since, observed        *time.Time
	lastErr                *int
	next                   *int64
	ad                     []string
}

func (r *rig) row(entity string) (row, bool) {
	r.t.Helper()
	var w row
	err := r.pool.QueryRow(r.ctx, `SELECT mode, lss_mode, state, splice_name, paused, state_since, observed_at, last_error, next_splice_s, ad_servers
		FROM splice_channel WHERE entity_id=$1::uuid`, entity).Scan(&w.mode, &w.lss, &w.state, &w.name, &w.paused, &w.since, &w.observed, &w.lastErr, &w.next, &w.ad)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, false
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return w, true
}

// ---------------------------------------------------------------- migration

func TestMigration00030UpAndDown(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("pgx", d)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exists := func(table string) bool {
		var ok bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !exists("splice_channel") || !exists("redundancy_group") {
		t.Fatal("tables missing after Up")
	}
	sub, err := fs.Sub(store.Migrations(), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 29); err != nil {
		t.Fatalf("down to 29: %v", err)
	}
	if exists("splice_channel") {
		t.Fatal("00030 Down must drop splice_channel")
	}
	if !exists("redundancy_group") {
		t.Fatal("00030 Down must leave 00029 alone")
	}
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if !exists("splice_channel") {
		t.Fatal("splice_channel missing after Up again")
	}
}

func TestTableConstraintsAndCascade(t *testing.T) {
	r := newRig(t)
	e := r.outSvc("svc-c")
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO splice_channel (entity_id, vdcm_id, state) VALUES ($1::uuid,$2::uuid,'bogus')`, e, r.vdcm); err == nil {
		t.Fatal("the state CHECK must refuse an unknown state")
	}
	for _, s := range []string{"", "primary", "insertion", "alternate"} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO splice_channel (entity_id, vdcm_id, state) VALUES ($1::uuid,$2::uuid,$3)
			ON CONFLICT (entity_id) DO UPDATE SET state=EXCLUDED.state`, e, r.vdcm, s); err != nil {
			t.Fatalf("state %q: %v", s, err)
		}
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO splice_channel (entity_id, vdcm_id) VALUES ('00000000-0000-0000-0000-00000000dead',$1::uuid)`, r.vdcm); err == nil {
		t.Fatal("a channel needs an entity")
	}
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM entity WHERE id=$1::uuid`, e); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM splice_channel WHERE vdcm_id=$1::uuid`, r.vdcm); n != 0 {
		t.Fatal("deleting the entity must delete its channel")
	}
	e2 := r.outSvc("svc-d")
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO splice_channel (entity_id, vdcm_id) VALUES ($1::uuid,$2::uuid)`, e2, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM event WHERE vdcm_id=$1::uuid`, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM vdcm WHERE id=$1::uuid`, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM splice_channel WHERE entity_id=$1::uuid`, e2); n != 0 {
		t.Fatal("deleting the vdcm must delete its channels")
	}
}

// ---------------------------------------------------------------- discovery

func (r *rig) config(name, dpi, lss string, paused bool, spliceName string) {
	r.rd.cfg[name] = vdcm.SpliceConfig{DPIMode: dpi, LSSMode: lss, Paused: paused, SpliceName: spliceName}
}

func TestDiscoveryKeepsOnlySpliceCapableServices(t *testing.T) {
	r := newRig(t)
	a, b, c, d, e := r.outSvc("A"), r.outSvc("B"), r.outSvc("C"), r.outSvc("D"), r.outSvc("E")
	r.config("A", "AdInsertion", "Disabled", true, "Splice1")
	r.config("B", "Disabled", "Disabled", false, "")
	r.config("C", "Disabled", "Enabled", false, "")
	// D: not offered (403/404/410). E: fails with a device error.
	r.rd.cfgErr["E"] = fmt.Errorf("%w: boom", vdcm.ErrEndpointFailed)

	res, err := r.discoverer().Discover(r.ctx, r.vdcm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Services != 5 || res.Read != 3 || res.Enabled != 2 || res.NotOffered != 1 || res.Failed != 1 || res.Inserted != 2 || res.Aborted {
		t.Fatalf("%+v", res)
	}
	ra, okA := r.row(a)
	if !okA || ra.mode != "AdInsertion" || ra.lss != "" || !ra.paused || ra.name != "Splice1" || ra.state != "" {
		t.Fatalf("A: %+v %v", ra, okA)
	}
	rc, okC := r.row(c)
	if !okC || rc.mode != "" || rc.lss != "Enabled" {
		t.Fatalf("C (lss only): %+v %v", rc, okC)
	}
	for name, id := range map[string]string{"B": b, "D": d, "E": e} {
		if _, ok := r.row(id); ok {
			t.Errorf("%s must not be a channel", name)
		}
	}

	// Only A (DPI) is pollable; LSS-only C is stored but never polled.
	chans, err := ListPollable(r.ctx, r.pool, r.vdcm)
	if err != nil || len(chans) != 1 || chans[0].EntityID != a || chans[0].NativeID != "A" {
		t.Fatalf("pollable: %+v %v", chans, err)
	}
}

func TestDiscoveryDeletesWhenDisabledAndKeepsWhenUnreadable(t *testing.T) {
	r := newRig(t)
	a, b := r.outSvc("A"), r.outSvc("B")
	r.config("A", "AdInsertion", "", false, "S1")
	r.config("B", "LPI", "", false, "S2")
	dc := r.discoverer()
	if _, err := dc.Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	// Give A a polled state, then reconfigure: A keeps its state, B turns DPI off.
	if _, err := r.poller(20).Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 0, 5)
	r.rd.set("B", "Primary", 0, 5)
	if _, err := r.poller(20).Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.row(a); w.state != "insertion" {
		t.Fatalf("A state %q", w.state)
	}
	r.config("A", "AdInsertion", "", false, "S1-renamed")
	r.config("B", "Disabled", "Disabled", false, "")
	res, err := dc.Discover(r.ctx, r.vdcm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Updated != 1 || res.Deleted != 1 {
		t.Fatalf("%+v", res)
	}
	if w, ok := r.row(a); !ok || w.state != "insertion" || w.name != "S1-renamed" || w.since == nil || w.observed == nil {
		t.Fatalf("re-discovery must keep the polled state: %+v", w)
	}
	if _, ok := r.row(b); ok {
		t.Fatal("B must be deleted when its modes are Disabled")
	}

	// A read that fails (device error, or refusal) leaves the row alone.
	r.rd.cfgErr["A"] = fmt.Errorf("%w: boom", vdcm.ErrEndpointFailed)
	res, err = dc.Discover(r.ctx, r.vdcm)
	if err != nil || res.Failed != 1 || res.Deleted != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	delete(r.rd.cfgErr, "A")
	delete(r.rd.cfg, "A") // now "not offered"
	if _, err := dc.Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.row(a); !ok {
		t.Fatal("a refused read must not delete the row")
	}

	// DPI turned off but LSS on: the row stays, the polled state goes.
	r.config("A", "Disabled", "Enabled", false, "")
	if _, err := dc.Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if w, ok := r.row(a); !ok || w.mode != "" || w.lss != "Enabled" || w.state != "" || w.lastErr != nil || w.next != nil || len(w.ad) != 0 {
		t.Fatalf("%+v", w)
	}
}

func TestDiscoveryRemovedEntityLosesItsChannel(t *testing.T) {
	r := newRig(t)
	a := r.outSvc("A")
	r.config("A", "AdInsertion", "", false, "")
	dc := r.discoverer()
	if _, err := dc.Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.row(a); !ok {
		t.Fatal("no channel")
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET removed_at=now() WHERE id=$1::uuid`, a); err != nil {
		t.Fatal(err)
	}
	// No live output service is left: no device call at all, and the row is cleaned.
	r.rd.reset()
	res, err := dc.Discover(r.ctx, r.vdcm)
	if err != nil || res.Services != 0 || res.Deleted != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if c, _ := r.rd.counts(); c != 0 {
		t.Fatalf("%d device calls for a device without output services", c)
	}
}

func TestDiscoveryFatalErrorWritesNothing(t *testing.T) {
	r := newRig(t)
	a := r.outSvc("A")
	r.outSvc("B")
	r.config("A", "AdInsertion", "", false, "")
	r.rd.cfgErr["B"] = fmt.Errorf("%w: down", vdcm.ErrUnreachable)
	_, err := r.discoverer().Discover(r.ctx, r.vdcm)
	if !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := r.row(a); ok {
		t.Fatal("an unreachable device must not write a partial discovery")
	}
	// The failed round is retried after DiscoverRetry, not on the next tick.
	dc := r.discoverer()
	dc.note(r.vdcm, false)
	if dc.Due(r.vdcm) {
		t.Fatal("retry too early")
	}
}

func TestDiscoveryStopsWhenTheDeviceRefusesEverything(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 12; i++ {
		r.outSvc(fmt.Sprintf("svc-%02d", i)) // no config: every read is "not offered"
	}
	dc := r.discoverer()
	res, err := dc.Discover(r.ctx, r.vdcm)
	if err != nil || !res.Aborted || res.Enabled != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if c, _ := r.rd.counts(); c < notOfferedAbort || c > notOfferedAbort+DiscoverConcurrency-1 {
		t.Fatalf("%d reads of 12 services, want %d..%d", c, notOfferedAbort, notOfferedAbort+DiscoverConcurrency-1)
	}
	// An aborted round counts as done for the hour.
	if dc.Due(r.vdcm) {
		t.Fatal("an aborted round must not be retried at once")
	}
}

func TestDiscoveryDoesNotAbortOnceOneServiceAnswers(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 10; i++ {
		r.outSvc(fmt.Sprintf("svc-%02d", i))
	}
	r.config("svc-00", "Disabled", "Disabled", false, "") // answers, not a channel: the account is allowed
	if res, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil || res.Aborted {
		t.Fatalf("%+v %v", res, err)
	}
	if c, _ := r.rd.counts(); c != 10 {
		t.Fatalf("%d reads, want 10", c)
	}
}

func TestDiscoveryReadsAtMostTwoAtATime(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("svc-%02d", i)
		r.outSvc(name)
		r.config(name, "Disabled", "Disabled", false, "")
	}
	r.rd.delay = 15 * time.Millisecond
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if m := r.rd.maxInfl.Load(); m > DiscoverConcurrency || m < 1 {
		t.Fatalf("max in flight %d, want <= %d", m, DiscoverConcurrency)
	}
	if c, _ := r.rd.counts(); c != 12 {
		t.Fatalf("%d reads, want one per service", c)
	}
}

func TestDiscoveryTickIsOneReadPerServicePerHour(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("svc-%02d", i)
		r.outSvc(name)
		r.config(name, "Disabled", "Disabled", false, "")
	}
	dc := r.discoverer()
	// 3 hours of one tick per minute: three rounds, 6 reads each. A device without DPI costs 6 reads per hour.
	for i := 0; i < 180; i++ {
		if err := dc.Tick(r.ctx, r.vdcm); err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(time.Minute)
	}
	if c, _ := r.rd.counts(); c != 18 {
		t.Fatalf("%d reads in 3 hours for 6 services, want 18", c)
	}
}

// ---------------------------------------------------------------- polling

func (r *rig) channel(name, mode string) string {
	r.t.Helper()
	id := r.outSvc(name)
	r.config(name, mode, "", false, "Splice-"+name)
	return id
}

func (r *rig) events(entity string) []map[string]any {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT payload FROM event WHERE kind='splice_state' AND entity_id=$1::uuid ORDER BY at, id`, entity)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			r.t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestPollRecordsStatesAndWritesEventsOnChange(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	var changes []Change
	p := r.poller(20)
	p.OnChange = func(c Change) { changes = append(changes, c) }

	tick := func(source string, errCode int, next int64) {
		t.Helper()
		r.rd.set("A", source, errCode, next)
		r.clk.Advance(30 * time.Second)
		if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
			t.Fatal(err)
		}
	}
	tick("Primary", 0, 120)
	w, _ := r.row(a)
	if w.state != "primary" || w.since == nil || w.observed == nil || w.next == nil || *w.next != 120 || len(w.ad) != 1 {
		t.Fatalf("after first poll: %+v", w)
	}
	firstSince := *w.since
	if len(r.events(a)) != 0 {
		t.Fatal("the first sight of a channel in primary is not an event")
	}

	tick("Primary", 0, 90) // no change: Since stays, observed moves
	w, _ = r.row(a)
	if !w.since.Equal(firstSince) || !w.observed.After(firstSince) || *w.next != 90 {
		t.Fatalf("no change must keep Since: %+v", w)
	}
	if len(changes) != 0 {
		t.Fatalf("changes: %+v", changes)
	}

	tick("Insertion", 0, 30)
	w, _ = r.row(a)
	if w.state != "insertion" || !w.since.After(firstSince) {
		t.Fatalf("insertion: %+v", w)
	}
	insertionSince := *w.since

	tick("Primary", 4, 600)
	w, _ = r.row(a)
	if w.state != "primary" || !w.since.After(insertionSince) || w.lastErr == nil || *w.lastErr != 4 {
		t.Fatalf("back to primary: %+v", w)
	}

	ev := r.events(a)
	if len(ev) != 2 {
		t.Fatalf("events: %v", ev)
	}
	if ev[0]["from"] != "primary" || ev[0]["to"] != "insertion" || ev[1]["from"] != "insertion" || ev[1]["to"] != "primary" ||
		ev[1]["error"] != float64(4) || ev[0]["name"] != "Splice-A" || ev[0]["service"] != "A" {
		t.Fatalf("payloads: %v", ev)
	}
	if len(changes) != 2 || changes[0].From != "primary" || changes[0].To != "insertion" || changes[0].ServiceEntityID != a || changes[0].VDCMID != r.vdcm {
		t.Fatalf("OnChange: %+v", changes)
	}

	// Alternate is a state too (seamless alternates) and gets an event.
	tick("Alternate", 0, 0)
	if w, _ = r.row(a); w.state != "alternate" || len(r.events(a)) != 3 {
		t.Fatalf("alternate: %+v events %d", w, len(r.events(a)))
	}
}

func TestPollFirstSightInInsertionIsAnEvent(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "LPI")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 0, 0)
	if _, err := r.poller(20).Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	ev := r.events(a)
	if len(ev) != 1 || ev[0]["from"] != "" || ev[0]["to"] != "insertion" {
		t.Fatalf("%v", ev)
	}
}

func TestPollUnknownSourceAndNotOffered(t *testing.T) {
	r := newRig(t)
	a, b := r.channel("A", "AdInsertion"), r.channel("B", "AdInsertion")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.status["A"] = vdcm.DpiStatus{Source: "", SourceRaw: "Bumper"} // a value the monitor does not know
	// B has no status: the device refuses it.
	p := r.poller(20)
	p.NotOfferedFor = time.Hour
	res, err := p.Tick(r.ctx, r.vdcm)
	if err != nil || res.Observed != 1 || res.NotOffered != 1 || res.Changed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if w, _ := r.row(a); w.state != "" || w.observed == nil {
		t.Fatalf("unknown source is state '' but observed: %+v", w)
	}
	if w, _ := r.row(b); w.state != "" || w.observed == nil {
		t.Fatalf("not offered: %+v", w)
	}
	if len(r.events(a))+len(r.events(b)) != 0 {
		t.Fatal("no event for an unknown state")
	}

	// B is not polled again for an hour; A is polled every tick.
	r.rd.reset()
	for i := 0; i < 5; i++ {
		r.clk.Advance(30 * time.Second)
		if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
			t.Fatal(err)
		}
	}
	r.rd.mu.Lock()
	calls := append([]string(nil), r.rd.stateCalls...)
	r.rd.mu.Unlock()
	for _, c := range calls {
		if c == "B" {
			t.Fatal("a refused service was polled again within the hour")
		}
	}
	if len(calls) != 5 {
		t.Fatalf("calls %v", calls)
	}
	// After the hour it is tried again (and a status that now answers is recorded).
	r.rd.set("B", "Insertion", 0, 1)
	r.clk.Advance(time.Hour)
	if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.row(b); w.state != "insertion" {
		t.Fatalf("B after the hour: %+v", w)
	}
}

func TestPollNotOfferedClearsAnOldState(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 0, 0)
	p := r.poller(20)
	if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	delete(r.rd.status, "A")
	r.clk.Advance(time.Minute)
	if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	w, _ := r.row(a)
	if w.state != "" || w.lastErr != nil || w.next != nil || len(w.ad) != 0 {
		t.Fatalf("%+v", w)
	}
	if n := len(r.events(a)); n != 1 {
		t.Fatalf("a change to unknown is stored but not an event; events %d", n)
	}
}

func TestPollErrorsKeepTheStoredState(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	r.channel("B", "AdInsertion")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 0, 0)
	r.rd.set("B", "Primary", 0, 0)
	p := r.poller(20)
	if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	before, _ := r.row(a)

	// A device failure on one service: the state stays and the other service is still read.
	r.rd.statusErr["A"] = fmt.Errorf("%w: boom", vdcm.ErrEndpointFailed)
	r.clk.Advance(30 * time.Second)
	res, err := p.Tick(r.ctx, r.vdcm)
	if err != nil || res.Failed != 1 || res.Observed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	after, _ := r.row(a)
	if after.state != "insertion" || !after.observed.Equal(*before.observed) {
		t.Fatalf("a failed read must change nothing: %+v -> %+v", before, after)
	}

	// An unreachable device fails the tick and changes nothing.
	r.rd.statusErr["B"] = fmt.Errorf("%w: down", vdcm.ErrUnreachable)
	delete(r.rd.statusErr, "A")
	r.clk.Advance(30 * time.Second)
	if _, err := p.Tick(r.ctx, r.vdcm); !errors.Is(err, vdcm.ErrUnreachable) {
		t.Fatalf("err = %v", err)
	}
}

func TestPollIsBoundedPerTickAndCoversEveryChannel(t *testing.T) {
	r := newRig(t)
	const n = 45
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("ch-%02d", i)
		ids[i] = r.channel(name, "AdInsertion")
		r.rd.set(name, "Primary", 0, 0)
	}
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.reset()
	p := r.poller(0) // default: 20 per tick
	var per []int
	seen := map[string]int{}
	for tick := 0; tick < 3; tick++ {
		res, err := p.Tick(r.ctx, r.vdcm)
		if err != nil {
			t.Fatal(err)
		}
		per = append(per, res.Read)
		r.clk.Advance(PollInterval)
	}
	if per[0] != 20 || per[1] != 20 || per[2] != 5 {
		t.Fatalf("reads per tick %v, want [20 20 5]", per)
	}
	r.rd.mu.Lock()
	for _, c := range r.rd.stateCalls {
		seen[c]++
	}
	r.rd.mu.Unlock()
	if len(seen) != n {
		t.Fatalf("%d channels read in 3 ticks, want %d", len(seen), n)
	}
	for c, k := range seen {
		if k != 1 {
			t.Fatalf("%s read %d times in one round", c, k)
		}
	}
	// A fourth tick starts the next round at the first channel.
	r.rd.reset()
	if res, err := p.Tick(r.ctx, r.vdcm); err != nil || res.Read != 20 {
		t.Fatalf("%+v %v", res, err)
	}
	if r.count(`SELECT count(*) FROM splice_channel WHERE vdcm_id=$1::uuid AND state='primary'`, r.vdcm) != 20+20+5 {
		t.Fatal("every channel must have a state after the round")
	}
}

// The rate: over ten minutes of 30 s ticks, a device with 100 DPI channels is read at most 40 times per minute, a
// device with one channel twice per minute, and a device with none not at all.
func TestPollRateIsBounded(t *testing.T) {
	for _, tc := range []struct {
		channels  int
		perMinute float64
		max       float64
	}{{0, 0, 0}, {1, 2, 2}, {5, 10, 10}, {100, 40, 40}} {
		t.Run(fmt.Sprintf("%d channels", tc.channels), func(t *testing.T) {
			r := newRig(t)
			for i := 0; i < tc.channels; i++ {
				name := fmt.Sprintf("ch-%03d", i)
				r.channel(name, "AdInsertion")
				r.rd.set(name, "Primary", 0, 0)
			}
			if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
				t.Fatal(err)
			}
			r.rd.reset()
			p := r.poller(0)
			const ticks = 20 // ten minutes
			for i := 0; i < ticks; i++ {
				if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
					t.Fatal(err)
				}
				r.clk.Advance(PollInterval)
			}
			_, calls := r.rd.counts()
			perMin := float64(calls) / 10
			if perMin > tc.max || (tc.channels <= 20 && perMin != tc.perMinute) {
				t.Fatalf("%.1f requests per minute, want %.1f (max %.1f)", perMin, tc.perMinute, tc.max)
			}
		})
	}
}

func TestPollWithoutChannelsCostsNothing(t *testing.T) {
	r := newRig(t)
	r.outSvc("A") // an output service that is not a channel
	res, err := r.poller(20).Tick(r.ctx, r.vdcm)
	if err != nil || res.Channels != 0 || res.Read != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, s := r.rd.counts(); s != 0 {
		t.Fatal("a device call was made")
	}
}

// ---------------------------------------------------------------- loops and the setting

func TestLoopsHonourTheSetting(t *testing.T) {
	r := newRig(t)
	r.channel("A", "AdInsertion")
	r.rd.set("A", "Primary", 0, 0)
	var on atomic.Bool
	l := &Loops{Q: r.pool, Reader: r.rd.source(), Enabled: on.Load, Clock: r.clk}
	loops := l.Factory()(collector.Target{ID: r.vdcm})
	run := func() {
		t.Helper()
		for _, lp := range loops {
			if err := lp.Run(r.ctx); err != nil {
				t.Fatalf("%s: %v", lp.Name, err)
			}
		}
	}
	run() // off: nothing
	if c, s := r.rd.counts(); c != 0 || s != 0 {
		t.Fatalf("setting off: %d config reads, %d status reads", c, s)
	}
	if r.count(`SELECT count(*) FROM splice_channel WHERE vdcm_id=$1::uuid`, r.vdcm) != 0 {
		t.Fatal("setting off: a row was written")
	}
	on.Store(true)
	run()
	if c, s := r.rd.counts(); c != 1 || s != 1 {
		t.Fatalf("first run discovers (1 config read) and then polls the new channel (1 status read): %d, %d", c, s)
	}
	run()
	if c, s := r.rd.counts(); c != 1 || s != 2 {
		t.Fatalf("second run: discovery is not due, the poll runs: %d, %d", c, s)
	}
	on.Store(false)
	r.rd.reset()
	run()
	if c, s := r.rd.counts(); c != 0 || s != 0 {
		t.Fatalf("switched off again: %d, %d", c, s)
	}
}

// ---------------------------------------------------------------- Load

func TestLoadAndLoadForServices(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	b := r.channel("B", "LPI")
	c := r.outSvc("C") // not a channel
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 3, 12)
	r.rd.set("B", "Primary", 0, 0)
	if _, err := r.poller(20).Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}

	got, err := Load(r.ctx, r.pool, []string{a, b, c, "not-a-uuid", "", a})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	sa := got[a]
	if sa.ServiceEntityID != a || sa.Name != "Splice-A" || sa.Mode != "AdInsertion" || sa.State != "insertion" || sa.LastError != 3 ||
		sa.NextSpliceS != 12 || sa.Since.IsZero() || sa.ObservedAt.IsZero() || sa.Paused {
		t.Fatalf("%+v", sa)
	}
	if _, ok := got[c]; ok {
		t.Fatal("C is not a channel")
	}
	if m, err := Load(r.ctx, r.pool, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty input: %v %v", m, err)
	}
	if m, err := Load(r.ctx, r.pool, []string{"x"}); err != nil || len(m) != 0 {
		t.Fatalf("bad input: %v %v", m, err)
	}

	// The name falls back to the output service name when there is no splice name.
	if _, err := r.pool.Exec(r.ctx, `UPDATE splice_channel SET splice_name='' WHERE entity_id=$1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	if got, _ = Load(r.ctx, r.pool, []string{b}); got[b].Name != "B" {
		t.Fatalf("name fallback: %q", got[b].Name)
	}

	// A removed entity is not returned.
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET removed_at=now() WHERE id=$1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	if got, _ = Load(r.ctx, r.pool, []string{a, b}); len(got) != 1 {
		t.Fatalf("removed entity returned: %+v", got)
	}

	// By service: a service with the channels of A and B as members.
	var svc, svc2 string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name) VALUES ('splice-it-svc') RETURNING id::text`).Scan(&svc); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name) VALUES ('splice-it-svc2') RETURNING id::text`).Scan(&svc2); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM service WHERE id::text = ANY($1)`, []string{svc, svc2})
	})
	for _, e := range []string{a, b, c} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, svc, e); err != nil {
			t.Fatal(err)
		}
	}
	by, err := LoadForServices(r.ctx, r.pool, []string{svc, svc2, "bad"})
	if err != nil {
		t.Fatal(err)
	}
	if len(by) != 1 || len(by[svc]) != 1 || by[svc][0].ServiceEntityID != a {
		t.Fatalf("by service (b is removed, c is no channel, svc2 has none): %+v", by)
	}
	// With B live again, both channels, in name order.
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET removed_at=NULL WHERE id=$1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	by, _ = LoadForServices(r.ctx, r.pool, []string{svc})
	names := []string{}
	for _, s := range by[svc] {
		names = append(names, s.Name)
	}
	if len(names) != 2 || names[0] != "B" || names[1] != "Splice-A" {
		t.Fatalf("%v", names)
	}
	if !Splicing(by[svc], time.Now()) || !DuringSplice(by[svc], time.Now()) {
		t.Fatal("A is in insertion, so the service is splicing")
	}
	if Splicing(by[svc], time.Now().Add(2*FreshFor)) {
		t.Fatal("a stale insertion is not splicing")
	}
}

// ---------------------------------------------------------------- consumers of event ignore the new kind

func TestSpliceEventDoesNotBreakTimelineOrSLA(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	var svc string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name) VALUES ('splice-it-tl') RETURNING id::text`).Scan(&svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM service WHERE id::text=$1`, svc) })
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, svc, a); err != nil {
		t.Fatal(err)
	}
	p := r.poller(20)
	for _, s := range []string{"Primary", "Insertion", "Primary"} {
		r.rd.set("A", s, 0, 0)
		if _, err := p.Tick(r.ctx, r.vdcm); err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(30 * time.Second)
	}
	if n := len(r.events(a)); n != 2 {
		t.Fatalf("events %d", n)
	}

	b := &timeline.Builder{Pool: r.pool, Store: &sla.Store{Pool: r.pool}}
	now := time.Now()
	res, err := b.Build(r.ctx, svc, timeline.Query{From: now.Add(-time.Hour), To: now.Add(time.Hour), Limit: 100})
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	for _, n := range res.Notes {
		if n == "events could not be read" || n == "failovers could not be read" {
			t.Fatalf("timeline note: %q", n)
		}
	}
	found := 0
	for _, it := range res.Items {
		if it.Sub == "splice_state" {
			found++
			if it.Kind == timeline.KindFailover {
				t.Fatalf("a splice is not a failover: %+v", it)
			}
		}
		if it.Kind == timeline.KindFailover {
			t.Fatalf("a failover item appeared: %+v", it)
		}
	}
	if found != 2 {
		t.Fatalf("timeline shows %d splice events, want 2: %+v", found, res.Items)
	}

	// The SLA failover reader selects kind IN ('failover','switch_back') and so never sees a splice event.
	if n := r.count(`SELECT count(*) FROM event WHERE kind IN ('failover','switch_back') AND vdcm_id=$1::uuid`, r.vdcm); n != 0 {
		t.Fatalf("a splice wrote a failover event: %d", n)
	}
}

// Whatever the state of the table, a splice never touches redundancy or health tables.
func TestSpliceWritesOnlyItsOwnTablesAndEvents(t *testing.T) {
	r := newRig(t)
	a := r.channel("A", "AdInsertion")
	count := func() int {
		return r.count(`SELECT (SELECT count(*) FROM alarm WHERE vdcm_id=$1::uuid) + (SELECT count(*) FROM redundancy_group WHERE vdcm_id=$1::uuid)
			+ (SELECT count(*) FROM incident) * 0`, r.vdcm)
	}
	before := count()
	if _, err := r.discoverer().Discover(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	r.rd.set("A", "Insertion", 137, 5)
	if _, err := r.poller(20).Tick(r.ctx, r.vdcm); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.row(a); w.state != "insertion" {
		t.Fatalf("%+v", w)
	}
	if count() != before {
		t.Fatal("a splice insertion wrote an alarm or a redundancy row")
	}
}
