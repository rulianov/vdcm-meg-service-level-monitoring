// Package alarmpolicy is the editable part of the alarm policy (docs/ARCHITECTURE.md §8.2, task M5-08):
// per-alarm overrides of severity, category, soak and flap parameters, laid over the built-in
// classification and the class policy by the ingestion and the lifecycle (internal/alarm).
//
// Overrides change how an alarm is classified and timed. They never make the monitor stop recording
// an alarm: that is what masks are for (internal/mask).
package alarmpolicy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
)

// Errors the handlers translate.
var (
	// ErrPrecondition: the If-Match does not name the override as it is now.
	ErrPrecondition = errors.New("the override changed since you read it: reload and apply your change again")
	// ErrBadKey: the key in the URL is not "id:<n>" or "name:<base64url>".
	ErrBadKey = errors.New("the alarm key must be id:<alarm ID> or name:<base64url of the alarm name>")
)

// ValidationError lists the invalid fields of a request.
type ValidationError struct{ Fields []FieldError }

// FieldError is one invalid field.
type FieldError struct{ Field, Code, Message string }

func (e *ValidationError) Error() string { return "the override is invalid" }

// Key identifies an alarm kind: its vDCM alarm ID when it has one, its name otherwise.
type Key struct {
	TypeID *int
	Name   string
}

// ParseKey reads the key of the URLs: "id:55" or "name:" and the base64url (no padding) of the name.
func ParseKey(s string) (Key, error) {
	switch {
	case strings.HasPrefix(s, "id:"):
		n, err := strconv.Atoi(s[3:])
		if err != nil || n <= 0 || n > alarm.OverrideBounds.MaxTypeID {
			return Key{}, ErrBadKey
		}
		return Key{TypeID: &n}, nil
	case strings.HasPrefix(s, "name:"):
		b, err := base64.RawURLEncoding.DecodeString(s[5:])
		name := strings.TrimSpace(string(b))
		if err != nil || name == "" || len([]rune(name)) > alarm.OverrideBounds.MaxNameLen {
			return Key{}, ErrBadKey
		}
		return Key{Name: name}, nil
	}
	return Key{}, ErrBadKey
}

// String is the key as it appears in URLs.
func (k Key) String() string {
	if k.TypeID != nil {
		return "id:" + strconv.Itoa(*k.TypeID)
	}
	return "name:" + base64.RawURLEncoding.EncodeToString([]byte(k.Name))
}

func (k Key) mapKey() string {
	if k.TypeID != nil {
		return "id:" + strconv.Itoa(*k.TypeID)
	}
	return "name:" + strings.ToLower(k.Name)
}

// Values are the settings in force for an alarm kind.
type Values struct {
	Category string `json:"category"`
	Severity string `json:"severity"`
	// ServiceAffecting follows the category: major and critical alarms of a service-affecting
	// category put a service in ALARM (internal/service health).
	ServiceAffecting bool `json:"serviceAffecting"`
	RaiseSoakS       int  `json:"raiseSoakS"`
	ClearSoakS       int  `json:"clearSoakS"`
	FlapCount        int  `json:"flapCount"`
	FlapWindowS      int  `json:"flapWindowS"`
	FlapHoldS        int  `json:"flapHoldS"`
}

// OverrideView is an override as the API shows it.
type OverrideView struct {
	Severity    *string   `json:"severity"`
	Category    *string   `json:"category"`
	RaiseSoakS  *int      `json:"raiseSoakS"`
	ClearSoakS  *int      `json:"clearSoakS"`
	FlapCount   *int      `json:"flapCount"`
	FlapWindowS *int      `json:"flapWindowS"`
	FlapHoldS   *int      `json:"flapHoldS"`
	Enabled     bool      `json:"enabled"`
	Note        string    `json:"note"`
	UpdatedAt   time.Time `json:"updatedAt"`
	UpdatedBy   string    `json:"updatedBy"`
}

