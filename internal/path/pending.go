package path

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PathChange is a service whose path a refresh would give a new version.
type PathChange struct {
	ServiceID string `json:"serviceId"`
	// Version is the latest stored version (0: none yet, the refresh writes the first).
	Version int `json:"version"`
}

// PendingIn says, without writing anything, which of the services a refresh would give a new path version: the graph of each is built
// on the state tx sees (which may hold writes of the caller that are rolled back afterwards: the dry run of the Admin rebuild) and
// hashed as Refresh hashes it, and compared with the latest stored version, the same way save compares (a latest version hashed by the
// other model's rule is decoded and hashed again). ids nil means every live service. The live state of the groups (model groups) is
// read from the pool, as Refresh reads it. The result counts as Refresh's would, with Created the number of changes.
func (s *Store) PendingIn(ctx context.Context, tx pgx.Tx, ids []string) ([]PathChange, Result, error) {
	var res Result
	var out []PathChange
	if ids == nil {
		rows, err := tx.Query(ctx, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY id`)
		if err != nil {
			return nil, res, err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, res, err
		}
	}
	model := s.model(ctx)
	now := s.Clock.Now()
	for len(ids) > 0 {
		part := ids[:min(chunk, len(ids))]
		ids = ids[len(part):]
		inputs, err := load(ctx, tx, part, model, now)
		if err != nil {
			return nil, res, err
		}
		latest, err := latestRows(ctx, tx, part)
		if err != nil {
			return nil, res, err
		}
		order, graphs, _, r := s.buildGraphs(ctx, part, inputs, model, now, nil)
		res.add(r)
		for _, id := range order {
			b := graphs[id]
			hash, err := hashBy(b.rule, b.g)
			if err != nil {
				return nil, res, err
			}
			cur, have := latest[id]
			if have && cur.hash == hash {
				res.Unchanged++
				continue
			}
			if have && ruleOfHash(cur.hash) != b.rule {
				same, err := sameUnderRule(ctx, tx, id, cur.version, b.rule, hash)
				if err != nil {
					return nil, res, err
				}
				if same {
					res.Unchanged++
					continue
				}
			}
			res.Created++
			out = append(out, PathChange{ServiceID: id, Version: cur.version})
		}
	}
	return out, res, nil
}

// sameUnderRule says whether the stored version, hashed by rule, has the hash: a version written under the other model that a refresh
// would only re-label (save).
func sameUnderRule(ctx context.Context, tx pgx.Tx, id string, version int, rule hashRule, hash string) (bool, error) {
	var old []byte
	err := tx.QueryRow(ctx, `SELECT graph FROM service_path WHERE service_id = $1::uuid AND version = $2`, id, version).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var prev Graph
	if json.Unmarshal(old, &prev) != nil {
		return false, nil
	}
	h, err := hashBy(rule, prev)
	return err == nil && h == hash, nil
}
