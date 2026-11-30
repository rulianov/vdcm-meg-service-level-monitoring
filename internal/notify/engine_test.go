package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
)

var t0 = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

type rig struct {
	t     *testing.T
	n     *Notifier
	st    *memStore
	clk   *clock.Fake
	slack *recSender
	teams *recSender
	next  int64
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, st: newMemStore(), clk: clock.NewFake(t0), slack: &recSender{}, teams: &recSender{}}
	r.st.channels["c-slack"] = ChannelRecord{ID: "c-slack", Name: "noc", Type: TypeSlack, Enabled: true}
	r.st.channels["c-teams"] = ChannelRecord{ID: "c-teams", Name: "mgmt", Type: TypeTeams, Enabled: true}
	r.n = &Notifier{Store: r.st, Clock: r.clk, BaseURL: "https://mon.example",
		NewSender: func(typ string, _ ChannelConfig, _ ChannelSecrets) (Sender, error) {
			switch typ {
			case TypeSlack:
				return r.slack, nil
			case TypeTeams:
				return r.teams, nil
			}
			return nil, errors.New("unexpected channel type")
		}}
	return r
}

func (r *rig) rule(id string, f func(*Rule)) Rule {
	rule := Rule{ID: id, Name: "rule " + id, Enabled: true, ChannelIDs: []string{"c-slack"}, GroupWaitS: 30, Position: len(r.st.rules)}
	if f != nil {
		f(&rule)
	}
	r.st.rules = append(r.st.rules, rule)
	return rule
}

func alarm(id, name, sev string) AlarmFacts {
	return AlarmFacts{ID: id, Name: name, Severity: sev, Category: "loss", State: "open", VDCMID: "v1", VDCMName: "vdcm-1",
		EntityName: "SRT in 1", OpenedAt: t0, Services: []ServiceRef{{ID: "s1", Name: "News HD", Tags: []string{"premium"}}}}
}

// emit adds an alarm_event and returns its id.
func (r *rig) emit(kind string, a AlarmFacts, payload string) int64 {
	r.next++
	ev := AlarmEvent{ID: r.next, At: r.clk.Now(), Kind: kind, Alarm: a}
	if payload != "" {
		ev.Payload = json.RawMessage(payload)
	}
	r.st.events = append(r.st.events, ev)
	r.st.alarms[a.ID] = a
	return r.next
}

