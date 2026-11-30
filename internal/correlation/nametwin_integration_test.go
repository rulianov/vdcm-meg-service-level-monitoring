//go:build integration

package correlation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/devicetag"
)

// The pair name join against PostgreSQL (docs/DESIGN_PAIR_NAME_JOIN.md): two TSX services of the two devices of an HA
// pair become one service with the discovery, the Syncers and the engine as the monitor runs them; the older row stays,
// the other is retired with forwarded_to, the tags are united, what an operator attached to the retired row follows it,
// the history stays on the retired row, nothing churns, and the services split again when the rule or the group goes.

// tsxInv is the TSX chain of the lab on one device: an SRT listener on port, input service TSX (service id 1),
// processing service TSX, two output services TSX on an HTTP and an SRT output TS.
func tsxInv(name string, port int) ([]vdcm.Entity, []vdcm.Edge) {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S", SwRef: "1-65532-0--", Name: "SRT listener :" + fmt.Sprint(port), Protocol: "SRT",
		Attrs: map[string]any{"mode": "Listener", "receptionPort": port, "targetUdp": 25000 + port%100, "inputType": "SRT"}}
	in := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I", SwRef: "1-65532-0-1-", Name: name, Attrs: map[string]any{"serviceId": 1, "sourceId": "S", "serviceSystemName": name}}
	pr := vdcm.Entity{Kind: vdcm.KindProcessingService, NativeID: "P", SwRef: "2-65534-0-1-", Name: name, Attrs: map[string]any{"sid": 1}}
	o1 := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O1", SwRef: "1-65530-0-1-", Name: name, Protocol: "HTTP", Attrs: map[string]any{"sid": 1}}
	o2 := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O2", SwRef: "1-0-0-1-", Name: name, Protocol: "SRT", Attrs: map[string]any{"sid": 1}}
	t1 := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T1", Name: "HTTP :0", Protocol: "HTTP", Attrs: map[string]any{}}
	t2 := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T2", Name: "SRT :26000", Protocol: "SRT", Attrs: map[string]any{"receptionPort": 26000}}
	e := func(from, to vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
		return vdcm.Edge{From: from.Ref(), To: to.Ref(), Kind: k}
	}
	return []vdcm.Entity{src, in, pr, o1, o2, t1, t2}, []vdcm.Edge{
		e(src, in, vdcm.EdgeContains), e(in, pr, vdcm.EdgeProcesses), e(pr, o1, vdcm.EdgeRoutes), e(pr, o2, vdcm.EdgeRoutes),
		e(t1, o1, vdcm.EdgeContains), e(t2, o2, vdcm.EdgeContains)}
}

// pairRig registers two devices a and b with a TSX chain each, in an HA group of the type and mode, with the name
// join switched off, and runs the engine once: two services.
type pairRig struct {
	*rig
	group, svcA, svcB string
	off               bool
}

func newPairRig(t *testing.T, model, mode string) *pairRig {
	t.Helper()
	r := newRig(t)
	r.device("a", "172.16.7.1")
	r.device("b", "172.16.7.2")
	if model != "" {
		r.setModel(model)
	}
	p := &pairRig{rig: r, off: true}
	r.eng.NameJoinOff = func(context.Context) bool { return p.off }
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO ha_group (name, type, mode) VALUES ($1,'pair',$2) RETURNING id::text`, "t"+r.tag+"-nj", mode).Scan(&p.group); err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE vdcm SET ha_group_id=$2::uuid, ha_role='main' WHERE id::text=$1`, r.ids["a"], p.group)
	r.exec(`UPDATE vdcm SET ha_group_id=$2::uuid, ha_role='backup' WHERE id::text=$1`, r.ids["b"], p.group)
	p.inventory()
	r.run()
	p.svcA, p.svcB = r.holder("a", "O1"), r.holder("b", "O1")
	if p.svcA == "" || p.svcB == "" || p.svcA == p.svcB {
		t.Fatalf("with the rule off there are two services, have %v", p.live())
	}
	return p
}

// inventory is one discovery of both devices (the same inventory every time) followed by the Syncers.
func (p *pairRig) inventory() {
	for _, d := range []string{"a", "b"} {
		es, ed := tsxInv("TSX", 10000)
		p.apply(d, es, ed)
	}
}

func (p *pairRig) live() []string {
	var out []string
	for _, d := range []string{"a", "b"} {
		out = append(out, fmt.Sprintf("%s:%s", d, p.holder(d, "O1")))
	}
	return out
}

