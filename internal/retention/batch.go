package retention

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

var identRE = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// ident panics on anything that is not a plain lower-case SQL identifier:
// table and column names come from code, never from a request, and this keeps
// it so.
func ident(s string) string {
	if !identRE.MatchString(s) {
		panic(fmt.Sprintf("retention: %q is not a plain identifier", s))
	}
	return s
}

// partition is a child of a partitioned table.
type partition struct {
	name  string
	lower *time.Time // nil for a default partition or an unparsable bound
	upper *time.Time
}

// tableKind returns 'r' for an ordinary table, 'p' for a partitioned one and 0 when it does not exist.
func tableKind(ctx context.Context, db DB, table string) (byte, error) {
	var kind *string
	err := db.QueryRow(ctx, `SELECT c.relkind::text FROM pg_class c WHERE c.oid = to_regclass($1)`, ident(table)).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil // no such table
	}
	if err != nil {
		return 0, err
	}
	if kind == nil || *kind == "" {
		return 0, nil
	}
	return (*kind)[0], nil
}

// partitions lists the children of a partitioned table, oldest first.
func partitions(ctx context.Context, db DB, parent string) ([]partition, error) {
	rows, err := db.Query(ctx, `SELECT c.oid::regclass::text,
		(regexp_match(pg_get_expr(c.relpartbound, c.oid), 'FROM \(''([^'']+)''\)'))[1]::timestamptz,
		(regexp_match(pg_get_expr(c.relpartbound, c.oid), 'TO \(''([^'']+)''\)'))[1]::timestamptz
		FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = to_regclass($1) ORDER BY 2 NULLS LAST, 1`, ident(parent))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []partition
	for rows.Next() {
		var p partition
		if err := rows.Scan(&p.name, &p.lower, &p.upper); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// deleteBatch deletes at most limit rows of table that satisfy cond ($1..$n
// are args), without a long-running statement: the victims are picked by
// physical address, so the statement touches only the rows it deletes. For a
// partitioned table the partitions are visited oldest first; those that start
// at or after notBefore (when set) cannot hold matching rows and are skipped.
func deleteBatch(ctx context.Context, db DB, table, cond string, limit int, notBefore *time.Time, args ...any) (int64, error) {
	kind, err := tableKind(ctx, db, table)
	if err != nil || kind == 0 {
		return 0, err
	}
	targets := []string{ident(table)}
	if kind == 'p' {
		ps, err := partitions(ctx, db, table)
		if err != nil {
			return 0, err
		}
		targets = targets[:0]
		for _, p := range ps {
			if notBefore != nil && p.lower != nil && !p.lower.Before(*notBefore) {
				continue
			}
			targets = append(targets, p.name)
		}
	}
	args = append(append([]any(nil), args...), 0)
	limitArg := len(args)
	var total int64
	for _, t := range targets {
		args[limitArg-1] = limit - int(total)
		tag, err := db.Exec(ctx, fmt.Sprintf(`DELETE FROM %[1]s WHERE ctid = ANY(ARRAY(SELECT ctid FROM %[1]s WHERE %[2]s LIMIT $%[3]d))`,
			t, cond, limitArg), args...)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if total >= int64(limit) {
			break
		}
	}
	return total, nil
}

// DeleteOldRows deletes at most env.Limit rows of table whose timeCol is
// before env.Cutoff and that satisfy extra (an SQL condition with its own
// parameters $1.., or ""). It works for ordinary and monthly partitioned tables
// and does nothing for a table that does not exist. Partitions that end before
// the cutoff and are empty are dropped once nothing more is left to delete.
func DeleteOldRows(ctx context.Context, env Env, table, timeCol, extra string, args ...any) (Batch, error) {
	n := len(args) + 1
	cond := fmt.Sprintf("%s < $%d", ident(timeCol), n)
	if extra != "" {
		cond = "(" + extra + ") AND " + cond
	}
	all := append(append([]any(nil), args...), env.Cutoff)
	cutoff := env.Cutoff
	deleted, err := deleteBatch(ctx, env.DB, table, cond, env.Limit, &cutoff, all...)
	if err != nil {
		return Batch{Deleted: deleted}, err
	}
	b := Batch{Deleted: deleted, More: deleted >= int64(env.Limit)}
	if !b.More {
		if _, err := DropEmptyPartitionsBefore(ctx, env.DB, table, env.Cutoff); err != nil {
			return b, err
		}
	}
	return b, nil
}

// DropEmptyPartitionsBefore drops the partitions of parent that end at or
// before the given time and hold no rows. It returns how many it dropped.
func DropEmptyPartitionsBefore(ctx context.Context, db DB, parent string, before time.Time) (int, error) {
	kind, err := tableKind(ctx, db, parent)
	if err != nil || kind != 'p' {
		return 0, err
	}
	ps, err := partitions(ctx, db, parent)
	if err != nil {
		return 0, err
	}
	dropped := 0
	for _, p := range ps {
		if p.upper == nil || p.upper.After(before) {
			continue
		}
		var has bool
		if err := db.QueryRow(ctx, fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s)`, p.name)).Scan(&has); err != nil {
			return dropped, err
		}
		if has {
			continue
		}
		if _, err := db.Exec(ctx, `DROP TABLE `+p.name); err != nil {
			return dropped, err
		}
		dropped++
	}
	return dropped, nil
}

// EnsureMonthPartitions creates the monthly partitions of table from `back`
// months before now to `ahead` months after it, like ensure_month_partitions
// but on the injected clock. It does nothing for a table that does not exist.
func EnsureMonthPartitions(ctx context.Context, db DB, table string, now time.Time, back, ahead int) (int, error) {
	kind, err := tableKind(ctx, db, table)
	if err != nil || kind != 'p' {
		return 0, err
	}
	m := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	created := 0
	for i := -back; i <= ahead; i++ {
		from := m.AddDate(0, i, 0)
		to := from.AddDate(0, 1, 0)
		child := fmt.Sprintf("%s_y%04dm%02d", ident(table), from.Year(), int(from.Month()))
		var exists bool
		if err := db.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, child).Scan(&exists); err != nil {
			return created, err
		}
		if exists {
			continue
		}
		if _, err := db.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			child, table, from.Format("2006-01-02 00:00:00+00"), to.Format("2006-01-02 00:00:00+00"))); err != nil { // explicit UTC: a bare date would follow the session time zone
			return created, err
		}
		created++
	}
	return created, nil
}

// DeleteRows deletes at most limit rows of table that satisfy cond ($1..$n are args), the way DeleteOldRows does
// (victims picked by physical address, one partition at a time), for callers outside this package that have their
// own condition: the disk cleanup (internal/diskhealth). It does nothing for a table that does not exist.
func DeleteRows(ctx context.Context, db DB, table, cond string, limit int, args ...any) (int64, error) {
	return deleteBatch(ctx, db, table, cond, limit, nil, args...)
}
