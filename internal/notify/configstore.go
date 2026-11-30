package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Config is the part of the database the HTTP API edits. ConfigStore
// implements it on PostgreSQL; the handler tests use an in-memory one.
type Config interface {
	Channels(ctx context.Context) ([]ChannelRecord, error)
	Channel(ctx context.Context, id string) (ChannelRecord, error)
	CreateChannel(ctx context.Context, c ChannelRecord) (ChannelRecord, error)
	UpdateChannel(ctx context.Context, c ChannelRecord) (ChannelRecord, error)
	DeleteChannel(ctx context.Context, id string) error

	Rules(ctx context.Context) ([]Rule, error)
	Rule(ctx context.Context, id string) (Rule, error)
	CreateRule(ctx context.Context, r Rule) (Rule, error)
	UpdateRule(ctx context.Context, r Rule) (Rule, error)
	DeleteRule(ctx context.Context, id string) error
	// ReorderRules sets the positions to the order of ids, which must be every rule.
	ReorderRules(ctx context.Context, ids []string) error

	// Silences returns the silences that end after since, newest first.
	Silences(ctx context.Context, since time.Time) ([]Silence, error)
	Silence(ctx context.Context, id string) (Silence, error)
	CreateSilence(ctx context.Context, s Silence) (Silence, error)
	// UpdateSilence replaces the matcher, period and reason of a silence.
	UpdateSilence(ctx context.Context, s Silence) (Silence, error)
	// EndSilence ends an active silence now; one that is over is deleted.
	EndSilence(ctx context.Context, id string, now time.Time) (ended bool, err error)

	Deliveries(ctx context.Context, f DeliveryFilter) (DeliveryPage, error)
	DeliveryDetail(ctx context.Context, id string) (Delivery, []Attempt, error)
	// RecordTest stores the outcome of a test send in the delivery log.
	RecordTest(ctx context.Context, d Delivery, a Attempt) error
}

// ErrNameTaken is returned when a channel name is already in use.
var ErrNameTaken = errors.New("name already in use")

// ConfigStore implements Config on PostgreSQL.
type ConfigStore struct{ Pool *pgxpool.Pool }

// ---- channels --------------------------------------------------------------------

const channelColumns = `id::text, name, type, enabled, config, coalesce(secret_enc,''), created_at, updated_at`