func (r *rig) tick() {
	r.t.Helper()
	if err := r.n.Tick(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func TestEventMapping(t *testing.T) {
	for _, tc := range []struct {
		name, kind, payload, state string
		want                       Event
		ok                         bool
	}{
		{"raised, now open", "raised", "", "open", EventOpen, true},
		{"raised after the soak", "raised", `{"soaked":true}`, "open", EventOpen, true},
		{"raised, and clearing by the time we look", "raised", "", "clearing", EventOpen, true},
		{"raised, and flapping by the time we look", "raised", "", "flapping", EventOpen, true},
		{"raised on an alarm that is still soaking is not announced", "raised", "", "soaking", "", false},
		{"raised declaring soaking", "raised", `{"state":"soaking"}`, "open", "", false},
		{"soaking starts", "soaking", `{"soakSeconds":15}`, "soaking", "", false},
		{"blip: it never became open", "blip", `{"heldSeconds":3}`, "cleared", "", false},
		{"cleared", "cleared", "", "cleared", EventCleared, true},
		{"flapping starts", "flap_start", `{"transitions":5}`, "flapping", EventFlapping, true},
		{"flapping ends", "flap_end", `{"transitions":9}`, "open", "", false},
		{"a single toggle inside the hold", "flap", `{"to":"on","transitions":2}`, "open", "", false},
		{"severity change is not a notification", "severity_changed", `{"to":"critical"}`, "open", "", false},
		{"binding is not a notification", "bound", `{"state":"open"}`, "open", "", false},
		{"binding without a payload", "bound", "", "open", "", false},
		{"a service joined an open alarm", "bound", `{"serviceAdded":"s2"}`, "open", EventOpen, true},
		{"a service joined a flapping alarm", "bound", `{"serviceAdded":"s2","state":"flapping"}`, "flapping", EventOpen, true},
		{"a service joined an alarm that cleared since: the engine skips it when old", "bound", `{"serviceAdded":"s2"}`, "cleared", EventOpen, true},
		{"a service joined an alarm that is still soaking is not announced", "bound", `{"serviceAdded":"s2"}`, "soaking", "", false},
		{"an empty serviceAdded names nothing", "bound", `{"serviceAdded":""}`, "open", "", false},
		{"serviceAdded must be a string", "bound", `{"serviceAdded":7}`, "open", "", false},
		{"bound payload that is not an object", "bound", `[1]`, "open", "", false},
		{"acknowledgement", "ack", `{"state":"open"}`, "open", "", false},
		{"incident event", "incident", `{"state":"open"}`, "open", "", false},
		{"a kind we do not know", "something_new", `{"state":"open"}`, "open", "", false},
		{"payload is not an object", "raised", `[1]`, "open", EventOpen, true},
	} {
		got, ok := EventFor(tc.kind, json.RawMessage(tc.payload), tc.state)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: got %q,%v want %q,%v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestOneMessagePerRuleForManyAlarms(t *testing.T) {
	r := newRig(t)
	r.rule("r1", nil)
	for i := 0; i < 300; i++ {
		a := alarm(fmt.Sprintf("a%03d", i), "Input lost", "major")
		a.Services = []ServiceRef{{ID: fmt.Sprintf("s%d", i), Name: fmt.Sprintf("Service %d", i)}}
		r.emit("raised", a, "")
	}
	r.tick()
	if got := len(r.slack.sent()); got != 0 {
		t.Fatalf("sent %d messages before the grouping window ended", got)
	}
	r.clk.Advance(31 * time.Second)
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 1 {
		t.Fatalf("want one message for 300 alarms, got %d", len(msgs))
	}
	m := msgs[0]
	if m.Total != 300 || len(m.Alarms) != MaxListed || m.Event != EventOpen || m.Severity != "major" {
		t.Errorf("message = total %d, listed %d, event %s, severity %s", m.Total, len(m.Alarms), m.Event, m.Severity)
	}
	if !strings.Contains(m.Title, "300 alarms") || !strings.Contains(m.Text(), "and 290 more") {
		t.Errorf("title %q / text lack the count:\n%s", m.Title, m.Text())
	}
	if got := len(r.st.deliveriesWhere(StatusSent)); got != 1 {
		t.Errorf("sent deliveries = %d", got)
	}
	if d := r.st.deliveriesWhere(StatusSent)[0]; d.AlarmCount != 300 || len(d.Payload.Alarms) != MaxPayloadAlarms {
		t.Errorf("delivery covers %d alarms, stores %d", d.AlarmCount, len(d.Payload.Alarms))
	}
}

func TestGroupingWindowAnchorsAtTheFirstItem(t *testing.T) {
	r := newRig(t)
	r.rule("r1", nil)
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	r.clk.Advance(10 * time.Second)
	r.emit("raised", alarm("a2", "Output lost", "critical"), "")
	r.tick()
	r.clk.Advance(21 * time.Second) // the first item's window ends, the second's has 9 s to go
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 1 || msgs[0].Total != 2 || msgs[0].Severity != "critical" {
		t.Fatalf("want one message with both alarms and the highest severity, got %+v", msgs)
	}
	// Highest severity first.
	if msgs[0].Alarms[0].Name != "Output lost" {
		t.Errorf("first listed alarm = %q", msgs[0].Alarms[0].Name)
	}
	r.emit("raised", alarm("a3", "Later", "minor"), "")
	r.clk.Advance(time.Minute)
	r.tick()
	r.clk.Advance(time.Minute)
	r.tick()
	if got := len(r.slack.sent()); got != 2 {
		t.Errorf("an alarm after the window needs its own message, got %d messages", got)
	}
}

func TestSoakingIsNeverNotifiedButOpenIs(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.NotifyOnResolve = true })
	a := alarm("a1", "Input lost", "major")
	a.State = "soaking"
	r.emit("raised", a, "")
	r.tick()
	if got := len(r.st.deliveriesWhere("")); got != 0 {
		t.Fatalf("a soaking alarm produced %d deliveries", got)
	}
	a.State = "open"
	a.State = "open"
	r.emit("raised", a, `{"soaked":true}`)
	r.tick()
	if got := len(r.slack.sent()); got != 1 {
		t.Fatalf("open transition sent %d messages", got)
	}
}

func TestResolveOnlyForAnnouncedAlarms(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.NotifyOnResolve = true })
	// Cleared without ever having been announced.
	ghost := alarm("ghost", "Blip", "major")
	ghost.State = "cleared"
	r.emit("cleared", ghost, "")
	r.tick()
	if len(r.slack.sent()) != 0 {
		t.Fatal("a resolve for an alarm nobody was told about was sent")
	}
	a := alarm("a1", "Input lost", "major")
	r.emit("raised", a, "")
	r.tick()
	r.clk.Advance(5 * time.Minute)
	a.State = "cleared"
	end := r.clk.Now()
	a.ClearedAt = &end
	r.emit("cleared", a, "")
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 2 || msgs[1].Event != EventCleared || !strings.Contains(msgs[1].Title, "RESOLVED") {
		t.Fatalf("want an open and a resolved message, got %+v", msgs)
	}
	// Without "also notify on resolve" there is no resolve.
	r2 := newRig(t)
	r2.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r2.emit("raised", alarm("a1", "Input lost", "major"), "")
	r2.tick()
	a.State = "cleared"
	r2.emit("cleared", a, "")
	r2.tick()
	if got := len(r2.slack.sent()); got != 1 {
		t.Errorf("rule without notifyOnResolve sent %d messages", got)
	}
}

