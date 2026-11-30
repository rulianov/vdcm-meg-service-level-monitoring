//go:build integration

package redundancy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// rig: vDCM A runs two services. s1 has a main input, a backup input and an
// output; s2 has the same main and output but no backup (no redundancy). vDCM
// B is the backup device of a pair for s3.
type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	eng  *Engine
	va   string
	vb   string
	ent  map[string]string
	svc  map[string]string
	tag  string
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
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clk, ent: map[string]string{}, svc: map[string]string{}, tag: tag}
	r.eng = r.newEngine(nil)
	mk := func(name string, n int) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, tz_offset_s, rest_state, health) VALUES ($1,$2,8443,0,'up','OK') RETURNING id::text`,
			name+"-"+tag, fmt.Sprintf("10.%d.%d.%d", 230+n, b[0], b[1])).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	r.va, r.vb = mk("red-a", 1), mk("red-b", 2)
	for _, e := range []struct{ key, vdcm, kind string }{
		{"main1", r.va, "source"}, {"bak1", r.va, "source"}, {"bak1b", r.va, "source"}, {"out1", r.va, "output_ts"},
		{"main2", r.va, "source"}, {"out2", r.va, "output_ts"},
		{"in3", r.va, "source"}, {"out3", r.va, "output_ts"}, {"in3b", r.vb, "source"}, {"out3b", r.vb, "output_ts"},
	} {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,$2,$3,$4,$5) RETURNING id::text`,
			e.vdcm, e.kind, e.key+"-"+tag, "sw-"+e.key+"-"+tag, e.key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ent[e.key] = id
	}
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

func (r *rig) newEngine(m mask.Masker) *Engine {
	return &Engine{Pool: r.pool, Clock: r.clk, Alarms: &alarm.Monitor{Pool: r.pool, Clock: r.clk, Masker: m}}
}

func (r *rig) node(key, vdcm, vname, role string, active bool) path.Node {
	return path.Node{Entity: path.EntityRef{EntityID: r.ent[key], VDCMID: vdcm, VDCMName: vname, Label: "IN " + key}, Health: "OK", Role: role, Active: active}
}

// addService stores a service, its members and a path with one stage.
func (r *rig) addService(name string, members []string, st path.Stage) {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name+"-"+r.tag).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	r.svc[name] = id
	for _, m := range members {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, id, r.ent[m]); err != nil {
			r.t.Fatal(err)
		}
	}
	r.setPath(name, st)
}

func (r *rig) setPath(name string, st path.Stage) {
	r.t.Helper()
	body, err := json.Marshal(path.Graph{Stages: []path.Stage{st}, Edges: []path.Edge{}, Unresolved: []path.Unresolved{}})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_path (service_id, version, graph, computed_at, content_hash)
		VALUES ($1::uuid, coalesce((SELECT max(version) FROM service_path WHERE service_id=$1::uuid),0)+1, $2::jsonb, $3, $4)`,
		r.svc[name], string(body), r.clk.Now(), fmt.Sprintf("%d", r.clk.Now().UnixNano())); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) hopA(inputs []path.Node, out string) path.Hop {
	return path.Hop{VDCM: path.VDCMRef{ID: r.va, Name: "red-a", Reachable: true}, Leg: "main", Active: true, Health: "OK", Inputs: inputs,
		Outputs: []path.Node{r.node(out, r.va, "red-a", "main", true)}, Blocks: []path.Block{}}
}

// inputBackupStage is s1: main input active, backup input standby.
func (r *rig) inputBackupStage(mainActive, backupActive bool) path.Stage {
	return path.Stage{Index: 1, Redundancy: "none", Hops: []path.Hop{r.hopA([]path.Node{
		r.node("main1", r.va, "red-a", "main", mainActive), r.node("bak1", r.va, "red-a", "backup", backupActive)}, "out1")}}
}

func (r *rig) setFlag(key, flag string, v float64) {
	r.t.Helper()
	body, _ := json.Marshal(map[string]float64{flag: v})
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at)
		SELECT id, vdcm_id, $2::jsonb, $3, $3 FROM entity WHERE id::text=$1
		ON CONFLICT (entity_id) DO UPDATE SET flags=$2::jsonb, changed_at=$3, observed_at=$3`, r.ent[key], string(body), r.clk.Now()); err != nil {
		r.t.Fatal(err)
	}
}

