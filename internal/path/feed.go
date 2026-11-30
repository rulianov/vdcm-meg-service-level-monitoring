package path

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// The feed of an external leg: the owner rule "backup chain health" (docs/REDUNDANCY_DESIGN.md section 3, rule table).
//
// An external leg is a leg of a redundancy group whose input is fed by another device's service: the backup programme
// of a TS backup, a service alternate or an output alternate (RLeg.Upstream "external", the sender in RLeg.Candidates).
// Its own input on this device says only that a stream arrives. The chain that makes the stream on the sender device is
// that programme's own path: its input, its blocks, the output that feeds the leg. If that chain is degraded the backup
// cannot be trusted, even while the standby input still sees a signal.
//
// FillLegFeeds finds, for every leg of the groups it is given, the sender (the output of another device that the
// correlation linked to the leg's source), the backup service that holds that output, and the chain of that service's
// path that leads to the output (AncestorsOf, the definition of "the chain" the backup drawing uses too). The health of
// the nodes is the live health the path builder gives them (alarms, gauges, reachability), so the chain is judged by
// the same evidence as the service it belongs to. Nothing is read from a device: it is all in the database. Only the
// chain of that programme is taken, never the rest of the sender device, and only what carries: an input that does not
// carry (a standby of the backup service's own redundancy) and a hop that does not carry (the standby of a pair) are
// not part of the chain.

// FeedHoldDown is how long a worse chain health is kept after the chain looks better: the chain may flap, and so
// would the leg, the group and the alarm. The same 30 s the backup relations use (incident/backup.go).
const FeedHoldDown = 30 * time.Second

// feedHoldMax bounds the memory of the hold-down (one entry per external leg in practice).
const feedHoldMax = 4096

type feedHoldKey struct {
	group string
	pos   int
}

type feedHeld struct {
	feed *redgroup.LegFeed
	at   time.Time // the last time the chain was seen at least this bad
}

// feedHolds is the memory of the hold-down. It is per process, like the redundancy engine's memory: after a restart a
// chain is judged as it is.
var feedHolds = struct {
	mu sync.Mutex
	m  map[feedHoldKey]feedHeld
}{m: map[feedHoldKey]feedHeld{}}

func feedRank(h string) int {
	switch strings.ToUpper(h) {
	case redgroup.FeedAlarm:
		return 3
	case redgroup.FeedWarning:
		return 2
	case redgroup.FeedUnknown:
		return 1
	}
	return 0
}

// holdFeed applies the hold-down: the worst chain of the last FeedHoldDown is the chain of the leg. A worse chain is
// taken at once; a better one only after FeedHoldDown without a worse one.
func holdFeed(key feedHoldKey, f *redgroup.LegFeed, now time.Time) *redgroup.LegFeed {
	feedHolds.mu.Lock()
	defer feedHolds.mu.Unlock()
	held, ok := feedHolds.m[key]
	if ok && feedRank(f.Health) < feedRank(held.feed.Health) && now.Sub(held.at) < FeedHoldDown {
		return held.feed
	}
	if len(feedHolds.m) >= feedHoldMax {
		for k, v := range feedHolds.m {
			if now.Sub(v.at) > 10*time.Minute {
				delete(feedHolds.m, k)
			}
		}
	}
	feedHolds.m[key] = feedHeld{feed: f, at: now}
	return f
}

// resetFeedHolds forgets the hold-down (tests).
func resetFeedHolds() {
	feedHolds.mu.Lock()
	defer feedHolds.mu.Unlock()
	feedHolds.m = map[feedHoldKey]feedHeld{}
}

// FillLegFeeds sets LegFacts.Feed of the external legs of the groups in facts: the chain of the backup service behind the
// sender, with the live health of its nodes. A leg whose sender cannot be resolved to one service keeps no feed (the rule
// then judges its own input only, as before). An error leaves the facts as they are. Both facts loaders call it.
func FillLegFeeds(ctx context.Context, q Queryer, groups []redgroup.Group, facts map[string]redgroup.GroupFacts, now time.Time) error {
	feeds, err := LoadLegFeeds(ctx, q, groups, now)
	if err != nil {
		return err
	}
	for gid, byPos := range feeds {
		gf, ok := facts[gid]
		if !ok {
			continue
		}
		for pos, f := range byPos {
			if pos >= 0 && pos < len(gf.Legs) {
				gf.Legs[pos].Feed = holdFeed(feedHoldKey{gid, pos}, f, now)
			}
		}
	}
	return nil
}