func TestRepeatWhileOpenAndUnacknowledged(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.RepeatS = 3600 })
	a := alarm("a1", "Input lost", "major")
	r.emit("raised", a, "")
	r.tick()
	if len(r.slack.sent()) != 1 {
		t.Fatal("no first message")
	}
	r.clk.Advance(59 * time.Minute)
	r.tick()
	if len(r.slack.sent()) != 1 {
		t.Fatal("repeated too early")
	}
	r.clk.Advance(2 * time.Minute)
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 2 || msgs[1].Event != EventRepeat || !strings.Contains(msgs[1].Title, "Still open") {
		t.Fatalf("want a reminder after an hour, got %+v", msgs)
	}
	// Acknowledged: the schedule runs on without sending.
	r.st.acked["a1"] = true
	r.clk.Advance(time.Hour)
	r.tick()
	if len(r.slack.sent()) != 2 {
		t.Fatal("a reminder was sent for an acknowledged alarm")
	}
	// The acknowledgement goes stale (escalation): reminders resume.
	r.st.acked["a1"] = false
	r.clk.Advance(time.Hour)
	r.tick()
	if len(r.slack.sent()) != 3 {
		t.Fatalf("reminders did not resume, %d messages", len(r.slack.sent()))
	}
	// Cleared: no more.
	a.State = "cleared"
	r.st.alarms["a1"] = a
	r.clk.Advance(time.Hour)
	r.tick()
	r.clk.Advance(time.Hour)
	r.tick()
	if len(r.slack.sent()) != 3 {
		t.Fatalf("a reminder was sent for a cleared alarm, %d messages", len(r.slack.sent()))
	}
}

func TestRepeatDisabledWhenZero(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.RepeatS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	r.clk.Advance(48 * time.Hour)
	r.tick()
	if len(r.slack.sent()) != 1 {
		t.Fatalf("got %d messages", len(r.slack.sent()))
	}
}

func TestRetryWithBackoffThenSuccess(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.slack.fail = func(n int) error {
		if n <= 2 {
			return errors.New("HTTP 503")
		}
		return nil
	}
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	d := r.st.deliveriesWhere(StatusFailed)
	if len(d) != 1 || d[0].Attempts != 1 || !d[0].NextAttemptAt.Equal(t0.Add(Backoff(1))) {
		t.Fatalf("after the first failure: %+v", d)
	}
	r.clk.Advance(29 * time.Second)
	r.tick()
	if r.slack.n != 1 {
		t.Fatalf("retried before the back-off: %d calls", r.slack.n)
	}
	r.clk.Advance(2 * time.Second)
	r.tick()
	d = r.st.deliveriesWhere(StatusFailed)
	if len(d) != 1 || d[0].Attempts != 2 || d[0].NextAttemptAt.Sub(r.clk.Now()) != Backoff(2) {
		t.Fatalf("after the second failure: %+v", d)
	}
	r.clk.Advance(Backoff(2) + time.Second)
	r.tick()
	if got := r.st.deliveriesWhere(StatusSent); len(got) != 1 || got[0].Attempts != 3 {
		t.Fatalf("want sent after 3 attempts, got %+v", got)
	}
	if len(r.st.attempts) != 3 || r.st.attempts[0].OK || !r.st.attempts[2].OK || r.st.attempts[0].Error != "HTTP 503" {
		t.Errorf("attempt log = %+v", r.st.attempts)
	}
}

func TestBackoffSchedule(t *testing.T) {
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Errorf("Backoff(%d) = %s, want %s", i+1, got, w)
		}
	}
}

