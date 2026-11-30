package pids

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarmtimeline"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/netendpoint"
)

// PGEntities reads the entities of the monitor from PostgreSQL.
type PGEntities struct{ Pool *pgxpool.Pool }

// Entity implements EntitySource.
func (p PGEntities) Entity(ctx context.Context, id string) (Entity, error) {
	var e Entity
	var onid, tsid string
	var net []byte
	err := p.Pool.QueryRow(ctx, `SELECT e.id::text, e.vdcm_id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
		e.kind, e.native_id, coalesce(nullif(e.name,''), e.sw_ref, ''), e.protocol,
		coalesce(e.attrs->>'ONID',''), coalesce(e.attrs->>'TSID',''), v.enabled, v.rest_state, e.attrs->'netEndpoint'
		FROM entity e JOIN vdcm v ON v.id = e.vdcm_id
		WHERE e.id = $1::uuid AND e.removed_at IS NULL AND v.removed_at IS NULL`, id).
		Scan(&e.ID, &e.VDCMID, &e.VDCMName, &e.Kind, &e.NativeID, &e.Label, &e.Protocol, &onid, &tsid, &e.DeviceEnabled, &e.RESTState, &net)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entity{}, ErrNoEntity
	}
	if err != nil {
		return Entity{}, err
	}
	e.Endpoint = netendpoint.FromJSON(e.Kind, e.Protocol, net)
	e.ONID, e.TSID = atoi(onid), atoi(tsid)
	return e, nil
}

func atoi(s string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &n
}

// Related implements EntitySource: the service entities a TS entity contains (the structural edge), and the member
// entities of the service the window was opened from.
func (p PGEntities) Related(ctx context.Context, entityID, serviceID string) (Related, error) {
	var out Related
	rows, err := p.Pool.Query(ctx, `SELECT c.id::text, c.native_id, coalesce(c.attrs->>'sid', c.attrs->>'serviceId', '')
		FROM entity_edge d JOIN entity c ON c.id = d.to_entity AND c.removed_at IS NULL
		WHERE d.from_entity = $1::uuid AND d.kind = 'contains' AND c.kind IN ('input_service', 'output_service')
		ORDER BY c.id`, entityID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var c Child
		var sid string
		if err := rows.Scan(&c.EntityID, &c.NativeID, &sid); err != nil {
			rows.Close()
			return out, err
		}
		c.SID = atoi(sid)
		out.Children = append(out.Children, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	if serviceID == "" || !httpx.IsUUID(serviceID) {
		return out, nil
	}
	mrows, err := p.Pool.Query(ctx, `SELECT entity_id::text FROM service_member WHERE service_id = $1::uuid`, serviceID)
	if err != nil {
		return out, err
	}
	defer mrows.Close()
	out.Members = map[string]bool{}
	for mrows.Next() {
		var id string
		if err := mrows.Scan(&id); err != nil {
			return out, err
		}
		out.Members[id] = true
	}
	return out, mrows.Err()
}

// maxAlarms bounds the alarms joined to one answer.
const maxAlarms = 100

// PGAlarms reads the open alarms from PostgreSQL.
type PGAlarms struct{ Pool *pgxpool.Pool }

// OpenAlarms implements AlarmSource: the open, flapping and clearing alarms bound to the entity, to the services
// it contains and to the TS it belongs to, worst first. Each carries the PIDs it names, read the way /alarms reads
// them (detail.measureDetail.PID, else the subject text).
func (p PGAlarms) OpenAlarms(ctx context.Context, entityID string) ([]Alarm, error) {
	rows, err := p.Pool.Query(ctx, `SELECT a.id::text, coalesce(a.entity_id::text, ''), a.name, a.severity, a.state, a.opened_at, a.subject,
		coalesce(a.detail#>'{measureDetail}', 'null'::jsonb)
		FROM alarm a
		WHERE a.state IN ('open', 'flapping', 'clearing')
		  AND a.entity_id IN (
		    SELECT $1::uuid
		    UNION SELECT to_entity FROM entity_edge WHERE from_entity = $1::uuid AND kind = 'contains'
		    UNION SELECT from_entity FROM entity_edge WHERE to_entity = $1::uuid AND kind = 'contains')
		ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END,
		  a.opened_at DESC
		LIMIT $2`, entityID, maxAlarms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alarm
	for rows.Next() {
		var a Alarm
		var subject string
		var measure json.RawMessage
		if err := rows.Scan(&a.ID, &a.EntityID, &a.Name, &a.Severity, &a.State, &a.Since, &subject, &measure); err != nil {
			return nil, err
		}
		if string(measure) == "null" {
			measure = nil
		}
		a.PIDs = alarmtimeline.ExtractPIDs(subject, measure)
		if a.PIDs == nil {
			a.PIDs = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// compile-time checks
var (
	_ EntitySource = PGEntities{}
	_ AlarmSource  = PGAlarms{}
	_ Reader       = (*vdcm.Client)(nil)
)
