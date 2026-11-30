package service

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/devicetag"
)

// Service tags (docs/API_SPEC.md §3.5b) are free-form labels an operator puts on a service (service.tags). Nothing
// the monitor derives writes them: discovery, the Syncer and the correlation engine only CARRY them. A service row
// that is created, merged, split or retired takes over the tags of the rows it replaces, so that the operator's work
// survives the rows the monitor rebuilds. The rule, in one place for both writers:
//
//   - a service that absorbs others (a merge: the others are retired with forwarded_to, or retired by the Syncer
//     because the component they held is now one service) receives the union of their tags;
//   - a service that is created out of members of others (a split, or a row that replaces a retired one) starts with
//     the union of their tags;
//   - a retired row keeps its tags (it is history, nothing reads it);
//   - the union keeps the order (the keeper's tags first, then the others by age), drops repeats without regard to
//     case and is cut to devicetag.MaxTagsPerDevice tags.
//
// Rows that stay with the same members are never touched: an unchanged inventory writes no tag.

// NodeKindNames are the entity kinds that identify a service: a member of one of them that two service rows share
// proves that one row replaces or is part of the other. A source or output transport stream does not: it carries
// several services, so sharing one proves nothing (the same reason the Syncer's joined-component pass ignores them).
func NodeKindNames() []string {
	return []string{string(vdcm.KindInputService), string(vdcm.KindProcessingService), string(vdcm.KindProfile),
		string(vdcm.KindOutputService), string(vdcm.KindDecodeOutput), string(vdcm.KindPackager)}
}

// ReplacedBy reports which of the candidate services share a service-identifying member with the service (see
// NodeKindNames; legs and receivers do not count). It reads the members as they are now, so a caller asks before it
// moves the members away from the candidates.
func ReplacedBy(ctx context.Context, tx pgx.Tx, id string, candidates []string) ([]string, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT b.service_id::text
		FROM service_member a
		JOIN entity e ON e.id = a.entity_id AND e.kind = ANY($3::text[])
		JOIN service_member b ON b.entity_id = a.entity_id AND b.service_id = ANY($2::uuid[]) AND b.service_id <> a.service_id
		WHERE a.service_id = $1::uuid AND a.role NOT IN ('`+RoleLeg+`','`+RoleReceiver+`') AND b.role NOT IN ('`+RoleLeg+`','`+RoleReceiver+`')`,
		id, candidates, NodeKindNames())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// CarryTags gives the target service the union of its own tags and the tags of the source services (see the rules
// above). The sources are left as they are. It writes, and audits (action service.tags_carried, actor system), only
// when the target's tags change, and says whether they did. Retired and unknown sources are fine: a retired row keeps
// its tags, which is what makes a carry after the retirement possible.
func CarryTags(ctx context.Context, tx pgx.Tx, now time.Time, target string, sources []string) (bool, error) {
	sources = slices.DeleteFunc(slices.Clone(sources), func(s string) bool { return s == target })
	if len(sources) == 0 {
		return false, nil
	}
	rows, err := tx.Query(ctx, `SELECT id::text, tags FROM service WHERE id = ANY($1::uuid[])
		ORDER BY (id = $2::uuid) DESC, created_at, id`, append(slices.Clone(sources), target), target)
	if err != nil {
		return false, err
	}
	var lists [][]string
	var have []string
	var from []string
	for rows.Next() {
		var id string
		var tags []string
		if err := rows.Scan(&id, &tags); err != nil {
			rows.Close()
			return false, err
		}
		if id == target {
			have = tags
		} else {
			from = append(from, id)
		}
		lists = append(lists, tags)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	merged := devicetag.Merge(lists...)
	if slices.Equal(merged, have) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE service SET tags = $2::text[] WHERE id = $1::uuid`, target, merged); err != nil {
		return false, err
	}
	b, _ := json.Marshal(map[string]any{"tags": nonNilTags(have)})
	a, _ := json.Marshal(map[string]any{"tags": merged, "carriedFrom": from})
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (at, actor, action, target, before, after) VALUES ($1,'system','service.tags_carried',$2,$3::jsonb,$4::jsonb)`,
		now, target, b, a)
	return true, err
}

func nonNilTags(t []string) []string {
	if t == nil {
		return []string{}
	}
	return t
}
