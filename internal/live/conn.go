package live

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/time/rate"

	"vdcm-monitor/internal/auth"
)

// conn is one WebSocket client. Everything the hub sends goes through out, a
// bounded queue drained by the writer goroutine: a client that cannot keep up
// is dropped rather than slowing anyone else down.
type conn struct {
	hub  *Hub
	ws   *websocket.Conn
	user string
	out  chan []byte

	mu   sync.Mutex // guards subs and role
	subs map[int64]Subscription
	role auth.Role

	cursor int64 // newest seq offered to this connection; guarded by hub.mu

	slow     chan struct{} // closed when the queue overflowed
	slowOnce sync.Once
	closed   atomic.Bool
	limiter  *rate.Limiter
}

func newConn(h *Hub, ws *websocket.Conn, user string, role auth.Role) *conn {
	return &conn{
		hub: h, ws: ws, user: user, role: role,
		out: make(chan []byte, h.cfg.QueueSize), subs: map[int64]Subscription{},
		slow: make(chan struct{}), limiter: rate.NewLimiter(20, 40),
	}
}

// wants reports whether the event is for this connection: it must be readable
// at the connection's role and match one of its subscriptions.
func (c *conn) wants(e *Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.role.AtLeast(e.role()) {
		return false
	}
	for _, s := range c.subs {
		if s.matches(e) {
			return true
		}
	}
	return false
}

// offer is called by the hub, under its lock, for every accepted event.
func (c *conn) offer(e *Event) {
	if e.Seq <= c.cursor {
		return
	}
	c.cursor = e.Seq
	if c.wants(e) && !c.enqueue(e.frame) {
		c.dropSlow()
	}
}

// enqueue never blocks.
func (c *conn) enqueue(frame []byte) bool {
	select {
	case c.out <- frame:
		return true
	default:
		return false
	}
}

// dropSlow disconnects a client whose queue is full. The writer sends a
// resync hint if it can; a client stuck in a blocked write is cut off after a
// short grace period.
func (c *conn) dropSlow() {
	c.slowOnce.Do(func() {
		c.hub.dropped.Add(1)
		close(c.slow)
		if c.ws != nil {
			time.AfterFunc(2*time.Second, func() { _ = c.ws.CloseNow() })
		}
	})
}

// run serves the connection until it ends. revalidate re-checks the session
// and returns the current role, or an error when the session is gone.
func (c *conn) run(ctx context.Context, revalidate func(context.Context) (auth.Role, error)) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer c.hub.unregister(c)
	defer func() { _ = c.ws.CloseNow() }()

	c.ws.SetReadLimit(4096)
	hello, _ := json.Marshal(map[string]any{"op": "hello", "seq": c.helloSeq(), "pingInterval": c.hub.cfg.PingInterval.Seconds()})
	if !c.enqueue(hello) {
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); c.writer(ctx, cancel) }()
	go func() { defer wg.Done(); c.keepalive(ctx, cancel, revalidate) }()
	c.reader(ctx)
	cancel()
	wg.Wait()
}

func (c *conn) helloSeq() int64 {
	c.hub.mu.Lock()
	defer c.hub.mu.Unlock()
	return c.cursor
}

func (c *conn) writer(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.slow:
			c.write(ctx, []byte(`{"op":"resync","reason":"slow"}`))
			_ = c.ws.Close(websocket.StatusTryAgainLater, "slow consumer")
			return
		case b := <-c.out:
			if !c.write(ctx, b) {
				return
			}
		}
	}
}

func (c *conn) write(ctx context.Context, b []byte) bool {
	wctx, cancel := context.WithTimeout(ctx, c.hub.cfg.WriteTimeout)
	defer cancel()
	return c.ws.Write(wctx, websocket.MessageText, b) == nil
}