func scanChannel(row pgx.Row) (ChannelRecord, error) {
	var c ChannelRecord
	var cfg []byte
	err := row.Scan(&c.ID, &c.Name, &c.Type, &c.Enabled, &cfg, &c.SecretEnc, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(cfg, &c.Config); err != nil {
		return c, fmt.Errorf("channel %s: bad config: %w", c.ID, err)
	}
	return c, nil
}

func (s *ConfigStore) Channels(ctx context.Context) ([]ChannelRecord, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+channelColumns+` FROM notification_channel ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChannelRecord{}
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *ConfigStore) Channel(ctx context.Context, id string) (ChannelRecord, error) {
	c, err := scanChannel(s.Pool.QueryRow(ctx, `SELECT `+channelColumns+` FROM notification_channel WHERE id::text=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func uniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func (s *ConfigStore) CreateChannel(ctx context.Context, c ChannelRecord) (ChannelRecord, error) {
	cfg, _ := json.Marshal(c.Config)
	out, err := scanChannel(s.Pool.QueryRow(ctx, `INSERT INTO notification_channel (name, type, enabled, config, secret_enc)
		VALUES ($1,$2,$3,$4::jsonb,NULLIF($5,'')) RETURNING `+channelColumns, c.Name, c.Type, c.Enabled, string(cfg), c.SecretEnc))
	if uniqueViolation(err) {
		return out, ErrNameTaken
	}
	return out, err
}

func (s *ConfigStore) UpdateChannel(ctx context.Context, c ChannelRecord) (ChannelRecord, error) {
	cfg, _ := json.Marshal(c.Config)
	out, err := scanChannel(s.Pool.QueryRow(ctx, `UPDATE notification_channel SET name=$2, enabled=$3, config=$4::jsonb,
		secret_enc=NULLIF($5,''), updated_at=now() WHERE id::text=$1 RETURNING `+channelColumns, c.ID, c.Name, c.Enabled, string(cfg), c.SecretEnc))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return out, ErrNotFound
	case uniqueViolation(err):
		return out, ErrNameTaken
	}
	return out, err
}

// DeleteChannel removes the channel and takes it out of every rule. The delivery
// log keeps its history.
func (s *ConfigStore) DeleteChannel(ctx context.Context, id string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `DELETE FROM notification_channel WHERE id::text=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE notification_rule SET channel_ids = array_remove(channel_ids, $1::uuid) WHERE $1::uuid = ANY(channel_ids)`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- rules -----------------------------------------------------------------------

const ruleColumns = `id::text, position, name, enabled, match, channel_ids::text[], group_wait_s, repeat_s, stop_on_match, notify_on_resolve`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	var m []byte
	err := row.Scan(&r.ID, &r.Position, &r.Name, &r.Enabled, &m, &r.ChannelIDs, &r.GroupWaitS, &r.RepeatS, &r.StopOnMatch, &r.NotifyOnResolve)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(m, &r.Match); err != nil {
		return r, fmt.Errorf("rule %s: bad match: %w", r.ID, err)
	}
	if r.ChannelIDs == nil {
		r.ChannelIDs = []string{}
	}
	return r, nil
}

func (s *ConfigStore) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+ruleColumns+` FROM notification_rule ORDER BY position, lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *ConfigStore) Rule(ctx context.Context, id string) (Rule, error) {
	r, err := scanRule(s.Pool.QueryRow(ctx, `SELECT `+ruleColumns+` FROM notification_rule WHERE id::text=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *ConfigStore) CreateRule(ctx context.Context, r Rule) (Rule, error) {
	m, _ := json.Marshal(r.Match)
	return scanRule(s.Pool.QueryRow(ctx, `INSERT INTO notification_rule (position, name, enabled, match, channel_ids, group_wait_s, repeat_s, stop_on_match, notify_on_resolve)
		VALUES ((SELECT coalesce(max(position)+1, 0) FROM notification_rule),$1,$2,$3::jsonb,$4::text[]::uuid[],$5,$6,$7,$8) RETURNING `+ruleColumns,
		r.Name, r.Enabled, string(m), r.ChannelIDs, r.GroupWaitS, r.RepeatS, r.StopOnMatch, r.NotifyOnResolve))
}

