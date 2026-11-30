package alarm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/platform/clock"
)

// MissedPollsToClear is the number of consecutive open-set polls without an
// alarm after which it is cleared with clear_inferred.
const MissedPollsToClear = 2

// Ingestor writes vDCM alarms to PostgreSQL.
//
// What it reports is the raw condition (raised, cleared); what the monitor
// makes of it (soaking, open, flapping, clearing) is the state machine of
// lifecycle.go, applied here to every observation and by Lifecycle.Tick to the
// passing of time.
type Ingestor struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// Params gives the soak and flap parameters of an alarm; nil means the
	// built-in defaults (DefaultParams).
	Params ParamSource
	// Overrides, if set, lays the operator's alarm policy overrides (severity, category) over the
	// built-in classification. The timing columns of an override reach the lifecycle through Params
	// (wrap it in OverrideParams). Nil applies none.
	Overrides OverrideSource
	// Masker, if set, drops the alarms an active mask covers before they are
	// stored (internal/mask). Nil masks nothing.
	Masker mask.Masker
}

// Result summarises one ingestion call.
type Result struct {
	// Raised counts new alarm occurrences (whatever state they start in),
	// Cleared and InferredClears the raw clears applied.
	Raised, Cleared, InferredClears, Refreshed, Ignored int
	Bound, BoundByTS, OnVDCM, Unbound                   int
	// Reraised counts raw raises of an alarm that was clearing or flapping;
	// Blips the occurrences that ended inside their raise soak.
	Reraised, Blips int
	// Masked counts raises dropped because an active mask covers the alarm.
	Masked int
	// StatusRaised counts the new alarms that only the Status pages listed (included in Raised), StatusCleared the
	// inferred clears of such alarms (included in InferredClears).
	StatusRaised, StatusCleared int
}

type live struct {
	id       string // empty until the pending insert has been flushed
	severity string
	missed   int
	// openedAt is the alarm's raise time; no transition may be dated before it.
	openedAt time.Time
	// clearNum is the vDCM message number of the clear that is held (0: none, or inferred).
	clearNum int
	pending  *newAlarm
	life     Life
	params   Params
	category Category
	inferred bool
	// src is who raised the alarm: sourceStatus for an alarm that only the Status pages listed (WP11), "" otherwise.
	// It is kept in alarm.detail (alarmSource) and decides whether a failed Status read may count a miss for it.
	src string
}

// sourceStatus names the alarms recovered from the Status pages: the source of their events and the provenance
// mark in alarm.detail. (alarm_event.source has no value of its own for it; "status" is the allowed one.)
const sourceStatus = "status"

// evt is an alarm_event waiting to be written.
type evt struct {
	fx     Effect
	source string
}

// newAlarm is an alarm waiting to be inserted. Inserts and updates are queued
// and sent in two batches at the end of a call, so that a flood of alarms costs
// a few round trips instead of two per alarm.
type newAlarm struct {
	a        vdcm.RawAlarm
	key      string
	cl       Classification
	entID    any
	how      string
	openedAt time.Time
	source   string
	id       string
	// clearNum is the number of the clear message that ended the alarm inside this call.
	clearNum int
	// life is the state machine of the new alarm; it keeps changing while the
	// alarm waits (a raise and a clear in one history page).
	life     Life
	events   []evt
	inferred bool
}

type state struct {
	vdcmID string
	tx     pgx.Tx
	now    time.Time
	// obs is now cut to the second: the time stamped on what the monitor itself observed (a raise seen in the
	// open set, a clear inferred from it, a message without a usable device time). The device's times are
	// whole seconds, and an alarm has one clock for opened_at and cleared_at.
	obs      time.Time
	tz       *int
	live     map[string]*live
	held     map[string]int // identities an operator deleted while active: no new alarm for them (dismissal.go)
	index    *EntityIndex
	res      Result
	ingestor *Ingestor
	pending  []*newAlarm
	ops      pgx.Batch // updates and events of alarms that already exist
	// priors are the flap histories of the occurrences that cleared just before
	// (loaded on first need, extended as occurrences end in this call).
	priors map[string][]time.Time
}

