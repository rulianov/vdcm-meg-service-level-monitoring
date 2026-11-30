package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/servicegroup"
)

// ErrNotFound is returned for an unknown window.
var ErrNotFound = errors.New("no such maintenance window")

// Store keeps windows in the maintenance_window table.
type Store struct{ Pool *pgxpool.Pool }

const windowColumns = `id::text, scope, starts_at, ends_at, coalesce(rrule,''), tz, reason, created_by, created_at`

func scanWindow(row pgx.Row) (Window, error) {
	var (
		w     Window
		scope []byte
		rrule string
	)
	if err := row.Scan(&w.ID, &scope, &w.Start, &w.End, &rrule, &w.TZ, &w.Reason, &w.CreatedBy, &w.CreatedAt); err != nil {
		return w, err
	}
	if err := json.Unmarshal(scope, &w.Scope); err != nil {
		return w, fmt.Errorf("window %s: bad scope: %w", w.ID, err)
	}
	rec, err := ParseRRule(rrule)
	if err != nil {
		return w, fmt.Errorf("window %s: %w", w.ID, err)
	}
	w.Recurrence = rec
	w.Scope.normalize()
	return w, nil
}

func (s *Scope) normalize() {
	if s.ServiceIDs == nil {
		s.ServiceIDs = []string{}
	}
	if s.VDCMIDs == nil {
		s.VDCMIDs = []string{}
	}
	if s.HAGroupIDs == nil {
		s.HAGroupIDs = []string{}
	}
	if s.Tags == nil {
		s.Tags = []string{}
	}
}

// List returns every window, newest first.
func (s *Store) List(ctx context.Context) ([]Window, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+windowColumns+` FROM maintenance_window ORDER BY starts_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Window{}
	for rows.Next() {
		w, err := scanWindow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Get returns one window.
func (s *Store) Get(ctx context.Context, id string) (Window, error) {
	w, err := scanWindow(s.Pool.QueryRow(ctx, `SELECT `+windowColumns+` FROM maintenance_window WHERE id::text=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// Create inserts a window and returns it with its ID.
func (s *Store) Create(ctx context.Context, w Window) (Window, error) {
	scope, _ := json.Marshal(w.Scope)
	row := s.Pool.QueryRow(ctx, `INSERT INTO maintenance_window (scope, starts_at, ends_at, rrule, tz, reason, created_by)
		VALUES ($1::jsonb,$2,$3,NULLIF($4,''),$5,$6,$7) RETURNING `+windowColumns,
		string(scope), w.Start, w.End, w.Recurrence.RRule(), w.zone(), w.Reason, w.CreatedBy)
	return scanWindow(row)
}

// Update replaces the editable fields of a window.
func (s *Store) Update(ctx context.Context, w Window) (Window, error) {
	scope, _ := json.Marshal(w.Scope)
	row := s.Pool.QueryRow(ctx, `UPDATE maintenance_window SET scope=$2::jsonb, starts_at=$3, ends_at=$4,
		rrule=NULLIF($5,''), tz=$6, reason=$7 WHERE id::text=$1 RETURNING `+windowColumns,
		w.ID, string(scope), w.Start, w.End, w.Recurrence.RRule(), w.zone(), w.Reason)
	got, err := scanWindow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return got, ErrNotFound
	}
	return got, err
}

// Delete removes a window.
func (s *Store) Delete(ctx context.Context, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM maintenance_window WHERE id::text=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Active returns the windows that cover t.
func (s *Store) Active(ctx context.Context, t time.Time) ([]Window, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []Window
	for _, w := range all {
		if w.ActiveAt(t) {
			out = append(out, w)
		}
	}
	return out, nil
}

// CoveredServices returns the services (ID to the ID of a covering window)
// that the active windows cover. A service is covered when it is listed, when
// it carries a tag of the scope, or when every vDCM that hosts one of its
// entities is covered, directly or through its HA group (docs/ARCHITECTURE.md
// §8.5). A listed service covers every member of its merged service. It reads only what it needs: no active
// window, no query.
func (s *Store) CoveredServices(ctx context.Context, t time.Time) (map[string]string, error) {
	active, err := s.Active(ctx, t)
	if err != nil || len(active) == 0 {
		return nil, err
	}
	// A listed service stands for the whole merged service it belongs to (Scope.Expanded).
	groups, err := servicegroup.Load(ctx, s.Pool)
	if err != nil {
		return nil, fmt.Errorf("merged services: %w", err)
	}
	out := map[string]string{}
	for _, w := range active {
		sc := w.Scope.Expanded(groups)
		rows, err := s.Pool.Query(ctx, `
			SELECT s.id::text FROM service s
			WHERE s.retired_at IS NULL AND (s.id::text = ANY($1) OR EXISTS (SELECT 1 FROM unnest(s.tags) t WHERE lower(t) = ANY($2::text[])))
			UNION
			SELECT m.service_id::text
			FROM service_member m
			JOIN entity e ON e.id = m.entity_id
			JOIN vdcm v ON v.id = e.vdcm_id
			WHERE ($3::text[] <> '{}' OR $4::text[] <> '{}') AND m.role <> 'receiver'
			GROUP BY m.service_id
			HAVING bool_and(v.id::text = ANY($3) OR coalesce(v.ha_group_id::text = ANY($4), false))`,
			sc.ServiceIDs, lowerAll(sc.Tags), sc.VDCMIDs, sc.HAGroupIDs)
		if err != nil {
			return nil, fmt.Errorf("services covered by window %s: %w", w.ID, err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			if _, seen := out[id]; !seen {
				out[id] = w.ID
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}
