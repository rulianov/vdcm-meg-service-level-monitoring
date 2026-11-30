// Package tsdb is the monitor's link to VictoriaMetrics: the write side that
// stores the series of every scrape (Writer, docs/TASKS.md M3-01) and the
// HTTP client the metrics query service reads through (Client).
//
// The write path posts the Prometheus text format to
// /api/v1/import/prometheus. It needs no protobuf or snappy dependency, VM
// accepts it natively, and the text compresses well with gzip.
package tsdb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// ImportPath is the VictoriaMetrics endpoint the writer posts to.
const ImportPath = "/api/v1/import/prometheus"

// Defaults of Config.
const (
	DefaultBufferBytes   = 256 << 20
	DefaultBufferAge     = 10 * time.Minute // docs/TECH_DECISIONS.md §3.1: the buffer window
	DefaultBatchBytes    = 4 << 20
	DefaultFlushInterval = time.Second
	DefaultTimeout       = 20 * time.Second
	DefaultBackoffMin    = time.Second
	DefaultBackoffMax    = 30 * time.Second
	drainTimeout         = 5 * time.Second
)

// Config of a Writer. Zero values take the defaults.
type Config struct {
	// URLs are the base URLs of the VictoriaMetrics instances written in
	// parallel (one in the lab, two in production). Every instance has its own
	// queue, so one that is down does not hold back the other.
	URLs []string
	// BufferBytes bounds the encoded, not yet delivered data per instance;
	// BufferAge drops data older than that. Whichever is hit first drops the
	// oldest data and counts it.
	BufferBytes int64
	BufferAge   time.Duration
	// BatchBytes is the largest request body before compression.
	BatchBytes    int
	FlushInterval time.Duration
	Timeout       time.Duration
	BackoffMin    time.Duration
	BackoffMax    time.Duration
	// Gzip compresses request bodies (default on; set NoGzip to disable).
	NoGzip bool

	Client *http.Client
	Clock  clock.Clock
	Log    *slog.Logger
}

