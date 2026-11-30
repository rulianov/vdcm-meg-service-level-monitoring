package notify

import (
	"net"
	"testing"
	"time"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/servicegroup"
)

func TestRuleMatching(t *testing.T) {
	base := AlarmFacts{ID: "a1", Name: "SRT Input Link Lost", Severity: "major", Category: "etr290_p1", VDCMID: "v1", HAGroupID: "g1",
		Services: []ServiceRef{{ID: "s1", Name: "News", Tags: []string{"Premium", "uhd"}}}}
	noon := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) // a Friday
	rule := func(f func(*Rule)) Rule {
		r := Rule{Enabled: true}
		if f != nil {
			f(&r)
		}
		return r
	}
	for _, tc := range []struct {
		name  string
		rule  Rule
		alarm func(*AlarmFacts)
		event Event
		now   time.Time
		want  bool
	}{
		{"empty rule matches an opened alarm", rule(nil), nil, EventOpen, noon, true},
		{"disabled rule", rule(func(r *Rule) { r.Enabled = false }), nil, EventOpen, noon, false},
		{"default events are open only", rule(nil), nil, EventFlapping, noon, false},
		{"cleared needs the flag or the event", rule(nil), nil, EventCleared, noon, false},
		{"cleared with notifyOnResolve", rule(func(r *Rule) { r.NotifyOnResolve = true }), nil, EventCleared, noon, true},
		{"cleared listed as an event", rule(func(r *Rule) { r.Match.Events = []string{"open", "cleared"} }), nil, EventCleared, noon, true},
		{"flapping listed", rule(func(r *Rule) { r.Match.Events = []string{"flapping"} }), nil, EventFlapping, noon, true},
		{"open not listed when only flapping is", rule(func(r *Rule) { r.Match.Events = []string{"flapping"} }), nil, EventOpen, noon, false},
		{"reminders are not matched as events", rule(nil), nil, EventRepeat, noon, false},

		{"severity at the floor", rule(func(r *Rule) { r.Match.MinSeverity = "major" }), nil, EventOpen, noon, true},
		{"severity below the floor", rule(func(r *Rule) { r.Match.MinSeverity = "critical" }), nil, EventOpen, noon, false},
		{"severity above the floor", rule(func(r *Rule) { r.Match.MinSeverity = "warning" }), nil, EventOpen, noon, true},
		{"unknown alarm severity never passes a floor", rule(func(r *Rule) { r.Match.MinSeverity = "info" }), func(a *AlarmFacts) { a.Severity = "weird" }, EventOpen, noon, false},

		{"category P1", rule(func(r *Rule) { r.Match.Categories = []string{"etr290_p1"} }), nil, EventOpen, noon, true},
		{"category P2 only", rule(func(r *Rule) { r.Match.Categories = []string{"etr290_p2", "etr290_p3"} }), nil, EventOpen, noon, false},

		{"tag match ignores case", rule(func(r *Rule) { r.Match.ServiceTags = []string{"premium"} }), nil, EventOpen, noon, true},
		{"tag of another service", rule(func(r *Rule) { r.Match.ServiceTags = []string{"basic"} }), nil, EventOpen, noon, false},
		{"tag condition and an alarm without services", rule(func(r *Rule) { r.Match.ServiceTags = []string{"premium"} }), func(a *AlarmFacts) { a.Services = nil }, EventOpen, noon, false},

		{"vDCM listed", rule(func(r *Rule) { r.Match.VDCMIDs = []string{"v0", "v1"} }), nil, EventOpen, noon, true},
		{"vDCM not listed", rule(func(r *Rule) { r.Match.VDCMIDs = []string{"v2"} }), nil, EventOpen, noon, false},
		{"HA group listed", rule(func(r *Rule) { r.Match.HAGroupIDs = []string{"g1"} }), nil, EventOpen, noon, true},
		{"HA group condition, vDCM in none", rule(func(r *Rule) { r.Match.HAGroupIDs = []string{"g1"} }), func(a *AlarmFacts) { a.HAGroupID = "" }, EventOpen, noon, false},

		{"name pattern is a case-insensitive regexp", rule(func(r *Rule) { r.Match.AlarmNamePattern = `^srt .* lost$` }), nil, EventOpen, noon, true},
		{"name pattern no match", rule(func(r *Rule) { r.Match.AlarmNamePattern = `^RIST` }), nil, EventOpen, noon, false},
		{"broken pattern never matches", rule(func(r *Rule) { r.Match.AlarmNamePattern = `([` }), nil, EventOpen, noon, false},

		{"all conditions together", rule(func(r *Rule) {
			r.Match = Match{MinSeverity: "major", Categories: []string{"etr290_p1"}, ServiceTags: []string{"uhd"}, VDCMIDs: []string{"v1"}, AlarmNamePattern: "link"}
		}), nil, EventOpen, noon, true},
		{"one failing condition fails the rule", rule(func(r *Rule) {
			r.Match = Match{MinSeverity: "major", Categories: []string{"etr290_p1"}, ServiceTags: []string{"uhd"}, VDCMIDs: []string{"v2"}}
		}), nil, EventOpen, noon, false},

		{"schedule inside", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "08:00", To: "18:00"} }), nil, EventOpen, noon, true},
		{"schedule outside", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "13:00", To: "18:00"} }), nil, EventOpen, noon, false},
		{"schedule in another time zone", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "Asia/Tokyo", From: "20:00", To: "23:00"} }), nil, EventOpen, noon, true},
		{"schedule weekday listed", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", Days: []int{5}, From: "00:00", To: "24:00"} }), nil, EventOpen, noon, true},
		{"schedule weekday not listed", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", Days: []int{6, 7}, From: "00:00", To: "24:00"} }), nil, EventOpen, noon, false},
		{"overnight schedule, evening part", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "22:00", To: "06:00"} }), nil, EventOpen, time.Date(2026, 11, 6, 23, 0, 0, 0, time.UTC), true},
		{"overnight schedule, morning part", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "22:00", To: "06:00"} }), nil, EventOpen, time.Date(2026, 11, 7, 5, 59, 0, 0, time.UTC), true},
		{"overnight schedule, daytime", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "22:00", To: "06:00"} }), nil, EventOpen, noon, false},
		{"overnight schedule: the day listed is the day it starts (Friday night into Saturday)", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", Days: []int{5}, From: "22:00", To: "06:00"} }), nil, EventOpen, time.Date(2026, 11, 7, 3, 0, 0, 0, time.UTC), true},
		{"overnight schedule: Saturday night is not Friday's", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", Days: []int{5}, From: "22:00", To: "06:00"} }), nil, EventOpen, time.Date(2026, 11, 8, 3, 0, 0, 0, time.UTC), false},
		{"schedule end is exclusive", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "UTC", From: "08:00", To: "12:00"} }), nil, EventOpen, noon, false},
		{"schedule with an unknown zone never matches", rule(func(r *Rule) { r.Match.Schedule = &Schedule{TZ: "Nowhere/Land", From: "00:00", To: "24:00"} }), nil, EventOpen, noon, false},
	} {
		a := base
		if tc.alarm != nil {
			tc.alarm(&a)
		}
		if got := tc.rule.Matches(a, tc.event, tc.now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestScheduleValidate(t *testing.T) {
	if p := (Schedule{TZ: "Europe/Berlin", Days: []int{1, 7}, From: "00:00", To: "24:00"}).Validate(); len(p) != 0 {
		t.Errorf("valid schedule rejected: %v", p)
	}
	for _, s := range []Schedule{{TZ: "x/y", From: "00:00", To: "24:00"}, {From: "8:00", To: "10:00"}, {From: "00:00", To: "24:30"}, {From: "00:00", To: "25:00"},
		{From: "00:00", To: "10:00", Days: []int{8}}, {From: "00:60", To: "10:00"}} {
		if len(s.Validate()) == 0 {
			t.Errorf("%+v accepted", s)
		}
	}
}

func TestSilenceMatcher(t *testing.T) {
	f := AlarmFacts{ID: "a1", Name: "SRT Input Link Lost", VDCMID: "v1", EntityID: "e1", Services: []ServiceRef{{ID: "s1"}, {ID: "s2"}}}
	for _, tc := range []struct {
		name string
		m    SilenceMatcher
		want bool
	}{
		{"empty matcher silences nothing", SilenceMatcher{}, false},
		{"alarm id", SilenceMatcher{AlarmID: "a1"}, true},
		{"other alarm id", SilenceMatcher{AlarmID: "a2"}, false},
		{"name exact, any case", SilenceMatcher{AlarmName: "srt input link lost"}, true},
		{"name prefix wildcard", SilenceMatcher{AlarmName: "SRT*"}, true},
		{"name infix wildcard", SilenceMatcher{AlarmName: "*link*"}, true},
		{"name wildcard no match", SilenceMatcher{AlarmName: "RIST*"}, false},
		{"name is not a regexp", SilenceMatcher{AlarmName: "SRT.*"}, false},
		{"entity", SilenceMatcher{EntityID: "e1"}, true},
		{"service among several", SilenceMatcher{ServiceID: "s2"}, true},
		{"service not affected", SilenceMatcher{ServiceID: "s9"}, false},
		{"vDCM", SilenceMatcher{VDCMID: "v1"}, true},
		{"fields are ANDed: both hold", SilenceMatcher{VDCMID: "v1", AlarmName: "SRT*"}, true},
		{"fields are ANDed: one fails", SilenceMatcher{VDCMID: "v1", AlarmName: "RIST*"}, false},
	} {
		if got := tc.m.Matches(f); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}

func TestSuppressorsPreferSilenceAndCheckTime(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	f := AlarmFacts{ID: "a1", Name: "X", VDCMID: "v1", HAGroupID: "g1", Services: []ServiceRef{{ID: "s1", Tags: []string{"lab"}}}}
	win := func(id string, sc maintenance.Scope) maintenance.Window {
		return maintenance.Window{ID: id, Start: now.Add(-time.Hour), End: now.Add(time.Hour), TZ: "UTC", Scope: sc, Reason: "r"}
	}
	for _, tc := range []struct {
		name string
		s    Suppressors
		kind string
	}{
		{"nothing", Suppressors{}, ""},
		{"window by service", Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{ServiceIDs: []string{"s1"}})}}, "maintenance"},
		{"window by tag", Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{Tags: []string{"LAB"}})}}, "maintenance"},
		{"window by vDCM", Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{VDCMIDs: []string{"v1"}})}}, "maintenance"},
		{"window by HA group", Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{HAGroupIDs: []string{"g1"}})}}, "maintenance"},
		{"window of another service", Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{ServiceIDs: []string{"s9"}})}}, ""},
		{"silence wins over a window", Suppressors{
			Windows:  []maintenance.Window{win("w", maintenance.Scope{VDCMIDs: []string{"v1"}})},
			Silences: []Silence{{ID: "sl", Start: now.Add(-time.Minute), End: now.Add(time.Hour), Matcher: SilenceMatcher{AlarmID: "a1"}}}}, "silence"},
		{"expired silence", Suppressors{Silences: []Silence{{ID: "sl", Start: now.Add(-time.Hour), End: now.Add(-time.Minute), Matcher: SilenceMatcher{AlarmID: "a1"}}}}, ""},
		{"silence not started", Suppressors{Silences: []Silence{{ID: "sl", Start: now.Add(time.Minute), End: now.Add(time.Hour), Matcher: SilenceMatcher{AlarmID: "a1"}}}}, ""},
	} {
		got, ok := tc.s.Check(f, now)
		if (tc.kind != "") != ok || got.Kind != tc.kind {
			t.Errorf("%s: %+v %v", tc.name, got, ok)
		}
	}
	// An alarm with no services is covered only through its vDCM or HA group.
	bare := f
	bare.Services = nil
	if _, ok := (Suppressors{Windows: []maintenance.Window{win("w", maintenance.Scope{ServiceIDs: []string{"s1"}})}}).Check(bare, now); ok {
		t.Error("a window naming a service covered an alarm that affects no service")
	}
}

