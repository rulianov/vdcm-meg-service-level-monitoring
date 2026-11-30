package correlation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
	"vdcm-monitor/internal/hostid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/service"
)

// Dry run and shadow mode (docs/REDUNDANCY_DESIGN.md section 3, "Cutover"): what the groups model would do to the
// services that exist, computed in memory and written nowhere but the shadow records.

// DryRunResult is what DryRun computes.
type DryRunResult struct {
	// Services are the services the model computes from the stored inventory.
	Services []XService
	// Plan is what reconciling them with the stored services would do: keep, create, retire (with forward).
	Plan ServicePlan
	// Records compare the plan with the stored services (scope membership) and the relations derived from the new
	// membership with those derived from the stored one (scope relation), sorted.
	Records []redgroup.ShadowRecord
	// Snapshot is the stored state the run read (devices, entities, edges, links, the stored services). cmd/corrplan
	// reports from it; nothing in it is written back.
	Snapshot Snapshot
	// Groups are the redundancy groups the relations were derived with: the stored ones, and for an owner that has none
	// (a database that has not yet run the discovery of this release) the ones redgroup.FromEdges derives from the
	// stored edges, the same fallback the path loader uses.
	Groups []redgroup.Group
}

// DryRun runs the correlation under the given model on the stored state and compares the result with the stored
// services, in one read-only transaction: it writes nothing. A model other than "groups" is the legacy model. It is
// the engine of cmd/corrplan; the error is the first thing that went wrong, there is no fallback to report.
//
// The dry run has no DNS table: a link that only a DNS answer supports (a caller by a name that no device is registered under) is not
// predicted. DryRunHosts takes a table for a caller that has one (docs/DESIGN_PATH_PAIR_ROBUST.md section 6.3).
func DryRun(ctx context.Context, pool *pgxpool.Pool, model string) (res DryRunResult, err error) {
	return DryRunHosts(ctx, pool, model, nil)
}

// DryRunHosts is DryRun with a resolution table for the host names of the keys.
func DryRunHosts(ctx context.Context, pool *pgxpool.Pool, model string, hosts map[string]hostid.Resolution) (res DryRunResult, err error) {
	return DryRunAt(ctx, pool, model, hosts, time.Now().UTC())
}