func (s *ConfigStore) UpdateRule(ctx context.Context, r Rule) (Rule, error) {
	m, _ := json.Marshal(r.Match)
	out, err := scanRule(s.Pool.QueryRow(ctx, `UPDATE notification_rule SET name=$2, enabled=$3, match=$4::jsonb, channel_ids=$5::text[]::uuid[],
		group_wait_s=$6, repeat_s=$7, stop_on_match=$8, notify_on_resolve=$9, updated_at=now() WHERE id::text=$1 RETURNING `+ruleColumns,
		r.ID, r.Name, r.Enabled, string(m), r.ChannelIDs, r.GroupWaitS, r.RepeatS, r.StopOnMatch, r.NotifyOnResolve))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

func (s *ConfigStore) DeleteRule(ctx context.Context, id string) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM notification_rule WHERE id::text=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ConfigStore) ReorderRules(ctx context.Context, ids []string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	existing, err := tx.Query(ctx, `SELECT id::text FROM notification_rule FOR UPDATE`)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for existing.Next() {
		var id string
		if err := existing.Scan(&id); err != nil {
			existing.Close()
			return err
		}
		have[id] = true
	}
	existing.Close()
	if len(ids) != len(have) {
		return errors.New("the order must list every rule exactly once")
	}
	for i, id := range ids {
		if !have[id] {
			return fmt.Errorf("unknown rule %s or listed twice", id)
		}
		delete(have, id)
		if _, err := tx.Exec(ctx, `UPDATE notification_rule SET position=$2 WHERE id::text=$1`, id, i); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ---- silences --------------------------------------------------------------------

const silenceColumns = `id::text, matcher, starts_at, ends_at, reason, created_by`

func scanSilence(row pgx.Row) (Silence, error) {
	var s Silence
	var m []byte
	if err := row.Scan(&s.ID, &m, &s.Start, &s.End, &s.Reason, &s.CreatedBy); err != nil {
		return s, err
	}
	if err := json.Unmarshal(m, &s.Matcher); err != nil {
		return s, fmt.Errorf("silence %s: bad matcher: %w", s.ID, err)
	}
	return s, nil
}

func (s *ConfigStore) Silences(ctx context.Context, since time.Time) ([]Silence, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+silenceColumns+` FROM silence WHERE ends_at > $1 ORDER BY starts_at DESC, id`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Silence{}
	for rows.Next() {
		sl, err := scanSilence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sl)
	}
	return out, rows.Err()
}

func (s *ConfigStore) Silence(ctx context.Context, id string) (Silence, error) {
	sl, err := scanSilence(s.Pool.QueryRow(ctx, `SELECT `+silenceColumns+` FROM silence WHERE id::text=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return sl, ErrNotFound
	}
	return sl, err
}

func (s *ConfigStore) CreateSilence(ctx context.Context, sl Silence) (Silence, error) {
	m, _ := json.Marshal(sl.Matcher)
	return scanSilence(s.Pool.QueryRow(ctx, `INSERT INTO silence (matcher, starts_at, ends_at, reason, created_by)
		VALUES ($1::jsonb,$2,$3,$4,$5) RETURNING `+silenceColumns, string(m), sl.Start, sl.End, sl.Reason, sl.CreatedBy))
}

// UpdateSilence replaces the matcher, period and reason of a silence.
func (s *ConfigStore) UpdateSilence(ctx context.Context, sl Silence) (Silence, error) {
	m, _ := json.Marshal(sl.Matcher)
	out, err := scanSilence(s.Pool.QueryRow(ctx, `UPDATE silence SET matcher=$2::jsonb, starts_at=$3, ends_at=$4, reason=$5
		WHERE id::text=$1 RETURNING `+silenceColumns, sl.ID, string(m), sl.Start, sl.End, sl.Reason))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

func (s *ConfigStore) EndSilence(ctx context.Context, id string, now time.Time) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE silence SET ends_at = $2 WHERE id::text=$1 AND ends_at > $2 AND starts_at <= $2`, id, now)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	tag, err = s.Pool.Exec(ctx, `DELETE FROM silence WHERE id::text=$1`, id)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, ErrNotFound
	}
	return false, nil
}

// ---- deliveries ------------------------------------------------------------------

// DeliveryFilter selects delivery log rows.
type DeliveryFilter struct {
	ChannelID string
	RuleID    string
	Statuses  []string
	Event     string
	From, To  time.Time
	Q         string
	Limit     int
	Offset    int
}

// DeliveryRow is a log row for the API.
type DeliveryRow struct {
	Delivery
	ChannelName string
	RuleName    string
}

// DeliveryPage is one page of the log.
type DeliveryPage struct {
	Items []DeliveryRow
	Total int
}

func (s *ConfigStore) Deliveries(ctx context.Context, f DeliveryFilter) (DeliveryPage, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if f.ChannelID != "" {
		add("d.channel_id::text = ?", f.ChannelID)
	}
	if f.RuleID != "" {
		add("d.rule_id::text = ?", f.RuleID)
	}
	if len(f.Statuses) > 0 {
		add("d.status = ANY(?)", f.Statuses)
	}
	if f.Event != "" {
		add("d.event = ?", f.Event)
	}
	if !f.From.IsZero() {
		add("d.created_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("d.created_at < ?", f.To)
	}
	if f.Q != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Q)
		add(`d.payload::text ILIKE ?`, "%"+esc+"%")
	}
	cond := "true"
	if len(where) > 0 {
		cond = strings.Join(where, " AND ")
	}
	var page DeliveryPage
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM notification_delivery d WHERE `+cond, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	args = append(args, f.Limit, f.Offset)
	rows, err := s.Pool.Query(ctx, `SELECT d.id::text, d.created_at, d.channel_id::text, coalesce(c.name,''), coalesce(d.rule_id::text,''), coalesce(r.name,''),
		d.event, d.status, d.attempts, d.next_attempt_at, coalesce(d.last_error,''), coalesce(d.note,''), d.payload, d.sent_at, d.alarm_count
		FROM notification_delivery d
		LEFT JOIN notification_channel c ON c.id = d.channel_id
		LEFT JOIN notification_rule r ON r.id = d.rule_id
		WHERE `+cond+fmt.Sprintf(` ORDER BY d.created_at DESC, d.id LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	page.Items = []DeliveryRow{}
	for rows.Next() {
		var d DeliveryRow
		var ev string
		var payload []byte
		if err := rows.Scan(&d.ID, &d.CreatedAt, &d.ChannelID, &d.ChannelName, &d.RuleID, &d.RuleName, &ev, &d.Status, &d.Attempts,
			&d.NextAttemptAt, &d.LastError, &d.Note, &payload, &d.SentAt, &d.AlarmCount); err != nil {
			return page, err
		}
		d.Event = Event(ev)
		_ = json.Unmarshal(payload, &d.Payload)
		page.Items = append(page.Items, d)
	}
	return page, rows.Err()
}

