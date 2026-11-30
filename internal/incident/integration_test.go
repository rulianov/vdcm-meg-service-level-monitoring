//go:build integration

package incident

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// rig: two vDCMs in a chain, A -> B.
//
//	A: a_src -contains-> a_in -routes-> a_out ==link==> B: b_src -contains-> b_in -routes-> b_out
//
// svcMain has all six entities; svcB the two input/output of B; svcQ a lone
// entity for the quality alarm scenarios.
type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	ing  *alarm.Ingestor
	eng  *Engine
	hu   *service.HealthUpdater
	va   string
	vb   string
	ent  map[string]string
	svc  map[string]string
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
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clk, ent: map[string]string{}, svc: map[string]string{}}
	r.ing = &alarm.Ingestor{Pool: pool, Clock: clk}
	r.eng = &Engine{Pool: pool, Clock: clk, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk}}
	r.hu = &service.HealthUpdater{Pool: pool, Clock: clk}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	mk := func(name string, n int) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, tz_offset_s, rest_state, health) VALUES ($1,$2,8443,-28800,'up','OK') RETURNING id::text`,
			name+"-"+tag, fmt.Sprintf("10.%d.%d.%d", 240+n, b[0], b[1])).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	r.va, r.vb = mk("inc-a", 1), mk("inc-b", 2)
	add := func(key, vdcmID, kind, swRef string) {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,$2,$3,$4,$5) RETURNING id::text`,
			vdcmID, kind, key+"-"+tag, swRef, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ent[key] = id
	}
	add("a_src", r.va, "source", "1-65532-6--")
	add("a_in", r.va, "input_service", "1-65532-6-3-")
	add("a_out", r.va, "output_service", "2-65534-6-3-")
	add("b_src", r.vb, "source", "1-65532-6--")
	add("b_in", r.vb, "input_service", "1-65532-6-3-")
	add("b_out", r.vb, "output_service", "2-65534-6-3-")
	add("q", r.vb, "processing_service", "2-65534-9-1-")
	edge := func(from, to, kind string) {
		if _, err := pool.Exec(ctx, `INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,$3)`, r.ent[from], r.ent[to], kind); err != nil {
			t.Fatal(err)
		}
	}
	edge("a_src", "a_in", "contains")
	edge("a_in", "a_out", "routes")
	edge("b_src", "b_in", "contains")
	edge("b_in", "b_out", "routes")
	if _, err := pool.Exec(ctx, `INSERT INTO link (from_entity, to_entity, rule, confidence, status) VALUES ($1::uuid,$2::uuid,'test',1,'auto')`, r.ent["a_out"], r.ent["b_src"]); err != nil {
		t.Fatal(err)
	}
	svc := func(name string, members ...string) {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name+"-"+tag).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.svc[name] = id
		for _, m := range members {
			if _, err := pool.Exec(ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, id, r.ent[m]); err != nil {
				t.Fatal(err)
			}
		}
	}
	svc("main", "a_src", "a_in", "a_out", "b_src", "b_in", "b_out")
	svc("onlyB", "b_in", "b_out")
	svc("quality", "q")
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM incident WHERE root_vdcm_id::text = ANY($1)`, []string{r.va, r.vb})
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text = ANY($1)`, []string{r.va, r.vb})
		for _, id := range r.svc {
			_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, id)
		}
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{r.va, r.vb})
	})
	return r
}