func (p *pairRig) tags(id string) []string { return p.tagsOf(id) }

func TestPairNameJoinMergesRetiresAndSplits(t *testing.T) {
	for _, c := range []struct{ model, mode string }{
		{"", "active_active"}, {"", "active_standby"}, {"groups", "active_active"}, {"groups", "active_standby"},
	} {
		t.Run(c.model+"/"+c.mode, func(t *testing.T) { pairJoinScenario(t, c.model, c.mode) })
	}
}

func pairJoinScenario(t *testing.T, model, mode string) {
	p := newPairRig(t, model, mode)
	r := p.rig
	older, newer := p.svcA, p.svcB // the Syncer of a ran first
	if err := r.pool.QueryRow(r.ctx, `SELECT id::text FROM service WHERE id = ANY($1::uuid[]) ORDER BY created_at, id LIMIT 1`, []string{p.svcA, p.svcB}).Scan(&older); err != nil {
		t.Fatal(err)
	}
	if older == p.svcA {
		newer = p.svcB
	} else {
		newer = p.svcA
	}
	// What an operator and the monitor attached to the two rows before the join.
	p.setTags(older, "FIESTA", "sports")
	p.setTags(newer, "edge", "SPORTS")
	exec := r.exec
	exec(`INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'r', 't')`, newer)
	exec(`INSERT INTO silence (matcher, ends_at, created_by) VALUES (jsonb_build_object('serviceId', $1::text, 'alarmName', 'a'), now() + interval '1 day', 't')`, newer)
	exec(`INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text, $2::text)), now(), now() + interval '1 hour', 't')`, newer, older)
	for _, id := range []string{older, newer} {
		exec(`INSERT INTO kpi_daily (service_id, day, seconds_ok) VALUES ($1::uuid, current_date, 3600)`, id)
		exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ('service', $1::uuid, 'OK', now() - interval '1 hour')`, id)
	}
	// Nothing changes until the rule is on.
	if res := r.run(); res.Changed() {
		t.Fatalf("a run with the rule off changed %+v", res)
	}

	// On: one service, the older row stays, the newer is retired with forwarded_to.
	p.off = false
	res := r.run()
	if res.ServicesRetired != 1 || res.ServicesCreated != 0 {
		t.Fatalf("join: %+v\n%s", res, r.trace())
	}
	keeper := r.holder("a", "O1")
	if keeper != older || r.holder("b", "O1") != older || r.serviceVDCMs(keeper) != 2 {
		t.Fatalf("the service of both devices must be the older row %s, got %s / %s", older, r.holder("a", "O1"), r.holder("b", "O1"))
	}
	if r.count(`SELECT count(*) FROM service WHERE id::text=$1 AND retired_at IS NOT NULL AND forwarded_to::text=$2`, newer, keeper) != 1 {
		t.Fatalf("the newer row must be retired with forwarded_to the keeper")
	}
	if fwd, ok := servicegroupForwardedTo(r, newer); !ok || fwd != keeper {
		t.Fatalf("ForwardedTo(%s) = %s %v", newer, fwd, ok)
	}
	// Both TSX chains are members: two input services, four output services, two sources, four output TSs.
	for _, k := range [][2]string{{"input_service", "2"}, {"output_service", "4"}, {"source", "2"}, {"output_ts", "4"}, {"processing_service", "2"}} {
		var n int
		_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id::text=$1 AND e.kind=$2`, keeper, k[0]).Scan(&n)
		if fmt.Sprint(n) != k[1] {
			t.Errorf("%s members: %d, want %s", k[0], n, k[1])
		}
	}
	// Tags: the union, the keeper's own first; the retired row keeps its own.
	if got, want := p.tags(keeper), devicetag.Merge([]string{"FIESTA", "sports"}, []string{"edge", "SPORTS"}); !slices.Equal(got, want) || len(got) != 3 {
		t.Errorf("tags of the keeper %v, want %v", got, want)
	}
	if got := p.tags(newer); !slices.Equal(got, []string{"edge", "SPORTS"}) {
		t.Errorf("the retired row keeps its tags, has %v", got)
	}
	// What named the retired row follows it (service.forward), deduplicated for the window.
	if n := r.count(`SELECT count(*) FROM alarm_mask WHERE service_id::text=$1`, keeper); n != 1 {
		t.Errorf("masks on the keeper: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM silence WHERE matcher->>'serviceId' = $1`, keeper); n != 1 {
		t.Errorf("silences on the keeper: %d", n)
	}
	var scope []byte
	if err := r.pool.QueryRow(r.ctx, `SELECT scope FROM maintenance_window WHERE scope->'serviceIds' ? $1 ORDER BY created_at DESC LIMIT 1`, keeper).Scan(&scope); err != nil {
		t.Fatalf("no window on the keeper: %v", err)
	}
	var sc struct {
		ServiceIDs []string `json:"serviceIds"`
	}
	_ = json.Unmarshal(scope, &sc)
	if len(sc.ServiceIDs) != 1 || sc.ServiceIDs[0] != keeper {
		t.Errorf("window scope %v, want [keeper]", sc.ServiceIDs)
	}
	if n := r.count(`SELECT count(*) FROM alarm_mask WHERE service_id::text=$1`, newer); n != 0 {
		t.Errorf("a mask still names the retired row")
	}
	// History: the retired row keeps its kpi rows (they are history, listed with includeRetired), its open state interval
	// is closed at the retirement, and the keeper's are untouched.
	if r.count(`SELECT count(*) FROM kpi_daily WHERE service_id::text=$1`, newer) != 1 || r.count(`SELECT count(*) FROM kpi_daily WHERE service_id::text=$1`, keeper) != 1 {
		t.Errorf("kpi rows must stay where they were written")
	}
	if r.count(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1 AND to_at IS NULL`, newer) != 0 || r.count(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1 AND to_at IS NULL`, keeper) != 1 {
		t.Errorf("state intervals: the retired row's open interval must be closed, the keeper's open")
	}
	// A merge event on both rows.
	if r.count(`SELECT count(*) FROM event WHERE service_id::text = ANY($1) AND payload->>'change' = 'merged'`, []string{keeper, newer}) < 2 {
		t.Errorf("no merged events")
	}

	// No churn: the same run, then a rediscovery of the same inventory, change nothing and keep the ids.
	if res := r.run(); res.Changed() {
		t.Fatalf("second run changed %+v", res)
	}
	p.inventory()
	if res := r.run(); res.Changed() {
		t.Fatalf("a rediscovery with unchanged inventory changed %+v\n%s", res, r.trace())
	}
	if r.holder("a", "O1") != keeper || r.holder("b", "O1") != keeper {
		t.Fatalf("service ids moved after a rediscovery: %s %s", r.holder("a", "O1"), r.holder("b", "O1"))
	}
	var tagsAfter = p.tags(keeper)
	if r.count(`SELECT count(*) FROM audit_log WHERE action='service.tags_carried' AND target=$1`, keeper) != 1 {
		t.Errorf("tags carried more than once for the keeper")
	}

	// The pair stays joined across a change of the group's mode.
	other := "active_active"
	if mode == other {
		other = "active_standby"
	}
	r.exec(`UPDATE ha_group SET mode=$2 WHERE id::text=$1`, p.group, other)
	if res := r.run(); res.ServicesRetired != 0 || res.ServicesCreated != 0 || r.holder("a", "O1") != keeper {
		t.Fatalf("a mode change must not touch the join: %+v", res)
	}

	// Split 1: the kill switch. The pieces separate, the keeper stays with one device, the other part is a new row that
	// starts with the union of the tags.
	p.off = true
	res = r.run()
	if res.ServicesCreated != 1 || res.ServicesRetired != 0 {
		t.Fatalf("switching off: %+v\n%s", res, r.trace())
	}
	ha, hb := r.holder("a", "O1"), r.holder("b", "O1")
	if ha == hb || (ha != keeper && hb != keeper) {
		t.Fatalf("after the split: %s %s (keeper %s)", ha, hb, keeper)
	}
	fresh := ha
	if fresh == keeper {
		fresh = hb
	}
	if got := p.tags(fresh); !slices.Equal(got, tagsAfter) {
		t.Errorf("the split-off row starts with the tags %v, has %v", tagsAfter, got)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("a run after the split changed %+v", res)
	}

	// Join again, then split 2: the group is deleted. The ids are the same pair of rows (the keeper and the fresh one).
	p.off = false
	if res := r.run(); res.ServicesRetired != 1 {
		t.Fatalf("join again: %+v", res)
	}
	r.exec(`DELETE FROM ha_group WHERE id::text=$1`, p.group)
	if res := r.run(); res.ServicesCreated != 1 || res.ServicesRetired != 0 {
		t.Fatalf("group deleted: %+v\n%s", res, r.trace())
	}
	if r.holder("a", "O1") == r.holder("b", "O1") {
		t.Fatal("the services are still one after the group is gone")
	}
}

