package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redundancy"
	"vdcm-monitor/internal/service"
)

// Options of one analysis.
type Options struct {
	// Model is the model whose result is compared with the stored services; "groups" is the only one that differs.
	Model string
	// Now is the time facts and records are taken at.
	Now time.Time
}

// Service changes, as in the shadow records (redgroup.ShadowRecord, scope membership).
const (
	ChangeSame    = "same"    // the stored service stays, members unchanged
	ChangeKeep    = "keep"    // the stored service keeps its id, members changed
	ChangeCreate  = "create"  // a service only the new model has
	ChangeRetire  = "retire"  // a stored service the new model does not have, nothing took its place
	ChangeForward = "forward" // a stored service retired and forwarded to another one
)

// Reason says why a service is created. Clear is false when no stored service can be named as its origin.
type Reason struct {
	Kind  string `json:"kind"` // split | loopthrough_split | new
	Text  string `json:"text"`
	Clear bool   `json:"clear"`

	origin string // the stored id the service was split off, when there is one
}

// LegReport is one leg of a group.
type LegReport struct {
	Entity    string `json:"entity"`
	Role      string `json:"role"`
	Index     int    `json:"index"`
	Active    *bool  `json:"active,omitempty"`
	InService bool   `json:"inService"`           // the leg endpoint is carried by the service itself, not only referenced
	Programme string `json:"programme,omitempty"` // same | other | "" (not decided in a dry run)
}

// GroupReport is one redundancy group of a service in the groups model.
type GroupReport struct {
	ID        string      `json:"id"`
	Level     string      `json:"level"`
	Selection string      `json:"selection"`
	Mode      string      `json:"mode,omitempty"`
	Owner     string      `json:"owner"`
	Source    string      `json:"source"` // stored | edges: where the group came from
	Legs      []LegReport `json:"legs"`
	State     string      `json:"state"`
	Basis     string      `json:"basis"`
	Note      string      `json:"note,omitempty"`

	st redgroup.GroupState // the evaluated state, for the state record
}

// PathReport compares the legacy graph of a stored service with the groups graph of the service after the switch.
type PathReport struct {
	Built      bool     `json:"built"`
	Err        string   `json:"error,omitempty"`
	Before     bool     `json:"before"` // a legacy graph exists (a created service has none)
	HashBefore string   `json:"hashBefore,omitempty"`
	HashAfter  string   `json:"hashAfter,omitempty"`
	Same       bool     `json:"same"`
	Groups     int      `json:"groups"`
	Legs       int      `json:"legs"`
	Diff       []string `json:"diff,omitempty"`
}

// ServiceReport is one live service before and after.
type ServiceReport struct {
	ID            string   `json:"id,omitempty"` // the stored id, "" for a created service
	Name          string   `json:"name"`
	Change        string   `json:"change"`
	MembersBefore int      `json:"membersBefore"`
	MembersAfter  int      `json:"membersAfter"`
	Devices       []string `json:"devices,omitempty"`
	Gained        []string `json:"gained,omitempty"`
	Lost          []string `json:"lost,omitempty"`
	ForwardTo     string   `json:"forwardTo,omitempty"` // "<name> #<id>"
	Reason        *Reason  `json:"reason,omitempty"`
	RelBefore     []string `json:"relationsBefore,omitempty"`
	RelAfter      []string `json:"relationsAfter,omitempty"`
	Path          PathReport
	Groups        []GroupReport `json:"groups,omitempty"`
	CreatedFrom   []string      `json:"createdFrom,omitempty"` // for a kept service: services split off it

	anchor string // created services
	sig    string // a digest of the members' descriptions: the tie-break of the order of services that share a name (the ids are random)
}

// Summary is the table printed first.
type Summary struct {
	Before, After                               int
	Same, Keep, Create, Retire, Forward         int
	RetireNoForward, CreateNoReason             int
	Gained, Lost, CreatedMembers                int
	RelBefore, RelAfter, RelAdd, RelRemove      int
	Groups                                      map[string]int // by level
	States                                      map[string]int // by group state
	PathsSame, PathsChanged, PathsNew, PathsErr int
}

// Report is the result of an analysis.
type Report struct {
	Model    string
	Services []ServiceReport
	Summary  Summary
	Records  []redgroup.ShadowRecord
	Problems []string
}

