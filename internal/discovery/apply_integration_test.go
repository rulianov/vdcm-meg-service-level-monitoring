//go:build integration

package discovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	app  *Applier
	clk  *clock.Fake
	id   string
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
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	host := "10.251." + fmt.Sprint(b[0]) + "." + fmt.Sprint(b[1])
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clock.NewFake(time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC))}
	r.app = &Applier{Pool: pool, Clock: r.clk}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
		"disc-"+hex.EncodeToString(b), host).Scan(&r.id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, r.id)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id)
	})
	return r
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *rig) apply(inv vdcm.Inventory, dev *vdcm.DeviceInfo) Result {
	r.t.Helper()
	r.clk.Advance(5 * time.Minute)
	res, err := r.app.Apply(r.ctx, r.id, inv, dev)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) xmins() string {
	var s string
	_ = r.pool.QueryRow(r.ctx, `SELECT coalesce(string_agg(xmin::text, ',' ORDER BY id), '') FROM entity WHERE vdcm_id::text=$1`, r.id).Scan(&s)
	return s
}

func inv1() vdcm.Inventory {
	s := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "src-1", SwRef: "1-65532-6--", Name: "src", Protocol: "UDP",
		Attrs: map[string]any{"metricTS": "233.1.1.1:50000", "interface": "Data1"},
		Keys:  []vdcm.Key{{Type: vdcm.KeyUDP, Value: "udp:233.1.1.1:50000", Direction: vdcm.DirIn, Attrs: map[string]string{"sender": "10.0.0.1"}}}}
	i := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "in-1", SwRef: "1-65532-6-1-", Name: "Program 1"}
	o := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "out-1", SwRef: "1-0-1--", Protocol: "SRT",
		Keys: []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:10.0.0.9:34003", Direction: vdcm.DirOut}}}
	return vdcm.Inventory{
		Entities: []vdcm.Entity{s, i, o},
		Edges: []vdcm.Edge{
			{From: s.Ref(), To: i.Ref(), Kind: vdcm.EdgeContains},
			{From: i.Ref(), To: o.Ref(), Kind: vdcm.EdgeRoutes},
		},
	}
}