func (i *Ingestor) begin(ctx context.Context, vdcmID string) (*state, error) {
	tx, err := i.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	now := i.Clock.Now()
	s := &state{vdcmID: vdcmID, tx: tx, now: now, obs: now.Truncate(time.Second), live: map[string]*live{}, ingestor: i}
	if err := tx.QueryRow(ctx, `SELECT tz_offset_s FROM vdcm WHERE id = $1::uuid`, vdcmID).Scan(&s.tz); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("load vDCM: %w", err)
	}
	// FOR UPDATE: the lifecycle tick moves the same rows along; whoever comes
	// second waits for (or, in the tick, skips) the other.
	rows, err := tx.Query(ctx, `SELECT id::text, identity_key, severity, missed_polls, category, name, coalesce(type_id,0),
		state, cond_active, coalesce(cond_changed_at, opened_at), coalesce(state_since, opened_at), flap_times, flap_count,
		suppressed, clear_inferred, opened_at, coalesce(clear_number, 0), coalesce(detail->>'alarmSource', '') FROM alarm
		WHERE vdcm_id = $1::uuid AND origin='vdcm' AND state<>'cleared' ORDER BY id FOR UPDATE`, vdcmID) // id order: the alarm engine updates in id order too, so the two cannot deadlock
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	type loaded struct {
		key, name string
		typeID    int
		l         *live
	}
	var all []loaded
	for rows.Next() {
		var l live
		var key, cat, name string
		var typeID int
		if err := rows.Scan(&l.id, &key, &l.severity, &l.missed, &cat, &name, &typeID,
			&l.life.State, &l.life.Cond, &l.life.CondSince, &l.life.StateSince, &l.life.Times, &l.life.FlapCount,
			&l.life.Suppressed, &l.inferred, &l.openedAt, &l.clearNum, &l.src); err != nil {
			rows.Close()
			_ = tx.Rollback(ctx)
			return nil, err
		}
		l.category = Category(cat)
		s.live[key] = &l
		all = append(all, loaded{key, name, typeID, &l})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	for _, x := range all {
		x.l.params = i.params(ctx, x.l.category, x.typeID, x.name)
	}
	if s.held, err = loadDismissals(ctx, tx, vdcmID, "vdcm", ""); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("load dismissals: %w", err)
	}
	return s, nil
}

func (i *Ingestor) params(ctx context.Context, c Category, typeID int, name string) Params {
	if i.Params != nil {
		return i.Params.For(ctx, c, typeID, name)
	}
	return DefaultParams(c)
}

