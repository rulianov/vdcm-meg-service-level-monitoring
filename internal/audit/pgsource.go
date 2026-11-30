package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGSource reads audit_log.
type PGSource struct{ Pool *pgxpool.Pool }

// likeEscape makes s safe inside a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// where builds the WHERE clause and its arguments. Every value is a bound
// parameter; only fixed text is concatenated.
func where(f Filter, cur *Cursor) (string, []any) {
	var conds []string
	var args []any
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Actor != "" {
		conds = append(conds, "actor = "+bind(f.Actor))
	}
	if f.Action != "" {
		if p, ok := strings.CutSuffix(f.Action, "*"); ok {
			conds = append(conds, `action LIKE `+bind(likeEscape(p)+"%")+` ESCAPE '\'`)
		} else {
			conds = append(conds, "action = "+bind(f.Action))
		}
	}
	if f.Category != "" {
		like, exact := bind(likeEscape(f.Category)+".%"), bind(f.Category)
		conds = append(conds, `(action LIKE `+like+` ESCAPE '\' OR action = `+exact+`)`)
	}
	if f.Target != "" {
		conds = append(conds, `target ILIKE `+bind("%"+likeEscape(f.Target)+"%")+` ESCAPE '\'`)
	}
	if f.Q != "" {
		p := bind("%" + likeEscape(f.Q) + "%")
		conds = append(conds, fmt.Sprintf(`(actor ILIKE %[1]s ESCAPE '\' OR action ILIKE %[1]s ESCAPE '\' OR target ILIKE %[1]s ESCAPE '\')`, p))
	}
	if !f.From.IsZero() {
		conds = append(conds, "at >= "+bind(f.From))
	}
	if !f.To.IsZero() {
		conds = append(conds, "at < "+bind(f.To))
	}
	if cur != nil {
		conds = append(conds, fmt.Sprintf("(at, id::text) < (%s, %s)", bind(cur.At), bind(cur.ID)))
	}
	if len(conds) == 0 {
		return "TRUE", nil
	}
	return strings.Join(conds, " AND "), args
}

const cols = `id::text, at, actor, actor_ip, action, target, before IS NOT NULL, after IS NOT NULL`

func scan(row pgx.Row, withValues bool) (Entry, error) {
	var e Entry
	if withValues {
		var before, after []byte
		if err := row.Scan(&e.ID, &e.At, &e.Actor, &e.IP, &e.Action, &e.Target, &e.HasBefore, &e.HasAfter, &before, &after); err != nil {
			return e, err
		}
		e.Before, e.After = before, after
	} else if err := row.Scan(&e.ID, &e.At, &e.Actor, &e.IP, &e.Action, &e.Target, &e.HasBefore, &e.HasAfter); err != nil {
		return e, err
	}
	e.Category = Category(e.Action)
	return e, nil
}

func (s *PGSource) List(ctx context.Context, f Filter, cur *Cursor, limit int) ([]Entry, error) {
	w, args := where(f, cur)
	rows, err := s.Pool.Query(ctx, `SELECT `+cols+` FROM audit_log WHERE `+w+
		fmt.Sprintf(` ORDER BY at DESC, id::text DESC LIMIT %d`, limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scan(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PGSource) Count(ctx context.Context, f Filter, max int) (n int, err error) {
	w, args := where(f, nil)
	err = s.Pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM (SELECT 1 FROM audit_log WHERE %s LIMIT %d) c`, w, max), args...).Scan(&n)
	return
}

func (s *PGSource) Get(ctx context.Context, id string) (*Entry, error) {
	e, err := scan(s.Pool.QueryRow(ctx, `SELECT `+cols+`, before, after FROM audit_log WHERE id = $1::uuid`, id), true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *PGSource) Each(ctx context.Context, f Filter, max int, fn func(Entry) error) error {
	w, args := where(f, nil)
	rows, err := s.Pool.Query(ctx, `SELECT `+cols+`, before, after FROM audit_log WHERE `+w+
		fmt.Sprintf(` ORDER BY at DESC, id::text DESC LIMIT %d`, max), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scan(rows, true)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *PGSource) Facets(ctx context.Context, since time.Time) (Facets, error) {
	out := Facets{Actors: []string{}, Actions: []string{}, Categories: []string{}}
	for _, q := range []struct {
		sql string
		dst *[]string
	}{
		{`SELECT DISTINCT actor FROM audit_log WHERE at >= $1 ORDER BY actor LIMIT 500`, &out.Actors},
		{`SELECT DISTINCT action FROM audit_log WHERE at >= $1 ORDER BY action LIMIT 500`, &out.Actions},
	} {
		rows, err := s.Pool.Query(ctx, q.sql, since)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return out, err
			}
			*q.dst = append(*q.dst, v)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
	}
	seen := map[string]bool{}
	for _, a := range out.Actions {
		if c := Category(a); !seen[c] {
			seen[c] = true
			out.Categories = append(out.Categories, c)
		}
	}
	return out, nil
}
