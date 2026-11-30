package notify

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/servicegroup"
)

// PGLabels resolves IDs against the service, vDCM and HA group tables. A service is named as the merged service
// it belongs to (the services that read the same input service are one entry in the UI), with the number of
// services in it; a service that is in no group, or is retired, keeps its own name and a count of one.
type PGLabels struct{ Pool *pgxpool.Pool }

// Lookup implements Labeler. Every ID must be a UUID.
func (l PGLabels) Lookup(ctx context.Context, ids []string) (map[string]Ref, error) {
	out := map[string]Ref{}
	rows, err := l.Pool.Query(ctx, `
		SELECT id::text, 'vdcm', name FROM vdcm WHERE id = ANY($1::text[]::uuid[]) AND removed_at IS NULL
		UNION ALL SELECT id::text, 'ha_group', name FROM ha_group WHERE id = ANY($1::text[]::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ref Ref
		if err := rows.Scan(&id, &ref.Kind, &ref.Name); err != nil {
			return nil, err
		}
		out[id] = ref
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	groups, err := servicegroup.Load(ctx, l.Pool)
	if err != nil {
		groups = servicegroup.Empty() // the names still show, each service alone
	}
	svc, err := servicegroup.Labels(ctx, l.Pool, groups, ids)
	if err != nil {
		return nil, err
	}
	for id, lb := range svc {
		out[id] = Ref{Kind: "service", Name: lb.Name, MemberCount: lb.MemberCount}
	}
	return out, nil
}

// PGTimeline writes silence and maintenance events to the event table, which
// the service timeline reads. A failure is not worth failing the request for.
type PGTimeline struct{ Pool *pgxpool.Pool }

// Record implements Timeline.
func (t PGTimeline) Record(ctx context.Context, kind, actor, serviceID, vdcmID string, payload any) {
	b, _ := json.Marshal(payload)
	_, _ = t.Pool.Exec(ctx, `INSERT INTO event (at, kind, service_id, vdcm_id, actor, payload)
		VALUES (now(), $1, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, $4, $5::jsonb)`, kind, serviceID, vdcmID, actor, string(b))
}