func viewOf(o alarm.Override) *OverrideView {
	v := &OverrideView{RaiseSoakS: o.RaiseSoakS, ClearSoakS: o.ClearSoakS, FlapCount: o.FlapCount, FlapWindowS: o.FlapWindowS,
		FlapHoldS: o.FlapHoldS, Enabled: o.Enabled, Note: o.Note, UpdatedAt: o.UpdatedAt, UpdatedBy: o.UpdatedBy}
	if o.Severity != nil {
		s := string(*o.Severity)
		v.Severity = &s
	}
	if o.Category != nil {
		c := string(*o.Category)
		v.Category = &c
	}
	return v
}

// Seen says how often the fleet raised an alarm kind.
type Seen struct {
	// Total counts the stored occurrences of the last 90 days, Open those that count now.
	Total    int        `json:"total"`
	Open     int        `json:"open"`
	LastSeen *time.Time `json:"lastSeen,omitempty"`
}

// Entry is one alarm kind with its default, override and effective settings.
type Entry struct {
	Key    string `json:"key"`
	TypeID *int   `json:"typeId,omitempty"`
	Name   string `json:"name"`
	// Mapped is true when the built-in classification knows the alarm ID. An unmapped alarm is
	// classified from the severity the vDCM reports (category "other", not service-affecting) until
	// an engineer classifies it here.
	Mapped    bool          `json:"mapped"`
	Default   Values        `json:"default"`
	Override  *OverrideView `json:"override"`
	Effective Values        `json:"effective"`
	// Sources says per field where the effective value comes from: "default" or "override".
	Sources map[string]string `json:"sources"`
	Seen    *Seen             `json:"seen,omitempty"`
	// ETag is the validator to send as If-Match when changing or resetting this entry's override.
	ETag string `json:"etag"`
}

// ETagOf is the validator of an override; "r0" when there is none.
func ETagOf(o *alarm.Override) string {
	if o == nil {
		return `"r0"`
	}
	return `"r` + strconv.FormatInt(o.Revision, 10) + `"`
}

// Service reads and writes overrides.
type Service struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	// Params gives the class policy, to show the timing an alarm inherits; nil shows the built-in defaults.
	Params alarm.ParamSource
	// Cache, if set, is invalidated after every write, so this process applies the change at once.
	Cache *alarm.PGOverrides
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) timing(ctx context.Context, cat alarm.Category, typeID int, name string) alarm.Params {
	if s.Params != nil {
		return s.Params.For(ctx, cat, typeID, name)
	}
	return alarm.DefaultParams(cat)
}

func secs(d time.Duration) int { return int(d / time.Second) }

func valuesOf(cl alarm.Classification, p alarm.Params) Values {
	return Values{Category: string(cl.Category), Severity: string(cl.Severity), ServiceAffecting: service.IsServiceAffecting(string(cl.Category)),
		RaiseSoakS: secs(p.RaiseSoak), ClearSoakS: secs(p.ClearSoak), FlapCount: p.FlapCount, FlapWindowS: secs(p.FlapWindow), FlapHoldS: secs(p.FlapHold)}
}

