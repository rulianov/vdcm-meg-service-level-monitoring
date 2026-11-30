package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redstore"
)

// perEntityEventLimit is the number of changes in one discovery above which a
// single summary event is written instead of one event per entity (a first
// discovery of a large vDCM would otherwise flood the timeline).
const perEntityEventLimit = 50

// Applier writes inventory snapshots to PostgreSQL.
type Applier struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
}

// Result summarises one Apply call.
type Result struct {
	Added, Updated, Revived, Removed, MarkedMissing, Unchanged int
	EdgesAdded, EdgesUpdated, EdgesRemoved                     int
	Events                                                     int
	// Partial says a list could not be read in full, for whatever reason: entities of those kinds are not removed.
	Partial bool
	// Degraded says that is a fault (a device error, an undecodable item, a clash of node UUIDs), not just an account
	// or release that lacks a list (a guest cannot read DecodeServices). Only a degraded discovery raises an alarm.
	Degraded bool
	Warnings []string
	// Faults are the Warnings behind Degraded.
	Faults []string
	// GroupsChanged says the stored redundancy groups of the device were created, rewritten or deleted (not Changed(): the
	// legacy model never reads them). GroupsSkipped counts the groups the inventory had that could not be stored because an
	// entity was unknown. Both stay zero unless the inventory's groups were complete.
	GroupsChanged bool
	GroupsSkipped int
	// FlagsChanged counts the legs of unchanged redundancy groups whose active flag or state moved (the carrying leg
	// changed): no structural change, so not part of Changed(), but the stored path must follow.
	FlagsChanged int
}

// Changed reports whether the topology changed.
func (r Result) Changed() bool {
	return r.Added+r.Updated+r.Revived+r.Removed+r.EdgesAdded+r.EdgesUpdated+r.EdgesRemoved > 0
}

func (a *Applier) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