func TestDeadLetterAfterAnHourAndOnPermanentErrors(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.slack.fail = func(int) error { return errors.New("connection refused") }
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	for i := 0; i < 20 && len(r.st.deliveriesWhere(StatusDead)) == 0; i++ {
		r.clk.Advance(Backoff(i+2) + time.Second)
		r.tick()
	}
	d := r.st.deliveriesWhere(StatusDead)
	if len(d) != 1 {
		t.Fatalf("never dead-lettered: %+v", r.st.deliveriesWhere(""))
	}
	if age := r.clk.Now().Sub(d[0].CreatedAt); age < MaxAge || age > MaxAge+20*time.Minute {
		t.Errorf("dead after %s, want about %s", age, MaxAge)
	}
	// A permanent error is dead at once.
	r2 := newRig(t)
	r2.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r2.slack.fail = func(int) error { return Permanent(errors.New("HTTP 404")) }
	r2.emit("raised", alarm("a1", "Input lost", "major"), "")
	r2.tick()
	if d := r2.st.deliveriesWhere(StatusDead); len(d) != 1 || d[0].Attempts != 1 || d[0].LastError != "HTTP 404" {
		t.Errorf("permanent error: %+v", r2.st.deliveriesWhere(""))
	}
}

func TestFailingChannelDoesNotBlockOthers(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.ChannelIDs = []string{"c-slack", "c-teams"} })
	r.slack.fail = func(int) error { return errors.New("down") }
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	if len(r.teams.sent()) != 1 {
		t.Fatal("the healthy channel did not get its message")
	}
	if len(r.st.deliveriesWhere(StatusFailed)) != 1 || len(r.st.deliveriesWhere(StatusSent)) != 1 {
		t.Errorf("deliveries: %+v", r.st.deliveriesWhere(""))
	}
}

func TestNoLossAndNoDuplicateAcrossARestart(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	if err := r.n.Pipeline(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The notifier dies after claiming but before recording the result.
	claimed, _ := r.st.Claim(context.Background(), r.clk.Now(), 10, 2*time.Minute)
	if len(claimed) != 1 {
		t.Fatalf("claimed %d", len(claimed))
	}
	// A new process: no memory, same database, and the cursor was lost.
	fresh := &Notifier{Store: r.st, Clock: r.clk, NewSender: r.n.NewSender}
	r.st.cursor = 0
	if err := fresh.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.slack.sent()) != 0 {
		t.Fatal("sent while the first process still holds the lease")
	}
	r.clk.Advance(3 * time.Minute) // the lease ran out
	if err := fresh.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.slack.sent()) != 1 {
		t.Fatalf("want the delivery sent once after the lease, got %d", len(r.slack.sent()))
	}
	if n := len(r.st.deliveriesWhere("")); n != 1 {
		t.Fatalf("re-reading the events created %d deliveries", n)
	}
}

func TestRateLimitDelaysWithoutCountingAnAttempt(t *testing.T) {
	r := newRig(t)
	ch := r.st.channels["c-slack"]
	ch.Config.RateLimitPerMinute = 6 // one token every 10 s, burst 1
	r.st.channels["c-slack"] = ch
	// Different severities so that the rules do not share a delivery.
	for i := 0; i < 3; i++ {
		i := i
		r.rule(fmt.Sprintf("r%d", i), func(x *Rule) { x.GroupWaitS = 0 })
		_ = i
	}
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	if got := len(r.slack.sent()); got != 1 {
		t.Fatalf("first tick sent %d, want the burst of 1", got)
	}
	queued := r.st.deliveriesWhere(StatusQueued)
	if len(queued) != 2 {
		t.Fatalf("want two deliveries held back, got %+v", r.st.deliveriesWhere(""))
	}
	for _, d := range queued {
		if d.Attempts != 0 || !d.NextAttemptAt.After(t0) {
			t.Errorf("held-back delivery: %+v", d)
		}
	}
	for i := 0; i < 4; i++ {
		r.clk.Advance(10 * time.Second)
		r.tick()
	}
	if got := len(r.slack.sent()); got != 3 {
		t.Errorf("after the delay all three should be out, got %d", got)
	}
}

func TestRulesAreOrderedAndStopOnMatch(t *testing.T) {
	r := newRig(t)
	r.rule("first", func(x *Rule) {
		x.GroupWaitS = 0
		x.ChannelIDs = []string{"c-teams"}
		x.StopOnMatch = true
		x.Match.MinSeverity = "critical"
	})
	r.rule("second", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "critical"), "")
	r.emit("raised", alarm("a2", "Minor thing", "minor"), "")
	r.tick()
	if got := len(r.teams.sent()); got != 1 || r.teams.sent()[0].Alarms[0].ID != "a1" {
		t.Fatalf("critical alarm should go to the first rule only: %+v", r.teams.sent())
	}
	if msgs := r.slack.sent(); len(msgs) != 1 || msgs[0].Alarms[0].ID != "a2" {
		t.Fatalf("stop-on-match let the critical alarm through to the second rule: %+v", msgs)
	}
}