// build computes the entry of an alarm kind. vdcmSeverity is the severity the vDCMs report for it
// (only used for an alarm the built-in classification does not know).
func (s *Service) build(ctx context.Context, k Key, name, vdcmSeverity string, ov *alarm.Override) Entry {
	typeID := 0
	if k.TypeID != nil {
		typeID = *k.TypeID
	}
	raw := vdcm.RawAlarm{TypeID: typeID, Text: name, Severity: vdcmSeverity}
	defCl := alarm.Classify(raw)
	def := valuesOf(defCl, s.timing(ctx, defCl.Category, typeID, name))
	e := Entry{Key: k.String(), TypeID: k.TypeID, Name: name, Mapped: k.TypeID != nil && alarm.KnownType(*k.TypeID),
		Default: def, Effective: def, ETag: ETagOf(ov), Sources: map[string]string{}}
	for _, f := range []string{"category", "severity", "serviceAffecting", "raiseSoakS", "clearSoakS", "flapCount", "flapWindowS", "flapHoldS"} {
		e.Sources[f] = "default"
	}
	if ov == nil {
		return e
	}
	e.Override = viewOf(*ov)
	if !ov.Enabled {
		return e
	}
	effCl := ov.Apply(defCl)
	eff := valuesOf(effCl, ov.ApplyParams(s.timing(ctx, effCl.Category, typeID, name)))
	e.Effective = eff
	mark := func(field string, set bool) {
		if set {
			e.Sources[field] = "override"
		}
	}
	mark("category", ov.Category != nil)
	mark("serviceAffecting", ov.Category != nil)
	mark("severity", ov.Severity != nil)
	mark("raiseSoakS", ov.RaiseSoakS != nil)
	mark("clearSoakS", ov.ClearSoakS != nil)
	mark("flapCount", ov.FlapCount != nil)
	mark("flapWindowS", ov.FlapWindowS != nil)
	mark("flapHoldS", ov.FlapHoldS != nil)
	return e
}

// Filter narrows the catalogue.
type Filter struct {
	Q string
	// Source is "override" (has an override) or "default"; empty is both.
	Source string
	// Mapped is "true" or "false"; empty is both.
	Mapped string
	// Category filters on the effective category.
	Category string
}

// maxCatalogue bounds the answer; the alarm settings of the lab devices hold 313 alarms.
const maxCatalogue = 2000

type seenRow struct {
	typeID       *int
	name         string
	total, open  int
	last         time.Time
	vdcmSeverity string
}