func TestFirstDiscoveryThenNothingToWrite(t *testing.T) {
	r := newRig(t)
	res := r.apply(inv1(), nil)
	if res.Added != 3 || res.EdgesAdded != 2 || !res.Changed() {
		t.Fatalf("%+v", res)
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1`, r.id); n != 3 {
		t.Fatalf("entities = %d", n)
	}
	if n := r.count(`SELECT count(*) FROM correlation_key k JOIN entity e ON e.id=k.entity_id WHERE e.vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("keys = %d", n)
	}
	var sender string
	_ = r.pool.QueryRow(r.ctx, `SELECT k.attrs->>'sender' FROM correlation_key k JOIN entity e ON e.id=k.entity_id WHERE e.vdcm_id::text=$1 AND k.key_type='udp'`, r.id).Scan(&sender)
	if sender != "10.0.0.1" {
		t.Fatalf("key attrs not stored: %q", sender)
	}
	if n := r.count(`SELECT count(*) FROM entity_edge e JOIN entity f ON f.id=e.from_entity WHERE f.vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("edges = %d", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind='discovery'`, r.id); n != 1 {
		t.Fatalf("a first discovery writes one summary event, got %d", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind='config_change'`, r.id); n != 0 {
		t.Fatalf("no per-entity events on the first discovery, got %d", n)
	}

	before := r.xmins()
	events := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1`, r.id)
	res = r.apply(inv1(), nil)
	if res.Changed() || res.Unchanged != 3 || res.Events != 0 {
		t.Fatalf("an unchanged inventory must report no change: %+v", res)
	}
	if after := r.xmins(); after != before {
		t.Fatalf("an unchanged inventory rewrote entity rows:\n%s\n%s", before, after)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1`, r.id); n != events {
		t.Fatal("an unchanged inventory must write no events")
	}
	var last time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT last_discovery_at FROM vdcm WHERE id::text=$1`, r.id).Scan(&last)
	if !last.Equal(r.clk.Now()) {
		t.Fatalf("last_discovery_at must move even when nothing changed: %v", last)
	}
}

func TestChangeAddAndRemove(t *testing.T) {
	r := newRig(t)
	r.apply(inv1(), nil)

	// A change: the output moves to another SRT port; and a new entity appears.
	inv := inv1()
	inv.Entities[2].Keys = []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:10.0.0.9:34004", Direction: vdcm.DirOut}}
	inv.Entities[2].Attrs = map[string]any{"port": 34004}
	extra := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "out-2", SwRef: "1-0-2--"}
	inv.Entities = append(inv.Entities, extra)
	inv.Edges = append(inv.Edges, vdcm.Edge{From: inv.Entities[1].Ref(), To: extra.Ref(), Kind: vdcm.EdgeRoutes})
	res := r.apply(inv, nil)
	if res.Updated != 1 || res.Added != 1 || res.EdgesAdded != 1 {
		t.Fatalf("%+v", res)
	}
	var key string
	_ = r.pool.QueryRow(r.ctx, `SELECT k.key_value FROM correlation_key k JOIN entity e ON e.id=k.entity_id WHERE e.vdcm_id::text=$1 AND k.key_type='srt'`, r.id).Scan(&key)
	if key != "srt:10.0.0.9:34004" {
		t.Fatalf("keys must be replaced with the entity: %q", key)
	}
	var diff string
	_ = r.pool.QueryRow(r.ctx, `SELECT payload->'changes'->0->>'field' FROM event WHERE vdcm_id::text=$1 AND kind='config_change' AND payload->>'change'='modified'`, r.id).Scan(&diff)
	if diff == "" {
		t.Fatal("a modification must record which field changed")
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind='config_change' AND payload->>'change'='added'`, r.id); n != 1 {
		t.Fatalf("added events = %d", n)
	}

	// out-2 disappears: marked missing first, removed after the second discovery. Its edge is kept through the grace
	// cycle (the entity is still live, so it is not an isolated node) and goes with the entity on the second absence.
	edgesOf := `SELECT count(*) FROM entity_edge e JOIN entity f ON f.id=e.from_entity WHERE f.vdcm_id::text=$1`
	if n := r.count(edgesOf, r.id); n != 3 {
		t.Fatalf("edges before the absence: %d", n)
	}
	events := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1`, r.id)
	gone := inv1()
	gone.Entities[2].Keys, gone.Entities[2].Attrs = inv.Entities[2].Keys, inv.Entities[2].Attrs
	res = r.apply(gone, nil)
	if res.MarkedMissing != 1 || res.Removed != 0 || res.EdgesRemoved != 0 {
		t.Fatalf("first absence: %+v", res)
	}
	if res.Changed() || res.Events != 0 {
		t.Fatalf("a grace cycle with nothing but a marked-missing entity changes no topology and writes no event: %+v", res)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1`, r.id); n != events {
		t.Fatalf("the grace cycle wrote %d events", n-events)
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND removed_at IS NULL`, r.id); n != 4 {
		t.Fatalf("nothing is removed after one absence: %d", n)
	}
	if n := r.count(edgesOf, r.id); n != 3 {
		t.Fatalf("the marked-missing entity keeps its edge after one absence: %d edges", n)
	}
	res = r.apply(gone, nil)
	if res.Removed != 1 || res.EdgesRemoved != 1 || !res.Changed() {
		t.Fatalf("second absence: %+v", res)
	}
	if n := r.count(edgesOf, r.id); n != 2 {
		t.Fatalf("the edge goes with the removed entity: %d edges", n)
	}
	var edgesEvent int
	_ = r.pool.QueryRow(r.ctx, `SELECT (payload->>'edgesRemoved')::int FROM event WHERE vdcm_id::text=$1 AND kind='discovery' ORDER BY at DESC, id DESC LIMIT 1`, r.id).Scan(&edgesEvent)
	if edgesEvent != 1 {
		t.Fatalf("the discovery event of the removal reports the edge: %d", edgesEvent)
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND removed_at IS NOT NULL`, r.id); n != 1 {
		t.Fatalf("soft-deleted rows = %d: history must be kept", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND payload->>'change'='removed'`, r.id); n != 1 {
		t.Fatal("the removal must be an event")
	}

	// It comes back: revived under the same id.
	var oldID string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND native_id='out-2'`, r.id).Scan(&oldID)
	res = r.apply(inv, nil)
	if res.Revived != 1 || res.Added != 0 || res.EdgesAdded != 1 {
		t.Fatalf("%+v", res)
	}
	var newID string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND native_id='out-2' AND removed_at IS NULL`, r.id).Scan(&newID)
	if newID != oldID {
		t.Fatal("a returning entity keeps its id, so history and service membership survive")
	}
}

