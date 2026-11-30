//go:build integration

package redundancy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
)

func ab(b bool) *bool { return &b }
func ai(i int) *int   { return &i }

// tsGroupRows is the input_ts group of the rig's main1 with one backup bak1 (and bak1b when two backups are asked for).
func (r *rig) tsGroupRows(mode, activation string, active int, backups ...string) redgroup.Group {
	owner := r.ent["main1"]
	g := redgroup.Group{ID: redgroup.GroupID(owner, redgroup.LevelInputTS), VDCMID: r.va, OwnerEntityID: owner, Level: redgroup.LevelInputTS,
		Selection: redgroup.SelectionSelect, Policy: redgroup.Policy{Mode: mode, Activation: activation}, ObservedAt: r.clk.Now(),
		Legs: []redgroup.Leg{{EntityID: owner, Role: redgroup.RoleMain, Active: ab(active == 0)}}}
	if len(backups) == 0 {
		backups = []string{"bak1"}
	}
	for i, b := range backups {
		g.Legs = append(g.Legs, redgroup.Leg{EntityID: r.ent[b], Role: redgroup.RoleBackup, Index: i + 1, Parent: ai(0), Active: ab(active == i+1)})
	}
	return g
}

// putGroups stores the groups of device va, as the discovery apply and the fast loop do.
func (r *rig) putGroups(gs ...redgroup.Group) {
	r.t.Helper()
	tx, err := r.pool.Begin(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := redstore.ReplaceDevice(r.ctx, tx, r.va, gs, true, r.clk.Now()); err != nil {
		_ = tx.Rollback(r.ctx)
		r.t.Fatal(err)
	}
	if err := tx.Commit(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

// groupStage is a stage of the service of the group: its hop carries the group (path schema 3).
func (r *rig) groupStage(g redgroup.Group) path.Stage {
	in := []path.Node{}
	for _, l := range g.Legs {
		in = append(in, path.Node{Entity: path.EntityRef{EntityID: l.EntityID, VDCMID: r.va, VDCMName: "red-a", Label: "IN " + l.EntityID[:4]}, Health: "OK", Role: string(l.Role), Active: true})
	}
	h := r.hopA(in, "out1")
	h.Groups = []path.RGroup{rgroupOf(g)}
	return path.Stage{Index: 1, Redundancy: "none", Hops: []path.Hop{h}}
}

// gcycle stores the group as the fast loop would (so the device state is fresh), advances the clock and runs a cycle.
func (r *rig) gcycle(e *Engine, g redgroup.Group) Result {
	r.t.Helper()
	r.clk.Advance(15 * time.Second)
	g.ObservedAt = r.clk.Now()
	r.putGroups(g)
	res, err := e.Cycle(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) groupEngine(model *string) *Engine {
	e := r.newEngine(nil)
	e.Model = func(context.Context) string { return *model }
	return e
}

func (r *rig) alarmRow(name string) (key, cat, sev, ent string, detail map[string]any) {
	r.t.Helper()
	var raw []byte
	if err := r.pool.QueryRow(r.ctx, `SELECT identity_key, category, severity, coalesce(entity_id::text,''), detail FROM alarm
		WHERE vdcm_id::text = ANY($1) AND origin='monitor' AND starts_with(identity_key,$2) AND name=$3 AND state<>'cleared'`,
		[]string{r.va, r.vb}, Prefix, name).Scan(&key, &cat, &sev, &ent, &raw); err != nil {
		r.t.Fatalf("alarm %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		r.t.Fatal(err)
	}
	return
}

func TestGroupModelLifecycle(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	g := r.tsGroupRows("Floating", "Always", 0)
	r.addService("g1", []string{"main1", "bak1", "out1"}, r.groupStage(g))
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 0)

	for i := 0; i < 4; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 || res.Raised != 0 {
			t.Fatalf("healthy, cycle %d: %+v", i, res)
		}
	}

	// The standby loses its signal.
	r.setFlag("bak1", "Input_TSLoss", 1)
	if res := r.gcycle(e, g); res.Findings != 1 || res.Raised != 0 {
		t.Fatalf("first evaluation %+v", res)
	}
	if res := r.gcycle(e, g); res.Raised != 1 {
		t.Fatalf("second evaluation %+v", res)
	}
	key, cat, sev, ent, d := r.alarmRow(AlarmLost)
	if key != Prefix+"lost|"+g.ID+"|"+r.ent["bak1"] || cat != "redundancy" || sev != "warning" || ent != r.ent["bak1"] {
		t.Fatalf("%s %s %s %s", key, cat, sev, ent)
	}
	if d["groupId"] != g.ID || d["level"] != "input_ts" || d["mode"] != "Floating" || d["activation"] != "Always" || d["standby"] == nil || d["legs"] == nil || d["state"] != "redundancy_lost" {
		t.Fatalf("detail %+v", d)
	}
	// steady state writes nothing
	for i := 0; i < 3; i++ {
		if res := r.gcycle(e, g); res.Raised+res.Cleared+res.Updated != 0 {
			t.Fatalf("steady state: %+v", res)
		}
	}
	// recovery
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Cleared != 1 {
		t.Fatalf("%+v", res)
	}
	if n := r.live(AlarmLost); n != 0 {
		t.Fatalf("%d", n)
	}

	// The main fails and the device switches to the backup (Floating).
	r.setFlag("main1", "Input_TSLoss", 1)
	r.gcycle(e, g)
	gb := r.tsGroupRows("Floating", "Always", 1)
	r.gcycle(e, gb)
	r.gcycle(e, gb)
	if n := r.live(AlarmOnBackup); n != 1 {
		t.Fatalf("%d running_on_backup", n)
	}
	if n := r.live(AlarmLost); n != 1 {
		t.Fatalf("%d redundancy_lost (the former main)", n)
	}
	key, _, sev, ent, d = r.alarmRow(AlarmOnBackup)
	if key != Prefix+"backup|"+g.ID || sev != "info" || ent != r.ent["bak1"] || d["cause"] != CauseFailure {
		t.Fatalf("%s %s %s %+v", key, sev, ent, d)
	}
	if ah, ok := d["activeHop"].(map[string]any); !ok || ah["entityId"] != r.ent["bak1"] || d["primary"] == nil {
		t.Fatalf("the legacy keys stay: %+v", d)
	}
	_, _, _, ent, d = r.alarmRow(AlarmLost)
	if ent != r.ent["main1"] || d["standby"].(map[string]any)["role"] != "main" {
		t.Fatalf("%s %+v", ent, d)
	}

	// Both legs lost: only the gauge says it (no device alarm exists): redundancy_exhausted, critical, loss, on the owner.
	r.setFlag("bak1", "Input_TSLoss", 1)
	r.gcycle(e, gb)
	r.gcycle(e, gb)
	if n := r.live(AlarmExhausted); n != 1 {
		t.Fatalf("%d redundancy_exhausted", n)
	}
	key, cat, sev, ent, _ = r.alarmRow(AlarmExhausted)
	if key != Prefix+"exhausted|"+g.ID || cat != "loss" || sev != "critical" || ent != r.ent["main1"] {
		t.Fatalf("%s %s %s %s", key, cat, sev, ent)
	}
	if n := r.live(AlarmLost); n != 0 || r.live(AlarmOnBackup) != 0 {
		t.Fatalf("both lost leaves only redundancy_exhausted: lost %d onbackup %d", n, r.live(AlarmOnBackup))
	}

	// Recovery of the backup clears exhausted; the main is still down.
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.gcycle(e, gb)
	r.gcycle(e, gb)
	if r.live(AlarmExhausted) != 0 || r.live(AlarmOnBackup) != 1 || r.live(AlarmLost) != 1 {
		t.Fatalf("exhausted %d onbackup %d lost %d", r.live(AlarmExhausted), r.live(AlarmOnBackup), r.live(AlarmLost))
	}
	// A restart of the engine raises no duplicate and writes no new row.
	before := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix)
	restarted := r.groupEngine(&model)
	for i := 0; i < 4; i++ {
		r.gcycle(restarted, gb)
	}
	if after := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND starts_with(identity_key,$2)`, []string{r.va, r.vb}, Prefix); after != before {
		t.Fatalf("%d alarm rows before the restart, %d after", before, after)
	}
}

func TestGroupModelAutoIdleInactiveNodeAndUnreachableDevice(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	g := r.tsGroupRows("Floating", "Auto", 0)
	r.addService("g1", []string{"main1", "bak1", "out1"}, r.groupStage(g))
	r.setFlag("main1", "Input_TSLoss", 0)

	// MEG Gridcast: an SRT backup, activation Auto, receiveState Inactive, no signal: idle, not lost.
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET protocol='SRT', attrs = '{"receiveMode":"On","receiveState":"Inactive"}'::jsonb WHERE id::text=$1`, r.ent["bak1"]); err != nil {
		t.Fatal(err)
	}
	r.setFlag("bak1", "Input_TSLoss", 1)
	for i := 0; i < 4; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 {
			t.Fatalf("an idle Auto standby: %+v", res)
		}
	}
	// the same standby, receiveState Active and still no signal: lost
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET attrs = '{"receiveMode":"On","receiveState":"Active"}'::jsonb WHERE id::text=$1`, r.ent["bak1"]); err != nil {
		t.Fatal(err)
	}
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	r.gcycle(e, g)
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.gcycle(e, g)
	r.gcycle(e, g)
	if r.live(AlarmLost) != 0 {
		t.Fatal("cleared")
	}

	// MUX 02: the device is the inactive node of a Main/Backup pair; its SRT sources are Auto and Inactive.
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET attrs = '{"receiveMode":"Auto","receiveState":"Inactive"}'::jsonb WHERE id::text=$1`, r.ent["bak1"]); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=false, ha_info='{"role":"Backup"}'::jsonb WHERE id::text=$1`, r.va); err != nil {
		t.Fatal(err)
	}
	r.setFlag("main1", "Input_TSLoss", 1)
	r.setFlag("bak1", "Input_TSLoss", 1)
	for i := 0; i < 4; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 {
			t.Fatalf("an inactive HA node says nothing: %+v", res)
		}
	}
	// ...and a node that is active again with both lost raises exhausted; an unreachable device does not
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=true WHERE id::text=$1`, r.va); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET protocol='UDP', attrs='{}'::jsonb WHERE id::text=$1`, r.ent["bak1"]); err != nil {
		t.Fatal(err)
	}
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Findings != 1 || res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.gcycle(e, g)
	r.gcycle(e, g)
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, r.va); err != nil {
		t.Fatal(err)
	}
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Findings != 0 {
		t.Fatalf("a device that is down is covered by vdcm_unreachable, not by a group alarm: %+v", res)
	}
	// never polled: unknown, never lost
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state='unknown', svc_metrics_state='unknown' WHERE id::text=$1`, r.va); err != nil {
		t.Fatal(err)
	}
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Findings != 0 {
		t.Fatalf("a device never polled gives an unknown leg, not a lost one: %+v", res)
	}
}