// Catalogue lists every alarm kind the monitor knows or has seen: the built-in classification, the
// alarm settings of the fleet's devices, the alarms the fleet raised in the last 90 days and the
// overrides, with the settings in force for each.
func (s *Service) Catalogue(ctx context.Context, f Filter) (items []Entry, total int, truncated bool, err error) {
	ovs, err := alarm.LoadOverrides(ctx, s.Pool)
	if err != nil {
		return nil, 0, false, err
	}
	byKey := map[string]*alarm.Override{}
	for i := range ovs {
		o := &ovs[i]
		k := Key{TypeID: o.TypeID, Name: o.Name}
		byKey[k.mapKey()] = o
	}

	type cat struct {
		key  Key
		name string
		sev  string
		seen *Seen
	}
	cats := map[string]*cat{}
	add := func(k Key, name string) *cat {
		c, ok := cats[k.mapKey()]
		if !ok {
			c = &cat{key: k, name: name}
			cats[k.mapKey()] = c
		} else if c.name == "" {
			c.name = name
		}
		return c
	}
	for _, d := range alarm.DefaultCatalogue() {
		id := d.TypeID
		add(Key{TypeID: &id}, d.Name)
	}
	// What the devices' alarm settings list (the audit reads them for the baseline).
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT ON (alarm_id) alarm_id, alarm_name FROM alarm_settings_audit WHERE alarm_id > 0 ORDER BY alarm_id, checked_at DESC`)
	if err != nil {
		return nil, 0, false, err
	}
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, 0, false, err
		}
		add(Key{TypeID: &id}, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	// What the fleet raised.
	srows, err := s.Pool.Query(ctx, `SELECT type_id, name, count(*), count(*) FILTER (WHERE state IN ('open','flapping','clearing')),
			max(opened_at), mode() WITHIN GROUP (ORDER BY vdcm_severity)
		FROM alarm WHERE origin = 'vdcm' AND (opened_at > $1 OR state <> 'cleared')
		GROUP BY type_id, name`, s.now().Add(-90*24*time.Hour))
	if err != nil {
		return nil, 0, false, err
	}
	var seen []seenRow
	for srows.Next() {
		var r seenRow
		if err := srows.Scan(&r.typeID, &r.name, &r.total, &r.open, &r.last, &r.vdcmSeverity); err != nil {
			srows.Close()
			return nil, 0, false, err
		}
		seen = append(seen, r)
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return nil, 0, false, err
	}
	sort.Slice(seen, func(i, j int) bool { return seen[i].last.After(seen[j].last) }) // newest name first
	for _, r := range seen {
		k := Key{Name: r.name}
		if r.typeID != nil && *r.typeID > 0 {
			id := *r.typeID
			k = Key{TypeID: &id}
		}
		c := add(k, r.name)
		if c.seen == nil {
			c.seen = &Seen{}
		}
		c.seen.Total += r.total
		c.seen.Open += r.open
		if c.seen.LastSeen == nil || r.last.After(*c.seen.LastSeen) {
			last := r.last
			c.seen.LastSeen = &last
		}
		if c.sev == "" {
			c.sev = r.vdcmSeverity
		}
	}
	for _, o := range ovs {
		add(Key{TypeID: o.TypeID, Name: o.Name}, o.Name)
	}

	q := strings.ToLower(strings.TrimSpace(f.Q))
	for mk, c := range cats {
		name := c.name
		if name == "" && c.key.TypeID != nil {
			name = "Alarm " + strconv.Itoa(*c.key.TypeID)
		}
		e := s.build(ctx, c.key, name, c.sev, byKey[mk])
		e.Seen = c.seen
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) && !strings.Contains(strings.ToLower(e.Key), q) &&
			!(e.TypeID != nil && strings.Contains(strconv.Itoa(*e.TypeID), q)) {
			continue
		}
		if (f.Source == "override") != (e.Override != nil) && f.Source != "" {
			continue
		}
		if f.Mapped != "" && (f.Mapped == "true") != e.Mapped {
			continue
		}
		if f.Category != "" && e.Effective.Category != f.Category {
			continue
		}
		items = append(items, e)
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch {
		case (a.TypeID != nil) != (b.TypeID != nil):
			return a.TypeID != nil
		case a.TypeID != nil && *a.TypeID != *b.TypeID:
			return *a.TypeID < *b.TypeID
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	total = len(items)
	if total > maxCatalogue {
		items, truncated = items[:maxCatalogue], true
	}
	return items, total, truncated, nil
}

func lookupSQL(k Key) (where string, arg any) {
	if k.TypeID != nil {
		return "type_id = $1", *k.TypeID
	}
	return "type_id IS NULL AND lower(name) = lower($1)", k.Name
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadOne(ctx context.Context, q queryRower, k Key, lock bool) (*alarm.Override, error) {
	where, arg := lookupSQL(k)
	sql := `SELECT ` + alarm.OverrideColumns + ` FROM alarm_override WHERE ` + where
	if lock {
		sql += ` FOR UPDATE`
	}
	o, err := alarm.ScanOverride(q.QueryRow(ctx, sql, arg))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// labelOf finds the name to show for an alarm kind that has no override yet.
func (s *Service) labelOf(ctx context.Context, k Key) string {
	if k.TypeID == nil {
		return k.Name
	}
	for _, d := range alarm.DefaultCatalogue() {
		if d.TypeID == *k.TypeID && d.Name != "" {
			return d.Name
		}
	}
	var name string
	if err := s.Pool.QueryRow(ctx, `SELECT name FROM alarm WHERE type_id = $1 AND origin = 'vdcm' ORDER BY opened_at DESC LIMIT 1`, *k.TypeID).Scan(&name); err == nil && name != "" {
		return name
	}
	if err := s.Pool.QueryRow(ctx, `SELECT alarm_name FROM alarm_settings_audit WHERE alarm_id = $1 LIMIT 1`, *k.TypeID).Scan(&name); err == nil && name != "" {
		return name
	}
	return "Alarm " + strconv.Itoa(*k.TypeID)
}

// Get returns the entry of one alarm kind. Any valid key has an entry, also one nobody has seen.
func (s *Service) Get(ctx context.Context, k Key) (Entry, error) {
	ov, err := loadOne(ctx, s.Pool, k, false)
	if err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, k, ov), nil
}

func (s *Service) entry(ctx context.Context, k Key, ov *alarm.Override) Entry {
	name := s.labelOf(ctx, k)
	if ov != nil {
		name = ov.Name
	}
	var sev string
	where, arg := lookupSQL(k)
	_ = s.Pool.QueryRow(ctx, `SELECT coalesce(mode() WITHIN GROUP (ORDER BY vdcm_severity), '') FROM alarm WHERE origin = 'vdcm' AND `+where, arg).Scan(&sev)
	e := s.build(ctx, k, name, sev, ov)
	var seen Seen
	var last *time.Time
	if err := s.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE state IN ('open','flapping','clearing')), max(opened_at)
		FROM alarm WHERE origin = 'vdcm' AND `+where, arg).Scan(&seen.Total, &seen.Open, &last); err == nil && seen.Total > 0 {
		seen.LastSeen = last
		e.Seen = &seen
	}
	return e
}

