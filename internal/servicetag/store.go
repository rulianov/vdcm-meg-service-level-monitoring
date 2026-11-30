package servicetag

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
)

// ErrNotFound is returned for an unknown service, and for a retired one that nothing took over.
var ErrNotFound = errors.New("no such service")

// Count is one line of the tag list: a tag as it is shown and the number of live (merged) services that carry it.
type Count struct {
	Tag      string `json:"tag"`
	Services int    `json:"services"`
}

// Change is what a write did. Before and After are the tag lists of the merged service (the union of its members'
// lists, in order, before and after).
type Change struct {
	// ID is the canonical id of the merged service (its group id).
	ID string
	// ServiceIDs are the live member services that were written, the smallest id first.
	ServiceIDs []string
	Before     []string
	After      []string
}

// PGStore reads and writes service tags in PostgreSQL.
type PGStore struct{ Pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(p *pgxpool.Pool) *PGStore { return &PGStore{Pool: p} }

// Set replaces the tags of the merged service the id belongs to: the same (already normalised) list is written on
// every live member service, in one transaction. The id may be that of any member, or of a service that was merged
// away (a retired one is followed through forwarded_to, as GET /services/{id} does); a retired service nothing took
// over and an unknown id are ErrNotFound. The transaction takes the advisory lock of the service writers, so a
// discovery sync or a correlation run never sees half of the group written.
func (s *PGStore) Set(ctx context.Context, id string, tags []string) (*Change, error) {
	if !httpx.IsUUID(id) {
		return nil, ErrNotFound
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, service.AdvisoryLockKey); err != nil {
		return nil, err
	}
	var retired bool
	if err := tx.QueryRow(ctx, `SELECT retired_at IS NOT NULL FROM service WHERE id = $1::uuid`, id).Scan(&retired); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if retired {
		to, ok := servicegroup.ForwardedTo(ctx, tx, id)
		if !ok {
			return nil, ErrNotFound
		}
		id = to
	}
	groups, err := servicegroup.Load(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text, tags FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NULL ORDER BY id FOR UPDATE`, groups.Members(id))
	if err != nil {
		return nil, err
	}
	ch := &Change{ID: groups.GroupOf(id)}
	var before [][]string
	for rows.Next() {
		var sid string
		var have []string
		if err := rows.Scan(&sid, &have); err != nil {
			rows.Close()
			return nil, err
		}
		ch.ServiceIDs = append(ch.ServiceIDs, sid)
		before = append(before, have)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ch.ServiceIDs) == 0 {
		return nil, ErrNotFound
	}
	if tags == nil {
		tags = []string{}
	}
	if _, err := tx.Exec(ctx, `UPDATE service SET tags = $2::text[] WHERE id = ANY($1::uuid[])`, ch.ServiceIDs, tags); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	ch.Before, ch.After = devicetag.Merge(before...), slices.Clone(tags)
	return ch, nil
}

// List returns the tags in use on live services with the number of merged services that carry each: grouped without
// regard to case and surrounding spaces, the most frequent spelling shown (ties: the alphabetically first), sorted
// without regard to case. Services that read the same input service are one service, however many of them carry the
// tag. Never nil.
func (s *PGStore) List(ctx context.Context) ([]Count, error) {
	groups, err := servicegroup.Load(ctx, s.Pool)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, `SELECT s.id::text, t FROM service s, unnest(s.tags) t WHERE s.retired_at IS NULL AND btrim(t) <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pairs []devicetag.Pair
	for rows.Next() {
		var id, tag string
		if err := rows.Scan(&id, &tag); err != nil {
			return nil, err
		}
		pairs = append(pairs, devicetag.Pair{Device: groups.GroupOf(id), Tag: tag})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return Counts(pairs), nil
}

// Counts groups (canonical service, tag) pairs the way devicetag.Group groups (device, tag) pairs.
func Counts(pairs []devicetag.Pair) []Count {
	g := devicetag.Group(pairs)
	out := make([]Count, 0, len(g))
	for _, c := range g {
		out = append(out, Count{Tag: c.Tag, Services: c.Devices})
	}
	return out
}
