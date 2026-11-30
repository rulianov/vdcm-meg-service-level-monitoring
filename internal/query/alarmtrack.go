package query

import (
	"context"
	"strconv"
	"strings"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/alarmtimeline"
)

// Tracking of an alarm (docs/API_SPEC.md, alarm object): the vDCM identity to look for on the device, the
// duration from raise to clear, how the alarm ended and the message numbers of the raise and the clear.

// durationSeconds is the time from the raise to the clear in whole seconds, nil while the alarm is not cleared.
// It is never negative: the ingestion and the database keep a clear from preceding its raise, and this is the
// last guard for rows older than that.
func durationSeconds(opened time.Time, cleared *time.Time) *int64 {
	if cleared == nil {
		return nil
	}
	d := int64(cleared.Sub(opened) / time.Second)
	if d < 0 {
		d = 0
	}
	return &d
}

// clearedBy says what ended an alarm:
//
//	device    the vDCM sent a Cleared message
//	inferred  the alarm was no longer in the vDCM's open set and the monitor cleared it (clearInferred)
//	mask      an operator's mask covering the alarm was created or enabled
//	merged    a status-derived alarm of the monitor that was folded into the vDCM's own alarm
//	monitor   a monitor alarm whose condition is gone
func clearedBy(origin string, inferred bool, clearReason, mergedInto string) string {
	switch {
	case clearReason == "masked":
		return "mask"
	case origin == "monitor" && mergedInto != "":
		return "merged"
	case origin == "monitor":
		return "monitor"
	case inferred:
		return "inferred"
	}
	return "device"
}

// attachTracking fills in the tracking fields of a page of alarms with one query on the alarm table. detail
// also reads the raise message number from the stored vDCM message for alarms stored before raise_number
// existed. A failure leaves the fields empty: the alarms are still useful.
func (h *Handlers) attachTracking(ctx context.Context, items []alarmBody, detail bool) {
	if len(items) == 0 {
		return
	}
	ids := make([]string, 0, len(items))
	at := make(map[string]int, len(items))
	for i, a := range items {
		ids = append(ids, a.ID)
		at[a.ID] = i
	}
	rawNumberSQL := `0`
	if detail {
		rawNumberSQL = `CASE WHEN a.raw->>'number' ~ '^[0-9]{1,9}$' THEN (a.raw->>'number')::int ELSE 0 END`
	}
	rows, err := h.Pool.Query(ctx, `SELECT a.id::text, a.identity_key, coalesce(a.raise_number, 0), coalesce(a.clear_number, 0), a.clear_reason,
		coalesce(a.detail->>'mergedInto', ''), `+rawNumberSQL+` FROM alarm a WHERE a.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, key, reason, merged string
		var raise, clear, rawNumber int
		if rows.Scan(&id, &key, &raise, &clear, &reason, &merged, &rawNumber) != nil {
			continue
		}
		a := &items[at[id]]
		a.IdentityKey = key
		a.IdentityText = alarm.IdentityText(key)
		if raise == 0 {
			raise = rawNumber
		}
		a.RaiseNumber, a.ClearNumber = raise, clear
		if a.State == "cleared" {
			a.ClearedBy = clearedBy(a.Origin, a.ClearInferred, reason, merged)
		}
	}
}

// activityText is the text of an alarm line of the Overview activity feed: "PTS Error (PID 481) — Board 1, Port 1,
// TS 1", for a flap start with the number of changes, for a clear with how long the alarm lasted. The kind of the
// line (raised, cleared, flapping) is the line's own `kind`; the PID is added only when the subject text does
// not already name it.
func activityText(name, where string, pids []string, evKind, transitions string, opened, cleared *time.Time) string {
	text := name
	var missing []string
	for _, p := range pids {
		if !strings.Contains(strings.ToLower(where), "pid "+strings.ToLower(p)) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		label := " (PID "
		if len(missing) > 1 {
			label = " (PIDs "
		}
		text += label + strings.Join(missing, ", ") + ")"
	}
	text += " — " + where
	switch evKind {
	case "flap_start":
		if transitions == "" {
			transitions = "several"
		}
		text += " (flapping, " + transitions + " changes)"
	case "cleared":
		if d := durationSeconds(derefTime(opened), cleared); d != nil && opened != nil {
			text += " (lasted " + formatSpan(*d) + ")"
		}
	}
	return text
}

// pidsFromMeasure lists the PIDs of an alarm from its measureDetail object and its subject text.
func pidsFromMeasure(subject string, measure []byte) []string {
	return alarmtimeline.ExtractPIDs(subject, measure)
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// formatSpan writes a number of seconds as "45 s", "3 min 12 s", "2 h 5 min".
func formatSpan(s int64) string {
	switch {
	case s < 60:
		return strconv.FormatInt(s, 10) + " s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + " min " + strconv.FormatInt(s%60, 10) + " s"
	}
	return strconv.FormatInt(s/3600, 10) + " h " + strconv.FormatInt(s%3600/60, 10) + " min"
}