// Request is the body of a change: the complete override (PUT replaces). A nil field inherits.
type Request struct {
	Severity    *string `json:"severity"`
	Category    *string `json:"category"`
	RaiseSoakS  *int    `json:"raiseSoakS"`
	ClearSoakS  *int    `json:"clearSoakS"`
	FlapCount   *int    `json:"flapCount"`
	FlapWindowS *int    `json:"flapWindowS"`
	FlapHoldS   *int    `json:"flapHoldS"`
	// Enabled defaults to true.
	Enabled *bool   `json:"enabled"`
	Note    *string `json:"note"`
	// Name labels the override of an alarm ID; the catalogue name is used when it is left out.
	Name *string `json:"name"`
}

// Validate checks a request against the bounds (alarm.OverrideBounds).
func (r Request) Validate() *ValidationError {
	b := alarm.OverrideBounds
	ve := &ValidationError{}
	bad := func(field, code, msg string) { ve.Fields = append(ve.Fields, FieldError{field, code, msg}) }
	rng := func(field string, v *int, lo, hi int) {
		if v != nil && (*v < lo || *v > hi) {
			bad(field, "range", fmt.Sprintf("%d to %d seconds", lo, hi))
		}
	}
	if r.Severity != nil && !alarm.ValidSeverity(*r.Severity) {
		bad("severity", "invalid", "critical, major, minor, warning or info")
	}
	if r.Category != nil && !alarm.ValidCategory(*r.Category) {
		bad("category", "invalid", "not an alarm category")
	}
	rng("raiseSoakS", r.RaiseSoakS, 0, b.MaxRaiseSoakS)
	rng("clearSoakS", r.ClearSoakS, 0, b.MaxClearSoakS)
	if r.FlapCount != nil && (*r.FlapCount < b.MinFlapCount || *r.FlapCount > b.MaxFlapCount) {
		bad("flapCount", "range", fmt.Sprintf("%d to %d changes", b.MinFlapCount, b.MaxFlapCount))
	}
	rng("flapWindowS", r.FlapWindowS, b.MinFlapWindowS, b.MaxFlapWindowS)
	rng("flapHoldS", r.FlapHoldS, b.MinFlapHoldS, b.MaxFlapHoldS)
	if r.Note != nil && len([]rune(*r.Note)) > b.MaxNoteLen {
		bad("note", "too_long", fmt.Sprintf("at most %d characters", b.MaxNoteLen))
	}
	if r.Name != nil && (strings.TrimSpace(*r.Name) == "" || len([]rune(*r.Name)) > b.MaxNameLen) {
		bad("name", "invalid", fmt.Sprintf("1 to %d characters", b.MaxNameLen))
	}
	if r.Severity == nil && r.Category == nil && r.RaiseSoakS == nil && r.ClearSoakS == nil && r.FlapCount == nil && r.FlapWindowS == nil && r.FlapHoldS == nil {
		bad("", "empty", "set at least one value, or reset the override to go back to the defaults")
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// Result is what a write did.
type Result struct {
	Before *OverrideView `json:"-"`
	After  *OverrideView `json:"-"`
	Entry  Entry         `json:"entry"`
	// Reclassified counts the stored alarms that were open and changed severity or category.
	Reclassified int `json:"reclassified"`
	// Changed is false when the request left the override as it was (nothing written, nothing audited).
	Changed bool `json:"changed"`
}

func sameOverride(a *alarm.Override, r Request, enabled bool, note string) bool {
	eq := func(x, y *int) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	es := func(x *string, y *alarm.Severity) bool {
		return (x == nil) == (y == nil) && (x == nil || *x == string(*y))
	}
	ec := func(x *string, y *alarm.Category) bool {
		return (x == nil) == (y == nil) && (x == nil || *x == string(*y))
	}
	return es(r.Severity, a.Severity) && ec(r.Category, a.Category) && eq(r.RaiseSoakS, a.RaiseSoakS) && eq(r.ClearSoakS, a.ClearSoakS) &&
		eq(r.FlapCount, a.FlapCount) && eq(r.FlapWindowS, a.FlapWindowS) && eq(r.FlapHoldS, a.FlapHoldS) && a.Enabled == enabled && a.Note == note
}

// Put sets the override of an alarm kind, replacing what was there. ifMatch must be the ETag of the
// override as the caller read it (`"r0"` when it read none). The open alarms of the kind are
// reclassified in the same transaction, so the health of the services they affect follows within the
// next health refresh.
func (s *Service) Put(ctx context.Context, k Key, req Request, ifMatch, actor string) (Result, error) {
	if ve := req.Validate(); ve != nil {
		return Result{}, ve
	}
	enabled := req.Enabled == nil || *req.Enabled
	note := ""
	if req.Note != nil {
		note = strings.TrimSpace(*req.Note)
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cur, err := loadOne(ctx, tx, k, true)
	if err != nil {
		return Result{}, err
	}
	if ETagOf(cur) != ifMatch {
		return Result{}, ErrPrecondition
	}
	var res Result
	if cur != nil {
		res.Before = viewOf(*cur)
		if sameOverride(cur, req, enabled, note) {
			res.After, res.Entry = res.Before, s.entry(ctx, k, cur)
			return res, nil
		}
	}
	name := k.Name
	if k.TypeID != nil {
		switch {
		case req.Name != nil:
			name = strings.TrimSpace(*req.Name)
		case cur != nil:
			name = cur.Name
		default:
			name = s.labelOf(ctx, k)
		}
	}
	now := s.now()
	var row pgx.Row
	if cur == nil {
		row = tx.QueryRow(ctx, `INSERT INTO alarm_override (type_id, name, severity, category, raise_soak_s, clear_soak_s, flap_count, flap_window_s,
				flap_hold_s, enabled, note, created_at, updated_at, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12,$13) RETURNING `+alarm.OverrideColumns,
			k.TypeID, name, req.Severity, req.Category, req.RaiseSoakS, req.ClearSoakS, req.FlapCount, req.FlapWindowS, req.FlapHoldS,
			enabled, note, now, actor)
	} else {
		row = tx.QueryRow(ctx, `UPDATE alarm_override SET name=$2, severity=$3, category=$4, raise_soak_s=$5, clear_soak_s=$6, flap_count=$7,
				flap_window_s=$8, flap_hold_s=$9, enabled=$10, note=$11, revision=nextval('alarm_override_revision_seq'), updated_at=$12, updated_by=$13
			WHERE id = $1::uuid RETURNING `+alarm.OverrideColumns,
			cur.ID, name, req.Severity, req.Category, req.RaiseSoakS, req.ClearSoakS, req.FlapCount, req.FlapWindowS, req.FlapHoldS,
			enabled, note, now, actor)
	}
	saved, err := alarm.ScanOverride(row)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" { // somebody created it between our read and our insert
		return Result{}, ErrPrecondition
	}
	if err != nil {
		return Result{}, err
	}
	res.Reclassified, err = s.reclassify(ctx, tx, k, now)
	if err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	if s.Cache != nil {
		s.Cache.Invalidate()
	}
	res.After, res.Changed = viewOf(saved), true
	res.Entry = s.entry(ctx, k, &saved)
	return res, nil
}

// Reset removes the override of an alarm kind: the defaults apply again. Resetting what has no
// override is not an error (ifMatch is then `"r0"`).
func (s *Service) Reset(ctx context.Context, k Key, ifMatch string) (Result, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cur, err := loadOne(ctx, tx, k, true)
	if err != nil {
		return Result{}, err
	}
	if ETagOf(cur) != ifMatch {
		return Result{}, ErrPrecondition
	}
	var res Result
	if cur == nil {
		res.Entry = s.entry(ctx, k, nil)
		return res, nil
	}
	res.Before = viewOf(*cur)
	if _, err := tx.Exec(ctx, `DELETE FROM alarm_override WHERE id = $1::uuid`, cur.ID); err != nil {
		return Result{}, err
	}
	res.Reclassified, err = s.reclassify(ctx, tx, k, s.now())
	if err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	if s.Cache != nil {
		s.Cache.Invalidate()
	}
	res.Changed = true
	res.Entry = s.entry(ctx, k, nil)
	return res, nil
}

// reclassify gives the stored, not yet cleared alarms of the kind the classification the overrides in
// force (as seen by tx) now ask for. A change is an alarm_event of kind severity_changed. Rows are locked
// in id order, like the ingestion does, so the two cannot deadlock.
func (s *Service) reclassify(ctx context.Context, tx pgx.Tx, k Key, now time.Time) (int, error) {
	list, err := alarm.LoadOverrides(ctx, tx)
	if err != nil {
		return 0, err
	}
	set := alarm.NewOverrideSet(list)
	where, arg := lookupSQL(k)
	if k.TypeID == nil { // a name override also reaches alarms that have an ID but no override of their own
		where = "lower(name) = lower($1)"
	}
	rows, err := tx.Query(ctx, `SELECT id::text, coalesce(type_id, 0), name, vdcm_severity, severity, category FROM alarm
		WHERE origin = 'vdcm' AND state <> 'cleared' AND `+where+` ORDER BY id FOR UPDATE`, arg)
	if err != nil {
		return 0, err
	}
	type change struct {
		id                       string
		sev, cat, prevSev, prevC string
	}
	var changes []change
	for rows.Next() {
		var id, name, vsev, sev, cat string
		var typeID int
		if err := rows.Scan(&id, &typeID, &name, &vsev, &sev, &cat); err != nil {
			rows.Close()
			return 0, err
		}
		cl := alarm.ClassifyWith(ctx, set, vdcm.RawAlarm{TypeID: typeID, Text: name, Severity: vsev})
		if string(cl.Severity) != sev || string(cl.Category) != cat {
			changes = append(changes, change{id, string(cl.Severity), string(cl.Category), sev, cat})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, c := range changes {
		if _, err := tx.Exec(ctx, `UPDATE alarm SET severity=$2, category=$3, updated_at=$4 WHERE id = $1::uuid`, c.id, c.sev, c.cat, now); err != nil {
			return 0, err
		}
		payload, _ := json.Marshal(map[string]string{"severity": c.sev, "category": c.cat, "previousSeverity": c.prevSev,
			"previousCategory": c.prevC, "reason": "alarm policy override"})
		if _, err := tx.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'severity_changed','rule',$3::jsonb)`,
			c.id, now, payload); err != nil {
			return 0, err
		}
	}
	return len(changes), nil
}