// LoadLegFeeds reads the feeds of the legs of the groups: group id, then leg position. The hold-down is not applied.
func LoadLegFeeds(ctx context.Context, q Queryer, groups []redgroup.Group, now time.Time) (map[string]map[int]*redgroup.LegFeed, error) {
	out := map[string]map[int]*redgroup.LegFeed{}
	legIDs := map[string]bool{}
	for _, g := range groups {
		for _, l := range g.Legs {
			if l.EntityID != "" {
				legIDs[l.EntityID] = true
			}
		}
	}
	if len(legIDs) == 0 {
		return out, nil
	}

	// The source behind a leg endpoint: the endpoint itself, and its parents (the source of an input service).
	srcOf := map[string][]string{}
	all := map[string]bool{}
	for id := range legIDs {
		srcOf[id] = []string{id}
		all[id] = true
	}
	rows, err := q.Query(ctx, `SELECT to_entity::text, from_entity::text FROM entity_edge
		WHERE kind = 'contains' AND to_entity = ANY($1::text[]::uuid[]) ORDER BY 1, 2`, factKeys(legIDs))
	if err != nil {
		return nil, fmt.Errorf("feed: leg parents: %w", err)
	}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return nil, err
		}
		srcOf[child] = append(srcOf[child], parent)
		all[parent] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The senders: the outputs the correlation linked to those sources, resolved links only (an ambiguous link names no
	// sender). Several senders for one source (the twin devices of a pair) leave the leg without a feed.
	sendersOf := map[string]map[string]bool{} // source -> sender outputs
	senders := map[string]bool{}
	rows, err = q.Query(ctx, `SELECT l.to_entity::text, l.from_entity::text FROM link l
		WHERE l.status IN ('auto','pinned') AND l.to_entity = ANY($1::text[]::uuid[]) ORDER BY 1, 2`, factKeys(all))
	if err != nil {
		return nil, fmt.Errorf("feed: links: %w", err)
	}
	for rows.Next() {
		var to, from string
		if err := rows.Scan(&to, &from); err != nil {
			rows.Close()
			return nil, err
		}
		if sendersOf[to] == nil {
			sendersOf[to] = map[string]bool{}
		}
		sendersOf[to][from] = true
		senders[from] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(senders) == 0 {
		return out, nil
	}

	// A sender that is a member of the service of the group owner is the main stream of that service (in_service): not
	// an external leg.
	owners := map[string]bool{}
	for _, g := range groups {
		if g.OwnerEntityID != "" {
			owners[g.OwnerEntityID] = true
		}
	}
	inService := map[[2]string]bool{} // owner, sender
	rows, err = q.Query(ctx, `SELECT DISTINCT o.entity_id::text, mm.entity_id::text
		FROM service_member o
		JOIN service s ON s.id = o.service_id AND s.retired_at IS NULL
		JOIN service_member mm ON mm.service_id = o.service_id AND mm.entity_id = ANY($2::text[]::uuid[])
		WHERE o.entity_id = ANY($1::text[]::uuid[]) AND o.role NOT IN ('`+service.RoleReceiver+`','`+service.RoleLeg+`')`,
		factKeys(owners), factKeys(senders))
	if err != nil {
		return nil, fmt.Errorf("feed: owner services: %w", err)
	}
	for rows.Next() {
		var o, s string
		if err := rows.Scan(&o, &s); err != nil {
			rows.Close()
			return nil, err
		}
		inService[[2]string{o, s}] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The backup service of a sender: the live service that carries the output (not as a receiver or a leg). When several
	// do, the one that holds the leg's source as a receiver is the programme of the backup (the correlation's rule); more
	// than one left, or none, is not resolved.
	type svcRef struct{ id, name string }
	carriers := map[string][]svcRef{} // sender -> services
	rows, err = q.Query(ctx, `SELECT m.entity_id::text, s.id::text, s.name FROM service_member m
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
		WHERE m.entity_id = ANY($1::text[]::uuid[]) AND m.role NOT IN ('`+service.RoleReceiver+`','`+service.RoleLeg+`')
		ORDER BY s.name, s.id`, factKeys(senders))
	if err != nil {
		return nil, fmt.Errorf("feed: sender services: %w", err)
	}
	for rows.Next() {
		var e string
		var r svcRef
		if err := rows.Scan(&e, &r.id, &r.name); err != nil {
			rows.Close()
			return nil, err
		}
		carriers[e] = append(carriers[e], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	receives := map[string]map[string]bool{} // source -> services that hold it as a receiver
	rows, err = q.Query(ctx, `SELECT m.entity_id::text, m.service_id::text FROM service_member m
		WHERE m.entity_id = ANY($1::text[]::uuid[]) AND m.role = '`+service.RoleReceiver+`'`, factKeys(all))
	if err != nil {
		return nil, fmt.Errorf("feed: receivers: %w", err)
	}
	for rows.Next() {
		var e, s string
		if err := rows.Scan(&e, &s); err != nil {
			rows.Close()
			return nil, err
		}
		if receives[e] == nil {
			receives[e] = map[string]bool{}
		}
		receives[e][s] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Resolve every leg to (sender output, backup service).
	type target struct {
		sender string
		svc    svcRef
	}
	targets := map[feedHoldKey]target{} // group id, leg position
	needed := map[string]bool{}         // service ids
	for _, g := range groups {
		for pos, l := range g.Legs {
			if l.EntityID == "" || l.Role == redgroup.RoleVirtual {
				continue
			}
			var sender string
			var srcs []string
			ambiguous := false
			for _, src := range srcOf[l.EntityID] {
				for s := range sendersOf[src] {
					if sender != "" && sender != s {
						ambiguous = true
					}
					sender = s
					srcs = append(srcs, src)
				}
			}
			if sender == "" || ambiguous || inService[[2]string{g.OwnerEntityID, sender}] {
				continue
			}
			cands := carriers[sender]
			var chosen []svcRef
			for _, c := range cands {
				for _, src := range srcs {
					if receives[src][c.id] {
						chosen = append(chosen, c)
						break
					}
				}
			}
			if len(chosen) == 0 && len(cands) == 1 {
				chosen = cands
			}
			if len(chosen) != 1 {
				continue
			}
			targets[feedHoldKey{g.ID, pos}] = target{sender, chosen[0]}
			needed[chosen[0].id] = true
		}
	}
	if len(targets) == 0 {
		return out, nil
	}

	// The live graph of each backup service. A service the builder fails on (or that has no path) gives no feed.
	ids := factKeys(needed)
	inputs, err := load(ctx, q, ids, appsettings.ModelGroups, now)
	if err != nil {
		return nil, fmt.Errorf("feed: load backup services: %w", err)
	}
	graphs := map[string]Graph{}
	for id, in := range inputs {
		g, berr := Checked(*in, BuildGroups)
		if berr != nil {
			slog.Default().Warn("feed: building the path of the backup service failed", "service", id, "error", berr.Error())
			continue
		}
		graphs[id] = g
	}
	names, err := loadFeedAlarms(ctx, q, ids)
	if err != nil {
		return nil, err
	}

	chains := map[[2]string]*redgroup.LegFeed{} // service, sender
	for key, t := range targets {
		ck := [2]string{t.svc.id, t.sender}
		f, done := chains[ck]
		if !done {
			if g, ok := graphs[t.svc.id]; ok {
				f = feedChainOf(g, inputs[t.svc.id], t.sender, names)
				if f != nil {
					f.Service, f.ServiceID = t.svc.name, t.svc.id
				}
			}
			chains[ck] = f
		}
		if f == nil {
			continue
		}
		if out[key.group] == nil {
			out[key.group] = map[int]*redgroup.LegFeed{}
		}
		out[key.group][key.pos] = f
	}
	return out, nil
}

// feedAlarm is an open alarm of a backup service, by the node that shows it.
type feedAlarm struct {
	name, severity, category string
}

// loadFeedAlarms reads the open alarms bound to the members of the services (ours, the red| alarms, excluded: a
// redundancy alarm of the backup service's own groups is not a failure of its chain). By entity id.
func loadFeedAlarms(ctx context.Context, q Queryer, serviceIDs []string) (map[string][]feedAlarm, error) {
	out := map[string][]feedAlarm{}
	rows, err := q.Query(ctx, `SELECT DISTINCT a.entity_id::text, a.name, a.severity, a.category, a.opened_at
		FROM alarm a JOIN service_member m ON m.entity_id = a.entity_id
		WHERE m.service_id = ANY($1::text[]::uuid[]) AND a.state IN ('open','flapping','clearing') AND a.severity <> 'info'
		  AND NOT (a.origin = 'monitor' AND starts_with(a.identity_key, $2))
		ORDER BY a.opened_at, a.name`, serviceIDs, redundancyAlarmPrefix)
	if err != nil {
		return nil, fmt.Errorf("feed: alarms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a feedAlarm
		var at time.Time
		if err := rows.Scan(&id, &a.name, &a.severity, &a.category, &at); err != nil {
			return nil, err
		}
		out[id] = append(out[id], a)
	}
	return out, rows.Err()
}

// feedCarrier is the node or block that shows the alarms of a member: an input service shows on its source, an output
// service on its output TS, a profile on its processing service, a packager format on its packager (the builder's carrier).
func feedCarrier(in *Input, id string) string {
	kind := map[string]vdcm.Kind{}
	for _, m := range in.Members {
		kind[m.ID] = m.Kind
	}
	want := map[vdcm.Kind]vdcm.Kind{
		vdcm.KindInputService:   vdcm.KindSource,
		vdcm.KindOutputService:  vdcm.KindOutputTS,
		vdcm.KindProfile:        vdcm.KindProcessingService,
		vdcm.KindPackagerFormat: vdcm.KindPackager,
	}[kind[id]]
	if want == "" {
		return id
	}
	for _, e := range in.Edges {
		if e.Kind == vdcm.EdgeContains && e.To == id && kind[e.From] == want {
			return e.From
		}
	}
	return id
}

// feedChainOf cuts the chain that leads to the sender output out of the live graph of the backup service: the elements
// that are ancestors of the output (AncestorsOf), in signal order (stage, then input, block, output), without what does
// not carry. nil when the graph does not draw the output or nothing of it leads there.
func feedChainOf(g Graph, in *Input, output string, alarms map[string][]feedAlarm) *redgroup.LegFeed {
	drawn := false
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Outputs {
				if n.Entity.EntityID == output {
					drawn = true
				}
			}
		}
	}
	if !drawn {
		return nil
	}
	keep := AncestorsOf(g, output)

	byNode := map[string][]feedAlarm{}
	for ent, as := range alarms {
		c := feedCarrier(in, ent)
		byNode[c] = append(byNode[c], as...)
	}

	f := &redgroup.LegFeed{Nodes: []redgroup.LegFeedNode{}, Health: redgroup.FeedOK}
	seen := map[string]bool{}
	add := func(h Hop, kind, id, label, sub, health string, affected bool) {
		if seen[id] {
			return
		}
		seen[id] = true
		health = normFeedHealth(health)
		f.Nodes = append(f.Nodes, redgroup.LegFeedNode{Kind: kind, EntityID: id, VDCMID: h.VDCM.ID, VDCMName: h.VDCM.Name,
			Label: label, Sub: sub, Health: health})
		if health == redgroup.FeedOK {
			return
		}
		if feedRank(health) > feedRank(f.Health) {
			f.Health = health
		}
		f.Reasons = append(f.Reasons, nodeReason(label, h.VDCM.Name, health, !h.VDCM.Reachable, affected, byNode[id]))
	}
	for _, st := range g.Stages {
		if st.ReceiveOnly {
			continue
		}
		stageHasActive := false
		for _, h := range st.Hops {
			if h.Active {
				stageHasActive = true
			}
		}
		for _, h := range st.Hops {
			if h.ReceiveOnly || (stageHasActive && !h.Active) {
				continue // the standby of a pair does not carry the programme
			}
			for _, n := range h.Inputs {
				if keep[n.Entity.EntityID] && n.Active {
					add(h, "input", n.Entity.EntityID, n.Entity.Label, n.Entity.Protocol, n.Health, n.AffectedBy != "")
				}
			}
			for _, b := range h.Blocks {
				if keep[b.ID] {
					add(h, "block", b.ID, b.Label, b.Type, b.Health, b.AffectedBy != "")
				}
			}
			for _, n := range h.Outputs {
				if keep[n.Entity.EntityID] {
					add(h, "output", n.Entity.EntityID, n.Entity.Label, n.Entity.Protocol, n.Health, n.AffectedBy != "")
				}
			}
		}
	}
	if len(f.Nodes) == 0 {
		return nil
	}
	return f
}

// normFeedHealth maps the health words of a node to the four of the contract; anything else is read as OK (MAINTENANCE
// is a mask, not a failure).
func normFeedHealth(h string) string {
	switch strings.ToUpper(h) {
	case redgroup.FeedAlarm, redgroup.FeedWarning, redgroup.FeedUnknown:
		return strings.ToUpper(h)
	}
	return redgroup.FeedOK
}

// nodeReason is the reason line of an unhealthy node of the chain: its worst alarm, else why it is unknown, else its state.
func nodeReason(label, device, health string, unreachable, affected bool, alarms []feedAlarm) string {
	name := label
	if device != "" {
		name = label + " on " + device
	}
	if len(alarms) > 0 {
		sort.SliceStable(alarms, func(i, j int) bool {
			return healthRank(service.AlarmHealth(alarms[i].category, alarms[i].severity)) < healthRank(service.AlarmHealth(alarms[j].category, alarms[j].severity))
		})
		a := alarms[0]
		s := fmt.Sprintf("%s alarm %s (%s)", name, a.name, a.severity)
		if len(alarms) > 1 {
			s += fmt.Sprintf(" and %d more", len(alarms)-1)
		}
		return s
	}
	switch {
	case health == redgroup.FeedUnknown && unreachable:
		return fmt.Sprintf("%s unknown: the device does not answer", name)
	case health == redgroup.FeedUnknown:
		return fmt.Sprintf("%s unknown", name)
	case affected:
		return fmt.Sprintf("%s state %s (affected by an upstream alarm)", name, health)
	}
	return fmt.Sprintf("%s state %s", name, health)
}