func (r *rig) cycle() Stats {
	r.t.Helper()
	st, err := r.eng.Cycle(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.hu.Refresh(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	return st
}

func (r *rig) advance(d time.Duration) { r.clk.Advance(d) }

func (r *rig) health(name string) string {
	r.t.Helper()
	var h string
	if err := r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id::text=$1`, r.svc[name]).Scan(&h); err != nil {
		r.t.Fatal(err)
	}
	return h
}

// raw builds a vDCM alarm. kind selects the entity: board/port/ts/sub are those of the sw_ref.
func raw(text string, typeID int, board, port int, ts int64, sub1 int, sev, status, devSec string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: text, TypeID: typeID, Board: board, Port: port, TSRef: ts, Sub1: sub1, Sub2: 65535,
		Severity: sev, Status: status, DeviceTime: "2026/11/05 22:00:" + devSec, Subject: "subject " + text}
}

func tsLoss(status, sec string) vdcm.RawAlarm {
	sev := "Critical"
	if status == "Closed" {
		sev = "Cleared"
	}
	return raw("TS Loss", 55, 1, 65532, 6, 65535, sev, status, sec)
}
func svcLoss(status, sec string) vdcm.RawAlarm {
	sev := "Critical"
	if status == "Closed" {
		sev = "Cleared"
	}
	return raw("Service Loss", 28, 1, 65532, 6, 3, sev, status, sec)
}
func outLoss(status, sec string) vdcm.RawAlarm {
	sev := "Critical"
	if status == "Closed" {
		sev = "Cleared"
	}
	return raw("Service loss at output", 73, 2, 65534, 6, 3, sev, status, sec)
}

type alarmRow struct {
	ID, State, Role, Impact, Incident, Root string
}

func (r *rig) alarmOf(vdcmID, name string) alarmRow {
	r.t.Helper()
	var a alarmRow
	err := r.pool.QueryRow(r.ctx, `SELECT id::text, state, role, impact, coalesce(incident_id::text,''), coalesce(root_alarm_id::text,'')
		FROM alarm WHERE vdcm_id::text=$1 AND name=$2 ORDER BY opened_at DESC LIMIT 1`, vdcmID, name).Scan(&a.ID, &a.State, &a.Role, &a.Impact, &a.Incident, &a.Root)
	if err != nil {
		r.t.Fatalf("alarm %s: %v", name, err)
	}
	return a
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

// INC-01 and INC-03 through the real ingestion and the real engine.
func TestIngestToIncidentChain(t *testing.T) {
	r := newRig(t)
	r.advance(10 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{tsLoss("Open", "00"), svcLoss("Open", "01")}); err != nil {
		t.Fatal(err)
	}
	r.advance(2 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{tsLoss("Open", "02"), svcLoss("Open", "03"), outLoss("Open", "03")}); err != nil {
		t.Fatal(err)
	}
	st := r.cycle()
	if st.Opened != 1 {
		t.Fatalf("one incident opens for the whole chain: %+v", st)
	}
	root := r.alarmOf(r.va, "TS Loss")
	if root.Role != "root" || root.Incident == "" || root.Impact != "service" {
		t.Fatalf("%+v", root)
	}
	for _, c := range []alarmRow{r.alarmOf(r.va, "Service Loss"), r.alarmOf(r.vb, "TS Loss"), r.alarmOf(r.vb, "Service Loss"), r.alarmOf(r.vb, "Service loss at output")} {
		if c.Role != "consequential" || c.Incident != root.Incident || c.Root != root.ID {
			t.Fatalf("downstream alarms are consequential to the root: %+v (root %+v)", c, root)
		}
	}
	if n := r.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{r.va, r.vb}); n != 1 {
		t.Fatalf("incidents = %d", n)
	}
	if n := r.count(`SELECT count(*) FROM incident_service WHERE incident_id::text=$1 AND until IS NULL`, root.Incident); n != 2 {
		t.Fatalf("both services that the chain feeds are affected, each listed once: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM incident_alarm WHERE incident_id::text=$1 AND removed_at IS NULL`, root.Incident); n != 5 {
		t.Fatalf("members = %d", n)
	}
	if r.health("main") != "ALARM" || r.health("onlyB") != "ALARM" {
		t.Fatalf("health %s %s", r.health("main"), r.health("onlyB"))
	}
	if n := r.count(`SELECT count(*) FROM event WHERE incident_id::text=$1 AND kind='incident_opened'`, root.Incident); n != 1 {
		t.Fatalf("opened events = %d", n)
	}
	// A second cycle changes nothing: no churn, no duplicate events.
	if st := r.cycle(); st.Changed() {
		t.Fatalf("a steady state writes nothing: %+v", st)
	}

	// INC-02: the root clears, a downstream alarm stays. After the clear hold and
	// the grace period the leftover is promoted to an incident of its own.
	r.advance(5 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{tsLoss("Closed", "20")}); err != nil {
		t.Fatal(err)
	}
	r.cycle()
	if got := r.alarmOf(r.va, "TS Loss"); got.State != "clearing" || got.Role != "root" {
		t.Fatalf("held: %+v", got)
	}
	r.advance(11 * time.Second) // clear hold over: cleared, a ghost in the incident
	r.cycle()
	if got := r.alarmOf(r.va, "TS Loss"); got.State != "cleared" {
		t.Fatalf("%+v", got)
	}
	if n := r.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{r.va, r.vb}); n != 1 {
		t.Fatalf("while the root's place is held the incident goes on: %d", n)
	}
	r.advance(11 * time.Second)
	st = r.cycle()
	if st.Opened != 1 || st.Resolved != 1 {
		t.Fatalf("promotion: %+v", st)
	}
	left := r.alarmOf(r.va, "Service Loss")
	if left.Role != "root" || left.Incident == root.Incident {
		t.Fatalf("the leftover is the root of a new incident: %+v", left)
	}
	if n := r.count(`SELECT count(*) FROM incident WHERE state='resolved' AND id::text=$1`, root.Incident); n != 1 {
		t.Fatal("the old incident is resolved")
	}

	// Everything clears: the incident resolves.
	r.advance(time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{svcLoss("Closed", "40")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{tsLoss("Closed", "40"), svcLoss("Closed", "40"), outLoss("Closed", "40")}); err != nil {
		t.Fatal(err)
	}
	r.advance(12 * time.Second)
	r.cycle()
	r.advance(12 * time.Second)
	r.cycle()
	if n := r.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{r.va, r.vb}); n != 0 {
		t.Fatalf("open incidents = %d", n)
	}
	if r.health("main") != "OK" {
		t.Fatalf("health %s", r.health("main"))
	}
}

