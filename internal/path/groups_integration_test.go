//go:build integration

package path

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
)

// grEnv is the integration environment of model groups: the two-gateway service of setupIT, with a TS backup source and
// a redundancy group on the second gateway.
type grEnv struct {
	*itEnv
	mode    string
	vB      string
	srcB    string // the main source of the second gateway (owner of the group)
	bk      string // its backup source
	bkIn    string
	groupID string
}

func setupGroupsIT(t *testing.T, withGroup bool) *grEnv {
	t.Helper()
	e := &grEnv{itEnv: setupIT(t), mode: appsettings.ModelGroups}
	e.store.Model = func(context.Context) string { return e.mode }
	e.srcB = e.id(`SELECT id::text FROM entity WHERE native_id = $1`, "b"+e.tag+"-src")
	e.vB = e.id(`SELECT vdcm_id::text FROM entity WHERE id = $1::uuid`, e.srcB)
	if !withGroup {
		return e
	}
	e.bk = e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'source',$2,'Nova','SRT',$3::jsonb) RETURNING id::text`,
		e.vB, "bk"+e.tag, `{"metricTS":":55012","mode":"caller"}`)
	e.bkIn = e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'input_service',$2,'Nova','','{}') RETURNING id::text`,
		e.vB, "bkin"+e.tag)
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, e.bk, e.bkIn)
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active) VALUES ($1::uuid,$2::uuid,'ts_backup',false)`, e.srcB, e.bk)
	for _, m := range []string{e.bk, e.bkIn} {
		e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'leg')`, e.service, m)
	}
	e.groupID = e.srcB + ":input_ts"
	e.exec(`INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection, policy, observed_at) VALUES ($1,$2::uuid,$3::uuid,'input_ts','select',$4::jsonb,$5)`,
		e.groupID, e.vB, e.srcB, `{"mode":"Floating","activation":"Always"}`, e.clk.Now())
	e.exec(`INSERT INTO redundancy_leg (group_id, pos, entity_id, role, idx, active) VALUES ($1,0,$2::uuid,'main',0,true)`, e.groupID, e.srcB)
	e.exec(`INSERT INTO redundancy_leg (group_id, pos, entity_id, role, idx, parent, active) VALUES ($1,1,$2::uuid,'backup',1,0,false)`, e.groupID, e.bk)
	return e
}

// gauge sets the status flags of an entity (observed now on the fake clock).
func (e *grEnv) gauge(entity string, flags string) {
	e.exec(`INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at) VALUES ($1::uuid,$2::uuid,$3::jsonb,$4,$4)
		ON CONFLICT (entity_id) DO UPDATE SET flags = EXCLUDED.flags, changed_at = EXCLUDED.changed_at, observed_at = EXCLUDED.observed_at`,
		entity, e.vB, flags, e.clk.Now())
}

func (e *grEnv) setActive(main bool) {
	e.exec(`UPDATE redundancy_leg SET active = $2 WHERE group_id = $1 AND pos = 0`, e.groupID, main)
	e.exec(`UPDATE redundancy_leg SET active = $2 WHERE group_id = $1 AND pos = 1`, e.groupID, !main)
	e.exec(`UPDATE redundancy_group SET observed_at = $2 WHERE id = $1`, e.groupID, e.clk.Now())
}

type grResp struct {
	ServiceID   string     `json:"serviceId"`
	Version     int        `json:"version"`
	ComputedAt  time.Time  `json:"computedAt"`
	LiveAt      *time.Time `json:"liveAt"`
	StateFrozen bool       `json:"stateFrozen"`
	Schema      int        `json:"schema"`
	Stages      []Stage    `json:"stages"`
}

func (e *grEnv) path(query string) (grResp, int) {
	e.t.Helper()
	var r grResp
	code := e.get(query, &r)
	return r, code
}

