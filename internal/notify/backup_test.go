package notify

import (
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/maintenance"
)

// While a backup service is on air, an alarm of its chain affects the backup service and the main service
// (docs/PROPOSAL_BACKUP_SERVICE.md section 5). Rules are scoped by service tags here: "main" and "backup".

var (
	mainSvc   = ServiceRef{ID: "s-main", Name: "FIESTA", Tags: []string{"main"}}
	backupSvc = ServiceRef{ID: "s-backup", Name: "Jackpot", Tags: []string{"backup"}}
)

// chainAlarm is an alarm of the backup chain: the entity is a member of the backup service only.
func chainAlarm(id string, services ...ServiceRef) AlarmFacts {
	a := alarm(id, "Output lost", "major")
	a.Services = services
	return a
}

// byRule lists the rules that sent a message, with the number of messages each.
func byRule(r *rig) map[string]int {
	out := map[string]int{}
	for _, m := range r.slack.sent() {
		out[strings.TrimPrefix(m.Rule, "rule ")]++
	}
	return out
}

func backupRules(r *rig) {
	r.rule("main", func(x *Rule) { x.GroupWaitS = 0; x.Match.ServiceTags = []string{"main"} })
	r.rule("backup", func(x *Rule) { x.GroupWaitS = 0; x.Match.ServiceTags = []string{"backup"} })
	r.rule("both", func(x *Rule) { x.GroupWaitS = 0; x.Match.ServiceTags = []string{"main", "backup"} })
}

func TestChainAlarmNotifiesUnderBothServicesRulesOnce(t *testing.T) {
	r := newRig(t)
	backupRules(r)
	r.emit("raised", chainAlarm("a1", backupSvc, mainSvc), "")
	r.tick()
	got := byRule(r)
	if len(got) != 3 || got["main"] != 1 || got["backup"] != 1 || got["both"] != 1 {
		t.Fatalf("messages per rule = %v, want one each", got)
	}
	// Reading the same event again (a lost cursor) sends nothing more.
	r.st.cursor = 0
	r.n.started = false
	r.tick()
	if n := len(r.slack.sent()); n != 3 {
		t.Errorf("messages after a replay = %d", n)
	}
}

func TestBoundEventNotifiesOnlyTheNewlyMatchingRules(t *testing.T) {
	r := newRig(t)
	backupRules(r)
	a := chainAlarm("a1", backupSvc)
	r.emit("raised", a, "")
	r.tick()
	got := byRule(r)
	if len(got) != 2 || got["backup"] != 1 || got["both"] != 1 {
		t.Fatalf("before the backup went on air: %v", got)
	}

	// The backup goes on air: the main service joins the open alarm.
	r.clk.Advance(2 * time.Minute)
	a.Services = []ServiceRef{backupSvc, mainSvc}
	r.emit("bound", a, `{"serviceAdded":"s-main"}`)
	r.tick()
	got = byRule(r)
	if len(got) != 3 || got["main"] != 1 || got["backup"] != 1 || got["both"] != 1 {
		t.Fatalf("after the bound event: %v, want main to be the only new message", got)
	}
	if st := r.st.states[RuleAlarm{"main", "a1"}]; st == nil || !st.announced {
		t.Error("the main rule did not record that it announced the alarm")
	}

	// Another service joining, or the same event again, tells nobody twice.
	r.emit("bound", a, `{"serviceAdded":"s-other"}`)
	r.tick()
	r.st.cursor = 0
	r.n.started = false
	r.tick()
	if n := len(r.slack.sent()); n != 3 {
		t.Errorf("messages = %d, want 3", n)
	}
}

func TestBoundEventDoesNotResetTheReminderClock(t *testing.T) {
	r := newRig(t)
	r.rule("backup", func(x *Rule) { x.GroupWaitS = 0; x.RepeatS = 3600; x.Match.ServiceTags = []string{"backup"} })
	a := chainAlarm("a1", backupSvc)
	r.emit("raised", a, "")
	r.tick()
	pair := RuleAlarm{"backup", "a1"}
	want := *r.st.states[pair].next

	r.clk.Advance(20 * time.Minute)
	a.Services = []ServiceRef{backupSvc, mainSvc}
	r.emit("bound", a, `{"serviceAdded":"s-main"}`)
	r.tick()
	if got := r.st.states[pair].next; got == nil || !got.Equal(want) {
		t.Errorf("next reminder = %v, want it unchanged at %v", got, want)
	}
	if n := len(r.slack.sent()); n != 1 {
		t.Errorf("messages = %d, want 1", n)
	}
}

