package metrics

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/servicegroup"
)

// ErrNotFound is returned when a subject does not exist (or was retired).
var ErrNotFound = errors.New("subject not found")

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsID reports whether s has the shape of an inventory id. Ids are checked
// before they reach the database or an expression.
func IsID(s string) bool { return uuidRE.MatchString(s) }

// Entity is an inventory block with what the metrics need to find its series.
type Entity struct {
	ID       string `json:"entityId"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is the real network endpoint of an SRT, RIST or Zixi input or output (internal/netendpoint).
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`

	// Join values from the entity's attributes.
	MetricTS  string `json:"-"` // label TS
	ServiceID string `json:"-"` // label service_id (service number inside the TS)
	Usertag   string `json:"-"` // label usertag (processing services)
	Group     string `json:"-"` // label group_id (packagers: the packager name)
}

// VDCM is the reference to a vDCM.
type VDCM struct {
	ID   string `json:"vdcmId"`
	Name string `json:"vdcmName"`
}

// Annotation marks an incident on the time axis of a chart.
type Annotation struct {
	From       time.Time  `json:"from"`
	To         *time.Time `json:"to"` // nil while the incident is open
	IncidentID string     `json:"incidentId"`
	Severity   string     `json:"severity"`
	Title      string     `json:"title"`
	State      string     `json:"state"`
}

// Inventory is what the query service needs from the database.
type Inventory interface {
	// Entity returns a live entity.
	Entity(ctx context.Context, id string) (Entity, error)
	// ServiceEntities returns the live member entities of a service, in
	// display order, and the service's name.
	ServiceEntities(ctx context.Context, serviceID string) (entities []Entity, name string, err error)
	// VDCM returns a vDCM that has not been removed.
	VDCM(ctx context.Context, id string) (VDCM, error)
	// Incidents returns the incidents touching the subject that overlap
	// [from, to], oldest first, at most limit.
	Incidents(ctx context.Context, subject Subject, from, to time.Time, limit int) ([]Annotation, error)
}

// PGInventory is the PostgreSQL implementation of Inventory.
type PGInventory struct {
	Pool *pgxpool.Pool
	// Groups, if set, makes a service the merged service (internal/servicegroup) it belongs to: its blocks are those
	// of every member, each once, and the incidents are those of any member.
	Groups servicegroup.Grouper
}

// members returns the live services of the merged service the id belongs to (just the id without Groups).
func (p PGInventory) members(ctx context.Context, id string) []string {
	if p.Groups == nil || !IsID(id) {
		return []string{id}
	}
	return p.Groups.Members(ctx, id)
}

const entityColumns = `e.id::text, e.vdcm_id::text, coalesce(nullif(v.name,''), nullif(v.device_name,''), v.mgmt_host),
  e.kind, coalesce(nullif(e.name,''), e.sw_ref), e.protocol,
  coalesce(e.attrs->>'metricTS',''), coalesce(e.attrs->>'serviceId', e.attrs->>'sid',''),
  coalesce(e.attrs->>'usertag',''), CASE WHEN e.kind='packager' THEN e.name ELSE '' END, e.attrs->'netEndpoint'`

func scanEntity(row pgx.Row) (Entity, error) {
	var e Entity
	var net []byte
	err := row.Scan(&e.ID, &e.VDCMID, &e.VDCMName, &e.Kind, &e.Label, &e.Protocol, &e.MetricTS, &e.ServiceID, &e.Usertag, &e.Group, &net)
	e.Endpoint = netendpoint.FromJSON(e.Kind, e.Protocol, net)
	return e, err
}