func TestFlipFromLegacyClearsTheOldKeysOnce(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelLegacy
	e := r.groupEngine(&model)
	g := r.tsGroupRows("Floating", "Always", 0)
	// the stored path is the legacy one (roles, no groups); the groups are in the store only
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	r.putGroups(g)
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 1)

	r.gcycle(e, g)
	r.gcycle(e, g)
	key, _, _, _, _ := r.alarmRow(AlarmLost)
	if key != Prefix+KeyLost+r.ent["bak1"] {
		t.Fatalf("legacy model: %s", key)
	}

	model = appsettings.ModelGroups
	r.gcycle(e, g)
	r.gcycle(e, g)
	r.gcycle(e, g)
	if n := r.live(AlarmLost); n != 1 {
		t.Fatalf("%d redundancy_lost after the flip, want 1", n)
	}
	key, _, _, _, d := r.alarmRow(AlarmLost)
	if key != Prefix+"lost|"+g.ID+"|"+r.ent["bak1"] || d["groupId"] != g.ID {
		t.Fatalf("groups model (the service's legacy path got its group from the store): %s %+v", key, d)
	}
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text = ANY($1) AND starts_with(a.identity_key,$2) AND e.kind='raised'`,
		[]string{r.va, r.vb}, Prefix); n != 2 {
		t.Fatalf("%d raised events: the old alarm and the new one", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text = ANY($1) AND starts_with(a.identity_key,$2) AND e.kind='cleared'`,
		[]string{r.va, r.vb}, Prefix); n != 1 {
		t.Fatalf("%d cleared events: the old alarm once", n)
	}
	// and back: the legacy key returns
	model = appsettings.ModelLegacy
	for i := 0; i < 4; i++ {
		r.gcycle(e, g)
	}
	key, _, _, _, _ = r.alarmRow(AlarmLost)
	if key != Prefix+KeyLost+r.ent["bak1"] || r.live(AlarmLost) != 1 {
		t.Fatalf("back to legacy: %s", key)
	}
}

