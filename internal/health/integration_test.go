//go:build integration

package health

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
	"vdcm-monitor/internal/store"
)

type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	id   string
	clk  *clock.Fake
	rec  *Recorder
	st   *Store
}

func newRig(t *testing.T) *rig {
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
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clock.NewFake(time.Now().UTC().Truncate(time.Second))}
	err = pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state, host_metrics_state, health)
		VALUES ($1,$2,8443,'up','up','up','OK') RETURNING id::text`, "health-it-"+hex.EncodeToString(b), fmt.Sprintf("10.252.%d.%d", b[0], b[1])).Scan(&r.id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id) })
	r.st = &Store{Pool: pool}
	r.rec = &Recorder{Store: r.st, Clock: r.clk}
	return r
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// allowAll is a Guard that lets every request through.
type allowAll struct{}

func (allowAll) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }

func (r *rig) get(path string, v any) int {
	r.t.Helper()
	mux := http.NewServeMux()
	(&Handlers{Store: r.st, Auth: allowAll{}, Clock: r.clk}).Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vdcms/"+r.id+path, nil))
	if v != nil && rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
			r.t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
		}
	}
	return rec.Code
}

// restarted is the reference scrape with DCM_MFP restarted (SYNTHETIC: its CPU
// time falls back to a small value).
func restarted(t *testing.T) []scrape.Sample {
	t.Helper()
	first := labSamples(t, referenceHost)
	out := make([]scrape.Sample, len(first))
	copy(out, first)
	for i, s := range out {
		if s.Labels["process_name"] == "DCM_MFP" && (s.Name == "node_vn_processes_cpu_usertime" || s.Name == "node_vn_processes_cpu_systemtime") {
			out[i].Value = 12
		}
	}
	return out
}

func TestStoreRecorderAndHandlers(t *testing.T) {
	r := newRig(t)

	// Nothing recorded yet: every endpoint answers, empty.
	var sum Summary
	if code := r.get("/health", &sum); code != 200 || sum.Host != nil || sum.Health != "OK" || len(sum.Reasons) != 0 {
		t.Fatalf("empty health: %d %+v", code, sum)
	}
	var ifs interfacesResponse
	if code := r.get("/interfaces", &ifs); code != 200 || ifs.ObservedAt != nil || len(ifs.Interfaces) != 0 {
		t.Fatalf("empty interfaces: %d %+v", code, ifs)
	}
	if code := r.get("/application", nil); code != 200 {
		t.Fatalf("application: %d", code)
	}
	if code := (func() int { // an unknown vDCM
		mux := http.NewServeMux()
		(&Handlers{Store: r.st, Auth: allowAll{}}).Register(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/vdcms/00000000-0000-0000-0000-000000000000/health", nil))
		return rec.Code
	})(); code != 404 {
		t.Fatalf("unknown vDCM: %d", code)
	}

	// Two scrapes, the second with a restarted DCM_MFP.
	r.rec.Samples(r.id, labSamples(t, referenceHost))
	r.clk.Advance(30 * time.Second)
	r.rec.Samples(r.id, restarted(t))

	if got := r.count(`SELECT count(*) FROM vdcm_health_event WHERE vdcm_id::text=$1 AND kind='process_restart' AND subject='DCM_MFP'`, r.id); got != 1 {
		t.Fatalf("restart events = %d, want 1", got)
	}
	// The second scrape was written (the tracker changed with the restart event).
	if r.count(`SELECT count(*) FROM vdcm_health_state WHERE vdcm_id::text=$1 AND host IS NOT NULL AND tracker IS NOT NULL`, r.id) != 1 {
		t.Fatal("host summary not stored")
	}

	var procs processesResponse
	if code := r.get("/processes", &procs); code != 200 {
		t.Fatalf("processes: %d", code)
	}
	if len(procs.Processes) != 26 {
		t.Fatalf("process groups = %d, want 26", len(procs.Processes))
	}
	top := procs.Processes[0] // problems first: the restarted one
	if top.Name != "DCM_MFP" || top.Restarts24h != 1 || top.Restarts7d != 1 || top.LastRestartAt == nil || !top.LastRestartAt.Equal(r.clk.Now()) || !top.UpSinceExact {
		t.Errorf("first row = %+v", top)
	}
	if len(procs.Events) != 1 || procs.Events[0].Kind != EventProcessRestart || procs.Events[0].Detail["reason"] != "cpu_time_reset" {
		t.Errorf("events = %+v", procs.Events)
	}
	if procs.BootTime == nil || procs.BootTime.Unix() != 1792989588 {
		t.Errorf("boot time = %v", procs.BootTime)
	}

	if code := r.get("/interfaces", &ifs); code != 200 || len(ifs.Interfaces) != 5 || len(ifs.Bonds) != 1 || ifs.Bonds[0].Active != 2 || ifs.ObservedAt == nil {
		t.Fatalf("interfaces: %d %+v", code, ifs)
	}

	// The health summary, with a monitor alarm bound to the vDCM making it WARNING.
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET health='WARNING', clock_skew_ms=120, clock_checked_at=$2 WHERE id::text=$1`, r.id, r.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, subject, opened_at, state)
		VALUES ($1::uuid,'monitor','host|bond_degraded|bond0','bond_degraded','warning','redundancy','Bond bond0 runs on 1 of 2 members',$2,'open')`, r.id, r.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if code := r.get("/health", &sum); code != 200 {
		t.Fatalf("health: %d", code)
	}
	if sum.Health != "WARNING" || len(sum.Reasons) != 1 || sum.Reasons[0].Kind != "alarm" || sum.Reasons[0].Level != "WARNING" || sum.Reasons[0].AlarmID == "" {
		t.Errorf("reasons = %+v", sum.Reasons)
	}
	if sum.Host == nil || sum.Host.CPU.Cores != 88 || sum.HostStale || sum.Clock == nil || sum.Clock.SkewMs != 120 {
		t.Errorf("host = %+v clock = %+v", sum.Host, sum.Clock)
	}
	if sum.Interfaces == nil || sum.Interfaces.Total != 5 || sum.Interfaces.Down != 1 || sum.Processes == nil || sum.Processes.Total != 26 || sum.Processes.Restarts24h != 1 {
		t.Errorf("interfaces = %+v processes = %+v", sum.Interfaces, sum.Processes)
	}
	if len(sum.Events) != 1 {
		t.Errorf("events = %+v", sum.Events)
	}
	// The host data is flagged stale when the host metrics stop.
	r.clk.Advance(10 * time.Minute)
	if r.get("/health", &sum); !sum.HostStale {
		t.Error("a ten-minute-old summary must be stale")
	}

	// A monitor restart: a new Recorder reads the tracker and the recent restarts back.
	rec2 := &Recorder{Store: r.st, Clock: r.clk}
	r.clk.Advance(-10*time.Minute + 5*time.Second)
	in := rec2.Input(r.ctx, r.id)
	if len(in.Restarts["DCM_MFP"]) != 1 {
		t.Errorf("restarts after a monitor restart = %v", in.Restarts)
	}
	rec2.Samples(r.id, restarted(t)) // same table again: the stored memory must not call it a restart again
	if got := r.count(`SELECT count(*) FROM vdcm_health_event WHERE vdcm_id::text=$1 AND kind='process_restart'`, r.id); got != 1 {
		t.Errorf("restart events after a monitor restart = %d, want still 1", got)
	}
}

func TestStatusLicenceAndPackagersAreStored(t *testing.T) {
	r := newRig(t)
	app, slow := labREST(t, "203.0.113.103", r.clk.Now())
	r.rec.SetStatus(r.ctx, r.id, app)
	r.rec.SetSlow(r.ctx, r.id, slow)
	// A packager flag through the observation path.
	r.rec.Observations(r.id, []scrape.Observation{{Change: scrape.ChangeAdded, Source: scrape.SourceService, ObservedAt: r.clk.Now(),
		Fact: scrape.PackagerState{GroupID: "AP-Bot", ChannelID: "AP-Bot", Alarmed: true}}}, true)

	var resp applicationResponse
	if code := r.get("/application", &resp); code != 200 || resp.Application == nil {
		t.Fatalf("application: %d %+v", code, resp)
	}
	a := resp.Application
	if a.Node == nil || a.Node.ActiveState != "Active" || len(a.Proxies) != 2 || a.Proxies[0].Connected {
		t.Errorf("application = %+v", a)
	}
	if len(a.Packagers) != 1 || !a.Packagers[0].Alarmed {
		t.Errorf("packagers = %+v", a.Packagers)
	}

	var lic licencesResponse
	if code := r.get("/licences", &lic); code != 200 || lic.Licence == nil || len(lic.Licence.Functions) != 15 {
		t.Fatalf("licences: %d %+v", code, lic)
	}
	if lic.Licence.ExpiringSoon || lic.Licence.ExpiresInSeconds == nil {
		t.Errorf("licence = %+v", lic.Licence)
	}
	// The expiry is brought up to date when read: a day later it has a day less.
	r.clk.Advance(24 * time.Hour)
	var lic2 licencesResponse
	r.get("/licences", &lic2)
	if d := *lic.Licence.ExpiresInSeconds - *lic2.Licence.ExpiresInSeconds; d != 86400 {
		t.Errorf("expiry moved by %d s in a day, want 86400", d)
	}
	var sum Summary
	if code := r.get("/health", &sum); code != 200 || sum.Licence == nil || sum.Application == nil || sum.Application.ProxiesDown != 2 || sum.Application.PackagersAlarmed != 1 {
		t.Errorf("summary: %d licence %+v application %+v", code, sum.Licence, sum.Application)
	}
	if sum.Time == nil || len(sum.Time.Servers) != 1 {
		t.Errorf("device time sync = %+v", sum.Time)
	}

	// A new Recorder (monitor restart) knows when the slow facts were read: a
	// day ago, so they are due, and it does not read them again at once after.
	rec2 := &Recorder{Store: r.st, Clock: r.clk}
	if !rec2.SlowDue(r.ctx, r.id, SlowEvery) {
		t.Error("the licence was read a day ago: due")
	}
	slow2 := slow
	slow2.ObservedAt = r.clk.Now()
	rec2.SetSlow(r.ctx, r.id, slow2)
	rec3 := &Recorder{Store: r.st, Clock: r.clk}
	r.clk.Advance(time.Minute)
	if rec3.SlowDue(r.ctx, r.id, SlowEvery) {
		t.Error("a restarted monitor must not read the licence again within the hour")
	}
}

// The host alarms go through alarm.Monitor with their own prefix and leave the
// other monitor alarms of the vDCM alone.
func TestHostAlarmsReconcileWithTheirOwnPrefix(t *testing.T) {
	r := newRig(t)
	mon := &alarm.Monitor{Pool: r.pool, Clock: r.clk}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, subject, opened_at, state)
		VALUES ($1::uuid,'monitor','mon|metrics_stale|host','metrics_stale','warning','reachability','host metrics stale',$2,'open')`, r.id, r.clk.Now()); err != nil {
		t.Fatal(err)
	}
	loops := &Loops{Recorder: r.rec, Alarms: mon, Clock: r.clk}

	r.rec.Samples(r.id, labSamples(t, referenceHost))
	// SYNTHETIC: a degraded bond in the recorded state.
	st := r.rec.state(r.id)
	st.snap.Interfaces.Bonds[0].Active, st.snap.Interfaces.Bonds[0].Degraded = 1, true
	st.snap.Interfaces.Bonds[0].MembersDown = []string{"enp10s0"}

	live := func() int {
		return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin='monitor' AND identity_key='host|bond_degraded|bond0' AND state<>'cleared'`, r.id)
	}
	loops.evaluate(r.ctx, r.id)
	if live() != 0 {
		t.Fatal("raised after one evaluation: a blip must not raise")
	}
	r.clk.Advance(10 * time.Second)
	loops.evaluate(r.ctx, r.id)
	if live() != 1 {
		t.Fatal("not raised after two evaluations")
	}
	if got := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND identity_key='mon|metrics_stale|host' AND state='open'`, r.id); got != 1 {
		t.Fatal("the host scope cleared an alarm of the monitor scope")
	}
	var cat, sev string
	if err := r.pool.QueryRow(r.ctx, `SELECT category, severity FROM alarm WHERE vdcm_id::text=$1 AND identity_key='host|bond_degraded|bond0'`, r.id).Scan(&cat, &sev); err != nil || cat != "redundancy" || sev != "warning" {
		t.Errorf("alarm = %s/%s (%v)", cat, sev, err)
	}

	// Stale data leaves the alarm alone; a healed bond clears it after two evaluations.
	r.clk.Advance(10 * time.Minute)
	loops.evaluate(r.ctx, r.id)
	loops.evaluate(r.ctx, r.id)
	if live() != 1 {
		t.Fatal("stale host data cleared the alarm")
	}
	r.rec.Samples(r.id, labSamples(t, referenceHost)) // a fresh scrape: bond fine again
	r.clk.Advance(10 * time.Second)
	loops.evaluate(r.ctx, r.id)
	loops.evaluate(r.ctx, r.id)
	if live() != 0 {
		t.Error("the alarm did not clear after the bond healed")
	}
}