func edgeOf(from, to vdcm.Entity, kind vdcm.EdgeKind) vdcm.Edge {
	return vdcm.Edge{From: from.Ref(), To: to.Ref(), Kind: kind}
}

// edges counts the stored edges of the rig's device.
func (r *rig) edges() int {
	r.t.Helper()
	return r.count(`SELECT count(*) FROM entity_edge e JOIN entity f ON f.id=e.from_entity WHERE f.vdcm_id::text=$1`, r.id)
}

// Two entities are removed in the same discovery and share an edge, each has one more edge to a survivor. The removal
// reports the rows it deleted: the shared edge counts once (two rows go: input to output, output TS to output).
func TestRemovedEntitiesSharingAnEdgeCountItOnce(t *testing.T) {
	r := newRig(t)
	in := ent(vdcm.KindInputService, "I", "I")
	o := ent(vdcm.KindOutputService, "O", "O")
	ts := ent(vdcm.KindOutputTS, "T", "T")
	keep := ent(vdcm.KindOutputService, "K", "K")
	full := vdcm.Inventory{Entities: []vdcm.Entity{in, o, ts, keep}, Edges: []vdcm.Edge{
		edgeOf(in, o, vdcm.EdgeRoutes), edgeOf(ts, o, vdcm.EdgeContains), edgeOf(in, keep, vdcm.EdgeRoutes)}}
	gone := vdcm.Inventory{Entities: []vdcm.Entity{in, keep}, Edges: []vdcm.Edge{edgeOf(in, keep, vdcm.EdgeRoutes)}}
	r.apply(full, nil)
	if res := r.apply(gone, nil); res.MarkedMissing != 2 || res.EdgesRemoved != 0 || res.Changed() || r.edges() != 3 {
		t.Fatalf("grace cycle: %+v, %d edges", res, r.edges())
	}
	res := r.apply(gone, nil)
	if res.Removed != 2 || res.EdgesRemoved != 2 {
		t.Fatalf("removal: %+v", res)
	}
	if n := r.edges(); n != 1 {
		t.Fatalf("edges left: %d", n)
	}
}