// dev is the device time (UTC-8) of the test minute plus off seconds.
func dev(off int) string {
	return time.Date(2026, 11, 5, 22, 0, 0, 0, time.UTC).Add(time.Duration(off) * time.Second).Format("2006/01/02 15:04:05")
}

// at sets the clock to the test minute plus off seconds.
func (r *rig) at(off int) {
	r.t.Helper()
	target := time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC).Add(time.Duration(off) * time.Second)
	if d := target.Sub(r.clk.Now()); d > 0 {
		r.clk.Advance(d)
	}
}

func ptsAt(status string, off int) vdcm.RawAlarm {
	sev := "Minor"
	if status == "Closed" {
		sev = "Cleared"
	}
	a := raw("PTS Discontinuity", 800, 2, 65534, 9, 1, sev, status, "00")
	a.DeviceTime = dev(off)
	return a
}

// Soaking alarms are not counted anywhere (INC-09, health).
func TestSoakingIsInvisibleUntilItOpens(t *testing.T) {
	r := newRig(t)
	r.at(30)
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{ptsAt("Open", 30)}); err != nil {
		t.Fatal(err)
	}
	st := r.cycle()
	if st.Changed() || r.health("quality") != "OK" {
		t.Fatalf("a soaking alarm is not counted: %+v health %s", st, r.health("quality"))
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state='soaking'`, r.vb); n != 1 {
		t.Fatal("it is soaking")
	}
	r.at(50) // 15 s soak + the observation lag is 21 s
	if st := r.cycle(); st.Changed() || r.health("quality") != "OK" {
		t.Fatalf("still soaking at 20 s: %+v", st)
	}
	r.at(52)
	st = r.cycle()
	if st.Opened != 1 || r.health("quality") != "WARNING" {
		t.Fatalf("opens and warns: %+v %s", st, r.health("quality"))
	}
	a := r.alarmOf(r.vb, "PTS Discontinuity")
	if a.State != "open" || a.Role != "root" || a.Impact != "service" {
		t.Fatalf("%+v", a)
	}
}

// The lab's PTS Discontinuity: up for 2 s every 20 s. One flapping alarm, one
// incident marked flapping, the service warns, and the feed has one event.
func TestFlappingQualityAlarm(t *testing.T) {
	r := newRig(t)
	for i, off := range []int{0, 20, 40} {
		r.at(off + 2)
		if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{ptsAt("Open", off), ptsAt("Closed", off+2)}); err != nil {
			t.Fatal(err)
		}
		st := r.cycle()
		if i < 2 && (st.Changed() || r.health("quality") != "OK") {
			t.Fatalf("blip %d is invisible: %+v %s", i, st, r.health("quality"))
		}
	}
	a := r.alarmOf(r.vb, "PTS Discontinuity")
	if a.State != "flapping" || a.Incident == "" {
		t.Fatalf("%+v", a)
	}
	if r.health("quality") != "WARNING" {
		t.Fatalf("a flapping quality alarm warns: %s", r.health("quality"))
	}
	var flapping bool
	var sev string
	_ = r.pool.QueryRow(r.ctx, `SELECT flapping, severity FROM incident WHERE id::text=$1`, a.Incident).Scan(&flapping, &sev)
	if !flapping || sev != "minor" {
		t.Fatalf("incident flapping=%v severity=%s", flapping, sev)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state NOT IN ('cleared')`, r.vb); n != 1 {
		t.Fatalf("live alarms = %d", n)
	}
	// The feed: nothing for the blips, one 'flap_start'.
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm x ON x.id=e.alarm_id WHERE x.vdcm_id::text=$1 AND e.kind IN ('raised','cleared')`, r.vb); n != 0 {
		t.Fatalf("raise/clear events = %d", n)
	}
	// It goes quiet for the hold-down: flapping ends, the alarm clears, the incident resolves.
	r.at(42 + 300)
	r.cycle()
	r.at(42 + 300 + 20)
	r.cycle()
	if r.health("quality") != "OK" {
		t.Fatalf("after the hold-down: %s", r.health("quality"))
	}
	if n := r.count(`SELECT count(*) FROM incident WHERE state='resolved' AND id::text=$1`, a.Incident); n != 1 {
		t.Fatal("the incident resolves")
	}
}

// A flapping loss alarm keeps the service in ALARM: only critical service-affecting ones do.
func TestFlappingLossAlarmStaysAlarm(t *testing.T) {
	r := newRig(t)
	off := 0
	for i := 0; i < 3; i++ {
		r.at(off + 1)
		if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{withTime(tsLoss("Open", "00"), off)}); err != nil {
			t.Fatal(err)
		}
		r.at(off + 3)
		if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{withTime(tsLoss("Closed", "00"), off+2)}); err != nil {
			t.Fatal(err)
		}
		r.cycle()
		off += 4
	}
	a := r.alarmOf(r.va, "TS Loss")
	if a.State != "flapping" {
		t.Fatalf("raise, clear inside the hold, raise...: %+v", a)
	}
	if r.health("main") != "ALARM" {
		t.Fatalf("a flapping critical loss keeps the service in ALARM: %s", r.health("main"))
	}
}

func withTime(a vdcm.RawAlarm, off int) vdcm.RawAlarm { a.DeviceTime = dev(off); return a }

// graphJSON stores a path of one hop for a service: the entity is a node of the hop.
func (r *rig) storePath(svc string, version int, leg string, hopActive bool, inputs ...pathNode) {
	r.t.Helper()
	var ins []map[string]any
	for _, n := range inputs {
		ins = append(ins, map[string]any{"entity": map[string]any{"entityId": r.ent[n.key], "vdcmId": r.vb}, "role": n.role, "active": n.active})
	}
	g := map[string]any{"stages": []any{map[string]any{"index": 1, "hops": []any{map[string]any{
		"vdcm": map[string]any{"id": r.vb, "name": "B", "reachable": true}, "leg": leg, "active": hopActive,
		"inputs": ins, "blocks": []any{}, "outputs": []any{}}}}}, "edges": []any{}, "unresolved": []any{}}
	b, _ := json.Marshal(g)
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_path (service_id, version, graph) VALUES ($1::uuid,$2,$3::jsonb)`, r.svc[svc], version, b); err != nil {
		r.t.Fatal(err)
	}
}

