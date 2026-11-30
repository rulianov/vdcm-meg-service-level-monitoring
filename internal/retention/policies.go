package retention

import "context"

// The policies of the data this package's neighbours own that have no
// registering package of their own: alarms and incidents, service paths, the
// health timeline, KPIs, alarm-settings audits and mask hits. Notification
// logs and reports register theirs from their own packages.
func init() {
	Register(Policy{
		Key: "alarm_history", Group: "alarms", Title: "Alarm history",
		Description: "Cleared alarms and their events. Open alarms are never removed.",
		DefaultDays: 395, MinDays: 7, Purge: purgeAlarmHistory,
	})
	Register(Policy{
		Key: "incidents", Group: "alarms", Title: "Resolved incidents",
		Description: "Incidents that have been resolved, with their service impact.",
		DefaultDays: 395, MinDays: 7,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			return DeleteOldRows(ctx, env, "incident", "resolved_at", "state = 'resolved'")
		},
	})
	Register(Policy{
		Key: "service_path_versions", Group: "services", Title: "Service path versions",
		Description: "Superseded versions of the signal path of a service. The current version, and the one that was valid at the cut-off, are always kept.",
		DefaultDays: 180, MinDays: 7, Purge: purgePathVersions,
	})
	Register(Policy{
		Key: "service_health_history", Group: "history", Title: "Service and device health history",
		Description: "Closed health intervals behind the timelines. The interval that is still open is always kept.",
		DefaultDays: 395, MinDays: 7,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			return DeleteOldRows(ctx, env, "state_interval", "to_at", "to_at IS NOT NULL")
		},
	})
	Register(Policy{
		Key: "timeline_events", Group: "history", Title: "Timeline events",
		Description: "Failovers, configuration changes, acknowledgements, device up and down, and the other events on the timelines.",
		DefaultDays: 395, MinDays: 7,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			return DeleteOldRows(ctx, env, "event", "at", "")
		},
	})
	Register(Policy{
		Key: "kpi_daily", Group: "history", Title: "Daily KPIs",
		Description: "Availability and outage figures per service and day, behind the reports.",
		DefaultDays: 1825, MinDays: 30,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			return DeleteOldRows(ctx, env, "kpi_daily", "day", "")
		},
	})
	Register(Policy{
		Key: "alarm_settings_audit", Group: "audit", Title: "Alarm-settings audit results",
		Description: "Audit runs and findings of devices that have not been audited since. The latest result of a device that is audited regularly is rewritten each time and never ages out.",
		DefaultDays: 90, MinDays: 7, Purge: purgeAudits,
	})
	Register(Policy{
		Key: "alarm_mask_hits", Group: "alarms", Title: "Alarm mask hit history",
		Description: "Suppressed observations per mask and day. The running total on each mask is kept.",
		DefaultDays: 180, MinDays: 7,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			return DeleteOldRows(ctx, env, "alarm_mask_hit_daily", "day", "")
		},
	})
	RegisterPartitioned("audit_log", "alarm_event", "event", "state_interval", "notification_delivery")
}

// purgeAlarmHistory deletes cleared alarms that were cleared before the
// cutoff, and their events, a batch of alarms at a time.
func purgeAlarmHistory(ctx context.Context, env Env) (Batch, error) {
	rows, err := env.DB.Query(ctx, `SELECT id::text FROM alarm WHERE state = 'cleared' AND cleared_at < $1 ORDER BY cleared_at LIMIT $2`,
		env.Cutoff, env.Limit)
	if err != nil {
		return Batch{}, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return Batch{}, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Batch{}, err
	}
	var deleted int64
	if len(ids) > 0 {
		tag, err := env.DB.Exec(ctx, `DELETE FROM alarm_event WHERE alarm_id = ANY($1::text[]::uuid[])`, ids)
		if err != nil {
			return Batch{}, err
		}
		deleted += tag.RowsAffected()
		tag, err = env.DB.Exec(ctx, `DELETE FROM alarm WHERE id = ANY($1::text[]::uuid[]) AND state = 'cleared'`, ids)
		if err != nil {
			return Batch{}, err
		}
		deleted += tag.RowsAffected()
	}
	b := Batch{Deleted: deleted, More: len(ids) >= env.Limit}
	if !b.More {
		if _, err := DropEmptyPartitionsBefore(ctx, env.DB, "alarm_event", env.Cutoff); err != nil {
			return b, err
		}
	}
	return b, nil
}

// purgePathVersions deletes the superseded versions of service paths computed
// before the cutoff. Per service it keeps the newest version, and the newest
// one computed at or before the cutoff, which is the one a read "as of" the
// cutoff needs.
func purgePathVersions(ctx context.Context, env Env) (Batch, error) {
	n, err := deleteBatch(ctx, env.DB, "service_path",
		`computed_at < $1 AND version < (SELECT max(v.version) FROM service_path v WHERE v.service_id = service_path.service_id AND v.computed_at <= $1)`,
		env.Limit, nil, env.Cutoff)
	return Batch{Deleted: n, More: n >= int64(env.Limit)}, err
}

// purgeAudits deletes audit runs and findings that are older than the cutoff.
func purgeAudits(ctx context.Context, env Env) (Batch, error) {
	b, err := DeleteOldRows(ctx, env, "alarm_settings_audit_run", "attempted_at", "")
	if err != nil || b.More {
		return b, err
	}
	b2, err := DeleteOldRows(ctx, env, "alarm_settings_audit", "checked_at", "")
	b2.Deleted += b.Deleted
	return b2, err
}