func attrsJSON(m map[string]any) []byte {
	if len(m) == 0 {
		return []byte(`{}`)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}

func nullableRaw(r json.RawMessage) any {
	if len(r) == 0 || !json.Valid(r) {
		return nil
	}
	return string(r)
}

// Apply stores the snapshot of one vDCM in a single transaction. dev may be nil.
func (a *Applier) Apply(ctx context.Context, vdcmID string, inv vdcm.Inventory, dev *vdcm.DeviceInfo) (Result, error) {
	var res Result
	now := a.Clock.Now()
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	prev, err := loadEntities(ctx, tx, vdcmID)
	if err != nil {
		return res, fmt.Errorf("load entities: %w", err)
	}
	plan := PlanEntities(prev, inv)
	res.Unchanged, res.Warnings = plan.Unchanged, inv.Warnings
	res.Partial = inv.Partial() || len(inv.FailedKinds) > 0 || len(inv.FailedFamilies) > 0
	res.Faults = append([]string(nil), inv.Faults...)
	res.Degraded = inv.Degraded()

	edgesOfRemoved := 0          // edges deleted with the entities removed in this snapshot
	ids := map[vdcm.Ref]string{} // entities that exist after this snapshot
	for _, s := range prev {
		if !s.Removed {
			ids[s.Ref] = s.ID
		}
	}

	// ---- entities and keys ----
	if len(plan.Add) > 0 {
		b := &pgx.Batch{}
		newIDs := make([]string, len(plan.Add))
		for i, n := range plan.Add {
			i, e := i, n.Entity
			b.Queue(`INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name, protocol, attrs, raw, content_hash, first_seen, last_seen)
				VALUES ($1::uuid,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb,$9,$10,$10) RETURNING id::text`,
				vdcmID, string(e.Kind), e.NativeID, e.SwRef, e.Name, e.Protocol, attrsJSON(e.Attrs), nullableRaw(e.Raw), n.Hash, now).
				QueryRow(func(r pgx.Row) error { return r.Scan(&newIDs[i]) })
		}
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return res, fmt.Errorf("insert entities: %w", err)
		}
		for i, n := range plan.Add {
			ids[n.Entity.Ref()] = newIDs[i]
			if err := insertKeys(ctx, tx, newIDs[i], n.Entity.Keys); err != nil {
				return res, err
			}
		}
		res.Added = len(plan.Add)
	}
	for _, u := range plan.Update {
		e := u.Entity
		if _, err := tx.Exec(ctx, `UPDATE entity SET sw_ref=$2, name=$3, protocol=$4, attrs=$5::jsonb, raw=$6::jsonb,
			content_hash=$7, missing_cycles=0, last_seen=$8, removed_at=NULL WHERE id = $1::uuid`,
			u.ID, e.SwRef, e.Name, e.Protocol, attrsJSON(e.Attrs), nullableRaw(e.Raw), u.Hash, now); err != nil {
			return res, fmt.Errorf("update entity: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM correlation_key WHERE entity_id = $1::uuid`, u.ID); err != nil {
			return res, err
		}
		if err := insertKeys(ctx, tx, u.ID, e.Keys); err != nil {
			return res, err
		}
		ids[e.Ref()] = u.ID
		if u.Revived {
			res.Revived++
		} else {
			res.Updated++
		}
	}
	if len(plan.ResetMissing) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE entity SET missing_cycles=0 WHERE id = ANY($1::uuid[])`, plan.ResetMissing); err != nil {
			return res, err
		}
	}
	if len(plan.MarkMissing) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE entity SET missing_cycles=missing_cycles+1 WHERE id = ANY($1::uuid[])`, plan.MarkMissing); err != nil {
			return res, err
		}
		res.MarkedMissing = len(plan.MarkMissing)
	}
	if len(plan.Remove) > 0 {
		rm := make([]string, len(plan.Remove))
		for i, s := range plan.Remove {
			rm[i] = s.ID
			delete(ids, s.Ref)
		}
		if _, err := tx.Exec(ctx, `UPDATE entity SET removed_at=$2, missing_cycles=missing_cycles+1 WHERE id = ANY($1::uuid[])`, rm, now); err != nil {
			return res, err
		}
		// The edges of an entity that is only marked missing are kept (PlanEdges, held), so they go here, with the entity.
		tag, err := tx.Exec(ctx, `DELETE FROM entity_edge WHERE from_entity = ANY($1::uuid[]) OR to_entity = ANY($1::uuid[])`, rm)
		if err != nil {
			return res, err
		}
		edgesOfRemoved = int(tag.RowsAffected())
		if _, err := tx.Exec(ctx, `DELETE FROM correlation_key WHERE entity_id = ANY($1::uuid[])`, rm); err != nil {
			return res, err
		}
		res.Removed = len(plan.Remove)
	}

	// ---- edges ----
	known := make(map[vdcm.Ref]bool, len(ids))
	for r := range ids {
		known[r] = true
	}
	prevEdges, err := loadEdges(ctx, tx, vdcmID)
	if err != nil {
		return res, fmt.Errorf("load edges: %w", err)
	}
	ep := PlanEdges(prevEdges, inv, known, MarkedMissingRefs(prev, plan))
	for _, e := range ep.Add {
		if _, err := tx.Exec(ctx, `INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs)
			VALUES ($1::uuid,$2::uuid,$3,$4,$5::jsonb) ON CONFLICT (from_entity, to_entity, kind) DO NOTHING`,
			ids[e.From], ids[e.To], string(e.Kind), e.Active, attrsJSON(e.Attrs)); err != nil {
			return res, fmt.Errorf("insert edge: %w", err)
		}
	}
	for _, e := range ep.Update {
		if _, err := tx.Exec(ctx, `UPDATE entity_edge SET active=$4, attrs=$5::jsonb WHERE from_entity = $1::uuid AND to_entity = $2::uuid AND kind=$3`,
			ids[e.From], ids[e.To], string(e.Kind), e.Active, attrsJSON(e.Attrs)); err != nil {
			return res, fmt.Errorf("update edge: %w", err)
		}
	}
	for _, e := range ep.Remove {
		if _, err := tx.Exec(ctx, `DELETE FROM entity_edge WHERE from_entity = $1::uuid AND to_entity = $2::uuid AND kind=$3`,
			ids[e.From], ids[e.To], string(e.Kind)); err != nil {
			return res, fmt.Errorf("delete edge: %w", err)
		}
	}
	res.EdgesAdded, res.EdgesUpdated, res.EdgesRemoved = len(ep.Add), len(ep.Update), len(ep.Remove)+edgesOfRemoved

	// ---- redundancy groups (same transaction; a failure aborts the apply as an edge failure does) ----
	// A group never keeps a leg on an entity that has just been removed. Then, only for a complete list, the stored groups of
	// the device are made equal to the inventory's; an incomplete list deletes and writes nothing.
	if len(plan.Remove) > 0 {
		gone := make([]string, len(plan.Remove))
		for i, s := range plan.Remove {
			gone[i] = s.ID
		}
		if _, err := redstore.DropForEntities(ctx, tx, gone); err != nil {
			return res, err
		}
	}
	if inv.GroupsComplete {
		gs, skipped := redstore.FromInventory(vdcmID, inv.Groups, ids, now)
		changed, flags, err := redstore.ReplaceDeviceFlags(ctx, tx, vdcmID, gs, true, now)
		if err != nil {
			return res, fmt.Errorf("redundancy groups: %w", err)
		}
		res.GroupsChanged, res.GroupsSkipped, res.FlagsChanged = changed, skipped, flags
	}

	// ---- events ----
	first := len(prev) == 0
	if err := writeEvents(ctx, tx, vdcmID, now, plan, res, first, ids); err != nil {
		return res, fmt.Errorf("write events: %w", err)
	}
	res.Events = eventCount(plan, res, first)

	// ---- device ----
	if _, err := tx.Exec(ctx, `UPDATE vdcm SET last_discovery_at=$2 WHERE id = $1::uuid`, vdcmID, now); err != nil {
		return res, err
	}
	if dev != nil {
		if err := a.applyDevice(ctx, tx, vdcmID, dev, &res); err != nil {
			return res, err
		}
	}
	return res, tx.Commit(ctx)
}