func TestDisabledAndDeletedChannels(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.ChannelIDs = []string{"c-slack", "c-teams", "c-gone"} })
	ch := r.st.channels["c-teams"]
	ch.Enabled = false
	r.st.channels["c-teams"] = ch
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	if len(r.teams.sent()) != 0 || len(r.slack.sent()) != 1 || len(r.st.deliveriesWhere("")) != 1 {
		t.Fatalf("disabled or unknown channels must be skipped: %+v", r.st.deliveriesWhere(""))
	}
	// A channel deleted after the delivery was queued: the delivery dies with a reason.
	r.emit("raised", alarm("a2", "Other", "major"), "")
	if err := r.n.Pipeline(context.Background()); err != nil {
		t.Fatal(err)
	}
	delete(r.st.channels, "c-slack")
	r.tick()
	dead := r.st.deliveriesWhere(StatusDead)
	if len(dead) != 1 || !strings.Contains(dead[0].LastError, "no longer exists") {
		t.Errorf("dead = %+v", dead)
	}
}

func TestLateCommittedEventIsPickedUp(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "First", "major"), "") // id 1
	r.next++                                            // id 2 is allocated by a transaction that has not committed yet
	r.emit("raised", alarm("a3", "Third", "major"), "") // id 3
	r.tick()                                            // the cursor passes 2
	r.st.events = append(r.st.events, AlarmEvent{ID: 2, At: r.clk.Now(), Kind: "raised", Alarm: alarm("a2", "Second", "major")})
	r.tick()
	r.tick()
	var names []string
	for _, m := range r.slack.sent() {
		for _, a := range m.Alarms {
			names = append(names, a.Name)
		}
	}
	if got := strings.Join(names, ","); got != "First,Third,Second" {
		t.Errorf("messages named %q, want each alarm exactly once", got)
	}
}

func TestSuppressionByWindowAndSilence(t *testing.T) {
	win := maintenance.Window{ID: "w1", Reason: "Core switch upgrade", Start: t0.Add(-time.Hour), End: t0.Add(time.Hour), TZ: "UTC",
		Scope: maintenance.Scope{ServiceIDs: []string{"s-maint"}}}
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.st.supp = Suppressors{Windows: []maintenance.Window{win},
		Silences: []Silence{{ID: "sl1", Reason: "known issue", Start: t0.Add(-time.Minute), End: t0.Add(time.Hour), Matcher: SilenceMatcher{AlarmName: "Noisy*"}}}}

	inWindow := alarm("a1", "Input lost", "major")
	inWindow.Services = []ServiceRef{{ID: "s-maint", Name: "Under maintenance"}}
	outside := alarm("a2", "Input lost", "major") // service s1 is not in the window
	noisy := alarm("a3", "Noisy link", "major")
	mixed := alarm("a4", "Input lost", "major")
	mixed.Services = []ServiceRef{{ID: "s-maint", Name: "Under maintenance"}, {ID: "s1", Name: "News HD"}}
	for _, a := range []AlarmFacts{inWindow, outside, noisy, mixed} {
		r.emit("raised", a, "")
	}
	r.tick()

	var delivered []string
	for _, m := range r.slack.sent() {
		for _, a := range m.Alarms {
			delivered = append(delivered, a.ID)
		}
	}
	if strings.Join(delivered, ",") != "a2,a4" {
		t.Errorf("delivered %v, want the alarm outside the window and the one that also affects an uncovered service", delivered)
	}
	sup := r.st.deliveriesWhere(StatusSuppressed)
	if len(sup) != 2 {
		t.Fatalf("suppressed = %+v", sup)
	}
	notes := sup[0].Note + " | " + sup[1].Note
	if !strings.Contains(notes, "maintenance window w1: Core switch upgrade") || !strings.Contains(notes, "silence sl1: known issue") {
		t.Errorf("notes = %q", notes)
	}
	if sup[0].Attempts != 0 {
		t.Error("a suppressed notification counts as an attempt")
	}
}