func (r grResp) hopOf(name string) Hop {
	for _, st := range r.Stages {
		for _, h := range st.Hops {
			if strings.HasPrefix(h.VDCM.Name, name) {
				return h
			}
		}
	}
	return Hop{}
}

func (e *grEnv) versions() int {
	return e.count(`SELECT count(*) FROM service_path WHERE service_id::text = $1`, e.service)
}

func (e *grEnv) latestHash() string {
	return e.id(`SELECT content_hash FROM service_path WHERE service_id::text = $1 ORDER BY version DESC LIMIT 1`, e.service)
}

func (e *grEnv) raiseAlarm(entity, name string) {
	e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,$3,'critical','loss',$4::uuid,$5,'open')`, e.vB, name+e.tag, name, entity, e.clk.Now())
}

// The groups model serves the topology of the latest stored version with the state of the moment: the live merge.
func TestGroupsLiveMerge(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)

	r, code := e.path("")
	if code != 200 || r.Version != 1 || r.Schema != SchemaV3 || r.StateFrozen || r.LiveAt == nil || !r.LiveAt.Equal(e.clk.Now()) {
		t.Fatalf("first answer: %d %+v", code, r)
	}
	h := r.hopOf("path-b")
	if len(h.Groups) != 1 || h.Groups[0].ID != e.groupID || len(h.Groups[0].Legs) != 2 {
		t.Fatalf("hop groups: %+v", h.Groups)
	}
	g := h.Groups[0]
	if g.State == nil || g.State.State != redgroup.StateOK || !g.Legs[0].Active || g.Legs[1].Active || g.Legs[1].Role != "backup" ||
		g.Legs[1].Upstream != UpstreamExternal && g.Legs[1].Upstream != UpstreamNone {
		t.Fatalf("group: %+v state %+v", g, g.State)
	}
	if n := e.versions(); n != 1 || !strings.HasPrefix(e.latestHash(), "t2:") {
		t.Fatalf("%d versions, hash %s", n, e.latestHash())
	}

	// Within FreshFor the same live graph is served (nothing is computed again), even though the world changed.
	e.raiseAlarm(e.bk, "TS Loss")
	e.gauge(e.bk, `{"Input_TSLoss":1}`)
	e.clk.Advance(5 * time.Second)
	again, _ := e.path("")
	if again.LiveAt == nil || !again.LiveAt.Equal(*r.LiveAt) || again.hopOf("path-b").Groups[0].State.State != redgroup.StateOK {
		t.Fatalf("the cache must hold for %s: %+v", FreshFor, again.LiveAt)
	}

	// After it the state is fresh: the standby is lost, the node shows its alarm. No new version: only state changed.
	e.clk.Advance(6 * time.Second)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	live, _ := e.path("")
	if live.LiveAt == nil || !live.LiveAt.After(*r.LiveAt) {
		t.Fatalf("liveAt did not move: %+v", live.LiveAt)
	}
	lg := live.hopOf("path-b").Groups[0]
	if lg.State == nil || lg.State.State != redgroup.StateRedundancyLost || lg.State.Health != "WARNING" {
		t.Fatalf("state: %+v", lg.State)
	}
	var bkNode Node
	for _, n := range live.hopOf("path-b").Inputs {
		if strings.Contains(n.Entity.Label, "55012") {
			bkNode = n
		}
	}
	if bkNode.Health != HealthAlarm || bkNode.AlarmCount != 1 {
		t.Errorf("the standby node shows its alarm: %+v", bkNode)
	}
	if live.Version != 1 || e.versions() != 1 {
		t.Fatalf("state is not a version: %d, %d rows", live.Version, e.versions())
	}

	// The active leg moving is topology: a new version.
	e.clk.Advance(11 * time.Second)
	e.setActive(false)
	moved, _ := e.path("")
	if moved.Version != 2 || e.versions() != 2 {
		t.Fatalf("a flip of the active leg writes one version: %d, %d rows", moved.Version, e.versions())
	}
	mg := moved.hopOf("path-b").Groups[0]
	if mg.Legs[0].Active || !mg.Legs[1].Active || mg.State == nil || !mg.State.OnBackup {
		t.Errorf("legs after the flip: %+v state %+v", mg.Legs, mg.State)
	}
	// And the flip back is a third.
	e.clk.Advance(11 * time.Second)
	e.setActive(true)
	if back, _ := e.path(""); back.Version != 3 {
		t.Fatalf("flip back: %d", back.Version)
	}

	// A historic version is frozen: its health is as of the write, it carries no live time and no group state.
	old, code := e.path("?version=1")
	if code != 200 || !old.StateFrozen || old.LiveAt != nil || old.Version != 1 {
		t.Fatalf("version 1: %d %+v", code, old)
	}
	if st := old.hopOf("path-b").Groups[0].State; st != nil {
		t.Errorf("a stored version has no group state: %+v", st)
	}
	for _, n := range old.hopOf("path-b").Inputs {
		if n.AlarmCount != 0 {
			t.Errorf("version 1 was written before the alarm: %+v", n)
		}
	}
	if at, code := e.path("?at=" + e.clk.Now().Add(-time.Hour).Format(time.RFC3339)); code != 404 && !at.StateFrozen {
		t.Errorf("?at= is historic too: %d %+v", code, at)
	}
}

// Splice state is live: it shows on the output node and neither changes the hash nor writes a version.
func TestGroupsSpliceIsLive(t *testing.T) {
	e := setupGroupsIT(t, false)
	if r, _ := e.path(""); r.Version != 1 {
		t.Fatal("version 1")
	}
	osvc := e.id(`SELECT id::text FROM entity WHERE native_id = $1`, "b"+e.tag+"-svc")
	e.exec(`INSERT INTO splice_channel (entity_id, vdcm_id, mode, state, state_since, observed_at) VALUES ($1::uuid,$2::uuid,'AdInsertion','insertion',$3,$3)`,
		osvc, e.vB, e.clk.Now())
	e.clk.Advance(11 * time.Second)
	r, _ := e.path("")
	out := r.hopOf("path-b").Outputs
	if len(out) != 1 || len(out[0].Splice) != 1 || out[0].Splice[0].State != "insertion" || out[0].Splice[0].Mode != "AdInsertion" {
		t.Fatalf("splice on the output: %+v", out)
	}
	if r.Version != 1 || e.versions() != 1 {
		t.Errorf("splice is not topology: %d versions", e.versions())
	}
	raw := e.id(`SELECT graph::text FROM service_path WHERE service_id::text = $1 AND version = 1`, e.service)
	if strings.Contains(raw, "splice") {
		t.Error("splice state must not be stored in a version")
	}
}

// Switching the model does not write versions for a service that did not change, either way; a service that did
// change gets one.
func TestHashMigrationBothWays(t *testing.T) {
	e := setupGroupsIT(t, false)
	e.mode = appsettings.ModelLegacy
	if _, err := e.store.Refresh(e.ctx, []string{e.service}); err != nil {
		t.Fatal(err)
	}
	legacy := e.latestHash()
	if e.versions() != 1 || strings.HasPrefix(legacy, "t2:") || len(legacy) != 64 {
		t.Fatalf("legacy start: %d versions, %q", e.versions(), legacy)
	}

	// Flip to groups: same topology, no new version; the stored hash is rewritten by the new rule.
	e.mode = appsettings.ModelGroups
	res, err := e.store.Refresh(e.ctx, []string{e.service})
	if err != nil || res.Created != 0 || e.versions() != 1 {
		t.Fatalf("flip to groups: %+v %v, %d versions", res, err, e.versions())
	}
	if h := e.latestHash(); !strings.HasPrefix(h, "t2:") {
		t.Fatalf("the hash was not migrated: %q", h)
	}
	for i := 0; i < 3; i++ {
		e.clk.Advance(time.Minute)
		if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 0 {
			t.Fatalf("steady state wrote a version: %+v", res)
		}
	}

	// State changes in the groups model are no versions (the stored graph keeps its old health, as designed).
	e.raiseAlarm(e.srcB, "TS Loss")
	if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 0 || e.versions() != 1 {
		t.Fatalf("an alarm in model groups: %+v", res)
	}

	// Flip back: the stored graph (health OK) hashed by the legacy rule differs from the graph now (an alarm): one version.
	e.mode = appsettings.ModelLegacy
	if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 1 || e.versions() != 2 {
		t.Fatalf("flip back with a changed state must write the version: %+v, %d rows", res, e.versions())
	}
	if h := e.latestHash(); strings.HasPrefix(h, "t2:") {
		t.Fatalf("legacy hash expected: %q", h)
	}
	// Flip to groups and back with nothing changed: no version either way.
	e.mode = appsettings.ModelGroups
	if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 0 || e.versions() != 2 {
		t.Fatalf("second flip to groups: %+v", res)
	}
	e.mode = appsettings.ModelLegacy
	if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 0 || e.versions() != 2 || strings.HasPrefix(e.latestHash(), "t2:") {
		t.Fatalf("second flip back: %+v, %d rows, %q", res, e.versions(), e.latestHash())
	}
}

// A service whose topology changes with the model (it has a group) gets exactly one version at the flip.
func TestHashMigrationWritesAVersionWhenTheTopologyDiffers(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.mode = appsettings.ModelLegacy
	if _, err := e.store.Refresh(e.ctx, []string{e.service}); err != nil {
		t.Fatal(err)
	}
	e.mode = appsettings.ModelGroups
	res, err := e.store.Refresh(e.ctx, []string{e.service})
	if err != nil || res.Created != 1 || e.versions() != 2 {
		t.Fatalf("the groups graph is another topology: %+v %v, %d versions", res, err, e.versions())
	}
	if res, _ := e.store.Refresh(e.ctx, []string{e.service}); res.Created != 0 {
		t.Fatalf("and then it is stable: %+v", res)
	}
	// Nothing is ever deleted: version 1 is still there, as the legacy graph.
	if n := e.count(`SELECT count(*) FROM service_path WHERE service_id::text = $1 AND version = 1 AND NOT (graph ? 'schema')`, e.service); n != 1 {
		t.Errorf("version 1 must stay as it was: %d", n)
	}
}

// Shadow: the legacy graph is stored and served; the groups graph is computed in memory, at most once per service per ten
// minutes, and the difference is recorded.
func TestShadowRecordsThePathDifference(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.mode = appsettings.ModelShadow
	r, _ := e.path("")
	if r.Version != 1 || r.Schema != 0 || r.LiveAt != nil || r.StateFrozen {
		t.Fatalf("shadow serves the legacy path: %+v", r)
	}
	if h := e.latestHash(); strings.HasPrefix(h, "t2:") {
		t.Fatalf("shadow stores the legacy hash: %q", h)
	}
	count := func() int {
		return e.count(`SELECT count(*) FROM redundancy_shadow WHERE scope = 'path' AND service_id::text = $1`, e.service)
	}
	if count() != 1 {
		t.Fatalf("one record, got %d", count())
	}
	var change, raw string
	if err := e.pool.QueryRow(e.ctx, `SELECT change, detail::text FROM redundancy_shadow WHERE scope = 'path' AND service_id::text = $1`, e.service).Scan(&change, &raw); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		HashBefore string   `json:"hashBefore"`
		HashAfter  string   `json:"hashAfter"`
		Groups     int      `json:"groups"`
		Diff       []string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(raw), &detail); err != nil {
		t.Fatal(err)
	}
	if change != "topology" || detail.Groups != 1 || !strings.HasPrefix(detail.HashBefore, "t2:") || detail.HashBefore == detail.HashAfter {
		t.Fatalf("record: %s %+v", change, detail)
	}
	joined := strings.Join(detail.Diff, "\n")
	if !strings.Contains(joined, "+ ") || !strings.Contains(joined, "group "+e.groupID) {
		t.Errorf("the diff names the group:\n%s", joined)
	}
	// Within ten minutes nothing is computed or written; after them, an unchanged result writes nothing either.
	e.clk.Advance(ShadowEvery - time.Second)
	if _, err := e.store.Refresh(e.ctx, []string{e.service}); err != nil || count() != 1 {
		t.Fatalf("inside the interval: %d records", count())
	}
	e.clk.Advance(2 * time.Second)
	if _, err := e.store.Refresh(e.ctx, []string{e.service}); err != nil || count() != 1 {
		t.Fatalf("an unchanged result writes no record: %d", count())
	}
	// A change of the groups graph (the active leg moves) is a new record.
	e.clk.Advance(ShadowEvery + time.Second)
	e.setActive(false)
	if _, err := e.store.Refresh(e.ctx, []string{e.service}); err != nil || count() != 2 {
		t.Fatalf("a changed groups graph: %d records", count())
	}
	// A service with no groups is "same".
	e2 := setupGroupsIT(t, false)
	e2.mode = appsettings.ModelShadow
	e2.path("")
	if err := e2.pool.QueryRow(e2.ctx, `SELECT change FROM redundancy_shadow WHERE scope = 'path' AND service_id::text = $1`, e2.service).Scan(&change); err != nil || change != "same" {
		t.Fatalf("no groups: %q %v", change, err)
	}
}

// Fail safe: a failure of the groups builder serves the legacy graph of that service, deletes nothing, and recovers.
func TestGroupsBuilderErrorServesTheLegacyGraph(t *testing.T) {
	e := setupGroupsIT(t, true)
	if r, _ := e.path(""); r.Version != 1 || r.Schema != SchemaV3 {
		t.Fatalf("groups graph: %+v", r)
	}
	e.store.groupsBuild = func(Input) (Graph, error) { return Graph{}, errors.New("boom") }
	e.clk.Advance(11 * time.Second)
	r, code := e.path("")
	if code != 200 || r.Schema != 0 || len(r.hopOf("path-b").Groups) != 0 || r.LiveAt == nil {
		t.Fatalf("legacy fallback: %d %+v", code, r)
	}
	if r.Version != 2 || e.versions() != 2 || strings.HasPrefix(e.latestHash(), "t2:") {
		t.Fatalf("the fallback is a version of its own: %d, %d rows, %q", r.Version, e.versions(), e.latestHash())
	}
	if n := e.count(`SELECT count(*) FROM service_path WHERE service_id::text = $1 AND version = 1`, e.service); n != 1 {
		t.Fatal("a stored version was deleted")
	}
	e.store.groupsBuild = nil
	e.clk.Advance(11 * time.Second)
	if back, _ := e.path(""); back.Version != 3 || back.Schema != SchemaV3 {
		t.Fatalf("recovered: %+v", back)
	}
}

// ?incident= lays the snapshot the incident engine stored over the historic version.
func TestPathIncidentOverlay(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	live, _ := e.path("")
	if live.Version != 1 {
		t.Fatal("version 1")
	}
	inc := e.id(`INSERT INTO incident (title, severity, state, opened_at) VALUES ('t','major','open',$1) RETURNING id::text`, e.clk.Now())
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM incident WHERE id::text = $1`, inc) })

	// The snapshot says: the standby input was lost, the group was redundancy_lost.
	st, err := e.store.Get(e.ctx, e.service, Selector{})
	if err != nil {
		t.Fatal(err)
	}
	snap := SnapshotState(st.Graph)
	snap.Version = 1
	snap.Nodes[e.bk] = NodeState{Health: HealthAlarm, AlarmCount: 1, RootCause: true}
	snap.Groups[e.groupID] = redgroup.GroupState{GroupID: e.groupID, State: redgroup.StateRedundancyLost, Health: "WARNING", Legs: []redgroup.LegState{}}
	raw, _ := json.Marshal(snap)
	e.exec(`INSERT INTO incident_path_state (incident_id, service_id, kind, path_version, state) VALUES ($1::uuid,$2::uuid,'open',1,$3::jsonb)`, inc, e.service, raw)

	// With the version and without it (the snapshot's version).
	for _, q := range []string{"?version=1&incident=" + inc, "?incident=" + inc} {
		r, code := e.path(q)
		if code != 200 || !r.StateFrozen || r.Version != 1 || r.LiveAt != nil {
			t.Fatalf("%s: %d %+v", q, code, r)
		}
		g := r.hopOf("path-b").Groups[0]
		if g.State == nil || g.State.State != redgroup.StateRedundancyLost {
			t.Errorf("%s: group state %+v", q, g.State)
		}
		found := false
		for _, n := range r.hopOf("path-b").Inputs {
			if strings.Contains(n.Entity.Label, "55012") && n.Health == HealthAlarm && n.RootCause {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: the snapshot's node state is not on the path", q)
		}
	}
	// Without the overlay the stored version shows no group state and the old health.
	plain, _ := e.path("?version=1")
	if plain.hopOf("path-b").Groups[0].State != nil {
		t.Error("the plain version has no group state")
	}
	// An incident with no snapshot for this service gets the plain frozen version; a bad id or kind is a 400.
	other := e.id(`INSERT INTO incident (title, severity, state, opened_at) VALUES ('t2','major','open',$1) RETURNING id::text`, e.clk.Now())
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM incident WHERE id::text = $1`, other) })
	r, code := e.path("?version=1&incident=" + other)
	if code != 200 || !r.StateFrozen || r.hopOf("path-b").Groups[0].State != nil {
		t.Errorf("no snapshot: %d %+v", code, r.StateFrozen)
	}
	if _, code := e.path("?incident=not-a-uuid"); code != 400 {
		t.Errorf("bad incident: %d", code)
	}
	if _, code := e.path("?incident=" + inc + "&kind=later"); code != 400 {
		t.Errorf("bad kind: %d", code)
	}
	if _, code := e.path("?version=1&incident=" + inc + "&kind=resolved"); code != 200 {
		t.Errorf("a missing resolved snapshot is the plain version: %d", code)
	}
}

// With the model not groups the path is served exactly as before: no liveAt, no stateFrozen, the incident parameter is
// ignored.
func TestLegacyModelServesTheOldShape(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.mode = appsettings.ModelLegacy
	var raw map[string]json.RawMessage
	if code := e.get("", &raw); code != 200 {
		t.Fatal(code)
	}
	for _, k := range []string{"liveAt", "stateFrozen", "schema"} {
		if _, ok := raw[k]; ok {
			t.Errorf("%s in a legacy answer", k)
		}
	}
	if code := e.get("?version=1&incident=whatever", &raw); code != 200 {
		t.Fatalf("incident ignored: %d", code)
	}
	if _, ok := raw["stateFrozen"]; ok {
		t.Error("stateFrozen in a legacy answer")
	}
	// Nor does a store with no Model func change.
	e.store.Model = nil
	if code := e.get("", &raw); code != 200 {
		t.Fatal(code)
	}
	if _, ok := raw["liveAt"]; ok {
		t.Error("liveAt without a model")
	}
}

// The facts loader can be replaced (the wiring sets the redundancy engine's); a loader that fails leaves the group state
// out and still serves the path.
func TestGroupsFactsHook(t *testing.T) {
	e := setupGroupsIT(t, true)
	called := 0
	e.store.Facts = func(ctx context.Context, q Queryer, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupFacts, error) {
		called++
		out := map[string]redgroup.GroupFacts{}
		for _, g := range groups {
			t := false
			out[g.ID] = redgroup.GroupFacts{Now: now, Group: g, Legs: []redgroup.LegFacts{
				{Reachable: true, Loss: &t, FlagsAt: now}, {Reachable: true, Loss: &t, FlagsAt: now}}}
		}
		return out, nil
	}
	r, _ := e.path("")
	if st := r.hopOf("path-b").Groups[0].State; called != 1 || st == nil || st.State != redgroup.StateOK {
		t.Fatalf("hook: called %d, state %+v", called, st)
	}
	e.store.Facts = func(context.Context, Queryer, []redgroup.Group, time.Time) (map[string]redgroup.GroupFacts, error) {
		return nil, errors.New("facts are down")
	}
	e.clk.Advance(11 * time.Second)
	r, code := e.path("")
	if code != 200 || r.hopOf("path-b").Groups[0].State != nil || len(r.hopOf("path-b").Groups[0].Legs) != 2 {
		t.Fatalf("a failing loader leaves the state out: %d %+v", code, r.hopOf("path-b").Groups[0])
	}
}

// The merged-service picture works in model groups: groups are drawn once, the live state is on them.
func TestGroupsSharedPath(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	sh, err := e.store.Shared(e.ctx, e.service)
	if err != nil {
		t.Fatal(err)
	}
	if sh.Schema != SchemaV3 || len(sh.Services) != 1 {
		t.Fatalf("shared: schema %d, %d services", sh.Schema, len(sh.Services))
	}
	found := false
	for _, st := range sh.Stages {
		for _, h := range st.Hops {
			for _, g := range h.Groups {
				found = true
				if g.State == nil {
					t.Error("the live state is lost in the picture")
				}
			}
		}
	}
	if !found {
		t.Error("no group in the shared picture")
	}
}

// The protection view of the service list: protected on its main, on a backup after the switch (Floating: still protected),
// degraded when the standby is lost, and back on main after the return. The service keeps being one service; nothing here
// touches its health, only the view.
func TestProtectionsOfTheLivePath(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	ctx := context.Background()
	view := func() *ProtectionView {
		t.Helper()
		m, err := e.store.Protections(ctx, []string{e.service})
		if err != nil {
			t.Fatal(err)
		}
		return m[e.service]
	}
	v := view()
	if v == nil || v.Status != ProtectionProtected || v.OnAir != OnAirMain || v.Backups < 1 {
		t.Fatalf("main on air: %+v", v)
	}
	var dev *ProtectionDevice
	for i := range v.Devices {
		if v.Devices[i].Input != "" {
			dev = &v.Devices[i]
		}
	}
	if dev == nil || dev.Input != OnAirMain || len(dev.Legs) != 2 {
		t.Fatalf("the device that holds the group says its input: %+v", v.Devices)
	}

	// The device switches to the backup input.
	e.clk.Advance(11 * time.Second)
	e.setActive(false)
	if v = view(); v == nil || v.OnAir != OnAirBackup || v.Status != ProtectionProtected || len(v.By) != 1 {
		t.Fatalf("on the backup: %+v", v)
	}

	// The main leg goes quiet while the backup carries: no healthy standby is left.
	e.clk.Advance(11 * time.Second)
	e.gauge(e.srcB, `{"Input_TSLoss":1}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	if v = view(); v == nil || v.OnAir != OnAirBackup || v.Status != ProtectionDegraded {
		t.Fatalf("redundancy lost on the backup: %+v", v)
	}

	// Back on the main, everything fine.
	e.clk.Advance(11 * time.Second)
	e.gauge(e.srcB, `{"Input_TSLoss":0}`)
	e.setActive(true)
	if v = view(); v == nil || v.OnAir != OnAirMain || v.Status != ProtectionProtected {
		t.Fatalf("back on the main: %+v", v)
	}

	// Any other model serves no view: the legacy rows keep what they show.
	e.mode = appsettings.ModelLegacy
	if m, _ := e.store.Protections(ctx, []string{e.service}); len(m) != 0 {
		t.Fatalf("legacy model: %+v", m)
	}
}

