package retention

import (
	"context"
	"fmt"
	"strings"
)

// The tables the purge endpoint knows. Configuration is never purged: vDCMs,
// entities, services and their members, users, rules, masks, settings,
// profiles, correlation links and overrides, notification channels and rules,
// silences and maintenance windows are not in this list and no purger may
// delete them.
//
// Every condition below uses $1 for the array of service IDs (as text) of a
// scoped purge; a purge of everything has no arguments.

const svcIDs = `$1::text[]::uuid[]`

// condPair is the condition for a scoped purge and for a purge of everything.
type condPair struct{ services, all string }

func tableCount(ctx context.Context, env PurgeEnv, table, cond string) (int64, bool, error) {
	kind, err := tableKind(ctx, env.DB, table)
	if err != nil || kind == 0 {
		return 0, false, err
	}
	var n int64
	err = env.DB.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s`, ident(table), cond), scopeArgs(env.Scope, cond)...).Scan(&n)
	return n, false, err
}

// scopeArgs returns the arguments for a condition: the service IDs as $1 when
// the condition uses them (a condition like `false` or `true` takes none).
func scopeArgs(s PurgeScope, cond string) []any {
	if s.All || !strings.Contains(cond, "$1") {
		return nil
	}
	return []any{s.ServiceIDs}
}

func (c condPair) of(s PurgeScope) string {
	if s.All {
		return c.all
	}
	return c.services
}

// tablePurger builds the purger of one table from its conditions.
func tablePurger(key, title string, order int, table string, c condPair) Purger {
	return Purger{
		Key: key, Title: title, Order: order,
		Count: func(ctx context.Context, env PurgeEnv) (int64, bool, error) {
			return tableCount(ctx, env, table, c.of(env.Scope))
		},
		Delete: func(ctx context.Context, env PurgeEnv) (Batch, error) {
			cond := c.of(env.Scope)
			n, err := deleteBatch(ctx, env.DB, table, cond, env.Limit, nil, scopeArgs(env.Scope, cond)...)
			return Batch{Deleted: n, More: n >= int64(env.Limit)}, err
		},
	}
}

// Alarms of a service are those bound to one of its member entities.
const alarmsOfServices = `SELECT id FROM alarm WHERE entity_id IN (SELECT entity_id FROM service_member WHERE service_id = ANY(` + svcIDs + `))`

// incidentsOnlyOfServices are the incidents a scoped purge deletes: those that
// concern no service outside the scope. An incident shared with a service that
// is kept stays, with its notifications, and loses only its link to the purged one.
const incidentsOnlyOfServices = `SELECT s.incident_id FROM incident_service s WHERE s.service_id = ANY(` + svcIDs + `)
	AND NOT EXISTS (SELECT 1 FROM incident_service o WHERE o.incident_id = s.incident_id AND NOT (o.service_id = ANY(` + svcIDs + `)))`

func init() {
	for _, p := range []Purger{
		// Notification rows that refer to the alarms or incidents being removed go first.
		tablePurger("notification_attempt", "Notification delivery attempts", 10, "notification_attempt", condPair{
			services: `delivery_id IN (SELECT id FROM notification_delivery WHERE incident_id IN (` + incidentsOnlyOfServices + `))`,
			all:      `true`}),
		tablePurger("notification_item", "Notification items", 11, "notification_item", condPair{
			services: `alarm_id IN (` + alarmsOfServices + `)`, all: `true`}),
		tablePurger("notification_alarm_state", "Notification alarm state", 12, "notification_alarm_state", condPair{
			services: `alarm_id IN (` + alarmsOfServices + `)`, all: `true`}),
		tablePurger("notification_delivery", "Notification delivery log", 13, "notification_delivery", condPair{
			services: `incident_id IN (` + incidentsOnlyOfServices + `)`, all: `true`}),

		tablePurger("alarm_event", "Alarm events", 20, "alarm_event", condPair{
			services: `alarm_id IN (` + alarmsOfServices + `)`, all: `true`}),
		tablePurger("alarm", "Alarms (open and cleared)", 30, "alarm", condPair{
			services: `entity_id IN (SELECT entity_id FROM service_member WHERE service_id = ANY(` + svcIDs + `))`, all: `true`}),
		tablePurger("incident", "Incidents", 40, "incident", condPair{
			services: `id IN (` + incidentsOnlyOfServices + `)`,
			all:      `true`}),
		// Links of the incidents that were just deleted went with them (cascade); what is left are the links of
		// incidents shared with services that are kept.
		tablePurger("incident_service", "Incident to service links", 41, "incident_service", condPair{
			services: `service_id = ANY(` + svcIDs + `) AND incident_id NOT IN (` + incidentsOnlyOfServices + `)`, all: `true`}),

		tablePurger("service_path", "Service path versions (all but the current)", 50, "service_path", condPair{
			services: `service_id = ANY(` + svcIDs + `) AND version < (SELECT max(v.version) FROM service_path v WHERE v.service_id = service_path.service_id)`,
			all:      `version < (SELECT max(v.version) FROM service_path v WHERE v.service_id = service_path.service_id)`}),

		tablePurger("state_interval", "Health history (closed intervals)", 60, "state_interval", condPair{
			services: `subject_type = 'service' AND subject_id = ANY(` + svcIDs + `) AND to_at IS NOT NULL`,
			all:      `to_at IS NOT NULL`}),
		tablePurger("event", "Timeline events", 61, "event", condPair{
			services: `service_id = ANY(` + svcIDs + `)`, all: `true`}),
		tablePurger("kpi_daily", "Daily KPIs", 62, "kpi_daily", condPair{
			services: `service_id = ANY(` + svcIDs + `)`, all: `true`}),
		// Derived per-vDCM figures and results that belong to no service: only a purge of everything removes them.
		tablePurger("kpi_vdcm_daily", "Daily KPIs per device", 63, "kpi_vdcm_daily", condPair{services: `false`, all: `true`}),
		tablePurger("sla_coverage", "Monitoring coverage records", 64, "sla_coverage", condPair{services: `false`, all: `true`}),
		tablePurger("alarm_settings_audit_run", "Alarm-settings audit runs", 70, "alarm_settings_audit_run", condPair{services: `false`, all: `true`}),
		tablePurger("alarm_settings_audit", "Alarm-settings audit findings", 71, "alarm_settings_audit", condPair{services: `false`, all: `true`}),
	} {
		RegisterPurger(p)
	}
}
