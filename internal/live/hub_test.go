package live

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// fakeAuth maps the "sid" cookie to a role; "gone" ends a session.
type fakeAuth struct {
	mu    sync.Mutex
	ended map[string]bool
	roles map[string]auth.Role
}

func newFakeAuth() *fakeAuth {
	return &fakeAuth{ended: map[string]bool{}, roles: map[string]auth.Role{"viewer": auth.RoleViewer, "engineer": auth.RoleEngineer, "admin": auth.RoleAdmin}}
}

func (f *fakeAuth) Authenticate(r *http.Request) (*auth.Principal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := r.Cookie("sid")
	if err != nil || f.ended[c.Value] {
		return nil, auth.ErrUnauthenticated
	}
	role, ok := f.roles[c.Value]
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	return &auth.Principal{UserID: "u-" + c.Value, Username: c.Value, Role: role}, nil
}

func (f *fakeAuth) end(sid string) { f.mu.Lock(); f.ended[sid] = true; f.mu.Unlock() }

type rig struct {
	t   *testing.T
	hub *Hub
	au  *fakeAuth
	srv *httptest.Server
	clk *clock.Fake
}

func newRig(t *testing.T, cfg Config) *rig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	hub := NewHub(cfg, clk)
	au := newFakeAuth()
	mux := http.NewServeMux()
	ctx, cancel := context.WithCancel(context.Background())
	(&Handler{Hub: hub, Auth: au, Ctx: ctx}).Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { cancel(); srv.Close() })
	return &rig{t: t, hub: hub, au: au, srv: srv, clk: clk}
}

func (r *rig) dial(sid string, origin string) (*websocket.Conn, *http.Response, error) {
	h := http.Header{}
	if sid != "" {
		h.Set("Cookie", "sid="+sid)
	}
	if origin != "" {
		h.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.srv.URL, "http")+"/api/v1/ws", &websocket.DialOptions{HTTPHeader: h})
}

type msg map[string]any

func (m msg) op() string { s, _ := m["op"].(string); return s }
func (m msg) seq() int64 { f, _ := m["seq"].(float64); return int64(f) }

func read(t *testing.T, c *websocket.Conn) msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var m msg
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode %q: %v", b, err)
	}
	return m
}