func (c *Config) defaults() {
	if c.BufferBytes <= 0 {
		c.BufferBytes = DefaultBufferBytes
	}
	if c.BufferAge <= 0 {
		c.BufferAge = DefaultBufferAge
	}
	if c.BatchBytes <= 0 {
		c.BatchBytes = DefaultBatchBytes
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = DefaultFlushInterval
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}
	if c.BackoffMin <= 0 {
		c.BackoffMin = DefaultBackoffMin
	}
	if c.BackoffMax < c.BackoffMin {
		c.BackoffMax = max(DefaultBackoffMax, c.BackoffMin)
	}
	if c.Client == nil {
		c.Client = &http.Client{}
	}
	if c.Clock == nil {
		c.Clock = clock.Real{}
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
}

// Stats is a snapshot of the counters of one target, or the sum over all of
// them (Writer.Stats). The counters only grow; the queue figures are current.
type Stats struct {
	URL string `json:"url,omitempty"`

	QueuedBytes  int64 `json:"queuedBytes"`
	QueuedChunks int   `json:"queuedChunks"`

	SamplesQueued    uint64 `json:"samplesQueued"`   // accepted into the queue
	SamplesSent      uint64 `json:"samplesSent"`     // acknowledged by the store
	SamplesDropped   uint64 `json:"samplesDropped"`  // dropped on overflow or age
	SamplesRejected  uint64 `json:"samplesRejected"` // refused by the store (4xx)
	SamplesInvalid   uint64 `json:"samplesInvalid"`  // NaN, Inf, bad names: never queued
	BytesSent        uint64 `json:"bytesSent"`       // body bytes before compression
	Requests         uint64 `json:"requests"`        // import requests made
	Failures         uint64 `json:"failures"`        // requests that failed and will be retried
	ConsecutiveFails int    `json:"consecutiveFailures"`

	LastSuccess time.Time `json:"lastSuccess,omitempty"`
	LastError   string    `json:"lastError,omitempty"`
}

// Healthy says the last delivery attempt worked (or none was needed yet).
func (s Stats) Healthy() bool { return s.ConsecutiveFails == 0 }

// chunk is the encoded output of one Samples call.
type chunk struct {
	data []byte
	n    int // samples
	at   time.Time
}

// target is one VictoriaMetrics instance with its queue and sender.
type target struct {
	url string
	w   *Writer

	mu     sync.Mutex
	q      []chunk
	bytes  int64
	wake   chan struct{}
	st     Stats
	failed bool // last attempt failed: used to log transitions once
}

// Writer implements scrape-side Samples delivery to VictoriaMetrics. Samples
// never blocks and never fails: the data is encoded, queued, and sent by a
// background goroutine per instance. Safe for concurrent use.
type Writer struct {
	cfg     Config
	targets []*target
	invalid atomic.Uint64

	startOnce sync.Once
	started   atomic.Bool
	done      chan struct{}
}

// NewWriter builds a Writer. With no URL it still accepts samples and drops
// them without counting, so callers need no nil checks.
func NewWriter(cfg Config) *Writer {
	cfg.defaults()
	w := &Writer{cfg: cfg, done: make(chan struct{})}
	seen := map[string]bool{}
	for _, u := range cfg.URLs {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		w.targets = append(w.targets, &target{url: u, w: w, wake: make(chan struct{}, 1)})
	}
	return w
}

// Samples implements monitor.SampleSink: it hands the series of one scrape to
// every target's queue. Samples without their own timestamp are stamped with
// the time of the call, which is the scrape time within a few milliseconds.
func (w *Writer) Samples(vdcmID string, samples []scrape.Sample) {
	_ = vdcmID // vdcm_id is already a label of every sample (scrape.Reduce)
	if len(samples) == 0 || len(w.targets) == 0 {
		return
	}
	now := w.cfg.Clock.Now()
	nowMs := now.UnixMilli()
	buf := make([]byte, 0, len(samples)*160)
	n := 0
	for _, s := range samples {
		ts := s.TimestampMs
		if ts == 0 {
			ts = nowMs
		}
		var ok bool
		if buf, ok = appendSample(buf, s.Name, s.Labels, s.Value, ts); ok {
			n++
		}
	}
	if skipped := len(samples) - n; skipped > 0 {
		w.invalid.Add(uint64(skipped))
	}
	if n == 0 {
		return
	}
	c := chunk{data: buf, n: n, at: now}
	for _, t := range w.targets {
		t.push(c)
	}
}

// push queues a chunk, dropping the oldest data while the bound is exceeded.
func (t *target) push(c chunk) {
	cfg := &t.w.cfg
	t.mu.Lock()
	if int64(len(c.data)) > cfg.BufferBytes { // can never fit
		t.st.SamplesDropped += uint64(c.n)
		t.mu.Unlock()
		return
	}
	t.dropAged(c.at)
	for t.bytes+int64(len(c.data)) > cfg.BufferBytes && len(t.q) > 0 {
		t.dropHead()
	}
	t.q = append(t.q, c)
	t.bytes += int64(len(c.data))
	t.st.SamplesQueued += uint64(c.n)
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// dropHead removes the oldest chunk as dropped. The caller holds t.mu.
func (t *target) dropHead() {
	h := t.q[0]
	t.q[0] = chunk{}
	t.q = t.q[1:]
	t.bytes -= int64(len(h.data))
	t.st.SamplesDropped += uint64(h.n)
}

// dropAged drops chunks older than the buffer window. The caller holds t.mu.
func (t *target) dropAged(now time.Time) {
	limit := now.Add(-t.w.cfg.BufferAge)
	for len(t.q) > 0 && t.q[0].at.Before(limit) {
		t.dropHead()
	}
}

// take returns up to BatchBytes of queued chunks (at least one) without
// removing them, so a failed attempt loses nothing.
func (t *target) take() (batch []chunk, bytes int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dropAged(t.w.cfg.Clock.Now())
	for _, c := range t.q {
		if len(batch) > 0 && bytes+len(c.data) > t.w.cfg.BatchBytes {
			break
		}
		batch = append(batch, c)
		bytes += len(c.data)
	}
	return batch, bytes
}

// release removes the first n chunks after delivery (or a final refusal).
// Chunks dropped from the head meanwhile are accounted for by matching on the
// data pointer: the batch is a prefix of the queue unless overflow ate into it.
func (t *target) release(batch []chunk, rejected bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range batch {
		if len(t.q) == 0 || &t.q[0].data[0] != &b.data[0] {
			continue // already dropped as overflow: counted there
		}
		h := t.q[0]
		t.q[0] = chunk{}
		t.q = t.q[1:]
		t.bytes -= int64(len(h.data))
		if rejected {
			t.st.SamplesRejected += uint64(h.n)
		} else {
			t.st.SamplesSent += uint64(h.n)
			t.st.BytesSent += uint64(len(h.data))
		}
	}
}

// Start launches the senders. It is safe to call once; Close waits for them.
// ctx cancellation makes each sender try one last delivery (drainTimeout) and
// stop.
func (w *Writer) Start(ctx context.Context) {
	w.startOnce.Do(func() {
		w.started.Store(true)
		var wg sync.WaitGroup
		for _, t := range w.targets {
			wg.Add(1)
			go func() { defer wg.Done(); t.run(ctx) }()
		}
		go func() { wg.Wait(); close(w.done) }()
	})
}

// Close waits for the senders to stop after the context given to Start was
// cancelled. It returns at once if Start was never called.
func (w *Writer) Close() {
	if w.started.Load() {
		<-w.done
	}
}

func (t *target) run(ctx context.Context) {
	cfg := &t.w.cfg
	tick := time.NewTicker(cfg.FlushInterval)
	defer tick.Stop()
	backoff := time.Duration(0)
	for {
		select {
		case <-ctx.Done():
			dctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
			t.flush(dctx, true)
			cancel()
			return
		case <-t.wake:
		case <-tick.C:
		}
		if backoff > 0 {
			select {
			case <-ctx.Done():
				continue // handled at the top of the loop
			case <-time.After(jitter(backoff)):
			}
		}
		if t.flush(ctx, false) {
			backoff = 0
		} else if backoff == 0 {
			backoff = cfg.BackoffMin
		} else {
			backoff = min(backoff*2, cfg.BackoffMax)
		}
	}
}

// jitter spreads retries of many monitors by up to 20%.
func jitter(d time.Duration) time.Duration {
	return d - time.Duration(rand.Int64N(int64(d)/5+1))
}

// flush sends batches until the queue is empty or a delivery fails; it reports
// whether the queue was emptied without error. With once set it makes a single
// attempt per batch and gives up at the first failure.
func (t *target) flush(ctx context.Context, once bool) bool {
	for {
		batch, size := t.take()
		if len(batch) == 0 {
			return true
		}
		err := t.send(ctx, batch, size)
		var perm *permanentError
		switch {
		case err == nil:
			t.release(batch, false)
			t.succeeded()
		case errors.As(err, &perm):
			t.release(batch, true)
			t.w.cfg.Log.Warn("the metrics store refused data, dropping it", "url", t.url, "error", err.Error())
		default:
			if ctx.Err() == nil || once {
				t.failedAttempt(err)
			}
			return false
		}
	}
}

func (t *target) succeeded() {
	t.mu.Lock()
	recovered := t.failed
	fails := t.st.ConsecutiveFails
	t.failed = false
	t.st.ConsecutiveFails = 0
	t.st.LastSuccess = t.w.cfg.Clock.Now()
	t.st.LastError = ""
	queued, dropped := t.bytes, t.st.SamplesDropped
	t.mu.Unlock()
	if recovered {
		t.w.cfg.Log.Info("the metrics store is reachable again", "url", t.url, "failedAttempts", fails,
			"queuedBytes", queued, "samplesDroppedTotal", dropped)
	}
}

func (t *target) failedAttempt(err error) {
	t.mu.Lock()
	first := !t.failed
	t.failed = true
	t.st.Failures++
	t.st.ConsecutiveFails++
	t.st.LastError = err.Error()
	fails, queued, dropped := t.st.ConsecutiveFails, t.bytes, t.st.SamplesDropped
	t.mu.Unlock()
	// One warning when it starts, then one per minute-ish (every 20th try).
	if first || fails%20 == 0 {
		t.w.cfg.Log.Warn("writing to the metrics store failed, will retry", "url", t.url, "error", err.Error(),
			"consecutiveFailures", fails, "queuedBytes", queued, "samplesDroppedTotal", dropped)
	}
}

type permanentError struct{ msg string }

func (e *permanentError) Error() string { return e.msg }

// send posts one batch. Network errors, 5xx and 429 are retried; other
// statuses are final (the data is invalid or the endpoint is wrong, and
// resending cannot help).
func (t *target) send(ctx context.Context, batch []chunk, size int) error {
	cfg := &t.w.cfg
	var body bytes.Buffer
	var enc io.Writer = &body
	var zw *gzip.Writer
	if !cfg.NoGzip {
		zw, _ = gzip.NewWriterLevel(&body, gzip.BestSpeed)
		enc = zw
	} else {
		body.Grow(size)
	}
	for _, c := range batch {
		_, _ = enc.Write(c.data)
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			return err
		}
	}
	rctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, t.url+ImportPath, bytes.NewReader(body.Bytes()))
	if err != nil {
		return &permanentError{err.Error()}
	}
	req.Header.Set("Content-Type", "text/plain; version=0.0.4")
	if zw != nil {
		req.Header.Set("Content-Encoding", "gzip")
	}
	t.mu.Lock()
	t.st.Requests++
	t.mu.Unlock()
	res, err := cfg.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	switch {
	case res.StatusCode/100 == 2:
		return nil
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 || res.StatusCode == http.StatusRequestTimeout:
		return fmt.Errorf("store returned %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))
	default:
		return &permanentError{fmt.Sprintf("store returned %d: %s", res.StatusCode, strings.TrimSpace(string(msg)))}
	}
}

// Stats returns the counters summed over all targets, with the figures of the
// worst target for the error fields.
func (w *Writer) Stats() Stats {
	var sum Stats
	for _, ts := range w.TargetStats() {
		sum.QueuedBytes += ts.QueuedBytes
		sum.QueuedChunks += ts.QueuedChunks
		sum.SamplesQueued += ts.SamplesQueued
		sum.SamplesSent += ts.SamplesSent
		sum.SamplesDropped += ts.SamplesDropped
		sum.SamplesRejected += ts.SamplesRejected
		sum.BytesSent += ts.BytesSent
		sum.Requests += ts.Requests
		sum.Failures += ts.Failures
		if ts.ConsecutiveFails > sum.ConsecutiveFails {
			sum.ConsecutiveFails = ts.ConsecutiveFails
			sum.LastError = ts.LastError
		}
		if ts.LastSuccess.After(sum.LastSuccess) {
			sum.LastSuccess = ts.LastSuccess
		}
	}
	sum.SamplesInvalid = w.invalid.Load()
	return sum
}

// TargetStats returns the counters of every instance.
func (w *Writer) TargetStats() []Stats {
	out := make([]Stats, 0, len(w.targets))
	for _, t := range w.targets {
		t.mu.Lock()
		s := t.st
		s.URL = t.url
		s.QueuedBytes = t.bytes
		s.QueuedChunks = len(t.q)
		t.mu.Unlock()
		out = append(out, s)
	}
	return out
}

// Check is a readiness probe for the write path: nil while at least one
// instance accepts data (or nothing was attempted yet). It is not wired into
// /readyz by default: a metrics-store outage must not make the monitor
// unready (docs/ARCHITECTURE.md §10), the existing "tsdb" check pings /health.
func (w *Writer) Check(context.Context) error {
	ts := w.TargetStats()
	if len(ts) == 0 {
		return nil
	}
	var last string
	for _, s := range ts {
		if s.Healthy() {
			return nil
		}
		last = s.LastError
	}
	return fmt.Errorf("the metrics store is not accepting writes: %s", last)
}