func TestWindowCreatedDuringTheGroupingWindowStillSuppresses(t *testing.T) {
	r := newRig(t)
	r.rule("r1", nil)
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	r.clk.Advance(10 * time.Second)
	r.st.supp = Suppressors{Silences: []Silence{{ID: "sl1", Start: r.clk.Now(), End: r.clk.Now().Add(time.Hour), Matcher: SilenceMatcher{ServiceID: "s1"}}}}
	r.clk.Advance(25 * time.Second)
	r.tick()
	if len(r.slack.sent()) != 0 || len(r.st.deliveriesWhere(StatusSuppressed)) != 1 {
		t.Fatalf("sent %d, deliveries %+v", len(r.slack.sent()), r.st.deliveriesWhere(""))
	}
}

func TestEndedWindowSuppressesNothing(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.st.supp = Suppressors{Windows: []maintenance.Window{{ID: "w1", Start: t0.Add(-3 * time.Hour), End: t0.Add(-time.Hour), TZ: "UTC",
		Scope: maintenance.Scope{ServiceIDs: []string{"s1"}}}}}
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	if len(r.slack.sent()) != 1 {
		t.Fatal("an ended window suppressed a notification")
	}
}

func TestSuppressedAlarmRemindsAfterTheWindow(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0; x.RepeatS = 1800 })
	r.st.supp = Suppressors{Windows: []maintenance.Window{{ID: "w1", Start: t0.Add(-time.Hour), End: t0.Add(20 * time.Minute), TZ: "UTC",
		Scope: maintenance.Scope{ServiceIDs: []string{"s1"}}}}}
	a := alarm("a1", "Input lost", "major")
	r.emit("raised", a, "")
	r.tick()
	if len(r.slack.sent()) != 0 {
		t.Fatal("sent inside the window")
	}
	r.clk.Advance(31 * time.Minute) // window over, reminder due
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 1 || msgs[0].Event != EventRepeat {
		t.Fatalf("want a reminder after the window, got %+v", msgs)
	}
}

func TestStaleOpenForAnAlarmThatClearedIsSkipped(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	a := alarm("a1", "Input lost", "major")
	r.emit("raised", a, "")
	r.clk.Advance(2 * time.Hour) // the notifier was away
	a.State = "cleared"
	r.st.events[0].Alarm = a
	r.tick()
	if len(r.st.deliveriesWhere("")) != 0 {
		t.Fatal("announced an alarm that was over before the notifier looked")
	}
}

func TestEvaluateDoesNotAdvanceTheCursorWhenStoringFails(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.st.commitErr = errors.New("database down")
	if err := r.n.Evaluate(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	r.st.commitErr = nil
	r.tick()
	if len(r.slack.sent()) != 1 {
		t.Fatal("the event was lost after a failed commit")
	}
}

func TestMessagesNeverContainSecretsFromErrors(t *testing.T) {
	r := newRig(t)
	enc, err := EncryptSecrets(testKeys(t), ChannelSecrets{WebhookURL: "https://hooks.example/services/T000/B000/XXXSECRETXXX"})
	if err != nil {
		t.Fatal(err)
	}
	ch := r.st.channels["c-slack"]
	ch.SecretEnc = enc
	r.st.channels["c-slack"] = ch
	r.n.Keys = testKeys(t)
	r.n.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
		return &recSender{fail: func(int) error {
			return errors.New("Post https://hooks.example/services/T000/B000/XXXSECRETXXX: dial tcp: refused")
		}}, nil
	}
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	d := r.st.deliveriesWhere(StatusFailed)
	if len(d) != 1 || strings.Contains(d[0].LastError, "XXXSECRETXXX") || !strings.Contains(d[0].LastError, "***") {
		t.Fatalf("error text = %q", d[0].LastError)
	}
}

