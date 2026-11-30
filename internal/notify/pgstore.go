package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
)

// PGStore implements Store on PostgreSQL.
type PGStore struct {
	Pool    *pgxpool.Pool
	Windows *maintenance.Store
}

// NewPGStore builds the store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{Pool: pool, Windows: &maintenance.Store{Pool: pool}}
}

const cursorName = "notifier.alarm_event"

func (s *PGStore) Cursor(ctx context.Context) (int64, error) {
	if _, err := s.Pool.Exec(ctx, `INSERT INTO outbox_consumer (name, last_seq)
		SELECT $1::text, coalesce(max(id), 0) FROM alarm_event ON CONFLICT (name) DO NOTHING`, cursorName); err != nil {
		return 0, err
	}
	var c int64
	err := s.Pool.QueryRow(ctx, `SELECT last_seq FROM outbox_consumer WHERE name=$1`, cursorName).Scan(&c)
	return c, err
}

// alarmColumns are the columns that fill an AlarmFacts, over alarm a, vdcm v
// and entity ent (see alarmJoins).
const alarmColumns = `a.id::text, a.name, a.severity, a.category, a.state, a.vdcm_id::text, v.name,
	coalesce(v.ha_group_id::text,''), coalesce(a.entity_id::text,''), coalesce(ent.name,''), a.subject, a.opened_at, a.cleared_at,
	coalesce(ent.kind,''), coalesce(ent.protocol,''), ent.attrs->'netEndpoint'`

const alarmJoins = `JOIN vdcm v ON v.id = a.vdcm_id LEFT JOIN entity ent ON ent.id = a.entity_id`

// scanFacts scans a row that has the alarm columns after len(prefix) other columns.
func scanFacts(row pgx.Rows, prefix ...any) (AlarmFacts, error) {
	var f AlarmFacts
	var kind, protocol string
	var net []byte
	dest := append(prefix, &f.ID, &f.Name, &f.Severity, &f.Category, &f.State, &f.VDCMID, &f.VDCMName,
		&f.HAGroupID, &f.EntityID, &f.EntityName, &f.Subject, &f.OpenedAt, &f.ClearedAt, &kind, &protocol, &net)
	err := row.Scan(dest...)
	if ep := netendpoint.FromJSON(kind, protocol, net); ep != nil {
		f.EntityNet = ep.Text
	}
	f.Services = []ServiceRef{}
	return f, err
}

// derivedServicesSQL lists, for the alarm ids in $1 (text[], as the facts carry them), the services the incident
// engine derived for each alarm (service.DerivedImpactSQL), by their uuid columns so that the rows are found through
// the primary key of alarm_impact and not by a scan (audit P-1). The ids come from the database (alarm.id::text).
const derivedServicesSQL = `SELECT d.alarm_id, sv.id::text, sv.name, sv.tags
		FROM (` + service.DerivedImpactSQL + `) d JOIN service sv ON sv.id = d.service_uuid
		WHERE d.alarm_uuid = ANY($1::text[]::uuid[]) AND sv.retired_at IS NULL ORDER BY sv.name`

