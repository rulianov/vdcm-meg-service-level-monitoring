// Package servicegroup derives the merged service: one entry for the services that are technically one service,
// because they read the same input service and only go through different processing stages (a decoder and a
// loop-through gateway fed by one program, for example).
//
// A group is a connected component of the live services linked by a shared input service (entity kind
// input_service, not removed). A member whose role is receiver does not link: it only receives the stream and
// forwards none of it. A member whose role is leg does not link either: in the groups model a leg is an input the
// service CHOOSES BETWEEN (the standby input of an alternate, a backup, a TS backup), not one it carries, and the
// service that carries it stays a service of its own (docs/REDUNDANCY_REBUILD.md: "membership never unions across
// alternate, backup or merge"). Linking through a leg would join an alternate programme to the service it is the
// alternate of, so its problems would count against the main and the merged name could be the alternate's. Services
// that merely share a source TS are not linked either: a multiplex source carries different programs.
//
// Nothing here is stored. The groups are computed from service_member, entity and service on request, so a
// discovery that changes the members splits or joins a group at once, and no migration is needed. The services keep
// their own ids, alarms, incidents, rules and history; the group id is the smallest member id, so it is a real
// service id that every per-service endpoint already accepts (docs/ARCHITECTURE.md, "Merged service").
package servicegroup

import (
	"context"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/service"
)

// LinkingMemberSQL is the condition, on a service_member row aliased m, that the member carries the input: only such
// a member links services into a merged service. A receiver only receives, a leg is a standby input of another
// service's redundancy group. Every query that asks which services share an input service uses it.
const LinkingMemberSQL = `m.role NOT IN ('` + service.RoleReceiver + `','` + service.RoleLeg + `')`

// edgesSQL lists, for every input service that more than one live service carries (receiver and leg members left
// out), the ids of those services. An entity that belongs to one service only links nothing and is not returned.
const edgesSQL = `
SELECT array_agg(DISTINCT m.service_id::text)
FROM service_member m
JOIN entity e ON e.id = m.entity_id AND e.kind = 'input_service' AND e.removed_at IS NULL
JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
WHERE ` + LinkingMemberSQL + `
GROUP BY m.entity_id
HAVING count(DISTINCT m.service_id) > 1`

// Querier is the part of pgxpool.Pool (or pgx.Tx) the loader needs.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Groups is the set of merged services at one moment. Only services that have a partner are in it; every other
// service is a group of its own.
type Groups struct {
	of      map[string]string   // service id -> group id
	members map[string][]string // group id -> member ids, sorted
}

// Empty returns groups in which every service stands alone.
func Empty() *Groups { return &Groups{of: map[string]string{}, members: map[string][]string{}} }

// Build joins the sets of services that read one input service into groups (union-find, transitive). A set of fewer
// than two services links nothing. The group id is the smallest member id, compared as text.
func Build(sets [][]string) *Groups {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb { // the smaller id stays the root, so the root is the group id
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}
	for _, set := range sets {
		if len(set) < 2 {
			continue
		}
		for _, id := range set {
			if _, ok := parent[id]; !ok {
				parent[id] = id
			}
		}
		for _, id := range set[1:] {
			union(set[0], id)
		}
	}
	g := Empty()
	for id := range parent {
		root := find(id)
		g.of[id] = root
		g.members[root] = append(g.members[root], id)
	}
	for _, m := range g.members {
		sort.Strings(m)
	}
	return g
}

