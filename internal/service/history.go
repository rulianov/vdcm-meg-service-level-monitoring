package service

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// The health history is the table state_interval, which Refresh maintains.
// The two functions here complete what it records for the SLA roll-up
// (internal/sla, docs/ARCHITECTURE.md §5.13). They run inside the refresh
// transaction, inside a savepoint: a failure to record the extra detail is
// logged and never stops the health update itself.

// recordPrior makes sure a service about to change state has an interval for
// the state it is leaving. A service that never changed has none (the
// interval is only written on a change), so without this its first
// transition would drop the time it spent in its first state. The interval
// starts at the later of health_since and the first coverage, because
// nothing earlier is ever used. Writes nothing when an interval exists.
func recordPrior(ctx context.Context, tx pgx.Tx, kind string, cs []change, now time.Time) error {
	if kind != "service" {
		return nil // a device has no health_since; the SLA job gives it an interval when it first sees it
	}
	return inSavepoint(ctx, tx, func(tx pgx.Tx) error {
		for _, c := range cs {
			if _, err := tx.Exec(ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at)
				SELECT 'service', s.id, $2, least(greatest(s.health_since, coalesce((SELECT min(from_at) FROM sla_coverage), $3)), $3)
				FROM service s
				WHERE s.id = $1::uuid
				  AND NOT EXISTS (SELECT 1 FROM state_interval i WHERE i.subject_type='service' AND i.subject_id=s.id)
				ON CONFLICT DO NOTHING`, c.id, c.from, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// causeAlarmSQL picks the alarm behind a change to ALARM or WARNING: the
// worst open one that explains the new state, oldest first. For a service that includes the alarms of the backup
// service's chain while it is on air with it (DerivedImpactSQL).
const causeAlarmSQL = `
SELECT a.id, a.incident_id FROM alarm a
WHERE a.state IN ('open','flapping','clearing')
  AND CASE $2::text
        WHEN 'ALARM' THEN a.category IN ` + serviceAffectingCategories + ` AND a.severity IN ('critical','major')
        ELSE a.severity <> 'info' END
  AND (CASE $1::text
         WHEN 'service' THEN a.entity_id IN (SELECT entity_id FROM service_member WHERE service_id = $3::uuid)
                             OR a.id IN (SELECT d.alarm_uuid FROM (` + DerivedImpactSQL + `) d WHERE d.service_uuid = $3::uuid)
         ELSE a.vdcm_id = $3::uuid END)
ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END, a.opened_at, a.id
LIMIT 1`

// recordTransitions completes the interval that Refresh opened for each
// change: it repairs a missing open interval (the insert of Refresh ignores a
// conflict, which a second change at the same instant would hit) and stores
// the alarm and incident that caused a change to WARNING or ALARM. It only
// touches the rows opened at now, so a repeated call writes nothing new.
func recordTransitions(ctx context.Context, tx pgx.Tx, kind string, cs []change, now time.Time) error {
	return inSavepoint(ctx, tx, func(tx pgx.Tx) error {
		for _, c := range cs {
			if _, err := tx.Exec(ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at)
				SELECT $1, $2::uuid, $3, $4
				WHERE NOT EXISTS (SELECT 1 FROM state_interval WHERE subject_type=$1 AND subject_id=$2::uuid AND to_at IS NULL)
				ON CONFLICT (subject_type, subject_id, from_at) DO UPDATE SET state=EXCLUDED.state, to_at=NULL`,
				kind, c.id, c.to, now); err != nil {
				return err
			}
			if c.to != HealthAlarm && c.to != HealthWarning {
				continue
			}
			var alarmID, incidentID *string
			err := tx.QueryRow(ctx, `SELECT id::text, incident_id::text FROM (`+causeAlarmSQL+`) x`, kind, c.to, c.id).Scan(&alarmID, &incidentID)
			if err != nil {
				if err == pgx.ErrNoRows {
					continue // for example UNKNOWN to WARNING through reachability alone
				}
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE state_interval SET cause_alarm_id=$4::uuid, cause_incident_id=$5::uuid
				WHERE subject_type=$1 AND subject_id=$2::uuid AND from_at=$3 AND cause_alarm_id IS NULL`,
				kind, c.id, now, alarmID, incidentID); err != nil {
				return err
			}
		}
		return nil
	})
}

// inSavepoint runs f in a savepoint; if f fails the savepoint is rolled back
// and the error returned, leaving the outer transaction usable.
func inSavepoint(ctx context.Context, tx pgx.Tx, f func(pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := f(sp); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}
