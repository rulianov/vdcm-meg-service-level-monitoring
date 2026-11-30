package redundancy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/splice"
)

// redundantPathGroups is redundantPath plus the stages whose hops hold redundancy groups (path schema 3).
const redundantPathGroups = `$.stages[*] ? (@.redundancy != "none" || @.hops.size() > 1 || exists(@.hops[*].inputs[*] ? (@.role == "backup" || @.role == "alternate")) || exists(@.hops[*].groups[*]))`

// groupRun is the result of one evaluation of the group model.
type groupRun struct {
	svcs     []Service
	facts    Facts
	states   map[string]redgroup.GroupState
	findings []Finding
}

// cycleGroups is the evaluation of the groups model: the group model raises the alarms.
func (e *Engine) cycleGroups(ctx context.Context) (Result, error) {
	run, err := e.evaluateGroupModel(ctx)
	if err != nil {
		return Result{}, err
	}
	return e.reconcile(ctx, run.findings)
}

// cycleShadow is the evaluation of the shadow model: the legacy evaluation raises the alarms, the group model runs next
// to it and only the difference is recorded. A failure of the group model never fails the cycle.
func (e *Engine) cycleShadow(ctx context.Context) (Result, error) {
	res, legacy, err := e.cycleLegacy(ctx)
	if err != nil {
		return res, err
	}
	run, gerr := e.evaluateGroupModel(ctx)
	if gerr != nil {
		e.log().Warn("evaluating the redundancy group model in shadow", "error", gerr.Error())
		return res, nil
	}
	recs := ShadowCompare(e.Alarms.Clock.Now(), legacy, run.findings, run.states, run.facts)
	if werr := e.writeShadow(ctx, recs); werr != nil {
		e.log().Warn("writing the redundancy shadow records", "error", werr.Error())
	}
	return res, nil
}

// writeShadow stores the records unless they equal what was written last time (the time of the run apart).
func (e *Engine) writeShadow(ctx context.Context, recs []redgroup.ShadowRecord) error {
	sum := shadowSum(recs)
	if sum == e.lastShadow || len(recs) == 0 {
		e.lastShadow = sum
		return nil
	}
	if err := redstore.WriteShadow(ctx, e.Pool, recs); err != nil {
		return err
	}
	e.lastShadow = sum
	return nil
}