func TestGuardAddresses(t *testing.T) {
	def := Guard{}
	loop := Guard{AllowLoopback: true}
	strict := Guard{BlockPrivate: true}
	for _, tc := range []struct {
		ip                string
		def, loop, strict bool // true: allowed
	}{
		{"127.0.0.1", false, true, false},
		{"::1", false, true, false},
		{"169.254.169.254", false, false, false}, // AWS, GCP, Azure metadata
		{"fe80::1", false, false, false},
		{"0.0.0.0", false, false, false},
		{"0.1.2.3", false, false, false},
		{"::", false, false, false},
		{"224.0.0.1", false, false, false},
		{"100.100.100.200", false, false, false}, // Alibaba metadata
		{"fd00:ec2::254", false, false, false},   // AWS IPv6 metadata
		{"::ffff:169.254.169.254", false, false, false},
		{"::ffff:127.0.0.1", false, true, false},
		{"10.20.0.149", true, true, false},
		{"192.168.1.10", true, true, false},
		{"172.20.0.5", true, true, false},
		{"fd12::1", true, true, false},
		{"100.64.0.1", true, true, false},
		{"8.8.8.8", true, true, true},
		{"2606:4700::1111", true, true, true},
	} {
		ip := net.ParseIP(tc.ip)
		for name, c := range map[string]struct {
			g    Guard
			want bool
		}{"default": {def, tc.def}, "loopback": {loop, tc.loop}, "strict": {strict, tc.strict}} {
			if got := c.g.CheckIP(ip) == nil; got != c.want {
				t.Errorf("%s with %s: allowed=%v, want %v", tc.ip, name, got, c.want)
			}
		}
	}
}

