package redundancy

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// The facts loader of the group model. Live data only:
//
//   - entity_status.flags, at most flagsMaxAge old (the full snapshot confirms them every 5 minutes);
//   - the open alarms of the loss family and equipment bound to the leg endpoint or to its parent (the source of an
//     input service, the processing service of a profile), ours excluded so that a lost standby does not keep itself lost;
//   - vdcm.rest_state and svc_metrics_state (reachability), node_active and the HA role (an inactive node of a pair);
//   - the entity attributes receiveState and receiveMode and the protocol of the endpoint;
//   - the stored processing status (serviceInBackup) for svc_alternate groups;
//   - the group rows themselves, passed in by the caller (redstore.Load).
//
// It never reads the stored path's health or reachable. A fact it cannot read becomes "unknown" (a leg with no gauge),
// never "lost" and never "ok".

// querier is the part of a pool the loader uses.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// lossFamily are the alarm categories that say a leg is not delivering: a loss, an ETR 290 priority 1 error, an
// equipment fault.
var lossFamily = []string{"loss", "etr290_p1", "equipment"}

// mergeLossStates are the states of an alarm that is open; the open alarms of a merge owner are asked for and
// alarm.IsMergeLoss decides which of them count.
var mergeLossStates = []string{"open", "flapping", "clearing"}

type entityInfo struct {
	vdcm, kind, protocol, recvState, recvMode string
	removed                                   bool
}

type vdcmInfo struct {
	reachable, neverPolled, nodeInactive bool
}

type flagRow struct {
	flags map[string]float64
	at    time.Time
}

