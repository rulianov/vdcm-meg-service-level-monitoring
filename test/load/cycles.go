//go:build load

package load

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/retention"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/sla"
)

// Loops builds the periodic loop bodies of the engine role the way cmd/vdcm-monitor wires them.
type Loops struct {
	Health      *service.HealthUpdater
	Incident    *incident.Engine
	Correlation *correlation.Engine
	Paths       *path.Store
	SLA         *sla.Job
	Retention   *retention.Job
}

// NewLoops wires the loops against one pool.
func NewLoops(pool *pgxpool.Pool) *Loops {
	clk := clock.Real{}
	calc := &sla.Calculator{Store: &sla.Store{Pool: pool}, Clock: clk, Maint: sla.PGMaintenance{Store: &maintenance.Store{Pool: pool}}}
	l := &Loops{
		Health:      &service.HealthUpdater{Pool: pool, Clock: clk, Maintenance: (&maintenance.Store{Pool: pool}).CoveredServices},
		Correlation: &correlation.Engine{Pool: pool, Clock: clk},
		Paths:       &path.Store{Pool: pool, Clock: clk},
		SLA:         &sla.Job{Calc: calc, Clock: clk},
		Retention:   &retention.Job{Pool: pool, Clock: clk},
	}
	l.SLA.Housekeeping(context.Background()) //nolint:errcheck
	l.Health.AfterRefresh = l.SLA.Beat
	l.Incident = &incident.Engine{Pool: pool, Clock: clk, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk, Params: &alarm.PGParams{Pool: pool, Clock: clk}}}
	return l
}

// DiscoveryCycles are the per-vDCM steady-state costs: a rediscovery that finds nothing changed (Applier.Apply
// followed by Syncer.Sync), rotating over the vDCMs. Production runs one per vDCM every 5 minutes.
func DiscoveryCycles(pool *pgxpool.Pool, top *Topology) []Cycle {
	clk := clock.Real{}
	app := &discovery.Applier{Pool: pool, Clock: clk}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	var mu sync.Mutex
	next := 0
	pickDev := func() *Device {
		mu.Lock()
		defer mu.Unlock()
		d := top.Devices[(next*37)%len(top.Devices)]
		next++
		return d
	}
	info := func(d *Device) *vdcm.DeviceInfo {
		return &vdcm.DeviceInfo{Name: d.Name, Version: "V26.01.02", Interfaces: []vdcm.Interface{{Name: "Data1", Addrs: []string{d.Data}, Kind: vdcm.InterfaceData}}}
	}
	return []Cycle{
		{"discovery_apply_unchanged", 5 * time.Minute, func(ctx context.Context) error {
			d := pickDev()
			_, err := app.Apply(ctx, d.ID, d.Inv, info(d))
			return err
		}},
		{"service_sync_unchanged", 5 * time.Minute, func(ctx context.Context) error {
			_, err := syn.Sync(ctx, pickDev().ID)
			return err
		}},
	}
}

// Cycles lists the loops with their production intervals. incident_cycle reuses one engine (the protected-flag
// refresh runs every 15 s inside it); incident_cycle_with_protected builds a fresh engine each time so that every
// pass includes the protected refresh.
func (l *Loops) Cycles(pool *pgxpool.Pool) []Cycle {
	clk := clock.Real{}
	return []Cycle{
		{"health_refresh", 5 * time.Second, func(ctx context.Context) error { _, err := l.Health.Refresh(ctx); return err }},
		{"incident_cycle", 3 * time.Second, func(ctx context.Context) error { _, err := l.Incident.Cycle(ctx); return err }},
		{"incident_cycle+protected", 15 * time.Second, func(ctx context.Context) error {
			e := &incident.Engine{Pool: pool, Clock: clk, Lifecycle: l.Incident.Lifecycle}
			_, err := e.Cycle(ctx)
			return err
		}},
		{"correlation_idle", correlation.DefaultInterval, func(ctx context.Context) error { _, err := l.Correlation.RunOnce(ctx, false); return err }},
		{"correlation_compute_only", correlation.DefaultInterval, func(ctx context.Context) error { _, _, err := l.Correlation.Compute(ctx); return err }},
		{"correlation_forced", correlation.DefaultInterval, func(ctx context.Context) error { _, err := l.Correlation.RunOnce(ctx, true); return err }},
		{"path_refresh_all", path.DefaultInterval, func(ctx context.Context) error { _, err := l.Paths.Refresh(ctx, nil); return err }},
		{"sla_beat", 30 * time.Second, func(ctx context.Context) error { return l.SLA.Beat(ctx) }},
		{"sla_rollup", 10 * time.Minute, func(ctx context.Context) error { _, err := l.SLA.Rollup(ctx); return err }},
	}
}

// RunConcurrent runs every cycle on its own goroutine at its interval for `d` (a scaled interval can be given in
// speed: 1 is production speed) and returns the durations observed. It is the steady-state engine running beside
// the API.
func RunConcurrent(ctx context.Context, cycles []Cycle, d time.Duration, speed float64) []CycleStat {
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string][]time.Duration{}
	errs := map[string]int{}
	first := map[string]string{}
	end := time.Now().Add(d)
	for _, c := range cycles {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			iv := time.Duration(float64(c.Interval) / speed)
			for time.Now().Before(end) && ctx.Err() == nil {
				t0 := time.Now()
				err := c.Fn(ctx)
				el := time.Since(t0)
				mu.Lock()
				got[c.Name] = append(got[c.Name], el)
				if err != nil {
					errs[c.Name]++
					if first[c.Name] == "" {
						first[c.Name] = err.Error()
					}
				}
				mu.Unlock()
				if w := iv - el; w > 0 {
					select {
					case <-time.After(w):
					case <-ctx.Done():
					}
				}
			}
		}()
	}
	wg.Wait()
	var out []CycleStat
	for _, c := range cycles {
		x := got[c.Name]
		out = append(out, CycleStat{Name: c.Name, Interval: c.Interval, Runs: len(x), P50: Quantile(x, 0.5), P95: Quantile(x, 0.95), Max: Quantile(x, 1), Errors: errs[c.Name], FirstError: first[c.Name]})
	}
	return out
}