func TestShadowModeRaisesTheLegacyAlarmsAndRecordsTheDifference(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelShadow
	e := r.groupEngine(&model)
	g := r.tsGroupRows("Floating", "Always", 0)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	r.putGroups(g)
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 1)
	for i := 0; i < 3; i++ {
		r.gcycle(e, g)
	}
	// the legacy model raised its alarm, the group model raised nothing
	key, _, _, _, _ := r.alarmRow(AlarmLost)
	if key != Prefix+KeyLost+r.ent["bak1"] || r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND identity_key LIKE '%:input_ts%'`, []string{r.va, r.vb}) != 0 {
		t.Fatalf("shadow model: %s", key)
	}
	count := func(where string, args ...any) int {
		return r.count(`SELECT count(*) FROM redundancy_shadow WHERE `+where, args...)
	}
	if n := count(`scope='alarm' AND change='same' AND detail->>'name'='redundancy_lost' AND detail->>'entity'=$1`, r.ent["bak1"]); n != 1 {
		t.Fatalf("%d 'same' alarm records for the standby", n)
	}
	if n := count(`scope='state' AND subject=$1 AND change='same'`, g.ID); n != 1 {
		t.Fatalf("%d state records", n)
	}
	total := count(`true`)
	for i := 0; i < 4; i++ {
		r.gcycle(e, g)
	}
	if count(`true`) != total {
		t.Fatalf("an unchanged comparison wrote %d more records", count(`true`)-total)
	}
	// a difference is recorded once: the standby recovers, the legacy alarm clears, nothing differs; then the main is lost
	// while the standby carries, where the two models disagree
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.gcycle(e, g)
	r.gcycle(e, g)
	gbk := r.tsGroupRows("Floating", "Always", 1)
	r.setFlag("main1", "Input_TSLoss", 1)
	r.setPath("s1", r.inputBackupStage(false, true))
	r.gcycle(e, gbk)
	r.gcycle(e, gbk)
	if n := count(`scope='alarm' AND change='raise' AND detail->>'name'='redundancy_lost' AND detail->>'entity'=$1`, r.ent["main1"]); n < 1 {
		t.Fatalf("the group model would raise redundancy_lost for the former main: %d", n)
	}
	if n := count(`scope='alarm' AND detail->>'name'='running_on_backup'`); n < 1 {
		t.Fatal("running_on_backup differs or agrees, and is recorded either way")
	}
}

func TestModelNilAndLegacyIgnoreTheGroups(t *testing.T) {
	r := newRig(t)
	g := r.tsGroupRows("Floating", "Always", 0)
	r.addService("s1", []string{"main1", "bak1", "out1"}, r.inputBackupStage(true, false))
	r.putGroups(g)
	r.setFlag("bak1", "Input_TSLoss", 1)
	m1, m2 := "legacy", "something else"
	shadowBefore := r.count(`SELECT count(*) FROM redundancy_shadow`)
	engines := map[string]*Engine{"nil": r.newEngine(nil), "legacy": r.groupEngine(&m1), "unknown value": r.groupEngine(&m2)}
	for name, e := range engines {
		r.gcycle(e, g)
		if res := r.gcycle(e, g); res.Findings != 1 {
			t.Fatalf("%s: %+v", name, res)
		}
		key, _, _, _, d := r.alarmRow(AlarmLost)
		if key != Prefix+KeyLost+r.ent["bak1"] || d["groupId"] != nil {
			t.Fatalf("%s: %s %+v", name, key, d)
		}
	}
	if n := r.count(`SELECT count(*) FROM redundancy_shadow`); n != shadowBefore {
		t.Fatalf("%d shadow records written in the legacy model", n-shadowBefore)
	}
}

func TestGroupModelReadErrorChangesNoAlarm(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	g := r.tsGroupRows("Floating", "Always", 0)
	r.addService("g1", []string{"main1", "bak1", "out1"}, r.groupStage(g))
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 1)
	r.gcycle(e, g)
	r.gcycle(e, g)
	if r.live(AlarmLost) != 1 {
		t.Fatal("raised")
	}
	ctx, cancel := context.WithCancel(r.ctx)
	cancel()
	r.clk.Advance(15 * time.Second)
	if _, err := e.Cycle(ctx); err == nil {
		t.Fatal("a cycle that cannot read must fail")
	}
	for i := 0; i < 3; i++ {
		_, _ = e.Cycle(ctx)
	}
	if r.live(AlarmLost) != 1 {
		t.Fatal("an unreadable database must not clear alarms")
	}
}

func TestLoadGroupFactsReadsLiveData(t *testing.T) {
	r := newRig(t)
	now := r.clk.Now()
	add := func(key, kind, name, proto string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name, protocol) VALUES ($1::uuid,$2,$3,$4,$5,$6) RETURNING id::text`,
			r.va, kind, key+"-"+r.tag, "sw-"+key+"-"+r.tag, name, proto).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ent[key] = id
		return id
	}
	proc := add("proc", "processing_service", "proc", "")
	isMain := add("ismain", "input_service", "ismain", "")
	isBak := add("isbak", "input_service", "isbak", "")
	for _, e := range [][2]string{{"main1", "ismain"}, {"bak1", "isbak"}} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, r.ent[e[0]], r.ent[e[1]]); err != nil {
			t.Fatal(err)
		}
	}
	// the gauges: the main input service is fine, the backup input service has no signal; the processing owner is in backup
	r.setFlag("ismain", "Input_Svc_Present", 1)
	r.setFlag("isbak", "Input_Svc_Loss", 1)
	r.setFlag("main1", "Input_InBackup", 1)
	r.setFlag("out1", "Output_InBackup", 1)
	// an open loss alarm on the SOURCE of the backup input service, and one of ours that must not count
	for i, c := range []struct{ name, key, origin string }{{"TS Loss", "dev|1", "vdcm"}, {"redundancy_lost", Prefix + "lost|x", "monitor"}} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
			VALUES ($1::uuid,$2,$3,$4,'critical',$5,$6::uuid,$7,'open')`, r.va, c.origin, c.key, c.name, map[int]string{0: "loss", 1: "redundancy"}[i], r.ent["bak1"], now); err != nil {
			t.Fatal(err)
		}
	}
	// a processing status with serviceInBackup, read 2 minutes ago
	body, _ := json.Marshal(map[string]any{"processing": []map[string]any{{"entityId": proc, "serviceInBackup": true, "at": now.Add(-2 * time.Minute)}}})
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO vdcm_health_state (vdcm_id, app, app_at) VALUES ($1::uuid,$2::jsonb,$3)
		ON CONFLICT (vdcm_id) DO UPDATE SET app=$2::jsonb`, r.va, string(body), now); err != nil {
		t.Fatal(err)
	}

	svcAlt := redgroup.Group{ID: redgroup.GroupID(proc, redgroup.LevelSvcAlternate), VDCMID: r.va, OwnerEntityID: proc, Level: redgroup.LevelSvcAlternate,
		Selection: redgroup.SelectionSelect, ObservedAt: now, Legs: []redgroup.Leg{
			{EntityID: isMain, Role: redgroup.RoleMain, Active: ab(true)}, {EntityID: isBak, Role: redgroup.RoleBackup, Index: 1, Parent: ai(0), Active: ab(false)}}}
	inTS := r.tsGroupRows("Floating", "Always", 0)
	outAlt := redgroup.Group{ID: redgroup.GroupID(r.ent["out1"], redgroup.LevelOutAlternate), VDCMID: r.va, OwnerEntityID: r.ent["out1"], Level: redgroup.LevelOutAlternate,
		Selection: redgroup.SelectionSelect, ObservedAt: now, Legs: []redgroup.Leg{
			{EntityID: proc, Role: redgroup.RoleMain, Active: ab(true)}, {EntityID: isBak, Role: redgroup.RoleBackup, Index: 1, Parent: ai(0), Active: ab(false)}}}
	got, err := LoadGroupFacts(r.ctx, r.pool, []redgroup.Group{svcAlt, inTS, outAlt}, now)
	if err != nil {
		t.Fatal(err)
	}
	s := got[svcAlt.ID]
	if len(s.Legs) != 2 || !s.Legs[0].Reachable || s.Legs[0].Loss == nil || *s.Legs[0].Loss || len(s.Legs[0].Alarms) != 0 {
		t.Fatalf("main input service: %+v", s.Legs[0])
	}
	if s.Legs[1].Loss == nil || !*s.Legs[1].Loss || len(s.Legs[1].Alarms) != 1 || !strings.Contains(s.Legs[1].Alarms[0], "TS Loss") {
		t.Fatalf("backup input service (the alarm sits on its source: alarms of ours do not count): %+v", s.Legs[1])
	}
	if s.InBackup == nil || !*s.InBackup || s.InBackupFreshFor != redgroup.ProcessingFreshFor || !s.InBackupAt.Equal(now.Add(-2*time.Minute)) {
		t.Fatalf("serviceInBackup from the stored processing status: %+v %v %s", s.InBackup, s.InBackupAt, s.InBackupFreshFor)
	}
	t1 := got[inTS.ID]
	if t1.InBackup == nil || !*t1.InBackup || t1.InBackupFreshFor != 0 {
		t.Fatalf("Input_InBackup of the main source: %+v", t1.InBackup)
	}
	o := got[outAlt.ID]
	if o.InBackup == nil || !*o.InBackup {
		t.Fatalf("Output_InBackup of the owner: %+v", o.InBackup)
	}
	// stale gauges (older than 5 minutes) are not facts
	r.clk.Advance(6 * time.Minute)
	got, err = LoadGroupFacts(r.ctx, r.pool, []redgroup.Group{inTS}, r.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if lf := got[inTS.ID].Legs[0]; lf.Loss != nil || !lf.FlagsAt.IsZero() || got[inTS.ID].InBackup != nil {
		t.Fatalf("a gauge older than 5 minutes: %+v", lf)
	}
	// no groups, nothing to read
	if out, err := LoadGroupFacts(r.ctx, r.pool, nil, now); err != nil || len(out) != 0 {
		t.Fatalf("%v %v", out, err)
	}
}