func loadEntities(ctx context.Context, tx pgx.Tx, vdcmID string) ([]StoredEntity, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, kind, native_id, name, sw_ref, protocol, content_hash, missing_cycles,
		removed_at IS NOT NULL, attrs FROM entity WHERE vdcm_id = $1::uuid`, vdcmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredEntity
	for rows.Next() {
		var s StoredEntity
		var kind string
		var attrs []byte
		if err := rows.Scan(&s.ID, &kind, &s.Ref.NativeID, &s.Name, &s.SwRef, &s.Protocol, &s.ContentHash, &s.MissingCycles, &s.Removed, &attrs); err != nil {
			return nil, err
		}
		s.Ref.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &s.Attrs)
		out = append(out, s)
	}
	return out, rows.Err()
}

func loadEdges(ctx context.Context, tx pgx.Tx, vdcmID string) ([]StoredEdge, error) {
	rows, err := tx.Query(ctx, `SELECT f.kind, f.native_id, t.kind, t.native_id, e.kind, e.active, e.attrs
		FROM entity_edge e JOIN entity f ON f.id=e.from_entity JOIN entity t ON t.id=e.to_entity
		WHERE f.vdcm_id = $1::uuid AND f.removed_at IS NULL AND t.removed_at IS NULL`, vdcmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredEdge
	for rows.Next() {
		var s StoredEdge
		var fk, tk, ek string
		var attrs []byte
		if err := rows.Scan(&fk, &s.From.NativeID, &tk, &s.To.NativeID, &ek, &s.Active, &attrs); err != nil {
			return nil, err
		}
		s.From.Kind, s.To.Kind, s.Kind = vdcm.Kind(fk), vdcm.Kind(tk), vdcm.EdgeKind(ek)
		var m map[string]any
		_ = json.Unmarshal(attrs, &m)
		s.AttrsHash = EdgeAttrsHash(m)
		out = append(out, s)
	}
	return out, rows.Err()
}

func insertKeys(ctx context.Context, tx pgx.Tx, entityID string, keys []vdcm.Key) error {
	if len(keys) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, k := range keys {
		attrs := []byte(`{}`)
		if len(k.Attrs) > 0 {
			attrs, _ = json.Marshal(k.Attrs)
		}
		b.Queue(`INSERT INTO correlation_key (entity_id, key_type, key_value, direction, attrs)
			VALUES ($1::uuid,$2,$3,$4,$5::jsonb) ON CONFLICT DO NOTHING`, entityID, string(k.Type), k.Value, string(k.Direction), attrs)
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("insert keys: %w", err)
	}
	return nil
}

// quietUpdates counts the updates of the plan that write no event (EntityUpdate.Quiet). They still count in
// Result.Updated: the stored entity changed, so the topology is recomputed.
func quietUpdates(plan EntityPlan) int {
	n := 0
	for _, u := range plan.Update {
		if u.Quiet {
			n++
		}
	}
	return n
}

func eventCount(plan EntityPlan, res Result, first bool) int {
	n := res.Added + res.Updated - quietUpdates(plan) + res.Revived + res.Removed
	switch {
	case n == 0 && res.EdgesAdded+res.EdgesUpdated+res.EdgesRemoved == 0:
		return 0
	case first || n > perEntityEventLimit:
		return 1
	}
	return n + 1
}

func insertEvent(ctx context.Context, tx pgx.Tx, at time.Time, kind, vdcmID, entityID string, payload map[string]any) error {
	b, _ := json.Marshal(payload)
	var ent any
	if entityID != "" {
		ent = entityID
	}
	_, err := tx.Exec(ctx, `INSERT INTO event (at, kind, vdcm_id, entity_id, actor, payload)
		VALUES ($1,$2,$3::uuid,$4::uuid,'discovery',$5::jsonb)`, at, kind, vdcmID, ent, b)
	return err
}

// writeEvents records what changed. A small change is one config_change event
// per entity plus a summary; a large one (and every first discovery) is a
// single summary, so that the timeline stays readable.
func writeEvents(ctx context.Context, tx pgx.Tx, vdcmID string, at time.Time, plan EntityPlan, res Result, first bool, ids map[vdcm.Ref]string) error {
	quiet := quietUpdates(plan)
	total := res.Added + res.Updated - quiet + res.Revived + res.Removed
	if total == 0 && res.EdgesAdded+res.EdgesUpdated+res.EdgesRemoved == 0 {
		return nil
	}
	if !first && total <= perEntityEventLimit {
		for _, n := range plan.Add {
			if err := insertEvent(ctx, tx, at, "config_change", vdcmID, ids[n.Entity.Ref()], map[string]any{
				"change": "added", "kind": n.Entity.Kind, "name": n.Entity.Name, "swRef": n.Entity.SwRef}); err != nil {
				return err
			}
		}
		for _, u := range plan.Update {
			if u.Quiet {
				continue
			}
			change := "modified"
			if u.Revived {
				change = "revived"
			}
			if err := insertEvent(ctx, tx, at, "config_change", vdcmID, u.ID, map[string]any{
				"change": change, "kind": u.Entity.Kind, "name": u.Entity.Name, "swRef": u.Entity.SwRef, "changes": u.Changes}); err != nil {
				return err
			}
		}
		for _, r := range plan.Remove {
			if err := insertEvent(ctx, tx, at, "config_change", vdcmID, r.ID, map[string]any{
				"change": "removed", "kind": r.Ref.Kind, "name": r.Name, "swRef": r.SwRef}); err != nil {
				return err
			}
		}
	}
	perKind := map[string]int{}
	for _, n := range plan.Add {
		perKind[string(n.Entity.Kind)]++
	}
	return insertEvent(ctx, tx, at, "discovery", vdcmID, "", map[string]any{
		"first": first, "added": res.Added, "modified": res.Updated - quiet, "revived": res.Revived, "removed": res.Removed,
		"edgesAdded": res.EdgesAdded, "edgesUpdated": res.EdgesUpdated, "edgesRemoved": res.EdgesRemoved,
		"addedByKind": perKind, "partial": res.Partial, "warnings": res.Warnings})
}

// applyDevice stores the device identity and interfaces when they changed.
func (a *Applier) applyDevice(ctx context.Context, tx pgx.Tx, vdcmID string, dev *vdcm.DeviceInfo, res *Result) error {
	if _, err := tx.Exec(ctx, `UPDATE vdcm SET device_name=$2, sw_version=$3 WHERE id = $1::uuid AND (device_name<>$2 OR sw_version<>$3)`,
		vdcmID, dev.Name, dev.Version); err != nil {
		return err
	}
	// The raw nodeType the device reports, kept for a later auto-detection of the product; nothing reads it yet.
	// An empty value (the lab devices send null) does not overwrite what was stored.
	if dev.NodeType != "" {
		if _, err := tx.Exec(ctx, `UPDATE vdcm SET node_type=$2 WHERE id = $1::uuid AND node_type<>$2`, vdcmID, dev.NodeType); err != nil {
			return err
		}
	}
	if dev.NodeUUID != "" {
		// A cloned VM can share a node UUID with another registered vDCM; the
		// unique index then refuses it. That must not fail the discovery.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := sp.Exec(ctx, `UPDATE vdcm SET node_uuid=$2 WHERE id = $1::uuid AND node_uuid<>$2`, vdcmID, dev.NodeUUID); err != nil {
			_ = sp.Rollback(ctx)
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				w := "node UUID " + dev.NodeUUID + " is already used by another registered device"
				res.Warnings = append(res.Warnings, w)
				res.Faults = append(res.Faults, w)
				res.Degraded = true
			} else {
				return err
			}
		} else if err := sp.Commit(ctx); err != nil {
			return err
		}
	}
	// The redundancy facts HA group suggestions need (M4-01).
	haInfo, err := json.Marshal(haInfoOf(dev.HA))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE vdcm SET ha_info=$2::jsonb WHERE id = $1::uuid AND ha_info IS DISTINCT FROM $2::jsonb`, vdcmID, haInfo); err != nil {
		return err
	}
	// The device's own report of its activation, until a faster status loop
	// (M3-06) keeps node_active current.
	if a := dev.HA.CurrentActivation; a != "" {
		if _, err := tx.Exec(ctx, `UPDATE vdcm SET node_active=$2 WHERE id = $1::uuid AND node_active IS DISTINCT FROM $2`, vdcmID, strings.EqualFold(a, "Active")); err != nil {
			return err
		}
	}
	return replaceInterfaces(ctx, tx, vdcmID, dev.Interfaces)
}

