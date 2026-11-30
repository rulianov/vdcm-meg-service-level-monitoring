package mask

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/servicegroup"
)

// Invalidator is told when a rule changed, so the cache of this process
// refreshes at once. *Cache implements it.
type Invalidator interface{ Invalidate() }

// Service creates, changes and previews masks, and closes the alarms a mask
// covers that are already open.
type Service struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	Cache Invalidator // may be nil
}

func (s *Service) store() *Store { return &Store{Pool: s.Pool} }

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) changed() {
	if s.Cache != nil {
		s.Cache.Invalidate()
	}
}

// OpenAlarm is an open alarm a rule matches.
type OpenAlarm struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Severity   string    `json:"severity"`
	State      string    `json:"state"`
	OpenedAt   time.Time `json:"openedAt"`
	VDCMID     string    `json:"vdcmId"`
	VDCMName   string    `json:"vdcmName"`
	EntityID   string    `json:"entityId,omitempty"`
	EntityName string    `json:"entityName,omitempty"`
	EntityKind string    `json:"entityKind,omitempty"`
	obs        Observation
}

// scopedAlarms returns the non-cleared alarms inside the scope of c that its
// selector matches, newest first.
func (s *Service) scopedAlarms(ctx context.Context, c *Compiled) ([]OpenAlarm, error) {
	const cols = `SELECT a.id::text, a.vdcm_id::text, a.origin, a.identity_key, a.name, a.type_id, a.severity, a.state,
		coalesce(a.entity_id::text,''), a.detail, a.opened_at,
		coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), coalesce(nullif(e.name,''), e.sw_ref, ''), coalesce(e.kind,'')
		FROM alarm a JOIN vdcm v ON v.id = a.vdcm_id LEFT JOIN entity e ON e.id = a.entity_id
		WHERE a.state <> 'cleared' AND `
	const order = ` ORDER BY a.opened_at DESC, a.id`
	var sql string
	var args []any
	switch c.Rule.Scope.Kind {
	case ScopeVDCM:
		sql, args = cols+`a.vdcm_id = $1::uuid AND ($2 = '' OR a.entity_id::text = $2)`+order, []any{c.Rule.Scope.VDCMID, c.Rule.Scope.EntityID}
	default:
		ids := make([]string, 0, len(c.Entities))
		for id := range c.Entities {
			ids = append(ids, id)
		}
		sql, args = cols+`a.entity_id::text = ANY($1)`+order, []any{ids}
	}
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpenAlarm
	for rows.Next() {
		var a OpenAlarm
		var origin, key string
		var typeID *int
		var detail []byte
		if err := rows.Scan(&a.ID, &a.VDCMID, &origin, &key, &a.Name, &typeID, &a.Severity, &a.State, &a.EntityID, &detail, &a.OpenedAt,
			&a.VDCMName, &a.EntityName, &a.EntityKind); err != nil {
			return nil, err
		}
		a.obs = FromRow(a.VDCMID, a.EntityID, origin, key, a.Name, typeID, detail)
		if c.Matches(a.obs) {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// closeMatching clears the open alarms the rule covers, with reason "masked",
// and keeps one alarm_event per alarm and the mask's id, reason and scope in
// the alarm's detail, so the closure stays explainable after the mask is gone.
func (s *Service) closeMatching(ctx context.Context, r Rule) (int, error) {
	now := s.now()
	if !r.Active(now) {
		return 0, nil
	}
	c, err := Compile(ctx, PGGraph{Q: s.Pool}, r)
	if err != nil {
		return 0, err
	}
	alarms, err := s.scopedAlarms(ctx, c)
	if err != nil || len(alarms) == 0 {
		return 0, err
	}
	ids := make([]string, len(alarms))
	for i, a := range alarms {
		ids[i] = a.ID
	}
	note, _ := json.Marshal(map[string]any{"maskedBy": map[string]any{
		"id": r.ID, "reason": r.Reason, "scope": r.Scope.Kind, "selector": r.Selector.Describe(), "at": now}})
	payload, _ := json.Marshal(map[string]any{"reason": "masked", "maskId": r.ID})
	rows, err := s.Pool.Query(ctx, `WITH c AS (
		UPDATE alarm SET state='cleared', cleared_at=$2, updated_at=$2, clear_inferred=false, clear_reason='masked', masked_by=$3::uuid,
		  cond_active=false, cond_changed_at=$2, state_since=$2, detail = detail || $4::jsonb
		WHERE id::text = ANY($1) AND state <> 'cleared' RETURNING id)
		INSERT INTO alarm_event (alarm_id, at, kind, source, payload) SELECT id, $2, 'cleared', 'rule', $5::jsonb FROM c RETURNING alarm_id`,
		ids, now, r.ID, string(note), string(payload))
	if err != nil {
		return 0, err
	}
	n := 0
	for rows.Next() {
		n++
	}
	rows.Close()
	return n, rows.Err()
}

// Created is the result of Create.
type Created struct {
	Rule Rule `json:"mask"`
	// Closed is the number of open alarms that were closed because the mask covers them.
	Closed int `json:"closedAlarms"`
}

// Create validates and stores a rule and closes the matching open alarms.
func (s *Service) Create(ctx context.Context, in Input, actor string) (Created, error) {
	in.Normalise()
	if ve := in.Validate(s.now()); ve != nil {
		return Created{}, ve
	}
	r, err := s.store().Insert(ctx, in, actor, s.now())
	if err != nil {
		return Created{}, err
	}
	closed, err := s.closeMatching(ctx, r)
	if err != nil {
		// The rule is stored and will block new alarms; the sweeper closes the open ones.
		s.log().Warn("closing the alarms covered by a new mask", "mask", r.ID, "error", err.Error())
	}
	s.changed()
	return Created{Rule: r, Closed: closed}, nil
}

// Update changes a rule: its selector, scope, reason, expiry or enabled flag.
// Enabling a rule, extending it or widening what it matches closes the alarms
// it covers.
func (s *Service) Update(ctx context.Context, id string, p Patch) (before, after Rule, closed int, err error) {
	if before, err = s.store().Get(ctx, id); err != nil {
		return
	}
	var ve ValidationError
	if p.Selector != nil || p.Scope != nil {
		// Trim and lower-case the way Create does.
		in := Input{Selector: before.Selector, Scope: before.Scope}
		if p.Selector != nil {
			in.Selector = *p.Selector
		}
		if p.Scope != nil {
			in.Scope = *p.Scope
		}
		in.Normalise()
		if p.Selector != nil {
			p.Selector = &in.Selector
			if e := ValidateSelector(in.Selector); e != nil {
				ve.Fields = append(ve.Fields, e.Fields...)
			}
		}
		if p.Scope != nil {
			p.Scope = &in.Scope
			if e := ValidateTarget(in.Scope); e != nil {
				ve.Fields = append(ve.Fields, e.Fields...)
			}
		}
	}
	if p.Reason != nil {
		if r := strings.TrimSpace(*p.Reason); r == "" || len([]rune(r)) > MaxReasonLen {
			ve.add("reason", fmt.Sprintf("give a reason of at most %d characters", MaxReasonLen))
		} else {
			p.Reason = &r
		}
	}
	if p.ExpiresAt != nil && !p.ExpiresAt.IsZero() && !p.ExpiresAt.After(s.now()) {
		ve.add("expiresAt", "must be in the future")
	}
	if len(ve.Fields) > 0 {
		err = &ve
		return
	}
	if after, err = s.store().Update(ctx, id, p, s.now()); err != nil {
		return
	}
	if closed, err = s.closeMatching(ctx, after); err != nil {
		s.log().Warn("closing the alarms covered by a mask", "mask", id, "error", err.Error())
		err = nil
	}
	s.changed()
	return
}

// Delete removes a rule. The alarms it closed stay closed.
func (s *Service) Delete(ctx context.Context, id string) (Rule, error) {
	r, err := s.store().Get(ctx, id)
	if err != nil {
		return r, err
	}
	if err := s.store().Delete(ctx, id); err != nil {
		return r, err
	}
	s.changed()
	return r, nil
}

// Sweep closes the open alarms covered by any active rule. It catches the
// alarms a collector stored in the few seconds before it knew of a new rule.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	rules, err := s.store().List(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	var errs []error
	for _, r := range rules {
		if !r.Active(s.now()) {
			continue
		}
		n, err := s.closeMatching(ctx, r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		total += n
	}
	return total, errors.Join(errs...)
}

// RunSweeper calls Sweep every interval until ctx ends.
func (s *Service) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
				s.log().Warn("sweeping the alarm masks", "error", err.Error())
			} else if n > 0 {
				s.log().Info("closed alarms covered by a mask", "count", n)
			}
		}
	}
}