func TestBoundEventInTheSameBatchAsTheRaiseSendsOnce(t *testing.T) {
	r := newRig(t)
	backupRules(r)
	a := chainAlarm("a1", backupSvc, mainSvc)
	r.emit("raised", a, "")
	r.emit("bound", a, `{"serviceAdded":"s-main"}`)
	r.tick()
	got := byRule(r)
	if len(got) != 3 || got["main"] != 1 || got["backup"] != 1 || got["both"] != 1 {
		t.Fatalf("messages per rule = %v", got)
	}
}

func TestBoundEventWithoutServiceAddedIsIgnored(t *testing.T) {
	r := newRig(t)
	backupRules(r)
	a := chainAlarm("a1", backupSvc, mainSvc)
	r.emit("bound", a, `{"state":"open"}`)
	r.emit("bound", a, "")
	r.tick()
	if n := len(r.slack.sent()); n != 0 {
		t.Errorf("a binding without serviceAdded sent %d messages", n)
	}
}

func TestBoundEventForAnAlarmStillSoakingOrClearedLongAgo(t *testing.T) {
	r := newRig(t)
	backupRules(r)
	soaking := chainAlarm("a1", backupSvc, mainSvc)
	soaking.State = "soaking"
	r.emit("bound", soaking, `{"serviceAdded":"s-main"}`)
	gone := chainAlarm("a2", backupSvc, mainSvc)
	gone.State = "cleared"
	r.emit("bound", gone, `{"serviceAdded":"s-main"}`)
	r.clk.Advance(time.Hour)
	r.tick()
	if n := len(r.slack.sent()); n != 0 {
		t.Errorf("sent %d messages for an unconfirmed or long gone alarm", n)
	}
}

// A window on the backup service alone does not mute an alarm of the active chain: the alarm also affects the main
// service, which is on air, and a window covers an alarm only when every service it affects is in scope. A window
// on either service alone is not enough; one on both mutes it.
func TestWindowOnTheBackupServiceAloneDoesNotMuteAChainAlarm(t *testing.T) {
	win := func(ids ...string) maintenance.Window {
		return maintenance.Window{ID: "w1", Reason: "backup encoder upgrade", Start: t0.Add(-time.Hour), End: t0.Add(time.Hour), TZ: "UTC",
			Scope: maintenance.Scope{ServiceIDs: ids}}
	}
	chain := chainAlarm("a1", backupSvc, mainSvc)
	for _, tc := range []struct {
		name  string
		ids   []string
		alarm AlarmFacts
		muted bool
	}{
		{"backup only, chain alarm on air", []string{"s-backup"}, chain, false},
		{"main only, chain alarm on air", []string{"s-main"}, chain, false},
		{"both services", []string{"s-backup", "s-main"}, chain, true},
		{"backup only, standby (no derived service)", []string{"s-backup"}, chainAlarm("a2", backupSvc), true},
	} {
		r := newRig(t)
		r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
		r.st.supp = Suppressors{Windows: []maintenance.Window{win(tc.ids...)}}
		r.emit("raised", tc.alarm, "")
		r.tick()
		sent, suppressed := len(r.slack.sent()), len(r.st.deliveriesWhere(StatusSuppressed))
		if tc.muted && (sent != 0 || suppressed != 1) || !tc.muted && (sent != 1 || suppressed != 0) {
			t.Errorf("%s: sent %d, suppressed %d, want muted=%v", tc.name, sent, suppressed, tc.muted)
		}
	}
}

func TestServiceNamesOfAChainAlarmListBoth(t *testing.T) {
	r := newRig(t)
	r.rule("r1", func(x *Rule) { x.GroupWaitS = 0 })
	r.emit("raised", chainAlarm("a1", backupSvc, mainSvc), "")
	r.tick()
	msgs := r.slack.sent()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d", len(msgs))
	}
	got := append([]string(nil), msgs[0].Alarms[0].Services...)
	sort.Strings(got)
	if strings.Join(got, ",") != "FIESTA,Jackpot" {
		t.Errorf("services = %v", got)
	}
}
