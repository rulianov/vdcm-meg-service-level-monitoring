package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// AdvisoryLockKey serialises the writers of the service tables: the Syncer of
// each vDCM and the correlation engine, which joins services across vDCMs
// (internal/correlation). Both take it with pg_advisory_xact_lock.
const AdvisoryLockKey int64 = 0x7664636d73766331

// Syncer keeps the service and service_member tables in step with the
// discovered entities of a vDCM.
type Syncer struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// Model reports the redundancy model setting ("legacy", "shadow" or "groups") at the time of the call. Only
	// "groups" forms services from the carry graph (BuildWith with CarryOnly and SplitLoopThrough, the same options the
	// correlation engine uses, so that the two writers agree on a loop-through MPTS). Nil, or any other answer (an error
	// reading the setting must be answered with "legacy"), is the legacy model.
	Model func(ctx context.Context) string
	// ProgrammeSplitOff and FallbackNamesOff are the kill switches of the programme split and of the fallback names
	// (appsettings.RedundancyModel.ProgrammeSplitOff / FallbackNamesOff). nil means on. They must agree with the correlation engine's,
	// which forms the same single-device services.
	ProgrammeSplitOff, FallbackNamesOff func(ctx context.Context) bool
}

// options returns the build options for this sync. It is read before the transaction starts, so that a reader of
// the setting never waits on a connection while the advisory lock is held.
func (s *Syncer) options(ctx context.Context) Options {
	o := Options{SplitProgrammes: s.ProgrammeSplitOff == nil || !s.ProgrammeSplitOff(ctx),
		FallbackNames: s.FallbackNamesOff == nil || !s.FallbackNamesOff(ctx)}
	if s.Model != nil && s.Model(ctx) == "groups" {
		o.CarryOnly, o.SplitLoopThrough = true, true
	}
	return o
}

// SyncResult summarises one Sync call.
type SyncResult struct {
	Created, Updated, Retired, Unchanged int
}

// Changed reports whether anything was written.
func (r SyncResult) Changed() bool { return r.Created+r.Updated+r.Retired > 0 }

type existing struct {
	id         string
	name       string
	nameSource string
	anchor     string
	channelID  string
	functions  []string
	members    map[string]string // entity id -> role, of this device's entities only
	// foreign is set for a service that also has members on other vDCMs: the
	// correlation engine owns its name, anchor and functions, and the Syncer
	// only maintains the members that lie on this vDCM.
	foreign bool
}

func anchorKey(vdcmID, anchor string) string { return vdcmID + ":" + anchor }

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

