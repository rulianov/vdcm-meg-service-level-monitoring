package monitor

import (
	"context"
	"log/slog"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// StateInterval is how often the monitor-origin alarms of a vDCM are
// evaluated. A condition must hold for alarm.RaiseObservations evaluations in
// a row, so a reachability alarm appears 10 to 20 seconds after the loss.
const StateInterval = 10 * time.Second

// staleIntervals is the number of scrape intervals without a successful scrape
// after which a metrics endpoint is stale (docs/ARCHITECTURE.md §8.5: no fresh
// observation for three poll intervals).
const staleIntervals = 3

// Keys of the monitor-origin alarms, below alarm.MonitorPrefix.
const (
	keyUnreachable = "vdcm_unreachable"
	keyAuthFailed  = "vdcm_auth_failed"
	keyTLSChanged  = "vdcm_tls_changed"
	keyNotReady    = "vdcm_not_ready"
	keyStale       = "metrics_stale|"
	keyDiscovery   = "discovery_partial"
)

// Alarm categories of the monitor-origin alarms. Only vdcm_not_ready is
// "equipment" (it makes the vDCM ALARM); the others describe how well the
// monitor can see the vDCM and never put a service in ALARM by themselves.
const (
	CategoryReachability alarm.Category = "reachability"
	CategoryDiscovery    alarm.Category = "discovery"
)

// ReachFunc returns the published reachability per interface class of a
// vDCM; collector.Supervisor.Reachability has this shape.
type ReachFunc func(targetID string) map[string]collector.ClassStatus

// StateLoops raises and clears the monitor-origin alarms of every vDCM:
// vdcm_unreachable, vdcm_auth_failed, vdcm_tls_changed, vdcm_not_ready,
// metrics_stale (per endpoint) and discovery_partial. They are derived from
// what the process already knows (the supervisor's reachability, the /State
// probe, the scrape results and the discovery result) and go through
// alarm.Monitor like the status-derived alarms, with origin 'monitor'.
//
// Not implemented: node_operational_failure and app_operational_failure need
// the Node/Status and App status REST polls, which no loop makes yet (the
// device's own "Device Operational Failure" and "App Not Operational" alarms
// are ingested as device alarms); adapter_mismatch needs the REST loops to
// keep their last typed error.
type StateLoops struct {
	Observed *Observed
	Alarms   *alarm.Monitor
	// Reach is set once the supervisor exists (collector.New needs this
	// type's Factory first). While it is nil the reachability alarms are left
	// as they are.
	Reach ReachFunc
	Clock clock.Clock
	Log   *slog.Logger
}

func (s *StateLoops) clock() clock.Clock {
	if s.Clock != nil {
		return s.Clock
	}
	return clock.Real{}
}

// Factory returns the loop of one vDCM. It has no interface class: its own
// result says nothing about the vDCM's reachability.
func (s *StateLoops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		return []collector.Loop{{
			Name: "monitor_state", Interval: StateInterval, Timeout: 8 * time.Second,
			Run: func(ctx context.Context) error {
				desired, keep := s.conditions(t.ID)
				_, err := s.Alarms.Reconcile(ctx, t.ID, alarm.Scope{Prefix: alarm.MonitorPrefix, Source: "rule", Keep: keep}, desired)
				if err != nil && ctx.Err() == nil {
					// A database problem is not a vDCM problem: log it, and do
					// not let it back the loop off.
					s.log().Warn("evaluating monitor alarms", "vdcm", t.ID, "error", err.Error())
				}
				return nil
			},
		}}
	}
}

func (s *StateLoops) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// conditions returns the monitor-origin conditions that hold for a vDCM now,
// and the key prefixes whose state cannot be told yet.
func (s *StateLoops) conditions(id string) (desired []alarm.Condition, keep []string) {
	var reach map[string]collector.ClassStatus
	if s.Reach != nil {
		reach = s.Reach(id)
	}
	return monitorConditions(s.clock().Now(), reach, s.Observed.view(id), s.Reach != nil)
}