func TestMergeLostFromARealAlarm(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	owner := r.ent["main1"]
	g := redgroup.Group{ID: redgroup.GroupID(owner, redgroup.LevelInputMerge), VDCMID: r.va, OwnerEntityID: owner, Level: redgroup.LevelInputMerge,
		Selection: redgroup.SelectionMerge, ObservedAt: r.clk.Now(), Legs: []redgroup.Leg{
			{EntityID: owner, Role: redgroup.RoleMain}, {EntityID: owner, Role: redgroup.RoleBackup, Sub: "backup_socket", Index: 1, Parent: ai(0)}}}
	r.addService("m1", []string{"main1", "out1"}, r.groupStage(g))
	r.setFlag("main1", "Input_TSLoss", 0)
	for i := 0; i < 3; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 {
			t.Fatalf("both streams received: %+v", res)
		}
	}
	insert := func(key, app string, typeID int) {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, app, severity, category, entity_id, opened_at, state)
			VALUES ($1::uuid,'vdcm',$2,'Hitless Merge Redundancy Lost',$3,$4,'major','redundancy',$5::uuid,$6,'open')`,
			r.va, key, typeID, app, owner, r.clk.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// an alarm that is not a merge loss changes nothing
	insert("dev|other", "XGRESS", 1)
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Findings != 0 {
		t.Fatalf("%+v", res)
	}
	// alarm 795 of the vMFP application, spelled as the device spells it
	insert("dev|795", "VMFP", 795)
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Findings != 1 || res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	key, cat, sev, ent, d := r.alarmRow(AlarmLost)
	if key != Prefix+"lost|"+g.ID+"|"+owner+"|merge" || cat != "redundancy" || sev != "warning" || ent != owner || d["state"] != "redundancy_lost" {
		t.Fatalf("%s %s %s %s %+v", key, cat, sev, ent, d)
	}
	if rs, _ := d["reasons"].([]any); len(rs) != 1 || rs[0] != "at least one stream not received (alarm 795)" {
		t.Fatalf("%+v", d["reasons"])
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared', cleared_at=$2 WHERE identity_key='dev|795' AND vdcm_id::text=$1`, r.va, r.clk.Now()); err != nil {
		t.Fatal(err)
	}
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Cleared != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestBackupTransitionDuringASplice(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	g0 := r.tsGroupRows("Revertive", "Always", 0)
	g1 := r.tsGroupRows("Revertive", "Always", 1)
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 0)

	run := func(t *testing.T, e *Engine, name string) map[string]any {
		r.addService(name, []string{"main1", "bak1", "out1"}, r.groupStage(g0))
		for i := 0; i < 3; i++ {
			r.gcycle(e, g0)
		}
		r.gcycle(e, g1) // the carrying leg changes
		r.gcycle(e, g1)
		_, _, _, _, d := r.alarmRow(AlarmOnBackup)
		return d
	}

	t.Run("the stored splice channel of the service (default source)", func(t *testing.T) {
		e := r.groupEngine(&model)
		now := r.clk.Now()
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO splice_channel (entity_id, vdcm_id, mode, state, state_since, observed_at)
			VALUES ($1::uuid,$2::uuid,'AdInsertion','insertion',$3,$3)`, r.ent["out1"], r.va, now); err != nil {
			t.Fatal(err)
		}
		d := run(t, e, "sp1")
		if d["duringSplice"] != true || d["spliceNote"] != SpliceNote {
			t.Fatalf("%+v", d)
		}
		if d["cause"] == nil {
			t.Fatalf("%+v", d)
		}
	})
}

func TestSpliceHookIsInjectable(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	var asked [][]string
	e.Splice = func(_ context.Context, ids []string) (map[string][]redgroup.SpliceState, error) {
		asked = append(asked, ids)
		return map[string][]redgroup.SpliceState{ids[0]: {{ServiceEntityID: "x", State: "insertion", Since: r.clk.Now(), ObservedAt: r.clk.Now()}}}, nil
	}
	g0 := r.tsGroupRows("Revertive", "Always", 0)
	g1 := r.tsGroupRows("Revertive", "Always", 1)
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 0)
	r.addService("sp2", []string{"main1", "bak1", "out1"}, r.groupStage(g0))
	for i := 0; i < 3; i++ {
		r.gcycle(e, g0)
	}
	if len(asked) != 0 {
		t.Fatalf("no change, no splice read: %v", asked)
	}
	r.gcycle(e, g1)
	r.gcycle(e, g1)
	if len(asked) == 0 || len(asked[0]) != 1 || asked[0][0] != r.svc["sp2"] {
		t.Fatalf("the hook is asked for the services whose groups changed: %v", asked)
	}
	if _, _, _, _, d := r.alarmRow(AlarmOnBackup); d["duringSplice"] != true {
		t.Fatalf("%+v", d)
	}
	// a failing hook never fails the cycle and flags nothing
	e2 := r.groupEngine(&model)
	e2.Splice = func(context.Context, []string) (map[string][]redgroup.SpliceState, error) {
		return nil, context.DeadlineExceeded
	}
	r.gcycle(e2, g1)
	r.gcycle(e2, g0)
}

// urlGroupRows is the input_url group of the rig's main1 with its four URL legs, as the adapter makes it: every leg is the
// source itself, no leg has an Active.
func (r *rig) urlGroupRows() redgroup.Group {
	owner := r.ent["main1"]
	g := redgroup.Group{ID: redgroup.GroupID(owner, redgroup.LevelInputURL), VDCMID: r.va, OwnerEntityID: owner, Level: redgroup.LevelInputURL,
		Selection: redgroup.SelectionSelect, ObservedAt: r.clk.Now()}
	for i, sub := range []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"} {
		l := redgroup.Leg{EntityID: owner, RawID: "src", Sub: sub, Name: "http://cdn/" + sub + "?token=***", Role: redgroup.RoleBackup, Index: i, Parent: ai(0)}
		if i == 0 {
			l.Role, l.Parent = redgroup.RoleMain, nil
		}
		g.Legs = append(g.Legs, l)
	}
	return g
}

// An input_url group raises nothing, and the redundancy alarms an earlier version raised for it resolve: the reconcile of the
// engine runs over every vDCM that has a live alarm below the prefix.
func TestURLGroupRaisesNothingAndOldAlarmsResolve(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	g := r.urlGroupRows()
	owner := r.ent["main1"]
	in := []path.Node{r.node("main1", r.va, "red-a", "main", true)}
	h := r.hopA(in, "out1")
	h.Groups = []path.RGroup{rgroupOf(g)}
	r.addService("u1", []string{"main1", "out1"}, path.Stage{Index: 1, Redundancy: "none", Hops: []path.Hop{h}})
	r.setFlag("main1", "Input_TSLoss", 1) // every leg is the same lost source: both_lost before this change

	// The alarms of the old evaluation: a standby lost, on backup and exhausted for the URL group.
	var conds []alarm.Condition
	for _, f := range []Finding{
		{Name: AlarmLost, Key: KeyLost + g.ID + "|" + owner + "|url:backup", EntityID: owner, VDCMID: r.va, Severity: alarm.SevWarning},
		{Name: AlarmOnBackup, Key: KeyOnBackup + g.ID, EntityID: owner, VDCMID: r.va, Severity: alarm.SevInfo},
		{Name: AlarmExhausted, Key: KeyExhausted + g.ID, EntityID: owner, VDCMID: r.va, Severity: alarm.SevCritical, Category: alarm.CatLoss},
	} {
		f.Subject = "old " + f.Name
		conds = append(conds, f.Condition())
	}
	for i := 0; i < 3; i++ { // the monitor debounces a raise
		if _, err := e.Alarms.Reconcile(r.ctx, r.va, alarm.Scope{Prefix: Prefix, Source: "rule"}, conds); err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(15 * time.Second)
	}
	for _, n := range []string{AlarmLost, AlarmOnBackup, AlarmExhausted} {
		if r.live(n) != 1 {
			t.Fatalf("the old %s alarm is not open (%d)", n, r.live(n))
		}
	}

	for i := 0; i < 5; i++ {
		r.gcycle(e, g)
	}
	for _, n := range []string{AlarmLost, AlarmOnBackup, AlarmExhausted, AlarmDegraded, AlarmStateUnknown} {
		if r.live(n) != 0 {
			t.Errorf("%s: %d still open for an input_url group", n, r.live(n))
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND origin='monitor' AND starts_with(identity_key,$2) AND state<>'cleared'`,
		[]string{r.va, r.vb}, Prefix); n != 0 {
		t.Errorf("%d redundancy alarms open", n)
	}
	// and it stays quiet
	for i := 0; i < 3; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 || res.Raised != 0 {
			t.Fatalf("%+v", res)
		}
	}
}
