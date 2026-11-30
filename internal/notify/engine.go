package notify

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
)

// Notifier is the notifier role. One pass is Evaluate (alarm events to items),
// Repeats (reminders), Flush (items to deliveries after the grouping window)
// and Deliver (deliveries to channels). Run loops them.
//
// Delivery is at-least-once: a decision is stored together with the cursor in
// one transaction and carries a de-duplication key, a delivery is leased while
// it is sent, and a lease that runs out puts it back in the queue. A webhook
// receiver can de-duplicate on the delivery ID, which stays the same.
type Notifier struct {
	Store Store
	Clock clock.Clock
	Log   *slog.Logger
	Keys  *crypto.Keyring
	// Factory builds the channel senders; NewSender replaces it in tests.
	Factory   Factory
	NewSender func(typ string, c ChannelConfig, s ChannelSecrets) (Sender, error)
	// BaseURL is the public address of the UI for the links in messages.
	BaseURL string

	// Interval between passes; default 1 s.
	Interval time.Duration
	// Workers bounds the sends in flight; default 8.
	Workers int
	// Lookback is how far back alarm events are read after a downtime; default 24 h.
	Lookback time.Duration
	// StaleAfter: an "opened" event older than this whose alarm has cleared since
	// is dropped instead of announced; default 15 min.
	StaleAfter time.Duration
	// RescanWindow is how many ids below the cursor are read again to catch
	// events whose transaction committed late; default 500.
	RescanWindow int64
	// Lease is how long a claimed delivery is reserved; default 2 min.
	Lease time.Duration

	mu      sync.Mutex
	started bool
	cursor  int64
	seen    map[int64]struct{}
	scanned bool // a full pass ran, so rescans may start below the cursor
	lims    limiters
}

func (n *Notifier) now() time.Time {
	if n.Clock != nil {
		return n.Clock.Now()
	}
	return time.Now()
}

func (n *Notifier) interval() time.Duration {
	if n.Interval > 0 {
		return n.Interval
	}
	return time.Second
}

func (n *Notifier) workers() int {
	if n.Workers > 0 {
		return n.Workers
	}
	return 8
}

func (n *Notifier) dispatcher() *Dispatcher {
	return &Dispatcher{Keys: n.Keys, Factory: n.Factory, NewSender: n.NewSender}
}

func (n *Notifier) logf() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Run loops until ctx is cancelled. Sending runs in its own loop, so a slow or
// failing channel never holds up the evaluation of new alarms.
func (n *Notifier) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		n.loop(ctx, "deliver", func(ctx context.Context) error { return n.Deliver(ctx) })
	}()
	lastPurge := time.Time{}
	n.loop(ctx, "evaluate", func(ctx context.Context) error {
		err := n.Pipeline(ctx)
		if now := n.now(); now.Sub(lastPurge) > time.Hour {
			lastPurge = now
			if perr := n.Store.Purge(ctx, now); perr != nil && err == nil {
				err = perr
			}
		}
		return err
	})
	wg.Wait()
}

func (n *Notifier) loop(ctx context.Context, name string, pass func(context.Context) error) {
	failures := 0
	for ctx.Err() == nil {
		if err := pass(ctx); err != nil && ctx.Err() == nil {
			failures++
			if failures == 1 || failures%60 == 0 { // do not log the same outage every second
				n.logf().Warn("notifier pass failed", "pass", name, "error", err.Error(), "failures", failures)
			}
		} else {
			failures = 0
		}
		select {
		case <-ctx.Done():
		case <-time.After(n.interval()):
		}
	}
}

