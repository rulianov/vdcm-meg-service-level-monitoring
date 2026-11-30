package incident

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
)

// The redundancy groups in the alarm engine (docs/REDUNDANCY_REBUILD.md C WP6, docs/REDUNDANCY_DELTAS.md 2.2 and 6.3).
// Everything here runs only in model "groups" (Engine.Model); with Model nil, or any other model, none of it is
// reached and the engine is what it was before the rebuild.
//
//   - Position.Impact: an alarm on the endpoint of a leg of a group the service holds gets redgroup.LegImpact of the
//     live group state, instead of the active/standby rule of the stored path.
//   - service.protected: the path's own reasons without the backup-input ones, or any group that is Protected (and
//     not switched).
//   - incident_path_state: the state of the service's path at the open and at the resolve of an incident.
//
// With no redundancy_group row at all every one of them falls back to today's rule (fail safe).

// FactsFunc reads the live facts of groups for redgroup.Evaluate. It is the type of path.Store.Facts: the wiring gives
// the engine and the path store one implementation (redundancy.LoadGroupFacts), so the state an alarm's impact is read
// from and the state the served path shows are the same.
type FactsFunc = path.FactsFunc

// PathCurrentFunc returns the current path of a service (path.Store.Current). The engine takes the state snapshot of an
// incident from it.
type PathCurrentFunc func(ctx context.Context, serviceID string) (path.Stored, error)

// groupsMode reports whether the engine runs the groups model now.
func (e *Engine) groupsMode(ctx context.Context) bool {
	return e.Model != nil && e.Model(ctx) == appsettings.ModelGroups
}

// impactRank orders the impacts of a group leg: service, then redundancy, then none.
func impactRank(im string) int {
	switch im {
	case ImpactService:
		return 3
	case ImpactRedundancy:
		return 2
	case ImpactNone:
		return 1
	}
	return 0
}

// groupImpacts is the pure part of the leg impact. It returns, by (alarmed entity, service), the impact an alarm on the
// entity has for the service through the groups the service holds:
//
//   - a group is held by the services that hold its owner entity as a carry member (owners: owner entity -> services);
//   - a leg stands for its endpoint entity, and for the entity that contains it (a source holds the input services that
//     are legs: an alarm on the source, a TS loss, is an alarm on its legs; parents: child entity -> alarmed parents);
//     a virtual leg has no entity and stands for nothing;
//   - the entity must be a member of the service (memberOf), or the service has no position for it at all;
//   - the impact is redgroup.LegImpact(group, state, leg); an entity that is a leg of several groups of one service
//     (or twice in one) gets the strongest: service over redundancy over none.
//
// A group with no state is left out: its entities keep today's rule. An entity that is not a leg of a group the
// service holds is not in the result.
func groupImpacts(groups []redgroup.Group, states map[string]redgroup.GroupState, owners map[string][]string,
	alarmed map[string]bool, parents map[string][]string, memberOf map[string][]string) map[[2]string]string {
	out := map[[2]string]string{}
	for _, g := range groups {
		st, ok := states[g.ID]
		if !ok {
			continue
		}
		svcs := owners[g.OwnerEntityID]
		if len(svcs) == 0 {
			continue
		}
		for pos, leg := range g.Legs {
			if leg.EntityID == "" {
				continue
			}
			var ents []string
			if alarmed[leg.EntityID] {
				ents = append(ents, leg.EntityID)
			}
			ents = append(ents, parents[leg.EntityID]...)
			if len(ents) == 0 {
				continue
			}
			im := string(redgroup.LegImpact(g, st, pos))
			for _, en := range ents {
				for _, sv := range svcs {
					if !hasService(memberOf[en], sv) {
						continue
					}
					k := [2]string{en, sv}
					if impactRank(im) > impactRank(out[k]) {
						out[k] = im
					}
				}
			}
		}
	}
	return out
}

// groupStates evaluates the groups over their live facts. A group the facts loader has no entry for gets no state.
func (e *Engine) groupStates(ctx context.Context, q path.Queryer, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupState, error) {
	if e.Facts == nil {
		return nil, fmt.Errorf("the engine runs the groups model but has no Facts loader (Engine.Facts)")
	}
	facts, err := e.Facts(ctx, q, groups, now)
	if err != nil {
		return nil, err
	}
	states := make(map[string]redgroup.GroupState, len(facts))
	for id, f := range facts {
		if !f.Group.Level.Evaluated() {
			continue // an input_url group has no state: the entities of its legs keep today's rule
		}
		states[id] = redgroup.Evaluate(f)
	}
	return states, nil
}

