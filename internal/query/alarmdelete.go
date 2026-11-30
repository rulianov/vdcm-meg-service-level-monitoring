package query

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
)

// DELETE /api/v1/alarms/{id}?reraise=hold|allow (docs/API_SPEC.md §3.4): an engineer removes one alarm, in any state,
// open or not, with everything that hangs on it. It is not the clean-up of old history (that is internal/diskhealth,
// which never touches an open alarm): it is an operator's decision about one row.
//
// What goes: the alarm, its events, comments and acknowledgement, its impact on services, its place in an incident,
// the notifications still waiting for it. What stays: the delivery log of messages already sent, the audit entry
// (action alarm.delete, with a copy of what was deleted), and the incident itself, which the alarm engine recomputes on
// its next pass (three seconds): an incident that loses its last alarm resolves, one that keeps others re-elects its root.
//
// An alarm that is still active would come back at the next poll, because the device still reports the condition, and
// would notify again. reraise=hold (the default) therefore leaves a dismissal (internal/alarm/dismissal.go): no new
// alarm for the same identity on the same device until the condition ends. reraise=allow leaves nothing behind.
// A cleared or clearing alarm needs no dismissal: its condition has ended already.

// errNoSuchAlarm is deleteOneAlarm's answer for an id that is not (or no longer) an alarm.
var errNoSuchAlarm = errors.New("no such alarm")

// deletedAlarm is what deleteOneAlarm removed: the copy the audit record keeps and what the answers report.
type deletedAlarm struct {
	ID, VDCMID, Origin, Key, Name, State, Severity string
	IncidentID                                     string // "" when the alarm was in no incident
	OpenedAt                                       time.Time
	Acknowledged                                   bool
	Held                                           bool // a dismissal was left behind
}

// parseReraise validates a reraise value; the empty string is the default, hold.
func parseReraise(raw string) (string, bool) {
	switch raw {
	case "":
		return "hold", true
	case "hold", "allow":
		return raw, true
	}
	return "", false
}

// deleteOneAlarm is the whole of an alarm delete, shared by DELETE /alarms/{id} and POST /alarms/delete so that the two
// cannot differ: it removes the alarm and everything that hangs on it, and leaves the dismissal when reraise is hold and
// the alarm is still active, all in one transaction of its own. It answers errNoSuchAlarm for an unknown id (a malformed
// one included), and any other error means nothing was changed. The audit record is the caller's (auditAlarmDelete),
// written after the commit. The incident recompute and the service health refresh are not triggered here: they belong
// to the alarm engine's next pass, as they always did for a single delete.
func (h *Handlers) deleteOneAlarm(ctx context.Context, id, reraise, actor string, now time.Time) (*deletedAlarm, error) {
	if !httpx.IsUUID(id) {
		return nil, errNoSuchAlarm
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	d := &deletedAlarm{ID: id}
	var incidentID *string
	// The lock waits for an ingestion transaction that holds the row, so that the events it writes are gone with it.
	err = tx.QueryRow(ctx, `SELECT vdcm_id::text, origin, identity_key, name, state, severity, incident_id::text, opened_at, ack_at IS NOT NULL
		FROM alarm WHERE id = $1::uuid FOR UPDATE`, id).Scan(&d.VDCMID, &d.Origin, &d.Key, &d.Name, &d.State, &d.Severity, &incidentID, &d.OpenedAt, &d.Acknowledged)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoSuchAlarm
	}
	if err != nil {
		return nil, err
	}
	if incidentID != nil {
		d.IncidentID = *incidentID
	}
	d.Held = reraise == "hold" && (d.State == "soaking" || d.State == "open" || d.State == "flapping")

	stmts := []string{
		`DELETE FROM alarm_event WHERE alarm_id = $1::uuid`, // partitioned: no foreign key, so by hand
		`DELETE FROM notification_item WHERE alarm_id = $1::uuid`,
		`DELETE FROM notification_alarm_state WHERE alarm_id = $1::uuid`,
		`UPDATE state_interval SET cause_alarm_id = NULL WHERE cause_alarm_id = $1::uuid`,
		`UPDATE alarm SET root_alarm_id = NULL WHERE root_alarm_id = $1::uuid`,
		`UPDATE incident SET root_alarm_id = NULL WHERE root_alarm_id = $1::uuid`,
		`DELETE FROM alarm WHERE id = $1::uuid`, // cascades alarm_impact, incident_alarm, alarm_comment
	}
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return nil, err
		}
	}
	if d.Held {
		if _, err := tx.Exec(ctx, `INSERT INTO alarm_dismissal (vdcm_id, origin, identity_key, alarm_name, dismissed_by, dismissed_at)
			VALUES ($1::uuid,$2,$3,$4,$5,$6)
			ON CONFLICT (vdcm_id, origin, identity_key) DO UPDATE
			SET alarm_name = EXCLUDED.alarm_name, dismissed_by = EXCLUDED.dismissed_by, dismissed_at = EXCLUDED.dismissed_at, missed_polls = 0`,
			d.VDCMID, d.Origin, d.Key, d.Name, actor, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return d, nil
}

// auditAlarmDelete writes the alarm.delete record of one deleted alarm: a copy of it and what was asked and done.
func (h *Handlers) auditAlarmDelete(r *http.Request, d *deletedAlarm, reraise string) {
	h.audit(r, "alarm.delete", d.ID, map[string]any{
		"name": d.Name, "vdcmId": d.VDCMID, "origin": d.Origin, "identityKey": d.Key, "state": d.State, "severity": d.Severity,
		"openedAt": d.OpenedAt, "incidentId": d.IncidentID, "acknowledged": d.Acknowledged,
	}, map[string]any{"reraise": reraise, "held": d.Held})
}

func (h *Handlers) deleteAlarm(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	reraise, ok := parseReraise(r.URL.Query().Get("reraise"))
	if !ok {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "reraise must be hold or allow")
		return
	}
	d, err := h.deleteOneAlarm(r.Context(), id, reraise, actorOf(r), h.Clock.Now())
	if errors.Is(err, errNoSuchAlarm) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm")
		return
	}
	if err != nil {
		h.fail(w, r, "delete the alarm", err)
		return
	}
	h.auditAlarmDelete(r, d, reraise)
	resp := map[string]any{"id": id, "deleted": true, "held": d.Held, "wasState": d.State, "incidentId": nil}
	if d.IncidentID != "" {
		resp["incidentId"] = d.IncidentID
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}
