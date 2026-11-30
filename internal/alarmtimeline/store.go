package alarmtimeline

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
)

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsID reports whether s has the shape of an id; ids are checked before they reach the database.
func IsID(s string) bool { return uuidRE.MatchString(s) }

// PGStore reads alarm intervals from PostgreSQL.
type PGStore struct {
	Pool *pgxpool.Pool
	// Groups, if set, makes a service scope the whole merged service (internal/servicegroup): the alarms of every
	// member service, each once.
	Groups servicegroup.Grouper
}

// serviceIDs returns the live member services of the merged service the id belongs to (the id alone without Groups).
func (p PGStore) serviceIDs(ctx context.Context, id string) []string {
	if p.Groups == nil {
		return []string{id}
	}
	return p.Groups.Members(ctx, id)
}

const vdcmName = `coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host)`

// Scope implements Store.
func (p PGStore) Scope(ctx context.Context, kind ScopeKind, id string) (ScopeInfo, error) {
	if !IsID(id) {
		return ScopeInfo{}, ErrNotFound
	}
	var info ScopeInfo
	switch kind {
	case ScopeVDCM:
		var v VDCMRef
		err := p.Pool.QueryRow(ctx, `SELECT v.id::text, `+vdcmName+` FROM vdcm v WHERE v.id=$1::uuid AND v.removed_at IS NULL`, id).Scan(&v.ID, &v.Name)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrNotFound
		}
		if err != nil {
			return info, err
		}
		return ScopeInfo{Name: v.Name, VDCMs: []VDCMRef{v}}, nil
	case ScopeService:
		ids := p.serviceIDs(ctx, id)
		nr, err := p.Pool.Query(ctx, `SELECT s.id::text, s.name, `+servicegroup.HoldsGroupsSQL("s")+` FROM service s WHERE s.id = ANY($1::uuid[]) AND s.retired_at IS NULL`, ids)
		if err != nil {
			return info, err
		}
		var named []servicegroup.Named
		for nr.Next() {
			var n servicegroup.Named
			if err := nr.Scan(&n.ID, &n.Name, &n.Main); err != nil {
				nr.Close()
				return info, err
			}
			named = append(named, n)
		}
		nr.Close()
		if err := nr.Err(); err != nil {
			return info, err
		}
		if len(named) == 0 {
			return info, ErrNotFound
		}
		info.Name, _ = servicegroup.PickName(named)
		rows, err := p.Pool.Query(ctx, `SELECT DISTINCT v.id::text, `+vdcmName+`
			FROM service_member m JOIN entity e ON e.id=m.entity_id AND e.removed_at IS NULL JOIN vdcm v ON v.id=e.vdcm_id AND v.removed_at IS NULL
			WHERE m.service_id = ANY($1::uuid[])`, ids)
		if err != nil {
			return info, err
		}
		defer rows.Close()
		for rows.Next() {
			var v VDCMRef
			if err := rows.Scan(&v.ID, &v.Name); err != nil {
				return info, err
			}
			info.VDCMs = append(info.VDCMs, v)
		}
		sort.Slice(info.VDCMs, func(a, b int) bool {
			if info.VDCMs[a].Name != info.VDCMs[b].Name {
				return info.VDCMs[a].Name < info.VDCMs[b].Name
			}
			return info.VDCMs[a].ID < info.VDCMs[b].ID
		})
		return info, rows.Err()
	}
	return info, ErrNotFound
}