// A device that is declared main or backup without a group never joins, and neither does a pool or a pair whose names
// differ: nothing is written.
func TestPairNameJoinIgnoresWhatIsNotAPair(t *testing.T) {
	r := newRig(t)
	r.device("a", "172.16.8.1")
	r.device("b", "172.16.8.2")
	r.exec(`UPDATE vdcm SET ha_role='main' WHERE id::text=$1`, r.ids["a"])
	r.exec(`UPDATE vdcm SET ha_role='backup' WHERE id::text=$1`, r.ids["b"])
	for _, d := range []string{"a", "b"} {
		es, ed := tsxInv("TSX", 10000)
		r.apply(d, es, ed)
	}
	r.run()
	if r.holder("a", "O1") == r.holder("b", "O1") {
		t.Fatal("two devices declared main and backup without a group were joined")
	}
	var pool string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO ha_group (name, type) VALUES ($1,'pool') RETURNING id::text`, "t"+r.tag+"-pool").Scan(&pool); err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE vdcm SET ha_group_id=$1::uuid WHERE id::text = ANY($2)`, pool, []string{r.ids["a"], r.ids["b"]})
	if res := r.run(); res.Changed() || r.holder("a", "O1") == r.holder("b", "O1") {
		t.Fatalf("a pool was joined: %+v", res)
	}
}

