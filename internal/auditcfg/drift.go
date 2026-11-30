package auditcfg

import (
	"context"
	"encoding/json"
	"fmt"

	"vdcm-monitor/internal/alarm"
)

// The drift alarm is a monitor-origin alarm (docs/ARCHITECTURE.md §5.12:
// "3 required alarms disabled", severity warning, on the vDCM). It goes
// through alarm.Monitor like every other alarm the monitor raises itself, in a
// scope of its own: the monitor_state loop reconciles the "mon|" scope and
// would clear an alarm it does not know, so the drift alarm must not live there.
const (
	// DriftPrefix is the identity prefix of the alarms this package raises.
	DriftPrefix = "audit|"
	// DriftKey is the identity of the drift alarm below the prefix.
	DriftKey = "alarm_settings_drift"
	// DriftAlarmName is the alarm name.
	DriftAlarmName = "alarm_settings_drift"
	// CategoryConfig is the category of the drift alarm: it says something
	// about the configuration of the vDCM, never that a service is down.
	CategoryConfig alarm.Category = "config"
)

// maxDriftDetail bounds the drifted alarms listed in the alarm's detail.
const maxDriftDetail = 50

// MonitorDrift raises and clears the drift alarm through alarm.Monitor.
type MonitorDrift struct {
	Alarms *alarm.Monitor
}

var _ DriftAlarms = (*MonitorDrift)(nil)

// Raise makes sure the drift alarm is open and says how many alarms drifted.
func (m *MonitorDrift) Raise(ctx context.Context, vdcmID string, d Drift) error {
	list := make([]map[string]any, 0, len(d.Findings))
	for i, f := range d.Findings {
		if i == maxDriftDetail {
			break
		}
		list = append(list, map[string]any{"scope": f.Scope, "alarmId": f.AlarmID, "name": f.Name, "status": f.Status})
	}
	detail := map[string]any{"profile": d.ProfileName, "drifted": d.Drifted, "required": d.Required, "alarms": list}
	c := alarm.Condition{Key: DriftKey, Name: DriftAlarmName, Severity: alarm.SevWarning, Category: CategoryConfig,
		Subject: d.Message(), Detail: detail}
	if err := m.reconcile(ctx, vdcmID, []alarm.Condition{c}); err != nil {
		return err
	}
	// Reconcile leaves a live alarm as it is; the number in its text and the
	// list of alarms must follow the latest audit.
	b, _ := json.Marshal(detail)
	_, err := m.Alarms.Pool.Exec(ctx, `UPDATE alarm SET subject=$3, detail=$4::jsonb, updated_at=$5
		WHERE vdcm_id::text=$1 AND origin='monitor' AND identity_key=$2 AND state<>'cleared' AND (subject<>$3 OR detail<>$4::jsonb)`,
		vdcmID, DriftPrefix+DriftKey, d.Message(), string(b), m.Alarms.Clock.Now())
	return err
}

// Clear closes the drift alarm if it is open.
func (m *MonitorDrift) Clear(ctx context.Context, vdcmID string) error {
	return m.reconcile(ctx, vdcmID, nil)
}

// reconcile applies the audit's verdict. alarm.Monitor wants a condition to
// hold for RaiseObservations evaluations in a row before it raises, and to be
// absent for MissedPollsToClear before it clears, to ride out a one-scrape
// blip. An audit is one authoritative reading taken once an hour, so waiting
// for a second one would delay the alarm by an hour: the verdict is given as
// many times as the debounce asks for, in one go.
func (m *MonitorDrift) reconcile(ctx context.Context, vdcmID string, wanted []alarm.Condition) error {
	sc := alarm.Scope{Prefix: DriftPrefix, Source: "rule"}
	for i := 0; i < max(alarm.RaiseObservations, alarm.MissedPollsToClear); i++ {
		if _, err := m.Alarms.Reconcile(ctx, vdcmID, sc, wanted); err != nil {
			return fmt.Errorf("drift alarm: %w", err)
		}
	}
	return nil
}
