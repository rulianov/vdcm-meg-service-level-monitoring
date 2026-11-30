package correlation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// loadSnapshot reads the stored state one run needs.
func loadSnapshot(ctx context.Context, tx pgx.Tx) (Snapshot, error) {
	var s Snapshot
	rows, err := tx.Query(ctx, `SELECT v.id::text, v.name, coalesce(v.ha_group_id::text,''), v.mgmt_host,
		coalesce((SELECT array_agg(a) FROM vdcm_interface i, unnest(i.ip_addresses) a WHERE i.vdcm_id=v.id), '{}'),
		coalesce(g.type,''), coalesce(g.mode,''), coalesce(g.name,''), v.device_name
		FROM vdcm v LEFT JOIN ha_group g ON g.id = v.ha_group_id WHERE v.removed_at IS NULL ORDER BY v.id`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var d Device
		var host, deviceName string
		var addrs []string
		if err := rows.Scan(&d.ID, &d.Name, &d.HAGroup, &host, &addrs, &d.HAType, &d.HAMode, &d.HAName, &deviceName); err != nil {
			rows.Close()
			return s, err
		}
		d.Host, d.Aliases, d.Addrs = DeviceHosts(host, d.Name, deviceName, addrs)
		s.Devices = append(s.Devices, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = tx.Query(ctx, `SELECT e.id::text, e.vdcm_id::text, e.kind, e.native_id, e.sw_ref, e.name, e.protocol, e.attrs
		FROM entity e JOIN vdcm v ON v.id=e.vdcm_id WHERE e.removed_at IS NULL AND v.removed_at IS NULL ORDER BY e.id`)
	if err != nil {
		return s, err
	}
	idx := map[string]int{}
	for rows.Next() {
		var e Entity
		var kind string
		var attrs []byte
		if err := rows.Scan(&e.ID, &e.VDCMID, &kind, &e.NativeID, &e.SwRef, &e.Name, &e.Protocol, &attrs); err != nil {
			rows.Close()
			return s, err
		}
		e.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &e.Attrs)
		idx[e.ID] = len(s.Entities)
		s.Entities = append(s.Entities, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = tx.Query(ctx, `SELECT k.entity_id::text, k.key_type, k.key_value, k.direction, k.attrs
		FROM correlation_key k JOIN entity e ON e.id=k.entity_id JOIN vdcm v ON v.id=e.vdcm_id
		WHERE e.removed_at IS NULL AND v.removed_at IS NULL ORDER BY k.entity_id, k.key_type, k.key_value`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var id string
		var k Key
		var attrs []byte
		if err := rows.Scan(&id, &k.Type, &k.Value, &k.Direction, &attrs); err != nil {
			rows.Close()
			return s, err
		}
		_ = json.Unmarshal(attrs, &k.Attrs)
		if i, ok := idx[id]; ok {
			if k.Derived() {
				s.Entities[i].Derived = append(s.Entities[i].Derived, k)
			} else {
				s.Entities[i].Keys = append(s.Entities[i].Keys, k)
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = tx.Query(ctx, `SELECT d.from_entity::text, d.to_entity::text, d.kind FROM entity_edge d
		JOIN entity f ON f.id=d.from_entity JOIN entity t ON t.id=d.to_entity
		WHERE f.removed_at IS NULL AND t.removed_at IS NULL`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var e Edge
		var kind string
		if err := rows.Scan(&e.From, &e.To, &kind); err != nil {
			rows.Close()
			return s, err
		}
		e.Kind = vdcm.EdgeKind(kind)
		s.Edges = append(s.Edges, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	if s.Rules, err = loadRules(ctx, tx); err != nil {
		return s, err
	}
	rows, err = tx.Query(ctx, `SELECT id::text, from_entity::text, to_entity::text, rule, confidence, status, coalesce(decided_by,''), explanation FROM link`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var l StoredLink
		var raw []byte
		var conf float32
		if err := rows.Scan(&l.ID, &l.From, &l.To, &l.Rule, &conf, &l.Status, &l.DecidedBy, &raw); err != nil {
			rows.Close()
			return s, err
		}
		l.Confidence = round2(float64(conf))
		_ = json.Unmarshal(raw, &l.Explanation)
		s.Links = append(s.Links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	rows, err = tx.Query(ctx, `SELECT id::text, type, entity_ids::text[], coalesce(service_name, '') FROM correlation_override ORDER BY created_at, id`)
	if err != nil {
		return s, err
	}
	for rows.Next() {
		var o Override
		if err := rows.Scan(&o.ID, &o.Type, &o.EntityIDs, &o.ServiceName); err != nil {
			rows.Close()
			return s, err
		}
		s.Overrides = append(s.Overrides, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}

	s.Services, err = loadServices(ctx, tx)
	return s, err
}

// loadServices reads the live services with their members.
func loadServices(ctx context.Context, tx interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]ExistingService, error) {
	var out []ExistingService
	rows, err := tx.Query(ctx, `SELECT id::text, anchor_key, name, name_source, channel_id, functions, created_at, receivers_omitted,
		identity_basis, identity_confidence, identity_reason FROM service WHERE retired_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	sidx := map[string]int{}
	for rows.Next() {
		x := ExistingService{Members: map[string]string{}}
		var basis, reason *string
		var conf *float32
		if err := rows.Scan(&x.ID, &x.Anchor, &x.Name, &x.NameSource, &x.ChannelID, &x.Functions, &x.CreatedAt, &x.ReceiversOmitted, &basis, &conf, &reason); err != nil {
			rows.Close()
			return nil, err
		}
		if basis != nil && conf != nil {
			x.IdentitySet, x.IdentityBasis, x.IdentityConfidence = true, *basis, *conf
			if reason != nil {
				x.IdentityReason = *reason
			}
		}
		sort.Strings(x.Functions)
		sidx[x.ID] = len(out)
		out = append(out, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT m.service_id::text, m.entity_id::text, m.role FROM service_member m
		JOIN service s ON s.id=m.service_id WHERE s.retired_at IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sid, eid, role string
		if err := rows.Scan(&sid, &eid, &role); err != nil {
			rows.Close()
			return nil, err
		}
		if i, ok := sidx[sid]; ok {
			out[i].Members[eid] = role
		}
	}
	rows.Close()
	return out, rows.Err()
}

// loadRules reads correlation_rule; nil means the table is empty and the
// defaults apply.
func loadRules(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]Rule, error) {
	rows, err := q.Query(ctx, `SELECT id::text, priority, key_type, enabled, normalisation, params FROM correlation_rule ORDER BY priority, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var r Rule
		var norm, params []byte
		if err := rows.Scan(&r.ID, &r.Priority, &r.KeyType, &r.Enabled, &norm, &params); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(norm, &r.Normalisation)
		_ = json.Unmarshal(params, &r.Params)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ApplyResult counts what a run wrote.
type ApplyResult struct {
	KeysAdded, KeysRemoved, KeyEntities               int
	LinksCreated, LinksUpdated, LinksRemoved          int
	ServicesCreated, ServicesUpdated, ServicesRetired int
	// ForwardsMoved counts the masks, silences and maintenance windows moved to the service a retired one was
	// forwarded to (forward.go).
	ForwardsMoved int
	// Events counts the correlation_change events written.
	Events int
	// ProgrammesSet counts the legs whose programme verdict changed (groups model, redundancy_leg.programme).
	ProgrammesSet int
	// IdentityWritten counts the services whose stored identity (basis, confidence, reason) was written because it was missing or changed. It
	// is not part of Changed(): it is bookkeeping about the service, never an event, never a path version.
	IdentityWritten int
	// ShadowRecords counts the shadow records written this round (shadow model); 0 when they were the same as before.
	ShadowRecords int
}

// Changed reports whether anything was written.
func (r ApplyResult) Changed() bool {
	return r.KeysAdded+r.KeysRemoved+r.LinksCreated+r.LinksUpdated+r.LinksRemoved+
		r.ServicesCreated+r.ServicesUpdated+r.ServicesRetired+r.ForwardsMoved+r.ProgrammesSet > 0
}

// perChangeEventLimit: above this many link changes in one run a single
// summary event is written instead of one per link.
const perChangeEventLimit = 50

func explanationJSON(e Explanation) []byte {
	if e.Evidence == nil {
		e.Evidence = []Evidence{}
	}
	b, _ := json.Marshal(e)
	return b
}

func sameLink(stored StoredLink, l Link) bool {
	return stored.Rule == l.Rule && stored.Status == l.Status &&
		math.Abs(stored.Confidence-l.Confidence) < 0.005 &&
		string(explanationJSON(stored.Explanation)) == string(explanationJSON(l.Explanation))
}

func keyID(entity string, k Key) string {
	return entity + "\x00" + k.Type + "\x00" + k.Value + "\x00" + k.Direction
}

func attrsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// apply writes the difference between the output of a run and the stored
// state: nothing when they agree.
func apply(ctx context.Context, tx pgx.Tx, snap Snapshot, out Output, now time.Time) (ApplyResult, error) {
	var res ApplyResult
	ents := make(map[string]*Entity, len(snap.Entities))
	for i := range snap.Entities {
		ents[snap.Entities[i].ID] = &snap.Entities[i]
	}

	// ---- derived keys: only the entities whose keys changed ----
	want := map[string]DerivedRow{}
	for _, d := range out.Derived {
		want[d.id()] = d
	}
	touched := map[string]bool{}
	b := &pgx.Batch{}
	for _, e := range snap.Entities {
		for _, k := range e.Derived {
			if w, ok := want[keyID(e.ID, k)]; ok && attrsEqual(w.Attrs, k.Attrs) {
				delete(want, keyID(e.ID, k))
				continue
			}
			b.Queue(`DELETE FROM correlation_key WHERE entity_id=$1::uuid AND key_type=$2 AND key_value=$3 AND attrs ? 'rule'`, e.ID, k.Type, k.Value)
			res.KeysRemoved++
			touched[e.ID] = true
		}
	}
	for _, id := range sortedKeys(want) {
		d := want[id]
		attrs, _ := json.Marshal(d.Attrs)
		b.Queue(`INSERT INTO correlation_key (entity_id, key_type, key_value, direction, attrs)
			VALUES ($1::uuid,$2,$3,$4,$5::jsonb) ON CONFLICT DO NOTHING`, d.EntityID, d.Type, d.Value, d.Direction, attrs)
		res.KeysAdded++
		touched[d.EntityID] = true
	}
	res.KeyEntities = len(touched)
	if b.Len() > 0 {
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return res, fmt.Errorf("write derived keys: %w", err)
		}
	}

	// ---- links ----
	type evt struct {
		kind, vdcm, entity, service string
		payload                     map[string]any
	}
	var events []evt
	stored := map[Pair]StoredLink{}
	for _, l := range snap.Links {
		stored[Pair{l.From, l.To}] = l
	}
	seen := map[Pair]bool{}
	var linkEvents []evt
	lb := &pgx.Batch{}
	for _, l := range out.Links {
		p := Pair{l.From, l.To}
		seen[p] = true
		old, ok := stored[p]
		to := ents[l.To]
		payload := func(change string) map[string]any {
			m := map[string]any{"change": change, "from": l.From, "to": l.To, "rule": l.Rule, "status": l.Status,
				"confidence": l.Confidence, "resolution": l.Explanation.Resolution}
			if ents[l.From] != nil {
				m["fromVdcm"] = ents[l.From].VDCMID
			}
			return m
		}
		switch {
		case !ok:
			lb.Queue(`INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation)
				VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6::jsonb)`, l.From, l.To, l.Rule, float32(l.Confidence), l.Status, explanationJSON(l.Explanation))
			res.LinksCreated++
			if to != nil {
				linkEvents = append(linkEvents, evt{"link_added", to.VDCMID, l.To, "", payload("link_added")})
			}
		case !sameLink(old, l):
			lb.Queue(`UPDATE link SET rule=$2, confidence=$3, status=$4, explanation=$5::jsonb, updated_at=$6 WHERE id = $1::uuid`,
				old.ID, l.Rule, float32(l.Confidence), l.Status, explanationJSON(l.Explanation), now)
			res.LinksUpdated++
			if to != nil && (old.Status != l.Status) {
				m := payload("link_changed")
				m["previousStatus"] = old.Status
				linkEvents = append(linkEvents, evt{"link_changed", to.VDCMID, l.To, "", m})
			}
		}
	}
	for _, old := range snap.Links {
		if seen[Pair{old.From, old.To}] || old.Status == StatusRejected || old.Status == StatusPinned {
			continue
		}
		lb.Queue(`DELETE FROM link WHERE id = $1::uuid`, old.ID)
		res.LinksRemoved++
		if to := ents[old.To]; to != nil {
			linkEvents = append(linkEvents, evt{"link_removed", to.VDCMID, old.To, "", map[string]any{
				"change": "link_removed", "from": old.From, "to": old.To, "rule": old.Rule, "status": old.Status}})
		}
	}
	if lb.Len() > 0 {
		if err := tx.SendBatch(ctx, lb).Close(); err != nil {
			return res, fmt.Errorf("write links: %w", err)
		}
	}
	if len(linkEvents) > perChangeEventLimit {
		events = append(events, evt{"summary", "", "", "", map[string]any{"change": "links_changed",
			"created": res.LinksCreated, "updated": res.LinksUpdated, "removed": res.LinksRemoved}})
	} else {
		events = append(events, linkEvents...)
	}

	// ---- services ----
	newIDs := map[string]string{}
	resolve := func(id string) string {
		if len(id) > 4 && id[:4] == "new:" {
			return newIDs[id[4:]]
		}
		return id
	}
	// The services a new one may be split off from or replace: those that stay, and those that are retired without a
	// successor (a vetoed programme). Their operator tags are carried to the new service (service/tags.go).
	var carryFrom []string
	for _, u := range out.Plan.Keep {
		carryFrom = append(carryFrom, u.Existing.ID)
	}
	for _, r := range out.Plan.Retire {
		if r.ForwardTo == "" {
			carryFrom = append(carryFrom, r.ID)
		}
	}
	identities := map[string]ServiceIdentity{}
	for _, si := range ServiceIdentities(snap, out) {
		identities[si.Anchor] = si
	}
	for _, w := range out.Plan.Create {
		var id string
		var ib, ir *string
		var ic *float32
		if si, ok := identities[w.Anchor]; ok {
			b, c, rs := si.Basis, float32(si.Confidence), strings.Join(si.Reasons, "; ")
			ib, ic, ir = &b, &c, &rs
		}
		if err := tx.QueryRow(ctx, `INSERT INTO service (name, anchor_key, channel_id, functions, health, health_since, receivers_omitted, identity_basis, identity_confidence, identity_reason)
			VALUES ($1,$2,$3,$4,'UNKNOWN',$5,$6,$7,$8,$9) RETURNING id::text`, w.Name, w.Anchor, w.ChannelID, nonNil(w.Functions), now, w.ReceiversOmitted, ib, ic, ir).Scan(&id); err != nil {
			return res, fmt.Errorf("insert service: %w", err)
		}
		if ib != nil {
			res.IdentityWritten++
		}
		newIDs[w.Anchor] = id
		if err := writeMembers(ctx, tx, id, nil, w.Members); err != nil {
			return res, err
		}
		parents, err := service.ReplacedBy(ctx, tx, id, carryFrom)
		if err != nil {
			return res, err
		}
		if _, err := service.CarryTags(ctx, tx, now, id, parents); err != nil {
			return res, err
		}
		res.ServicesCreated++
		events = append(events, evt{"service_created", "", "", id, map[string]any{"change": "created", "anchor": w.Anchor,
			"vdcms": len(w.VDCMs), "segments": w.Segments}})
	}
	for _, u := range out.Plan.Keep {
		x, w := u.Existing, u.Want
		changed := false
		name := x.Name
		if x.NameSource == "derived" {
			name = w.Name
		}
		anchor := x.Anchor
		if len(w.Segments) == 1 || anchor == "" {
			anchor = w.Anchor
		}
		fn := nonNil(w.Functions)
		if name != x.Name || anchor != x.Anchor || w.ChannelID != x.ChannelID || !equalStrings(fn, x.Functions) || w.ReceiversOmitted != x.ReceiversOmitted {
			if _, err := tx.Exec(ctx, `UPDATE service SET name=$2, anchor_key=$3, channel_id=$4, functions=$5, receivers_omitted=$6 WHERE id = $1::uuid`,
				x.ID, name, anchor, w.ChannelID, fn, w.ReceiversOmitted); err != nil {
				return res, err
			}
			changed = true
		}
		// The identity is written when it is missing or differs; it is not a change of the service (no event, not counted as updated).
		if si, ok := identities[w.Anchor]; ok {
			c, rs := float32(si.Confidence), strings.Join(si.Reasons, "; ")
			if !x.IdentitySet || x.IdentityBasis != si.Basis || x.IdentityConfidence != c || x.IdentityReason != rs {
				if _, err := tx.Exec(ctx, `UPDATE service SET identity_basis=$2, identity_confidence=$3, identity_reason=$4 WHERE id = $1::uuid`, x.ID, si.Basis, c, rs); err != nil {
					return res, err
				}
				res.IdentityWritten++
			}
		}
		same := len(x.Members) == len(w.Members)
		for id, role := range w.Members {
			if r, ok := x.Members[id]; !ok || r != role {
				same = false
				break
			}
		}
		if !same {
			if err := writeMembers(ctx, tx, x.ID, x.Members, w.Members); err != nil {
				return res, err
			}
			changed = true
		}
		if changed {
			res.ServicesUpdated++
			if !same && (len(w.VDCMs) > 1 || w.Receivers > 0 || hasReceiver(x.Members)) {
				events = append(events, evt{"service_changed", "", "", x.ID, map[string]any{"change": "members_changed",
					"members": len(w.Members), "previousMembers": len(x.Members), "vdcms": len(w.VDCMs), "receivers": w.Receivers}})
			}
		}
	}
	for _, r := range out.Plan.Retire {
		var fwd any
		if r.ForwardTo != "" {
			fwd = r.ForwardTo
		}
		if _, err := tx.Exec(ctx, `UPDATE service SET retired_at=$2, health='UNKNOWN', forwarded_to=$3::uuid WHERE id = $1::uuid`, r.ID, now, fwd); err != nil {
			return res, err
		}
		if _, err := tx.Exec(ctx, `UPDATE state_interval SET to_at=GREATEST($2::timestamptz, from_at) WHERE subject_type='service' AND subject_id = $1::uuid AND to_at IS NULL`, r.ID, now); err != nil {
			return res, err
		}
		res.ServicesRetired++
	}
	// A merge: the service that absorbed others carries the union of their tags (the retired rows keep theirs).
	absorbed := map[string][]string{}
	var keepers []string
	for _, r := range out.Plan.Retire {
		if r.ForwardTo == "" {
			continue
		}
		if _, ok := absorbed[r.ForwardTo]; !ok {
			keepers = append(keepers, r.ForwardTo)
		}
		absorbed[r.ForwardTo] = append(absorbed[r.ForwardTo], r.ID)
	}
	for _, keeper := range keepers {
		if _, err := service.CarryTags(ctx, tx, now, keeper, absorbed[keeper]); err != nil {
			return res, err
		}
	}
	if len(out.Plan.Retire) > 0 {
		fr, err := FollowForwards(ctx, tx, now)
		if err != nil {
			return res, err
		}
		res.ForwardsMoved = fr.Total()
	}
	for _, pe := range out.Plan.Events {
		events = append(events, evt{"plan", "", "", resolve(pe.ServiceID), mergeMap(map[string]any{"change": pe.Change, "other": resolve(pe.Other)}, pe.Detail)})
	}

	// The overrides that were removed since the last run have done their one job (the veto of this run knew them): drop the rows.
	var released []string
	for _, o := range snap.Overrides {
		if service.IsReleasedOverride(o.Type) {
			released = append(released, o.ID)
		}
	}
	if len(released) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM correlation_override WHERE id = ANY($1::uuid[])`, released); err != nil {
			return res, fmt.Errorf("drop released overrides: %w", err)
		}
	}

	for _, e := range events {
		var sv, vd, en any
		if e.service != "" {
			sv = e.service
		}
		if e.vdcm != "" {
			vd = e.vdcm
		}
		if e.entity != "" {
			en = e.entity
		}
		pl, _ := json.Marshal(e.payload)
		if _, err := tx.Exec(ctx, `INSERT INTO event (at, kind, service_id, vdcm_id, entity_id, actor, payload)
			VALUES ($1,'correlation_change',$2::uuid,$3::uuid,$4::uuid,'correlation',$5::jsonb)`, now, sv, vd, en, pl); err != nil {
			return res, fmt.Errorf("write event: %w", err)
		}
		res.Events++
	}
	return res, nil
}

// hasReceiver reports whether a member set holds a receive-only input.
func hasReceiver(members map[string]string) bool {
	for _, r := range members {
		if r == service.RoleReceiver {
			return true
		}
	}
	return false
}

func mergeMap(a, b map[string]any) map[string]any {
	for k, v := range b {
		a[k] = v
	}
	return a
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeMembers(ctx context.Context, tx pgx.Tx, serviceID string, have, want map[string]string) error {
	b := &pgx.Batch{}
	for _, id := range sortedKeys(want) {
		if r, ok := have[id]; ok && r == want[id] {
			continue
		}
		b.Queue(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)
			ON CONFLICT (service_id, entity_id) DO UPDATE SET role=EXCLUDED.role`, serviceID, id, want[id])
	}
	for id := range have {
		if _, ok := want[id]; !ok {
			b.Queue(`DELETE FROM service_member WHERE service_id = $1::uuid AND entity_id = $2::uuid`, serviceID, id)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, b).Close()
}

// fingerprintSQL hashes everything a run reads, so that an unchanged input
// costs one query. Entities are covered by their content hash (keys, name and
// attributes), the rest by the rows themselves.
const fingerprintSQL = `
SELECT md5(concat_ws('|',
  (SELECT coalesce(md5(string_agg(e.id::text || e.content_hash || (e.removed_at IS NOT NULL)::text, ',' ORDER BY e.id)), '') FROM entity e),
  (SELECT coalesce(md5(string_agg(d.from_entity::text || d.to_entity::text || d.kind, ',' ORDER BY d.from_entity, d.to_entity, d.kind)), '') FROM entity_edge d),
  (SELECT coalesce(md5(string_agg(i.vdcm_id::text || i.name || i.vlan_id::text || i.ip_addresses::text, ',' ORDER BY i.vdcm_id, i.name, i.vlan_id)), '') FROM vdcm_interface i),
  (SELECT coalesce(md5(string_agg(v.id::text || coalesce(v.ha_group_id::text, '') || v.ha_role || v.ha_info::text || v.mgmt_host || (v.removed_at IS NOT NULL)::text, ',' ORDER BY v.id)), '') FROM vdcm v),
  (SELECT coalesce(md5(string_agg(g.id::text || g.type || g.mode || g.name, ',' ORDER BY g.id)), '') FROM ha_group g),
  (SELECT coalesce(md5(string_agg(r.id::text || r.priority::text || r.key_type || r.enabled::text || r.normalisation::text || r.params::text, ',' ORDER BY r.id)), '') FROM correlation_rule r),
  (SELECT coalesce(md5(string_agg(o.id::text || o.type || o.entity_ids::text || coalesce(o.service_name, ''), ',' ORDER BY o.id)), '') FROM correlation_override o),
  (SELECT coalesce(md5(string_agg(l.id::text || l.status || coalesce(l.decided_by, ''), ',' ORDER BY l.id)), '') FROM link l WHERE l.status IN ('pinned','rejected')),
  (SELECT coalesce(md5(string_agg(s.id::text || s.name_source || s.name, ',' ORDER BY s.id)), '') FROM service s WHERE s.retired_at IS NULL),
  (SELECT count(*)::text FROM service_member m JOIN service s ON s.id = m.service_id WHERE s.retired_at IS NULL)
))`

func fingerprint(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var fp string
	err := pool.QueryRow(ctx, fingerprintSQL).Scan(&fp)
	return fp, err
}