// An entity marked missing keeps its edges while its kind cannot be listed (the list failed, so absence proves nothing:
// the counter does not move); the next successful absence removes it with them. No ghost stays for good, and none loses its
// edges on the way.
func TestFailedKindBetweenGraceAndRemovalLeavesNoGhost(t *testing.T) {
	r := newRig(t)
	in := ent(vdcm.KindInputService, "I", "I")
	o := ent(vdcm.KindOutputService, "O", "O")
	full := vdcm.Inventory{Entities: []vdcm.Entity{in, o}, Edges: []vdcm.Edge{edgeOf(in, o, vdcm.EdgeRoutes)}}
	gone := vdcm.Inventory{Entities: []vdcm.Entity{in}}
	r.apply(full, nil)
	if res := r.apply(gone, nil); res.MarkedMissing != 1 || res.EdgesRemoved != 0 {
		t.Fatalf("grace cycle: %+v", res)
	}
	failed := vdcm.Inventory{Entities: []vdcm.Entity{in}, FailedKinds: []vdcm.Kind{vdcm.KindOutputService}}
	for i := 0; i < 3; i++ {
		if res := r.apply(failed, nil); res.Removed != 0 || res.MarkedMissing != 0 || res.EdgesRemoved != 0 {
			t.Fatalf("list failed, round %d: %+v", i, res)
		}
	}
	if n := r.edges(); n != 1 {
		t.Fatalf("the edge is kept while the kind cannot be listed: %d", n)
	}
	res := r.apply(gone, nil)
	if res.Removed != 1 || res.EdgesRemoved != 1 {
		t.Fatalf("the first successful absence removes the entity with its edge: %+v", res)
	}
	if n := r.edges(); n != 0 {
		t.Fatalf("edges left: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND removed_at IS NULL`, r.id); n != 1 {
		t.Fatalf("live entities: %d", n)
	}
}

// The lab case of 2026-11-17 (WXYZ NET50 on xCoder-03): the processing list fails with 500 on every cycle, the owner replaces the
// transcode (new GUID), BulkAlternates names only the new one. The old one is marked missing with its two edges kept, and
// removed with them one cycle later; the new one and its edges are never touched.
func TestCensusAgesOutAReplacedProcessingServiceWhileItsListFails(t *testing.T) {
	r := newRig(t)
	is, os, ots := ent(vdcm.KindInputService, "is", "WXYZ NET50"), ent(vdcm.KindOutputService, "os", "WXYZ NET50 SRT"), ent(vdcm.KindOutputTS, "ots", "SRT")
	p1, p2 := procEnt("p1", "linear_transcode"), procEnt("p2", "linear_transcode")
	chain := func(p vdcm.Entity) []vdcm.Edge {
		return []vdcm.Edge{edgeOf(is, p, vdcm.EdgeProcesses), edgeOf(p, os, vdcm.EdgeRoutes)}
	}
	s1 := vdcm.Inventory{Entities: []vdcm.Entity{is, p1, os, ots}, Edges: append(chain(p1), edgeOf(ots, os, vdcm.EdgeContains)),
		FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}, ProcessingCensus: map[string]bool{"p1": true}}
	// S2: the device replaced p1 by p2; the snapshot reports only the new chain, the old GUID keeps its edges in the database.
	s2 := vdcm.Inventory{Entities: []vdcm.Entity{is, p2, os, ots}, Edges: append(chain(p2), edgeOf(ots, os, vdcm.EdgeContains)),
		FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}, ProcessingCensus: map[string]bool{"p2": true}}
	live := func(id string) int {
		return r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND native_id=$2 AND removed_at IS NULL`, r.id, id)
	}
	edgesOf := func(id string) int {
		return r.count(`SELECT count(*) FROM entity_edge e JOIN entity f ON f.id=e.from_entity JOIN entity t ON t.id=e.to_entity
			WHERE f.vdcm_id::text=$1 AND (f.native_id=$2 OR t.native_id=$2)`, r.id, id)
	}
	r.apply(s1, nil)
	if live("p1") != 1 || edgesOf("p1") != 2 {
		t.Fatalf("setup: p1 live %d, %d edges", live("p1"), edgesOf("p1"))
	}
	missing := func(id string) int {
		return r.count(`SELECT missing_cycles FROM entity WHERE vdcm_id::text=$1 AND native_id=$2`, r.id, id)
	}

	res := r.apply(s2, nil)
	if res.Added != 1 || res.MarkedMissing != 1 || res.Removed != 0 || res.EdgesRemoved != 0 || live("p1") != 1 || missing("p1") != 1 || edgesOf("p1") != 2 {
		t.Fatalf("S2: p1 is marked missing with its two edges kept: %+v (p1 missing %d, %d edges)", res, missing("p1"), edgesOf("p1"))
	}
	if missing("p2") != 0 || edgesOf("p2") != 2 {
		t.Fatalf("S2: the new transcode and its edges are there: missing %d, %d edges", missing("p2"), edgesOf("p2"))
	}

	res = r.apply(s2, nil)
	if res.Removed != 1 || res.EdgesRemoved != 2 || res.MarkedMissing != 0 || res.Added != 0 {
		t.Fatalf("S3: p1 is removed with its two edges: %+v", res)
	}
	if live("p1") != 0 || edgesOf("p1") != 0 {
		t.Fatalf("S3: p1 live %d, edges %d", live("p1"), edgesOf("p1"))
	}
	if live("p2") != 1 || missing("p2") != 0 || edgesOf("p2") != 2 || live("is") != 1 || live("os") != 1 || live("ots") != 1 || r.edges() != 3 {
		t.Fatalf("S3: p2 and the rest are intact: p2 %d/%d edges, %d edges in all", live("p2"), edgesOf("p2"), r.edges())
	}
	if res := r.apply(s2, nil); res.Changed() {
		t.Fatalf("a settled device writes nothing: %+v", res)
	}
}

// Without a census the same failure leaves a stale processing service for ever (the rule that the census only relaxes).
func TestNoCensusKeepsAStaleProcessingServiceWhileItsListFails(t *testing.T) {
	r := newRig(t)
	is, p1, p2 := ent(vdcm.KindInputService, "is", "WXYZ NET50"), procEnt("p1", "linear_transcode"), procEnt("p2", "linear_transcode")
	r.apply(vdcm.Inventory{Entities: []vdcm.Entity{is, p1, p2}, Edges: []vdcm.Edge{edgeOf(is, p1, vdcm.EdgeProcesses), edgeOf(is, p2, vdcm.EdgeProcesses)}}, nil)
	failed := vdcm.Inventory{Entities: []vdcm.Entity{is, p2}, Edges: []vdcm.Edge{edgeOf(is, p2, vdcm.EdgeProcesses)},
		FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}}
	for i := 0; i < 4; i++ {
		if res := r.apply(failed, nil); res.Removed != 0 || res.MarkedMissing != 0 || res.EdgesRemoved != 0 {
			t.Fatalf("round %d: %+v", i, res)
		}
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND removed_at IS NULL`, r.id); n != 3 {
		t.Fatalf("live entities: %d", n)
	}
}

