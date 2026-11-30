package labexport

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/hostid"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
)

// ServiceState is one live service as the replay compares it: identity, what it is made of, and the picture of its path.
type ServiceState struct {
	ID, Name string
	// Members are "entity:role", sorted.
	Members []string
	// Sig is the picture: one line per stage (redundancy, group, mode, hops with leg and activity), one per cross-device edge,
	// and the protection verdict.
	Sig []string
	// Topology is the topology hash of the stored or the new path (path.TopologyHash: the live state left out): equal hashes mean no new
	// path version would be written.
	Topology string
	// SameTopology is Topology with the ids of the links left out: a replay creates its links afresh, so two replays of one lab never agree on
	// them, and a difference of rules shows only in the rest. Used by Compare.
	SameTopology string
	// Health is the stored health (the replay has no alarms: it only shows what the stored value was and what the updater computes).
	Health string
}

// Report is what a replay found.
type Report struct {
	// IdentityWritten is how many identities the first run wrote (P5); IdentityStored and IdentityUnreliable how many live services have one
	// at the end and how many of those are below the reliable threshold.
	IdentityWritten, IdentityStored, IdentityUnreliable int
	Old, New                                            map[string]*ServiceState
	// RetiredNow maps the ids retired by the replay to their forward ("" when none).
	RetiredNow map[string]string
	// Churn is what a further round of the engines wrote after the first settled, by service id (the engines changed a service in
	// turn: the Syncer and the correlation engine disagree about it). Empty when stable. A service in it is not stable whatever
	// the cause. The groups-model one of the lab (Syncast Sport, a role joined two ways) is fixed: an internal note that is not part of this repository.
	Churn map[string]string
	// ChurnOther is churn that is not about one service (a count of path versions).
	ChurnOther string
}

// Options of a replay.
type Options struct {
	// Model overrides the redundancy model of the export ("" keeps it).
	Model string
	// NameJoinOff switches the pair name join off.
	NameJoinOff bool
	// Hosts is the resolver whose table the correlation reads (nil: none).
	Hosts *hostid.Resolver
	// NoProgrammeSplit, NoFallbackNames and NoHostForms switch the corresponding rules off (the kill switches), to replay "before".
	NoProgrammeSplit, NoFallbackNames, NoHostForms, NoSafePairing bool
}

// Sig renders the picture of a path graph, for old and new alike.
func Sig(g path.Graph, mode string) []string {
	var out []string
	devOf := map[string]string{} // entity -> device name
	for _, st := range g.Stages {
		var hops []string
		for _, h := range st.Hops {
			act := "idle"
			if h.Active {
				act = "active"
			}
			hops = append(hops, fmt.Sprintf("%s(%s,%s)", h.VDCM.Name, h.Leg, act))
			for _, n := range append(append([]path.Node(nil), h.Inputs...), h.Outputs...) {
				devOf[n.Entity.EntityID] = h.VDCM.Name
			}
		}
		sort.Strings(hops)
		grp := ""
		if st.HAGroup != nil {
			grp = " group=" + st.HAGroup.Name + "/" + st.HAGroup.Mode
		}
		out = append(out, fmt.Sprintf("stage %d %s%s receiveOnly=%v: %s", st.Index, st.Redundancy, grp, st.ReceiveOnly, strings.Join(hops, " ")))
	}
	var edges []string
	for _, e := range g.Edges {
		if strings.HasPrefix(e.ID, "x:") {
			edges = append(edges, fmt.Sprintf("link %s -> %s %s", devOf[e.FromEntity], devOf[e.ToEntity], e.Label))
		}
	}
	sort.Strings(edges)
	out = append(out, edges...)
	var reasons []string
	for _, r := range path.ProtectionReasons(g, mode) {
		reasons = append(reasons, fmt.Sprintf("%v", r))
	}
	if len(reasons) > 0 {
		out = append(out, "protection: "+strings.Join(reasons, "; "))
	}
	if len(g.Diagnostics) > 0 {
		for _, d := range g.Diagnostics {
			out = append(out, "diagnostic: "+d.Code)
		}
	}
	return out
}

