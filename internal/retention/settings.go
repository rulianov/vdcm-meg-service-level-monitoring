package retention

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxDays is the longest retention period that can be set (100 years).
const MaxDays = 36500

// Setting is the retention of one policy as an administrator sees it.
type Setting struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Group       string `json:"group"`
	// Days is the period in force; 0 keeps the data forever.
	Days        int `json:"days"`
	DefaultDays int `json:"defaultDays"`
	MinDays     int `json:"minDays"`
	// Custom says an administrator set it; otherwise the default applies.
	Custom    bool       `json:"custom"`
	UpdatedAt *time.Time `json:"updatedAt"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

// Change sets the period of one policy.
type Change struct {
	Key  string `json:"key"`
	Days int    `json:"days"`
}

// FieldError is one invalid field of a request.
type FieldError struct{ Field, Code, Message string }

// ValidationError lists what is wrong with a request.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return strings.Join(parts, "; ")
}

// ErrPrecondition means the settings changed since the caller read them.
var ErrPrecondition = errors.New("the retention settings changed since you read them")

// SettingsStore reads and writes retention_setting.
type SettingsStore struct {
	Pool *pgxpool.Pool
	Reg  *Registry
}

func (s *SettingsStore) reg() *Registry {
	if s.Reg != nil {
		return s.Reg
	}
	return Default
}

type stored struct {
	days int
	at   time.Time
	by   string
}

func (s *SettingsStore) load(ctx context.Context, q DB) (map[string]stored, error) {
	rows, err := q.Query(ctx, `SELECT key, days, updated_at, updated_by FROM retention_setting`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]stored{}
	for rows.Next() {
		var k string
		var v stored
		if err := rows.Scan(&k, &v.days, &v.at, &v.by); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func merge(reg *Registry, st map[string]stored) []Setting {
	ps := reg.Policies()
	out := make([]Setting, 0, len(ps))
	for _, p := range ps {
		e := Setting{Key: p.Key, Title: p.Title, Description: p.Description, Group: p.Group,
			Days: p.DefaultDays, DefaultDays: p.DefaultDays, MinDays: p.MinDays}
		if v, ok := st[p.Key]; ok {
			at := v.at
			e.Days, e.Custom, e.UpdatedAt, e.UpdatedBy = v.days, true, &at, v.by
		}
		out = append(out, e)
	}
	return out
}

// List returns every registered policy with its period in force.
func (s *SettingsStore) List(ctx context.Context) ([]Setting, error) {
	st, err := s.load(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	return merge(s.reg(), st), nil
}

// ETag identifies the periods in force: it changes when any of them does.
func ETag(items []Setting) string {
	h := sha256.New()
	keys := make([]string, 0, len(items))
	byKey := map[string]int{}
	for _, it := range items {
		keys = append(keys, it.Key)
		byKey[it.Key] = it.Days
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%d\n", k, byKey[k])
	}
	return `"` + hex.EncodeToString(h.Sum(nil))[:16] + `"`
}

// Validate checks changes against the registered policies.
func (s *SettingsStore) Validate(changes []Change) *ValidationError {
	ve := &ValidationError{}
	if len(changes) == 0 {
		ve.Fields = append(ve.Fields, FieldError{"items", "empty", "send at least one item"})
	}
	seen := map[string]bool{}
	for i, c := range changes {
		field := fmt.Sprintf("items[%d]", i)
		p, ok := s.reg().Policy(c.Key)
		switch {
		case !ok:
			ve.Fields = append(ve.Fields, FieldError{field + ".key", "unknown", "no such retention policy: " + c.Key})
			continue
		case seen[c.Key]:
			ve.Fields = append(ve.Fields, FieldError{field + ".key", "duplicate", c.Key + " is given twice"})
			continue
		}
		seen[c.Key] = true
		switch {
		case c.Days < 0:
			ve.Fields = append(ve.Fields, FieldError{field + ".days", "range", "days cannot be negative"})
		case c.Days > MaxDays:
			ve.Fields = append(ve.Fields, FieldError{field + ".days", "range", fmt.Sprintf("at most %d days", MaxDays)})
		case c.Days != 0 && c.Days < p.MinDays:
			ve.Fields = append(ve.Fields, FieldError{field + ".days", "range",
				fmt.Sprintf("%s is kept at least %d days (0 keeps it forever)", p.Title, p.MinDays)})
		}
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// Update applies changes if ifMatch is the ETag of the current settings. It
// returns the settings before and after.
func (s *SettingsStore) Update(ctx context.Context, ifMatch string, changes []Change, actor string, now time.Time) (before, after []Setting, err error) {
	if ve := s.Validate(changes); ve != nil {
		return nil, nil, ve
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE retention_setting IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, nil, err
	}
	st, err := s.load(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	before = merge(s.reg(), st)
	if ETag(before) != ifMatch {
		return before, nil, ErrPrecondition
	}
	for _, c := range changes {
		p, _ := s.reg().Policy(c.Key)
		if c.Days == p.DefaultDays {
			// Back to the default: no row, so a later change of the default applies.
			if _, err := tx.Exec(ctx, `DELETE FROM retention_setting WHERE key=$1`, c.Key); err != nil {
				return nil, nil, err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO retention_setting (key, days, updated_at, updated_by) VALUES ($1,$2,$3,$4)
			ON CONFLICT (key) DO UPDATE SET days=EXCLUDED.days, updated_at=EXCLUDED.updated_at, updated_by=EXCLUDED.updated_by`,
			c.Key, c.Days, now, actor); err != nil {
			return nil, nil, err
		}
	}
	if st, err = s.load(ctx, tx); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return before, merge(s.reg(), st), nil
}