// Sync rebuilds the services of one vDCM. It matches the services it finds to
// the existing ones, first by anchor, then by the largest overlap of member
// entities, so that a rename or an added alternate input keeps the service
// (and with it its history). It writes nothing when nothing changed.
func (s *Syncer) Sync(ctx context.Context, vdcmID string) (SyncResult, error) {
	var res SyncResult
	opt := s.options(ctx)
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, AdvisoryLockKey); err != nil {
		return res, err
	}

	ents, dbID, err := loadEntities(ctx, tx, vdcmID)
	if err != nil {
		return res, err
	}
	edges, err := loadEdges(ctx, tx, vdcmID)
	if err != nil {
		return res, err
	}
	var joinSets [][]string
	if opt.SplitProgrammes {
		if opt.Overrides, err = loadProgrammeOverrides(ctx, tx, dbID); err != nil {
			return res, err
		}
		if joinSets, err = loadJoinSets(ctx, tx); err != nil {
			return res, err
		}
	}
	comps, verdicts := BuildDetailed(ents, edges, opt)
	// The name an operator gave to a one-programme override is the name of the service that holds its entities (the correlation engine
	// does the same on the services it forms across devices, correlation/overrides.go nameServices): the Syncer must not write the
	// automatic name over it.
	NameComponents(comps, opt.Overrides, verdicts)

	old, err := loadExisting(ctx, tx, vdcmID)
	if err != nil {
		return res, err
	}
	// Several stored services can carry one anchor: a service across vDCMs keeps the anchor the engine gave it after this
	// device's part split off as a service of its own. anchorMatch picks among them by content, never by the generated IDs.
	byAnchor := map[string][]*existing{}
	for _, e := range old {
		byAnchor[e.anchor] = append(byAnchor[e.anchor], e)
	}

	matched := map[*existing]bool{}
	match := make([]*existing, len(comps))
	if opt.CarryOnly {
		// A stored service built by the legacy model may hold the deliveries of several computed services (the
		// flip to groups splits it): it stays with the one it is, by delivery, name and anchor.
		for i, e := range voteByDelivery(vdcmID, comps, old, dbID) {
			match[i], matched[e] = e, true
		}
	}
	for i, c := range comps {
		if match[i] != nil {
			continue
		}
		if e := anchorMatch(byAnchor[anchorKey(vdcmID, c.Anchor)], c, matched, dbID); e != nil {
			match[i], matched[e] = e, true
		}
	}
	for i, c := range comps { // the rest: by overlap of member entities
		if match[i] != nil {
			continue
		}
		var best *existing
		bestN := 0
		for _, e := range old {
			if matched[e] {
				continue
			}
			n := 0
			for ref, role := range c.Members {
				if role == RoleLeg {
					continue // a leg is shared with the service it protects, so it proves nothing about identity
				}
				if _, ok := e.members[dbID[ref]]; ok {
					n++
				}
			}
			if n > bestN {
				best, bestN = e, n
			}
		}
		if best != nil {
			match[i], matched[best] = best, true
		}
	}

	// A component that no stored service matches may still be part of one: the correlation engine joins
	// services of one vDCM too (two services of a device that feed one multiplexer are one service), and the
	// joined service keeps the members of every component it joined. Such a component is not a new service.
	// Creating one for it, and trimming the joined service to the components it matched, would hand the
	// members to a new service that the engine merges back a moment later, on every sync.
	joined := make([]*existing, len(comps))
	extra := map[*existing]map[string]string{} // joined service -> members of the components it absorbed
	for i, c := range comps {
		if match[i] != nil {
			continue
		}
		var best *existing
		bestN := 0
		for _, e := range old { // sorted by anchor and ID: ties go to the first
			if !matched[e] {
				continue
			}
			if opt.CarryOnly && !e.foreign && splitsDelivery(c, e, dbID) {
				continue
			}
			n := 0
			for ref, role := range c.Members {
				if _, ok := e.members[dbID[ref]]; ok && isNode(ref.Kind) && role != RoleLeg {
					n++ // a shared transport stream proves nothing: several services use one
				}
			}
			if n > bestN {
				best, bestN = e, n
			}
		}
		if best == nil {
			continue
		}
		joined[i] = best
		if extra[best] == nil {
			extra[best] = map[string]string{}
		}
		for ref, role := range c.Members {
			if id, ok := dbID[ref]; ok {
				if cur, ok := extra[best][id]; ok {
					role = JoinRole(cur, role)
				}
				extra[best][id] = role
			}
		}
	}

	now := s.Clock.Now()
	var kept []string // the services that stay or are created: what a retired service may have been merged into
	for i, c := range comps {
		if joined[i] != nil {
			continue // its members are kept with the service it belongs to (below)
		}
		wantMembers := make(map[string]string, len(c.Members))
		for ref, role := range c.Members {
			if id, ok := dbID[ref]; ok {
				wantMembers[id] = role
			}
		}
		e := match[i]
		if e != nil {
			for id, role := range extra[e] {
				if cur, ok := wantMembers[id]; ok {
					role = JoinRole(cur, role) // as the engine joins roles: a carry role beats a leg
				}
				wantMembers[id] = role
			}
		}
		if e == nil {
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO service (name, anchor_key, channel_id, functions, health, health_since)
				VALUES ($1,$2,$3,$4,'UNKNOWN',$5) RETURNING id::text`,
				c.Name, anchorKey(vdcmID, c.Anchor), c.ChannelID, c.Functions, now).Scan(&id); err != nil {
				return res, fmt.Errorf("insert service: %w", err)
			}
			if err := writeMembers(ctx, tx, id, nil, wantMembers); err != nil {
				return res, err
			}
			// A component split off a stored service starts with the operator's tags of the services it takes
			// members from (tags.go).
			if parents := replacedIn(c, old, dbID); len(parents) > 0 {
				if _, err := CarryTags(ctx, tx, now, id, parents); err != nil {
					return res, err
				}
			}
			kept = append(kept, id)
			res.Created++
			continue
		}
		kept = append(kept, e.id)
		changed := false
		name := e.name
		if e.nameSource == "derived" {
			name = c.Name
		}
		// A service across devices, or one that joined several components, is named and anchored by the
		// correlation engine.
		owned := e.foreign || len(extra[e]) > 0
		if owned {
			name = e.name
		}
		if !owned && (name != e.name || anchorKey(vdcmID, c.Anchor) != e.anchor || c.ChannelID != e.channelID || !equalStrings(c.Functions, e.functions)) {
			if _, err := tx.Exec(ctx, `UPDATE service SET name=$2, anchor_key=$3, channel_id=$4, functions=$5 WHERE id = $1::uuid`,
				e.id, name, anchorKey(vdcmID, c.Anchor), c.ChannelID, c.Functions); err != nil {
				return res, err
			}
			changed = true
		}
		if memberChange, err := writeMembersIfChanged(ctx, tx, e, wantMembers); err != nil {
			return res, err
		} else if memberChange {
			changed = true
		}
		if changed {
			res.Updated++
		} else {
			res.Unchanged++
		}
	}
	forwarded := false // a retired service got a forward: its masks, silences and windows follow at the end
	for _, e := range old {
		if matched[e] {
			continue
		}
		if e.foreign {
			// The part of a service across vDCMs that lay here is gone; the
			// correlation engine decides what is left of it.
			if _, err := writeMembersIfChanged(ctx, tx, e, nil); err != nil {
				return res, err
			}
			continue
		}
		if operatorMerged(e, old, matched, joinSets) {
			// An operator's override (or its removal) puts this service together with a kept one. The correlation engine retires it with a
			// forward, so that its tags, masks, silences and windows follow; retiring it here would end it without one. Its members stay until then.
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE service SET retired_at=$2, health='UNKNOWN' WHERE id = $1::uuid`, e.id, now); err != nil {
			return res, err
		}
		// Its health history ends with it, as when the correlation engine retires a service (correlation/store.go). A health refresh
		// that opened an interval after this run took its time must not leave one that ends before it starts, hence GREATEST.
		if _, err := tx.Exec(ctx, `UPDATE state_interval SET to_at=GREATEST($2::timestamptz, from_at) WHERE subject_type='service' AND subject_id = $1::uuid AND to_at IS NULL`, e.id, now); err != nil {
			return res, err
		}
		// What the retired service had in members may now be one service with others (a re-union of the
		// components): that service takes its tags. The retired row keeps them.
		succ, err := ReplacedBy(ctx, tx, e.id, kept)
		if err != nil {
			return res, err
		}
		for _, to := range succ {
			if _, err := CarryTags(ctx, tx, now, to, []string{e.id}); err != nil {
				return res, err
			}
		}
		// Its members went to exactly one kept service: it was merged into it, as when the engine retires with a forward, so
		// what the operator attached to it (masks, silences, windows) follows below. Split over several, nothing says which
		// one an operator meant, and the rows stay where they are (the tags went to all of them).
		if len(succ) == 1 {
			if _, err := tx.Exec(ctx, `UPDATE service SET forwarded_to = $2::uuid WHERE id = $1::uuid`, e.id, succ[0]); err != nil {
				return res, err
			}
			forwarded = true
		}
		res.Retired++
	}
	if forwarded {
		if _, err := FollowForwards(ctx, tx, now); err != nil {
			return res, err
		}
	}
	return res, tx.Commit(ctx)
}