// ---- preview ----------------------------------------------------------------

// VDCMRef names a vDCM in a preview.
type VDCMRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Entities int    `json:"entities"`
	Alarms   int    `json:"alarms"`
}

// EntityHit is an entity with matching open alarms.
type EntityHit struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Alarms   int    `json:"alarms"`
}

// DryRunScope describes the ground a rule covers, whether or not it has alarms there.
type DryRunScope struct {
	Kind        string    `json:"kind"`
	EntityCount int       `json:"entityCount"`
	VDCMs       []VDCMRef `json:"vdcms"`
	// Services, for a service scope, are the services it covers: the merged service the scope's service belongs to.
	Services []ServiceRef `json:"services,omitempty"`
	// Truncated says the scope was cut at MaxScopeEntities.
	Truncated bool `json:"truncated,omitempty"`
}

// ServiceRef names a service a scope covers.
type ServiceRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DryRunResult is what saving the rule would affect.
type DryRunResult struct {
	Scope DryRunScope `json:"scope"`
	// OpenAlarms is the number of open alarms the rule would close at once.
	OpenAlarms int         `json:"openAlarms"`
	Alarms     []OpenAlarm `json:"alarms"`
	Entities   []EntityHit `json:"entities"`
}

const (
	dryRunMaxAlarms   = 50
	dryRunMaxEntities = 50
)

