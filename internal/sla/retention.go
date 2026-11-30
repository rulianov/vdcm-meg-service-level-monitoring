package sla

import (
	"context"

	"vdcm-monitor/internal/retention"
)

// The retention package registers the policies of the tables it knows
// (state_interval, kpi_daily). The per-vDCM roll-up is this package's own, so
// it registers its policy here, with the same period as kpi_daily.
//
// sla_coverage has no age policy on purpose. It holds one row per stretch the
// monitor was running (a new row only after a stop), so it stays tiny, and
// its first row is the origin: the time from which availability exists. Aging
// it out would move the origin forward and hide roll-ups that are still kept.
// A purge of everything does remove it (internal/retention purge_tables.go),
// which is the right reset: the history starts again.
func init() {
	retention.Register(retention.Policy{
		Key: "kpi_vdcm_daily", Group: "history", Title: "Daily KPIs per device",
		Description: "Availability and outage figures per device and day, behind the device availability report.",
		DefaultDays: 1825, MinDays: 30,
		Purge: func(ctx context.Context, env retention.Env) (retention.Batch, error) {
			return retention.DeleteOldRows(ctx, env, "kpi_vdcm_daily", "day", "")
		},
	})
}
