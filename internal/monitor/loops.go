package monitor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/discovery"
)

// Intervals of the loops registered here (docs/ARCHITECTURE.md §5.2).
const (
	LivenessInterval  = 10 * time.Second
	InventoryInterval = 5 * time.Minute
	// firstDiscoveryDelay lets a new vDCM be discovered at once instead of
	// after the first (jittered) inventory interval.
	firstDiscoveryDelay = 2 * time.Second
)

// Loops builds the collector loops of one vDCM.
type Loops struct {
	Pool      *ClientPool
	Discovery *discovery.Service
	// Observed, if set, learns the application state /State reports
	// (vdcm_not_ready).
	Observed *Observed
}

// Factory returns the collector.LoopFactory. Building the loops of a vDCM also
// schedules its first discovery, because the supervisor calls the factory
// exactly when a vDCM starts being supervised (new, re-enabled or edited).
func (l *Loops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		l.Discovery.Trigger(t.ID, firstDiscoveryDelay)
		return []collector.Loop{
			{
				Name: "liveness", Class: collector.ClassREST, Interval: LivenessInterval, Timeout: 8 * time.Second,
				Run: func(ctx context.Context) error {
					c, err := l.client(ctx, t.ID)
					if err != nil {
						return err
					}
					st, err := c.Probe(ctx)
					if err != nil {
						l.Observed.AppState(t.ID, "")
						return err
					}
					l.Observed.AppState(t.ID, st.AppState)
					if st.AppState != "Ready" {
						// Reachable, but the application is not serving.
						return fmt.Errorf("%w: appState %q", vdcm.ErrBusy, st.AppState)
					}
					return nil
				},
			},
			{
				Name: "inventory", Class: collector.ClassREST, Interval: InventoryInterval, Timeout: 2 * time.Minute,
				Run: func(ctx context.Context) error {
					_, err := l.Discovery.Discover(ctx, t.ID)
					if errors.Is(err, discovery.ErrBusy) {
						return nil // a manual discovery is already doing the work
					}
					return err
				},
			},
		}
	}
}

// client returns the shared client; a missing or undecryptable credential is
// reported as an authentication failure so that the vDCM shows as such.
func (l *Loops) client(ctx context.Context, id string) (*vdcm.Client, error) {
	c, err := l.Pool.Client(ctx, id)
	if errors.Is(err, ErrNoCredential) {
		return nil, fmt.Errorf("%w: %v", vdcm.ErrAuth, err)
	}
	return c, err
}

// ReaderFor adapts the pool to discovery.ClientSource.
func (l *Loops) ReaderFor(ctx context.Context, id string) (discovery.Reader, error) {
	c, err := l.client(ctx, id)
	if err != nil {
		return nil, err
	}
	return c, nil
}