// topologyWithoutLinkIDs is path.TopologyHash of g with the ids of the cross-device links blanked.
func topologyWithoutLinkIDs(g path.Graph) string {
	raw, err := json.Marshal(g)
	if err != nil {
		return ""
	}
	var c path.Graph
	if err := json.Unmarshal(raw, &c); err != nil {
		return ""
	}
	for i := range c.Edges {
		c.Edges[i].LinkID = ""
	}
	h, _ := path.TopologyHash(c)
	return h
}

// OldState is the state of the lab as exported: stored live services, members and the latest stored path of each.
func (x *Export) OldState() map[string]*ServiceState {
	out := map[string]*ServiceState{}
	for _, s := range x.Services {
		if s.RetiredAt == nil {
			out[s.ID] = &ServiceState{ID: s.ID, Name: s.Name, Health: s.Health}
		}
	}
	for _, m := range x.Members {
		if s := out[m.ServiceID]; s != nil {
			s.Members = append(s.Members, m.EntityID+":"+m.Role)
		}
	}
	for _, p := range x.Paths {
		s := out[p.ServiceID]
		if s == nil {
			continue
		}
		var g path.Graph
		if err := json.Unmarshal(p.Graph, &g); err == nil {
			s.Sig = Sig(g, "failover")
			s.Topology, _ = path.TopologyHash(g)
			s.SameTopology = topologyWithoutLinkIDs(g)
		}
	}
	for _, s := range out {
		sort.Strings(s.Members)
	}
	return out
}