// readOp skips application pings and returns the next frame with another op.
func readOp(t *testing.T, c *websocket.Conn) msg {
	t.Helper()
	for {
		if m := read(t, c); m.op() != "ping" {
			return m
		}
	}
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// open dials, reads hello and subscribes to the given topics.
func (r *rig) open(sid string, subs ...Subscription) (*websocket.Conn, int64) {
	r.t.Helper()
	c, _, err := r.dial(sid, "")
	if err != nil {
		r.t.Fatalf("dial: %v", err)
	}
	r.t.Cleanup(func() { _ = c.CloseNow() })
	hello := read(r.t, c)
	if hello.op() != "hello" {
		r.t.Fatalf("first frame = %v, want hello", hello)
	}
	for i, s := range subs {
		send(r.t, c, msg{"op": "subscribe", "id": i + 1, "topic": s.Topic, "serviceId": s.ServiceID, "vdcmId": s.VDCMID})
		if a := readOp(r.t, c); a.op() != "ack" {
			r.t.Fatalf("subscribe answered %v", a)
		}
	}
	return c, hello.seq()
}

func alarmEvent(id string) Event {
	return Event{Type: TypeAlarmOpened, Data: json.RawMessage(`{"id":"` + id + `"}`), ServiceIDs: []string{"s-1"}, VDCMID: "v-1"}
}

func TestEventsHaveGlobalIncreasingSeqAndAreFiltered(t *testing.T) {
	r := newRig(t, Config{})
	alarms, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	svc2, _ := r.open("viewer", Subscription{Topic: TopicService, ServiceID: "s-2"})
	incidents, _ := r.open("viewer", Subscription{Topic: TopicIncidents})

	s1 := r.hub.Publish(alarmEvent("a1"))
	s2 := r.hub.Publish(Event{Type: TypeIncidentOpened, ServiceIDs: []string{"s-2"}, Data: json.RawMessage(`{"id":"i1"}`)})
	s3 := r.hub.Publish(alarmEvent("a2"))
	if !(s1 < s2 && s2 < s3) {
		t.Fatalf("seq not increasing: %d %d %d", s1, s2, s3)
	}

	a := readOp(t, alarms)
	b := readOp(t, alarms)
	if a.op() != "event" || a["type"] != TypeAlarmOpened || a["topic"] != TopicAlarms || a.seq() != s1 || b.seq() != s3 {
		t.Fatalf("alarms client got %v then %v", a, b)
	}
	if got := readOp(t, svc2); got["type"] != TypeIncidentOpened || got.seq() != s2 {
		t.Fatalf("service s-2 client got %v, want the incident only", got)
	}
	if got := readOp(t, incidents); got.seq() != s2 {
		t.Fatalf("incidents client got %v", got)
	}
	// Nothing else is waiting for svc2: its next frame is a later publish, not a1/a2.
	s4 := r.hub.Publish(Event{Type: TypePathUpdated, ServiceIDs: []string{"s-2"}})
	if got := readOp(t, svc2); got.seq() != s4 {
		t.Fatalf("svc2 got %v, want seq %d", got, s4)
	}
}

func TestNoSubscriptionNoEvents(t *testing.T) {
	r := newRig(t, Config{})
	c, _ := r.open("viewer")
	r.hub.Publish(alarmEvent("a1"))
	send(t, c, msg{"op": "ping"})
	if got := readOp(t, c); got.op() != "pong" {
		t.Fatalf("got %v, want only the pong (no subscription, no events)", got)
	}
}

func TestSubscribeValidation(t *testing.T) {
	r := newRig(t, Config{MaxSubs: 2})
	c, _ := r.open("viewer")
	for _, bad := range []msg{
		{"op": "subscribe", "id": 1, "topic": "nonsense"},
		{"op": "subscribe", "id": 2, "topic": "service"},
		{"op": "frobnicate"},
	} {
		send(t, c, bad)
		if got := readOp(t, c); got.op() != "error" {
			t.Fatalf("%v answered %v, want an error", bad, got)
		}
	}
	send(t, c, msg{"op": "subscribe", "id": 1, "topic": "alarms"})
	send(t, c, msg{"op": "subscribe", "id": 2, "topic": "incidents"})
	send(t, c, msg{"op": "subscribe", "id": 3, "topic": "vdcms"})
	acks, errs := 0, 0
	for i := 0; i < 3; i++ {
		switch readOp(t, c).op() {
		case "ack":
			acks++
		case "error":
			errs++
		}
	}
	if acks != 2 || errs != 1 {
		t.Fatalf("acks=%d errors=%d, want 2 and 1 (limit of 2 subscriptions)", acks, errs)
	}
}

func TestResumeReplaysMissedEvents(t *testing.T) {
	r := newRig(t, Config{})
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	r.hub.Publish(alarmEvent("a1"))
	last := readOp(t, c).seq()
	_ = c.Close(websocket.StatusNormalClosure, "")

	missed1 := r.hub.Publish(alarmEvent("a2"))
	r.hub.Publish(Event{Type: TypeIncidentOpened, Data: json.RawMessage(`{}`)}) // not subscribed
	missed2 := r.hub.Publish(alarmEvent("a3"))

	c2, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	send(t, c2, msg{"op": "resume", "lastSeq": last})
	got1, got2 := readOp(t, c2), readOp(t, c2)
	if got1.seq() != missed1 || got2.seq() != missed2 {
		t.Fatalf("replayed %v and %v, want seq %d and %d", got1, got2, missed1, missed2)
	}
	if done := readOp(t, c2); done.op() != "resumed" {
		t.Fatalf("after the replay got %v, want resumed", done)
	}
	// Live events continue after the replay, once.
	live := r.hub.Publish(alarmEvent("a4"))
	if got := readOp(t, c2); got.seq() != live {
		t.Fatalf("live event after resume = %v, want seq %d", got, live)
	}
}

func TestResumeTooOldOrFromTheFutureAsksForResync(t *testing.T) {
	r := newRig(t, Config{Retention: time.Minute})
	first := r.hub.Publish(alarmEvent("a1"))
	r.clk.Advance(2 * time.Minute)
	r.hub.Publish(alarmEvent("a2")) // trims a1: the buffer now starts after it
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})

	send(t, c, msg{"op": "resume", "lastSeq": first - 1})
	if got := readOp(t, c); got.op() != "resync" {
		t.Fatalf("resume behind the buffer answered %v, want resync", got)
	}
	send(t, c, msg{"op": "resume", "lastSeq": r.hub.Last() + 100})
	if got := readOp(t, c); got.op() != "resync" {
		t.Fatalf("resume from the future answered %v, want resync", got)
	}
	// Resuming at exactly the newest seq is fine and replays nothing.
	send(t, c, msg{"op": "resume", "lastSeq": r.hub.Last()})
	if got := readOp(t, c); got.op() != "resumed" {
		t.Fatalf("resume at the head answered %v, want resumed", got)
	}
}

