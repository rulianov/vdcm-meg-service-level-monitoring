package main

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/alarmpolicy"
	"vdcm-monitor/internal/platform/clock"
)

// alarmPolicyOverrides is the cache of the operator's alarm policy overrides that the ingestion and the
// lifecycle consult, and the params source with the override timings laid over the class policy.
func alarmPolicyOverrides(pool *pgxpool.Pool, classes alarm.ParamSource) (*alarm.PGOverrides, alarm.ParamSource) {
	ov := &alarm.PGOverrides{Pool: pool, Clock: clock.Real{}}
	return ov, alarm.OverrideParams{Inner: classes, Overrides: ov}
}

// mountAlarmPolicy registers /api/v1/alarm-policy/alarms (editable overrides, M5-08).
func mountAlarmPolicy(mux *http.ServeMux, pool *pgxpool.Pool, auth alarmpolicy.Authorizer, log *slog.Logger) {
	svc := &alarmpolicy.Service{Pool: pool, Clock: clock.Real{}, Params: &alarm.PGParams{Pool: pool, Clock: clock.Real{}}}
	(&alarmpolicy.Handlers{Service: svc, Auth: auth, Log: log}).Register(mux)
}