// Intervals implements Store. The service scope uses the binding of the
// Issues tab: an alarm belongs to the service when its entity is a member or, while a backup service is on air, when
// the incident engine derived the service for the alarm (service.DerivedImpactSQL).
// The vDCM scope takes every alarm of the vDCM, including node alarms that
// are bound to no block.
func (p PGStore) Intervals(ctx context.Context, kind ScopeKind, id string, from, to time.Time, limit int) ([]Interval, int, error) {
	if !IsID(id) {
		return nil, 0, ErrNotFound
	}
	var scope string
	var subject any = id
	switch kind {
	case ScopeService:
		scope = `(EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ANY($1::uuid[]) AND m.entity_id=a.entity_id)
			OR EXISTS (SELECT 1 FROM (` + service.DerivedImpactSQL + `) dv WHERE dv.alarm_uuid = a.id AND dv.service_uuid = ANY($1::uuid[])))`
		subject = p.serviceIDs(ctx, id)
	case ScopeVDCM:
		scope = `a.vdcm_id=$1::uuid`
	default:
		return nil, 0, ErrNotFound
	}
	// An alarm that is still live has no end; a cleared one overlaps the range
	// when it was cleared after its start. Open alarms and newer ones survive a cut.
	rows, err := p.Pool.Query(ctx, `
		SELECT a.id::text, a.identity_key, a.name, a.severity, a.category, a.type_id, a.state, a.flap_count, a.clear_inferred,
		  a.opened_at, a.cleared_at, v.id::text, `+vdcmName+`,
		  coalesce(e.id::text,''), coalesce(e.kind,''), coalesce(nullif(e.name,''), nullif(e.sw_ref,''), `+vdcmName+`),
		  count(*) OVER (), a.subject, a.detail->'measureDetail', a.suppressed
		FROM alarm a JOIN vdcm v ON v.id=a.vdcm_id LEFT JOIN entity e ON e.id=a.entity_id
		WHERE `+scope+` AND a.opened_at < $3 AND coalesce(a.cleared_at, 'infinity'::timestamptz) > $2
		ORDER BY (a.cleared_at IS NULL) DESC, a.opened_at DESC, a.id
		LIMIT $4`, subject, from, to, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Interval
	total := 0
	for rows.Next() {
		var it Interval
		var subject *string
		var measure []byte
		if err := rows.Scan(&it.AlarmID, &it.Identity, &it.Name, &it.Severity, &it.Category, &it.TypeID, &it.State, &it.FlapCount, &it.ClearInferred,
			&it.Start, &it.End, &it.VDCMID, &it.VDCMName, &it.EntityID, &it.EntityKind, &it.EntityLabel, &total, &subject, &measure, &it.Suppressed); err != nil {
			return nil, 0, err
		}
		if subject == nil {
			s := ""
			subject = &s
		}
		it.PIDs = ExtractPIDs(*subject, measure)
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	sort.SliceStable(out, func(a, b int) bool {
		if !out[a].Start.Equal(out[b].Start) {
			return out[a].Start.Before(out[b].Start)
		}
		return out[a].AlarmID < out[b].AlarmID
	})
	return out, total, nil
}

// Entities implements Store: the members of a service with the attributes that tell where their stream
// comes from. attrs.origin is read as text only, whatever type it holds.
func (p PGStore) Entities(ctx context.Context, kind ScopeKind, id string) ([]EntityFact, error) {
	if kind != ScopeService {
		return nil, nil
	}
	if !IsID(id) {
		return nil, ErrNotFound
	}
	rows, err := p.Pool.Query(ctx, `
		SELECT e.id::text, e.kind, coalesce(nullif(e.name,''), nullif(e.sw_ref,''), `+vdcmName+`), v.id::text, `+vdcmName+`,
		  coalesce(e.attrs->>'origin',''), coalesce(e.attrs->>'upstreamKind','')
		FROM service_member m JOIN entity e ON e.id=m.entity_id AND e.removed_at IS NULL JOIN vdcm v ON v.id=e.vdcm_id AND v.removed_at IS NULL
		WHERE m.service_id = ANY($1::uuid[])
		ORDER BY e.kind, 3, e.id`, p.serviceIDs(ctx, id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EntityFact
	seen := map[string]bool{}
	for rows.Next() {
		var f EntityFact
		if err := rows.Scan(&f.ID, &f.Kind, &f.Label, &f.VDCMID, &f.VDCMName, &f.Origin, &f.UpstreamKind); err != nil {
			return nil, err
		}
		if seen[f.ID] {
			continue // the shared input belongs to every member service
		}
		seen[f.ID] = true
		out = append(out, f)
	}
	return out, rows.Err()
}