func (s *ConfigStore) DeliveryDetail(ctx context.Context, id string) (Delivery, []Attempt, error) {
	var d Delivery
	var ev string
	var payload []byte
	err := s.Pool.QueryRow(ctx, `SELECT id::text, created_at, channel_id::text, coalesce(rule_id::text,''), event, status, attempts, next_attempt_at,
		coalesce(last_error,''), coalesce(note,''), payload, sent_at, alarm_count FROM notification_delivery WHERE id=$1::uuid
		ORDER BY created_at DESC LIMIT 1`, id).
		Scan(&d.ID, &d.CreatedAt, &d.ChannelID, &d.RuleID, &ev, &d.Status, &d.Attempts, &d.NextAttemptAt, &d.LastError, &d.Note, &payload, &d.SentAt, &d.AlarmCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, nil, ErrNotFound
	}
	if err != nil {
		return d, nil, err
	}
	d.Event = Event(ev)
	_ = json.Unmarshal(payload, &d.Payload)
	rows, err := s.Pool.Query(ctx, `SELECT at, ok, coalesce(error,''), coalesce(http_status,0), duration_ms FROM notification_attempt WHERE delivery_id=$1::uuid ORDER BY at, id`, id)
	if err != nil {
		return d, nil, err
	}
	defer rows.Close()
	attempts := []Attempt{}
	for rows.Next() {
		var a Attempt
		if err := rows.Scan(&a.At, &a.OK, &a.Error, &a.HTTPStatus, &a.DurationMS); err != nil {
			return d, nil, err
		}
		attempts = append(attempts, a)
	}
	return d, attempts, rows.Err()
}

func (s *ConfigStore) RecordTest(ctx context.Context, d Delivery, a Attempt) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	d.Attempts = 1
	payload, _ := json.Marshal(d.Payload)
	if _, err := tx.Exec(ctx, `INSERT INTO notification_delivery (id, created_at, channel_id, rule_id, event, status, attempts, next_attempt_at, last_error, payload, sent_at, alarm_count)
		VALUES ($1::uuid,$2,$3::uuid,NULLIF($4,'')::uuid,$5,$6,1,$2,NULLIF($7,''),$8::jsonb,$9,$10)`,
		d.ID, d.CreatedAt, d.ChannelID, d.RuleID, string(d.Event), d.Status, d.LastError, string(payload), d.SentAt, d.AlarmCount); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notification_attempt (delivery_id, at, ok, error, http_status, duration_ms)
		VALUES ($1::uuid,$2,$3,NULLIF($4,''),NULLIF($5,0),$6)`, d.ID, a.At, a.OK, a.Error, a.HTTPStatus, a.DurationMS); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
