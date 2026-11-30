package live

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// Config tunes the hub. Zero values take the defaults documented in API_SPEC §4.
type Config struct {
	Retention    time.Duration // how long events stay available for resume (default 5 min)
	MaxBuffered  int           // upper bound of buffered events (default 20000)
	QueueSize    int           // frames a connection may have waiting (default 256)
	MaxConns     int           // connections in this process (default 500)
	MaxPerUser   int           // connections of one user (default 20)
	MaxSubs      int           // subscriptions of one connection (default 50)
	PingInterval time.Duration // default 20 s; a connection that misses two pings is closed
	WriteTimeout time.Duration // a single frame write may take this long (default 10 s)
	AuthRecheck  time.Duration // how often the session and role are re-validated (default 1 min)
	// OriginPatterns are extra origin hosts (path.Match patterns, e.g. "monitor.example.com")
	// accepted besides the request's own Host.
	OriginPatterns []string
}

func (c Config) withDefaults() Config {
	if c.Retention <= 0 {
		c.Retention = 5 * time.Minute
	}
	if c.MaxBuffered <= 0 {
		c.MaxBuffered = 20000
	}
	if c.QueueSize <= 0 {
		c.QueueSize = 256
	}
	if c.MaxConns <= 0 {
		c.MaxConns = 500
	}
	if c.MaxPerUser <= 0 {
		c.MaxPerUser = 20
	}
	if c.MaxSubs <= 0 {
		c.MaxSubs = 50
	}
	if c.PingInterval <= 0 {
		c.PingInterval = 20 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 10 * time.Second
	}
	if c.AuthRecheck <= 0 {
		c.AuthRecheck = time.Minute
	}
	return c
}

// Hub keeps the replay buffer and fans events out to connections. Publishing
// never blocks: a connection whose queue is full is dropped (see conn.dropSlow).
type Hub struct {
	cfg Config
	clk clock.Clock

	mu    sync.Mutex
	buf   []*Event // ascending seq
	last  int64    // seq of the newest event accepted
	floor int64    // events with seq <= floor may be missing from buf: a client behind it must resync
	conns map[*conn]struct{}
	users map[string]int

	published atomic.Int64
	dropped   atomic.Int64 // connections dropped for being slow
}

// NewHub returns an empty hub.
func NewHub(cfg Config, clk clock.Clock) *Hub {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Hub{cfg: cfg.withDefaults(), clk: clk, conns: map[*conn]struct{}{}, users: map[string]int{}}
}

// Load seeds the buffer at start with the events the outbox still holds and
// sets the resume floor to just before the oldest of them. With no events,
// floor is the newest seq the database has ever handed out.
func (h *Hub) Load(events []*Event, floor int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.floor, h.last = floor, floor
	for _, e := range events {
		if e.Seq > h.last {
			h.acceptLocked(e)
		}
	}
}

// Publish accepts an event without a database: it gets the next seq. The
// production path is Ingest, with the outbox sequence.
func (h *Hub) Publish(e Event) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	e.Seq = h.last + 1
	if e.At.IsZero() {
		e.At = h.clk.Now()
	}
	h.acceptLocked(&e)
	return e.Seq
}

// Ingest accepts an event that already has its seq. An event that is not newer
// than the last one is a duplicate and is ignored (false).
func (h *Hub) Ingest(e Event) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e.Seq <= h.last {
		return false
	}
	h.acceptLocked(&e)
	return true
}

// Last is the seq of the newest event.
func (h *Hub) Last() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

// Stats are the counters for /metrics.
type Stats struct {
	Clients   int
	Published int64
	Dropped   int64
	Buffered  int
	Last      int64
}

// Stats returns a snapshot.
func (h *Hub) Stats() Stats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Stats{Clients: len(h.conns), Published: h.published.Load(), Dropped: h.dropped.Load(), Buffered: len(h.buf), Last: h.last}
}

func (h *Hub) acceptLocked(e *Event) {
	e.frame = buildFrame(e)
	h.last = e.Seq
	h.buf = append(h.buf, e)
	h.published.Add(1)
	h.trimLocked()
	for c := range h.conns {
		c.offer(e)
	}
}

func (h *Hub) trimLocked() {
	cut := 0
	oldest := h.clk.Now().Add(-h.cfg.Retention)
	for cut < len(h.buf) && (len(h.buf)-cut > h.cfg.MaxBuffered || h.buf[cut].At.Before(oldest)) {
		h.floor = h.buf[cut].Seq
		cut++
	}
	if cut > 0 {
		// Copy rather than reslice so the dropped events can be collected.
		h.buf = append([]*Event(nil), h.buf[cut:]...)
	}
}

var (
	errTooManyConns = errors.New("too many connections")
	errTooManyUser  = errors.New("too many connections for this user")
)

// register adds a connection. Its cursor starts at the current seq: only
// newer events are pushed live, older ones come from an explicit resume.
func (h *Hub) register(c *conn) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.conns) >= h.cfg.MaxConns {
		return errTooManyConns
	}
	if h.users[c.user] >= h.cfg.MaxPerUser {
		return errTooManyUser
	}
	h.conns[c] = struct{}{}
	h.users[c.user]++
	c.cursor = h.last
	return nil
}

func (h *Hub) unregister(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.conns[c]; !ok {
		return
	}
	delete(h.conns, c)
	if h.users[c.user]--; h.users[c.user] <= 0 {
		delete(h.users, c.user)
	}
}

// replay queues the buffered events after lastSeq that the connection is
// entitled to. It reports false when the client must resync instead: it is
// behind the buffer, ahead of the server (a different database), or the
// backlog would not fit its queue.
func (h *Hub) replay(c *conn, lastSeq int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lastSeq < h.floor || lastSeq > h.last {
		return false
	}
	var out []*Event
	for _, e := range h.buf {
		if e.Seq > lastSeq && e.Seq <= c.cursor && c.wants(e) {
			out = append(out, e)
		}
	}
	if len(out) > cap(c.out)/2 {
		return false
	}
	for _, e := range out {
		if !c.enqueue(e.frame) {
			return false
		}
	}
	return true
}