// The stale-processing shape of WXYZ NET50 (an internal note that is not part of this repository): the device replaced a
// transcode twice and the monitor, which cannot read that device's processing list, still holds the old processing services
// with their processes and routes edges. Three processing services route into the one output service, all with
// alternateSourceId 0; the output service's upstreamId names the third. The device has no stored group, so the groups come from
// the edges (redgroup.FromEdges). They must not invent an out_alternate group ("ALTERNATE ON AIR") from the stale edges. The
// extra lanes stay: removing the stale rows is the discovery's job.
func TestGroupsStaleRoutesMakeNoGroup(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream bool // the output service carries upstreamId (rule 1); without it rule 2 refuses the equal ids
	}{{"with upstreamId", true}, {"without upstreamId", false}} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupGroupsIT(t, false)
			in := e.id(`SELECT id::text FROM entity WHERE native_id = $1`, "b"+e.tag+"-in")
			svc := e.id(`SELECT id::text FROM entity WHERE native_id = $1`, "b"+e.tag+"-svc")
			e.exec(`DELETE FROM entity_edge WHERE from_entity = $1::uuid AND to_entity = $2::uuid AND kind = 'routes'`, in, svc)
			var procs, natives []string
			for i := 1; i <= 3; i++ {
				native := "wxyz" + e.tag + "-p" + itoa(i)
				p := e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'processing_service',$2,'WXYZ NET50','',$3::jsonb) RETURNING id::text`,
					e.vB, native, `{"family":"linear_transcode","detailUnavailable":true,"processingType":"Transcoding"}`)
				e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'processes',true,$3::jsonb)`,
					in, p, `{"role":"main","alternateSourceId":0}`)
				e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'routes',true,$3::jsonb)`,
					p, svc, `{"via":"processed","role":"main","alternateSourceId":0,"alternateSourceName":"Alt 0"}`)
				e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, e.service, p)
				procs, natives = append(procs, p), append(natives, native)
			}
			if tc.upstream {
				e.exec(`UPDATE entity SET attrs = attrs || $2::jsonb WHERE id = $1::uuid`, svc,
					`{"upstreamKind":"processed","upstreamEntityKind":"processing_service","upstreamId":"`+natives[2]+`"}`)
			}

			res, err := e.store.Refresh(e.ctx, []string{e.service})
			if err != nil || res.Created != 1 || e.versions() != 1 {
				t.Fatalf("refresh: %+v %v, %d versions", res, err, e.versions())
			}
			var raw string
			if err := e.pool.QueryRow(e.ctx, `SELECT graph::text FROM service_path WHERE service_id::text = $1 ORDER BY version DESC LIMIT 1`, e.service).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var graph grResp
			if err := json.Unmarshal([]byte(raw), &graph); err != nil {
				t.Fatal(err)
			}
			if h := e.latestHash(); !strings.HasPrefix(h, "t2:") {
				t.Fatalf("not the groups model: hash %q", h)
			}
			h := graph.hopOf("path-b")
			if len(h.Groups) != 0 {
				t.Errorf("stale routes edges made groups on the hop: %+v", h.Groups)
			}
			if n := e.count(`SELECT count(*) FROM redundancy_group WHERE vdcm_id::text = $1`, e.vB); n != 0 {
				t.Errorf("%d stored groups", n)
			}
			if len(h.Lanes) != len(procs) {
				t.Errorf("the stale rows still show as lanes until discovery removes them: %d lanes, want %d", len(h.Lanes), len(procs))
			}
			// Served, with the live state merged in: still no group.
			if r, code := e.path(""); code != 200 || len(r.hopOf("path-b").Groups) != 0 {
				t.Errorf("served path: %d %+v", code, r.hopOf("path-b").Groups)
			}
		})
	}
}
