package notify

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/servicegroup"
)

// SilenceMatcher selects alarms. Every field that is set must match. A silence
// only stops notifications: unlike an alarm mask (which stops the alarm from
// being stored) the alarm is still recorded and shown.
type SilenceMatcher struct {
	AlarmID   string `json:"alarmId,omitempty"`
	AlarmName string `json:"alarmName,omitempty"` // exact, or with * as a wildcard; case-insensitive
	EntityID  string `json:"entityId,omitempty"`
	ServiceID string `json:"serviceId,omitempty"`
	VDCMID    string `json:"vdcmId,omitempty"`
}

// Empty reports a matcher that would silence everything.
func (m SilenceMatcher) Empty() bool { return m == SilenceMatcher{} }

// Matches reports whether the alarm is selected, each service standing for itself only.
func (m SilenceMatcher) Matches(f AlarmFacts) bool { return m.MatchesIn(f, nil) }

// MatchesIn reports whether the alarm is selected when the service of the matcher stands for the whole merged service
// it belongs to in g: the alarm matches when it affects the named service or any other member of its group. The stored
// matcher keeps the one id the user picked; the group is read at the time of matching, so a change of the membership is
// followed. A nil g treats every service as alone.
func (m SilenceMatcher) MatchesIn(f AlarmFacts, g *servicegroup.Groups) bool {
	if m.Empty() {
		return false
	}
	if m.AlarmID != "" && m.AlarmID != f.ID {
		return false
	}
	if m.EntityID != "" && m.EntityID != f.EntityID {
		return false
	}
	if m.VDCMID != "" && m.VDCMID != f.VDCMID {
		return false
	}
	if m.ServiceID != "" {
		found := false
		for _, s := range f.Services {
			if s.ID == m.ServiceID || g.Covers([]string{m.ServiceID}, s.ID) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if m.AlarmName != "" && !globMatch(m.AlarmName, f.Name) {
		return false
	}
	return true
}

// globMatch compares case-insensitively with * standing for any run of characters.
func globMatch(pattern, s string) bool {
	if !strings.Contains(pattern, "*") {
		return strings.EqualFold(pattern, s)
	}
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("(?is)^" + strings.Join(parts, ".*") + "$")
	return err == nil && re.MatchString(s)
}

// Silence is a temporary mute of the notifications for the alarms it matches.
type Silence struct {
	ID        string         `json:"id"`
	Matcher   SilenceMatcher `json:"matcher"`
	Start     time.Time      `json:"from"`
	End       time.Time      `json:"to"`
	Reason    string         `json:"reason"`
	CreatedBy string         `json:"createdBy"`
}

// ActiveAt reports whether the silence is in force at t.
func (s Silence) ActiveAt(t time.Time) bool { return !t.Before(s.Start) && t.Before(s.End) }

// Suppression says why a notification was not sent.
type Suppression struct {
	Kind   string // "maintenance" or "silence"
	ID     string
	Reason string
}

// Note is the text the delivery log shows.
func (s Suppression) Note() string {
	what := "silence"
	if s.Kind == "maintenance" {
		what = "maintenance window"
	}
	if s.Reason == "" {
		return fmt.Sprintf("suppressed by %s %s", what, s.ID)
	}
	return fmt.Sprintf("suppressed by %s %s: %s", what, s.ID, s.Reason)
}

// Suppressors are the maintenance windows and silences that can mute an alarm.
type Suppressors struct {
	Windows  []maintenance.Window
	Silences []Silence
	// Groups are the merged services at the time of the check. A service named by a window or a silence stands for
	// every member of its merged service. Nil: every service stands alone.
	Groups *servicegroup.Groups
}

// Check says whether a notification about the alarm is muted at time t. A
// silence wins over a window because it is the more specific statement.
func (s Suppressors) Check(f AlarmFacts, t time.Time) (Suppression, bool) {
	for _, sl := range s.Silences {
		if sl.ActiveAt(t) && sl.Matcher.MatchesIn(f, s.Groups) {
			return Suppression{Kind: "silence", ID: sl.ID, Reason: sl.Reason}, true
		}
	}
	for _, w := range s.Windows {
		if w.ActiveAt(t) && CoversAlarm(w.Scope.Expanded(s.Groups), f) {
			return Suppression{Kind: "maintenance", ID: w.ID, Reason: w.Reason}, true
		}
	}
	return Suppression{}, false
}

// CoversAlarm: the alarm's vDCM is in scope (directly or by HA group), or the
// alarm affects services and all of them are in scope. A service outside the
// scope keeps alarming (docs/TASKS.md M5-05).
func CoversAlarm(sc maintenance.Scope, f AlarmFacts) bool {
	if sc.CoversVDCM(f.VDCMID, f.HAGroupID) {
		return true
	}
	if len(f.Services) == 0 {
		return false
	}
	for _, svc := range f.Services {
		if !sc.CoversService(svc.ID, svc.Tags) {
			return false
		}
	}
	return true
}