// keepalive sends a protocol ping every PingInterval (browsers answer it by
// themselves), closes the connection after two unanswered ones, sends the
// application-level ping that carries the connection's seq, and re-validates
// the session.
func (c *conn) keepalive(ctx context.Context, cancel context.CancelFunc, revalidate func(context.Context) (auth.Role, error)) {
	defer cancel()
	pingT := time.NewTicker(c.hub.cfg.PingInterval)
	defer pingT.Stop()
	authT := time.NewTicker(c.hub.cfg.AuthRecheck)
	defer authT.Stop()
	missed := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-authT.C:
			role, err := revalidate(ctx)
			if err != nil && ctx.Err() == nil && errors.Is(err, auth.ErrUnauthenticated) {
				_ = c.ws.Close(websocket.StatusPolicyViolation, "session ended")
				return
			}
			if err == nil {
				c.mu.Lock()
				c.role = role
				c.mu.Unlock()
			}
		case <-pingT.C:
			pctx, pcancel := context.WithTimeout(ctx, c.hub.cfg.PingInterval)
			err := c.ws.Ping(pctx)
			pcancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				if missed++; missed >= 2 {
					_ = c.ws.CloseNow() // a peer that answers no ping will not answer a close handshake either
					return
				}
			} else {
				missed = 0
			}
			// The seq tells the client that nothing it subscribed to happened up to there.
			ping, _ := json.Marshal(map[string]any{"op": "ping", "seq": c.helloSeq()})
			c.enqueue(ping)
		}
	}
}

type clientMsg struct {
	Op        string `json:"op"`
	ID        int64  `json:"id"`
	Topic     string `json:"topic"`
	ServiceID string `json:"serviceId"`
	VDCMID    string `json:"vdcmId"`
	LastSeq   *int64 `json:"lastSeq"`
}

func (c *conn) reader(ctx context.Context) {
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText || !c.limiter.Allow() {
			_ = c.ws.Close(websocket.StatusPolicyViolation, "unsupported or too many messages")
			return
		}
		var m clientMsg
		if err := json.Unmarshal(data, &m); err != nil {
			c.reply(map[string]any{"op": "error", "code": "bad_message", "message": "invalid JSON"})
			continue
		}
		c.handle(m)
	}
}

func (c *conn) reply(v map[string]any) {
	b, _ := json.Marshal(v)
	if !c.enqueue(b) {
		c.dropSlow()
	}
}

func (c *conn) handle(m clientMsg) {
	switch m.Op {
	case "ping":
		c.reply(map[string]any{"op": "pong"})
	case "subscribe":
		if !validTopics[m.Topic] {
			c.reply(map[string]any{"op": "error", "id": m.ID, "code": "unknown_topic", "message": "unknown topic " + m.Topic})
			return
		}
		sub := Subscription{Topic: m.Topic, ServiceID: m.ServiceID, VDCMID: m.VDCMID}
		if (m.Topic == TopicService && m.ServiceID == "") || (m.Topic == TopicVDCM && m.VDCMID == "") {
			c.reply(map[string]any{"op": "error", "id": m.ID, "code": "missing_subject", "message": m.Topic + " needs an id"})
			return
		}
		c.mu.Lock()
		_, replacing := c.subs[m.ID]
		full := !replacing && len(c.subs) >= c.hub.cfg.MaxSubs
		if !full {
			c.subs[m.ID] = sub
		}
		c.mu.Unlock()
		if full {
			c.reply(map[string]any{"op": "error", "id": m.ID, "code": "too_many_subscriptions", "message": "too many subscriptions"})
			return
		}
		c.reply(map[string]any{"op": "ack", "id": m.ID})
	case "unsubscribe":
		c.mu.Lock()
		delete(c.subs, m.ID)
		c.mu.Unlock()
		c.reply(map[string]any{"op": "ack", "id": m.ID})
	case "resume":
		if m.LastSeq == nil {
			c.reply(map[string]any{"op": "error", "code": "bad_message", "message": "resume needs lastSeq"})
			return
		}
		if !c.hub.replay(c, *m.LastSeq) {
			c.reply(map[string]any{"op": "resync", "reason": "gap"})
			return
		}
		c.reply(map[string]any{"op": "resumed", "seq": c.helloSeq()})
	default:
		c.reply(map[string]any{"op": "error", "code": "unknown_op", "message": "unknown op"})
	}
}