func TestBufferIsBounded(t *testing.T) {
	r := newRig(t, Config{MaxBuffered: 3})
	var seqs []int64
	for i := 0; i < 6; i++ {
		seqs = append(seqs, r.hub.Publish(alarmEvent("a")))
	}
	if st := r.hub.Stats(); st.Buffered != 3 {
		t.Fatalf("buffered %d events, want 3", st.Buffered)
	}
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	send(t, c, msg{"op": "resume", "lastSeq": seqs[1]})
	if got := readOp(t, c); got.op() != "resync" {
		t.Fatalf("got %v, want resync (events %d..%d were dropped)", got, seqs[2], seqs[2])
	}
	send(t, c, msg{"op": "resume", "lastSeq": seqs[2]})
	for _, want := range seqs[3:] {
		if got := readOp(t, c); got.seq() != want {
			t.Fatalf("replayed %v, want seq %d", got, want)
		}
	}
}

func TestSlowClientIsDroppedWithoutBlockingOthers(t *testing.T) {
	r := newRig(t, Config{QueueSize: 32, WriteTimeout: 500 * time.Millisecond})
	slow, _ := r.open("viewer", Subscription{Topic: TopicAlarms}) // never reads again
	fast, _ := r.open("admin", Subscription{Topic: TopicAlarms})
	fast.SetReadLimit(1 << 20)
	slow.SetReadLimit(1 << 20)

	big := json.RawMessage(`{"pad":"` + strings.Repeat("x", 128<<10) + `"}`)
	got := make(chan int64, 1000)
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, b, err := fast.Read(ctx)
			cancel()
			if err != nil {
				t.Logf("fast client read: %v", err)
				close(got)
				return
			}
			// Cheap decoding on purpose (the head of the frame is {"op":"event","seq":N,...}): the
			// reader must keep up with the publisher, also under the race detector.
			head := string(b[:min(len(b), 40)])
			if strings.HasPrefix(head, `{"op":"event","seq":`) {
				n, _ := strconv.ParseInt(strings.SplitN(strings.TrimPrefix(head, `{"op":"event","seq":`), ",", 2)[0], 10, 64)
				got <- n
			}
		}
	}()

	// About 40 MB: more than the sockets of the stalled client can hold, so its queue fills.
	var last int64
	var worst time.Duration
	for i := 0; i < 300; i++ {
		started := time.Now()
		last = r.hub.Publish(Event{Type: TypeAlarmUpdated, Data: big})
		worst = max(worst, time.Since(started))
		time.Sleep(3 * time.Millisecond) // the fast client reads in parallel; it only has to keep up with this pace
	}
	if worst > 200*time.Millisecond {
		t.Fatalf("one Publish took %v: a slow client must not block publishers", worst)
	}
	deadline := time.After(10 * time.Second)
	for seen := int64(0); seen != last; {
		select {
		case seen = <-got:
		case <-deadline:
			t.Fatalf("the fast client stopped at seq %d, want %d", seen, last)
		}
	}
	if d := r.hub.Stats().Dropped; d != 1 {
		t.Fatalf("dropped = %d, want exactly the slow client", d)
	}
	// The slow client was cut off: draining it ends in a close, not in an endless stream.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := slow.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the slow client is still connected")
			}
			break
		}
	}
}

func TestQueueOverflowMarksConnectionSlow(t *testing.T) {
	h := NewHub(Config{QueueSize: 2}, clock.NewFake(time.Now()))
	c := newConn(h, nil, "u", auth.RoleViewer)
	c.subs[1] = Subscription{Topic: TopicAlarms}
	if err := h.register(c); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		h.Publish(alarmEvent("a"))
	}
	select {
	case <-c.slow:
	default:
		t.Fatal("third event did not overflow a queue of 2")
	}
	if h.Stats().Dropped != 1 {
		t.Fatalf("dropped = %d", h.Stats().Dropped)
	}
}