// Entity implements Inventory.
func (p PGInventory) Entity(ctx context.Context, id string) (Entity, error) {
	e, err := scanEntity(p.Pool.QueryRow(ctx, `SELECT `+entityColumns+`
		FROM entity e JOIN vdcm v ON v.id=e.vdcm_id WHERE e.id::text=$1 AND e.removed_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// kindRank orders blocks along the signal path for display: input side first.
const kindRankSQL = `CASE e.kind WHEN 'source' THEN 0 WHEN 'input_service' THEN 1 WHEN 'processing_service' THEN 2
  WHEN 'profile' THEN 3 WHEN 'output_service' THEN 4 WHEN 'output_ts' THEN 5 WHEN 'output_ltts' THEN 6 ELSE 7 END`

// ServiceEntities implements Inventory. For a merged service the blocks of all members are listed, each block once.
func (p PGInventory) ServiceEntities(ctx context.Context, serviceID string) ([]Entity, string, error) {
	ids := p.members(ctx, serviceID)
	nrows, err := p.Pool.Query(ctx, `SELECT s.id::text, s.name, `+servicegroup.HoldsGroupsSQL("s")+` FROM service s WHERE s.id::text = ANY($1) AND s.retired_at IS NULL`, ids)
	if err != nil {
		return nil, "", err
	}
	var named []servicegroup.Named
	for nrows.Next() {
		var n servicegroup.Named
		if err := nrows.Scan(&n.ID, &n.Name, &n.Main); err != nil {
			nrows.Close()
			return nil, "", err
		}
		named = append(named, n)
	}
	nrows.Close()
	if err := nrows.Err(); err != nil {
		return nil, "", err
	}
	if len(named) == 0 {
		return nil, "", ErrNotFound
	}
	name, _ := servicegroup.PickName(named)
	rows, err := p.Pool.Query(ctx, `SELECT `+entityColumns+`
		FROM service_member m JOIN entity e ON e.id=m.entity_id AND e.removed_at IS NULL JOIN vdcm v ON v.id=e.vdcm_id
		WHERE m.service_id::text = ANY($1) ORDER BY `+kindRankSQL+`, v.name, coalesce(nullif(e.name,''), e.sw_ref), e.id`, ids)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []Entity
	seen := map[string]bool{}
	for rows.Next() {
		e, err := scanEntity(rows)
		if err != nil {
			return nil, "", err
		}
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	return out, name, rows.Err()
}

// VDCM implements Inventory.
func (p PGInventory) VDCM(ctx context.Context, id string) (VDCM, error) {
	v := VDCM{ID: id}
	err := p.Pool.QueryRow(ctx, `SELECT coalesce(nullif(name,''), nullif(device_name,''), mgmt_host) FROM vdcm WHERE id::text=$1 AND removed_at IS NULL`, id).Scan(&v.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// Incidents implements Inventory.
func (p PGInventory) Incidents(ctx context.Context, s Subject, from, to time.Time, limit int) ([]Annotation, error) {
	const cols = `i.id::text, i.severity, i.title, i.state, i.opened_at, i.resolved_at`
	const overlap = ` AND i.opened_at < $2 AND coalesce(i.resolved_at, 'infinity'::timestamptz) > $1 ORDER BY i.opened_at LIMIT $4`
	var sql string
	var arg any
	switch {
	case s.ServiceID != "":
		sql = `SELECT DISTINCT ` + cols + ` FROM incident i JOIN incident_service s ON s.incident_id=i.id WHERE s.service_id::text = ANY($3)` + overlap
		arg = p.members(ctx, s.ServiceID)
	case s.EntityID != "":
		sql = `SELECT ` + cols + ` FROM incident i WHERE (i.root_entity_id::text=$3 OR EXISTS (
			SELECT 1 FROM incident_service s JOIN service_member m ON m.service_id=s.service_id
			WHERE s.incident_id=i.id AND m.entity_id::text=$3))` + overlap
		arg = s.EntityID
	default:
		sql = `SELECT ` + cols + ` FROM incident i JOIN entity e ON e.id=i.root_entity_id WHERE e.vdcm_id::text=$3` + overlap
		arg = s.VDCMID
	}
	rows, err := p.Pool.Query(ctx, sql, from, to, arg, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Annotation
	for rows.Next() {
		var a Annotation
		if err := rows.Scan(&a.IncidentID, &a.Severity, &a.Title, &a.State, &a.From, &a.To); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
