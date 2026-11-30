package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// Reader reads a vDCM's configuration; *vdcm.Client implements it.
type Reader interface {
	DeviceInfo(ctx context.Context) (vdcm.DeviceInfo, error)
	Inventory(ctx context.Context, opts ...vdcm.InventoryOptions) (vdcm.Inventory, error)
}

// ClientSource returns the reader for a registered vDCM.
type ClientSource func(ctx context.Context, vdcmID string) (Reader, error)

// ErrBusy is returned when a discovery of the same vDCM is already running.
var ErrBusy = errors.New("discovery already running for this device")

// Service runs discoveries: read the vDCM, then apply the snapshot.
type Service struct {
	Clients ClientSource
	Applier *Applier
	Log     *slog.Logger
	Clock   clock.Clock
	// PlaceholderChannelIDs are channel IDs that carry no identity (nil: the
	// adapter's default, "content_name").
	PlaceholderChannelIDs []string
	// Resolve maps a host name in an SRT, RIST or Zixi address to IP addresses
	// for the correlation keys (nil: the key carries the name only).
	Resolve func(host string) []string
	// Timeout bounds one discovery (default 90 s).
	Timeout time.Duration
	// After, if set, runs after a successful discovery (for example to rebuild
	// the services of the vDCM). Its error is logged, not returned.
	After func(ctx context.Context, vdcmID string, res Result) error

	mu      sync.Mutex
	running map[string]bool
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return 90 * time.Second
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) begin(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[id] {
		return false
	}
	s.running[id] = true
	return true
}

func (s *Service) end(id string) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

// Discover reads the vDCM and stores the result. It blocks until done.
func (s *Service) Discover(ctx context.Context, vdcmID string) (Result, error) {
	if !s.begin(vdcmID) {
		return Result{}, ErrBusy
	}
	defer s.end(vdcmID)

	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	start := time.Now()

	rd, err := s.Clients(ctx, vdcmID)
	if err != nil {
		return Result{}, err
	}
	dev, err := rd.DeviceInfo(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("read device info: %w", err)
	}
	inv, err := rd.Inventory(ctx, vdcm.InventoryOptions{Device: &dev, PlaceholderChannelIDs: s.PlaceholderChannelIDs, Resolve: s.Resolve})
	if err != nil {
		return Result{}, fmt.Errorf("read inventory: %w", err)
	}
	res, err := s.Applier.Apply(ctx, vdcmID, inv, &dev)
	if err != nil {
		return res, fmt.Errorf("store inventory: %w", err)
	}
	if s.After != nil {
		if err := s.After(ctx, vdcmID, res); err != nil {
			s.log().Warn("after discovery", "vdcm", vdcmID, "error", err.Error())
		}
	}
	s.logFinished(ctx, vdcmID, res, time.Since(start))
	return res, nil
}

// logFinished writes the line of a finished discovery: info level, debug when nothing changed. An entity marked missing is no
// change of the topology and writes no event (its edges stay until it is removed, docs/ARCHITECTURE.md section 5.3), so a
// discovery that marked any is logged at info level with the count: a flapping inventory stays visible.
func (s *Service) logFinished(ctx context.Context, vdcmID string, res Result, took time.Duration) {
	level := slog.LevelInfo
	if !res.Changed() && res.MarkedMissing == 0 {
		level = slog.LevelDebug
	}
	s.log().Log(ctx, level, "discovery finished", "vdcm", vdcmID, "took", took.Round(time.Millisecond).String(),
		"added", res.Added, "updated", res.Updated, "revived", res.Revived, "removed", res.Removed, "marked_missing", res.MarkedMissing,
		"unchanged", res.Unchanged, "edges_added", res.EdgesAdded, "edges_removed", res.EdgesRemoved,
		"partial", res.Partial, "warnings", len(res.Warnings), "degraded", res.Degraded, "faults", len(res.Faults))
}

// Trigger starts a discovery in the background after a short delay and returns
// at once. It is a no-op while one is already running for the vDCM.
func (s *Service) Trigger(vdcmID string, delay time.Duration) {
	go func() {
		if delay > 0 {
			select {
			case <-time.After(delay):
			}
		}
		// A background discovery is not tied to a request's context.
		if _, err := s.Discover(context.Background(), vdcmID); err != nil && !errors.Is(err, ErrBusy) {
			s.log().Warn("discovery failed", "vdcm", vdcmID, "error", err.Error())
		}
	}()
}