func TestRoleFilter(t *testing.T) {
	r := newRig(t, Config{})
	viewer, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	eng, _ := r.open("engineer", Subscription{Topic: TopicAlarms})
	secret := r.hub.Publish(Event{Type: TypeAlarmUpdated, MinRole: auth.RoleEngineer, Data: json.RawMessage(`{"detail":"engineers only"}`)})
	open := r.hub.Publish(alarmEvent("a1"))

	if got := readOp(t, eng); got.seq() != secret {
		t.Fatalf("engineer got %v, want the restricted event first", got)
	}
	if got := readOp(t, viewer); got.seq() != open {
		t.Fatalf("viewer got %v, want only the public event (seq %d), not %d", got, open, secret)
	}
}

func TestHandshakeAuthAndOrigin(t *testing.T) {
	r := newRig(t, Config{})
	host := strings.TrimPrefix(r.srv.URL, "http://")
	cases := []struct {
		name, sid, origin string
		want              int
	}{
		{"no session", "", "", http.StatusUnauthorized},
		{"unknown session", "nope", "", http.StatusUnauthorized},
		{"cross-site origin with a valid session", "viewer", "https://evil.example", http.StatusForbidden},
		{"same host", "viewer", "http://" + host, http.StatusSwitchingProtocols},
		{"no origin (not a browser page)", "viewer", "", http.StatusSwitchingProtocols},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, resp, err := r.dial(tc.sid, tc.origin)
			if c != nil {
				_ = c.CloseNow()
			}
			if resp == nil || resp.StatusCode != tc.want {
				t.Fatalf("status = %v (err %v), want %d", resp, err, tc.want)
			}
		})
	}
}

func TestOriginPatterns(t *testing.T) {
	r := newRig(t, Config{OriginPatterns: []string{"monitor.example.com", "*.lab.example"}})
	for origin, want := range map[string]int{
		"https://monitor.example.com": http.StatusSwitchingProtocols,
		"https://a.lab.example":       http.StatusSwitchingProtocols,
		"https://example.com":         http.StatusForbidden,
		"null":                        http.StatusForbidden,
	} {
		c, resp, _ := r.dial("viewer", origin)
		if c != nil {
			_ = c.CloseNow()
		}
		if resp == nil || resp.StatusCode != want {
			t.Errorf("origin %q: status %v, want %d", origin, resp, want)
		}
	}
}

func TestConnectionLimits(t *testing.T) {
	r := newRig(t, Config{MaxPerUser: 1, MaxConns: 2})
	r.open("viewer", Subscription{Topic: TopicAlarms})

	// A second tab of the same user is refused after the upgrade, with "try again later".
	c, _, err := r.dial("viewer", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err = c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("second connection of one user ended with %v, want close 1013", err)
	}

	r.open("admin", Subscription{Topic: TopicAlarms})
	_, resp, _ := r.dial("engineer", "")
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("connection over the limit: %v, want 503", resp)
	}
}

func TestSilentClientIsDroppedAfterTwoMissedPings(t *testing.T) {
	r := newRig(t, Config{PingInterval: 50 * time.Millisecond})
	c, _, err := r.dial("viewer", "")
	if err != nil {
		t.Fatal(err)
	}
	// The client never reads, so it never answers the protocol pings.
	deadline := time.Now().Add(3 * time.Second)
	for r.hub.Stats().Clients > 0 {
		if time.Now().After(deadline) {
			t.Fatal("a client that does not answer pings is still connected")
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = c.CloseNow()
}

func TestAnsweringClientStaysAndGetsPingWithSeq(t *testing.T) {
	r := newRig(t, Config{PingInterval: 50 * time.Millisecond})
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	head := r.hub.Publish(Event{Type: TypeIncidentOpened}) // not for this client
	deadline := time.Now().Add(3 * time.Second)
	for {
		m := read(t, c) // reading answers the protocol pings
		if m.op() == "ping" && m.seq() >= head {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no ping carrying the newest seq arrived")
		}
	}
	for until := time.Now().Add(400 * time.Millisecond); time.Now().Before(until); { // many intervals later it is still there
		ctx, cancel := context.WithDeadline(context.Background(), until)
		_, _, _ = c.Read(ctx) // reading answers the pings
		cancel()
	}
	if r.hub.Stats().Clients != 1 {
		t.Fatal("a client that answers pings was dropped")
	}
}

func TestEndedSessionIsClosed(t *testing.T) {
	r := newRig(t, Config{AuthRecheck: 50 * time.Millisecond})
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	r.au.end("viewer")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("closed with %v, want 1008 policy violation", err)
		}
		return
	}
}