// loadServices fills in the services each alarm affects: the members of the entity it is bound to and, while a
// backup service is on air, the services the incident engine derived for the alarm (service.DerivedImpactSQL, which
// also covers a device-level alarm of a device that only carries the backup chain, where the alarm has no entity), so
// a rule of the main service and a rule of the backup service both see an alarm of the backup chain. A service that
// is both appears once.
func (s *PGStore) loadServices(ctx context.Context, facts []*AlarmFacts) error {
	var entities, alarms []string
	seenEntity, seenAlarm := map[string]bool{}, map[string]bool{}
	for _, f := range facts {
		if f.EntityID != "" && !seenEntity[f.EntityID] {
			seenEntity[f.EntityID] = true
			entities = append(entities, f.EntityID)
		}
		if !seenAlarm[f.ID] {
			seenAlarm[f.ID] = true
			alarms = append(alarms, f.ID)
		}
	}
	if len(alarms) == 0 {
		return nil
	}
	by := map[string][]ServiceRef{}
	if len(entities) > 0 {
		rows, err := s.Pool.Query(ctx, `SELECT m.entity_id::text, sv.id::text, sv.name, sv.tags
			FROM service_member m JOIN service sv ON sv.id = m.service_id
			WHERE m.entity_id = ANY($1::text[]::uuid[]) AND sv.retired_at IS NULL ORDER BY sv.name`, entities)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var entity string
			var ref ServiceRef
			if err := rows.Scan(&entity, &ref.ID, &ref.Name, &ref.Tags); err != nil {
				return err
			}
			by[entity] = append(by[entity], ref)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	derived, err := s.Pool.Query(ctx, derivedServicesSQL, alarms)
	if err != nil {
		return err
	}
	defer derived.Close()
	byAlarm := map[string][]ServiceRef{}
	for derived.Next() {
		var alarm string
		var ref ServiceRef
		if err := derived.Scan(&alarm, &ref.ID, &ref.Name, &ref.Tags); err != nil {
			return err
		}
		byAlarm[alarm] = append(byAlarm[alarm], ref)
	}
	if err := derived.Err(); err != nil {
		return err
	}
	for _, f := range facts {
		refs := by[f.EntityID]
		if extra := byAlarm[f.ID]; len(extra) > 0 {
			refs = append(append([]ServiceRef(nil), refs...), extra...)
			sort.SliceStable(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
		}
		if len(refs) > 0 {
			f.Services = refs
		}
	}
	return nil
}

func (s *PGStore) EventsAfter(ctx context.Context, low int64, since time.Time, limit int) ([]AlarmEvent, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id, e.at, e.kind, e.payload, `+alarmColumns+`
		FROM alarm_event e JOIN alarm a ON a.id = e.alarm_id `+alarmJoins+`
		WHERE e.id > $1 AND e.at >= $2 ORDER BY e.id LIMIT $3`, low, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlarmEvent
	for rows.Next() {
		var ev AlarmEvent
		var payload []byte
		if ev.Alarm, err = scanFacts(rows, &ev.ID, &ev.At, &ev.Kind, &payload); err != nil {
			return nil, err
		}
		ev.Payload = payload
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	facts := make([]*AlarmFacts, len(out))
	for i := range out {
		facts[i] = &out[i].Alarm
	}
	return out, s.loadServices(ctx, facts)
}

func (s *PGStore) Rules(ctx context.Context) ([]Rule, error) {
	rs, err := (&ConfigStore{Pool: s.Pool}).Rules(ctx)
	if err != nil {
		return nil, err
	}
	out := rs[:0]
	for _, r := range rs {
		if r.Enabled {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *PGStore) EnabledChannels(ctx context.Context) (map[string]bool, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM notification_channel WHERE enabled`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// suppressorHistory is how long an ended window or silence still counts: an
// event that happened inside it may be decided on afterwards.
const suppressorHistory = 24 * time.Hour

func (s *PGStore) Suppressors(ctx context.Context, t time.Time) (Suppressors, error) {
	var out Suppressors
	ws, err := s.Windows.List(ctx)
	if err != nil {
		return out, err
	}
	for _, w := range ws {
		if w.Recurrence != nil || w.End.After(t.Add(-suppressorHistory)) {
			out.Windows = append(out.Windows, w)
		}
	}
	sl, err := (&ConfigStore{Pool: s.Pool}).Silences(ctx, t.Add(-suppressorHistory))
	if err != nil {
		return out, err
	}
	out.Silences = sl
	// A service named by a window or a silence covers its whole merged service: read the groups, but only when one names a service.
	if namesService(out) {
		if out.Groups, err = servicegroup.Load(ctx, s.Pool); err != nil {
			return out, fmt.Errorf("merged services: %w", err)
		}
	}
	return out, nil
}

func namesService(s Suppressors) bool {
	for _, w := range s.Windows {
		if len(w.Scope.ServiceIDs) > 0 {
			return true
		}
	}
	for _, sl := range s.Silences {
		if sl.Matcher.ServiceID != "" {
			return true
		}
	}
	return false
}

// announcedSQL reads the notification_alarm_state rows of the (rule id, alarm id) pairs in $1 and $2 (text[], one
// element per pair; both come from the database as uuid::text, so each is the canonical form that the uuid cast
// reads back unchanged). The pairs are cast and compared as uuid, so that the rows are found through the primary
// key (rule_id, alarm_id); comparing the stored ids as text read the whole table on each cleared event (audit P-1).
const announcedSQL = `SELECT s.rule_id::text, s.alarm_id::text
		FROM notification_alarm_state s
		JOIN unnest($1::text[]::uuid[], $2::text[]::uuid[]) AS p(rule_id, alarm_id) ON s.rule_id = p.rule_id AND s.alarm_id = p.alarm_id
		WHERE s.announced`

func (s *PGStore) Announced(ctx context.Context, pairs []RuleAlarm) (map[RuleAlarm]bool, error) {
	rules, alarms := make([]string, len(pairs)), make([]string, len(pairs))
	for i, p := range pairs {
		rules[i], alarms[i] = p.RuleID, p.AlarmID
	}
	rows, err := s.Pool.Query(ctx, announcedSQL, rules, alarms)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[RuleAlarm]bool{}
	for rows.Next() {
		var p RuleAlarm
		if err := rows.Scan(&p.RuleID, &p.AlarmID); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

const insertItemSQL = `INSERT INTO notification_item (dedupe_key, rule_id, channel_id, alarm_id, event, event_at, ready_at, status, delivery_id, facts)
	VALUES ($1,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,$8,NULLIF($9,'')::uuid,$10::jsonb) ON CONFLICT (dedupe_key) DO NOTHING`

const insertDeliverySQL = `INSERT INTO notification_delivery (id, created_at, channel_id, rule_id, event, status, attempts, next_attempt_at, last_error, payload, note, alarm_count)
	VALUES ($1::uuid,$2,$3::uuid,NULLIF($4,'')::uuid,$5,$6,0,$7,NULLIF($8,''),$9::jsonb,NULLIF($10,''),$11)`

func deliveryArgs(d Delivery) []any {
	payload, _ := json.Marshal(d.Payload)
	return []any{d.ID, d.CreatedAt, d.ChannelID, d.RuleID, string(d.Event), d.Status, d.NextAttemptAt, d.LastError, string(payload), d.Note, d.AlarmCount}
}

func (s *PGStore) Commit(ctx context.Context, p Plan) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Items first. A suppressed item is stored as already grouped, together with
	// its log entry; whether it was new decides whether the log entry is written.
	b := &pgx.Batch{}
	for _, it := range p.Items {
		facts, _ := json.Marshal(it.Facts)
		b.Queue(insertItemSQL, it.DedupeKey, it.RuleID, it.ChannelID, it.AlarmID, string(it.Event), it.EventAt, it.ReadyAt, "pending", "", string(facts))
	}
	for _, sp := range p.Suppressed {
		facts, _ := json.Marshal(sp.Item.Facts)
		it := sp.Item
		b.Queue(insertItemSQL, it.DedupeKey, it.RuleID, it.ChannelID, it.AlarmID, string(it.Event), it.EventAt, it.ReadyAt, "grouped", sp.Delivery.ID, string(facts))
	}
	if b.Len() > 0 {
		br := tx.SendBatch(ctx, b)
		for i := 0; i < len(p.Items); i++ {
			if _, err := br.Exec(); err != nil {
				br.Close()
				return fmt.Errorf("store item: %w", err)
			}
		}
		fresh := make([]bool, len(p.Suppressed))
		for i := range p.Suppressed {
			tag, err := br.Exec()
			if err != nil {
				br.Close()
				return fmt.Errorf("store suppressed item: %w", err)
			}
			fresh[i] = tag.RowsAffected() == 1
		}
		if err := br.Close(); err != nil {
			return err
		}
		for i, sp := range p.Suppressed {
			if fresh[i] {
				if _, err := tx.Exec(ctx, insertDeliverySQL, deliveryArgs(sp.Delivery)...); err != nil {
					return fmt.Errorf("log suppressed notification: %w", err)
				}
			}
		}
	}
	for _, u := range p.States {
		if _, err := tx.Exec(ctx, `INSERT INTO notification_alarm_state (rule_id, alarm_id, announced, repeats, next_repeat_at, updated_at)
			VALUES ($1::uuid,$2::uuid,$3,$4,$5,now())
			ON CONFLICT (rule_id, alarm_id) DO UPDATE SET announced = notification_alarm_state.announced OR EXCLUDED.announced,
			  repeats = EXCLUDED.repeats, next_repeat_at = EXCLUDED.next_repeat_at, updated_at = now()`,
			u.RuleID, u.AlarmID, u.Announced, u.Repeats, u.NextRepeatAt); err != nil {
			return fmt.Errorf("store alarm state: %w", err)
		}
	}
	if p.Cursor > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO outbox_consumer (name, last_seq) VALUES ($1,$2)
			ON CONFLICT (name) DO UPDATE SET last_seq = GREATEST(outbox_consumer.last_seq, EXCLUDED.last_seq), updated_at = now()`,
			cursorName, p.Cursor); err != nil {
			return fmt.Errorf("store cursor: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// flushLock serialises the flushers of several notifier replicas, so that one
// group is not split between two of them.
const flushLock = 7_100_010

func (s *PGStore) FlushPending(ctx context.Context, now time.Time, limit int, group func([]StoredItem) ([]FlushGroup, error)) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var got bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, int64(flushLock)).Scan(&got); err != nil {
		return err
	}
	if !got {
		return nil
	}
	// Every pending item of a (rule, channel, event) that has at least one item
	// whose window ended: the window starts with the first item.
	rows, err := tx.Query(ctx, `
		WITH ready AS (SELECT DISTINCT rule_id, channel_id, event FROM notification_item WHERE status = 'pending' AND ready_at <= $1)
		SELECT i.id, i.dedupe_key, i.rule_id::text, i.channel_id::text, i.alarm_id::text, i.event, i.event_at, i.ready_at, i.facts
		FROM notification_item i JOIN ready r ON r.rule_id = i.rule_id AND r.channel_id = i.channel_id AND r.event = i.event
		WHERE i.status = 'pending' ORDER BY i.id LIMIT $2`, now, limit)
	if err != nil {
		return err
	}
	var items []StoredItem
	for rows.Next() {
		var it StoredItem
		var ev string
		var facts []byte
		if err := rows.Scan(&it.ID, &it.DedupeKey, &it.RuleID, &it.ChannelID, &it.AlarmID, &ev, &it.EventAt, &it.ReadyAt, &facts); err != nil {
			rows.Close()
			return err
		}
		it.Event = Event(ev)
		if err := json.Unmarshal(facts, &it.Facts); err != nil {
			rows.Close()
			return fmt.Errorf("item %d: %w", it.ID, err)
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	groups, err := group(items)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if _, err := tx.Exec(ctx, insertDeliverySQL, deliveryArgs(g.Delivery)...); err != nil {
			return fmt.Errorf("queue delivery: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE notification_item SET status='grouped', delivery_id=$1::uuid WHERE id = ANY($2)`, g.Delivery.ID, g.ItemIDs); err != nil {
			return fmt.Errorf("mark items grouped: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// ackedSQL: the alarm is acknowledged and the acknowledgement has not gone
// stale (the incident escalated since, which sets incident.ack_stale).
const ackedSQL = `(a.ack_at IS NOT NULL AND NOT coalesce((SELECT i.ack_stale FROM incident i WHERE i.id = a.incident_id), false))`

func (s *PGStore) RepeatCandidates(ctx context.Context, now time.Time, limit int) ([]RepeatCandidate, error) {
	rows, err := s.Pool.Query(ctx, `SELECT st.rule_id::text, st.alarm_id::text, st.repeats, `+ackedSQL+`, `+alarmColumns+`
		FROM notification_alarm_state st JOIN alarm a ON a.id = st.alarm_id `+alarmJoins+`
		WHERE st.next_repeat_at IS NOT NULL AND st.next_repeat_at <= $1 ORDER BY st.next_repeat_at LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RepeatCandidate
	for rows.Next() {
		var c RepeatCandidate
		if c.Alarm, err = scanFacts(rows, &c.RuleID, &c.AlarmID, &c.Repeats, &c.Acked); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	facts := make([]*AlarmFacts, len(out))
	for i := range out {
		facts[i] = &out[i].Alarm
	}
	return out, s.loadServices(ctx, facts)
}

func (s *PGStore) Claim(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]Delivery, error) {
	rows, err := s.Pool.Query(ctx, `
		WITH due AS (
		  SELECT id, created_at FROM notification_delivery
		  WHERE status IN ('queued','failed','sending') AND next_attempt_at <= $1
		  ORDER BY next_attempt_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		UPDATE notification_delivery d SET status = 'sending', next_attempt_at = $3
		FROM due WHERE d.id = due.id AND d.created_at = due.created_at
		RETURNING d.id::text, d.created_at, d.channel_id::text, coalesce(d.rule_id::text,''), d.event, d.attempts, coalesce(d.last_error,''), d.payload, d.alarm_count`,
		now, limit, now.Add(lease))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		var ev string
		var payload []byte
		if err := rows.Scan(&d.ID, &d.CreatedAt, &d.ChannelID, &d.RuleID, &ev, &d.Attempts, &d.LastError, &payload, &d.AlarmCount); err != nil {
			return nil, err
		}
		d.Event, d.Status = Event(ev), StatusSending
		if err := json.Unmarshal(payload, &d.Payload); err != nil {
			d.Payload = DeliveryPayload{Event: d.Event}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *PGStore) Finish(ctx context.Context, f Finish) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	attempted := !f.Attempt.At.IsZero()
	var next *time.Time
	if !f.NextAttemptAt.IsZero() {
		next = &f.NextAttemptAt
	}
	var sentAt *time.Time
	if f.Status == StatusSent {
		sentAt = &f.Attempt.At
	}
	n := 0
	if attempted {
		n = 1
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_delivery SET status=$1, attempts=attempts+$2,
		next_attempt_at = coalesce($3::timestamptz, next_attempt_at), last_error = NULLIF($4,''), sent_at = coalesce($5::timestamptz, sent_at)
		WHERE id=$6::uuid AND created_at=$7`,
		f.Status, n, next, f.LastError, sentAt, f.Delivery.ID, f.Delivery.CreatedAt); err != nil {
		return err
	}
	if attempted {
		a := f.Attempt
		if _, err := tx.Exec(ctx, `INSERT INTO notification_attempt (delivery_id, at, ok, error, http_status, duration_ms)
			VALUES ($1::uuid,$2,$3,NULLIF($4,''),NULLIF($5,0),$6)`, f.Delivery.ID, a.At, a.OK, a.Error, a.HTTPStatus, a.DurationMS); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PGStore) Channel(ctx context.Context, id string) (ChannelRecord, error) {
	return (&ConfigStore{Pool: s.Pool}).Channel(ctx, id)
}

func (s *PGStore) Purge(ctx context.Context, now time.Time) error {
	var errs []error
	for _, q := range []struct {
		sql string
		arg any
	}{
		{`DELETE FROM notification_item WHERE status = 'grouped' AND created_at < $1`, now.AddDate(0, 0, -7)},
		{`DELETE FROM notification_attempt WHERE at < $1`, now.AddDate(0, 0, -90)},
		{`DELETE FROM notification_alarm_state st WHERE st.updated_at < $1
		   AND (st.next_repeat_at IS NULL OR NOT EXISTS (SELECT 1 FROM alarm a WHERE a.id = st.alarm_id))`, now.AddDate(0, 0, -30)},
	} {
		if _, err := s.Pool.Exec(ctx, q.sql, q.arg); err != nil {
			errs = append(errs, err)
		}
	}
	// The delivery log is partitioned by month; make sure the next ones exist.
	if _, err := s.Pool.Exec(ctx, `SELECT ensure_month_partitions('notification_delivery', 1, 3)`); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