// ownerServices returns, by owner entity, the live services that hold it as a carry member (not a receive-only input,
// not a leg: a leg of another service's group does not hold that group).
func ownerServices(ctx context.Context, tx pgx.Tx, owners []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(owners) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT m.entity_id::text, m.service_id::text FROM service_member m
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
		WHERE m.entity_id = ANY($1::uuid[]) AND m.role NOT IN ('receiver','leg') ORDER BY 1, 2`, owners)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var en, sv string
		if err := rows.Scan(&en, &sv); err != nil {
			return nil, err
		}
		out[en] = append(out[en], sv)
	}
	return out, rows.Err()
}

// legImpacts reads, for the alarmed entities ents and their memberships, the impact the redundancy groups give them
// (groupImpacts). It returns nil when there is nothing to say: no group has a leg on an alarmed entity (the groups
// model with no redundancy_group row is today's rule), or the groups cannot be evaluated this cycle (logged: the
// entities keep today's rule for the cycle rather than failing the whole engine).
func (e *Engine) legImpacts(ctx context.Context, tx pgx.Tx, ents []string, memberOf map[string][]string, now time.Time) map[[2]string]string {
	// A savepoint: a failed query must not abort the transaction of the cycle.
	sp, err := tx.Begin(ctx)
	if err != nil {
		e.warnGroups(now, err)
		return nil
	}
	impacts, err := e.legImpactsErr(ctx, sp, ents, memberOf, now)
	if err != nil {
		_ = sp.Rollback(ctx)
		e.warnGroups(now, err)
		return nil
	}
	if err := sp.Commit(ctx); err != nil {
		e.warnGroups(now, err)
		return nil
	}
	return impacts
}

// warnGroups logs a failure of the group evaluation, at most once a minute (the engine runs every 3 s).
func (e *Engine) warnGroups(now time.Time, err error) {
	if !e.lastGroupWarn.IsZero() && now.Sub(e.lastGroupWarn) < time.Minute {
		return
	}
	e.lastGroupWarn = now
	e.log().Warn("redundancy groups for the impact of alarms: the entities keep the rule of the path", "error", err.Error())
}

func (e *Engine) legImpactsErr(ctx context.Context, tx pgx.Tx, ents []string, memberOf map[string][]string, now time.Time) (map[[2]string]string, error) {
	if len(ents) == 0 {
		return nil, nil
	}
	// The input services an alarmed source contains: the alarm on the source is an alarm on the legs it holds.
	rows, err := tx.Query(ctx, `SELECT from_entity::text, to_entity::text FROM entity_edge WHERE kind = 'contains' AND from_entity = ANY($1::uuid[])`, ents)
	if err != nil {
		return nil, err
	}
	parents := map[string][]string{} // child -> alarmed parents
	lookup := append([]string(nil), ents...)
	for rows.Next() {
		var parent, child string
		if err := rows.Scan(&parent, &child); err != nil {
			rows.Close()
			return nil, err
		}
		parents[child] = append(parents[child], parent)
		lookup = append(lookup, child)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	groups, err := redstore.Load(ctx, tx, redstore.Filter{LegEntityIDs: lookup})
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, nil
	}
	var ownerIDs []string
	seen := map[string]bool{}
	for _, g := range groups {
		if !seen[g.OwnerEntityID] {
			seen[g.OwnerEntityID] = true
			ownerIDs = append(ownerIDs, g.OwnerEntityID)
		}
	}
	owners, err := ownerServices(ctx, tx, ownerIDs)
	if err != nil {
		return nil, err
	}
	states, err := e.groupStates(ctx, tx, groups, now)
	if err != nil {
		return nil, err
	}
	alarmed := map[string]bool{}
	for _, en := range ents {
		alarmed[en] = true
	}
	return groupImpacts(groups, states, owners, alarmed, parents, memberOf), nil
}

// protectedServices returns the ids of the services that hold a group that makes them protected: the group is
// Protected (the carrying leg is a backup the owner rules call abnormal, or no healthy standby is left) and is not a
// switched one (an alternate on air is program switching, never protection). ok is false when no group is stored at all:
// the caller then keeps today's rule, backup inputs included.
func (e *Engine) protectedServices(ctx context.Context, now time.Time) (ids []string, ok bool, err error) {
	groups, err := redstore.Load(ctx, e.Pool, redstore.Filter{})
	if err != nil {
		return nil, false, err
	}
	if len(groups) == 0 {
		return nil, false, nil
	}
	states, err := e.groupStates(ctx, e.Pool, groups, now)
	if err != nil {
		return nil, true, err
	}
	var ownerIDs []string
	seen := map[string]bool{}
	for _, g := range groups {
		if st, has := states[g.ID]; has && groupProtects(st) && !seen[g.OwnerEntityID] {
			seen[g.OwnerEntityID] = true
			ownerIDs = append(ownerIDs, g.OwnerEntityID)
		}
	}
	if len(ownerIDs) == 0 {
		return nil, true, nil
	}
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return nil, true, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	owners, err := ownerServices(ctx, tx, ownerIDs)
	if err != nil {
		return nil, true, err
	}
	set := map[string]bool{}
	for _, g := range groups {
		if st, has := states[g.ID]; has && groupProtects(st) {
			for _, sv := range owners[g.OwnerEntityID] {
				set[sv] = true
			}
		}
	}
	for sv := range set {
		ids = append(ids, sv)
	}
	sort.Strings(ids)
	return ids, true, nil
}

// groupProtects: the state makes the service protected. A switched group never does.
func groupProtects(st redgroup.GroupState) bool {
	return st.Protected && !st.Switched && st.State != redgroup.StateSwitched
}

// refreshProtectedGroups is refreshProtected in model groups: a service is protected when the path says so by its
// backup-leg hops (the rule of the mode, without the backup-input reasons, which the groups decide) or when any group it
// holds is Protected. The mode off protects nothing. With no group stored it is the rule of the legacy model.
func (e *Engine) refreshProtectedGroups(ctx context.Context, mode string) error {
	now := e.Clock.Now()
	opts := path.ProtectionOpts{SkipInputs: true}
	jp := path.ProtectedJSONPathOpts(mode, opts)
	if jp == "" {
		_, err := e.Pool.Exec(ctx, `UPDATE service SET protected = false WHERE protected AND retired_at IS NULL`)
		return err
	}
	ids, have, err := e.protectedServices(ctx, now)
	if err != nil {
		return fmt.Errorf("protection of the redundancy groups: %w", err)
	}
	if !have {
		jp = path.ProtectedJSONPath(mode)
	}
	if ids == nil {
		ids = []string{}
	}
	_, err = e.Pool.Exec(ctx, `
		UPDATE service s SET protected = x.prot
		FROM (
		  SELECT s2.id, coalesce(jsonb_path_exists(p.graph, $1::jsonpath), false) OR s2.id::text = ANY($2::text[]) AS prot
		  FROM service s2
		  LEFT JOIN LATERAL (SELECT graph FROM service_path WHERE service_id = s2.id ORDER BY version DESC LIMIT 1) p ON true
		  WHERE s2.retired_at IS NULL
		) x
		WHERE s.id = x.id AND s.protected IS DISTINCT FROM x.prot`, jp, ids)
	return err
}

// Snapshots of the path state of an incident (table incident_path_state).
const (
	snapshotOpen     = "open"
	snapshotResolved = "resolved"
)

// pathJob is one snapshot to take after the cycle's transaction has committed.
type pathJob struct{ incident, service, kind string }

// queuePathStates notes the snapshots a cycle owes: the services of an incident that opened, the open services of an
// incident that ended. Nothing in model other than groups, or without a path source.
func (e *Engine) queuePathStates(ctx context.Context, snap *snapshot, incident, kind string, services []string) {
	if e.PathCurrent == nil || !e.groupsMode(ctx) {
		return
	}
	for _, s := range services {
		snap.jobs = append(snap.jobs, pathJob{incident: incident, service: s, kind: kind})
	}
}

// writePathStates takes the snapshots queued by the cycle: the state of the service's current path (path.SnapshotState
// of the graph the path store serves, stamped with its version) goes to incident_path_state. It runs after the commit
// (the incident row must exist) and is best effort: a failure is logged and never blocks the incident. An 'open'
// snapshot is written once; a 'resolved' one replaces an earlier one.
func (e *Engine) writePathStates(ctx context.Context, jobs []pathJob) {
	cache := map[string]*path.StateSnapshot{}
	for _, j := range jobs {
		snap, done := cache[j.service]
		if !done {
			st, err := e.PathCurrent(ctx, j.service)
			if err != nil || st.Version == 0 {
				if err != nil && ctx.Err() == nil && !errors.Is(err, path.ErrNoService) && !errors.Is(err, path.ErrNoVersion) {
					e.log().Warn("the path state of an incident", "service", j.service, "error", err.Error())
				}
				cache[j.service] = nil
				continue
			}
			s := path.SnapshotState(st.Graph)
			s.Version = st.Version
			snap = &s
			cache[j.service] = snap
		}
		if snap == nil {
			continue
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			e.log().Warn("the path state of an incident", "service", j.service, "error", err.Error())
			continue
		}
		q := `INSERT INTO incident_path_state (incident_id, service_id, kind, path_version, state) VALUES ($1::uuid,$2::uuid,$3,$4,$5::jsonb)
			ON CONFLICT (incident_id, service_id, kind) DO NOTHING`
		if j.kind == snapshotResolved {
			q = `INSERT INTO incident_path_state (incident_id, service_id, kind, path_version, state) VALUES ($1::uuid,$2::uuid,$3,$4,$5::jsonb)
				ON CONFLICT (incident_id, service_id, kind) DO UPDATE SET path_version = EXCLUDED.path_version, state = EXCLUDED.state, taken_at = now()`
		}
		if _, err := e.Pool.Exec(ctx, q, j.incident, j.service, j.kind, snap.Version, raw); err != nil && ctx.Err() == nil {
			e.log().Warn("writing the path state of an incident", "incident", j.incident, "service", j.service, "error", err.Error())
		}
	}
}
