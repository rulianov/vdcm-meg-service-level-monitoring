package mask

import (
	"context"
	"sort"
	"time"

	"vdcm-monitor/internal/servicegroup"
)

// MaxScopeEntities bounds the entities one source or service rule can cover.
// A larger set means the correlation joined unrelated things; the rule then
// covers the first MaxScopeEntities (sorted by ID) and says so.
const MaxScopeEntities = 2000

// maxLinkHops bounds the walk over correlation links.
const maxLinkHops = 32

// Graph is what the expansion reads of the correlation result and the service
// membership. internal/mask.PGGraph reads the tables, MemGraph is a plain
// in-memory version for tests.
type Graph interface {
	// Neighbours returns the entities on the other end of usable correlation
	// links (status auto or pinned) of any of ids, in either direction.
	Neighbours(ctx context.Context, ids []string) ([]string, error)
	// CoMembers returns every live member of every live service that any of
	// ids is a member of (ids themselves included when they are members).
	CoMembers(ctx context.Context, ids []string) ([]string, error)
	// ServiceMembers returns the live member entities of the merged service the service belongs to: its own members and
	// those of every service that reads the same input service (internal/servicegroup). A service in no group, a retired
	// one or an unknown one stands for itself.
	ServiceMembers(ctx context.Context, serviceID string) ([]string, error)
}

// Expansion is the set of entities a source or service scope covers.
type Expansion struct {
	Entities  []string // sorted
	Truncated bool
}

// ExpandSource returns the entities covered by a source scope: the entity, the
// entities reachable from it over usable correlation links in either
// direction (transitively), and all live members of every service any of
// them belongs to. The membership step is applied once, not repeatedly: a
// source shared by a multi-programme stream covers all programmes of the
// stream, but the services of those programmes' other inputs do not widen the
// scope further.
func ExpandSource(ctx context.Context, g Graph, entityID string) (Expansion, error) {
	seen := map[string]bool{entityID: true}
	frontier := []string{entityID}
	for hop := 0; hop < maxLinkHops && len(frontier) > 0 && len(seen) <= MaxScopeEntities; hop++ {
		ns, err := g.Neighbours(ctx, frontier)
		if err != nil {
			return Expansion{}, err
		}
		frontier = frontier[:0]
		for _, n := range ns {
			if !seen[n] {
				seen[n] = true
				frontier = append(frontier, n)
			}
		}
	}
	linked := make([]string, 0, len(seen))
	for id := range seen {
		linked = append(linked, id)
	}
	sort.Strings(linked)
	members, err := g.CoMembers(ctx, linked)
	if err != nil {
		return Expansion{}, err
	}
	for _, m := range members {
		seen[m] = true
	}
	return finish(seen), nil
}

// ExpandService returns the live member entities of the merged service the service belongs to (see Graph).
func ExpandService(ctx context.Context, g Graph, serviceID string) (Expansion, error) {
	ms, err := g.ServiceMembers(ctx, serviceID)
	if err != nil {
		return Expansion{}, err
	}
	seen := make(map[string]bool, len(ms))
	for _, m := range ms {
		seen[m] = true
	}
	return finish(seen), nil
}

func finish(seen map[string]bool) Expansion {
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	e := Expansion{Entities: out}
	if len(out) > MaxScopeEntities {
		e.Entities, e.Truncated = out[:MaxScopeEntities], true
	}
	return e
}

// MemGraph is an in-memory Graph.
type MemGraph struct {
	// Links are the usable correlation links as (output entity, input entity).
	Links [][2]string
	// Services maps a service ID to its live member entities.
	Services map[string][]string
	// Groups are the merged services: a service stands for all the services of its group. Nil: every service alone.
	Groups *servicegroup.Groups
}

// Neighbours implements Graph.
func (g MemGraph) Neighbours(_ context.Context, ids []string) ([]string, error) {
	want := toSet(ids)
	var out []string
	for _, l := range g.Links {
		if want[l[0]] {
			out = append(out, l[1])
		}
		if want[l[1]] {
			out = append(out, l[0])
		}
	}
	return out, nil
}

// CoMembers implements Graph.
func (g MemGraph) CoMembers(_ context.Context, ids []string) ([]string, error) {
	want := toSet(ids)
	var out []string
	for _, members := range g.Services {
		hit := false
		for _, m := range members {
			if want[m] {
				hit = true
				break
			}
		}
		if hit {
			out = append(out, members...)
		}
	}
	return out, nil
}

// ServiceMembers implements Graph.
func (g MemGraph) ServiceMembers(_ context.Context, serviceID string) ([]string, error) {
	var out []string
	for _, id := range g.Groups.Members(serviceID) {
		out = append(out, g.Services[id]...)
	}
	return out, nil
}

func toSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// Compiled is a rule with its scope resolved, ready to match observations.
type Compiled struct {
	Rule Rule
	// Entities is the expanded scope of a source or service rule.
	Entities  map[string]struct{}
	Truncated bool
	// ExpandedAt is when the scope was expanded (the cache re-expands now and then).
	ExpandedAt time.Time
}

// Compile resolves the scope of r through g.
func Compile(ctx context.Context, g Graph, r Rule) (*Compiled, error) {
	c := &Compiled{Rule: r}
	var ex Expansion
	var err error
	switch r.Scope.Kind {
	case ScopeSource:
		ex, err = ExpandSource(ctx, g, r.Scope.EntityID)
	case ScopeService:
		ex, err = ExpandService(ctx, g, r.Scope.ServiceID)
	default:
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	c.Entities = make(map[string]struct{}, len(ex.Entities))
	for _, e := range ex.Entities {
		c.Entities[e] = struct{}{}
	}
	c.Truncated = ex.Truncated
	return c, nil
}

// InScope reports whether the observation lies inside the scope.
func (c *Compiled) InScope(o Observation) bool {
	switch c.Rule.Scope.Kind {
	case ScopeVDCM:
		if o.VDCMID != c.Rule.Scope.VDCMID {
			return false
		}
		return c.Rule.Scope.EntityID == "" || o.EntityID == c.Rule.Scope.EntityID
	case ScopeSource, ScopeService:
		if o.EntityID == "" {
			return false
		}
		_, ok := c.Entities[o.EntityID]
		return ok
	}
	return false
}

// Matches reports whether the rule's selector and scope both select the observation.
func (c *Compiled) Matches(o Observation) bool {
	return c.Rule.Selector.Matches(o) && c.InScope(o)
}