// prior returns the raw transitions of the occurrence of this identity that
// cleared last, if that was recently.
func (s *state) prior(ctx context.Context, key string) ([]time.Time, error) {
	if s.priors == nil {
		s.priors = map[string][]time.Time{}
		rows, err := s.tx.Query(ctx, `SELECT DISTINCT ON (identity_key) identity_key, flap_times FROM alarm
			WHERE vdcm_id = $1::uuid AND origin='vdcm' AND state='cleared' AND cleared_at > $2 AND flap_times <> '{}'
			ORDER BY identity_key, cleared_at DESC`, s.vdcmID, s.now.Add(-time.Hour))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			var ts []time.Time
			if err := rows.Scan(&k, &ts); err != nil {
				rows.Close()
				return nil, err
			}
			s.priors[k] = ts
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return s.priors[key], nil
}

// entities loads the index on first use: most polls bring no new alarm.
func (s *state) entities(ctx context.Context) (*EntityIndex, error) {
	if s.index != nil {
		return s.index, nil
	}
	ix, err := LoadEntityIndex(ctx, s.tx, s.vdcmID)
	if err != nil {
		return nil, err
	}
	s.index = ix
	return ix, nil
}

// deviceTime is the time of a history message: the device's generationTime in the device's zone, whole seconds;
// the monitor's observation time (also whole seconds) when the zone or the time is not known.
func (s *state) deviceTime(a vdcm.RawAlarm) time.Time {
	if s.tz != nil {
		if t, ok := ParseDeviceTime(a.DeviceTime, *s.tz); ok {
			return t
		}
	}
	return s.obs
}

func (s *state) event(ctx context.Context, alarmID, kind, source string, payload map[string]any) error {
	b, _ := json.Marshal(payload)
	_, err := s.tx.Exec(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,$4,$5::jsonb)`,
		alarmID, s.now, kind, source, b)
	return err
}

// raise applies a raw raise: it creates the alarm, brings back one that was
// clearing or flapping, or refreshes a live one.
func (s *state) raise(ctx context.Context, a vdcm.RawAlarm, source string, openedAt time.Time) error {
	key := a.IdentityKey()
	cl := ClassifyWith(ctx, s.ingestor.Overrides, a)
	if openedAt.After(s.obs) { // the device's clock runs ahead: never in the future
		openedAt = s.obs
	}
	if l, ok := s.live[key]; ok {
		l.missed = 0
		if !l.life.Cond { // clearing, or flapping between two raises
			if openedAt.Before(l.life.CondSince) { // transitions are in order, whatever the clocks say
				openedAt = l.life.CondSince
			}
			fx := l.life.On(openedAt, l.params)
			l.inferred = false
			l.clearNum = 0 // the clear it held is void: the alarm is back
			s.res.Reraised++
			s.record(l, fx, source, a.DeviceTime, a.Number)
			s.persist(l, a.DeviceTime)
			return nil
		}
		// The classification of a live alarm follows the device's severity and the operator's overrides.
		if l.severity != string(cl.Severity) || l.category != cl.Category {
			prevCategory := l.category
			l.severity, l.category = string(cl.Severity), cl.Category
			s.res.Refreshed++
			if l.pending != nil {
				l.pending.cl = cl
				return nil
			}
			s.ops.Queue(`UPDATE alarm SET severity=$2, category=$5, vdcm_severity=$3, missed_polls=0, updated_at=$4 WHERE id = $1::uuid`,
				l.id, string(cl.Severity), a.Severity, s.now, string(cl.Category))
			payload := map[string]any{"severity": cl.Severity, "vdcmSeverity": a.Severity}
			if prevCategory != cl.Category {
				payload["category"], payload["previousCategory"] = cl.Category, prevCategory
			}
			s.queueEvent(l.id, "severity_changed", source, payload)
			return nil
		}
		s.res.Ignored++
		return nil
	}
	if _, held := s.held[key]; held { // an operator deleted this alarm while it was active: not raised again until it ends
		s.res.Ignored++
		return nil
	}
	ix, err := s.entities(ctx)
	if err != nil {
		return err
	}
	ent, how := ix.Bind(a)
	if s.ingestor.Masker != nil { // an alarm an active mask covers is not stored at all (internal/mask)
		if _, masked := s.ingestor.Masker.Masked(mask.FromRaw(s.vdcmID, ent.ID, a)); masked {
			s.res.Masked++
			return nil
		}
	}
	switch how {
	case BoundSwRef:
		s.res.Bound++
	case BoundTS:
		s.res.BoundByTS++
	case BoundVDCM:
		s.res.OnVDCM++
	default:
		s.res.Unbound++
	}
	var entID any
	if ent.ID != "" {
		entID = ent.ID
	}
	prior, err := s.prior(ctx, key)
	if err != nil {
		return err
	}
	p := s.ingestor.params(ctx, cl.Category, a.TypeID, a.Text)
	life, fx := NewLife(openedAt, p, prior)
	n := &newAlarm{a: a, key: key, cl: cl, entID: entID, how: how, openedAt: openedAt, source: source, life: life}
	l := &live{severity: string(cl.Severity), pending: n, life: life, params: p, category: cl.Category, openedAt: openedAt}
	if source == sourceStatus {
		l.src = sourceStatus
		s.res.StatusRaised++
	}
	s.pending = append(s.pending, n)
	s.live[key] = l
	s.res.Raised++
	s.record(l, fx, source, a.DeviceTime, a.Number)
	n.life = l.life
	return nil
}

func (s *state) queueEvent(alarmID, kind, source string, payload map[string]any) {
	s.queueEventAt(alarmID, kind, source, s.now, payload)
}

func (s *state) queueEventAt(alarmID, kind, source string, at time.Time, payload map[string]any) {
	b, _ := json.Marshal(payload)
	s.ops.Queue(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,$4,$5::jsonb)`,
		alarmID, at, kind, source, b)
}