func TestGuardURLAndHosts(t *testing.T) {
	g := Guard{}
	for raw, ok := range map[string]bool{
		"https://hooks.slack.com/services/T/B/x":  true,
		"http://10.20.0.149:8080/hook":            true,
		"https://example.com":                     true,
		"ftp://example.com/x":                     false,
		"file:///etc/passwd":                      false,
		"https://user:pw@example.com/":            false,
		"http://127.0.0.1:9/":                     false,
		"http://localhost/":                       false,
		"http://metadata.localhost/":              false,
		"http://[::1]/":                           false,
		"http://169.254.169.254/latest/meta-data": false,
		"http://[fe80::1]/":                       false,
		"":                                        false,
		"not a url":                               false,
		"https:///nohost":                         false,
	} {
		if got := g.CheckURL(raw) == nil; got != ok {
			t.Errorf("CheckURL(%q) allowed=%v, want %v", raw, got, ok)
		}
	}
	if (Guard{AllowLoopback: true}).CheckURL("http://localhost:8025/") != nil {
		t.Error("loopback should be allowed when configured")
	}
	list := Guard{AllowHosts: []string{"smtp.example.com", "*.chat.example.com", "10.20.0.149"}}
	for host, ok := range map[string]bool{
		"smtp.example.com": true, "SMTP.example.com": true, "a.chat.example.com": true, "chat.example.com": false,
		"evil.example.com": false, "10.20.0.149": true, "192.0.2.106": false, "smtp.example.com.evil.net": false,
	} {
		if got := list.CheckHost(host) == nil; got != ok {
			t.Errorf("allow-list %q allowed=%v, want %v", host, got, ok)
		}
	}
}

