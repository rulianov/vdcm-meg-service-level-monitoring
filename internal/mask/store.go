package mask

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/servicegroup"
)

// Errors of the store.
var (
	ErrNotFound = errors.New("no such alarm mask")
	// ErrBadReference is returned when the vDCM, entity or service of a rule does not exist.
	ErrBadReference = errors.New("the scope refers to something that does not exist")
)

// DB is the part of *pgxpool.Pool and pgx.Tx the store uses.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Store reads and writes alarm_mask.
type Store struct{ Pool *pgxpool.Pool }

const ruleColumns = `m.id::text, m.alarm_type_id, coalesce(m.alarm_name,''), m.pid, m.port, m.detail,
  m.scope_kind, coalesce(m.vdcm_id::text,''), coalesce(m.entity_id::text,''), coalesce(m.service_id::text,''),
  m.reason, m.created_by, m.created_at, m.updated_at, m.expires_at, m.enabled, m.hits, m.last_hit_at`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	var detail []byte
	err := row.Scan(&r.ID, &r.Selector.AlarmID, &r.Selector.Name, &r.Selector.PID, &r.Selector.Port, &detail,
		&r.Scope.Kind, &r.Scope.VDCMID, &r.Scope.EntityID, &r.Scope.ServiceID,
		&r.Reason, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt, &r.ExpiresAt, &r.Enabled, &r.Hits, &r.LastHitAt)
	if err != nil {
		return r, err
	}
	if len(detail) > 0 && string(detail) != "{}" {
		_ = json.Unmarshal(detail, &r.Selector.Detail)
	}
	return r, nil
}

// List returns every rule, newest first.
func (s *Store) List(ctx context.Context) ([]Rule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+ruleColumns+` FROM alarm_mask m ORDER BY m.created_at DESC, m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Get returns one rule.
func (s *Store) Get(ctx context.Context, id string) (Rule, error) {
	if !IsUUID(id) {
		return Rule{}, ErrNotFound
	}
	r, err := scanRule(s.Pool.QueryRow(ctx, `SELECT `+ruleColumns+` FROM alarm_mask m WHERE m.id=$1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ScopeRefs are the names behind the ids of a rule's scope, for display.
type ScopeRefs struct {
	VDCMName   string `json:"vdcmName,omitempty"`
	EntityName string `json:"entityName,omitempty"`
	EntityKind string `json:"entityKind,omitempty"`
	EntityVDCM string `json:"entityVdcmName,omitempty"`
	// ServiceName is the name of the merged service the scope's service belongs to, ServiceMembers how many services
	// that is (1: the service stands alone, or is retired and keeps its own name).
	ServiceName    string `json:"serviceName,omitempty"`
	ServiceMembers int    `json:"serviceMemberCount,omitempty"`
	// Gone says the scope refers to something that is retired or removed, so the rule matches nothing.
	Gone bool `json:"gone,omitempty"`
}

// Refs resolves the names of the scopes of rules.
func (s *Store) Refs(ctx context.Context, rules []Rule) (map[string]ScopeRefs, error) {
	out := make(map[string]ScopeRefs, len(rules))
	for _, r := range rules {
		out[r.ID] = ScopeRefs{}
	}
	if len(rules) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `SELECT m.id::text,
		coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host, ''),
		coalesce(nullif(e.name,''), e.sw_ref, ''), coalesce(e.kind,''),
		coalesce(nullif(ev.name,''), nullif(ev.device_name,''), ev.mgmt_host, ''),
		coalesce(sv.name,''),
		(e.id IS NOT NULL AND e.removed_at IS NOT NULL) OR (sv.id IS NOT NULL AND sv.retired_at IS NOT NULL)
		FROM alarm_mask m
		LEFT JOIN vdcm v ON v.id = m.vdcm_id
		LEFT JOIN entity e ON e.id = m.entity_id
		LEFT JOIN vdcm ev ON ev.id = e.vdcm_id
		LEFT JOIN service sv ON sv.id = m.service_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ref ScopeRefs
		if err := rows.Scan(&id, &ref.VDCMName, &ref.EntityName, &ref.EntityKind, &ref.EntityVDCM, &ref.ServiceName, &ref.Gone); err != nil {
			return nil, err
		}
		if _, ok := out[id]; ok {
			out[id] = ref
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// A service scope is shown as the merged service: its name and how many services it is.
	var svcIDs []string
	svcOf := map[string]string{} // mask id -> service id
	for _, r := range rules {
		if r.Scope.Kind == ScopeService && r.Scope.ServiceID != "" {
			svcIDs = append(svcIDs, r.Scope.ServiceID)
			svcOf[r.ID] = r.Scope.ServiceID
		}
	}
	if len(svcIDs) > 0 {
		groups, err := servicegroup.Load(ctx, s.Pool)
		if err != nil {
			groups = servicegroup.Empty() // the stored name still shows
		}
		labels, err := servicegroup.Labels(ctx, s.Pool, groups, svcIDs)
		if err != nil {
			return nil, err
		}
		for mid, sid := range svcOf {
			if lb, ok := labels[sid]; ok {
				ref := out[mid]
				ref.ServiceName, ref.ServiceMembers = lb.Name, lb.MemberCount
				out[mid] = ref
			}
		}
	}
	return out, nil
}

// resolveScope checks that the references of t exist and fills in the vDCM of
// an entity scope. It returns ErrBadReference otherwise.
func resolveScope(ctx context.Context, q DB, t Target) (Target, error) {
	switch t.Kind {
	case ScopeSource:
		var vdcmID string
		err := q.QueryRow(ctx, `SELECT vdcm_id::text FROM entity WHERE id=$1::uuid AND removed_at IS NULL`, t.EntityID).Scan(&vdcmID)
		if errors.Is(err, pgx.ErrNoRows) {
			return t, ErrBadReference
		} else if err != nil {
			return t, err
		}
		t.VDCMID, t.ServiceID = vdcmID, ""
	case ScopeVDCM:
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vdcm WHERE id=$1::uuid AND removed_at IS NULL)`, t.VDCMID).Scan(&ok); err != nil {
			return t, err
		}
		if !ok {
			return t, ErrBadReference
		}
		if t.EntityID != "" {
			if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity WHERE id=$1::uuid AND vdcm_id=$2::uuid AND removed_at IS NULL)`,
				t.EntityID, t.VDCMID).Scan(&ok); err != nil {
				return t, err
			}
			if !ok {
				return t, ErrBadReference
			}
		}
		t.ServiceID = ""
	case ScopeService:
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM service WHERE id=$1::uuid AND retired_at IS NULL)`, t.ServiceID).Scan(&ok); err != nil {
			return t, err
		}
		if !ok {
			return t, ErrBadReference
		}
		t.VDCMID, t.EntityID = "", ""
	}
	return t, nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Insert stores a validated rule and returns it.
