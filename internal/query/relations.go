package query

import (
	"context"
	"sort"
	"strings"

	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
)

// A service that is the backup of another service (docs/PROPOSAL_BACKUP_SERVICE.md, internal/service/relations.go).
// The relation is derived from the ts_backup edges at read time; nothing is stored. A service carries the relations
// it takes part in, seen from itself: kind backed_up_by says that the other service is its backup, backup_of that it
// is the backup of the other one. Kind is generic: a later kind (a slate, a regional variant) adds a value, not a model.

const (
	relBackedUpBy = "backed_up_by"
	relBackupOf   = "backup_of"
)

// relationIssue is the worst open alarm of the other service.
type relationIssue struct {
	Name     string `json:"name"`
	Severity string `json:"severity"`
	Category string `json:"category"`
}

// relationVia is the backup input the relation goes through.
type relationVia struct {
	EntityID string `json:"entityId"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Label    string `json:"label"`
}

// serviceRelation is one relation, from the point of view of the service the response is about. ServiceID, Name,
// Health, AlarmCount and WorstIssue describe the other service, the one on the far side of the relation.
type serviceRelation struct {
	Kind string `json:"kind"`
	// Level is the kind of redundancy behind the relation (service.BackupRelation.Kind: ts_backup, svc_alternate or
	// out_alternate); absent for a relation read from the legacy model, which is a TS backup.
	Level string `json:"level,omitempty"`
	// LegRole is the role of the backup leg in its group: backup, alternate or merged; absent means backup. An
	// alternate is program switching, not protection.
	LegRole    string         `json:"legRole,omitempty"`
	ServiceID  string         `json:"serviceId"`
	Name       string         `json:"name"`
	Health     string         `json:"health"`
	AlarmCount int            `json:"alarmCount"`
	WorstIssue *relationIssue `json:"worstIssue,omitempty"`
	Active     bool           `json:"active"`
	Index      int            `json:"index"`
	Via        relationVia    `json:"via"`
}

// relatedService is what a relation says about the other service.
type relatedService struct {
	Name       string
	Health     string
	AlarmCount int
	Worst      *relationIssue
}

// relationsOf builds the relations of one unit (a merged service: its member service ids) from the pairs that involve
// any member. The other service is shown as its own row and is never merged, even when it is a merged service itself.
// A pair whose other service or backup input is unknown (it disappeared between the reads) is left out. Twin edges
// on the two devices of a high-availability pair name the same two services at the same index: one relation, the one
// that is active when only one is. The order is by index, then by name.
func relationsOf(members []string, pairs []service.BackupRelation, other map[string]relatedService, via map[string]relationVia) []serviceRelation {
	mine := make(map[string]bool, len(members))
	for _, m := range members {
		mine[m] = true
	}
	type key struct {
		self, other string
		kind, level string
		index       int
	}
	at := map[key]int{}
	out := []serviceRelation{}
	add := func(self, kind, otherID string, p service.BackupRelation) {
		o, ok := other[otherID]
		v, vok := via[p.BackupEntity]
		if !ok || !vok {
			return
		}
		r := serviceRelation{Kind: kind, Level: p.Kind, LegRole: p.LegRole, ServiceID: otherID, Name: o.Name, Health: o.Health, AlarmCount: o.AlarmCount,
			WorstIssue: o.Worst, Active: p.Active, Index: p.Index, Via: v}
		k := key{self, otherID, kind, p.Kind, p.Index}
		if i, dup := at[k]; dup {
			if !out[i].Active && r.Active {
				out[i] = r
			}
			return
		}
		at[k] = len(out)
		out = append(out, r)
	}
	for _, p := range pairs {
		if mine[p.MainID] {
			add(p.MainID, relBackedUpBy, p.BackupID, p)
		}
		if mine[p.BackupID] {
			add(p.BackupID, relBackupOf, p.MainID, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.ServiceID < b.ServiceID
	})
	return out
}

// withRelations fills Relations of the merged services in the map (keyed by group id, as unitSummaries returns it).
// It adds two small queries, and only when a relation exists at all: the pairs of the services of the page, then the
// details of the other services and of the backup inputs. Paging, counting and filtering are not touched. A failure
// leaves the relations empty: the page is still right without them.
func (h *Handlers) withRelations(ctx context.Context, mm *servicegroup.Groups, units map[string]serviceSummary) {
	members := map[string][]string{}
	var ids []string
	for g := range units {
		members[g] = mm.Members(g)
		ids = append(ids, members[g]...)
	}
	if len(ids) == 0 {
		return
	}
	pairs, err := service.LoadBackupRelations(ctx, h.Pool, ids...)
	if err != nil || len(pairs) == 0 {
		return
	}
	in := map[string]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var others, entities []string
	seenO, seenE := map[string]bool{}, map[string]bool{}
	for _, p := range pairs {
		for _, o := range []struct {
			id   string
			mine bool
		}{{p.BackupID, in[p.MainID]}, {p.MainID, in[p.BackupID]}} {
			if o.mine && !seenO[o.id] {
				seenO[o.id] = true
				others = append(others, o.id)
			}
		}
		if !seenE[p.BackupEntity] {
			seenE[p.BackupEntity] = true
			entities = append(entities, p.BackupEntity)
		}
	}
	other, via, err := h.relationDetails(ctx, others, entities)
	if err != nil {
		return
	}
	for g, u := range units {
		u.Relations = relationsOf(members[g], pairs, other, via)
		units[g] = u
	}
}

// relationDetails reads, for the other services of the relations, the name, the health, the number of open alarms
// and the worst one (the same alarm states and the same order the service summaries use), and for the backup inputs
// the entity label and the device.
func (h *Handlers) relationDetails(ctx context.Context, serviceIDs, entityIDs []string) (map[string]relatedService, map[string]relationVia, error) {
	rows, err := h.Pool.Query(ctx, `
SELECT s.id::text, s.name, s.health,
  (SELECT count(*) FROM service_member m JOIN alarm a ON a.entity_id=m.entity_id AND a.state IN ('open','flapping','clearing') WHERE m.service_id=s.id),
  w.name, w.severity, w.category
FROM service s
LEFT JOIN LATERAL (
  SELECT a.name, a.severity, a.category
  FROM service_member m
  JOIN alarm a ON a.entity_id = m.entity_id AND a.state IN ('open','flapping','clearing')
  WHERE m.service_id = s.id
  ORDER BY `+severityRankSQL+`, a.opened_at LIMIT 1
) w ON true
WHERE s.id = ANY($1::uuid[]) AND s.retired_at IS NULL`, serviceIDs)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	other := map[string]relatedService{}
	for rows.Next() {
		var id string
		var r relatedService
		var wName, wSev, wCat *string
		if err := rows.Scan(&id, &r.Name, &r.Health, &r.AlarmCount, &wName, &wSev, &wCat); err != nil {
			return nil, nil, err
		}
		if wName != nil {
			r.Worst = &relationIssue{Name: *wName, Severity: deref(wSev), Category: deref(wCat)}
		}
		other[id] = r
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()
	vrows, err := h.Pool.Query(ctx, `SELECT e.id::text, v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
		coalesce(nullif(e.name,''), e.sw_ref)
		FROM entity e JOIN vdcm v ON v.id = e.vdcm_id WHERE e.id = ANY($1::uuid[])`, entityIDs)
	if err != nil {
		return nil, nil, err
	}
	defer vrows.Close()
	via := map[string]relationVia{}
	for vrows.Next() {
		var v relationVia
		if err := vrows.Scan(&v.EntityID, &v.VDCMID, &v.VDCMName, &v.Label); err != nil {
			return nil, nil, err
		}
		via[v.EntityID] = v
	}
	return other, via, vrows.Err()
}