// record writes the events of a state change: at once for an alarm that
// exists, with the insert for one that is still pending.
//
// number is the vDCM's own sequence number of the message behind the change (0: none, the change came from the
// open set or from time passing); it is stored as messageNumber so that an event can be found on the device.
func (s *state) record(l *live, fx []Effect, source, deviceTime string, number int) {
	for _, e := range fx {
		if e.Payload == nil {
			e.Payload = map[string]any{}
		}
		if deviceTime != "" {
			e.Payload["deviceTime"] = deviceTime
		}
		if number > 0 {
			e.Payload["messageNumber"] = number
		}
		if l.pending != nil {
			l.pending.events = append(l.pending.events, evt{e, source})
			continue
		}
		s.queueEventAt(l.id, e.Kind, source, e.At, e.Payload)
	}
}

// persist writes the state machine of an alarm that exists. A pending alarm is
// written by the insert.
func (s *state) persist(l *live, deviceTime string) {
	if l.pending != nil {
		l.pending.life, l.pending.inferred, l.pending.clearNum = l.life, l.inferred, l.clearNum
		return
	}
	var clearedAt any
	if l.life.State == StateCleared {
		clearedAt = l.life.ClearedAt
	}
	s.ops.Queue(`UPDATE alarm SET state=$2, cond_active=$3, cond_changed_at=$4, state_since=$5, flap_times=$6, flap_count=$7,
		suppressed=$8, cleared_at=$9, clear_inferred=$10, missed_polls=0, updated_at=$11,
		device_time = CASE WHEN $12 <> '' THEN $12 ELSE device_time END, clear_number = nullif($13::int, 0) WHERE id = $1::uuid`,
		l.id, l.life.State, l.life.Cond, l.life.CondSince, l.life.StateSince, l.life.Times, l.life.FlapCount,
		l.life.Suppressed, clearedAt, l.inferred, s.now, deviceTime, l.clearNum)
}

func nullableRaw(r json.RawMessage) any {
	if len(r) == 0 || !json.Valid(r) {
		return nil
	}
	return string(r)
}

// clear applies a raw clear: the alarm is held (clearing), ends at once when
// it has no hold, or, if it was still inside its raise soak, ends as a blip.
//
// at is the clear's time on the same clock as the raise. It is never earlier than the raise or than the last
// transition, whatever the device's clock and ours say: a duration is never negative.
func (s *state) clear(ctx context.Context, key string, at time.Time, inferred bool, source string, deviceTime string, number int) error {
	l := s.live[key]
	if l == nil || !l.life.Cond {
		return nil
	}
	if at.After(s.obs) {
		at = s.obs
	}
	if at.Before(l.openedAt) {
		at = l.openedAt
	}
	if at.Before(l.life.CondSince) {
		at = l.life.CondSince
	}
	if inferred {
		s.res.InferredClears++
	} else {
		s.res.Cleared++
	}
	wasSoaking := l.life.State == StateSoaking
	fx := l.life.Off(at, l.params)
	l.inferred = inferred
	l.clearNum = number
	for i := range fx {
		if fx[i].Kind == "cleared" || fx[i].Kind == "blip" {
			if fx[i].Payload == nil {
				fx[i].Payload = map[string]any{}
			}
			fx[i].Payload["inferred"] = inferred
		}
	}
	if wasSoaking && l.life.Suppressed {
		s.res.Blips++
	}
	for _, e := range fx {
		n := number
		if e.Kind == "raised" { // the soak ran out before this clear: the raise that opened it was not this message
			n = 0
		}
		s.record(l, []Effect{e}, source, deviceTime, n)
	}
	if l.pending != nil && deviceTime != "" {
		l.pending.a.DeviceTime = deviceTime
	}
	s.persist(l, deviceTime)
	if l.life.State == StateCleared { // this occurrence is over; its history passes to the next one
		if s.priors == nil {
			s.priors = map[string][]time.Time{}
		}
		s.priors[key] = l.life.Times
		delete(s.live, key)
	}
	return nil
}