// DryRun evaluates a rule against the current open alarms without saving it.
// The reason is not needed.
func (s *Service) DryRun(ctx context.Context, in Input) (DryRunResult, error) {
	in.Normalise()
	ve := &ValidationError{}
	if e := ValidateSelector(in.Selector); e != nil {
		ve.Fields = append(ve.Fields, e.Fields...)
	}
	if e := ValidateTarget(in.Scope); e != nil {
		ve.Fields = append(ve.Fields, e.Fields...)
	}
	if len(ve.Fields) > 0 {
		return DryRunResult{}, ve
	}
	scope, err := resolveScope(ctx, s.Pool, in.Scope)
	if err != nil {
		return DryRunResult{}, err
	}
	rule := Rule{Selector: in.Selector, Scope: scope, Enabled: true}
	c, err := Compile(ctx, PGGraph{Q: s.Pool}, rule)
	if err != nil {
		return DryRunResult{}, err
	}
	res := DryRunResult{Alarms: []OpenAlarm{}, Entities: []EntityHit{}}
	res.Scope, err = s.describeScope(ctx, c)
	if err != nil {
		return res, err
	}
	alarms, err := s.scopedAlarms(ctx, c)
	if err != nil {
		return res, err
	}
	res.OpenAlarms = len(alarms)
	byVDCM := map[string]int{}
	byEntity := map[string]*EntityHit{}
	for _, a := range alarms {
		byVDCM[a.VDCMID]++
		if a.EntityID != "" {
			h := byEntity[a.EntityID]
			if h == nil {
				h = &EntityHit{EntityID: a.EntityID, Name: a.EntityName, Kind: a.EntityKind, VDCMID: a.VDCMID, VDCMName: a.VDCMName}
				byEntity[a.EntityID] = h
			}
			h.Alarms++
		}
	}
	for i := range res.Scope.VDCMs {
		res.Scope.VDCMs[i].Alarms = byVDCM[res.Scope.VDCMs[i].ID]
	}
	for _, h := range byEntity {
		res.Entities = append(res.Entities, *h)
	}
	sort.Slice(res.Entities, func(i, j int) bool {
		if res.Entities[i].Alarms != res.Entities[j].Alarms {
			return res.Entities[i].Alarms > res.Entities[j].Alarms
		}
		return res.Entities[i].EntityID < res.Entities[j].EntityID
	})
	if len(res.Entities) > dryRunMaxEntities {
		res.Entities = res.Entities[:dryRunMaxEntities]
	}
	for i, a := range alarms {
		if i >= dryRunMaxAlarms {
			break
		}
		res.Alarms = append(res.Alarms, a)
	}
	return res, nil
}

// describeScope counts the entities of the scope per vDCM.
func (s *Service) describeScope(ctx context.Context, c *Compiled) (DryRunScope, error) {
	d := DryRunScope{Kind: c.Rule.Scope.Kind, Truncated: c.Truncated, VDCMs: []VDCMRef{}}
	if c.Rule.Scope.Kind == ScopeService {
		svcs, err := s.coveredServices(ctx, c.Rule.Scope.ServiceID)
		if err != nil {
			return d, err
		}
		d.Services = svcs
	}
	var sql string
	var args []any
	if c.Rule.Scope.Kind == ScopeVDCM {
		if c.Rule.Scope.EntityID != "" {
			sql, args = `SELECT v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), count(e.id)
				FROM vdcm v JOIN entity e ON e.vdcm_id = v.id AND e.id::text = $2 WHERE v.id::text = $1 GROUP BY v.id`,
				[]any{c.Rule.Scope.VDCMID, c.Rule.Scope.EntityID}
		} else {
			sql, args = `SELECT v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), count(e.id)
				FROM vdcm v LEFT JOIN entity e ON e.vdcm_id = v.id AND e.removed_at IS NULL WHERE v.id::text = $1 GROUP BY v.id`,
				[]any{c.Rule.Scope.VDCMID}
		}
	} else {
		ids := make([]string, 0, len(c.Entities))
		for id := range c.Entities {
			ids = append(ids, id)
		}
		sql, args = `SELECT v.id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host), count(e.id)
			FROM entity e JOIN vdcm v ON v.id = e.vdcm_id WHERE e.id::text = ANY($1) GROUP BY v.id ORDER BY 2`, []any{ids}
	}
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var v VDCMRef
		if err := rows.Scan(&v.ID, &v.Name, &v.Entities); err != nil {
			return d, err
		}
		d.EntityCount += v.Entities
		d.VDCMs = append(d.VDCMs, v)
	}
	return d, rows.Err()
}

// coveredServices lists the services a service scope covers now: the merged service of the scope's service.
func (s *Service) coveredServices(ctx context.Context, serviceID string) ([]ServiceRef, error) {
	groups, err := servicegroup.Load(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name FROM service WHERE id::text = ANY($1) AND retired_at IS NULL ORDER BY lower(name), id`, groups.Members(serviceID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceRef{}
	for rows.Next() {
		var r ServiceRef
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
