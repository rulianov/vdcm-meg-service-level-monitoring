//go:build integration

package redundancy

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/appsettings"
)

// The owner rule "backup chain health" through the engine: the standby backup bak1 of the rig's main1 is fed by the
// output bkout of another device (vdcm b), which belongs to the service "Jackpot" (its input, its blocks, that output).
// The chain's health decides redundancy_lost and redundancy_degraded for bak1; the alarms clear when the chain is OK.

// feedRig adds the backup service to the rig: a gateway on device b, the link into bak1 and bak1 as its receiver.
func (r *rig) feedRig() (bkout string) {
	r.t.Helper()
	ent := func(kind, key string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name, protocol) VALUES ($1::uuid,$2,$3,$4,$5,'UDP') RETURNING id::text`,
			r.vb, kind, key+"-"+r.tag, "sw-"+key+"-"+r.tag, key).Scan(&id); err != nil {
			r.t.Fatal(err)
		}
		r.ent[key] = id
		return id
	}
	src, in, osvc, out := ent("source", "bksrc"), ent("input_service", "bkin"), ent("output_service", "bksvc"), ent("output_ts", "bkout")
	for _, e := range [][3]string{{src, in, "contains"}, {in, osvc, "routes"}, {out, osvc, "contains"}} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,$3)`, e[0], e[1], e[2]); err != nil {
			r.t.Fatal(err)
		}
	}
	var svc string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health, functions) VALUES ($1,'OK','{passthrough}') RETURNING id::text`, "Jackpot-"+r.tag).Scan(&svc); err != nil {
		r.t.Fatal(err)
	}
	r.svc["Jackpot"] = svc
	for _, m := range []string{src, in, osvc, out} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, svc, m); err != nil {
			r.t.Fatal(err)
		}
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'receiver')`, svc, r.ent["bak1"]); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation) VALUES ($1::uuid,$2::uuid,'udp',0.99,'auto','{}'::jsonb)`, out, r.ent["bak1"]); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) bkAlarm(entity, name, severity, category string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,$3,$4,$5,$6::uuid,$7,'open') RETURNING id::text`, r.vb, name+"-"+r.tag, name, severity, category, entity, r.clk.Now()).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) clearBkAlarm(id string) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared', cleared_at=$2 WHERE id::text=$1`, id, r.clk.Now()); err != nil {
		r.t.Fatal(err)
	}
}

func TestBackupChainHealthRaisesAndClearsTheAlarms(t *testing.T) {
	r := newRig(t)
	model := appsettings.ModelGroups
	e := r.groupEngine(&model)
	bkout := r.feedRig()
	g := r.tsGroupRows("Floating", "Always", 0)
	r.addService("g1", []string{"main1", "bak1", "out1"}, r.groupStage(g))
	r.setFlag("main1", "Input_TSLoss", 0)
	r.setFlag("bak1", "Input_TSLoss", 0)
	// the rig's device b has to be answered by the hop reachability the builder reads: it is rest_state up

	for i := 0; i < 4; i++ {
		if res := r.gcycle(e, g); res.Findings != 0 || res.Raised != 0 {
			t.Fatalf("healthy chain, cycle %d: %+v", i, res)
		}
	}

	// The chain degrades (a warning on the backup's output): redundancy_degraded after two evaluations.
	warn := r.bkAlarm(bkout, "Bitrate low", "minor", "redundancy")
	r.gcycle(e, g)
	if res := r.gcycle(e, g); res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	key, cat, sev, ent, d := r.alarmRow(AlarmDegraded)
	if key != Prefix+"degraded|"+g.ID+"|"+r.ent["bak1"] || cat != "redundancy" || sev != "warning" || ent != r.ent["bak1"] || d["state"] != "ok" {
		t.Fatalf("%s %s %s %s %+v", key, cat, sev, ent, d)
	}
	sb, _ := d["standby"].(map[string]any)
	if sb["programme"] != "Jackpot-"+r.tag || sb["feed"] == nil {
		t.Fatalf("the alarm names the programme and carries the chain: %+v", sb)
	}
	var subject string
	if err := r.pool.QueryRow(r.ctx, `SELECT subject FROM alarm WHERE identity_key = $1 AND state<>'cleared'`, key).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Backup degraded:", "on red-a", "Jackpot-" + r.tag, "alarm Bitrate low (minor)"} {
		if !strings.Contains(subject, want) {
			t.Errorf("subject %q lacks %q", subject, want)
		}
	}
	if r.live(AlarmLost) != 0 {
		t.Fatal("a warning on the chain is not a lost backup")
	}

	// The chain fails (an alarm on its output): redundancy_lost with the feed reasons; the degraded alarm goes.
	r.clearBkAlarm(warn)
	crit := r.bkAlarm(bkout, "TS Loss", "critical", "loss")
	r.gcycle(e, g)
	r.gcycle(e, g)
	if r.live(AlarmLost) != 1 {
		t.Fatalf("redundancy_lost %d, degraded %d", r.live(AlarmLost), r.live(AlarmDegraded))
	}
	key, _, sev, ent, d = r.alarmRow(AlarmLost)
	if key != Prefix+"lost|"+g.ID+"|"+r.ent["bak1"] || sev != "warning" || ent != r.ent["bak1"] || d["state"] != "redundancy_lost" {
		t.Fatalf("%s %s %s %+v", key, sev, ent, d)
	}
	if rs, _ := d["reasons"].([]any); len(rs) != 1 || !strings.Contains(rs[0].(string), "feed chain: ") || !strings.Contains(rs[0].(string), "alarm TS Loss (critical)") {
		t.Fatalf("reasons %+v", d["reasons"])
	}
	if err := r.pool.QueryRow(r.ctx, `SELECT subject FROM alarm WHERE identity_key = $1 AND state<>'cleared'`, key).Scan(&subject); err != nil || !strings.Contains(subject, "Backup lost:") || !strings.Contains(subject, "Jackpot-"+r.tag) {
		t.Fatalf("%q %v", subject, err)
	}
	if r.live(AlarmExhausted) != 0 || r.health("g1") == "ALARM" {
		t.Fatalf("a lost backup alone is a warning: %s", r.health("g1"))
	}

	// The chain recovers: held for 30 s, then both alarms clear by themselves.
	r.clearBkAlarm(crit)
	r.gcycle(e, g)
	if r.live(AlarmLost) != 1 {
		t.Fatal("the hold-down keeps the alarm for 30 s")
	}
	for i := 0; i < 6; i++ {
		r.gcycle(e, g)
	}
	if r.live(AlarmLost) != 0 || r.live(AlarmDegraded) != 0 {
		t.Fatalf("redundancy_lost %d, degraded %d after the chain recovered", r.live(AlarmLost), r.live(AlarmDegraded))
	}
}