// The whole chain without fakes in the middle: a stored channel with an encrypted
// secret, the real factory and guard, a real HTTP receiver.
func TestRealSlackChannelEndToEnd(t *testing.T) {
	srv, c := mock(t, 200, "ok")
	r := newRig(t)
	keys := testKeys(t)
	enc, err := EncryptSecrets(keys, ChannelSecrets{WebhookURL: srv.URL + "/services/T/B/E2ESECRET"})
	if err != nil {
		t.Fatal(err)
	}
	r.st.channels["c-slack"] = ChannelRecord{ID: "c-slack", Name: "noc", Type: TypeSlack, Enabled: true, SecretEnc: enc}
	r.n.Keys, r.n.NewSender, r.n.Factory = keys, nil, Factory{Guard: devGuard}
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "critical"), "")
	r.tick()
	hits, path, _, body := c.snapshot()
	if hits != 1 || path != "/services/T/B/E2ESECRET" || !strings.Contains(string(body), "Input lost") || !strings.Contains(string(body), "https://mon.example/alarms?alarm=a1") {
		t.Fatalf("receiver saw hits=%d path=%q body=%s", hits, path, body)
	}
	if d := r.st.deliveriesWhere(StatusSent); len(d) != 1 {
		t.Errorf("deliveries: %+v", r.st.deliveriesWhere(""))
	}
	// A guard that no longer allows the address (the configuration was tightened) fails the delivery for good, and says why.
	r2 := newRig(t)
	r2.st.channels["c-slack"] = ChannelRecord{ID: "c-slack", Name: "noc", Type: TypeSlack, Enabled: true, SecretEnc: enc}
	r2.n.Keys, r2.n.NewSender, r2.n.Factory = keys, nil, Factory{Guard: Guard{}}
	r2.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r2.emit("raised", alarm("a1", "Input lost", "critical"), "")
	r2.tick()
	dead := r2.st.deliveriesWhere(StatusDead)
	if len(dead) != 1 || !strings.Contains(dead[0].LastError, "not allowed") || strings.Contains(dead[0].LastError, "E2ESECRET") {
		t.Errorf("want a dead delivery naming the guard, got %+v", r2.st.deliveriesWhere(""))
	}
	// A wrong master key cannot decrypt the secret: permanent, and no secret leaks.
	r3 := newRig(t)
	r3.st.channels["c-slack"] = ChannelRecord{ID: "c-slack", Name: "noc", Type: TypeSlack, Enabled: true, SecretEnc: enc}
	other, _ := cryptoKeys("other-key-other-key-other-key-00")
	r3.n.Keys, r3.n.NewSender, r3.n.Factory = other, nil, Factory{Guard: devGuard}
	r3.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r3.emit("raised", alarm("a1", "Input lost", "critical"), "")
	r3.tick()
	if dead := r3.st.deliveriesWhere(StatusDead); len(dead) != 1 || !strings.Contains(dead[0].LastError, "cannot be decrypted") {
		t.Errorf("wrong key: %+v", r3.st.deliveriesWhere(""))
	}
}

// failWithInfo fails every send with the given error and SendInfo.
type failWithInfo struct {
	info SendInfo
	err  error
}

func (f failWithInfo) Send(context.Context, Message) (SendInfo, error) { return f.info, f.err }

func TestRetryWaitTable(t *testing.T) {
	for _, tc := range []struct {
		attempts   int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, 30 * time.Second},
		{1, 10 * time.Second, 30 * time.Second}, // a shorter request never shortens the back-off
		{1, 30 * time.Second, 30 * time.Second}, // equal
		{1, 5 * time.Minute, 5 * time.Minute},   // longer wins
		{3, 90 * time.Second, 2 * time.Minute},  // the back-off of the third attempt is longer than 90 s
		{3, 6 * time.Minute, 6 * time.Minute},   //
		{2, time.Hour, 15 * time.Minute},        // capped
		{7, 0, 15 * time.Minute},                // the back-off itself is capped at the same 15 minutes
		{7, 20 * time.Minute, 15 * time.Minute}, //
		{1, -time.Minute, 30 * time.Second},     // nonsense is ignored
		{1, 1<<62 - 1, 15 * time.Minute},        // and cannot overflow
	} {
		if got := retryWait(tc.attempts, tc.retryAfter); got != tc.want {
			t.Errorf("retryWait(%d, %s) = %s, want %s", tc.attempts, tc.retryAfter, got, tc.want)
		}
	}
}

func TestRetryAfterMovesTheNextAttempt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		retryAfter time.Duration
		want       time.Duration
	}{
		{"none: the plain back-off", 0, Backoff(1)},
		{"shorter than the back-off", 10 * time.Second, Backoff(1)},
		{"longer than the back-off", 5 * time.Minute, 5 * time.Minute},
		{"capped at 15 minutes", time.Hour, 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.n.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
				return failWithInfo{info: SendInfo{HTTPStatus: 429, RetryAfter: tc.retryAfter}, err: errors.New("HTTP 429")}, nil
			}
			r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
			r.emit("raised", alarm("a1", "Input lost", "major"), "")
			r.tick()
			d := r.st.deliveriesWhere(StatusFailed)
			if len(d) != 1 || d[0].Attempts != 1 || !d[0].NextAttemptAt.Equal(t0.Add(tc.want)) {
				t.Fatalf("after the first failure: %+v, want next attempt at +%s", d, tc.want)
			}
			if len(r.st.attempts) != 1 || r.st.attempts[0].HTTPStatus != 429 {
				t.Errorf("attempt log = %+v", r.st.attempts)
			}
			// Not earlier than asked: nothing is sent just before the time, the retry happens after it.
			r.clk.Advance(tc.want - time.Second)
			r.tick()
			if len(r.st.attempts) != 1 {
				t.Fatalf("retried %s too early", time.Second)
			}
			r.clk.Advance(2 * time.Second)
			r.tick()
			if len(r.st.attempts) != 2 {
				t.Fatalf("not retried after the wait: %d attempts", len(r.st.attempts))
			}
			// The second wait is the back-off of the second attempt, or the request again, whichever is longer.
			d = r.st.deliveriesWhere(StatusFailed)
			if len(d) != 1 || d[0].Attempts != 2 || d[0].NextAttemptAt.Sub(r.clk.Now()) != retryWait(2, tc.retryAfter) {
				t.Errorf("after the second failure: %+v", d)
			}
		})
	}
}