func TestFailedKindIsNeverRemoved(t *testing.T) {
	r := newRig(t)
	r.apply(inv1(), nil)
	partial := vdcm.Inventory{
		Entities:    inv1().Entities[:2], // the output TS list failed
		Edges:       inv1().Edges[:1],
		FailedKinds: []vdcm.Kind{vdcm.KindOutputTS},
		Warnings:    []string{"GET /api/v2/OutputTSs: 500"},
	}
	for i := 0; i < 4; i++ {
		res := r.apply(partial, nil)
		if res.Removed != 0 || res.MarkedMissing != 0 || res.EdgesRemoved != 0 || !res.Partial {
			t.Fatalf("round %d: %+v", i, res)
		}
	}
	if n := r.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1 AND removed_at IS NULL AND missing_cycles=0`, r.id); n != 3 {
		t.Fatalf("entities of a failed kind must be untouched: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM entity_edge e JOIN entity f ON f.id=e.from_entity WHERE f.vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("edges to a failed kind must be kept: %d", n)
	}
}

func TestDeviceInfoAndInterfaces(t *testing.T) {
	r := newRig(t)
	dev := &vdcm.DeviceInfo{Name: "CX vDCM-xCoder-03", NodeUUID: "uuid-" + r.id, NodeType: "Transcoder", Version: "V26.01.02",
		Interfaces: []vdcm.Interface{
			{Name: "Data1", OSName: "bond0", Kind: vdcm.InterfaceData, Addrs: []string{"198.51.100.12", "198.51.100.13"}},
			{Name: "Data2", OSName: "enp1s0f0", Kind: vdcm.InterfaceData, Addrs: []string{"192.0.2.101"}},
		}}
	r.apply(inv1(), dev)
	var name, ver string
	_ = r.pool.QueryRow(r.ctx, `SELECT device_name, sw_version FROM vdcm WHERE id::text=$1`, r.id).Scan(&name, &ver)
	if name != "CX vDCM-xCoder-03" || ver != "V26.01.02" {
		t.Fatalf("%q %q", name, ver)
	}
	// The raw nodeType is stored; a later discovery that reports none does not erase it.
	nodeType := func() (s string) {
		_ = r.pool.QueryRow(r.ctx, `SELECT node_type FROM vdcm WHERE id::text=$1`, r.id).Scan(&s)
		return
	}
	if got := nodeType(); got != "Transcoder" {
		t.Fatalf("node_type %q", got)
	}
	silent := *dev
	silent.NodeType = ""
	r.apply(inv1(), &silent)
	if got := nodeType(); got != "Transcoder" {
		t.Fatalf("an empty nodeType must not overwrite: %q", got)
	}
	if n := r.count(`SELECT count(*) FROM vdcm_interface WHERE vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("interfaces = %d", n)
	}
	var xs string
	snap := func() string {
		_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY name) FROM vdcm_interface WHERE vdcm_id::text=$1`, r.id).Scan(&xs)
		return xs
	}
	before := snap()
	r.apply(inv1(), dev)
	if snap() != before {
		t.Fatal("unchanged interfaces must not be rewritten")
	}
	dev.Interfaces[0].Addrs = append(dev.Interfaces[0].Addrs, "198.51.100.14")
	r.apply(inv1(), dev)
	var addrs int
	_ = r.pool.QueryRow(r.ctx, `SELECT cardinality(ip_addresses) FROM vdcm_interface WHERE vdcm_id::text=$1 AND name='Data1'`, r.id).Scan(&addrs)
	if addrs != 3 {
		t.Fatalf("a new alias must be stored: %d", addrs)
	}
}

func TestDuplicateNodeUUIDIsAWarningNotAFailure(t *testing.T) {
	a, b := newRig(t), newRig(t)
	dev := &vdcm.DeviceInfo{Name: "x", NodeUUID: "shared-" + a.id, Version: "V1"}
	a.apply(inv1(), dev)
	res, err := b.app.Apply(b.ctx, b.id, inv1(), dev)
	if err != nil {
		t.Fatalf("a cloned VM must not fail discovery: %v", err)
	}
	found := false
	for _, w := range res.Warnings {
		if len(w) > 0 && w[:9] == "node UUID" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a warning, got %v", res.Warnings)
	}
	if n := b.count(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1`, b.id); n != 3 {
		t.Fatal("the rest of the snapshot must still be stored")
	}
}