// Pipeline is Evaluate, Repeats and Flush in order.
func (n *Notifier) Pipeline(ctx context.Context) error {
	for _, step := range []func(context.Context) error{n.Evaluate, n.Repeats, n.Flush} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Tick is one full pass including sending (tests and tools).
func (n *Notifier) Tick(ctx context.Context) error {
	if err := n.Pipeline(ctx); err != nil {
		return err
	}
	return n.Deliver(ctx)
}

// ---- evaluate ----------------------------------------------------------------

const eventBatch = 500

// kindBound is the alarm_event kind written when the alarm gains a binding; see EventFor.
const kindBound = "bound"

func itemKey(e Event, alarmID, ruleID, channelID string) string {
	return fmt.Sprintf("%s:%s:%s:%s", e, alarmID, ruleID, channelID)
}

// Evaluate reads the alarm events after the cursor and stores what they cause.
func (n *Notifier) Evaluate(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.started {
		c, err := n.Store.Cursor(ctx)
		if err != nil {
			return fmt.Errorf("reading the cursor: %w", err)
		}
		n.cursor, n.started, n.seen = c, true, map[int64]struct{}{}
	}
	now := n.now()
	low, limit := n.cursor, eventBatch
	if n.scanned {
		window := n.RescanWindow
		if window == 0 {
			window = 500
		}
		if low -= window; low < 0 {
			low = 0
		}
		limit += int(window) // the rows already seen must not crowd out new ones
	}
	lookback := n.Lookback
	if lookback <= 0 {
		lookback = 24 * time.Hour
	}
	events, err := n.Store.EventsAfter(ctx, low, now.Add(-lookback), limit)
	if err != nil {
		return fmt.Errorf("reading alarm events: %w", err)
	}
	var fresh []AlarmEvent
	for _, ev := range events {
		if _, dup := n.seen[ev.ID]; !dup {
			fresh = append(fresh, ev)
		}
	}
	n.scanned = true
	if len(fresh) == 0 {
		return nil
	}
	rules, err := n.Store.Rules(ctx)
	if err != nil {
		return fmt.Errorf("reading the rules: %w", err)
	}
	maxID := n.cursor
	for _, ev := range fresh {
		if ev.ID > maxID {
			maxID = ev.ID
		}
	}
	plan := Plan{Cursor: maxID}
	if len(rules) > 0 {
		chans, err := n.Store.EnabledChannels(ctx)
		if err != nil {
			return fmt.Errorf("reading the channels: %w", err)
		}
		supp, err := n.Store.Suppressors(ctx, now)
		if err != nil {
			return fmt.Errorf("reading windows and silences: %w", err)
		}
		announced, err := n.announcedFor(ctx, fresh, rules)
		if err != nil {
			return err
		}
		plan = n.plan(fresh, rules, chans, supp, announced, now)
		plan.Cursor = maxID
	}
	if err := n.Store.Commit(ctx, plan); err != nil {
		return fmt.Errorf("storing the plan: %w", err)
	}
	for _, ev := range fresh {
		n.seen[ev.ID] = struct{}{}
	}
	if maxID > n.cursor {
		n.cursor = maxID
	}
	for id := range n.seen { // keep the set the size of the rescan window
		if id < n.cursor-4*eventBatch {
			delete(n.seen, id)
		}
	}
	if len(plan.Items)+len(plan.Suppressed) > 0 {
		n.logf().Info("notifications planned", "queued", len(plan.Items), "suppressed", len(plan.Suppressed), "events", len(fresh))
	}
	return nil
}

// announcedFor looks up, for the cleared events, which rules announced the alarm.
func (n *Notifier) announcedFor(ctx context.Context, events []AlarmEvent, rules []Rule) (map[RuleAlarm]bool, error) {
	var pairs []RuleAlarm
	seen := map[RuleAlarm]bool{}
	for _, ev := range events {
		if e, ok := EventFor(ev.Kind, ev.Payload, ev.Alarm.State); !ok || (e != EventCleared && ev.Kind != kindBound) {
			continue
		}
		for _, r := range rules {
			p := RuleAlarm{r.ID, ev.Alarm.ID}
			if !seen[p] {
				seen[p] = true
				pairs = append(pairs, p)
			}
		}
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	got, err := n.Store.Announced(ctx, pairs)
	if err != nil {
		return nil, fmt.Errorf("reading announced alarms: %w", err)
	}
	return got, nil
}

// plan decides, for every event and every rule in order, what to tell whom.
func (n *Notifier) plan(events []AlarmEvent, rules []Rule, chans map[string]bool, supp Suppressors, announced map[RuleAlarm]bool, now time.Time) Plan {
	stale := n.StaleAfter
	if stale <= 0 {
		stale = 15 * time.Minute
	}
	var p Plan
	opened := map[RuleAlarm]bool{} // the rules that planned an open for the alarm in this pass
	for _, ev := range events {
		e, ok := EventFor(ev.Kind, ev.Payload, ev.Alarm.State)
		if !ok {
			continue
		}
		if e == EventOpen && ev.Alarm.State == "cleared" && now.Sub(ev.At) > stale {
			continue // opened and gone while the notifier was away: nothing to announce
		}
		for _, r := range rules {
			pair := RuleAlarm{r.ID, ev.Alarm.ID}
			// A service joined an open alarm: a rule that has already planned or announced it is not told again, and
			// its reminder clock is not reset.
			if ev.Kind == kindBound && (announced[pair] || opened[pair]) {
				continue
			}
			if e == EventCleared && announced[pair] {
				p.States = append(p.States, StateUpdate{RuleAlarm: pair, NextRepeatAt: nil})
			}
			if !r.Matches(ev.Alarm, e, now) {
				continue
			}
			if e == EventCleared && !announced[pair] {
				continue // a resolve for something nobody was told about
			}
			var live bool
			for _, ch := range r.ChannelIDs {
				if !chans[ch] {
					continue
				}
				it := Item{DedupeKey: itemKey(e, ev.Alarm.ID, r.ID, ch), RuleID: r.ID, ChannelID: ch, AlarmID: ev.Alarm.ID,
					Event: e, EventAt: ev.At, ReadyAt: now.Add(time.Duration(r.GroupWaitS) * time.Second), Facts: ev.Alarm}
				if s, muted := muted(supp, ev.Alarm, ev.At, now); muted {
					p.Suppressed = append(p.Suppressed, suppressedItem(it, r.Name, s, now))
					continue
				}
				live = true
				p.Items = append(p.Items, it)
			}
			if e == EventOpen {
				opened[pair] = true
			}
			if e == EventOpen || e == EventFlapping {
				st := StateUpdate{RuleAlarm: pair, Announced: live}
				if r.RepeatS > 0 {
					t := now.Add(time.Duration(r.RepeatS) * time.Second)
					st.NextRepeatAt = &t
				}
				p.States = append(p.States, st)
			}
			if r.StopOnMatch {
				break
			}
		}
	}
	return p
}

// muted checks the suppressors at the time of the event and at the time of
// planning: an alarm raised inside a window stays muted after the window ended
// if its notification is only now being decided, and a silence created after the
// event but before the decision applies.
func muted(s Suppressors, f AlarmFacts, eventAt, now time.Time) (Suppression, bool) {
	if sup, ok := s.Check(f, now); ok {
		return sup, true
	}
	return s.Check(f, eventAt)
}

func suppressedItem(it Item, ruleName string, s Suppression, now time.Time) SuppressedItem {
	return SuppressedItem{Item: it, Delivery: Delivery{
		ID: newID(), CreatedAt: now, ChannelID: it.ChannelID, RuleID: it.RuleID, Event: it.Event,
		Status: StatusSuppressed, Note: s.Note(), NextAttemptAt: now, AlarmCount: 1,
		Payload: DeliveryPayload{Rule: ruleName, Event: it.Event, Alarms: []AlarmFacts{it.Facts}, Total: 1},
	}}
}

// ---- repeats -------------------------------------------------------------------

// Repeats queues the reminders that are due. An alarm that is acknowledged, no
// longer open, or no longer matched by its rule gets none; an acknowledgement
// that becomes stale (the incident escalated) lets them resume, because the
// schedule keeps running while it holds.
func (n *Notifier) Repeats(ctx context.Context) error {
	now := n.now()
	cands, err := n.Store.RepeatCandidates(ctx, now, 200)
	if err != nil || len(cands) == 0 {
		return err
	}
	rules, err := n.Store.Rules(ctx)
	if err != nil {
		return err
	}
	byID := map[string]Rule{}
	for _, r := range rules {
		byID[r.ID] = r
	}
	chans, err := n.Store.EnabledChannels(ctx)
	if err != nil {
		return err
	}
	supp, err := n.Store.Suppressors(ctx, now)
	if err != nil {
		return err
	}
	var p Plan
	for _, c := range cands {
		r, ok := byID[c.RuleID]
		open := c.Alarm.State == "open" || c.Alarm.State == "flapping" || c.Alarm.State == "clearing" // clearing is still held open
		if !ok || !open || r.RepeatS <= 0 {
			p.States = append(p.States, StateUpdate{RuleAlarm: c.RuleAlarm, Repeats: c.Repeats, NextRepeatAt: nil})
			continue
		}
		next := now.Add(time.Duration(r.RepeatS) * time.Second)
		if c.Acked || !r.Match.MatchesAlarm(c.Alarm, now) {
			p.States = append(p.States, StateUpdate{RuleAlarm: c.RuleAlarm, Repeats: c.Repeats, NextRepeatAt: &next})
			continue
		}
		count := c.Repeats + 1
		var live bool
		for _, ch := range r.ChannelIDs {
			if !chans[ch] {
				continue
			}
			it := Item{DedupeKey: fmt.Sprintf("%s:%s:%s:%s:%d", EventRepeat, c.AlarmID, r.ID, ch, count), RuleID: r.ID, ChannelID: ch,
				AlarmID: c.AlarmID, Event: EventRepeat, EventAt: now, ReadyAt: now.Add(time.Duration(r.GroupWaitS) * time.Second), Facts: c.Alarm}
			if s, m := supp.Check(c.Alarm, now); m {
				p.Suppressed = append(p.Suppressed, suppressedItem(it, r.Name, s, now))
				continue
			}
			live = true
			p.Items = append(p.Items, it)
		}
		p.States = append(p.States, StateUpdate{RuleAlarm: c.RuleAlarm, Announced: live, Repeats: count, NextRepeatAt: &next})
	}
	return n.Store.Commit(ctx, p)
}

// ---- flush ---------------------------------------------------------------------

type bucket struct {
	rule, channel string
	event         Event
}

// Flush turns the pending items whose grouping window has ended into
// deliveries: one per (rule, channel, event), however many alarms it covers.
// Items muted since they were planned become suppressed log entries.
func (n *Notifier) Flush(ctx context.Context) error {
	now := n.now()
	rules, err := n.Store.Rules(ctx)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, r := range rules {
		names[r.ID] = r.Name
	}
	supp, err := n.Store.Suppressors(ctx, now)
	if err != nil {
		return err
	}
	return n.Store.FlushPending(ctx, now, 2000, func(items []StoredItem) ([]FlushGroup, error) {
		var order []bucket
		live := map[bucket][]StoredItem{}
		var out []FlushGroup
		for _, it := range items {
			if s, m := supp.Check(it.Facts, now); m {
				d := suppressedItem(it.Item, names[it.RuleID], s, now).Delivery
				out = append(out, FlushGroup{Delivery: d, ItemIDs: []int64{it.ID}})
				continue
			}
			b := bucket{it.RuleID, it.ChannelID, it.Event}
			if _, ok := live[b]; !ok {
				order = append(order, b)
			}
			live[b] = append(live[b], it)
		}
		for _, b := range order {
			its := live[b]
			sort.SliceStable(its, func(i, j int) bool { return its[i].EventAt.Before(its[j].EventAt) })
			pl := DeliveryPayload{Rule: names[b.rule], Event: b.event, Total: len(its)}
			ids := make([]int64, 0, len(its))
			for _, it := range its {
				ids = append(ids, it.ID)
				if len(pl.Alarms) < MaxPayloadAlarms {
					pl.Alarms = append(pl.Alarms, it.Facts)
				}
			}
			out = append(out, FlushGroup{ItemIDs: ids, Delivery: Delivery{
				ID: newID(), CreatedAt: now, ChannelID: b.channel, RuleID: b.rule, Event: b.event,
				Status: StatusQueued, NextAttemptAt: now, Payload: pl, AlarmCount: len(its)}})
		}
		// Oldest first, so that an "opened" is queued before the "resolved" that follows it.
		sort.SliceStable(out, func(i, j int) bool { return firstAt(out[i]) < firstAt(out[j]) })
		return out, nil
	})
}

func firstAt(g FlushGroup) int64 {
	if len(g.ItemIDs) == 0 {
		return 0
	}
	return g.ItemIDs[0]
}

// ---- deliver -------------------------------------------------------------------

// Deliver sends the deliveries that are due, in parallel across channels.
func (n *Notifier) Deliver(ctx context.Context) error {
	now := n.now()
	lease := n.Lease
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	ds, err := n.Store.Claim(ctx, now, n.workers()*4, lease)
	if err != nil || len(ds) == 0 {
		return err
	}
	sem := make(chan struct{}, n.workers())
	var wg sync.WaitGroup
	for _, d := range ds {
		sem <- struct{}{}
		wg.Add(1)
		go func(d Delivery) {
			defer func() { <-sem; wg.Done() }()
			if err := n.deliverOne(ctx, d); err != nil && ctx.Err() == nil {
				n.logf().Warn("recording a delivery failed", "delivery", d.ID, "error", err.Error())
			}
		}(d)
	}
	wg.Wait()
	return nil
}

func (n *Notifier) deliverOne(ctx context.Context, d Delivery) error {
	now := n.now()
	fin := Finish{Delivery: d}
	fail := func(status, msg string) error {
		fin.Status, fin.LastError = status, msg
		fin.Attempt = Attempt{DeliveryID: d.ID, At: now, OK: false, Error: msg}
		return n.Store.Finish(ctx, fin)
	}
	rec, err := n.Store.Channel(ctx, d.ChannelID)
	if err != nil {
		return fail(StatusDead, "the channel no longer exists")
	}
	if !rec.Enabled {
		return fail(StatusDead, "the channel is disabled")
	}
	if wait := n.lims.wait(rec.ID, rec.Config.RateLimitPerMinute, now); wait > 0 {
		// Over the channel's rate limit: not an attempt, just later.
		fin.Status, fin.NextAttemptAt, fin.LastError = StatusQueued, now.Add(wait), d.LastError
		return n.Store.Finish(ctx, fin)
	}
	msg := BuildMessage(d.ID, d.Payload, n.BaseURL, now)
	started := time.Now()
	info, serr := n.dispatcher().Send(ctx, rec, msg)
	at := Attempt{DeliveryID: d.ID, At: now, OK: serr == nil, HTTPStatus: info.HTTPStatus, DurationMS: int(time.Since(started).Milliseconds())}
	fin.Attempt = at
	if serr == nil {
		fin.Status = StatusSent
		return n.Store.Finish(ctx, fin)
	}
	at.Error = serr.Error()
	fin.Attempt, fin.LastError = at, serr.Error()
	switch attempts := d.Attempts + 1; {
	case IsPermanent(serr), now.Sub(d.CreatedAt) >= MaxAge:
		fin.Status = StatusDead
	default:
		fin.Status, fin.NextAttemptAt = StatusFailed, now.Add(retryWait(attempts, info.RetryAfter))
	}
	return n.Store.Finish(ctx, fin)
}

// maxRetryWait caps the wait before the next attempt, whatever a server asked for (the same 15 minutes as the back-off).
const maxRetryWait = 15 * time.Minute

// retryWait is the wait after the given number of failed attempts: the back-off, or what the server asked for in Retry-After if
// that is longer, but never more than maxRetryWait. A wait the server asked for still counts as an attempt.
func retryWait(attempts int, retryAfter time.Duration) time.Duration {
	wait := Backoff(attempts)
	if retryAfter > wait {
		wait = retryAfter
	}
	if wait > maxRetryWait {
		wait = maxRetryWait
	}
	return wait
}
