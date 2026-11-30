package incident

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/service"
)

// ghostGrace is how long a cleared alarm keeps its place in its incident, so
// that the alarms it explained can follow (docs/ARCHITECTURE.md §8.4 step 6).
const ghostGrace = 10 * time.Second

// ghostLookback bounds how long before the grace window a cleared alarm's condition can have ended and the alarm
// still count as a ghost: the clear is declared when the clear soak (or a flap hold-down) has run out, so state_since
// trails cleared_at by about that long. A day is far beyond any soak an operator would configure, and it is what lets
// the query use the index on cleared_at instead of reading every alarm ever stored.
const ghostLookback = 24 * time.Hour

// stored is the part of an alarm row the engine compares against.
type stored struct {
	impact, role, incidentID, rootID string
}

// snapshot is what one cycle reads.
type snapshot struct {
	in     Input
	stored map[string]stored
	// current impact rows by alarm
	impacts map[string]map[string]string
	// current incident_alarm and incident_service rows by incident
	members  map[string]map[string]string // incident -> alarm -> role
	services map[string]map[string]string // incident -> service -> impact
	byID     map[string]*Alarm
	entities map[string]string // entity -> its label for event texts is not needed; kept for the root entity id
	// derived marks the (entity or device, service) pairs that exist only because the service is on air with a backup
	// service (backup.go, derivedKey): apply writes a 'bound' alarm event when such a service is added to an open alarm.
	derived map[[2]string]bool
	// jobs are the incident_path_state snapshots this cycle owes (groups.go): taken after the commit.
	jobs []pathJob
}

// edge kinds along which a fault travels from the parent to the child.
// "packages" runs the other way (packager -> the output TS it reads).
const flowKinds = `('contains','routes','processes','ts_routes')`

