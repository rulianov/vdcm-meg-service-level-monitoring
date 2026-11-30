package scrape

import (
	"context"
	"errors"
	"time"
)

// Intervals of the two scrape loops (docs/ARCHITECTURE.md §5.2). The
// supervisor owns the scheduling; the loop timeout is the scraper's own.
const (
	ServiceInterval = 15 * time.Second
	HostInterval    = 30 * time.Second
)

// LoopConfig describes the scrape loops of one vDCM.
type LoopConfig struct {
	VDCMID string
	// Host is the management address (IP or name, no port).
	Host string
	// ServicePort and HostPort default to 9123 and 9103 when zero.
	ServicePort int
	HostPort    int

	Scraper *Scraper
	// Differ is shared by all vDCMs of the process; its state is keyed by
	// vDCM ID and source.
	Differ *Differ
	Sink   Sink
	// Keep, if set, names the families the drop list would remove that are stored all the same (reduce.go). It is asked
	// on every scrape, so the answer may change while the process runs.
	Keep func(family string) bool
}

// Loop turns a LoopConfig into run functions that the collector supervisor
// can schedule. It does not import the collector: wrap the closures in a
// collector.Loop with the Name "svc_metrics" or "host_metrics", the class
// collector.ClassSvcMetrics or ClassHostMetrics, and the interval constants
// of this package.
type Loop struct{ cfg LoopConfig }

// NewLoop returns a Loop.
func NewLoop(cfg LoopConfig) *Loop { return &Loop{cfg: cfg} }

// ServiceRun scrapes the service endpoint once and publishes the result.
func (l *Loop) ServiceRun() func(ctx context.Context) error {
	return func(ctx context.Context) error {
		snap, err := l.cfg.Scraper.ScrapeService(ctx, l.cfg.Host, l.cfg.ServicePort)
		return l.publish(snap, err)
	}
}

// HostRun scrapes the host endpoint once and publishes the result.
func (l *Loop) HostRun() func(ctx context.Context) error {
	return func(ctx context.Context) error {
		snap, err := l.cfg.Scraper.ScrapeHost(ctx, l.cfg.Host, l.cfg.HostPort)
		return l.publish(snap, err)
	}
}

// publish runs Extract, Diff and the sink calls for one snapshot. A failed
// scrape returns the scraper's typed error and leaves the Differ untouched,
// so a transient failure does not report every fact as removed.
func (l *Loop) publish(snap *Snapshot, err error) error {
	if err != nil {
		return err
	}
	if snap == nil {
		return errors.New("scrape: nil snapshot")
	}
	obs, full := l.cfg.Differ.Diff(l.cfg.VDCMID, snap.Source, Extract(snap))
	if len(obs) > 0 || full {
		l.cfg.Sink.Observations(l.cfg.VDCMID, obs, full)
	}
	l.cfg.Sink.Samples(l.cfg.VDCMID, ReduceKeeping(snap, l.cfg.VDCMID, l.cfg.Keep))
	return nil
}