// LoadGroupFacts reads the live facts of the groups. The result has an entry for every group, with one LegFacts per leg.
func LoadGroupFacts(ctx context.Context, q querier, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupFacts, error) {
	out := make(map[string]redgroup.GroupFacts, len(groups))
	if len(groups) == 0 {
		return out, nil
	}
	idset := map[string]bool{}
	vdcmset := map[string]bool{}
	var owners, mergeOwners []string
	for _, g := range groups {
		if g.OwnerEntityID != "" {
			idset[g.OwnerEntityID] = true
			owners = append(owners, g.OwnerEntityID)
			if g.Selection == redgroup.SelectionMerge {
				mergeOwners = append(mergeOwners, g.OwnerEntityID)
			}
		}
		if g.VDCMID != "" {
			vdcmset[g.VDCMID] = true
		}
		for _, l := range g.Legs {
			if l.EntityID != "" {
				idset[l.EntityID] = true
			}
		}
	}
	ids := keys(idset)

	// Parents: the source of an input service, the processing service of a profile.
	parents := map[string][]string{}
	rows, err := q.Query(ctx, `SELECT to_entity::text, from_entity::text FROM entity_edge
		WHERE kind = 'contains' AND to_entity = ANY($1::text[]::uuid[]) ORDER BY 1, 2`, ids)
	if err != nil {
		return nil, fmt.Errorf("leg parents: %w", err)
	}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return nil, err
		}
		parents[child] = append(parents[child], parent)
		idset[parent] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	all := keys(idset)

	ents := map[string]entityInfo{}
	rows, err = q.Query(ctx, `SELECT id::text, vdcm_id::text, kind, protocol, coalesce(attrs->>'receiveState', ''),
		coalesce(attrs->>'receiveMode', ''), removed_at IS NOT NULL FROM entity WHERE id = ANY($1::text[]::uuid[])`, all)
	if err != nil {
		return nil, fmt.Errorf("leg entities: %w", err)
	}
	for rows.Next() {
		var id string
		var e entityInfo
		if err := rows.Scan(&id, &e.vdcm, &e.kind, &e.protocol, &e.recvState, &e.recvMode, &e.removed); err != nil {
			rows.Close()
			return nil, err
		}
		ents[id] = e
		vdcmset[e.vdcm] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	devs := map[string]vdcmInfo{}
	rows, err = q.Query(ctx, `SELECT v.id::text,
			(v.removed_at IS NULL AND v.enabled AND (v.rest_state = 'up' OR v.svc_metrics_state = 'up')),
			(v.rest_state = 'unknown' AND v.svc_metrics_state = 'unknown'),
			coalesce(v.node_active, true), lower(coalesce(v.ha_info->>'role', '')), v.ha_role, coalesce(g.mode, '')
		FROM vdcm v LEFT JOIN ha_group g ON g.id = v.ha_group_id WHERE v.id = ANY($1::text[]::uuid[])`, keys(vdcmset))
	if err != nil {
		return nil, fmt.Errorf("leg devices: %w", err)
	}
	for rows.Next() {
		var id, infoRole, haRole, mode string
		var d vdcmInfo
		var nodeActive bool
		if err := rows.Scan(&id, &d.reachable, &d.neverPolled, &nodeActive, &infoRole, &haRole, &mode); err != nil {
			rows.Close()
			return nil, err
		}
		inPair := infoRole == "main" || infoRole == "backup" || haRole == "main" || haRole == "backup" || haRole == "spare"
		d.nodeInactive = d.reachable && !nodeActive && inPair && infoRole != "livelive" && mode != "active_active"
		devs[id] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	flags := map[string]flagRow{}
	rows, err = q.Query(ctx, `SELECT entity_id::text, flags, observed_at FROM entity_status
		WHERE entity_id = ANY($1::text[]::uuid[]) AND observed_at > $2`, all, now.Add(-flagsMaxAge))
	if err != nil {
		return nil, fmt.Errorf("leg gauges: %w", err)
	}
	for rows.Next() {
		var id string
		var raw []byte
		var at time.Time
		if err := rows.Scan(&id, &raw, &at); err != nil {
			rows.Close()
			return nil, err
		}
		var fl map[string]float64
		if json.Unmarshal(raw, &fl) == nil {
			flags[id] = flagRow{fl, at}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	alarms := map[string][]string{}
	rows, err = q.Query(ctx, `SELECT entity_id::text, name, severity FROM alarm
		WHERE entity_id = ANY($1::text[]::uuid[]) AND state IN ('open','flapping','clearing') AND severity <> 'info'
		  AND category = ANY($2) AND NOT (origin = 'monitor' AND starts_with(identity_key, $3))
		ORDER BY entity_id, opened_at, name`, all, lossFamily, Prefix)
	if err != nil {
		return nil, fmt.Errorf("leg alarms: %w", err)
	}
	for rows.Next() {
		var id, name, sev string
		if err := rows.Scan(&id, &name, &sev); err != nil {
			rows.Close()
			return nil, err
		}
		alarms[id] = append(alarms[id], fmt.Sprintf("alarm %s (%s)", name, sev))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	mergeLost := map[string]bool{}
	if len(mergeOwners) > 0 {
		rows, err = q.Query(ctx, `SELECT entity_id::text, app, type_id FROM alarm
			WHERE entity_id = ANY($1::text[]::uuid[]) AND origin = 'vdcm' AND type_id IS NOT NULL AND state = ANY($2)`, mergeOwners, mergeLossStates)
		if err != nil {
			return nil, fmt.Errorf("merge alarms: %w", err)
		}
		for rows.Next() {
			var id, app string
			var typeID int
			if err := rows.Scan(&id, &app, &typeID); err != nil {
				rows.Close()
				return nil, err
			}
			if alarm.IsMergeLoss(app, typeID) {
				mergeLost[id] = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	// serviceInBackup of the processing owners of svc_alternate groups, from the stored processing status.
	type procKey struct{ vdcm, entity string }
	type procVal struct {
		inBackup bool
		at       time.Time
	}
	proc := map[procKey]procVal{}
	var svcOwners []string
	for _, g := range groups {
		if g.Level == redgroup.LevelSvcAlternate && g.OwnerEntityID != "" {
			svcOwners = append(svcOwners, g.OwnerEntityID)
		}
	}
	if len(svcOwners) > 0 {
		rows, err = q.Query(ctx, `SELECT s.vdcm_id::text, item->>'entityId', (item->>'serviceInBackup')::boolean, (item->>'at')::timestamptz
			FROM vdcm_health_state s
			CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(s.app->'processing') = 'array' THEN s.app->'processing' ELSE '[]'::jsonb END) item
			WHERE s.vdcm_id = ANY($1::text[]::uuid[]) AND item->>'entityId' = ANY($2)
			  AND item ? 'serviceInBackup' AND coalesce(item->>'error', '') = ''`, keys(vdcmset), svcOwners)
		if err != nil {
			return nil, fmt.Errorf("processing status: %w", err)
		}
		for rows.Next() {
			var v, ent string
			var val procVal
			if err := rows.Scan(&v, &ent, &val.inBackup, &val.at); err != nil {
				rows.Close()
				return nil, err
			}
			proc[procKey{v, ent}] = val
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	for _, g := range groups {
		gf := redgroup.GroupFacts{Now: now, Group: g, Legs: make([]redgroup.LegFacts, len(g.Legs)), MergeLost: mergeLost[g.OwnerEntityID]}
		for i, l := range g.Legs {
			gf.Legs[i] = legFactsOf(l.EntityID, ents, devs, flags, alarms, parents, g.VDCMID)
		}
		// BULoss on the main source says its first backup is lost; it only fills the gap of a backup with no gauge of its own.
		if g.Level == redgroup.LevelInputTS && len(g.Legs) > 1 {
			if fr, ok := flags[g.Legs[mainPos(g)].EntityID]; ok && flagSet(fr.flags["Input_BULoss"]) {
				if b := firstBackup(g); b >= 0 && gf.Legs[b].Loss == nil && gf.Legs[b].Reachable {
					t := true
					gf.Legs[b].Loss, gf.Legs[b].FlagsAt = &t, fr.at
				}
			}
		}
		switch g.Level {
		case redgroup.LevelInputTS:
			if fr, ok := flags[g.Legs[mainPos(g)].EntityID]; ok {
				if v, has := fr.flags["Input_InBackup"]; has {
					b := flagSet(v)
					gf.InBackup, gf.InBackupAt = &b, fr.at
				}
			}
		case redgroup.LevelOutAlternate:
			if fr, ok := flags[g.OwnerEntityID]; ok {
				if v, has := fr.flags["Output_InBackup"]; has {
					b := flagSet(v)
					gf.InBackup, gf.InBackupAt = &b, fr.at
				}
			}
		case redgroup.LevelSvcAlternate:
			v := g.VDCMID
			if e, ok := ents[g.OwnerEntityID]; ok {
				v = e.vdcm
			}
			if pv, ok := proc[procKey{v, g.OwnerEntityID}]; ok {
				b := pv.inBackup
				gf.InBackup, gf.InBackupAt, gf.InBackupFreshFor = &b, pv.at, redgroup.ProcessingFreshFor
			}
		}
		out[g.ID] = gf
	}
	// The chain behind the sender of an external leg (path.FillLegFeeds): the owner rule "backup chain health". The path
	// package has the one implementation, so that the served path and the alarms see the same chain.
	if err := path.FillLegFeeds(ctx, q, groups, out, now); err != nil {
		slog.Default().Warn("reading the feed chains of the redundancy legs, the legs are judged on their own input", "error", err.Error())
	}
	return out, nil
}

func mainPos(g redgroup.Group) int {
	for i, l := range g.Legs {
		if l.Role == redgroup.RoleMain {
			return i
		}
	}
	return 0
}

// firstBackup is the backup leg with the lowest Index (the first of the chain), -1 when there is none.
func firstBackup(g redgroup.Group) int {
	best := -1
	for i, l := range g.Legs {
		if l.Role == redgroup.RoleBackup && l.EntityID != "" && (best < 0 || l.Index < g.Legs[best].Index) {
			best = i
		}
	}
	return best
}

// legFactsOf builds the facts of one leg endpoint. An endpoint the monitor cannot find, or whose device has never
// answered, is a leg with no gauge (unknown), never a lost one.
func legFactsOf(id string, ents map[string]entityInfo, devs map[string]vdcmInfo, flags map[string]flagRow,
	alarms map[string][]string, parents map[string][]string, groupVDCM string) redgroup.LegFacts {
	var lf redgroup.LegFacts
	if id == "" {
		return lf // a virtual leg
	}
	e, found := ents[id]
	if !found || e.removed {
		lf.Reachable = true
		return lf
	}
	dev, haveDev := devs[e.vdcm]
	if !haveDev {
		lf.Reachable = true
		return lf
	}
	self := append([]string{id}, parents[id]...)
	for _, who := range self {
		lf.Alarms = append(lf.Alarms, alarms[who]...)
	}
	lf.Protocol, lf.ReceiveState, lf.ReceiveMode = e.protocol, e.recvState, e.recvMode
	for _, p := range parents[id] {
		pe := ents[p]
		if lf.Protocol == "" {
			lf.Protocol = pe.protocol
		}
		if lf.ReceiveState == "" && lf.ReceiveMode == "" {
			lf.ReceiveState, lf.ReceiveMode = pe.recvState, pe.recvMode
		}
	}
	lf.NodeInactive = dev.nodeInactive
	if dev.neverPolled {
		// Nothing has been read from the device yet: say nothing about the leg (unknown), unless an alarm exists.
		lf.Reachable = true
		return lf
	}
	lf.Reachable = dev.reachable
	var sets []map[string]float64
	for _, who := range self {
		if fr, ok := flags[who]; ok {
			sets = append(sets, fr.flags)
			if fr.at.After(lf.FlagsAt) {
				lf.FlagsAt = fr.at
			}
		}
	}
	lf.Loss = lossVerdict(sets...)
	return lf
}

// flagSet reports whether a gauge value is raised (non-zero and not NaN).
func flagSet(v float64) bool { return v != 0 && !math.IsNaN(v) }

// lossVerdict is the gauge verdict of a leg: Input_TSLoss == 1, Input_Svc_Loss == 1 or Input_Svc_Present == 0 on the
// endpoint or its parent says loss; at least one of the three present and none saying loss says fine; none present says
// nothing (nil).
func lossVerdict(sets ...map[string]float64) *bool {
	present, lost := false, false
	for _, fl := range sets {
		for _, k := range []string{"Input_TSLoss", "Input_Svc_Loss"} {
			if v, ok := fl[k]; ok && !math.IsNaN(v) {
				present = true
				lost = lost || flagSet(v)
			}
		}
		if v, ok := fl["Input_Svc_Present"]; ok && !math.IsNaN(v) {
			present = true
			lost = lost || v == 0
		}
	}
	if !present {
		return nil
	}
	return &lost
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