type pathNode struct {
	key, role string
	active    bool
}

// INC-04 and INC-05: an alarm on a standby leg warns and the service is protected;
// the same alarm on the active leg puts the service in ALARM.
func TestImpactFollowsTheActivePathAndProtectedFollowsTheBackupLeg(t *testing.T) {
	r := newRig(t)
	r.at(5)
	// Only the service under test uses B's input service in this scenario.
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM service_member WHERE service_id::text=$1 AND entity_id::text = ANY($2)`, r.svc["main"], []string{r.ent["b_in"], r.ent["b_out"]}); err != nil {
		t.Fatal(err)
	}
	// B's input is the standby input of an active hop: the main input carries the service.
	r.storePath("onlyB", 1, "main", true, pathNode{"b_in", "backup", false}, pathNode{"b_src", "main", true})
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{svcLoss("Open", "00")}); err != nil {
		t.Fatal(err)
	}
	r.cycle()
	a := r.alarmOf(r.vb, "Service Loss")
	if a.Impact != "redundancy" {
		t.Fatalf("an alarm on a standby input has redundancy impact: %+v", a)
	}
	if r.health("onlyB") != "WARNING" {
		t.Fatalf("the main input carries the service: WARNING, not ALARM (%s)", r.health("onlyB"))
	}
	var sev string
	_ = r.pool.QueryRow(r.ctx, `SELECT severity FROM incident WHERE id::text=$1`, a.Incident).Scan(&sev)
	if sev != "warning" {
		t.Fatalf("a failure the service is protected from is capped to a warning: %s", sev)
	}

	// The backup input is active now (failover): the service is protected, and the same alarm is on the active path.
	r.storePath("onlyB", 2, "main", true, pathNode{"b_in", "backup", true}, pathNode{"b_src", "main", false})
	r.advance(20 * time.Second) // the protected flag is refreshed every 15 s
	r.cycle()
	r.cycle()
	if got := r.alarmOf(r.vb, "Service Loss"); got.Impact != "service" {
		t.Fatalf("backup also failed: the alarm is on the active path now: %+v", got)
	}
	if r.health("onlyB") != "ALARM" {
		t.Fatalf("both legs lost: ALARM (%s)", r.health("onlyB"))
	}
	var prot bool
	_ = r.pool.QueryRow(r.ctx, `SELECT protected FROM service WHERE id::text=$1`, r.svc["onlyB"]).Scan(&prot)
	if !prot {
		t.Fatal("an active backup input makes the service protected")
	}

	// The alarm clears; the service runs on its backup: WARNING + PROTECTED.
	r.advance(5 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{withTime(svcLoss("Closed", "00"), 25)}); err != nil {
		t.Fatal(err)
	}
	r.advance(12 * time.Second)
	r.cycle()
	if r.health("onlyB") != "WARNING" {
		t.Fatalf("protected, nothing else wrong: WARNING (%s)", r.health("onlyB"))
	}

	// Back on the main input: OK, no longer protected.
	r.storePath("onlyB", 3, "main", true, pathNode{"b_in", "backup", false}, pathNode{"b_src", "main", true})
	r.advance(20 * time.Second)
	r.cycle()
	if r.health("onlyB") != "OK" {
		t.Fatalf("%s", r.health("onlyB"))
	}
}