func interfaceSignature(is []vdcm.Interface) string {
	parts := make([]string, 0, len(is))
	for _, i := range is {
		parts = append(parts, fmt.Sprintf("%s|%d|%s|%s|%s", i.Name, i.VLAN, i.OSName, i.Kind, strings.Join(i.Addrs, ",")))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func replaceInterfaces(ctx context.Context, tx pgx.Tx, vdcmID string, is []vdcm.Interface) error {
	rows, err := tx.Query(ctx, `SELECT name, vlan_id, os_name, kind, ip_addresses FROM vdcm_interface WHERE vdcm_id = $1::uuid`, vdcmID)
	if err != nil {
		return err
	}
	var cur []vdcm.Interface
	for rows.Next() {
		var i vdcm.Interface
		var kind string
		if err := rows.Scan(&i.Name, &i.VLAN, &i.OSName, &kind, &i.Addrs); err != nil {
			rows.Close()
			return err
		}
		i.Kind = vdcm.InterfaceKind(kind)
		cur = append(cur, i)
	}
	rows.Close()
	if rows.Err() != nil {
		return rows.Err()
	}
	if interfaceSignature(cur) == interfaceSignature(is) {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM vdcm_interface WHERE vdcm_id = $1::uuid`, vdcmID); err != nil {
		return err
	}
	for _, i := range is {
		addrs := i.Addrs
		if addrs == nil {
			addrs = []string{}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vdcm_interface (vdcm_id, name, os_name, kind, vlan_id, ip_addresses)
			VALUES ($1::uuid,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, vdcmID, i.Name, i.OSName, string(i.Kind), i.VLAN, addrs); err != nil {
			return err
		}
	}
	return nil
}

// haInfoOf is the redundancy summary stored in vdcm.ha_info: the role, the
// activation and the addresses of the peers (heartbeat and, when settings
// synchronisation is on, its peer), canonical and sorted. The correlation
// package reads it back as HAInfo.
func haInfoOf(ha vdcm.HA) map[string]any {
	addrs := func(in []string) []string {
		seen := map[string]bool{}
		var out []string
		for _, a := range in {
			a = strings.TrimSpace(a)
			if ip, err := netip.ParseAddr(strings.Trim(a, "[]")); err == nil {
				if ip.IsUnspecified() {
					continue
				}
				a = ip.String()
			}
			if a != "" && !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
		sort.Strings(out)
		return out
	}
	m := map[string]any{}
	if ha.Role != "" {
		m["role"] = ha.Role
	}
	if ha.CurrentActivation != "" {
		m["activation"] = ha.CurrentActivation
	}
	peers := append([]string(nil), ha.PeerAddrs...)
	if p := ha.SettingsSync.Peer; p != "" && ha.SettingsSync.Mode != "" && !strings.EqualFold(ha.SettingsSync.Mode, "off") {
		peers = append(peers, p)
	}
	if p := addrs(peers); len(p) > 0 {
		m["peers"] = p
	}
	var main []string
	for _, p := range ha.Peers {
		if p.IsMainPeer {
			main = append(main, p.Addr)
		}
	}
	if p := addrs(main); len(p) > 0 {
		m["mainPeers"] = p
	}
	return m
}