func (s *Store) Insert(ctx context.Context, in Input, actor string, now time.Time) (Rule, error) {
	scope, err := resolveScope(ctx, s.Pool, in.Scope)
	if err != nil {
		return Rule{}, err
	}
	detail, _ := json.Marshal(in.Selector.Detail)
	if len(in.Selector.Detail) == 0 {
		detail = []byte("{}")
	}
	var name any
	if in.Selector.Name != "" {
		name = in.Selector.Name
	}
	var id string
	err = s.Pool.QueryRow(ctx, `INSERT INTO alarm_mask (scope_kind, vdcm_id, entity_id, service_id, alarm_type_id, alarm_name, pid, port,
		detail, reason, created_by, created_at, updated_at, expires_at)
		VALUES ($1,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$12,$13) RETURNING id::text`,
		scope.Kind, nullable(scope.VDCMID), nullable(scope.EntityID), nullable(scope.ServiceID), in.Selector.AlarmID, name,
		in.Selector.PID, in.Selector.Port, string(detail), in.Reason, actor, now, in.ExpiresAt).Scan(&id)
	if err != nil {
		return Rule{}, err
	}
	return s.Get(ctx, id)
}

// Patch holds the fields of a rule that can change after creation. A
// selector or scope replaces the whole one; the hit counters stay with the rule.
type Patch struct {
	Selector *Selector
	Scope    *Target
	Reason   *string
	Enabled  *bool
	// ExpiresAt: nil leaves it, a pointer to the zero time removes it.
	ExpiresAt *time.Time
}