// shadowSum is the hash of the records, the time of the run left out.
func shadowSum(recs []redgroup.ShadowRecord) string {
	h := sha256.New()
	for _, r := range recs {
		c := r
		c.RunAt = time.Time{}
		b, _ := json.Marshal(c)
		h.Write(b)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// evaluateGroupModel reads the groups, the services that hold them and the live facts, evaluates every group and returns
// the findings. A read error returns the error and changes nothing.
func (e *Engine) evaluateGroupModel(ctx context.Context) (groupRun, error) {
	var run groupRun
	now := e.Clock.Now()
	groups, err := redstore.Load(ctx, e.Pool, redstore.Filter{})
	if err != nil {
		return run, fmt.Errorf("load groups: %w", err)
	}
	owners, err := e.groupOwners(ctx, groups)
	if err != nil {
		return run, fmt.Errorf("find the services of the groups: %w", err)
	}
	svcs, err := e.loadServicesWith(ctx, redundantPathGroups, serviceIDs(owners))
	if err != nil {
		return run, fmt.Errorf("load service paths: %w", err)
	}
	names, err := e.vdcmNames(ctx, groups)
	if err != nil {
		return run, fmt.Errorf("load device names: %w", err)
	}
	svcs = ensureGroups(svcs, groups, owners, names)

	wanted := map[string]bool{}
	for _, id := range groupIDs(svcs) {
		wanted[id] = true
	}
	var use []redgroup.Group
	for _, g := range groups {
		if wanted[g.ID] {
			use = append(use, g)
		}
	}
	gfs, err := LoadGroupFacts(ctx, e.Pool, use, now)
	if err != nil {
		return run, fmt.Errorf("load group facts: %w", err)
	}
	ids := make([]string, 0, len(gfs))
	for id := range gfs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	states := make(map[string]redgroup.GroupState, len(ids))
	conflictFor := map[string]time.Duration{}
	changed := map[string]bool{}
	for _, id := range ids {
		if !gfs[id].Group.Level.Evaluated() {
			continue // an input_url group has no state: no memory, no state record, no alarm
		}
		st := redgroup.Evaluate(gfs[id])
		ch, cf := e.mem.observe(now, &st)
		states[id] = st
		if ch {
			changed[id] = true
		}
		if st.Conflict {
			conflictFor[id] = cf
		}
	}
	e.mem.forgetExcept(states)

	facts, err := e.loadFacts(ctx, svcs)
	if err != nil {
		return run, fmt.Errorf("load facts: %w", err)
	}
	facts.Protection = e.Protection.Mode(ctx)
	facts.GroupFacts = gfs
	facts.ConflictFor = conflictFor
	if len(changed) > 0 {
		load := e.Splice
		if load == nil {
			load = func(ctx context.Context, ids []string) (map[string][]redgroup.SpliceState, error) {
				return splice.LoadForServices(ctx, e.Pool, ids)
			}
		}
		if ch, serr := load(ctx, changedServices(svcs, changed)); serr != nil {
			e.log().Warn("reading the splice channels", "error", serr.Error())
		} else {
			for id := range changed {
				e.mem.setDuringSplice(id, false)
			}
			for id := range duringSplice(now, svcs, changed, ch) {
				e.mem.setDuringSplice(id, true)
			}
		}
	}
	facts.DuringSplice = e.mem.spliceFlags()
	run.svcs, run.facts, run.states = svcs, facts, states
	run.findings = EvaluateGroups(svcs, states, facts)
	return run, nil
}

// groupOwners maps each group owner entity to the services it is a member of (role leg and receiver excluded: those
// services do not own the owner's redundancy).
func (e *Engine) groupOwners(ctx context.Context, groups []redgroup.Group) (map[string][]string, error) {
	out := map[string][]string{}
	if len(groups) == 0 {
		return out, nil
	}
	var owners []string
	for _, g := range groups {
		owners = append(owners, g.OwnerEntityID)
	}
	rows, err := e.Pool.Query(ctx, `SELECT m.entity_id::text, m.service_id::text FROM service_member m
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
		WHERE m.entity_id = ANY($1::text[]::uuid[]) AND m.role NOT IN ('receiver','leg') ORDER BY 1, 2`, owners)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ent, svc string
		if err := rows.Scan(&ent, &svc); err != nil {
			return nil, err
		}
		out[ent] = append(out[ent], svc)
	}
	return out, rows.Err()
}

func serviceIDs(owners map[string][]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ids := range owners {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (e *Engine) vdcmNames(ctx context.Context, groups []redgroup.Group) (map[string]string, error) {
	seen := map[string]bool{}
	var ids []string
	for _, g := range groups {
		if g.VDCMID != "" && !seen[g.VDCMID] {
			seen[g.VDCMID] = true
			ids = append(ids, g.VDCMID)
		}
	}
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := e.Pool.Query(ctx, `SELECT id::text, coalesce(nullif(name,''), nullif(device_name,''), mgmt_host) FROM vdcm WHERE id = ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// loadServicesWith is loadServices with another redundancy-point path and a list of services that are loaded whatever
// their path says (the services that own a group).
func (e *Engine) loadServicesWith(ctx context.Context, jsonPath string, also []string) ([]Service, error) {
	rows, err := e.Pool.Query(ctx, `SELECT s.id::text, s.name, p.graph
		FROM service s
		JOIN LATERAL (SELECT graph FROM service_path WHERE service_id = s.id ORDER BY version DESC LIMIT 1) p ON true
		WHERE s.retired_at IS NULL AND (jsonb_path_exists(p.graph, $1::jsonpath) OR s.id::text = ANY($2))
		ORDER BY s.id`, jsonPath, also)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		var s Service
		var raw []byte
		if err := rows.Scan(&s.ID, &s.Name, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &s.Graph); err != nil {
			e.log().Warn("unreadable service path", "service", s.ID, "error", err.Error())
			continue
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// rgroupOf is the path form of a stored group.
func rgroupOf(g redgroup.Group) path.RGroup {
	legs := make([]path.RLeg, len(g.Legs))
	for i, l := range g.Legs {
		legs[i] = path.RLeg{Entity: l.EntityID, Sub: l.Sub, Role: string(l.Role), Index: l.Index, Parent: l.Parent,
			Active: l.Active != nil && *l.Active, Name: l.Name}
	}
	return path.RGroup{ID: g.ID, Level: g.Level, Selection: g.Selection, Policy: g.Policy, Owner: g.OwnerEntityID, Legs: legs}
}

// ensureGroups gives every service the groups its owners have that its stored path does not hold (a path of the legacy
// model, or one that is not refreshed yet): a synthetic hop of the group's device carries them. Services whose path
// already holds a group keep it as it is.
func ensureGroups(svcs []Service, groups []redgroup.Group, owners map[string][]string, vdcmNames map[string]string) []Service {
	if len(groups) == 0 {
		return svcs
	}
	out := make([]Service, len(svcs))
	copy(out, svcs)
	for si := range out {
		s := &out[si]
		held := map[string]bool{}
		for _, st := range s.Graph.Stages {
			for _, h := range st.Hops {
				for _, g := range h.Groups {
					held[g.ID] = true
				}
			}
		}
		stages := append([]path.Stage(nil), s.Graph.Stages...)
		for _, g := range groups {
			mine := false
			for _, sid := range owners[g.OwnerEntityID] {
				if sid == s.ID {
					mine = true
				}
			}
			if !mine || held[g.ID] {
				continue
			}
			held[g.ID] = true
			rg := rgroupOf(g)
			placed, onPath := false, false
			for i := range stages {
				if stages[i].ReceiveOnly {
					continue
				}
				hops := append([]path.Hop(nil), stages[i].Hops...)
				for j := range hops {
					if hops[j].VDCM.ID != g.VDCMID {
						continue
					}
					onPath = true
					if hops[j].Active {
						hops[j].Groups = append(append([]path.RGroup(nil), hops[j].Groups...), rg)
						placed = true
						break
					}
				}
				if placed {
					stages[i].Hops = hops
					break
				}
			}
			// A device of the path that does not carry the service (a standby node) has no groups to judge here.
			if !placed && !onPath {
				stages = append(stages, path.Stage{Index: len(stages) + 1, Redundancy: path.RedNone, Hops: []path.Hop{{
					VDCM: path.VDCMRef{ID: g.VDCMID, Name: vdcmNames[g.VDCMID], Reachable: true}, Leg: path.LegMain, Active: true,
					Groups: []path.RGroup{rg}}}})
			}
		}
		s.Graph.Stages = stages
	}
	return out
}
