package splice

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// Discovery timing and bounds.
const (
	// DiscoverEvery is how often the Processing configuration of the output services of a device is read.
	DiscoverEvery = time.Hour
	// DiscoverRetry is how soon a round that failed (device unreachable, database error) is tried again.
	DiscoverRetry = 5 * time.Minute
	// DiscoverConcurrency is the number of Processing reads in flight at once, in addition to the client's own limiter.
	DiscoverConcurrency = 2
	// notOfferedAbort: a round that has been refused this many times in a row, with no success, stops: the account or
	// release does not offer the resource, so reading the rest would only repeat the refusal.
	notOfferedAbort = 4
)

// DiscoverResult is the outcome of one discovery round.
type DiscoverResult struct {
	Services   int  // live output services of the device
	Read       int  // Processing reads that answered
	Enabled    int  // services with DPI or LSS on
	NotOffered int  // reads the device refused (403, 404, 409, 410)
	Failed     int  // reads that failed for another reason (the row is left alone)
	Aborted    bool // stopped early: the first reads were all refused
	Inserted   int
	Updated    int
	Deleted    int
}

// Discoverer finds the splice-capable output services of a device: those whose Processing configuration has DPI or
// LSS on. A device without any costs one read per output service per DiscoverEvery and nothing else.
type Discoverer struct {
	Q      Queryer
	Reader ReaderSource
	// Every defaults to DiscoverEvery; Retry to DiscoverRetry; Concurrency to DiscoverConcurrency.
	Every       time.Duration
	Retry       time.Duration
	Concurrency int
	Clock       clock.Clock
	Log         *slog.Logger

	mu    sync.Mutex
	state map[string]*discoverState
}

type discoverState struct{ lastOK, lastTry time.Time }

func (d *Discoverer) clock() clock.Clock {
	if d.Clock != nil {
		return d.Clock
	}
	return clock.Real{}
}

func (d *Discoverer) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

func orDur(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

// Due reports whether a round is due for the device: never run, or the last successful one is older than Every, and
// the last attempt is older than Retry.
func (d *Discoverer) Due(vdcmID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.state[vdcmID]
	if st == nil {
		return true
	}
	now := d.clock().Now()
	return now.Sub(st.lastOK) >= orDur(d.Every, DiscoverEvery) && now.Sub(st.lastTry) >= orDur(d.Retry, DiscoverRetry)
}

func (d *Discoverer) note(vdcmID string, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == nil {
		d.state = map[string]*discoverState{}
	}
	st := d.state[vdcmID]
	if st == nil {
		st = &discoverState{}
		d.state[vdcmID] = st
	}
	now := d.clock().Now()
	st.lastTry = now
	if ok {
		st.lastOK = now
	}
}

// Tick runs a round when one is due, and does nothing (no I/O) otherwise. This is the body of the collector loop.
func (d *Discoverer) Tick(ctx context.Context, vdcmID string) error {
	if !d.Due(vdcmID) {
		return nil
	}
	res, err := d.Discover(ctx, vdcmID)
	if err != nil {
		return err
	}
	d.log().Debug("splice discovery", "vdcm", vdcmID, "services", res.Services, "enabled", res.Enabled,
		"notOffered", res.NotOffered, "failed", res.Failed, "aborted", res.Aborted)
	return nil
}

// Discover reads the Processing configuration of the output services of the device now and updates splice_channel. A
// device that cannot be reached returns the error and writes nothing; a service that cannot be read keeps its row.
func (d *Discoverer) Discover(ctx context.Context, vdcmID string) (res DiscoverResult, err error) {
	ok := false
	defer func() { d.note(vdcmID, ok) }()

	svcs, err := ListOutputServices(ctx, d.Q, vdcmID)
	if err != nil {
		return res, err
	}
	res.Services = len(svcs)
	if len(svcs) == 0 {
		// No output services: nothing can be a channel. Clean up rows of removed ones.
		_, _, res.Deleted, err = ApplyDiscovery(ctx, d.Q, vdcmID, nil, nil, d.clock().Now())
		ok = err == nil
		return res, err
	}
	r, err := d.Reader(ctx, vdcmID)
	if err != nil {
		return res, err
	}

	type read struct {
		cfg     vdcm.SpliceConfig
		offered bool
		done    bool
	}
	reads := make([]read, len(svcs))
	var (
		mu       sync.Mutex
		stop     bool
		fatalErr error
		refused  int
		answered int
	)
	stopped := func() bool { mu.Lock(); defer mu.Unlock(); return stop }
	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := d.Concurrency
	if workers <= 0 {
		workers = DiscoverConcurrency
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if stopped() {
					continue
				}
				cfg, offered, rerr := r.SpliceConfig(ctx, svcs[i].NativeID)
				mu.Lock()
				switch {
				case rerr != nil:
					if fatal(rerr) || ctx.Err() != nil {
						fatalErr, stop = rerr, true
					} else {
						res.Failed++
					}
				case !offered:
					res.NotOffered++
					refused++
				default:
					answered++
					reads[i] = read{cfg: cfg, offered: true, done: true}
				}
				if answered == 0 && refused >= notOfferedAbort {
					res.Aborted, stop = true, true
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for i := range svcs {
		if stopped() {
			break
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	if fatalErr != nil {
		return res, fatalErr
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	var enabled []Config
	var disabled []string
	for i, rd := range reads {
		if !rd.done {
			continue
		}
		res.Read++
		if !rd.cfg.Enabled() {
			disabled = append(disabled, svcs[i].EntityID)
			continue
		}
		c := Config{EntityID: svcs[i].EntityID, Paused: rd.cfg.Paused, SpliceName: rd.cfg.SpliceName}
		if !disabledMode(rd.cfg.DPIMode) {
			c.Mode = rd.cfg.DPIMode
		}
		if !disabledMode(rd.cfg.LSSMode) {
			c.LSSMode = rd.cfg.LSSMode
		}
		enabled = append(enabled, c)
	}
	res.Enabled = len(enabled)
	res.Inserted, res.Updated, res.Deleted, err = ApplyDiscovery(ctx, d.Q, vdcmID, enabled, disabled, d.clock().Now())
	if err != nil {
		return res, err
	}
	// An aborted round counts as a completed one for scheduling: a refusal will not change within the hour.
	ok = true
	return res, nil
}