// Analyse runs the dry run and everything the report needs. It only reads: the dry run and every query here run in
// read-only transactions on a pool whose sessions are read-only.
func Analyse(ctx context.Context, pool *pgxpool.Pool, o Options) (*Report, error) {
	if o.Now.IsZero() {
		o.Now = time.Now().UTC()
	}
	res, err := correlation.DryRunAt(ctx, pool, o.Model, nil, o.Now)
	if err != nil {
		return nil, err
	}
	snap := res.Snapshot
	r := &Report{Model: o.Model}

	ent := map[string]correlation.Entity{}
	for _, e := range snap.Entities {
		ent[e.ID] = e
	}
	dev := map[string]string{}
	for _, d := range snap.Devices {
		dev[d.ID] = d.Name
	}
	desc := func(id string) string {
		e, ok := ent[id]
		if !ok {
			return id
		}
		return fmt.Sprintf("%s:%s:%s", dev[e.VDCMID], e.Kind, e.Name)
	}
	stored := map[string]correlation.ExistingService{}
	holder := map[string][]string{} // entity -> stored services that carry it (not as receiver)
	for _, s := range snap.Services {
		stored[s.ID] = s
		for id, role := range s.Members {
			if role != service.RoleReceiver {
				holder[id] = append(holder[id], s.ID)
			}
		}
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// The path inputs, once for the legacy graph of the stored services and once as the groups model reads them; the
	// groups inputs are pooled so that a service the plan creates or changes can be assembled from its planned members.
	legacyIn, err := path.LoadInputs(ctx, tx, nil, appsettings.ModelLegacy, o.Now)
	if err != nil {
		return nil, fmt.Errorf("path inputs: %w", err)
	}
	groupsIn, err := path.LoadInputs(ctx, tx, nil, appsettings.ModelGroups, o.Now)
	if err != nil {
		return nil, fmt.Errorf("path inputs (groups): %w", err)
	}
	pool2 := newInputPool(groupsIn)

	// The live state of every group, from the live flags (entity_status), alarms and reachability.
	states := map[string]redgroup.GroupState{}
	if facts, err := redundancy.LoadGroupFacts(ctx, tx, res.Groups, o.Now); err != nil {
		r.Problems = append(r.Problems, "reading the live facts of the groups failed: "+err.Error())
	} else {
		for _, g := range res.Groups {
			if f, ok := facts[g.ID]; ok && g.Level.Evaluated() {
				states[g.ID] = redgroup.Evaluate(f)
			}
		}
	}
	storedGroup := map[string]bool{}
	var haveTables bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass('redundancy_group') IS NOT NULL`).Scan(&haveTables); err == nil && haveTables {
		rows, err := tx.Query(ctx, `SELECT id FROM redundancy_group`)
		if err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					storedGroup[id] = true
				}
			}
			rows.Close()
		}
	}

	// Relations by service, from the dry run's records.
	relBefore, relAfter := map[string][]string{}, map[string][]string{}
	for _, rec := range res.Records {
		if rec.Scope != "relation" {
			continue
		}
		mainID, _ := rec.Detail["mainId"].(string)
		line := fmt.Sprintf("%v (%v, %v)", rec.Detail["backup"], rec.Detail["kind"], orDash(rec.Detail["legRole"]))
		switch rec.Change {
		case "same":
			relBefore[mainID] = append(relBefore[mainID], line)
			relAfter[mainID] = append(relAfter[mainID], line)
			r.Summary.RelBefore++
			r.Summary.RelAfter++
		case "remove":
			relBefore[mainID] = append(relBefore[mainID], line+" [removed]")
			r.Summary.RelBefore++
			r.Summary.RelRemove++
		case "add":
			relAfter[mainID] = append(relAfter[mainID], line+" [added]")
			r.Summary.RelAfter++
			r.Summary.RelAdd++
		}
	}

	// How a service of the plan looks after.
	nameOf := func(id string) string {
		if s, ok := stored[id]; ok {
			return fmt.Sprintf("%s #%s", s.Name, short(id))
		}
		return id
	}
	sigOf := func(members map[string]string) string {
		parts := make([]string, 0, len(members))
		for id, role := range members {
			parts = append(parts, desc(id)+"|"+role)
		}
		sort.Strings(parts)
		sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
		return hex.EncodeToString(sum[:8])
	}
	devicesOf := func(members map[string]string) []string {
		set := map[string]bool{}
		for id := range members {
			if e, ok := ent[id]; ok {
				set[dev[e.VDCMID]] = true
			}
		}
		return sortedKeys(set)
	}
	groupsOf := func(members map[string]string) []GroupReport {
		var out []GroupReport
		for _, g := range res.Groups {
			role, ok := members[g.OwnerEntityID]
			if !ok || role == service.RoleReceiver || role == service.RoleLeg {
				continue
			}
			gr := GroupReport{ID: g.ID, Level: string(g.Level), Selection: string(g.Selection), Mode: g.Policy.Mode, Owner: desc(g.OwnerEntityID), Source: "edges"}
			if storedGroup[g.ID] {
				gr.Source = "stored"
			}
			for _, l := range g.Legs {
				lr := LegReport{Entity: "virtual alternate", Role: string(l.Role), Index: l.Index, Active: l.Active, Programme: l.Programme}
				if l.EntityID != "" {
					lr.Entity = desc(l.EntityID)
					if lrole, in := members[l.EntityID]; in && lrole != service.RoleReceiver {
						lr.InService = true
					}
				}
				gr.Legs = append(gr.Legs, lr)
			}
			if st, ok := states[g.ID]; ok {
				gr.State, gr.Basis, gr.Note, gr.st = string(st.State), st.Basis, st.Note, st
			} else if !g.Level.Evaluated() {
				gr.State = "not evaluated" // an input_url group: the monitor makes no statement about it
			} else {
				gr.State, gr.st = "unknown", redgroup.GroupState{GroupID: g.ID, State: redgroup.StateUnknown}
			}
			out = append(out, gr)
		}
		return out
	}
	pathOf := func(id string, want correlation.XService, withAfter bool, hasBefore bool) PathReport {
		var p PathReport
		var before path.Graph
		if hasBefore {
			if in, ok := legacyIn[id]; ok {
				if g, err := safeBuild(func() (path.Graph, error) { return path.Build(*in), nil }); err == nil {
					before, p.Before = g, true
				}
			}
		}
		if !withAfter {
			return p
		}
		in := pool2.assemble(want, id)
		after, err := safeBuild(func() (path.Graph, error) { return path.BuildGroups(*in) })
		if err != nil {
			p.Err = err.Error()
			return p
		}
		p.Built = true
		if p.HashAfter, err = path.TopologyHash(after); err != nil {
			p.Err = err.Error()
			p.Built = false
			return p
		}
		for _, st := range after.Stages {
			for _, h := range st.Hops {
				p.Groups += len(h.Groups)
				for _, g := range h.Groups {
					p.Legs += len(g.Legs)
				}
			}
		}
		if p.Before {
			p.HashBefore, _ = path.TopologyHash(before)
			p.Diff = diffLines(structure(before), structure(after))
			p.Same = len(p.Diff) == 0
		}
		return p
	}

	// Kept and retired stored services, then the created ones.
	forwardedFrom := map[string][]string{}
	for _, u := range res.Plan.Keep {
		name := u.Existing.Name
		if u.Existing.NameSource == "derived" {
			name = u.Want.Name
		}
		sr := ServiceReport{ID: u.Existing.ID, Name: name, Change: ChangeSame, MembersBefore: len(u.Existing.Members), MembersAfter: len(u.Want.Members),
			Devices: devicesOf(u.Want.Members), sig: sigOf(u.Want.Members)}
		for id, role := range u.Want.Members {
			if old, ok := u.Existing.Members[id]; !ok || old != role {
				sr.Gained = append(sr.Gained, fmt.Sprintf("%s (%s)", desc(id), role))
			}
		}
		for id, role := range u.Existing.Members {
			if nw, ok := u.Want.Members[id]; !ok || nw != role {
				sr.Lost = append(sr.Lost, fmt.Sprintf("%s (%s)", desc(id), role))
			}
		}
		sort.Strings(sr.Gained)
		sort.Strings(sr.Lost)
		if len(sr.Gained)+len(sr.Lost) > 0 {
			sr.Change = ChangeKeep
		}
		sr.RelBefore, sr.RelAfter = relBefore[u.Existing.ID], relAfter[u.Existing.ID]
		sr.Groups = groupsOf(u.Want.Members)
		sr.Path = pathOf(u.Existing.ID, u.Want, true, true)
		r.Services = append(r.Services, sr)
	}
	for _, rt := range res.Plan.Retire {
		s := stored[rt.ID]
		sr := ServiceReport{ID: rt.ID, Name: s.Name, Change: ChangeRetire, MembersBefore: len(s.Members), Devices: devicesOf(s.Members),
			RelBefore: relBefore[rt.ID], sig: sigOf(s.Members)}
		if rt.ForwardTo != "" {
			sr.Change = ChangeForward
			sr.ForwardTo = nameOf(rt.ForwardTo)
		}
		sr.Path = pathOf(rt.ID, correlation.XService{}, false, true)
		r.Services = append(r.Services, sr)
	}
	for _, w := range res.Plan.Create {
		sr := ServiceReport{Name: w.Name, Change: ChangeCreate, MembersAfter: len(w.Members), Devices: devicesOf(w.Members), anchor: w.Anchor, sig: sigOf(w.Members)}
		sr.RelAfter = relAfter["new:"+w.Anchor]
		sr.Groups = groupsOf(w.Members)
		sr.Path = pathOf("", w, true, false)
		reason := reasonFor(w, stored, holder, snap.Edges, ent, dev, nameOf)
		sr.Reason = &reason
		if reason.origin != "" {
			forwardedFrom[reason.origin] = append(forwardedFrom[reason.origin], w.Name)
		}
		r.Services = append(r.Services, sr)
	}
	for i := range r.Services {
		if r.Services[i].ID != "" {
			sort.Strings(forwardedFrom[r.Services[i].ID])
			r.Services[i].CreatedFrom = forwardedFrom[r.Services[i].ID]
		}
	}
	sort.SliceStable(r.Services, func(i, j int) bool {
		a, b := r.Services[i], r.Services[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Change != b.Change {
			return a.Change < b.Change
		}
		if a.sig != b.sig {
			return a.sig < b.sig
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.anchor < b.anchor
	})

	r.summarise(len(snap.Services))
	r.Records = res.Records
	r.addRecords(o.Now)
	r.problems()
	return r, nil
}

// reasonFor says why a created service exists: the stored service its members came from.
func reasonFor(w correlation.XService, stored map[string]correlation.ExistingService, holder map[string][]string, edges []correlation.Edge,
	ent map[string]correlation.Entity, dev map[string]string, nameOf func(string) string) Reason {
	count := map[string]int{}
	delivery := map[string]int{}
	for id, role := range w.Members {
		for _, sid := range holder[id] {
			count[sid]++
			if role == service.RoleOutput || role == service.RoleDecodeOut || role == service.RoleOutputTS {
				delivery[sid]++
			}
		}
	}
	type cand struct {
		id   string
		n, d int
		name string
	}
	var cands []cand
	for sid, n := range count {
		cands = append(cands, cand{sid, n, delivery[sid], stored[sid].Name})
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.d != b.d {
			return a.d > b.d
		}
		if a.n != b.n {
			return a.n > b.n
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
	if len(cands) == 0 {
		return Reason{Kind: "new", Text: "no member of it is in a stored service: nothing says where it comes from", Clear: false}
	}
	top := cands[0]
	// What joined them in the legacy model: the in-device edge kinds between the new service's members and the origin's.
	kinds := map[string]bool{}
	origin := stored[top.id].Members
	for _, e := range edges {
		_, fromW := w.Members[e.From]
		_, toW := w.Members[e.To]
		_, fromO := origin[e.From]
		_, toO := origin[e.To]
		if (fromW && toO && !toW) || (toW && fromO && !fromW) {
			switch e.Kind {
			case "alternate", "backup", "merge", "ts_backup":
				kinds[string(e.Kind)] = true
			}
		}
	}
	via := ""
	if len(kinds) > 0 {
		via = "; the legacy model joined them through " + strings.Join(sortedKeys(kinds), "/") + " edges"
	}
	kind := "split"
	text := fmt.Sprintf("split off %s: %d of its members (%d delivery) are now a service of their own%s", nameOf(top.id), top.n, top.d, via)
	if strings.Contains(w.Anchor, "ltts:") {
		kind = "loopthrough_split"
		text = fmt.Sprintf("loop-through transport stream split per programme, out of %s (%d of its members, %d delivery)", nameOf(top.id), top.n, top.d)
	}
	return Reason{Kind: kind, Text: text, Clear: true, origin: top.id}
}

// summarise fills the counters.
func (r *Report) summarise(nStored int) {
	s := &r.Summary
	s.Before = nStored
	s.Groups, s.States = map[string]int{}, map[string]int{}
	for _, sr := range r.Services {
		switch sr.Change {
		case ChangeSame:
			s.Same++
		case ChangeKeep:
			s.Keep++
			s.Gained += len(sr.Gained)
			s.Lost += len(sr.Lost)
		case ChangeCreate:
			s.Create++
			s.CreatedMembers += sr.MembersAfter
		case ChangeRetire:
			s.Retire++
			s.RetireNoForward++
		case ChangeForward:
			s.Retire++
			s.Forward++
		}
		if sr.Change != ChangeRetire && sr.Change != ChangeForward {
			s.After++
			for _, g := range sr.Groups {
				s.Groups[g.Level]++
				s.States[g.State]++
			}
			switch {
			case sr.Path.Err != "":
				s.PathsErr++
			case !sr.Path.Built:
			case !sr.Path.Before:
				s.PathsNew++
			case sr.Path.Same:
				s.PathsSame++
			default:
				s.PathsChanged++
			}
		}
		if sr.Reason != nil && !sr.Reason.Clear {
			s.CreateNoReason++
		}
	}
}

// addRecords adds the path and state records to the dry run's membership and relation records.
func (r *Report) addRecords(now time.Time) {
	for i := range r.Records {
		r.Records[i].RunAt = now
	}
	for _, sr := range r.Services {
		if sr.Change == ChangeRetire || sr.Change == ChangeForward || !sr.Path.Built && sr.Path.Err == "" {
			continue
		}
		change := "same"
		diff := sr.Path.Diff
		if diff == nil {
			diff = []string{}
		}
		d := map[string]any{"hashBefore": sr.Path.HashBefore, "hashAfter": sr.Path.HashAfter, "groups": sr.Path.Groups, "legs": sr.Path.Legs, "diff": diff}
		if sr.Path.Err != "" {
			change = "topology"
			d["error"] = sr.Path.Err
		} else if !sr.Path.Same {
			change = "topology"
		}
		r.Records = append(r.Records, redgroup.ShadowRecord{RunAt: now, Scope: "path", ServiceID: sr.ID, Subject: sr.Name, Change: change, Detail: d})
		for _, g := range sr.Groups {
			if g.st.GroupID == "" {
				continue // not evaluated (input_url)
			}
			r.Records = append(r.Records, redgroup.StateRecord(now, sr.ID, g.ID, g.st, true))
		}
	}
	sort.SliceStable(r.Records, func(i, j int) bool {
		a, b := r.Records[i], r.Records[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		if a.Change != b.Change {
			return a.Change < b.Change
		}
		if da, db := fmt.Sprint(a.Detail), fmt.Sprint(b.Detail); da != db {
			return da < db // the service ids are random: what the records say orders them first
		}
		return a.ServiceID < b.ServiceID
	})
}

// problems lists what must stop the switch: a retire without a forward, a create without a clear reason, a groups graph
// that could not be built.
func (r *Report) problems() {
	for _, sr := range r.Services {
		switch {
		case sr.Change == ChangeRetire:
			r.Problems = append(r.Problems, fmt.Sprintf("retired without a forward: %s #%s (%d members): its history would have no successor", sr.Name, short(sr.ID), sr.MembersBefore))
		case sr.Change == ChangeCreate && sr.Reason != nil && !sr.Reason.Clear:
			r.Problems = append(r.Problems, fmt.Sprintf("created without a clear reason: %s (%d members): %s", sr.Name, sr.MembersAfter, sr.Reason.Text))
		}
		if sr.Path.Err != "" {
			r.Problems = append(r.Problems, fmt.Sprintf("the groups path of %s could not be built: %s", sr.Name, sr.Path.Err))
		}
	}
}

// OK reports whether nothing stops the switch.
func (r *Report) OK() bool { return len(r.Problems) == 0 }

func orDash(v any) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return "-"
}

func short(id string) string {
	if len(id) >= 8 {
		return id[:8]
	}
	return id
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// safeBuild runs a graph builder and turns a panic into an error: a dry run must report, not crash.
func safeBuild(f func() (path.Graph, error)) (g path.Graph, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return f()
}

// structure lists the structure of a graph, one line per hop, input, group and leg (health and counts are not structure).
func structure(g path.Graph) []string {
	var out []string
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			p := fmt.Sprintf("stage %d %s", st.Index, h.VDCM.Name)
			out = append(out, fmt.Sprintf("%s leg=%s active=%v", p, h.Leg, h.Active))
			for _, n := range h.Inputs {
				out = append(out, fmt.Sprintf("%s input %q role=%s active=%v", p, n.Entity.Label, n.Role, n.Active))
			}
			for _, rg := range h.Groups {
				out = append(out, fmt.Sprintf("%s group %s level=%s selection=%s mode=%q", p, rg.ID, rg.Level, rg.Selection, rg.Policy.Mode))
				for i, l := range rg.Legs {
					out = append(out, fmt.Sprintf("%s group %s leg %d role=%s entity=%s via=%s active=%v upstream=%s", p, rg.ID, i, l.Role, l.Entity, l.Via, l.Active, l.Upstream))
				}
			}
		}
	}
	return out
}

// diffLines lists the lines only in a ("- ") and only in b ("+ "), in order.
func diffLines(a, b []string) []string {
	in := func(list []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range list {
			m[x] = true
		}
		return m
	}
	ina, inb := in(a), in(b)
	out := []string{}
	for _, x := range a {
		if !inb[x] {
			out = append(out, "- "+x)
		}
	}
	for _, x := range b {
		if !ina[x] {
			out = append(out, "+ "+x)
		}
	}
	return out
}