// anchorMatch picks, among the unmatched stored services that carry the anchor of a computed component, the one that is
// that component: the most members in common (legs left out, a leg is shared with the service it protects), then a
// service of this device over a service across vDCMs (whose part here may have split off), then the same name. Only a
// full tie falls to the stored order (anchor, ID), the last one, as the single-entry map did. With one candidate it is
// that candidate, as before.
func anchorMatch(cands []*existing, c Component, matched map[*existing]bool, dbID map[vdcm.Ref]string) *existing {
	var best *existing
	bestN := -1
	for _, e := range cands {
		if matched[e] {
			continue
		}
		n := 0
		for ref, role := range c.Members {
			if role == RoleLeg {
				continue
			}
			if _, ok := e.members[dbID[ref]]; ok {
				n++
			}
		}
		if best == nil || n > bestN || (n == bestN && !anchorPrefer(best, e, c)) {
			best, bestN = e, n
		}
	}
	return best
}

// anchorPrefer says whether a is a better owner of the component than b when both share as many members with it.
func anchorPrefer(a, b *existing, c Component) bool {
	if a.foreign != b.foreign {
		return !a.foreign
	}
	return a.name == c.Name && b.name != c.Name
}

// replacedIn lists the stored services of this device that hold members of a computed component that identify a
// service (nodes, no legs): the services the component is split off from, whose tags it starts with.
func replacedIn(c Component, old []*existing, dbID map[vdcm.Ref]string) []string {
	var out []string
	for _, e := range old {
		for ref, role := range c.Members {
			if !isNode(ref.Kind) || role == RoleLeg {
				continue
			}
			if r, ok := e.members[dbID[ref]]; ok && r != RoleLeg {
				out = append(out, e.id)
				break
			}
		}
	}
	return out
}