// Update applies a patch and returns the rule.
func (s *Store) Update(ctx context.Context, id string, p Patch, now time.Time) (Rule, error) {
	if p.Selector != nil || p.Scope != nil {
		cur, err := s.Get(ctx, id)
		if err != nil {
			return Rule{}, err
		}
		sel, scope := cur.Selector, cur.Scope
		if p.Selector != nil {
			sel = *p.Selector
		}
		if p.Scope != nil {
			if scope, err = resolveScope(ctx, s.Pool, *p.Scope); err != nil {
				return Rule{}, err
			}
		}
		detail := []byte("{}")
		if len(sel.Detail) > 0 {
			detail, _ = json.Marshal(sel.Detail)
		}
		var name any
		if sel.Name != "" {
			name = sel.Name
		}
		if _, err := s.Pool.Exec(ctx, `UPDATE alarm_mask SET scope_kind=$2, vdcm_id=$3::uuid, entity_id=$4::uuid, service_id=$5::uuid,
			alarm_type_id=$6, alarm_name=$7, pid=$8, port=$9, detail=$10::jsonb WHERE id=$1::uuid`,
			id, scope.Kind, nullable(scope.VDCMID), nullable(scope.EntityID), nullable(scope.ServiceID),
			sel.AlarmID, name, sel.PID, sel.Port, string(detail)); err != nil {
			return Rule{}, err
		}
	}
	var expires any
	clearExpiry := p.ExpiresAt != nil && p.ExpiresAt.IsZero()
	if p.ExpiresAt != nil && !clearExpiry {
		expires = *p.ExpiresAt
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE alarm_mask SET
		reason = coalesce($2, reason), enabled = coalesce($3, enabled),
		expires_at = CASE WHEN $4 THEN NULL WHEN $5::timestamptz IS NOT NULL THEN $5::timestamptz ELSE expires_at END,
		updated_at = $6 WHERE id=$1::uuid`, id, p.Reason, p.Enabled, clearExpiry, expires, now)
	if err != nil {
		return Rule{}, err
	}
	if tag.RowsAffected() == 0 {
		return Rule{}, ErrNotFound
	}
	return s.Get(ctx, id)
}

// Delete removes a rule.
func (s *Store) Delete(ctx context.Context, id string) error {
	if !IsUUID(id) {
		return ErrNotFound
	}
	tag, err := s.Pool.Exec(ctx, `DELETE FROM alarm_mask WHERE id=$1::uuid`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// PGGraph is the Graph read from the correlation and service tables.
type PGGraph struct{ Q DB }

// Neighbours implements Graph.
func (g PGGraph) Neighbours(ctx context.Context, ids []string) ([]string, error) {
	return g.strings(ctx, `SELECT CASE WHEN l.from_entity::text = ANY($1) THEN l.to_entity::text ELSE l.from_entity::text END
		FROM link l WHERE l.status IN ('auto','pinned') AND (l.from_entity::text = ANY($1) OR l.to_entity::text = ANY($1))`, ids)
}

// CoMembers implements Graph.
func (g PGGraph) CoMembers(ctx context.Context, ids []string) ([]string, error) {
	return g.strings(ctx, `SELECT DISTINCT m2.entity_id::text FROM service_member m1
		JOIN service s ON s.id = m1.service_id AND s.retired_at IS NULL
		JOIN service_member m2 ON m2.service_id = m1.service_id
		JOIN entity e ON e.id = m2.entity_id AND e.removed_at IS NULL
		WHERE m1.entity_id::text = ANY($1)`, ids)
}

// ServiceMembers implements Graph: the live member entities of the merged service the service belongs to (every
// service that reads the same input service), read from the groups as they are now.
func (g PGGraph) ServiceMembers(ctx context.Context, serviceID string) ([]string, error) {
	groups, err := servicegroup.Load(ctx, g.Q)
	if err != nil {
		return nil, err
	}
	return g.strings(ctx, `SELECT DISTINCT m.entity_id::text FROM service_member m
		JOIN service s ON s.id = m.service_id AND s.retired_at IS NULL
		JOIN entity e ON e.id = m.entity_id AND e.removed_at IS NULL
		WHERE m.service_id::text = ANY($1)`, groups.Members(serviceID))
}

func (g PGGraph) strings(ctx context.Context, sql string, arg any) ([]string, error) {
	rows, err := g.Q.Query(ctx, sql, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
