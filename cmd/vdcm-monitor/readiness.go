package main

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/readiness"
	"vdcm-monitor/internal/thumb"
)

// mountReadiness registers the monitoring-readiness routes of a vDCM: what the monitor needs
// switched on (alarms, thumbnails, metrics exposure), the live check and the switch-on. The writes
// go through the alarm-settings audit service (privileged credential only); this wiring adds the
// audit log and the two things that must follow a switch-on in this process: the thumbnail service
// forgets what it remembered about the device's thumbnail switch (five minutes otherwise), and the
// device is discovered again when the collector role runs here.
func mountReadiness(mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, thumbs *thumb.Service, d apiDeps, log *slog.Logger) {
	if d.keys == nil || d.audit == nil {
		return // no master key: no credentials can be decrypted, so there is nothing to switch on with
	}
	svc := &readiness.Service{
		Audit: d.audit, Registry: d.regStore, Log: log,
		Probe:  monitor.NewMetricsProbe(pool, d.regStore, d.keys, log),
		Record: authSvc.Audit,
		OnChange: func(vdcmID string, items []readiness.Item) {
			for _, it := range items {
				if it == readiness.ItemThumbnails && thumbs != nil {
					thumbs.InvalidateDevice(vdcmID)
				}
			}
			if d.disc != nil {
				d.disc.Trigger(vdcmID, 0)
			}
		},
	}
	(&readiness.Handlers{Service: svc, Auth: authSvc}).Register(mux)
}
