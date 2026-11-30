package devicetag

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore reads device tags from PostgreSQL. It is also the resolver's Source.
type PGStore struct{ Pool *pgxpool.Pool }

// NewPGStore wraps a pool.
func NewPGStore(p *pgxpool.Pool) *PGStore { return &PGStore{Pool: p} }

// Devices implements Source. keys are tags to match (compared with lower(btrim(...)) on both sides, so the caller
// need not fold the case); none adds the devices that carry no tag. Removed devices are not included.
func (s *PGStore) Devices(ctx context.Context, keys []string, none bool) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM vdcm
		WHERE removed_at IS NULL AND (
		  EXISTS (SELECT 1 FROM unnest(tags) t WHERE lower(btrim(t)) = ANY(ARRAY(SELECT lower(btrim(k)) FROM unnest($1::text[]) k)))
		  OR ($2 AND NOT EXISTS (SELECT 1 FROM unnest(tags) t WHERE btrim(t) <> '')))
		ORDER BY id`, keys, none)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// List returns the tags of the live devices with their device counts and the number of live devices without a tag.
func (s *PGStore) List(ctx context.Context) (tags []Count, untagged int, err error) {
	rows, err := s.Pool.Query(ctx, `SELECT v.id::text, t FROM vdcm v, unnest(v.tags) t WHERE v.removed_at IS NULL AND btrim(t) <> ''`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var pairs []Pair
	for rows.Next() {
		var p Pair
		if err := rows.Scan(&p.Device, &p.Tag); err != nil {
			return nil, 0, err
		}
		pairs = append(pairs, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()
	err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM vdcm WHERE removed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM unnest(tags) t WHERE btrim(t) <> '')`).Scan(&untagged)
	return Group(pairs), untagged, err
}
