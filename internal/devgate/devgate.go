// Package devgate holds the two small pieces every on-demand read of a vDCM shares: a Gate that bounds what one
// device is asked at the same time and per second and remembers that it has just failed, and Flights that shares one
// run of a read between everybody who asks for the same thing. internal/thumb (pictures) and internal/pids (PID
// lists) both use them.
package devgate

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Gate limits what one device is asked: reads at the same time and per
// second, and it remembers that the device has just failed so that the other
// requests for the device are not each sent into the same timeout.
type Gate struct {
	mu       sync.Mutex
	inflight int
	wake     chan struct{}
	lim      *rate.Limiter

	downUntil time.Time
	downCode  string
}

// NewGate returns a Gate that lets perSecond reads through per second (burst: the same, at least 1).
func NewGate(perSecond float64) *Gate {
	burst := int(perSecond)
	if burst < 1 {
		burst = 1
	}
	return &Gate{wake: make(chan struct{}), lim: rate.NewLimiter(rate.Limit(perSecond), burst)}
}

// Acquire waits for a free slot (at most max at a time) and a token of the
// per-second budget, or until ctx ends.
func (g *Gate) Acquire(ctx context.Context, max int) error {
	if max < 1 {
		max = 1
	}
	for {
		g.mu.Lock()
		if g.inflight < max {
			g.inflight++
			g.mu.Unlock()
			if err := g.lim.Wait(ctx); err != nil {
				g.Release()
				return err
			}
			return nil
		}
		w := g.wake
		g.mu.Unlock()
		select {
		case <-w:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Release gives a slot back.
func (g *Gate) Release() {
	g.mu.Lock()
	g.inflight--
	close(g.wake)
	g.wake = make(chan struct{})
	g.mu.Unlock()
}

// Down reports whether the device failed so recently that it is left alone, and with which code.
func (g *Gate) Down(now time.Time) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.downUntil) {
		return g.downCode, true
	}
	return "", false
}

// MarkDown leaves the device alone until the given time.
func (g *Gate) MarkDown(code string, until time.Time) {
	g.mu.Lock()
	g.downUntil, g.downCode = until, code
	g.mu.Unlock()
}

// ClearDown forgets a failure.
func (g *Gate) ClearDown() {
	g.mu.Lock()
	g.downUntil = time.Time{}
	g.mu.Unlock()
}

// Flights shares one run of a function between everybody who asks for the same
// key while it runs. The function runs detached from the callers, so a viewer
// who goes away does not cancel the read the others wait for.
type Flights struct {
	mu sync.Mutex
	m  map[string]*flight
}

type flight struct {
	done chan struct{}
	val  any
	err  error
}

// Do runs fn once per key at a time and gives every caller its result, or ctx's error when the caller leaves first.
func (f *Flights) Do(ctx context.Context, key string, fn func() (any, error)) (any, error) {
	f.mu.Lock()
	if f.m == nil {
		f.m = map[string]*flight{}
	}
	c, running := f.m[key]
	if !running {
		c = &flight{done: make(chan struct{})}
		f.m[key] = c
		go func() {
			c.val, c.err = fn()
			f.mu.Lock()
			delete(f.m, key)
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