// isDeliveryRole says whether a member role is a delivery member: an output service, a decode output or the output
// TS of a loop-through service. It is the notion of internal/correlation/identity.go (not importable from here).
func isDeliveryRole(role string) bool {
	switch role {
	case RoleOutput, RoleDecodeOut, RoleOutputTS:
		return true
	}
	return false
}

// componentDelivery is the set of delivery members (entity ids) of a computed component.
func componentDelivery(c Component, dbID map[vdcm.Ref]string) map[string]bool {
	out := map[string]bool{}
	for ref, role := range c.Members {
		if id, ok := dbID[ref]; ok && isDeliveryRole(role) {
			out[id] = true
		}
	}
	return out
}

// storedDelivery is the set of delivery members (entity ids) of a stored service on this vDCM.
func storedDelivery(e *existing) map[string]bool {
	out := map[string]bool{}
	for id, role := range e.members {
		if isDeliveryRole(role) {
			out[id] = true
		}
	}
	return out
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// splitsDelivery is the groups-mode veto of the "joined component" pass, as WP8's Reconcile veto is for the engine:
// a computed component that delivers something of its own is not absorbed into a stored service that delivers
// something else under another name. The component is created as a service of its own, and the stored service
// keeps its id. A component with no delivery member, or one that delivers exactly what the stored service does, or
// the same name, is still absorbed. The veto is for a service of this device only: a service across devices
// (existing.foreign) is the correlation engine's, which splits it by delivery in its own run (Reconcile). A split here
// would hand the component to a new row that the engine merges back on the next run, an id that lives for seconds on
// every inventory (docs/REDUNDANCY_DELTAS.md, "Churn of a joined service").
func splitsDelivery(c Component, e *existing, dbID map[vdcm.Ref]string) bool {
	cd := componentDelivery(c, dbID)
	if len(cd) == 0 || c.Name == e.name {
		return false
	}
	ed := storedDelivery(e)
	return len(ed) > 0 && !sameSet(cd, ed)
}

// voteByDelivery matches stored services that hold delivery members to computed components, like Reconcile's
// delivery votes: each stored service votes for the component that holds the most of its delivery members, then
// the one with the same name, then the same anchor, then the lower anchor (comps are sorted by anchor). A component
// takes the vote of the stored service that holds most of its delivery, then the same name, then the same anchor.
// Stored services without delivery members, and components nobody votes for, are matched by the usual passes.
func voteByDelivery(vdcmID string, comps []Component, old []*existing, dbID map[vdcm.Ref]string) map[int]*existing {
	type vote struct {
		e                *existing
		n                int
		sameName, sameAn bool
	}
	better := func(a, b vote) bool { // a beats b
		if a.n != b.n {
			return a.n > b.n
		}
		if a.sameName != b.sameName {
			return a.sameName
		}
		return a.sameAn && !b.sameAn
	}
	cd := make([]map[string]bool, len(comps))
	for i, c := range comps {
		cd[i] = componentDelivery(c, dbID)
	}
	votes := map[int]vote{}
	for _, e := range old {
		ed := storedDelivery(e)
		if len(ed) == 0 {
			continue
		}
		best, bestV := -1, vote{}
		for i, c := range comps {
			n := 0
			for id := range cd[i] {
				if ed[id] {
					n++
				}
			}
			if n == 0 {
				continue
			}
			v := vote{e: e, n: n, sameName: c.Name == e.name, sameAn: anchorKey(vdcmID, c.Anchor) == e.anchor}
			if best < 0 || better(v, bestV) {
				best, bestV = i, v
			}
		}
		if best < 0 {
			continue
		}
		if cur, ok := votes[best]; !ok || better(bestV, cur) {
			votes[best] = bestV
		}
	}
	out := map[int]*existing{}
	for i, v := range votes {
		out[i] = v.e
	}
	return out
}

func loadEntities(ctx context.Context, tx pgx.Tx, vdcmID string) ([]vdcm.Entity, map[vdcm.Ref]string, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, kind, native_id, sw_ref, name, protocol, attrs FROM entity
		WHERE vdcm_id = $1::uuid AND removed_at IS NULL ORDER BY kind, native_id`, vdcmID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ents []vdcm.Entity
	ids := map[vdcm.Ref]string{}
	for rows.Next() {
		var id, kind string
		var e vdcm.Entity
		var attrs []byte
		if err := rows.Scan(&id, &kind, &e.NativeID, &e.SwRef, &e.Name, &e.Protocol, &attrs); err != nil {
			return nil, nil, err
		}
		e.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &e.Attrs)
		ents = append(ents, e)
		ids[e.Ref()] = id
	}
	return ents, ids, rows.Err()
}

// loadProgrammeOverrides reads the operator's programme overrides (oldest first) with the entities that lie on this vDCM (ids maps the refs of
// its entities to their IDs). The correlation engine reads the same rows (correlation.programmeOverridesOf), so that the two writers of the
// single-device services agree.
func loadProgrammeOverrides(ctx context.Context, tx pgx.Tx, ids map[vdcm.Ref]string) ([]ProgrammeOverride, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, type, entity_ids::text[], coalesce(service_name, '') FROM correlation_override WHERE type IN ($1,$2) ORDER BY created_at, id`,
		OverrideDifferent, OverrideOne)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refOf := make(map[string]vdcm.Ref, len(ids))
	for r, id := range ids {
		refOf[id] = r
	}
	var out []ProgrammeOverride
	for rows.Next() {
		var o ProgrammeOverride
		var eids []string
		if err := rows.Scan(&o.ID, &o.Kind, &eids, &o.Name); err != nil {
			return nil, err
		}
		for _, id := range eids {
			if r, ok := refOf[id]; ok {
				o.Refs = append(o.Refs, r)
			}
		}
		if len(o.Refs) > 0 {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

// loadJoinSets reads the entity sets of the overrides that put entities in one programme or have just released them (JoinKinds).
func loadJoinSets(ctx context.Context, tx pgx.Tx) ([][]string, error) {
	rows, err := tx.Query(ctx, `SELECT entity_ids::text[] FROM correlation_override WHERE type = ANY($1::text[]) ORDER BY created_at, id`, JoinKinds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		var ids []string
		if err := rows.Scan(&ids); err != nil {
			return nil, err
		}
		out = append(out, ids)
	}
	return out, rows.Err()
}

// operatorMerged reports whether an unmatched stored service e shares an entity set of an operator's override with a service that stays.
func operatorMerged(e *existing, old []*existing, matched map[*existing]bool, sets [][]string) bool {
	for _, set := range sets {
		mine := false
		for _, id := range set {
			if _, ok := e.members[id]; ok {
				mine = true
				break
			}
		}
		if !mine {
			continue
		}
		for _, o := range old {
			if o == e || !matched[o] {
				continue
			}
			for _, id := range set {
				if _, ok := o.members[id]; ok {
					return true
				}
			}
		}
	}
	return false
}

func loadEdges(ctx context.Context, tx pgx.Tx, vdcmID string) ([]vdcm.Edge, error) {
	rows, err := tx.Query(ctx, `SELECT f.kind, f.native_id, t.kind, t.native_id, e.kind FROM entity_edge e
		JOIN entity f ON f.id=e.from_entity JOIN entity t ON t.id=e.to_entity
		WHERE f.vdcm_id = $1::uuid AND f.removed_at IS NULL AND t.removed_at IS NULL`, vdcmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []vdcm.Edge
	for rows.Next() {
		var fk, tk, ek string
		var e vdcm.Edge
		if err := rows.Scan(&fk, &e.From.NativeID, &tk, &e.To.NativeID, &ek); err != nil {
			return nil, err
		}
		e.From.Kind, e.To.Kind, e.Kind = vdcm.Kind(fk), vdcm.Kind(tk), vdcm.EdgeKind(ek)
		out = append(out, e)
	}
	return out, rows.Err()
}

// loadExisting reads the services of a vDCM with their members. Receive-only inputs (role "receiver", added by
// the correlation engine to the service that feeds them) are left out on purpose: they are not the Syncer's to
// match on or to delete, and a receiver on another vDCM must not make the service "foreign" here.
func loadExisting(ctx context.Context, tx pgx.Tx, vdcmID string) ([]*existing, error) {
	rows, err := tx.Query(ctx, `SELECT s.id::text, s.name, s.name_source, s.anchor_key, s.channel_id, s.functions FROM service s
		WHERE s.retired_at IS NULL AND (s.anchor_key LIKE $1 OR EXISTS (
		  SELECT 1 FROM service_member m JOIN entity e ON e.id=m.entity_id
		  WHERE m.service_id=s.id AND e.vdcm_id = $2::uuid AND m.role <> '`+RoleReceiver+`'))
		ORDER BY s.anchor_key, s.id`, vdcmID+":%", vdcmID)
	if err != nil {
		return nil, err
	}
	var out []*existing
	byID := map[string]*existing{}
	var ids []string
	for rows.Next() {
		e := &existing{members: map[string]string{}}
		if err := rows.Scan(&e.id, &e.name, &e.nameSource, &e.anchor, &e.channelID, &e.functions); err != nil {
			rows.Close()
			return nil, err
		}
		sort.Strings(e.functions)
		out = append(out, e)
		byID[e.id] = e
		ids = append(ids, e.id)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return out, err
	}
	mrows, err := tx.Query(ctx, `SELECT m.service_id::text, m.entity_id::text, m.role, e.vdcm_id = $2::uuid
		FROM service_member m JOIN entity e ON e.id=m.entity_id
		WHERE m.service_id = ANY($1::uuid[]) AND m.role <> '`+RoleReceiver+`'`, ids, vdcmID)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var sid, eid, role string
		var local bool
		if err := mrows.Scan(&sid, &eid, &role, &local); err != nil {
			return nil, err
		}
		if local {
			byID[sid].members[eid] = role
		} else {
			byID[sid].foreign = true
		}
	}
	return out, mrows.Err()
}

func writeMembers(ctx context.Context, tx pgx.Tx, serviceID string, have, want map[string]string) error {
	b := &pgx.Batch{}
	for id, role := range want {
		if r, ok := have[id]; ok && r == role {
			continue
		}
		b.Queue(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)
			ON CONFLICT (service_id, entity_id) DO UPDATE SET role=EXCLUDED.role`, serviceID, id, role)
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

func writeMembersIfChanged(ctx context.Context, tx pgx.Tx, e *existing, want map[string]string) (bool, error) {
	same := len(e.members) == len(want)
	if same {
		for id, role := range want {
			if r, ok := e.members[id]; !ok || r != role {
				same = false
				break
			}
		}
	}
	if same {
		return false, nil
	}
	return true, writeMembers(ctx, tx, e.id, e.members, want)
}