// monitorConditions is the pure core of StateLoops.conditions. haveReach is
// false when no reachability source is wired.
func monitorConditions(now time.Time, reach map[string]collector.ClassStatus, v view, haveReach bool) (desired []alarm.Condition, keep []string) {
	// Reachability of the REST interface decides which of three alarms holds.
	rest := reach[collector.ClassREST]
	switch {
	case !haveReach || rest.State == "" || rest.State == collector.StateUnknown:
		keep = append(keep, keyUnreachable, keyAuthFailed, keyTLSChanged)
	case rest.State == collector.StateDown:
		// Partial outage (REST down, metrics answering) is a warning: the
		// service states are still known.
		sev := alarm.SevCritical
		if reach[collector.ClassSvcMetrics].State == collector.StateUp {
			sev = alarm.SevWarning
		}
		desired = append(desired, alarm.Condition{Key: keyUnreachable, Name: "vdcm_unreachable", Severity: sev,
			Category: CategoryReachability, Subject: "REST interface not answering",
			Detail: map[string]any{"interface": "rest", "since": rest.Since,
				"serviceMetrics": string(reach[collector.ClassSvcMetrics].State), "hostMetrics": string(reach[collector.ClassHostMetrics].State)}})
	case rest.State == collector.StateAuthFailed:
		desired = append(desired, alarm.Condition{Key: keyAuthFailed, Name: "vdcm_auth_failed", Severity: alarm.SevMajor,
			Category: CategoryReachability, Subject: "REST credentials rejected",
			Detail: map[string]any{"interface": "rest", "since": rest.Since}})
	case rest.State == collector.StateTLSError:
		desired = append(desired, alarm.Condition{Key: keyTLSChanged, Name: "vdcm_tls_changed", Severity: alarm.SevMajor,
			Category: CategoryReachability, Subject: "REST certificate does not match the pinned fingerprint or trusted CA",
			Detail: map[string]any{"interface": "rest", "since": rest.Since}})
	}

	// /State answered with something other than Ready.
	switch {
	case !v.appKnown:
		keep = append(keep, keyNotReady)
	case v.appState != "" && v.appState != "Ready":
		desired = append(desired, alarm.Condition{Key: keyNotReady, Name: "vdcm_not_ready", Severity: alarm.SevMajor,
			Category: alarm.CatEquipment, Subject: "application state " + v.appState,
			Detail: map[string]any{"appState": v.appState}})
	}

	// A metrics endpoint that has produced no good scrape for three intervals.
	for _, e := range []struct {
		src      scrape.Source
		name     string
		interval time.Duration
		port     string
	}{
		{scrape.SourceService, "service metrics", scrape.ServiceInterval, ":9123"},
		{scrape.SourceHost, "host metrics", scrape.HostInterval, ":9103"},
	} {
		st := v.scrapes[e.src]
		since := st.lastOK
		if since.Before(v.started) {
			since = v.started
		}
		key := keyStale + string(e.src)
		if now.Sub(since) <= staleIntervals*e.interval {
			if st.lastOK.IsZero() {
				keep = append(keep, key) // not seen yet since start-up: neither fresh nor stale
			}
			continue
		}
		detail := map[string]any{"endpoint": string(e.src), "lastError": st.lastErr}
		if !st.lastOK.IsZero() {
			detail["lastSuccess"] = st.lastOK
		}
		desired = append(desired, alarm.Condition{Key: key, Name: "metrics_stale", Severity: alarm.SevWarning,
			Category: CategoryReachability, Subject: e.name + " (" + e.port + ") not updated for " + now.Sub(since).Round(time.Second).String(),
			Detail: detail})
	}

	// The last discovery could not read everything.
	switch {
	case !v.discoveryKnown:
		keep = append(keep, keyDiscovery)
	case v.discoveryPartial:
		w := v.warnings
		if len(w) > 10 {
			w = w[:10]
		}
		desired = append(desired, alarm.Condition{Key: keyDiscovery, Name: "discovery_partial", Severity: alarm.SevWarning,
			Category: CategoryDiscovery, Subject: "inventory could only be read in part",
			Detail: map[string]any{"warnings": w}, RefreshDetail: true})
	}
	return desired, keep
}
