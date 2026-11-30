package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/hostid"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/redundancy"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/splice"
)

// The wiring of the redundancy rebuild (docs/REDUNDANCY_DESIGN.md section 3, docs/REDUNDANCY_ROLLOUT.md). One
// RedundancyModelCache is built per process and handed to every reader of the setting "redundancy_model", so that a
// change of the setting reaches them all within its 5 s TTL, and at once in the process that serves the PUT. With the
// setting at its default (model legacy, statusAlarms, spliceMonitor and catalogueV2 off) every reader below answers
// "legacy" or false and nothing of the rebuild runs: no new request to a device, no new alarm, no new path version.

// catalogueRefresh is how often the switch alarm.UseCatalogueV2 follows the setting.
const catalogueRefresh = 5 * time.Second

// spliceReadPerTick is the most DpiStatus reads of one device per 30 s (the code default of 20 is too high for a
// device that is also asked for everything else: docs/DEVICE_LOAD.md section 2a).
const spliceReadPerTick = 5

// shadowKeep is how long the shadow records are kept (docs/REDUNDANCY_REBUILD.md A.4); shadowPruneEvery is how often they
// are pruned.
const (
	shadowKeep       = 7 * 24 * time.Hour
	shadowPruneEvery = time.Hour
)

// redWiring builds the hooks the engines, the Syncer and the collector loops take.
type redWiring struct {
	cache *appsettings.RedundancyModelCache
	// hosts is the one asynchronous DNS resolver of the process (internal/hostid); every correlation engine reads its table.
	hosts *hostid.Resolver
}

// newRedWiring returns the wiring over one cache. A nil store gives the defaults everywhere (the route-table test).
func newRedWiring(settings *appsettings.Store) *redWiring {
	return &redWiring{cache: &appsettings.RedundancyModelCache{Store: settings, TTL: appsettings.RedundancyModelCacheTTL}, hosts: &hostid.Resolver{Clock: clock.Real{}}}
}

// Model is the model in force: legacy, shadow or groups.
func (w *redWiring) Model() func(ctx context.Context) string { return w.cache.Model }

// Facts is path.Store.Facts and incident.Engine.Facts: the facts loader of the redundancy engine, so that the state
// a served path shows and the state the alarms are raised from come from one implementation.
func (w *redWiring) Facts() path.FactsFunc {
	return func(ctx context.Context, q path.Queryer, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupFacts, error) {
		return redundancy.LoadGroupFacts(ctx, q, groups, now)
	}
}

// Syncer sets the model on the service Syncer.
func (w *redWiring) Syncer(s *service.Syncer) *service.Syncer {
	s.Model = w.Model()
	s.ProgrammeSplitOff = func(ctx context.Context) bool { return w.cache.Get(ctx).ProgrammeSplitOff }
	s.FallbackNamesOff = func(ctx context.Context) bool { return w.cache.Get(ctx).FallbackNamesOff }
	return s
}

// Correlation sets the model on the correlation engine.
func (w *redWiring) Correlation(e *correlation.Engine) *correlation.Engine {
	e.Model = w.Model()
	e.NameJoinOff = func(ctx context.Context) bool { return w.cache.Get(ctx).PairNameJoinOff }
	e.HostFormsOff = func(ctx context.Context) bool { return w.cache.Get(ctx).HostFormsOff }
	e.ProgrammeSplitOff = func(ctx context.Context) bool { return w.cache.Get(ctx).ProgrammeSplitOff }
	e.FallbackNamesOff = func(ctx context.Context) bool { return w.cache.Get(ctx).FallbackNamesOff }
	e.GenericNameJoinOff = func(ctx context.Context) bool { return w.cache.Get(ctx).GenericNameJoinOff }
	e.Hosts = w.hosts
	w.hosts.OnChange = e.Trigger // a DNS answer that changed is a reason to run again
	return e
}

// PathStore sets the model and the facts loader on a path store. Every path.Store of the process goes through here.
func (w *redWiring) PathStore(s *path.Store) *path.Store {
	s.Model = w.Model()
	s.Facts = w.Facts()
	return s
}

// Redundancy sets the model on the redundancy engine. Its Splice hook stays nil: it then reads splice.LoadForServices,
// which is empty while the splice monitor is off.
func (w *redWiring) Redundancy(e *redundancy.Engine) *redundancy.Engine {
	e.Model = w.Model()
	return e
}

// Incident sets the model, the facts loader and the current path on the incident engine.
func (w *redWiring) Incident(e *incident.Engine, ps *path.Store) *incident.Engine {
	e.Model = w.Model()
	e.Facts = w.Facts()
	if ps != nil {
		e.PathCurrent = ps.Current
	}
	return e
}

// StatusAlarms is monitor.AlarmLoops.StatusAlarms (the setting statusAlarms, read at most every 5 s from the cache).
func (w *redWiring) StatusAlarms() func(ctx context.Context) bool {
	return func(ctx context.Context) bool { return w.cache.Get(ctx).StatusAlarms }
}

