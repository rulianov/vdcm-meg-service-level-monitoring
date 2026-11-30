package sla

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Failover kinds, as in the event table.
const (
	KindFailover   = "failover"
	KindSwitchBack = "switch_back"
)

// PathHop is a hop of a stored path version (table hop).
type PathHop struct {
	Stage    int
	VDCMID   string
	VDCMName string
	Leg      string
	Active   bool
	// HAMode is the mode of the pair the hop belongs to: "active_active" for a pair whose devices both carry the
	// service, "" otherwise.
	HAMode string
}

// PathVersion is a stored version of a service path.
type PathVersion struct {
	ServiceID string
	Version   int
	At        time.Time
	Hops      []PathHop
}

// Failover is a change of the active leg at one stage of a service.
type Failover struct {
	ServiceID string
	At        time.Time
	// Kind is KindFailover when traffic moved to a backup or pool leg, and
	// KindSwitchBack when it returned to the main leg.
	Kind  string
	Stage int
	// From and To describe the active hop before and after, "name (leg)".
	From, To string
	// Source: "path" (derived from two versions of the stored path) or
	// "event" (a failover event someone recorded).
	Source string
}

func activeKey(hops []PathHop, stage int) (key string, legs []string, desc string) {
	var parts, names []string
	for _, h := range hops {
		if h.Stage == stage && h.Active {
			parts = append(parts, h.VDCMID+"|"+h.Leg)
			names = append(names, h.VDCMName+" ("+h.Leg+")")
			legs = append(legs, h.Leg)
		}
	}
	sort.Strings(parts)
	sort.Strings(names)
	return strings.Join(parts, ","), legs, strings.Join(names, ", ")
}

// activeActiveStage reports whether any hop of the stage in the version belongs to an active/active pair.
func activeActiveStage(hops []PathHop, stage int) bool {
	for _, h := range hops {
		if h.Stage == stage && h.HAMode == "active_active" {
			return true
		}
	}
	return false
}

// DeriveFailovers finds the changes of the active leg between consecutive
// versions of each service's path. Nothing else writes failover events yet,
// but the path model carries which leg is active, so a version in which a
// stage's active hop differs from the previous version's is a failover (or a
// switch-back when the new active leg is the main one). A stage that has no
// active hop on either side (the path was unresolved) is not a failover.
// Versions of several services may be mixed; they need not be sorted.
func DeriveFailovers(versions []PathVersion) []Failover {
	by := map[string][]PathVersion{}
	for _, v := range versions {
		by[v.ServiceID] = append(by[v.ServiceID], v)
	}
	var out []Failover
	for id, vs := range by {
		sort.Slice(vs, func(i, j int) bool {
			if !vs[i].At.Equal(vs[j].At) {
				return vs[i].At.Before(vs[j].At)
			}
			return vs[i].Version < vs[j].Version
		})
		for i := 1; i < len(vs); i++ {
			prev, cur := vs[i-1], vs[i]
			stages := map[int]bool{}
			for _, h := range cur.Hops {
				stages[h.Stage] = true
			}
			order := make([]int, 0, len(stages))
			for s := range stages {
				order = append(order, s)
			}
			sort.Ints(order)
			for _, stage := range order {
				pk, _, pd := activeKey(prev.Hops, stage)
				ck, legs, cd := activeKey(cur.Hops, stage)
				if pk == "" || ck == "" || pk == ck {
					continue
				}
				if activeActiveStage(cur.Hops, stage) || activeActiveStage(prev.Hops, stage) {
					continue
				}
				kind := KindFailover
				main := true
				for _, l := range legs {
					if l != "main" {
						main = false
					}
				}
				if main {
					kind = KindSwitchBack
				}
				out = append(out, Failover{ServiceID: id, At: cur.At, Kind: kind, Stage: stage, From: pd, To: cd, Source: "path"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		if out[i].ServiceID != out[j].ServiceID {
			return out[i].ServiceID < out[j].ServiceID
		}
		return out[i].Stage < out[j].Stage
	})
	return out
}

// pathVersions loads the versions computed in the period plus the newest one
// before it per service (the baseline the first one is compared with).
func (s *Store) pathVersions(ctx context.Context, ids []string, w Span) ([]PathVersion, error) {
	rows, err := s.Pool.Query(ctx, `
WITH inwin AS (
  SELECT service_id, version, computed_at FROM service_path
  WHERE service_id = ANY($1::uuid[]) AND computed_at >= $2 AND computed_at < $3
), prev AS (
  SELECT DISTINCT ON (service_id) service_id, version, computed_at FROM service_path
  WHERE service_id = ANY($1::uuid[]) AND computed_at < $2 ORDER BY service_id, computed_at DESC
), sel AS (SELECT * FROM inwin UNION ALL SELECT * FROM prev)
SELECT sel.service_id::text, sel.version, sel.computed_at, h.stage, h.vdcm_id::text,
       `+vdcmName("v")+`, h.leg, h.active, h.ha_mode
FROM sel JOIN hop h ON h.service_id = sel.service_id AND h.path_version = sel.version
         JOIN vdcm v ON v.id = h.vdcm_id
ORDER BY sel.service_id, sel.computed_at, sel.version, h.stage, h.vdcm_id`, ids, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PathVersion
	type verKey struct {
		sid string
		ver int
	}
	idx := map[verKey]int{}
	for rows.Next() {
		var sid string
		var ver int
		var at time.Time
		var h PathHop
		if err := rows.Scan(&sid, &ver, &at, &h.Stage, &h.VDCMID, &h.VDCMName, &h.Leg, &h.Active, &h.HAMode); err != nil {
			return nil, err
		}
		k := verKey{sid, ver}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, PathVersion{ServiceID: sid, Version: ver, At: at})
		}
		out[i].Hops = append(out[i].Hops, h)
	}
	return out, rows.Err()
}

// Failovers returns the failovers and switch-backs of the services in the
// period: those recorded as events, and those derived from the path versions
// (a derived one is dropped when a recorded one of the same kind is within two
// minutes, so that a recorder added later does not double the count).
func (s *Store) Failovers(ctx context.Context, ids []string, w Span) ([]Failover, error) {
	if len(ids) == 0 || w.Empty() {
		return nil, nil
	}
	vs, err := s.pathVersions(ctx, ids, w)
	if err != nil {
		return nil, err
	}
	derived := DeriveFailovers(vs)

	rows, err := s.Pool.Query(ctx, `SELECT service_id::text, at, kind, payload->>'stage', coalesce(payload->>'from',''), coalesce(payload->>'to','')
		FROM event WHERE kind IN ('failover','switch_back') AND service_id = ANY($1::uuid[]) AND at >= $2 AND at < $3 ORDER BY at`,
		ids, w.From, w.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recorded []Failover
	for rows.Next() {
		var f Failover
		var stage *string
		if err := rows.Scan(&f.ServiceID, &f.At, &f.Kind, &stage, &f.From, &f.To); err != nil {
			return nil, err
		}
		f.Source = "event"
		recorded = append(recorded, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := recorded
	for _, d := range derived {
		dup := false
		for _, r := range recorded {
			if r.ServiceID == d.ServiceID && r.Kind == d.Kind && absDur(r.At.Sub(d.At)) <= 2*time.Minute {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