// DryRunAt is DryRunHosts at the time now: the groups derived from the stored edges are observed at now (their REST statement is as fresh
// as the run) and the records carry it. A caller that evaluates the groups at a time of its own (cmd/corrplan Options.Now) passes that
// time, so that the basis of a group state ("rest" or "inferred") does not depend on the wall clock.
func DryRunAt(ctx context.Context, pool *pgxpool.Pool, model string, hosts map[string]hostid.Resolution, now time.Time) (res DryRunResult, err error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	snap, err := loadSnapshot(ctx, tx)
	if err != nil {
		return res, err
	}
	// The kill switch of the pair name join is an input of the run, here as in the engine.
	var off, hostOff, splitOff, namesOff, pairOff bool
	if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT (value->>'pairNameJoinOff')::boolean FROM app_setting WHERE key = 'redundancy_model'), false),
		coalesce((SELECT (value->>'hostFormsOff')::boolean FROM app_setting WHERE key = 'redundancy_model'), false),
		coalesce((SELECT (value->>'programmeSplitOff')::boolean FROM app_setting WHERE key = 'redundancy_model'), false),
		coalesce((SELECT (value->>'fallbackNamesOff')::boolean FROM app_setting WHERE key = 'redundancy_model'), false),
		coalesce((SELECT (value->>'genericNameJoinOff')::boolean FROM app_setting WHERE key = 'redundancy_model'), false)`).Scan(&off, &hostOff, &splitOff, &namesOff, &pairOff); err != nil {
		return res, err
	}
	snap.NoNameTwin, snap.NoHostForms = off, hostOff
	snap.NoProgrammeSplit, snap.NoFallbackNames = splitOff, namesOff
	snap.NoSafePairing = pairOff
	snap.Hosts = hosts
	groups, err := dryRunGroups(ctx, tx, snap, now)
	if err != nil {
		return res, err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("correlation: dry run: %v", r)
		}
	}()
	snap.Model = normModel(model)
	out := Run(snap)
	return DryRunResult{Services: out.Services.Services, Plan: out.Plan,
		Records: shadowRecords(now, snap, groups, snap.Services, out.Plan), Snapshot: snap, Groups: groups}, nil
}

// dryRunGroups reads the stored redundancy groups and adds, for every owner without one, the groups the stored edges
// give. A database older than migration 00029 has no group tables at all: then every group comes from the edges.
func dryRunGroups(ctx context.Context, tx pgx.Tx, snap Snapshot, now time.Time) ([]redgroup.Group, error) {
	var have bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('redundancy_group') IS NOT NULL AND to_regclass('redundancy_leg') IS NOT NULL`).Scan(&have); err != nil {
		return nil, err
	}
	var groups []redgroup.Group
	if have {
		var err error
		if groups, err = redstore.Load(ctx, tx, redstore.Filter{}); err != nil {
			return nil, err
		}
	}
	owned := map[string]bool{}
	for _, g := range groups {
		owned[g.OwnerEntityID] = true
	}
	ents := make([]redgroup.EntityRow, 0, len(snap.Entities))
	for _, e := range snap.Entities {
		ents = append(ents, redgroup.EntityRow{ID: e.ID, VDCMID: e.VDCMID, Kind: string(e.Kind), NativeID: e.NativeID, Attrs: e.Attrs})
	}
	rows, err := tx.Query(ctx, `SELECT d.from_entity::text, d.to_entity::text, d.kind, d.active, d.attrs FROM entity_edge d
		JOIN entity f ON f.id=d.from_entity JOIN entity t ON t.id=d.to_entity WHERE f.removed_at IS NULL AND t.removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	var edges []redgroup.EdgeRow
	for rows.Next() {
		var e redgroup.EdgeRow
		var raw []byte
		if err := rows.Scan(&e.From, &e.To, &e.Kind, &e.Active, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal(raw, &e.Attrs)
		edges = append(edges, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, g := range redgroup.FromEdges(ents, edges, now) {
		if !owned[g.OwnerEntityID] {
			groups = append(groups, g)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].ID < groups[j].ID })
	return groups, nil
}

// normModel maps the setting to the model a run uses: "groups" is the groups model, everything else (legacy, shadow,
// unknown, "") the legacy one, which is what shadow mode applies.
func normModel(m string) string {
	if m == anchorModelGroups {
		return anchorModelGroups
	}
	return ""
}

// ---- records ---------------------------------------------------------------------------------------------------

// shadowRecords compares a plan with the stored services. stored is the membership the plan was reconciled with. The
// records are sorted so that equal input gives equal output.
func shadowRecords(now time.Time, snap Snapshot, groups []redgroup.Group, stored []ExistingService, plan ServicePlan) []redgroup.ShadowRecord {
	devName := map[string]string{}
	for _, d := range snap.Devices {
		devName[d.ID] = d.Name
	}
	entVDCM := map[string]string{}
	for _, e := range snap.Entities {
		entVDCM[e.ID] = e.VDCMID
	}
	devices := func(members map[string]string) []string {
		set := map[string]bool{}
		for id := range members {
			if v, ok := entVDCM[id]; ok {
				set[devName[v]] = true
			}
		}
		return sortedKeys(set)
	}
	var recs []redgroup.ShadowRecord
	add := func(r redgroup.ShadowRecord) {
		r.RunAt = now
		recs = append(recs, r)
	}
	byID := map[string]ExistingService{}
	for _, s := range stored {
		byID[s.ID] = s
	}
	var after []relSvc // the services as the plan leaves them
	for _, u := range plan.Keep {
		name := u.Existing.Name
		if u.Existing.NameSource == "derived" {
			name = u.Want.Name
		}
		after = append(after, relSvc{ID: u.Existing.ID, Name: name, Members: u.Want.Members})
		change := "keep"
		if equalMembers(u.Existing.Members, u.Want.Members) {
			change = "same"
		}
		add(redgroup.ShadowRecord{Scope: "membership", ServiceID: u.Existing.ID, Subject: name, Change: change, Detail: map[string]any{
			"membersBefore": len(u.Existing.Members), "membersAfter": len(u.Want.Members), "devices": devices(u.Want.Members)}})
	}
	for _, w := range plan.Create {
		after = append(after, relSvc{ID: "new:" + w.Anchor, Name: w.Name, Members: w.Members})
		add(redgroup.ShadowRecord{Scope: "membership", Subject: w.Name, Change: "create", Detail: map[string]any{
			"membersBefore": 0, "membersAfter": len(w.Members), "devices": devices(w.Members), "anchor": w.Anchor}})
	}
	for _, r := range plan.Retire {
		s := byID[r.ID]
		d := map[string]any{"membersBefore": len(s.Members), "membersAfter": 0, "devices": devices(s.Members)}
		change := "retire"
		if r.ForwardTo != "" {
			change = "forward"
			d["forwardTo"] = r.ForwardTo
		}
		add(redgroup.ShadowRecord{Scope: "membership", ServiceID: r.ID, Subject: s.Name, Change: change, Detail: d})
	}

	before := make([]relSvc, len(stored))
	for i, s := range stored {
		before[i] = relSvc{ID: s.ID, Name: s.Name, Members: s.Members}
	}
	relName := map[string]string{}
	for _, s := range before {
		relName[s.ID] = s.Name
	}
	for _, s := range after {
		relName[s.ID] = s.Name
	}
	oldRel := deriveRelations(snap.Entities, snap.Edges, groups, before)
	newRel := deriveRelations(snap.Entities, snap.Edges, groups, after)
	key := func(r relRow) string { return r.Kind + "|" + r.Main + "|" + r.Backup + "|" + r.BackupEntity }
	oldBy, newBy := map[string]relRow{}, map[string]relRow{}
	for _, r := range oldRel {
		oldBy[key(r)] = r
	}
	for _, r := range newRel {
		newBy[key(r)] = r
	}
	rel := func(r relRow, change string) {
		serviceID := r.Main
		if len(serviceID) > 4 && serviceID[:4] == "new:" {
			serviceID = ""
		}
		add(redgroup.ShadowRecord{Scope: "relation", ServiceID: serviceID,
			Subject: relName[r.Main] + " -> " + relName[r.Backup] + " (" + r.Kind + ")", Change: change,
			Detail: map[string]any{"kind": r.Kind, "main": relName[r.Main], "backup": relName[r.Backup], "legRole": r.LegRole,
				"mainId": r.Main, "backupId": r.Backup}})
	}
	for k, r := range oldBy {
		if _, ok := newBy[k]; ok {
			rel(r, "same")
		} else {
			rel(r, "remove")
		}
	}
	for k, r := range newBy {
		if _, ok := oldBy[k]; !ok {
			rel(r, "add")
		}
	}
	sort.SliceStable(recs, func(i, j int) bool {
		a, b := recs[i], recs[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		if a.Change != b.Change {
			return a.Change < b.Change
		}
		if a.ServiceID != b.ServiceID {
			return a.ServiceID < b.ServiceID
		}
		return fmt.Sprint(a.Detail["mainId"], a.Detail["backupId"], a.Detail["anchor"]) < fmt.Sprint(b.Detail["mainId"], b.Detail["backupId"], b.Detail["anchor"])
	})
	return recs
}

func equalMembers(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for id, r := range a {
		if b[id] != r {
			return false
		}
	}
	return true
}

// recordsKey identifies a set of shadow records apart from the time of the run, so that a cycle whose records are the
// ones already written writes nothing.
func recordsKey(recs []redgroup.ShadowRecord) string {
	h := sha256.New()
	for _, r := range recs {
		r.RunAt = time.Time{}
		b, _ := json.Marshal(r)
		h.Write(b)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---- relations in memory ---------------------------------------------------------------------------------------

// relSvc is a service for the derivation of relations: a stored one, or one a plan would create ("new:<anchor>").
type relSvc struct {
	ID, Name string
	Members  map[string]string
}

// relRow is one derived relation, the columns of service.BackupRelationSQL that identify it.
type relRow struct {
	Main, Backup, MainEntity, BackupEntity string
	Kind, Group, LegRole                   string
}

// deriveRelations is service.BackupRelationSQL in memory over a membership that may not be stored (the new plan of a
// shadow or dry run): the same two branches with the same filters, so that the relations of the stored membership and
// of the planned one are compared like for like. A test keeps it equal to the SQL.
func deriveRelations(ents []Entity, edges []Edge, groups []redgroup.Group, svcs []relSvc) []relRow {
	kind := map[string]vdcm.Kind{}
	for _, e := range ents {
		kind[e.ID] = e.Kind
	}
	// holders[entity] lists the services that hold it with their role.
	type held struct {
		svc  string
		role string
	}
	holders := map[string][]held{}
	for _, s := range svcs {
		for id, role := range s.Members {
			holders[id] = append(holders[id], held{s.ID, role})
		}
	}
	inputTS := map[string]string{} // owner entity -> group id of its input_ts group
	for _, g := range groups {
		if g.Level == redgroup.LevelInputTS {
			inputTS[g.OwnerEntityID] = g.ID
		}
	}
	srcOf := map[string]string{} // input service -> the source that contains it
	for _, e := range edges {
		if e.Kind == vdcm.EdgeContains && kind[e.From] == vdcm.KindSource {
			if cur, ok := srcOf[e.To]; !ok || e.From < cur {
				srcOf[e.To] = e.From
			}
		}
	}
	var out []relRow
	seen := map[relRow]bool{}
	emit := func(r relRow) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, e := range edges {
		if e.Kind != vdcm.EdgeTSBackup {
			continue
		}
		if _, ok := kind[e.To]; !ok {
			continue
		}
		for _, mx := range holders[e.From] {
			if mx.role == service.RoleReceiver || mx.role == service.RoleLeg {
				continue
			}
			for _, my := range holders[e.To] {
				if my.role == service.RoleReceiver && my.svc != mx.svc {
					emit(relRow{Main: mx.svc, Backup: my.svc, MainEntity: e.From, BackupEntity: e.To, Kind: service.RelKindTSBackup,
						Group: inputTS[e.From], LegRole: "backup"})
				}
			}
		}
	}
	for _, g := range groups {
		if g.Level != redgroup.LevelSvcAlternate && g.Level != redgroup.LevelOutAlternate {
			continue
		}
		for _, l := range g.Legs {
			if l.Role == redgroup.RoleMain || l.Sub != "" || l.EntityID == "" {
				continue
			}
			if _, ok := kind[l.EntityID]; !ok {
				continue
			}
			target := l.EntityID
			if s, ok := srcOf[l.EntityID]; ok {
				target = s
			}
			for _, mx := range holders[g.OwnerEntityID] {
				if mx.role == service.RoleReceiver || mx.role == service.RoleLeg {
					continue
				}
				carried := false // the main's service holds the standby source as more than a leg
				for _, x := range holders[target] {
					if x.svc == mx.svc && x.role != service.RoleLeg {
						carried = true
					}
				}
				if carried {
					continue
				}
				for _, my := range holders[target] {
					if my.role != service.RoleLeg && my.svc != mx.svc {
						k := string(g.Level)
						if g.Level == redgroup.LevelSvcAlternate && l.Role == redgroup.RoleBackup {
							k = service.RelKindSvcBackup
						}
						emit(relRow{Main: mx.svc, Backup: my.svc, MainEntity: g.OwnerEntityID, BackupEntity: target,
							Kind: k, Group: g.ID, LegRole: string(l.Role)})
					}
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return fmt.Sprint(a) < fmt.Sprint(b)
	})
	return out
}
