package splice

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"vdcm-monitor/internal/redgroup"
)

// Queryer is the part of a pool or transaction the store uses.
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// uuids keeps the well-formed ids, so one bad id cannot fail a whole read.
func uuids(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if uuidRE.MatchString(s) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Load returns the stored splice state of the given output services, keyed by the output service entity id. An
// output service that is not a splice channel has no entry. Empty or malformed ids are ignored. It reads one table
// and never calls a device. Name is the splice name, else the output service name.
//
// The state may be old: check ObservedAt (Fresh, InInsertion, DuringSplice do).
func Load(ctx context.Context, q Queryer, serviceEntityIDs []string) (map[string]redgroup.SpliceState, error) {
	out := map[string]redgroup.SpliceState{}
	ids := uuids(serviceEntityIDs)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, selectStates+` WHERE c.entity_id = ANY($1::uuid[]) AND e.removed_at IS NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("splice: load: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scanState(rows)
		if err != nil {
			return nil, err
		}
		out[s.ServiceEntityID] = s
	}
	return out, rows.Err()
}

// LoadForServices returns the splice channels of the output services that are members of each service (service_member),
// keyed by service id, channels in name order. It is the one call a service detail or the redundancy engine needs
// when it has the service id and not its output service entities.
func LoadForServices(ctx context.Context, q Queryer, serviceIDs []string) (map[string][]redgroup.SpliceState, error) {
	out := map[string][]redgroup.SpliceState{}
	ids := uuids(serviceIDs)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT m.service_id::text, `+stateColumns+` FROM service_member m
		JOIN splice_channel c ON c.entity_id = m.entity_id JOIN entity e ON e.id = c.entity_id
		WHERE m.service_id = ANY($1::uuid[]) AND e.removed_at IS NULL
		ORDER BY m.service_id, 3, c.entity_id`, ids)
	if err != nil {
		return nil, fmt.Errorf("splice: load for services: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sid string
		s, err := scanStateWith(rows, &sid)
		if err != nil {
			return nil, err
		}
		out[sid] = append(out[sid], s)
	}
	return out, rows.Err()
}

const stateColumns = `c.entity_id::text, coalesce(nullif(c.splice_name,''), e.name, ''), c.mode, c.lss_mode, c.state,
	c.state_since, coalesce(c.last_error,0), coalesce(c.next_splice_s,0), c.paused, c.observed_at`

const selectStates = `SELECT ` + stateColumns + ` FROM splice_channel c JOIN entity e ON e.id = c.entity_id`

func scanState(rows pgx.Rows) (redgroup.SpliceState, error) { return scanStateWith(rows, nil) }

func scanStateWith(rows pgx.Rows, lead *string) (redgroup.SpliceState, error) {
	var s redgroup.SpliceState
	var since, observed *time.Time
	dest := []any{&s.ServiceEntityID, &s.Name, &s.Mode, &s.LSSMode, &s.State, &since, &s.LastError, &s.NextSpliceS, &s.Paused, &observed}
	if lead != nil {
		dest = append([]any{lead}, dest...)
	}
	if err := rows.Scan(dest...); err != nil {
		return s, fmt.Errorf("splice: scan: %w", err)
	}
	if since != nil {
		s.Since = since.UTC()
	}
	if observed != nil {
		s.ObservedAt = observed.UTC()
	}
	return s, nil
}

// OutputService is a live output service of a device as discovery stored it.
type OutputService struct {
	EntityID string // entity.id
	NativeID string // the device's own id (the {id} of the REST path)
	Name     string
}

// ListOutputServices returns the live output services of a device, by native id.
func ListOutputServices(ctx context.Context, q Queryer, vdcmID string) ([]OutputService, error) {
	rows, err := q.Query(ctx, `SELECT id::text, native_id, name FROM entity
		WHERE vdcm_id = $1::uuid AND kind = 'output_service' AND removed_at IS NULL ORDER BY native_id`, vdcmID)
	if err != nil {
		return nil, fmt.Errorf("splice: list output services: %w", err)
	}
	defer rows.Close()
	var out []OutputService
	for rows.Next() {
		var o OutputService
		if err := rows.Scan(&o.EntityID, &o.NativeID, &o.Name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Config is the splice configuration of one output service, as read from its Processing resource.
type Config struct {
	EntityID   string
	Mode       string // dpi.mode; "" when DPI is off
	LSSMode    string // lss.mode; "" when LSS is off
	Paused     bool
	SpliceName string
}

// Channel is a stored splice channel with what the poll needs.
type Channel struct {
	EntityID string
	NativeID string
	VDCMID   string
	Name     string // the output service name
	Mode     string
	State    string
}

// ApplyDiscovery makes the stored channels of a device match what discovery read: every config in enabled is inserted
// or updated (its state, error and observed time are kept), every entity in disabled has its row deleted, and the rows
// of removed output services are deleted. A service that could not be read is in neither list and is left alone. It
// returns how many rows were inserted, updated and deleted. A channel whose DPI mode is no longer on loses its polled
// state.
func ApplyDiscovery(ctx context.Context, q Queryer, vdcmID string, enabled []Config, disabled []string, now time.Time) (inserted, updated, deleted int, err error) {
	for _, c := range enabled {
		var ins bool
		err = q.QueryRow(ctx, `INSERT INTO splice_channel AS s (entity_id, vdcm_id, mode, lss_mode, paused, splice_name, configured_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)
			ON CONFLICT (entity_id) DO UPDATE SET
			  vdcm_id = EXCLUDED.vdcm_id, mode = EXCLUDED.mode, lss_mode = EXCLUDED.lss_mode, paused = EXCLUDED.paused,
			  splice_name = EXCLUDED.splice_name, configured_at = EXCLUDED.configured_at,
			  state = CASE WHEN EXCLUDED.mode = '' THEN '' ELSE s.state END,
			  state_since = CASE WHEN EXCLUDED.mode = '' AND s.state <> '' THEN EXCLUDED.configured_at ELSE s.state_since END,
			  last_error = CASE WHEN EXCLUDED.mode = '' THEN NULL ELSE s.last_error END,
			  next_splice_s = CASE WHEN EXCLUDED.mode = '' THEN NULL ELSE s.next_splice_s END,
			  ad_servers = CASE WHEN EXCLUDED.mode = '' THEN '{}' ELSE s.ad_servers END
			RETURNING (xmax = 0)`, c.EntityID, vdcmID, c.Mode, c.LSSMode, c.Paused, c.SpliceName, now).Scan(&ins)
		if err != nil {
			return inserted, updated, deleted, fmt.Errorf("splice: apply discovery: %w", err)
		}
		if ins {
			inserted++
		} else {
			updated++
		}
	}
	if ids := uuids(disabled); len(ids) > 0 {
		tag, e := q.Exec(ctx, `DELETE FROM splice_channel WHERE vdcm_id = $1::uuid AND entity_id = ANY($2::uuid[])`, vdcmID, ids)
		if e != nil {
			return inserted, updated, deleted, fmt.Errorf("splice: apply discovery: %w", e)
		}
		deleted += int(tag.RowsAffected())
	}
	tag, e := q.Exec(ctx, `DELETE FROM splice_channel s USING entity e
		WHERE s.entity_id = e.id AND s.vdcm_id = $1::uuid AND e.removed_at IS NOT NULL`, vdcmID)
	if e != nil {
		return inserted, updated, deleted, fmt.Errorf("splice: apply discovery: %w", e)
	}
	deleted += int(tag.RowsAffected())
	return inserted, updated, deleted, nil
}

// ListPollable returns the channels of a device whose DPI mode is on, by entity id (a stable order, so that the poll
// can take them in turn).
func ListPollable(ctx context.Context, q Queryer, vdcmID string) ([]Channel, error) {
	rows, err := q.Query(ctx, `SELECT c.entity_id::text, e.native_id, c.vdcm_id::text, e.name, c.mode, c.state
		FROM splice_channel c JOIN entity e ON e.id = c.entity_id
		WHERE c.vdcm_id = $1::uuid AND c.mode <> '' AND e.removed_at IS NULL ORDER BY c.entity_id`, vdcmID)
	if err != nil {
		return nil, fmt.Errorf("splice: list channels: %w", err)
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		if err := rows.Scan(&c.EntityID, &c.NativeID, &c.VDCMID, &c.Name, &c.Mode, &c.State); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Observation is one DpiStatus read.
type Observation struct {
	State       string // StatePrimary, StateInsertion, StateAlternate, or "" (unknown or not offered)
	LastError   int
	NextSpliceS int64
	AdServers   []string
}

// RecordResult is the outcome of Record.
type RecordResult struct {
	Found   bool   // the channel row exists (a channel deleted meanwhile is not an error)
	Prev    string // the state before
	Changed bool   // the state differs from the previous one
	// Event is true when the change was written as an `event` row: a change between known states, or the first sight
	// of a channel in insertion or alternate. The first sight in primary and any change to or from unknown are stored
	// but are not events.
	Event bool
}

// Record stores an observation of one channel and, when the state changed, writes an `event` row of kind
// `splice_state` (payload {service, name, from, to, error}), all in one statement.
func Record(ctx context.Context, q Queryer, entityID string, o Observation, now time.Time) (RecordResult, error) {
	ad := o.AdServers
	if ad == nil {
		ad = []string{}
	}
	var lastErr *int
	var next *int64
	if o.State != StateUnknown {
		lastErr, next = &o.LastError, &o.NextSpliceS
	}
	var prev *string
	var evCount int
	err := q.QueryRow(ctx, `
WITH old AS (
  SELECT entity_id, state AS prev_state FROM splice_channel WHERE entity_id = $1::uuid FOR UPDATE
), upd AS (
  UPDATE splice_channel c SET
    state = $2::text,
    state_since = CASE WHEN o.prev_state IS DISTINCT FROM $2::text OR c.state_since IS NULL THEN $6::timestamptz ELSE c.state_since END,
    last_error = $3::int, next_splice_s = $4::bigint, ad_servers = $5::text[], observed_at = $6::timestamptz
  FROM old o WHERE c.entity_id = o.entity_id
  RETURNING c.entity_id, c.vdcm_id, c.splice_name, o.prev_state, c.state AS new_state, c.last_error
), ev AS (
  INSERT INTO event (at, kind, vdcm_id, entity_id, actor, payload)
  SELECT $6::timestamptz, 'splice_state', u.vdcm_id, u.entity_id, 'splice',
         jsonb_build_object('service', coalesce(e.name, ''), 'name', coalesce(nullif(u.splice_name, ''), e.name, ''),
                            'from', u.prev_state, 'to', u.new_state, 'error', coalesce(u.last_error, 0))
  FROM upd u JOIN entity e ON e.id = u.entity_id
  WHERE u.new_state <> '' AND u.prev_state <> u.new_state AND NOT (u.prev_state = '' AND u.new_state = 'primary')
  RETURNING 1
)
SELECT (SELECT prev_state FROM upd), (SELECT count(*) FROM ev)`,
		entityID, o.State, lastErr, next, ad, now).Scan(&prev, &evCount)
	if err != nil {
		return RecordResult{}, fmt.Errorf("splice: record: %w", err)
	}
	if prev == nil {
		return RecordResult{}, nil
	}
	return RecordResult{Found: true, Prev: *prev, Changed: *prev != o.State, Event: evCount > 0}, nil
}