// Load reads the groups from the database.
func Load(ctx context.Context, q Querier) (*Groups, error) {
	rows, err := q.Query(ctx, edgesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sets [][]string
	for rows.Next() {
		var ids []string
		if err := rows.Scan(&ids); err != nil {
			return nil, err
		}
		sets = append(sets, ids)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return Build(sets), nil
}

// GroupOf is the id of the group the service belongs to: its own id when it has no partner.
func (g *Groups) GroupOf(id string) string {
	if g == nil {
		return id
	}
	if root, ok := g.of[id]; ok {
		return root
	}
	return id
}

// Members lists the live services of the group that the service belongs to, the smallest id first; just the service
// itself when it stands alone (this includes a retired or unknown id: it resolves to itself).
func (g *Groups) Members(id string) []string {
	if g == nil {
		return []string{id}
	}
	if root, ok := g.of[id]; ok {
		return append([]string(nil), g.members[root]...)
	}
	return []string{id}
}

// Expand widens a list of service ids to every live member of the merged service each one belongs to: the one
// mechanism by which a rule, silence, window, mask or purge that names a service applies to the whole merged service.
// The result has no duplicates and keeps the order in which the ids first appear (the members of one id smallest
// first). What is stored stays the list the user picked: it is expanded each time it is evaluated, so a later change
// of the membership is followed. A member that has left the group is not covered unless it was named itself; an id of
// a retired or unknown service stands for itself. A nil Groups expands nothing. Never nil.
func (g *Groups) Expand(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		for _, m := range g.Members(id) {
			if _, dup := seen[m]; !dup {
				seen[m] = struct{}{}
				out = append(out, m)
			}
		}
	}
	return out
}

// Covers reports whether the service is covered by a list of service ids once the list is expanded: it is listed
// itself or it is a member of the merged service of one that is.
func (g *Groups) Covers(listed []string, service string) bool {
	for _, id := range listed {
		if id == service {
			return true
		}
		if g == nil {
			continue
		}
		if root, ok := g.of[id]; ok && g.of[service] == root {
			return true
		}
	}
	return false
}

// Merged lists the groups of more than one service, by group id.
func (g *Groups) Merged() map[string][]string { return g.members }

// Pairs returns the grouping as two parallel arrays (service id, group id) for the services that have a partner:
// the form a query takes as `unnest($1::uuid[], $2::uuid[])`. Never nil, so it is sent as an empty array.
func (g *Groups) Pairs() (services, groups []string) {
	services, groups = []string{}, []string{}
	ids := make([]string, 0, len(g.of))
	for id := range g.of {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		services = append(services, id)
		groups = append(groups, g.of[id])
	}
	return services, groups
}

// Resolver finds the group of a service id on demand. A nil Resolver treats every service as alone, so a handler
// built without one keeps its per-service behaviour.
type Resolver struct{ Q Querier }

// Load reads the current groups.
func (r *Resolver) Load(ctx context.Context) (*Groups, error) {
	if r == nil || r.Q == nil {
		return Empty(), nil
	}
	return Load(ctx, r.Q)
}

// Members returns the live member ids of the group the service belongs to (the service alone when it has no partner
// or when the lookup fails: a failed lookup must cost the aggregation, not the page).
func (r *Resolver) Members(ctx context.Context, id string) []string {
	g, err := r.Load(ctx)
	if err != nil {
		return []string{id}
	}
	return g.Members(id)
}

// Canonical is the group id of the service.
func (r *Resolver) Canonical(ctx context.Context, id string) string {
	g, err := r.Load(ctx)
	if err != nil {
		return id
	}
	return g.GroupOf(id)
}

// Labels names the merged services of the ids (see Labels). A failed lookup of the groups falls back to every service
// alone, so the names still show.
func (r *Resolver) Labels(ctx context.Context, ids []string) (map[string]Label, error) {
	if r == nil || r.Q == nil {
		return map[string]Label{}, nil
	}
	g, err := r.Load(ctx)
	if err != nil {
		g = Empty()
	}
	return Labels(ctx, r.Q, g, ids)
}

// Grouper is what the per-service endpoints need to answer for a whole merged service; *Resolver is the
// implementation. A nil Grouper (in a handler) means every service stands alone.
type Grouper interface {
	// Members lists the live services of the merged service the id belongs to, the smallest id first.
	Members(ctx context.Context, id string) []string
	// Canonical is the id of the merged service (its group id).
	Canonical(ctx context.Context, id string) string
}

var _ Grouper = (*Resolver)(nil)

// Named is a member service with the name it carries, for the name rule. Main says that the member is the main service
// of redundancy groups: it holds a redundancy group as its owner (HoldsGroupsSQL).
type Named struct {
	ID, Name string
	Main     bool
}

// NameKey is how names are compared: without regard to case and surrounding white space.
func NameKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// HoldsGroupsSQL is the condition, over a service aliased with the given alias, that the service is the main service of
// redundancy groups: it carries (role other than receiver and leg) the owner entity of a stored redundancy group. The
// groups model stores that group on the main; a backup or alternate programme is only a leg of it (or a service of its
// own that holds no group of this owner).
func HoldsGroupsSQL(alias string) string {
	return `EXISTS (SELECT 1 FROM service_member hm JOIN redundancy_group hg ON hg.owner_entity = hm.entity_id
	   WHERE hm.service_id = ` + alias + `.id AND hm.role NOT IN ('` + service.RoleReceiver + `','` + service.RoleLeg + `'))`
}

// PickName applies the name rule of a merged service. The names are those of the members that are the main service of
// redundancy groups (Named.Main) when there is any: the identity of a service is its main, never a service that only
// backs it up, and it does not change when the signal is carried by a backup (docs/ARCHITECTURE.md, "Merged service").
// Among the candidates the most frequent name (compared with NameKey) wins; a tie goes to the smallest key in byte
// order; the spelling is the one most of the members that carry it use (commonest), never the one of the smallest id: ids
// differ between installations that watch the same devices. others are the other distinct names of all the members, spelled
// by the same rule, in order of their keys; never nil.
// A service named by an operator keeps that name: it is the stored name of the member, which discovery never
// re-derives.
func PickName(members []Named) (name string, others []string) {
	ms := members
	hasMain := false
	for _, m := range ms {
		hasMain = hasMain || m.Main
	}
	count := map[string]int{}
	spelled := map[string]map[string]int{} // key -> spelling -> members, among the candidates
	every := map[string]map[string]int{}   // the same over all the members
	for _, m := range ms {
		k := NameKey(m.Name)
		if every[k] == nil {
			every[k] = map[string]int{}
		}
		every[k][m.Name]++
		if hasMain && !m.Main {
			continue
		}
		count[k]++
		if spelled[k] == nil {
			spelled[k] = map[string]int{}
		}
		spelled[k][m.Name]++
	}
	spelling := map[string]string{}
	for k, sp := range spelled {
		spelling[k] = commonest(sp)
	}
	all := map[string]string{}
	for k, sp := range every {
		all[k] = commonest(sp)
	}
	best, first := "", true
	for k, n := range count {
		if first || n > count[best] || (n == count[best] && k < best) {
			best, first = k, false
		}
	}
	others = []string{}
	for k, sp := range all {
		if k != best {
			others = append(others, sp)
		}
	}
	sort.Slice(others, func(i, j int) bool { return NameKey(others[i]) < NameKey(others[j]) })
	return spelling[best], others
}

// commonest is the spelling with the largest count; among equals one without surrounding white space, then the smallest in byte order.
func commonest(counts map[string]int) string {
	best, first := "", true
	padded := func(v string) bool { return strings.TrimSpace(v) != v }
	for v, n := range counts {
		switch {
		case first, n > counts[best]:
		case n < counts[best]:
			continue
		case padded(v) != padded(best):
			if padded(v) {
				continue
			}
		case v > best:
			continue
		}
		best, first = v, false
	}
	return best
}

// Label is how a stored service id is shown: the name of the merged service it belongs to and how many services
// that is. A service that is not in a group (or is retired) is a merged service of one, shown by its own name.
type Label struct {
	Name        string `json:"name"`
	MemberCount int    `json:"memberCount"`
}

// Labels names the merged service of each id, with its member count, by the name rule of PickName (the rule the
// service list uses). An id that is no service is left out. Retired services keep their own name. The groups g are
// the ones to read the membership from (nil: everything alone).
func Labels(ctx context.Context, q Querier, g *Groups, ids []string) (map[string]Label, error) {
	out := map[string]Label{}
	if len(ids) == 0 {
		return out, nil
	}
	want := g.Expand(ids)
	rows, err := q.Query(ctx, `SELECT s.id::text, s.name, `+HoldsGroupsSQL("s")+` FROM service s WHERE s.id::text = ANY($1::text[])`, want)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	mains := map[string]bool{}
	for rows.Next() {
		var id, name string
		var main bool
		if err := rows.Scan(&id, &name, &main); err != nil {
			return nil, err
		}
		names[id], mains[id] = name, main
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := names[id]; !ok {
			continue
		}
		var ms []Named
		for _, m := range g.Members(id) {
			if n, ok := names[m]; ok {
				ms = append(ms, Named{ID: m, Name: n, Main: mains[m]})
			}
		}
		name, _ := PickName(ms)
		out[id] = Label{Name: name, MemberCount: len(ms)}
	}
	return out, nil
}

// ForwardedTo follows forwarded_to from a retired service to the live service it was merged into (at most eight
// steps, as correlation.FollowForwards). ok is false for a live, an unknown, or a retired service nothing took over.
// An old link to a service that was merged opens the service that carries it now.
func ForwardedTo(ctx context.Context, q Querier, id string) (target string, ok bool) {
	rows, err := q.Query(ctx, `
WITH RECURSIVE ch(cur, depth) AS (
  SELECT forwarded_to, 1 FROM service WHERE id = $1::uuid AND retired_at IS NOT NULL AND forwarded_to IS NOT NULL
  UNION ALL
  SELECT s.forwarded_to, ch.depth + 1 FROM ch JOIN service s ON s.id = ch.cur
  WHERE s.retired_at IS NOT NULL AND s.forwarded_to IS NOT NULL AND ch.depth < 8)
SELECT ch.cur::text FROM ch JOIN service l ON l.id = ch.cur AND l.retired_at IS NULL ORDER BY ch.depth LIMIT 1`, id)
	if err != nil {
		return "", false
	}
	defer rows.Close()
	if rows.Next() && rows.Scan(&target) == nil {
		return target, true
	}
	return "", false
}