// cycle advances the clock and runs one evaluation.
func (r *rig) cycle(e *Engine) Result {
	r.t.Helper()
	r.clk.Advance(15 * time.Second)
	res, err := e.Cycle(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) count(sql string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.pool.QueryRow(r.ctx, sql, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// live counts the live redundancy alarms of the rig's vDCMs.
func (r *rig) live(name string) int {
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND origin='monitor' AND starts_with(identity_key,$2) AND name=$3 AND state<>'cleared'`,
		[]string{r.va, r.vb}, Prefix, name)
}

func (r *rig) health(name string) string {
	var h string
	if err := r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id::text=$1`, r.svc[name]).Scan(&h); err != nil {
		r.t.Fatal(err)
	}
	return h
}

func TestRedundancyLostLifecycle(t *testing.T) {
	r := newRig(t)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	// s2 has one input and no backup: nothing to be lost.
	r.addService("s2", []string{"main2", "out2"}, path.Stage{Index: 1, Redundancy: "none", Hops: []path.Hop{
		r.hopA([]path.Node{r.node("main2", r.va, "red-a", "main", true)}, "out2")}})
	r.setFlag("main2", "Input_TSLoss", 1) // its only input is lost: that is not a redundancy matter

	for i := 0; i < 4; i++ {
		if res := r.cycle(r.eng); res.Findings != 0 || res.Raised != 0 {
			t.Fatalf("healthy standby, cycle %d: %+v", i, res)
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix); n != 0 {
		t.Fatalf("%d redundancy alarms with every standby healthy", n)
	}

	// The standby loses its signal. One evaluation is not enough; the second raises.
	r.setFlag("bak1", "Input_TSLoss", 1)
	if res := r.cycle(r.eng); res.Raised != 0 || res.Findings != 1 {
		t.Fatalf("first evaluation: %+v", res)
	}
	if res := r.cycle(r.eng); res.Raised != 1 {
		t.Fatalf("second evaluation: %+v", res)
	}
	var name, cat, sev, state, ent, vdcmID, key, subject, origin string
	var detail []byte
	if err := r.pool.QueryRow(r.ctx, `SELECT name, category, severity, state, entity_id::text, vdcm_id::text, identity_key, subject, detail, origin FROM alarm
		WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix).
		Scan(&name, &cat, &sev, &state, &ent, &vdcmID, &key, &subject, &detail, &origin); err != nil {
		t.Fatal(err)
	}
	if name != AlarmLost || cat != "redundancy" || sev != "warning" || state != "open" || ent != r.ent["bak1"] || vdcmID != r.va ||
		key != Prefix+KeyLost+r.ent["bak1"] || origin != "monitor" {
		t.Fatalf("%s %s %s %s %s %s %s %s", name, cat, sev, state, ent, vdcmID, key, origin)
	}
	var d struct {
		Level    string       `json:"level"`
		Reasons  []string     `json:"reasons"`
		Services []ServiceRef `json:"services"`
	}
	if err := json.Unmarshal(detail, &d); err != nil || d.Level != LevelInput || len(d.Services) != 1 || d.Services[0].ID != r.svc["s1"] || len(d.Reasons) == 0 {
		t.Fatalf("detail %s: %v", detail, err)
	}

	// Steady state: nothing more is written.
	for i := 0; i < 3; i++ {
		if res := r.cycle(r.eng); res.Raised != 0 || res.Cleared != 0 || res.Updated != 0 {
			t.Fatalf("steady state changed something: %+v", res)
		}
	}
	if n := r.live(AlarmLost); n != 1 {
		t.Fatalf("%d alarms", n)
	}

	// A restart of the engine (fresh debounce state) raises no duplicate.
	restarted := r.newEngine(nil)
	for i := 0; i < 4; i++ {
		r.cycle(restarted)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix); n != 1 {
		t.Fatalf("%d redundancy alarm rows after a restart, want 1", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text = ANY($1) AND starts_with(a.identity_key,$2) AND e.kind='raised'`,
		[]string{r.va, r.vb}, Prefix); n != 1 {
		t.Fatalf("%d raised events", n)
	}

	// The alarm is a warning with impact redundancy: the alarm engine records
	// it and the service is WARNING, not worse.
	ie := &incident.Engine{Pool: r.pool, Clock: r.clk}
	hu := &service.HealthUpdater{Pool: r.pool, Clock: r.clk}
	if _, err := ie.Cycle(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := hu.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	var impact string
	if err := r.pool.QueryRow(r.ctx, `SELECT i.impact FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE i.service_id::text=$1 AND a.name=$2`,
		r.svc["s1"], AlarmLost).Scan(&impact); err != nil || impact != "redundancy" {
		t.Fatalf("impact %q: %v", impact, err)
	}
	if h := r.health("s1"); h != "WARNING" {
		t.Fatalf("service with a dead standby: %s, want WARNING", h)
	}
	if h := r.health("s2"); h != "OK" {
		t.Fatalf("a service without redundancy is untouched by the alarm: %s", h)
	}

	// The standby recovers: two evaluations clear it, and health follows.
	r.setFlag("bak1", "Input_TSLoss", 0)
	if res := r.cycle(r.eng); res.Cleared != 0 {
		t.Fatalf("cleared after one evaluation: %+v", res)
	}
	if res := r.cycle(r.eng); res.Cleared != 1 {
		t.Fatalf("second evaluation: %+v", res)
	}
	if n := r.live(AlarmLost); n != 0 {
		t.Fatalf("%d alarms still live", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text = ANY($1) AND starts_with(a.identity_key,$2) AND e.kind='cleared' AND e.source='rule'`,
		[]string{r.va, r.vb}, Prefix); n != 1 {
		t.Fatalf("%d cleared events", n)
	}
	if _, err := ie.Cycle(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := hu.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	if h := r.health("s1"); h != "OK" {
		t.Fatalf("after the standby recovered: %s", h)
	}
}

func TestStandbyThatFlapsRaisesNothing(t *testing.T) {
	r := newRig(t)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	for i := 0; i < 10; i++ {
		v := float64(i % 2)
		r.setFlag("bak1", "Input_TSLoss", v)
		r.cycle(r.eng)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix); n != 0 {
		var det string
		_ = r.pool.QueryRow(r.ctx, `SELECT identity_key||' '||subject||' '||opened_at::text FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix).Scan(&det)
		t.Fatalf("a standby toggling at every evaluation created %d alarms: %s", n, det)
	}
}

func TestRunningOnBackupInfoAlarmDoesNotWorsenHealth(t *testing.T) {
	r := newRig(t)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	// The main input fails over to the backup.
	r.setPath("s1", r.inputBackupStage(false, true))
	r.setFlag("main1", "Input_TSLoss", 1)
	r.cycle(r.eng)
	if res := r.cycle(r.eng); res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	if r.live(AlarmOnBackup) != 1 || r.live(AlarmLost) != 0 {
		t.Fatalf("on backup %d, lost %d: a failover is running_on_backup only", r.live(AlarmOnBackup), r.live(AlarmLost))
	}
	var sev, subject string
	var detail []byte
	if err := r.pool.QueryRow(r.ctx, `SELECT severity, subject, detail FROM alarm WHERE vdcm_id=$1::uuid AND name=$2 AND state<>'cleared'`, r.va, AlarmOnBackup).Scan(&sev, &subject, &detail); err != nil {
		t.Fatal(err)
	}
	if sev != "info" {
		t.Fatalf("severity %s", sev)
	}
	var d struct {
		ActiveHop map[string]any `json:"activeHop"`
	}
	if err := json.Unmarshal(detail, &d); err != nil || d.ActiveHop["vdcm"] != "red-a" || d.ActiveHop["input"] != "IN bak1" {
		t.Fatalf("the active hop must be named: %s", detail)
	}

	// The alarm engine marks the service protected from the same path, and that
	// alone makes it WARNING.
	ie := &incident.Engine{Pool: r.pool, Clock: r.clk}
	hu := &service.HealthUpdater{Pool: r.pool, Clock: r.clk}
	if _, err := ie.Cycle(r.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := hu.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	if h := r.health("s1"); h != "WARNING" {
		t.Fatalf("running on the backup: %s, want WARNING", h)
	}
	var impact string
	if err := r.pool.QueryRow(r.ctx, `SELECT i.impact FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE i.service_id::text=$1 AND a.name=$2`,
		r.svc["s1"], AlarmOnBackup).Scan(&impact); err != nil || impact != "redundancy" {
		t.Fatalf("impact %q: %v", impact, err)
	}
	// Without the protected flag the info alarm alone leaves the service OK:
	// it adds nothing to the health the protected rule already gives.
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET protected = false WHERE id::text=$1`, r.svc["s1"]); err != nil {
		t.Fatal(err)
	}
	if _, err := hu.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	if h := r.health("s1"); h != "OK" {
		t.Fatalf("an info alarm alone must not change health: %s", h)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id=$1::uuid AND name=$2 AND incident_id IS NOT NULL`, r.va, AlarmOnBackup); n != 0 {
		t.Fatalf("running_on_backup opened an incident")
	}

	// Back on the main input: the info alarm clears.
	r.setPath("s1", r.inputBackupStage(true, false))
	r.setFlag("main1", "Input_TSLoss", 0)
	r.cycle(r.eng)
	r.cycle(r.eng)
	if r.live(AlarmOnBackup) != 0 {
		t.Fatalf("running_on_backup still open after the switch back")
	}
}

func TestSeveralStandbyLegsAndPairDevice(t *testing.T) {
	r := newRig(t)
	// s1: two standby inputs.
	st := r.inputBackupStage(true, false)
	st.Hops[0].Inputs = append(st.Hops[0].Inputs, r.node("bak1b", r.va, "red-a", "alternate", false))
	r.addService("s1", []string{"main1", "bak1", "bak1b", "out1"}, st)
	// s3: an HA pair; the backup device B is unreachable.
	pair := path.Stage{Index: 1, Redundancy: "pair", Hops: []path.Hop{
		r.hopA([]path.Node{r.node("in3", r.va, "red-a", "main", true)}, "out3"),
		{VDCM: path.VDCMRef{ID: r.vb, Name: "red-b", Reachable: false}, Leg: "backup", Active: false, Health: "UNKNOWN",
			Inputs: []path.Node{r.node("in3b", r.vb, "red-b", "main", false)}, Outputs: []path.Node{r.node("out3b", r.vb, "red-b", "main", false)}, Blocks: []path.Block{}},
	}}
	r.addService("s3", []string{"in3", "out3", "in3b", "out3b"}, pair)
	r.setFlag("bak1", "Input_TSLoss", 1)
	r.setFlag("bak1b", "Input_TSLoss", 1)
	r.cycle(r.eng)
	r.cycle(r.eng)
	if n := r.live(AlarmLost); n != 3 {
		t.Fatalf("%d redundancy_lost alarms, want 3 (two legs of s1 and the backup device of s3)", n)
	}
	// The device-level alarm is stored on the standby device.
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND entity_id::text=$2 AND name=$3 AND state<>'cleared'`, r.vb, r.ent["out3b"], AlarmLost); n != 1 {
		t.Fatalf("the alarm for the backup device must sit on its vDCM")
	}
	// One leg recovers: only its alarm clears.
	r.setFlag("bak1b", "Input_TSLoss", 0)
	r.cycle(r.eng)
	r.cycle(r.eng)
	if n := r.live(AlarmLost); n != 2 {
		t.Fatalf("%d alarms after one leg recovered, want 2", n)
	}
	// A retired service has no protection to lose.
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET retired_at=$2 WHERE id::text=$1`, r.svc["s3"], r.clk.Now()); err != nil {
		t.Fatal(err)
	}
	r.cycle(r.eng)
	r.cycle(r.eng)
	if n := r.live(AlarmLost); n != 1 {
		t.Fatalf("%d alarms after s3 was retired, want 1", n)
	}
}

// denyAll is a mask that covers redundancy_lost.
type maskLost struct{ hits int }

func (m *maskLost) Masked(o mask.Observation) (string, bool) {
	for _, n := range o.Names {
		if n == AlarmLost {
			m.hits++
			return "mask-1", true
		}
	}
	return "", false
}

func TestRedundancyAlarmsAreMasked(t *testing.T) {
	r := newRig(t)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	r.setFlag("bak1", "Input_TSLoss", 1)
	m := &maskLost{}
	e := r.newEngine(m)
	for i := 0; i < 4; i++ {
		r.cycle(e)
	}
	if r.live(AlarmLost) != 0 || m.hits == 0 {
		t.Fatalf("a masked redundancy_lost must not be stored (live %d, mask consulted %d times)", r.live(AlarmLost), m.hits)
	}
}

// A backup leg that is powered and receiving next to an active main leg is a hot standby: no
// running_on_backup in failover mode, one in any_backup, none in off. The mode is read at every cycle and
// service.protected (incident engine) follows the same rule.
func TestRunningOnBackupFollowsTheProtectionMode(t *testing.T) {
	r := newRig(t)
	st := &appsettings.Store{Pool: r.pool}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM app_setting WHERE key = 'protection'`) })
	cache := &appsettings.ProtectionCache{Store: st, Now: r.clk.Now}
	r.eng.Protection = cache
	ie := &incident.Engine{Pool: r.pool, Clock: r.clk, Protection: cache}

	pair := func(mainActive bool) path.Stage {
		return path.Stage{Index: 1, Redundancy: "pair", Hops: []path.Hop{
			func() path.Hop {
				h := r.hopA([]path.Node{r.node("in3", r.va, "red-a", "main", mainActive)}, "out3")
				h.Active = mainActive
				return h
			}(),
			{VDCM: path.VDCMRef{ID: r.vb, Name: "red-b", Reachable: true}, Leg: "backup", Active: true, Health: "OK",
				Inputs: []path.Node{r.node("in3b", r.vb, "red-b", "main", true)}, Outputs: []path.Node{r.node("out3b", r.vb, "red-b", "main", true)}, Blocks: []path.Block{}},
		}}
	}
	r.addService("s3", []string{"in3", "out3", "in3b", "out3b"}, pair(true))
	protected := func() bool {
		r.t.Helper()
		r.clk.Advance(20 * time.Second)
		if _, err := ie.Cycle(r.ctx); err != nil {
			r.t.Fatal(err)
		}
		var p bool
		if err := r.pool.QueryRow(r.ctx, `SELECT protected FROM service WHERE id::text=$1`, r.svc["s3"]).Scan(&p); err != nil {
			r.t.Fatal(err)
		}
		return p
	}
	step := func(what string, wantAlarms int, wantProtected bool) {
		t.Helper()
		r.cycle(r.eng)
		r.cycle(r.eng)
		if n := r.live(AlarmOnBackup); n != wantAlarms {
			t.Fatalf("%s: %d running_on_backup alarms, want %d", what, n, wantAlarms)
		}
		if p := protected(); p != wantProtected {
			t.Fatalf("%s: protected=%v, want %v", what, p, wantProtected)
		}
	}
	set := func(mode string) {
		t.Helper()
		if err := st.SetProtection(r.ctx, appsettings.Protection{Mode: mode}, "test"); err != nil {
			t.Fatal(err)
		}
	}

	step("hot standby, default mode", 0, false)
	set(appsettings.ProtectionAnyBackup)
	step("hot standby, any_backup", 1, true)
	set(appsettings.ProtectionFailover)
	step("hot standby, failover again: the alarm clears", 0, false)
	r.setPath("s3", pair(false))
	step("real failover", 1, true)
	set(appsettings.ProtectionOff)
	step("real failover, mode off", 0, false)
}

// An active/active pair whose backup leg is active raises no running_on_backup and is not protected; the same path
// without the mode does both. A partner that drops out is redundancy_lost worded for active/active, with no
// running_on_backup, and the service is a warning because of that alarm, not because it is protected.
func TestActiveActivePairIsNotRunningOnBackup(t *testing.T) {
	r := newRig(t)
	st := &appsettings.Store{Pool: r.pool}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM app_setting WHERE key = 'protection'`) })
	cache := &appsettings.ProtectionCache{Store: st, Now: r.clk.Now}
	r.eng.Protection = cache
	ie := &incident.Engine{Pool: r.pool, Clock: r.clk, Protection: cache}
	hu := &service.HealthUpdater{Pool: r.pool, Clock: r.clk}

	// pair builds the stage; aa marks it active/active, mainActive/mainUp say what the main device does. The
	// backup leg is always up and active.
	pair := func(aa, mainActive, mainUp bool) path.Stage {
		h := r.hopA([]path.Node{r.node("in3", r.va, "red-a", "main", mainActive)}, "out3")
		h.Active = mainActive
		h.VDCM.Reachable = mainUp
		stg := path.Stage{Index: 1, Redundancy: "pair", HAGroup: &path.GroupRef{ID: "g", Name: "pair", Type: "pair"}, Hops: []path.Hop{h,
			{VDCM: path.VDCMRef{ID: r.vb, Name: "red-b", Reachable: true}, Leg: "backup", Active: true, Health: "OK",
				Inputs: []path.Node{r.node("in3b", r.vb, "red-b", "main", true)}, Outputs: []path.Node{r.node("out3b", r.vb, "red-b", "main", true)}, Blocks: []path.Block{}}}}
		if aa {
			stg.HAGroup.Mode = path.HAModeActiveActive
		}
		return stg
	}
	r.addService("s3", []string{"in3", "out3", "in3b", "out3b"}, pair(true, true, true))
	cycle := func(what string) (onBackup, lost int, protected bool, health string) {
		t.Helper()
		r.cycle(r.eng)
		r.cycle(r.eng)
		r.clk.Advance(20 * time.Second)
		if _, err := ie.Cycle(r.ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := hu.Refresh(r.ctx); err != nil {
			t.Fatal(err)
		}
		if err := r.pool.QueryRow(r.ctx, `SELECT protected FROM service WHERE id::text=$1`, r.svc["s3"]).Scan(&protected); err != nil {
			t.Fatal(err)
		}
		return r.live(AlarmOnBackup), r.live(AlarmLost), protected, r.health("s3")
	}
	expect := func(what string, wantBackup, wantLost int, wantProtected bool, wantHealth string) {
		t.Helper()
		b, l, p, h := cycle(what)
		if b != wantBackup || l != wantLost || p != wantProtected || h != wantHealth {
			t.Fatalf("%s: running_on_backup=%d redundancy_lost=%d protected=%v health=%s, want %d %d %v %s", what, b, l, p, h, wantBackup, wantLost, wantProtected, wantHealth)
		}
	}
	set := func(mode string) {
		t.Helper()
		if err := st.SetProtection(r.ctx, appsettings.Protection{Mode: mode}, "test"); err != nil {
			t.Fatal(err)
		}
	}

	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		set(mode)
		expect("active/active, both carry, "+mode, 0, 0, false, "OK")
	}
	// The same fixture as active/standby: any_backup counts the backup leg, failover calls it a hot standby.
	r.setPath("s3", pair(false, true, true))
	set(appsettings.ProtectionAnyBackup)
	expect("active/standby, both active, any_backup", 1, 0, true, "WARNING")
	set(appsettings.ProtectionFailover)
	expect("active/standby, both active, failover", 0, 0, false, "OK")

	// The main device drops out. Active/standby: a failover, running on the backup. Active/active: the service
	// keeps running on the other device, which is a lost partner and no backup.
	r.setPath("s3", pair(false, false, false))
	expect("active/standby, main down", 1, 0, true, "WARNING")
	r.setPath("s3", pair(true, false, false))
	expect("active/active, main down", 0, 1, false, "WARNING")
	var subject string
	if err := r.pool.QueryRow(r.ctx, `SELECT subject FROM alarm WHERE vdcm_id=$1::uuid AND name=$2 AND state<>'cleared'`, r.va, AlarmLost).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, "one of the two active devices") || !strings.Contains(subject, "red-a") {
		t.Fatalf("subject %q", subject)
	}
	// The main device comes back: the alarm clears and the service is OK again.
	r.setPath("s3", pair(true, true, true))
	expect("active/active, main back", 0, 0, false, "OK")
}