func TestRetryAfterDoesNotRescueAPermanentErrorOrAnOldDelivery(t *testing.T) {
	r := newRig(t)
	r.n.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
		return failWithInfo{info: SendInfo{RetryAfter: time.Minute}, err: Permanent(errors.New("HTTP 403"))}, nil
	}
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	if len(r.st.deliveriesWhere(StatusDead)) != 1 {
		t.Fatalf("a permanent error with Retry-After must be dead: %+v", r.st.deliveriesWhere(""))
	}

	r2 := newRig(t)
	r2.n.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
		return failWithInfo{info: SendInfo{RetryAfter: time.Minute}, err: errors.New("HTTP 429")}, nil
	}
	r2.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r2.emit("raised", alarm("a1", "Input lost", "major"), "")
	r2.tick()
	r2.clk.Advance(MaxAge + time.Second) // an hour old: given up on, whatever the server asks
	r2.st.mu.Lock()
	r2.st.deliveries[0].NextAttemptAt = r2.clk.Now()
	r2.st.mu.Unlock()
	r2.tick()
	if len(r2.st.deliveriesWhere(StatusDead)) != 1 {
		t.Fatalf("an hour-old delivery must be dead: %+v", r2.st.deliveriesWhere(""))
	}
}

// A burst of deliveries on one Graph channel: the first 429 starts the cooldown, the others are told to wait without a request.
func TestGraphThrottleThroughTheEngine(t *testing.T) {
	r := newRig(t)
	r.n.Workers = 1 // deterministic order: the first delivery meets the 429, the rest meet the cooldown
	cfg := gtConfig()
	cfg.RateLimitPerMinute = 600
	r.st.channels["c-mail"] = ChannelRecord{ID: "c-mail", Name: "mail", Type: TypeEmail, Enabled: true, Config: cfg}
	g := newGraphRig(t, cfg)
	g.s.now = r.clk.Now
	g.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		if n == 1 {
			graphReply(w, 429, "ApplicationThrottled", "slow down", map[string]string{"Retry-After": "120"})
			return
		}
		w.WriteHeader(202)
	}
	r.n.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) { return g.s, nil }
	for i := 1; i <= 4; i++ {
		r.rule(fmt.Sprintf("r%d", i), func(x *Rule) { x.GroupWaitS = 0; x.ChannelIDs = []string{"c-mail"} })
	}
	r.emit("raised", alarm("a1", "Input lost", "major"), "")
	r.tick()
	d := r.st.deliveriesWhere(StatusFailed)
	if len(d) != 4 {
		t.Fatalf("want 4 failed deliveries, got %+v", r.st.deliveriesWhere(""))
	}
	if got := len(g.gwCalls()); got != 1 {
		t.Fatalf("Graph was called %d times for a burst of 4; want 1", got)
	}
	for _, x := range d {
		if x.Attempts != 1 || !x.NextAttemptAt.Equal(t0.Add(120*time.Second)) {
			t.Errorf("delivery %s: attempts %d, next %s, want an attempt counted and the retry at +120 s", x.ID, x.Attempts, x.NextAttemptAt.Sub(t0))
		}
	}
	throttled := 0
	for _, a := range r.st.attempts {
		if strings.Contains(a.Error, "throttled, retry in") {
			throttled++
		}
	}
	if throttled != 3 {
		t.Errorf("%d attempts say throttled, want 3: %+v", throttled, r.st.attempts)
	}
	r.clk.Advance(121 * time.Second)
	r.tick()
	if got := len(r.st.deliveriesWhere(StatusSent)); got != 4 {
		t.Fatalf("after the wait %d of 4 were sent: %+v", got, r.st.deliveriesWhere(""))
	}
}