// M1 of an internal note that is not part of this repository: the name twin compares names folded, so "TSX" and "tsx" join; in the groups model the
// veto of Reconcile compared them byte for byte and retired the second row without a forward (mask, silence and tags left on a dead
// row). An operator's name on either row is the same case. Both models must forward.
func TestPairNameJoinForwardsWhateverTheNamesAreCalled(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		for _, variant := range []string{"case", "operator on the retired", "operator on the keeper"} {
			t.Run(model+"/"+variant, func(t *testing.T) {
				p := newPairRig(t, model, "active_active")
				r := p.rig
				var older, newer string
				if err := r.pool.QueryRow(r.ctx, `SELECT id::text FROM service WHERE id = ANY($1::uuid[]) ORDER BY created_at, id LIMIT 1`, []string{p.svcA, p.svcB}).Scan(&older); err != nil {
					t.Fatal(err)
				}
				newer = p.svcA
				if older == p.svcA {
					newer = p.svcB
				}
				switch variant {
				case "case":
					// The device that holds the newer row is renamed in case only.
					dev := "a"
					if newer == p.svcB {
						dev = "b"
					}
					es, ed := tsxInv("tsx", 10000)
					r.apply(dev, es, ed)
				case "operator on the retired":
					r.exec(`UPDATE service SET name='Operator TSX', name_source='operator' WHERE id::text=$1`, newer)
				case "operator on the keeper":
					r.exec(`UPDATE service SET name='Operator TSX', name_source='operator' WHERE id::text=$1`, older)
				}
				r.exec(`INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'r', 't')`, newer)
				p.setTags(newer, "edge")
				r.run() // the rule is still off: two rows
				p.off = false
				res := r.run()
				if res.ServicesRetired != 1 || res.ServicesCreated != 0 {
					t.Fatalf("join: %+v\n%s", res, r.trace())
				}
				keeper := r.holder("a", "O1")
				if keeper != older || r.holder("b", "O1") != older {
					t.Fatalf("the older row must keep the services: %s %s (older %s)", r.holder("a", "O1"), r.holder("b", "O1"), older)
				}
				if r.count(`SELECT count(*) FROM service WHERE id::text=$1 AND retired_at IS NOT NULL AND forwarded_to::text=$2`, newer, keeper) != 1 {
					t.Fatalf("the retired row has no forwarded_to: the veto fired on a name twin")
				}
				if r.count(`SELECT count(*) FROM alarm_mask WHERE service_id::text=$1`, keeper) != 1 {
					t.Error("the mask did not follow the forward")
				}
				if !slices.Contains(p.tags(keeper), "edge") {
					t.Errorf("the tags were not carried: %v", p.tags(keeper))
				}
				if res := r.run(); res.Changed() {
					t.Fatalf("not stable: %+v", res)
				}
			})
		}
	}
}
