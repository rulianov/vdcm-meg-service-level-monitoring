package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// Retired services forward what the operator attached to them (docs/ARCHITECTURE.md §7.5).
//
// A service that is merged into another (the engine's Reconcile, or a Syncer retirement whose members went to exactly
// one kept service) is retired with forwarded_to. Things an operator made for the
// service by id keep their meaning only if they follow it: a mask, a silence and a maintenance window that name the
// retired service would otherwise cover nothing for good, because a stored id of a retired service resolves to
// itself alone. FollowForwards moves them to the live service the retired one was forwarded to (following
// forwarded_to when that service was retired in turn, at most maxForwardDepth steps). It is the one code path for
// every retirement: the engine's apply and the Syncer call it in the transaction that retires, so the move and the retirement commit together,
// and it is idempotent (after it nothing names a retired service that has a live target). Each row it changes gets an
// audit entry (action service.forward) with the old and the new service. A stored id that names the live service
// survives the later purge of the retired row, which a read-time resolution through forwarded_to would not.
const maxForwardDepth = 8

// ForwardResult counts the rows that were moved.
type ForwardResult struct {
	Masks, Silences, Windows int
}

// Total is the number of rows moved.
func (r ForwardResult) Total() int { return r.Masks + r.Silences + r.Windows }

// forwardTargets maps every retired service that has a live target to that target.
const forwardTargetsSQL = `
WITH RECURSIVE ch(origin, cur, depth) AS (
  SELECT id, forwarded_to, 1 FROM service WHERE retired_at IS NOT NULL AND forwarded_to IS NOT NULL
  UNION ALL
  SELECT ch.origin, s.forwarded_to, ch.depth + 1 FROM ch JOIN service s ON s.id = ch.cur
  WHERE s.retired_at IS NOT NULL AND s.forwarded_to IS NOT NULL AND ch.depth < $1)
SELECT DISTINCT ON (ch.origin) ch.origin::text, ch.cur::text
FROM ch JOIN service l ON l.id = ch.cur AND l.retired_at IS NULL
ORDER BY ch.origin, ch.depth`

func forwardTargets(ctx context.Context, tx pgx.Tx) (map[string]string, error) {
	rows, err := tx.Query(ctx, forwardTargetsSQL, maxForwardDepth)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var o, t string
		if err := rows.Scan(&o, &t); err != nil {
			return nil, err
		}
		out[o] = t
	}
	return out, rows.Err()
}

func forwardAudit(ctx context.Context, tx pgx.Tx, now time.Time, target string, before, after any) error {
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	_, err := tx.Exec(ctx, `INSERT INTO audit_log (at, actor, action, target, before, after) VALUES ($1,'system','service.forward',$2,$3::jsonb,$4::jsonb)`,
		now, target, b, a)
	return err
}

// FollowForwards moves the masks, silences and maintenance windows that name a retired service to its live target.
func FollowForwards(ctx context.Context, tx pgx.Tx, now time.Time) (ForwardResult, error) {
	var res ForwardResult
	fwd, err := forwardTargets(ctx, tx)
	if err != nil || len(fwd) == 0 {
		return res, err
	}
	origins := make([]string, 0, len(fwd))
	for o := range fwd {
		origins = append(origins, o)
	}

	// Masks (alarm_mask.service_id).
	type mv struct{ id, from string }
	var masks []mv
	rows, err := tx.Query(ctx, `SELECT id::text, service_id::text FROM alarm_mask WHERE service_id = ANY($1::uuid[]) ORDER BY id`, origins)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var m mv
		if err := rows.Scan(&m.id, &m.from); err != nil {
			rows.Close()
			return res, err
		}
		masks = append(masks, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for _, m := range masks {
		to := fwd[m.from]
		if _, err := tx.Exec(ctx, `UPDATE alarm_mask SET service_id = $2::uuid, updated_at = $3 WHERE id = $1::uuid AND service_id = $4::uuid`, m.id, to, now, m.from); err != nil {
			return res, err
		}
		if err := forwardAudit(ctx, tx, now, "alarm_mask:"+m.id, map[string]any{"serviceId": m.from}, map[string]any{"serviceId": to}); err != nil {
			return res, err
		}
		res.Masks++
	}

	// Silences (silence.matcher.serviceId).
	var sil []mv
	rows, err = tx.Query(ctx, `SELECT id::text, matcher->>'serviceId' FROM silence WHERE matcher->>'serviceId' = ANY($1::text[]) ORDER BY id`, origins)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var m mv
		if err := rows.Scan(&m.id, &m.from); err != nil {
			rows.Close()
			return res, err
		}
		sil = append(sil, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for _, m := range sil {
		to := fwd[m.from]
		if _, err := tx.Exec(ctx, `UPDATE silence SET matcher = jsonb_set(matcher, '{serviceId}', to_jsonb($2::text)) WHERE id = $1::uuid AND matcher->>'serviceId' = $3`, m.id, to, m.from); err != nil {
			return res, err
		}
		if err := forwardAudit(ctx, tx, now, "silence:"+m.id, map[string]any{"serviceId": m.from}, map[string]any{"serviceId": to}); err != nil {
			return res, err
		}
		res.Silences++
	}

	// Maintenance windows (maintenance_window.scope.serviceIds).
	type win struct {
		id    string
		scope map[string]json.RawMessage
		ids   []string
	}
	var wins []win
	rows, err = tx.Query(ctx, `SELECT id::text, scope FROM maintenance_window WHERE scope->'serviceIds' ?| $1::text[] ORDER BY id`, origins)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var w win
		var raw []byte
		if err := rows.Scan(&w.id, &raw); err != nil {
			rows.Close()
			return res, err
		}
		if json.Unmarshal(raw, &w.scope) != nil || json.Unmarshal(w.scope["serviceIds"], &w.ids) != nil {
			continue
		}
		wins = append(wins, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for _, w := range wins {
		var next []string
		seen := map[string]bool{}
		for _, id := range w.ids {
			if t, ok := fwd[id]; ok {
				id = t
			}
			if !seen[id] {
				seen[id] = true
				next = append(next, id)
			}
		}
		nb, _ := json.Marshal(next)
		w.scope["serviceIds"] = nb
		sb, _ := json.Marshal(w.scope)
		if _, err := tx.Exec(ctx, `UPDATE maintenance_window SET scope = $2::jsonb WHERE id = $1::uuid`, w.id, sb); err != nil {
			return res, err
		}
		if err := forwardAudit(ctx, tx, now, "maintenance_window:"+w.id, map[string]any{"serviceIds": w.ids}, map[string]any{"serviceIds": next}); err != nil {
			return res, err
		}
		res.Windows++
	}
	return res, nil
}