func TestLargeChangeIsOneSummaryEvent(t *testing.T) {
	r := newRig(t)
	r.apply(inv1(), nil)
	big := inv1()
	for i := 0; i < perEntityEventLimit+10; i++ {
		big.Entities = append(big.Entities, vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: fmt.Sprintf("bulk-%d", i), SwRef: fmt.Sprintf("1-0-%d--", 100+i)})
	}
	res := r.apply(big, nil)
	if res.Added != perEntityEventLimit+10 || res.Events != 1 {
		t.Fatalf("%+v", res)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind='config_change'`, r.id); n != 0 {
		t.Fatalf("a bulk change must not flood the timeline with %d events", n)
	}
}

// The first inventory after the release that adds attrs.netEndpoint rewrites every SRT and RIST entity. It must not
// look like somebody changed the devices: no config_change event, no discovery event, the attributes stored.
func TestEndpointBackfillWritesNoEvent(t *testing.T) {
	r := newRig(t)
	events := func() int {
		return r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind IN ('config_change','discovery')`, r.id)
	}
	// What is stored now: the output without the derived attributes.
	old := inv1()
	old.Entities[2].Attrs = map[string]any{"mode": "Listener", "receptionPort": 34003}
	r.apply(old, nil)
	before := events()

	inv := inv1()
	inv.Entities[2].Attrs = map[string]any{"mode": "Listener", "receptionPort": 34003,
		"netEndpoint": map[string]any{"mode": "listener", "port": 34003}, "netAddress": ":34003"}

	res := r.apply(inv, nil)
	if res.Updated != 1 || !res.Changed() || res.Events != 0 {
		t.Fatalf("the entity is updated (the path follows), with no event: %+v", res)
	}
	if n := events() - before; n != 0 {
		t.Fatalf("the backfill wrote %d events", n)
	}
	var ep string
	_ = r.pool.QueryRow(r.ctx, `SELECT attrs->>'netAddress' FROM entity WHERE vdcm_id::text=$1 AND native_id='out-1'`, r.id).Scan(&ep)
	if ep != ":34003" {
		t.Fatalf("netAddress stored = %q", ep)
	}
	if again := r.apply(inv, nil); again.Changed() {
		t.Fatalf("a second run changes nothing: %+v", again)
	}

	// A change of the port is a change: the event names receptionPort and not the derived attributes.
	moved := inv1()
	moved.Entities[2].Attrs = map[string]any{"mode": "Listener", "receptionPort": 34004,
		"netEndpoint": map[string]any{"mode": "listener", "port": 34004}, "netAddress": ":34004"}
	res = r.apply(moved, nil)
	if res.Updated != 1 || res.Events != 2 {
		t.Fatalf("%+v", res)
	}
	var fields []string
	rows, err := r.pool.Query(r.ctx, `SELECT c->>'field' FROM event, jsonb_array_elements(payload->'changes') c
		WHERE vdcm_id::text=$1 AND kind='config_change' AND payload->>'change'='modified' ORDER BY 1`, r.id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var f string
		_ = rows.Scan(&f)
		fields = append(fields, f)
	}
	rows.Close()
	if len(fields) != 1 || fields[0] != "attrs.receptionPort" {
		t.Fatalf("the event lists %v", fields)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE vdcm_id::text=$1 AND kind='discovery' AND (payload->>'modified')::int = 1`, r.id); n < 1 {
		t.Fatal("the summary of a real change counts it")
	}
}