// SpliceEnabled is splice.Loops.Enabled (the setting spliceMonitor). It has no context: a short one bounds the read.
func (w *redWiring) SpliceEnabled() func() bool {
	return func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return w.cache.Get(ctx).SpliceMonitor
	}
}

// applyCatalogue sets alarm.UseCatalogueV2 from the setting.
func (w *redWiring) applyCatalogue(ctx context.Context) {
	alarm.UseCatalogueV2.Store(w.cache.Get(ctx).CatalogueV2)
}

// RunCatalogue keeps alarm.UseCatalogueV2 equal to the setting catalogueV2 until ctx ends. It sets it once before it
// returns to the caller's loop, so that the first alarm of a process is classified by the setting in force.
func (w *redWiring) RunCatalogue(ctx context.Context) {
	w.applyCatalogue(ctx)
	t := time.NewTicker(catalogueRefresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.applyCatalogue(ctx)
		}
	}
}

// notLegacy wraps the loops of a factory so that they do nothing while the model is legacy: the fast redundancy state
// loop is the one that must not send a request to a device before the owner switches to shadow or groups.
func (w *redWiring) notLegacy(f collector.LoopFactory) collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		loops := f(t)
		for i := range loops {
			run := loops[i].Run
			loops[i].Run = func(ctx context.Context) error {
				if w.cache.Model(ctx) == appsettings.ModelLegacy {
					return nil
				}
				return run(ctx)
			}
		}
		return loops
	}
}

// StateLoops is the 30 s redundancy state loop of every enabled device (redstore.Loops). It writes only redundancy_leg
// state, and only while the model is shadow or groups. trigger starts a discovery of a device (discovery.Service.Trigger
// with delay 0); nil means none.
func (w *redWiring) StateLoops(pool *pgxpool.Pool, clients *monitor.ClientPool, trigger func(vdcmID string), log *slog.Logger) collector.LoopFactory {
	return w.notLegacy(w.StateLoopsOf(pool, clients, trigger, nil, log).Factory())
}

// StateLoopsOf is the loop of StateLoops itself, for the caller that also wants to run it by hand (StateNow). onChange
// is called after a run stored a changed active flag of a device (the carrying leg moved): the wiring starts the path
// engine with it, so that the stored path follows within seconds; nil means none.
func (w *redWiring) StateLoopsOf(pool *pgxpool.Pool, clients *monitor.ClientPool, trigger, onChange func(vdcmID string), log *slog.Logger) *redstore.Loops {
	return &redstore.Loops{
		Store: &redstore.Store{Pool: pool, Clock: clock.Real{}},
		Reader: func(ctx context.Context, vdcmID string) (redstore.Reader, error) {
			c, err := clients.Client(ctx, vdcmID)
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		Every:    func(ctx context.Context) time.Duration { return w.cache.Get(ctx).FastEvery() },
		Trigger:  trigger,
		OnChange: onChange,
		Log:      log,
	}
}

// StateNow reads the redundancy state of one device and stores it now, outside the period (redstore.Loops.RunNow), for
// the code that has just switched the device by hand. It does nothing while the model is legacy, as the loop does, and
// returns whether a stored flag changed.
func (w *redWiring) StateNow(l *redstore.Loops) func(ctx context.Context, vdcmID string) bool {
	return func(ctx context.Context, vdcmID string) bool {
		if w.cache.Model(ctx) == appsettings.ModelLegacy {
			return false
		}
		changed, _ := l.RunNow(ctx, vdcmID)
		return changed
	}
}

// SpliceLoops is the splice monitor (splice.Loops): discovery of the splice channels and the DpiStatus poll, both
// gated on the setting spliceMonitor on every tick.
func (w *redWiring) SpliceLoops(pool *pgxpool.Pool, clients *monitor.ClientPool, log *slog.Logger) collector.LoopFactory {
	l := &splice.Loops{
		Q: pool,
		Reader: func(ctx context.Context, vdcmID string) (splice.Reader, error) {
			c, err := clients.Client(ctx, vdcmID)
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		Enabled: w.SpliceEnabled(),
		PerTick: spliceReadPerTick,
		Clock:   clock.Real{},
		Log:     log,
	}
	return l.Factory()
}

// pruneShadowOnce deletes the shadow records older than shadowKeep and returns how many. On an empty table (the model
// was never shadow) it deletes nothing.
func pruneShadowOnce(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) int {
	n, err := redstore.PruneShadow(ctx, pool, shadowKeep)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("pruning the redundancy shadow records", "error", err.Error())
		}
		return 0
	}
	if n > 0 {
		log.Info("pruned redundancy shadow records", "count", n)
	}
	return n
}

// RunShadowPrune prunes the shadow records every hour until ctx ends (the engine role writes them, so it prunes them).
func RunShadowPrune(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) {
	t := time.NewTicker(shadowPruneEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pruneShadowOnce(ctx, pool, log)
		}
	}
}