func TestIngestIgnoresDuplicatesAndOldSeqs(t *testing.T) {
	h := NewHub(Config{}, clock.NewFake(time.Now()))
	if !h.Ingest(Event{Seq: 10, Type: TypeAlarmOpened}) || h.Ingest(Event{Seq: 10, Type: TypeAlarmOpened}) || h.Ingest(Event{Seq: 9, Type: TypeAlarmOpened}) {
		t.Fatal("Ingest accepted a duplicate or an older seq, or refused the first")
	}
	if h.Last() != 10 {
		t.Fatalf("last = %d", h.Last())
	}
}

func TestLoadSetsTheResumeFloor(t *testing.T) {
	clk := clock.NewFake(time.Now())
	h := NewHub(Config{}, clk)
	h.Load([]*Event{{Seq: 51, Type: TypeAlarmOpened, At: clk.Now()}, {Seq: 52, Type: TypeAlarmOpened, At: clk.Now()}}, 50)
	if h.Last() != 52 {
		t.Fatalf("last = %d", h.Last())
	}
	c := newConn(h, nil, "u", auth.RoleViewer)
	c.subs[1] = Subscription{Topic: TopicAlarms}
	_ = h.register(c)
	c.cursor = 52
	if !h.replay(c, 50) || len(c.out) != 2 {
		t.Fatalf("resume at the floor should replay both loaded events, queued %d", len(c.out))
	}
	if h.replay(c, 49) {
		t.Fatal("resume before the floor must resync")
	}
}

func TestOriginAllowedWithoutRequestHost(t *testing.T) {
	req := httptest.NewRequest("GET", "http://m.example/api/v1/ws", nil)
	req.Header.Set("Origin", "http://M.example")
	if !originAllowed(req, nil) {
		t.Fatal("host comparison must ignore case")
	}
	req.Header.Set("Origin", "::bad")
	if originAllowed(req, nil) {
		t.Fatal("a malformed origin must be refused")
	}
}

// The api server sets read and write timeouts (cmd/vdcm-monitor/server.go).
// net/http clears them when a handler hijacks the connection; this keeps that
// true for the upgrade used here.
func TestConnectionOutlivesServerTimeouts(t *testing.T) {
	hub := NewHub(Config{PingInterval: 100 * time.Millisecond}, clock.Real{})
	mux := http.NewServeMux()
	(&Handler{Hub: hub, Auth: newFakeAuth()}).Register(mux)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	srv.Start()
	defer srv.Close()
	r := &rig{t: t, hub: hub, au: newFakeAuth(), srv: srv}
	c, _ := r.open("viewer", Subscription{Topic: TopicAlarms})
	until := time.Now().Add(1200 * time.Millisecond)
	pings := 0
	for time.Now().Before(until) {
		if m := read(t, c); m.op() == "ping" {
			pings++
		}
	}
	if pings < 5 {
		t.Fatalf("only %d pings in 1.2 s: the connection was cut by the server timeouts", pings)
	}
	hub.Publish(alarmEvent("late"))
	if m := readOp(t, c); m.op() != "event" {
		t.Fatalf("after the timeouts passed: %v", m)
	}
}

func TestFeedControlEventsReachEverySubscriber(t *testing.T) {
	r := newRig(t, Config{})
	vd, _ := r.open("viewer", Subscription{Topic: TopicVDCM, VDCMID: "v-9"})
	seq := r.hub.Publish(Event{Type: TypeFeedResync})
	if got := readOp(t, vd); got.seq() != seq || got["type"] != TypeFeedResync || got["topic"] != "feed" {
		t.Fatalf("a narrow subscription must still get the resync: %v", got)
	}
}