func (e *Engine) snapshot(ctx context.Context, tx pgx.Tx, now time.Time) (*snapshot, error) {
	snap := &snapshot{
		in:       Input{Window: e.Window, ConnectivityThreshold: e.ConnectivityThreshold, Upstream: map[string][]Upstream{}, Positions: map[string][]Position{}, VDCMServices: map[string][]string{}, VDCMReceivers: map[string][]string{}},
		stored:   map[string]stored{},
		impacts:  map[string]map[string]string{},
		members:  map[string]map[string]string{},
		services: map[string]map[string]string{},
		byID:     map[string]*Alarm{},
		derived:  map[[2]string]bool{},
	}
	// Two branches instead of one OR: the live alarms come from the partial index of the non-cleared ones, and the
	// recently cleared ones (still held in their incident) from the index on cleared_at, bounded by ghostLookback.
	// Without the bound the OR reads the whole alarm table, which is millions of rows once history has built up.
	rows, err := tx.Query(ctx, `SELECT id, vdcm_id, entity_id, name, category, severity, state, origin, opened_at, ghost, incident_id, impact, role, root_alarm_id FROM (
		SELECT a.id::text AS id, a.vdcm_id::text AS vdcm_id, coalesce(a.entity_id::text,'') AS entity_id, a.name, a.category, a.severity, a.state,
		       a.origin, a.opened_at, false AS ghost, coalesce(a.incident_id::text,'') AS incident_id, a.impact, a.role, coalesce(a.root_alarm_id::text,'') AS root_alarm_id
		FROM alarm a WHERE a.state IN ('open','flapping','clearing')
		UNION ALL
		SELECT a.id::text, a.vdcm_id::text, coalesce(a.entity_id::text,''), a.name, a.category, a.severity, a.state,
		       a.origin, a.opened_at, true, coalesce(a.incident_id::text,''), a.impact, a.role, coalesce(a.root_alarm_id::text,'')
		FROM alarm a
		WHERE a.state = 'cleared' AND NOT a.suppressed AND a.incident_id IS NOT NULL
		  AND a.cleared_at > $2 AND coalesce(a.state_since, a.cleared_at) > $1
	) x ORDER BY id`, // id order, as the ingestion locks its rows: the two cannot deadlock
		now.Add(-ghostGrace), now.Add(-ghostGrace-ghostLookback))
	if err != nil {
		return nil, fmt.Errorf("load alarms: %w", err)
	}
	for rows.Next() {
		var a Alarm
		var st stored
		if err := rows.Scan(&a.ID, &a.VDCMID, &a.EntityID, &a.Name, &a.Category, &a.Severity, &a.State, &a.Origin, &a.OpenedAt,
			&a.Ghost, &a.IncidentID, &st.impact, &st.role, &st.rootID); err != nil {
			rows.Close()
			return nil, err
		}
		st.incidentID = a.IncidentID
		snap.in.Alarms = append(snap.in.Alarms, a)
		snap.stored[a.ID] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range snap.in.Alarms {
		snap.byID[snap.in.Alarms[i].ID] = &snap.in.Alarms[i]
	}

	rows, err = tx.Query(ctx, `SELECT i.id::text, coalesce(i.root_alarm_id::text,''), i.kind, i.opened_at, coalesce(i.peak_severity, i.severity),
		(SELECT count(*) FROM incident_service s WHERE s.incident_id = i.id AND s.until IS NULL),
		i.state = 'acknowledged', i.ack_stale, i.title, i.severity, i.flapping
		FROM incident i WHERE i.state <> 'resolved'`)
	if err != nil {
		return nil, fmt.Errorf("load incidents: %w", err)
	}
	var open []string
	for rows.Next() {
		var x Existing
		if err := rows.Scan(&x.ID, &x.RootAlarmID, &x.Kind, &x.OpenedAt, &x.PeakSeverity, &x.ServiceCount, &x.Acknowledged, &x.AckStale, &x.Title, &x.Severity, &x.Flapping); err != nil {
			rows.Close()
			return nil, err
		}
		snap.in.Incidents = append(snap.in.Incidents, x)
		open = append(open, x.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(open) > 0 {
		if err := e.loadMembership(ctx, tx, snap, open); err != nil {
			return nil, err
		}
	}

	var ents, vdcms []string
	seenE, seenV := map[string]bool{}, map[string]bool{}
	for _, a := range snap.in.Alarms {
		if a.EntityID != "" && !seenE[a.EntityID] {
			seenE[a.EntityID] = true
			ents = append(ents, a.EntityID)
		}
		if a.EntityID == "" && a.Origin == "monitor" && vdcmLevelName(a.Name) && !seenV[a.VDCMID] {
			seenV[a.VDCMID] = true
			vdcms = append(vdcms, a.VDCMID)
		}
	}
	rels, err := e.activeRelations(ctx, tx, now)
	if err != nil {
		return nil, fmt.Errorf("load backup relations: %w", err)
	}
	if err := e.loadTopology(ctx, tx, snap, ents, rels); err != nil {
		return nil, err
	}
	if len(vdcms) > 0 {
		// live: the service has a member on the vDCM that is not a receive-only input.
		rows, err = tx.Query(ctx, `SELECT en.vdcm_id::text, m.service_id::text, bool_or(m.role <> '`+service.RoleReceiver+`')
			FROM service_member m
			JOIN entity en ON en.id = m.entity_id JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
			WHERE en.vdcm_id = ANY($1::uuid[]) GROUP BY 1, 2`, vdcms)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var v, s string
			var live bool
			if err := rows.Scan(&v, &s, &live); err != nil {
				rows.Close()
				return nil, err
			}
			if live {
				snap.in.VDCMServices[v] = append(snap.in.VDCMServices[v], s)
			} else {
				snap.in.VDCMReceivers[v] = append(snap.in.VDCMReceivers[v], s)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		// A device in the chain of an active backup service also hits the main service (backup.go).
		if err := e.deriveDevices(ctx, tx, snap, rels); err != nil {
			return nil, err
		}
	}

	if len(snap.in.Alarms) > 0 {
		ids := make([]string, len(snap.in.Alarms))
		for i, a := range snap.in.Alarms {
			ids[i] = a.ID
		}
		rows, err = tx.Query(ctx, `SELECT alarm_id::text, service_id::text, impact FROM alarm_impact WHERE alarm_id = ANY($1::uuid[])`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a, s, im string
			if err := rows.Scan(&a, &s, &im); err != nil {
				rows.Close()
				return nil, err
			}
			if snap.impacts[a] == nil {
				snap.impacts[a] = map[string]string{}
			}
			snap.impacts[a][s] = im
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return snap, nil
}

func (e *Engine) loadMembership(ctx context.Context, tx pgx.Tx, snap *snapshot, open []string) error {
	rows, err := tx.Query(ctx, `SELECT incident_id::text, alarm_id::text, role FROM incident_alarm WHERE removed_at IS NULL AND incident_id = ANY($1::uuid[])`, open)
	if err != nil {
		return err
	}
	for rows.Next() {
		var i, a, r string
		if err := rows.Scan(&i, &a, &r); err != nil {
			rows.Close()
			return err
		}
		if snap.members[i] == nil {
			snap.members[i] = map[string]string{}
		}
		snap.members[i][a] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT incident_id::text, service_id::text, impact FROM incident_service WHERE until IS NULL AND incident_id = ANY($1::uuid[])`, open)
	if err != nil {
		return err
	}
	for rows.Next() {
		var i, s, im string
		if err := rows.Scan(&i, &s, &im); err != nil {
			rows.Close()
			return err
		}
		if snap.services[i] == nil {
			snap.services[i] = map[string]string{}
		}
		snap.services[i][s] = im
	}
	rows.Close()
	return rows.Err()
}

// loadTopology reads, for the entities that carry alarms: the services they
// belong to and whether they are on the active path of each, and the entities
// upstream of them. rels are the backup relations that count as active: the
// alarmed entities of their backup chain get the main service as one more position.
func (e *Engine) loadTopology(ctx context.Context, tx pgx.Tx, snap *snapshot, ents []string, rels []service.BackupRelation) error {
	if len(ents) == 0 {
		return nil
	}
	// Services of the entities.
	rows, err := tx.Query(ctx, `SELECT m.entity_id::text, m.service_id::text, m.role FROM service_member m
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL WHERE m.entity_id = ANY($1::uuid[]) ORDER BY 1, 2`, ents)
	if err != nil {
		return err
	}
	memberOf := map[string][]string{}
	receiverOf := map[[2]string]bool{} // entity, service: a receive-only input
	svcSet := map[string]bool{}
	for rows.Next() {
		var en, sv, role string
		if err := rows.Scan(&en, &sv, &role); err != nil {
			rows.Close()
			return err
		}
		memberOf[en] = append(memberOf[en], sv)
		svcSet[sv] = true
		if role == service.RoleReceiver {
			receiverOf[[2]string{en, sv}] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ids := make([]string, 0, len(svcSet))
	for s := range svcSet {
		ids = append(ids, s)
	}
	graphs, err := loadGraphs(ctx, tx, ids)
	if err != nil {
		return err
	}
	vdcmOfAlarm := map[string]string{}
	for _, a := range snap.in.Alarms {
		if a.EntityID != "" {
			vdcmOfAlarm[a.EntityID] = a.VDCMID
		}
	}
	// Model groups: an alarm on the endpoint of a leg of a group the service holds has the impact of the leg
	// (redgroup.LegImpact); every other entity keeps the rule of the path below.
	var legImpact map[[2]string]string
	if e.groupsMode(ctx) {
		legImpact = e.legImpacts(ctx, tx, ents, memberOf, e.Clock.Now())
	}
	for _, en := range ents {
		for _, sv := range memberOf[en] {
			active := true
			if g := graphs[sv]; g != nil {
				active = ActiveInGraph(g, en, vdcmOfAlarm[en])
			}
			snap.in.Positions[en] = append(snap.in.Positions[en], Position{ServiceID: sv, Active: active, Receiver: receiverOf[[2]string{en, sv}], Impact: legImpact[[2]string{en, sv}]})
		}
	}

	if len(rels) > 0 {
		for en, ps := range derivedPositions(rels, ents, memberOf, receiverOf, graphs, vdcmOfAlarm) {
			for _, p := range ps {
				snap.in.Positions[en] = append(snap.in.Positions[en], p)
				snap.derived[derivedKey(en, "", p.ServiceID)] = true
			}
		}
	}

	// Upstream entities: load the predecessors of the alarmed entities, then of
	// theirs, level by level, and walk each alarmed entity through them.
	pred := map[string][]string{}
	loaded := map[string]bool{}
	frontier := ents
	for level := 0; level < maxUpstreamDepth && len(frontier) > 0; level++ {
		for _, f := range frontier {
			loaded[f] = true
		}
		rows, err = tx.Query(ctx, `
			SELECT to_entity::text, from_entity::text FROM entity_edge WHERE to_entity = ANY($1::uuid[]) AND kind IN `+flowKinds+`
			UNION
			SELECT from_entity::text, to_entity::text FROM entity_edge WHERE from_entity = ANY($1::uuid[]) AND kind = 'packages'
			UNION
			SELECT to_entity::text, from_entity::text FROM link WHERE to_entity = ANY($1::uuid[]) AND status IN ('auto','pinned')`, frontier)
		if err != nil {
			return err
		}
		var next []string
		for rows.Next() {
			var child, parent string
			if err := rows.Scan(&child, &parent); err != nil {
				rows.Close()
				return err
			}
			pred[child] = append(pred[child], parent)
			if !loaded[parent] {
				loaded[parent] = true
				next = append(next, parent)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		frontier = next
	}
	vdcmOf := map[string]string{}
	if len(loaded) > 0 {
		all := make([]string, 0, len(loaded))
		for id := range loaded {
			all = append(all, id)
		}
		rows, err = tx.Query(ctx, `SELECT id::text, vdcm_id::text FROM entity WHERE id = ANY($1::uuid[])`, all)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, v string
			if err := rows.Scan(&id, &v); err != nil {
				rows.Close()
				return err
			}
			vdcmOf[id] = v
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for _, start := range ents {
		seen := map[string]bool{start: true}
		cur := []string{start}
		for depth := 1; depth <= maxUpstreamDepth && len(cur) > 0; depth++ {
			var nxt []string
			for _, c := range cur {
				for _, p := range pred[c] {
					if seen[p] {
						continue
					}
					seen[p] = true
					nxt = append(nxt, p)
					snap.in.Upstream[start] = append(snap.in.Upstream[start], Upstream{EntityID: p, VDCMID: vdcmOf[p], Depth: depth})
				}
			}
			cur = nxt
		}
	}
	return nil
}

// maxUpstreamDepth bounds the walk; real paths are a handful of devices long.
const maxUpstreamDepth = 16

// ActiveInGraph reports whether an entity is on the active part of a service
// path: its node or block when the path has one, else the hops of its vDCM. An
// entity the path does not place is taken to be active.
func ActiveInGraph(g *path.Graph, entityID, vdcmID string) bool {
	vdcmSeen, vdcmActive := false, false
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			if h.VDCM.ID == vdcmID {
				vdcmSeen = true
				vdcmActive = vdcmActive || h.Active
			}
			for _, n := range h.Inputs {
				if n.Entity.EntityID == entityID {
					return h.Active && n.Active
				}
			}
			for _, n := range h.Outputs {
				if n.Entity.EntityID == entityID {
					return h.Active && n.Active
				}
			}
			for _, b := range h.Blocks {
				if b.ID == entityID {
					return h.Active
				}
			}
		}
	}
	if vdcmSeen {
		return vdcmActive
	}
	return true
}

// ---- writing the result -----------------------------------------------------

// Stats counts what a cycle changed.
type Stats struct {
	Opened, Escalated, Resolved, AlarmsChanged int
}

// Changed reports whether anything was written that the UI or the path should pick up.
func (s Stats) Changed() bool { return s.Opened+s.Escalated+s.Resolved+s.AlarmsChanged > 0 }

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) apply(ctx context.Context, tx pgx.Tx, snap *snapshot, res Result, now time.Time) (Stats, error) {
	var st Stats
	b := &pgx.Batch{}
	incidentOf := map[string]string{} // root alarm ID -> incident ID
	rootOf := func(id string) *Alarm { return snap.byID[id] }

	// Incidents first: new ones need their IDs for the alarms.
	for _, p := range res.Incidents {
		root := rootOf(p.RootAlarmID)
		if p.ID == "" {
			opened := root.OpenedAt
			for _, m := range p.Members {
				if a := snap.byID[m]; a != nil && a.OpenedAt.Before(opened) {
					opened = a.OpenedAt
				}
			}
			var id string
			err := tx.QueryRow(ctx, `INSERT INTO incident (title, root_alarm_id, root_entity_id, root_vdcm_id, severity, peak_severity, state, opened_at, flapping, kind, updated_at)
				VALUES ($1,$2::uuid,$3::uuid,$4::uuid,$5,$5,'open',$6,$7,$8,$9) RETURNING id::text`,
				p.Title, root.ID, nullStr(root.EntityID), nullStr(root.VDCMID), p.Severity, opened, p.Flapping, p.Kind, now).Scan(&id)
			if err != nil {
				return st, fmt.Errorf("open incident: %w", err)
			}
			incidentOf[p.RootAlarmID] = id
			st.Opened++
			e.event(b, now, "incident_opened", id, root, map[string]any{"title": p.Title, "severity": p.Severity, "kind": p.Kind,
				"services": len(p.Services), "alarms": len(p.Members)})
			e.queuePathStates(ctx, snap, id, snapshotOpen, sortedKeys(p.Services))
			continue
		}
		incidentOf[p.RootAlarmID] = p.ID
		var cur Existing
		for _, x := range snap.in.Incidents {
			if x.ID == p.ID {
				cur = x
			}
		}
		peak := cur.PeakSeverity
		if sevRank(p.Severity) > sevRank(peak) {
			peak = p.Severity
		}
		if cur.Title != p.Title || cur.RootAlarmID != p.RootAlarmID || cur.Severity != p.Severity || cur.PeakSeverity != peak ||
			cur.Flapping != p.Flapping || cur.Kind != p.Kind {
			b.Queue(`UPDATE incident SET title=$2, root_alarm_id=$3::uuid, root_entity_id=$4::uuid, root_vdcm_id=$5::uuid, severity=$6,
				peak_severity=$7, flapping=$8, kind=$9, updated_at=$10 WHERE id = $1::uuid`,
				p.ID, p.Title, root.ID, nullStr(root.EntityID), nullStr(root.VDCMID), p.Severity, peak, p.Flapping, p.Kind, now)
		}
		if p.Escalated {
			st.Escalated++
			// An acknowledgement no longer covers what the incident has become.
			b.Queue(`UPDATE incident SET ack_stale = true WHERE id = $1::uuid AND state='acknowledged'`, p.ID)
			e.event(b, now, "incident_escalated", p.ID, root, map[string]any{"severity": p.Severity, "services": len(p.Services)})
		}
	}

	// Incident membership and affected services.
	for _, p := range res.Incidents {
		id := incidentOf[p.RootAlarmID]
		have := snap.members[id]
		want := map[string]string{}
		for _, m := range p.Members {
			if snap.byID[m].Ghost {
				// A ghost keeps the role it had; nothing is added for it.
				if r, ok := have[m]; ok {
					want[m] = r
				}
				continue
			}
			want[m] = res.Alarms[m].Role
		}
		for m, r := range want {
			if have[m] != r {
				b.Queue(`INSERT INTO incident_alarm (incident_id, alarm_id, role, added_at) VALUES ($1::uuid,$2::uuid,$3,$4)
					ON CONFLICT (incident_id, alarm_id) DO UPDATE SET role=EXCLUDED.role, removed_at=NULL`, id, m, r, now)
			}
		}
		for m := range have {
			if _, ok := want[m]; !ok {
				b.Queue(`UPDATE incident_alarm SET removed_at=$3 WHERE incident_id = $1::uuid AND alarm_id = $2::uuid AND removed_at IS NULL`, id, m, now)
			}
		}
		haveS := snap.services[id]
		for _, s := range sortedKeys(p.Services) {
			if haveS[s] != p.Services[s] {
				b.Queue(`INSERT INTO incident_service (incident_id, service_id, impact, since) VALUES ($1::uuid,$2::uuid,$3,$4)
					ON CONFLICT (incident_id, service_id) DO UPDATE SET impact=EXCLUDED.impact, until=NULL`, id, s, p.Services[s], now)
			}
		}
		for s := range haveS {
			if _, ok := p.Services[s]; !ok {
				b.Queue(`UPDATE incident_service SET until=$3 WHERE incident_id = $1::uuid AND service_id = $2::uuid AND until IS NULL`, id, s, now)
			}
		}
	}

	// Incidents that end.
	for _, r := range res.Resolved {
		st.Resolved++
		var merged any
		if r.MergedInto != "" {
			merged = r.MergedInto
		}
		e.queuePathStates(ctx, snap, r.ID, snapshotResolved, sortedKeys(snap.services[r.ID]))
		b.Queue(`UPDATE incident SET state='resolved', resolved_at=$2, merged_into=$3::uuid, updated_at=$2 WHERE id = $1::uuid AND state<>'resolved'`, r.ID, now, merged)
		b.Queue(`UPDATE incident_service SET until=$2 WHERE incident_id = $1::uuid AND until IS NULL`, r.ID, now)
		b.Queue(`UPDATE incident_alarm SET removed_at=$2 WHERE incident_id = $1::uuid AND removed_at IS NULL AND alarm_id NOT IN
			(SELECT id FROM alarm WHERE incident_id = $1::uuid AND state IN ('open','flapping','clearing'))`, r.ID, now)
		e.event(b, now, "incident_resolved", r.ID, nil, map[string]any{"mergedInto": r.MergedInto})
	}

	// Alarms: impact, role, incident, root; and the impact per service.
	for i := range snap.in.Alarms {
		a := &snap.in.Alarms[i]
		if a.Ghost {
			continue
		}
		ar := res.Alarms[a.ID]
		incID, rootID := any(nil), any(nil)
		if ar.RootID != "" {
			incID = incidentOf[ar.RootID]
			if ar.Role == RoleConsequential {
				rootID = ar.RootID
			}
		}
		was := snap.stored[a.ID]
		wantInc, wantRoot := "", ""
		if v, ok := incID.(string); ok {
			wantInc = v
		}
		if v, ok := rootID.(string); ok {
			wantRoot = v
		}
		if was.impact != ar.Impact || was.role != ar.Role || was.incidentID != wantInc || was.rootID != wantRoot {
			st.AlarmsChanged++
			b.Queue(`UPDATE alarm SET impact=$2, role=$3, incident_id=$4::uuid, root_alarm_id=$5::uuid, updated_at=$6 WHERE id = $1::uuid`,
				a.ID, ar.Impact, ar.Role, incID, rootID, now)
		}
		have := snap.impacts[a.ID]
		for s, im := range ar.Services {
			if have[s] != im {
				b.Queue(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)
					ON CONFLICT (alarm_id, service_id) DO UPDATE SET impact=EXCLUDED.impact`, a.ID, s, im)
				if _, had := have[s]; !had && snap.derived[derivedKey(a.EntityID, a.VDCMID, s)] {
					// The service is on air with the backup chain this alarm sits in: tell the notifier, which
					// plans per alarm event, that the alarm now concerns one more service (internal/notify).
					payload, _ := json.Marshal(map[string]string{"serviceAdded": s})
					b.Queue(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'bound','engine',$3::jsonb)`,
						a.ID, now, payload)
				}
			}
		}
		for s := range have {
			if _, ok := ar.Services[s]; !ok {
				b.Queue(`DELETE FROM alarm_impact WHERE alarm_id = $1::uuid AND service_id = $2::uuid`, a.ID, s)
			}
		}
	}
	if b.Len() > 0 {
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return st, fmt.Errorf("write incidents: %w", err)
		}
	}
	return st, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// event queues a timeline event of an incident (table event).
func (e *Engine) event(b *pgx.Batch, at time.Time, kind, incidentID string, root *Alarm, payload map[string]any) {
	p, _ := json.Marshal(payload)
	var vdcm, entity any
	if root != nil {
		vdcm, entity = nullStr(root.VDCMID), nullStr(root.EntityID)
	}
	b.Queue(`INSERT INTO event (at, kind, vdcm_id, entity_id, incident_id, actor, payload) VALUES ($1,$2,$3::uuid,$4::uuid,$5::uuid,'system',$6::jsonb)`,
		at, kind, vdcm, entity, incidentID, p)
}
