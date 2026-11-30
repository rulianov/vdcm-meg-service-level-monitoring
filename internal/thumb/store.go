package thumb

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/path"
)

// PGFacts reads the entities of a service and the edges between them from
// PostgreSQL: the same rows the path builder reads.
type PGFacts struct{ Pool *pgxpool.Pool }

// Facts implements FactsSource.
func (f PGFacts) Facts(ctx context.Context, serviceID string) (Facts, error) {
	var out Facts
	rows, err := f.Pool.Query(ctx, `SELECT e.id::text, e.vdcm_id::text, e.kind, e.native_id, e.name, e.sw_ref, e.protocol, e.attrs, m.role
		FROM service_member m JOIN entity e ON e.id = m.entity_id AND e.removed_at IS NULL
		WHERE m.service_id::text = $1`, serviceID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var m path.Member
		var kind string
		var attrs []byte
		if err := rows.Scan(&m.ID, &m.VDCMID, &kind, &m.NativeID, &m.Name, &m.SwRef, &m.Protocol, &attrs, &m.Role); err != nil {
			rows.Close()
			return out, err
		}
		m.Kind = vdcm.Kind(kind)
		_ = json.Unmarshal(attrs, &m.Attrs)
		out.Members = append(out.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	// Only the structural edges are needed: source to input service, output TS to output service.
	rows, err = f.Pool.Query(ctx, `SELECT d.from_entity::text, d.to_entity::text, d.kind, d.active
		FROM entity_edge d
		JOIN service_member a ON a.entity_id = d.from_entity AND a.service_id::text = $1
		JOIN service_member b ON b.entity_id = d.to_entity AND b.service_id = a.service_id
		WHERE d.kind = 'contains'`, serviceID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e path.DeviceEdge
		var kind string
		if err := rows.Scan(&e.From, &e.To, &kind, &e.Active); err != nil {
			return out, err
		}
		e.Kind = vdcm.EdgeKind(kind)
		out.Edges = append(out.Edges, e)
	}
	return out, rows.Err()
}