// A window, silence or matcher that names a service applies to every member of its merged service.
func TestMergedServiceIsCoveredAsOne(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	// m1 and m2 read the same input service: one merged service. other is not in the group.
	groups := servicegroup.Build([][]string{{"m1", "m2"}})
	alarmOf := func(svc string) AlarmFacts {
		return AlarmFacts{ID: "a", Name: "PID Error", VDCMID: "v", Services: []ServiceRef{{ID: svc}}}
	}
	win := maintenance.Window{ID: "w", Start: now.Add(-time.Hour), End: now.Add(time.Hour), TZ: "UTC", Reason: "r",
		Scope: maintenance.Scope{ServiceIDs: []string{"m1"}}} // the user picked the merged service: the stored id is one member
	sl := Silence{ID: "sl", Start: now.Add(-time.Minute), End: now.Add(time.Hour), Matcher: SilenceMatcher{ServiceID: "m2"}}

	for _, tc := range []struct {
		name string
		s    Suppressors
		svc  string
		want string
	}{
		{"window: the named member", Suppressors{Windows: []maintenance.Window{win}, Groups: groups}, "m1", "maintenance"},
		{"window: the other member of the group", Suppressors{Windows: []maintenance.Window{win}, Groups: groups}, "m2", "maintenance"},
		{"window: a service outside the group", Suppressors{Windows: []maintenance.Window{win}, Groups: groups}, "other", ""},
		{"window: a member that left the group is not covered", Suppressors{Windows: []maintenance.Window{win}, Groups: servicegroup.Empty()}, "m2", ""},
		{"window: the listed one still covers itself after the split", Suppressors{Windows: []maintenance.Window{win}, Groups: servicegroup.Empty()}, "m1", "maintenance"},
		{"window: without groups a service stands alone", Suppressors{Windows: []maintenance.Window{win}}, "m2", ""},
		{"silence: the named member", Suppressors{Silences: []Silence{sl}, Groups: groups}, "m2", "silence"},
		{"silence: the other member", Suppressors{Silences: []Silence{sl}, Groups: groups}, "m1", "silence"},
		{"silence: outside the group", Suppressors{Silences: []Silence{sl}, Groups: groups}, "other", ""},
		{"silence: left the group", Suppressors{Silences: []Silence{sl}, Groups: servicegroup.Empty()}, "m1", ""},
	} {
		got, ok := tc.s.Check(alarmOf(tc.svc), now)
		if (tc.want != "") != ok || got.Kind != tc.want {
			t.Errorf("%s: %+v %v", tc.name, got, ok)
		}
	}
	// An alarm that affects both members is covered, one of them outside the group is not enough.
	both := alarmOf("m1")
	both.Services = append(both.Services, ServiceRef{ID: "m2"})
	if _, ok := (Suppressors{Windows: []maintenance.Window{win}, Groups: groups}).Check(both, now); !ok {
		t.Error("an alarm that affects both members of the merged service is covered")
	}
	mixed := alarmOf("m1")
	mixed.Services = append(mixed.Services, ServiceRef{ID: "other"})
	if _, ok := (Suppressors{Windows: []maintenance.Window{win}, Groups: groups}).Check(mixed, now); ok {
		t.Error("a window covers an alarm only when every service it affects is in scope")
	}
}