// Replay loads the export into the (empty, migrated) database behind pool and runs the real engines over it: the correlation
// engine, the Syncer of every device, the correlation engine again, and the path store. It returns the old and the new picture of
// every service. The Syncer and the engine run twice so that a fight between them shows as churn.
func Replay(ctx context.Context, pool *pgxpool.Pool, x *Export, o Options) (*Report, error) {
	if err := x.Load(ctx, pool); err != nil {
		return nil, err
	}
	model := x.Model()
	if o.Model != "" {
		model = o.Model
	}
	modelFn := func(context.Context) string { return model }
	clk := clock.Real{}
	yes := func(v bool) func(context.Context) bool { return func(context.Context) bool { return v } }
	eng := &correlation.Engine{Pool: pool, Clock: clk, Model: modelFn, Hosts: o.Hosts,
		NameJoinOff: yes(o.NameJoinOff), HostFormsOff: yes(o.NoHostForms),
		ProgrammeSplitOff: yes(o.NoProgrammeSplit), FallbackNamesOff: yes(o.NoFallbackNames), GenericNameJoinOff: yes(o.NoSafePairing)}
	syn := &service.Syncer{Pool: pool, Clock: clk, Model: modelFn,
		ProgrammeSplitOff: yes(o.NoProgrammeSplit), FallbackNamesOff: yes(o.NoFallbackNames)}
	var vids []string
	for _, v := range x.VDCM {
		vids = append(vids, v.ID)
	}
	sort.Strings(vids)
	sync := func() error {
		for _, v := range vids {
			if _, err := syn.Sync(ctx, v); err != nil {
				return fmt.Errorf("sync %s: %w", v, err)
			}
		}
		return nil
	}
	rep := &Report{Old: x.OldState(), RetiredNow: map[string]string{}, Churn: map[string]string{}}
	first, err := eng.RunOnce(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("correlation: %w", err)
	}
	if err := sync(); err != nil {
		return nil, err
	}
	if _, err := eng.RunOnce(ctx, true); err != nil {
		return nil, fmt.Errorf("correlation (second): %w", err)
	}
	if err := sync(); err != nil {
		return nil, err
	}
	// A third round must write nothing.
	before, err := serviceDump(ctx, pool)
	if err != nil {
		return nil, err
	}
	res, err := eng.RunOnce(ctx, true)
	if err != nil {
		return nil, err
	}
	if res.IdentityWritten > 0 {
		rep.ChurnOther += fmt.Sprintf("a further round wrote the identity of %d services; ", res.IdentityWritten)
	}
	if res.Changed() {
		mid, _ := serviceDump(ctx, pool)
		for k, v := range mid {
			if before[k] != v {
				rep.Churn[k] = "the correlation engine changed it in a further round"
			}
		}
		before = mid
	}
	sres := 0
	for _, v := range vids {
		r, err := syn.Sync(ctx, v)
		if err != nil {
			return nil, err
		}
		sres += r.Created + r.Updated + r.Retired
	}
	if sres > 0 || res.Changed() {
		after, err := serviceDump(ctx, pool)
		if err != nil {
			return nil, err
		}
		for k, v := range after {
			if before[k] != v {
				rep.Churn[k] += "; the Syncer changed it back"
			}
		}
	}

	// What the stored identity looks like after the first run: the export is of a schema without the columns, so every service starts
	// without one, as on a database that was just migrated.
	rep.IdentityWritten = first.IdentityWritten
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE identity_basis IS NOT NULL), count(*) FILTER (WHERE identity_confidence < $1::real)
		FROM service WHERE retired_at IS NULL`, service.ReliableIdentity).Scan(&rep.IdentityStored, &rep.IdentityUnreliable); err != nil {
		return nil, err
	}
	live, err := pool.Query(ctx, `SELECT id::text, name, health FROM service WHERE retired_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	rep.New = map[string]*ServiceState{}
	var ids []string
	for live.Next() {
		var s ServiceState
		if err := live.Scan(&s.ID, &s.Name, &s.Health); err != nil {
			return nil, err
		}
		rep.New[s.ID] = &s
		ids = append(ids, s.ID)
	}
	live.Close()
	ms, err := pool.Query(ctx, `SELECT m.service_id::text, m.entity_id::text, m.role FROM service_member m JOIN service s ON s.id=m.service_id WHERE s.retired_at IS NULL`)
	if err != nil {
		return nil, err
	}
	for ms.Next() {
		var sid, eid, role string
		if err := ms.Scan(&sid, &eid, &role); err != nil {
			return nil, err
		}
		if s := rep.New[sid]; s != nil {
			s.Members = append(s.Members, eid+":"+role)
		}
	}
	ms.Close()
	for _, s := range rep.New {
		sort.Strings(s.Members)
	}
	rs, err := pool.Query(ctx, `SELECT id::text, coalesce(forwarded_to::text,'') FROM service WHERE retired_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	oldRetired := map[string]bool{}
	for _, s := range x.Services {
		if s.RetiredAt != nil {
			oldRetired[s.ID] = true
		}
	}
	for rs.Next() {
		var id, fwd string
		if err := rs.Scan(&id, &fwd); err != nil {
			return nil, err
		}
		if !oldRetired[id] {
			rep.RetiredNow[id] = fwd
		}
	}
	rs.Close()

	ps := &path.Store{Pool: pool, Clock: clk, Model: modelFn}
	if _, err := ps.Refresh(ctx, ids); err != nil {
		return nil, fmt.Errorf("path: %w", err)
	}
	r2, err := ps.Refresh(ctx, ids)
	if err != nil {
		return nil, err
	}
	if r2.Created > 0 {
		rep.ChurnOther += fmt.Sprintf("path second refresh wrote %d versions", r2.Created)
	}
	for _, id := range ids {
		st, err := ps.Get(ctx, id, path.Selector{})
		if err != nil {
			continue // a service without a path (no members)
		}
		rep.New[id].Sig = Sig(st.Graph, "failover")
		rep.New[id].Topology, _ = path.TopologyHash(st.Graph)
		rep.New[id].SameTopology = topologyWithoutLinkIDs(st.Graph)
	}
	return rep, nil
}

// Diff lists, for every service that exists in the old or the new state, what changed. Services whose id, name, members and
// picture are equal are not listed. The result is sorted.
func (r *Report) Diff(deviceName func(entityID string) string) []string {
	var out []string
	ids := map[string]bool{}
	for id := range r.Old {
		ids[id] = true
	}
	for id := range r.New {
		ids[id] = true
	}
	var sorted []string
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		o, n := r.Old[id], r.New[id]
		switch {
		case o == nil:
			out = append(out, fmt.Sprintf("CREATED %s %q: %d members\n    %s", id, n.Name, len(n.Members), strings.Join(n.Sig, "\n    ")))
		case n == nil:
			fwd, ok := r.RetiredNow[id]
			how := "retired"
			if ok && fwd != "" {
				how = "retired, forwarded to " + fwd
			}
			out = append(out, fmt.Sprintf("RETIRED %s %q: %s", id, o.Name, how))
		default:
			var d []string
			if o.Name != n.Name {
				d = append(d, fmt.Sprintf("name %q -> %q", o.Name, n.Name))
			}
			if strings.Join(o.Members, ",") != strings.Join(n.Members, ",") {
				d = append(d, fmt.Sprintf("members %d -> %d", len(o.Members), len(n.Members)))
			}
			if strings.Join(o.Sig, "\n") != strings.Join(n.Sig, "\n") {
				d = append(d, "picture:\n      old: "+strings.Join(o.Sig, "\n           ")+"\n      new: "+strings.Join(n.Sig, "\n           "))
			}
			if len(d) > 0 {
				out = append(out, fmt.Sprintf("CHANGED %s %q: %s", id, n.Name, strings.Join(d, "; ")))
			}
		}
	}
	return out
}

// serviceDump describes the stored services (live and retired) as one line each, to see what a round changed.
func serviceDump(ctx context.Context, pool *pgxpool.Pool) (map[string]string, error) {
	rows, err := pool.Query(ctx, `SELECT s.id::text, s.name || ' anchor=' || s.anchor_key || ' retired=' || (s.retired_at IS NOT NULL)::text || ' fwd=' || coalesce(s.forwarded_to::text,'') || ' ch=' || s.channel_id || ' fn=' || s.functions::text || ' ro=' || s.receivers_omitted::text || ' ns=' || s.name_source ||
		' members=' || coalesce((SELECT string_agg(m.entity_id::text || ':' || m.role, ',' ORDER BY m.entity_id) FROM service_member m WHERE m.service_id=s.id), '')
		FROM service s`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, d string
		if err := rows.Scan(&id, &d); err != nil {
			return nil, err
		}
		out[id] = d
	}
	return out, rows.Err()
}

// Counts is what the first run after a deploy would write, lab-wide, from the replay: services created, services retired (and how many
// of them with no forward), services kept whose member set changed, and paths whose topology differs (a new path version).
type Counts struct {
	Created, Retired, RetiredNoForward, MembersChanged, PathsChanged, PathsNew int
}

// Counts compares the old and the new state.
func (r *Report) Counts() Counts {
	var c Counts
	for id, n := range r.New {
		o := r.Old[id]
		if o == nil {
			c.Created++
			c.PathsNew++
			continue
		}
		if strings.Join(o.Members, ",") != strings.Join(n.Members, ",") {
			c.MembersChanged++
		}
		if o.Topology != n.Topology {
			c.PathsChanged++
		}
	}
	for id := range r.Old {
		if r.New[id] == nil {
			c.Retired++
			if r.RetiredNow[id] == "" {
				c.RetiredNoForward++
			}
		}
	}
	return c
}

// Compare says which services differ between two replays of the same export (for example with a rule off and on): by id, their members
// and the topology of their path, and which ids exist in one only.
func Compare(a, b *Report) (diff []string) {
	ids := map[string]bool{}
	for id := range a.New {
		ids[id] = true
	}
	for id := range b.New {
		ids[id] = true
	}
	var sorted []string
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		x, y := a.New[id], b.New[id]
		switch {
		case x == nil:
			diff = append(diff, fmt.Sprintf("ONLY IN B %s %q (%d members)", id, y.Name, len(y.Members)))
		case y == nil:
			diff = append(diff, fmt.Sprintf("ONLY IN A %s %q (%d members)", id, x.Name, len(x.Members)))
		default:
			var d []string
			if x.Name != y.Name {
				d = append(d, fmt.Sprintf("name %q -> %q", x.Name, y.Name))
			}
			if strings.Join(x.Members, ",") != strings.Join(y.Members, ",") {
				d = append(d, fmt.Sprintf("members %d -> %d", len(x.Members), len(y.Members)))
			}
			if x.SameTopology != y.SameTopology {
				d = append(d, "path topology differs")
			}
			if len(d) > 0 {
				diff = append(diff, fmt.Sprintf("DIFFERS %s %q: %s", id, y.Name, strings.Join(d, "; ")))
			}
		}
	}
	return diff
}