// flush sends the queued inserts, then the queued updates and events.
func (s *state) flush(ctx context.Context) error {
	if len(s.pending) > 0 {
		b := &pgx.Batch{}
		for _, n := range s.pending {
			n := n
			a, cl := n.a, n.cl
			dm := map[string]any{"measureDetail": a.Detail, "swRef": a.SwRef(), "boundBy": n.how,
				"measureValue": a.MeasureValue, "measureUnit": a.MeasureUnit, "class": a.Class, "behaviour": a.Behaviour}
			if n.source == sourceStatus {
				dm["alarmSource"] = sourceStatus // only the Status pages listed it (WP11)
			}
			detail, _ := json.Marshal(dm)
			var clearedAt any
			if n.life.State == StateCleared {
				clearedAt = n.life.ClearedAt
			}
			b.Queue(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, app, vdcm_severity, severity, category,
				entity_id, subject, detail, opened_at, state, raw, device_time, cleared_at, clear_inferred,
				cond_active, cond_changed_at, state_since, flap_times, flap_count, suppressed, raise_number, clear_number)
				VALUES ($1::uuid,'vdcm',$2,$3,$4,$5,$6,$7,$8,$9::uuid,$10,$11::jsonb,$12,$13,$14::jsonb,$15,$16,$17,$18,$19,$20,$21,$22,$23,
				nullif($24::int, 0), nullif($25::int, 0)) RETURNING id::text`,
				s.vdcmID, n.key, a.Text, a.TypeID, a.App, a.Severity, string(cl.Severity), string(cl.Category), n.entID, a.Subject, detail,
				n.openedAt, n.life.State, nullableRaw(a.Raw), a.DeviceTime, clearedAt, n.inferred,
				n.life.Cond, n.life.CondSince, n.life.StateSince, n.life.Times, n.life.FlapCount, n.life.Suppressed, a.Number, n.clearNum).
				QueryRow(func(r pgx.Row) error { return r.Scan(&n.id) })
		}
		if err := s.tx.SendBatch(ctx, b).Close(); err != nil {
			return fmt.Errorf("insert alarms: %w", err)
		}
		for _, n := range s.pending {
			for _, e := range n.events {
				if e.fx.Payload == nil {
					e.fx.Payload = map[string]any{}
				}
				if e.fx.Kind == "raised" || e.fx.Kind == "soaking" || e.fx.Kind == "flap_start" {
					e.fx.Payload["boundBy"], e.fx.Payload["swRef"] = n.how, n.a.SwRef()
				}
				s.queueEventAt(n.id, e.fx.Kind, e.source, e.fx.At, e.fx.Payload)
			}
		}
		for key, l := range s.live { // pending alarms that stay live now have ids
			if l.pending != nil {
				l.id, l.pending = l.pending.id, nil
				s.live[key] = l
			}
		}
		// A loss the monitor already noticed from the status gauges is now
		// reported by the vDCM as well: keep one alarm, the vDCM's.
		var lossIDs []string
		for _, n := range s.pending {
			if n.cl.Category == CatLoss && n.entID != nil && IsActive(n.life.State) {
				lossIDs = append(lossIDs, n.id)
			}
		}
		if _, err := mergeStatusInto(ctx, s.tx, s.vdcmID, lossIDs, s.now); err != nil {
			return fmt.Errorf("merge status alarms: %w", err)
		}
	}
	if s.ops.Len() > 0 {
		if err := s.tx.SendBatch(ctx, &s.ops).Close(); err != nil {
			return fmt.Errorf("update alarms: %w", err)
		}
	}
	return nil
}

// ApplyHistory processes alarm history messages in the order the vDCM
// produced them. Replaying messages that were already processed is harmless:
// a raise for a live alarm and a clear for an unknown one change nothing.
func (i *Ingestor) ApplyHistory(ctx context.Context, vdcmID string, msgs []vdcm.RawAlarm) (Result, error) {
	s, err := i.begin(ctx, vdcmID)
	if err != nil {
		return Result{}, err
	}
	defer s.tx.Rollback(ctx) //nolint:errcheck
	for _, a := range msgs {
		if a.IsClear() {
			if _, ok := s.live[a.IdentityKey()]; !ok {
				if _, held := s.held[a.IdentityKey()]; held { // the device ended the condition the operator dismissed
					delete(s.held, a.IdentityKey())
					s.ops.Queue(`DELETE FROM alarm_dismissal WHERE vdcm_id = $1::uuid AND origin = 'vdcm' AND identity_key = $2`, vdcmID, a.IdentityKey())
				}
				s.res.Ignored++
				continue
			}
			if err := s.clear(ctx, a.IdentityKey(), s.deviceTime(a), false, "history", a.DeviceTime, a.Number); err != nil {
				return s.res, err
			}
			continue
		}
		if err := s.raise(ctx, a, "history", s.deviceTime(a)); err != nil {
			return s.res, err
		}
	}
	if err := s.flush(ctx); err != nil {
		return s.res, err
	}
	return s.res, s.tx.Commit(ctx)
}

// ReconcileOpen makes the set of live alarms match the open set returned by
// the vDCM. Alarms in the set that are not yet known are raised (their time is
// the time of first sight: the open set carries the query time); live alarms
// missing from the set for MissedPollsToClear consecutive polls are cleared
// with clear_inferred. Call it only after a successful, complete read.
func (i *Ingestor) ReconcileOpen(ctx context.Context, vdcmID string, open []vdcm.RawAlarm) (Result, error) {
	return i.ReconcileOpenOpts(ctx, vdcmID, open, ReconcileOpts{})
}

// ReconcileOpts refines ReconcileOpen. The zero value is ReconcileOpen.
type ReconcileOpts struct {
	// Status is the set of alarms read from the Status pages ({Xgress,vMFP,Node}/Status?openAlarms=FromLevel), the
	// ones the device keeps there when northbound reporting is off (WP11, docs/REDUNDANCY_DELTAS.md 4.2). The
	// reconcile works on the union of the open set and this set, by identity key (App|typeID|board|port|tsRef|sub1|sub2),
	// so an alarm in both is one alarm and the open set's entry wins. An alarm that only this set lists is raised from
	// it (event source "status", detail.alarmSource "status") and ends by the ordinary rule: absent from the union for
	// MissedPollsToClear reconciles. An alarm that is in either set stays, so one source missing it for a moment
	// changes nothing.
	Status []vdcm.RawAlarm
	// HoldStatus says the Status set is not a statement about what is closed (a Status read failed, is stale, was
	// never made, or is the same observation as last time): alarms that only the Status pages listed are not counted
	// as missed. The history alarms are judged by the open set as before.
	HoldStatus bool
	// NoInfer raises and resets the miss counters but counts no miss and clears nothing at all, whatever the source.
	NoInfer bool
}

// setItem is one alarm of the union with the source it is raised from.
type setItem struct {
	a      vdcm.RawAlarm
	source string // "open_set" or sourceStatus
}

// unionSets is the set a reconcile works on: the open set's alarms as they are (so with no Status alarms the
// reconcile is what it always was), then the Status alarms the open set does not list, deduplicated by identity key
// (the open set's entry wins). Messages that say "closed" or "cleared" are not alarms of a set and are left out.
func unionSets(open, status []vdcm.RawAlarm) []setItem {
	out := make([]setItem, 0, len(open)+len(status))
	seen := make(map[string]bool, len(open)+len(status))
	for _, a := range open {
		if !a.IsClear() {
			seen[a.IdentityKey()] = true
			out = append(out, setItem{a, "open_set"})
		}
	}
	for _, a := range status {
		if a.IsClear() {
			continue
		}
		if k := a.IdentityKey(); !seen[k] {
			seen[k] = true
			out = append(out, setItem{a, sourceStatus})
		}
	}
	return out
}

// countsMiss says whether an alarm of provenance src that is absent from the union counts a missed poll: not under
// NoInfer, and not for a status-only alarm while the Status set is held. The history alarms are judged by the open
// set as ever.
func countsMiss(src string, o ReconcileOpts) bool {
	return !o.NoInfer && !(o.HoldStatus && src == sourceStatus)
}

// ReconcileOpenOpts is ReconcileOpen over the union of the open set and opts.Status (see ReconcileOpts).
func (i *Ingestor) ReconcileOpenOpts(ctx context.Context, vdcmID string, open []vdcm.RawAlarm, opts ReconcileOpts) (Result, error) {
	s, err := i.begin(ctx, vdcmID)
	if err != nil {
		return Result{}, err
	}
	defer s.tx.Rollback(ctx) //nolint:errcheck
	items := unionSets(open, opts.Status)
	inSet := make(map[string]bool, len(items))
	for _, it := range items {
		inSet[it.a.IdentityKey()] = true
		if err := s.raise(ctx, it.a, it.source, s.obs); err != nil {
			return s.res, err
		}
	}
	var seen []string
	for key, l := range s.live {
		if inSet[key] || l.pending != nil || !l.life.Cond {
			continue // in the set, new, or already cleared on the device: nothing to infer
		}
		if !countsMiss(l.src, opts) {
			continue // not a complete observation of this alarm: no miss, no clear
		}
		l.missed++
		if l.missed >= MissedPollsToClear {
			if l.src == sourceStatus {
				s.res.StatusCleared++
			}
			if err := s.clear(ctx, key, s.obs, true, "open_set", "", 0); err != nil {
				return s.res, err
			}
			continue
		}
		seen = append(seen, l.id)
	}
	if len(seen) > 0 {
		if _, err := s.tx.Exec(ctx, `UPDATE alarm SET missed_polls = missed_polls + 1 WHERE id = ANY($1::uuid[])`, seen); err != nil {
			return s.res, err
		}
	}
	settle := inSet
	if opts.NoInfer || opts.HoldStatus {
		// A dismissal is released when its alarm is absent from a complete observation; this one is not complete.
		settle = make(map[string]bool, len(inSet)+len(s.held))
		for k := range inSet {
			settle[k] = true
		}
		for k := range s.held {
			settle[k] = true
		}
	}
	queueSettle(&s.ops, vdcmID, "vdcm", s.held, settle)
	// Alarms that are in the set reset their miss counter.
	var present []string
	for key := range inSet {
		if l := s.live[key]; l != nil && l.pending == nil {
			present = append(present, l.id)
		}
	}
	if len(present) > 0 {
		if _, err := s.tx.Exec(ctx, `UPDATE alarm SET missed_polls = 0 WHERE id = ANY($1::uuid[]) AND missed_polls <> 0`, present); err != nil {
			return s.res, err
		}
	}
	if err := s.flush(ctx); err != nil {
		return s.res, err
	}
	return s.res, s.tx.Commit(ctx)
}
