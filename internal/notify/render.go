package notify

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ProductName is the product's user-visible name, used in message subjects and
// "Open in ..." links. Keep it equal to PRODUCT_NAME in web/src/domain/brand.ts.
const ProductName = "Service Health Monitor"

// Message is what a channel sends. It is built from a delivery's payload when
// the delivery is sent, so a changed public base URL applies to queued ones.
type Message struct {
	DeliveryID string
	Event      Event
	Rule       string
	Severity   string // the highest in the group
	Title      string
	Alarms     []AlarmLine
	Total      int // alarms in the group, which can be more than len(Alarms)
	Link       string
	SentAt     time.Time

	// The presentation model (docs/DESIGN_NOTIFICATIONS.md): computed once by BuildMessage from SentAt, never from the
	// clock, so a channel only lays it out and escapes it. Title is unchanged and stays the webhook title.
	Subject   string     // email subject and Slack/Teams fallback text: "MAJOR · SRT input link lost"
	Icon      string     // the event's icon, or the severity's icon for an opened alarm
	Headline  string     // "Major · SRT input link lost", "Resolved · …", "Critical · 14 × Output bitrate zero"
	EventWord string     // "Alarm opened", "Resolved", "Flapping", "Still open", "Test notification"
	Counts    []SevCount // alarms per severity over all alarms of the payload, highest first

	// Extra are the lines that follow Alarms (the same order) up to WideMaxListed in all: the wide email lists them, every
	// other channel and Alarms, Total and Text() ignore them. Empty for a group that fits in Alarms.
	Extra []AlarmLine
}

// SevCount is the number of alarms of one severity in a message.
type SevCount struct {
	Severity string // lower case
	Icon     string
	Word     string // "Critical"
	N        int
}

// AlarmLine is one alarm in a message.
type AlarmLine struct {
	ID        string
	Name      string
	Severity  string
	Category  string
	VDCM      string
	Where     string
	Services  []string
	Since     time.Time
	ClearedAt *time.Time
	Link      string

	// Presentation, computed by BuildMessage relative to Message.SentAt. None of it can carry a stream ID: it is derived
	// from the name, the subject, the entity and the services of the alarm only.
	Icon         string        // severityIcon of the alarm
	Place        string        // "vdcm › entity" (Where without the detail)
	Entity       string        // the entity with its network endpoint: "Output TS 3 (net :34004)"
	Detail       string        // the alarm's subject when Where carries it as its last part; the full text
	DetailShort  string        // shortenDetail(Detail, detailMax)
	Age          time.Duration // SentAt - Since, never negative
	Duration     time.Duration // how long the alarm was open (cleared) or has been open (SentAt - Since)
	AgeText      string        // "7 min ago", "just now"
	DurationText string        // "6 min"
	TimeText     string        // "11:53 UTC · 7 min ago", "11:53–11:59 UTC · lasted 6 min"
}

// MaxListed is how many alarms a message names; the rest is "and N more".
const MaxListed = 10

// WideMaxListed is how many alarms the wide email layout lists (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 6.1).
const WideMaxListed = 25

// BuildMessage renders a delivery payload. baseURL is the public address of the
// UI ("" leaves out the links). Alarms holds at most MaxListed lines; Extra carries the lines up to WideMaxListed for the
// wide email layout.
func BuildMessage(deliveryID string, p DeliveryPayload, baseURL string, now time.Time) Message {
	return buildMessage(deliveryID, p, baseURL, now, MaxListed, WideMaxListed)
}

// BuildMessageN is BuildMessage with its own limit of listed alarms: Alarms holds at most listMax lines and Extra is empty.
func BuildMessageN(deliveryID string, p DeliveryPayload, baseURL string, now time.Time, listMax int) Message {
	if listMax < 1 {
		listMax = 1
	}
	return buildMessage(deliveryID, p, baseURL, now, listMax, listMax)
}

func buildMessage(deliveryID string, p DeliveryPayload, baseURL string, now time.Time, listMax, wideMax int) Message {
	m := Message{DeliveryID: deliveryID, Event: p.Event, Rule: p.Rule, SentAt: now, Total: p.Total}
	if m.Total < len(p.Alarms) {
		m.Total = len(p.Alarms)
	}
	alarms := append([]AlarmFacts(nil), p.Alarms...)
	sort.SliceStable(alarms, func(i, j int) bool {
		return SeverityRank(alarms[i].Severity) > SeverityRank(alarms[j].Severity)
	})
	counts := map[string]int{}
	sameName := true
	for _, a := range alarms {
		if SeverityRank(a.Severity) > SeverityRank(m.Severity) {
			m.Severity = a.Severity
		}
		counts[strings.ToLower(a.Severity)]++
		if a.DisplayName() != alarms[0].DisplayName() {
			sameName = false
		}
		if len(m.Alarms)+len(m.Extra) >= wideMax {
			continue
		}
		line := AlarmLine{ID: a.ID, Name: a.DisplayName(), Severity: a.Severity, Category: a.Category,
			VDCM: a.VDCMName, Where: a.Where(), Since: a.OpenedAt, ClearedAt: a.ClearedAt}
		if p.Event != EventTest {
			line.Link = alarmLink(baseURL, a.ID)
		}
		for _, s := range a.Services {
			line.Services = append(line.Services, s.Name)
		}
		presentLine(&line, a, now)
		if len(m.Alarms) < listMax {
			m.Alarms = append(m.Alarms, line)
		} else {
			m.Extra = append(m.Extra, line)
		}
	}
	m.Link = alarmsLink(baseURL, p, m.Alarms)
	m.Title = title(m)
	m.EventWord = eventWord(m.Event)
	m.Icon = eventIcon(m.Event)
	if m.Icon == "" {
		m.Icon = severityIcon(m.Severity)
	}
	m.Counts = sevCounts(counts)
	m.Headline = headline(m, sameName)
	m.Subject = subjectFor(m)
	return m
}

func alarmLink(base, id string) string {
	if base == "" || id == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/alarms?alarm=" + url.QueryEscape(id)
}

func alarmsLink(base string, p DeliveryPayload, lines []AlarmLine) string {
	if base == "" {
		return ""
	}
	if p.Event == EventTest {
		return strings.TrimRight(base, "/") + "/notifications"
	}
	if len(lines) == 1 && p.Total <= 1 {
		return lines[0].Link
	}
	return strings.TrimRight(base, "/") + "/alarms"
}

var eventLabel = map[Event]string{
	EventOpen: "Alarm opened", EventCleared: "Resolved", EventFlapping: "Alarm flapping",
	EventRepeat: "Still open", EventTest: "Test notification",
}

// EventLabel is the human name of the event.
func EventLabel(e Event) string {
	if l, ok := eventLabel[e]; ok {
		return l
	}
	return string(e)
}

func title(m Message) string {
	sev := strings.ToUpper(m.Severity)
	if m.Event == EventCleared {
		sev = "RESOLVED"
	}
	if sev == "" {
		sev = "INFO"
	}
	switch {
	case m.Event == EventTest:
		return "[TEST] " + ProductName + " notification test"
	case m.Total == 1 && len(m.Alarms) == 1:
		return fmt.Sprintf("[%s] %s: %s", sev, EventLabel(m.Event), m.Alarms[0].Name)
	case m.Total > 1:
		return fmt.Sprintf("[%s] %s: %d alarms", sev, EventLabel(m.Event), m.Total)
	}
	return fmt.Sprintf("[%s] %s", sev, EventLabel(m.Event))
}

// more is the number of alarms the message does not list.
func (m Message) more() int {
	if n := m.Total - len(m.Alarms); n > 0 {
		return n
	}
	return 0
}

func ts(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func sinceText(l AlarmLine) string {
	if l.ClearedAt != nil {
		return fmt.Sprintf("since %s, cleared %s", ts(l.Since), ts(*l.ClearedAt))
	}
	return "since " + ts(l.Since)
}

func (l AlarmLine) servicesText() string {
	switch len(l.Services) {
	case 0:
		return ""
	case 1, 2, 3:
		return strings.Join(l.Services, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(l.Services[:3], ", "), len(l.Services)-3)
}

// Text renders the message as plain text.
func (m Message) Text() string {
	var b strings.Builder
	b.WriteString(m.Title + "\n")
	for _, l := range m.Alarms {
		fmt.Fprintf(&b, "\n- %s (%s)\n", l.Name, l.Severity)
		detail := l.showsDetail()
		switch {
		case detail && l.Place != "": // Where would repeat the detail
			fmt.Fprintf(&b, "  Where: %s\n", l.Place)
		case l.Where != "":
			fmt.Fprintf(&b, "  Where: %s\n", l.Where)
		}
		if s := l.servicesText(); s != "" {
			fmt.Fprintf(&b, "  Services: %s\n", s)
		}
		if detail {
			fmt.Fprintf(&b, "  Detail: %s\n", l.Detail)
		}
		since := capitalize(sinceText(l))
		if l.ClearedAt == nil && l.AgeText != "" {
			since += " (" + l.AgeText + ")"
		}
		fmt.Fprintf(&b, "  %s\n", since)
		if l.ClearedAt != nil && l.DurationText != "" {
			fmt.Fprintf(&b, "  Duration: %s\n", l.DurationText)
		}
		if l.Link != "" && len(m.Alarms) > 1 {
			fmt.Fprintf(&b, "  %s\n", l.Link)
		}
	}
	if n := m.more(); n > 0 {
		fmt.Fprintf(&b, "\n... and %d more\n", n)
	}
	if m.Link != "" {
		fmt.Fprintf(&b, "\nOpen in %s: %s\n", ProductName, m.Link)
	}
	if m.Rule != "" {
		fmt.Fprintf(&b, "\nRule: %s\n", m.Rule)
	}
	return b.String()
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// SampleAlarm is the alarm the test buttons send.
func SampleAlarm(now time.Time) AlarmFacts {
	return AlarmFacts{
		ID: "00000000-0000-0000-0000-000000000000", Name: "Sample alarm: SRT input link lost", Severity: "major",
		Category: "loss", State: "open", VDCMName: "vdcm-sample", EntityName: "SRT input 1",
		OpenedAt: now.Add(-2 * time.Minute), Services: []ServiceRef{{ID: "sample", Name: "Sample service"}},
	}
}

// SampleMessage builds the test message of a channel or rule.
func SampleMessage(deliveryID, rule, baseURL string, now time.Time) Message {
	return BuildMessage(deliveryID, DeliveryPayload{Rule: rule, Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(now)}, Total: 1}, baseURL, now)
}

// ---- presentation model --------------------------------------------------------

// detailMax is the length of AlarmLine.DetailShort.
const detailMax = 140

const iconInfo = "ℹ️" // the information source with its emoji variation selector

// severityIcon is the coloured dot of a severity; info and unknown severities get the information sign.
func severityIcon(sev string) string {
	switch strings.ToLower(sev) {
	case "critical":
		return "🔴"
	case "major":
		return "🟠"
	case "minor", "warning":
		return "🟡"
	}
	return iconInfo
}

// eventIcon is the icon of an event that is not "an alarm opened" ("" for that one: the severity's icon is used).
func eventIcon(e Event) string {
	switch e {
	case EventCleared:
		return "✅"
	case EventRepeat:
		return "🔁"
	case EventFlapping:
		return "🌊"
	case EventTest:
		return "🧪"
	}
	return ""
}

// severityWord is "Critical", "Major", "Minor", "Warning" or "Info" (also for an empty or unknown severity).
func severityWord(sev string) string {
	switch s := strings.ToLower(sev); s {
	case "critical", "major", "minor", "warning":
		return capitalize(s)
	case "", "info":
		return "Info"
	default:
		return capitalize(s)
	}
}

// eventWord is the short human name of an event for a headline or an email band.
func eventWord(e Event) string {
	switch e {
	case EventOpen:
		return "Alarm opened"
	case EventFlapping:
		return "Flapping"
	}
	return EventLabel(e)
}

// fmtDur is a duration for people: "<1 min", "7 min", "1 h 20 min", "2 h", "1 d 3 h", "2 d". Minutes are cut, not rounded.
func fmtDur(d time.Duration) string {
	if d < time.Minute {
		return "<1 min"
	}
	min := int(d / time.Minute)
	switch {
	case min < 60:
		return fmt.Sprintf("%d min", min)
	case min < 24*60:
		if m := min % 60; m != 0 {
			return fmt.Sprintf("%d h %d min", min/60, m)
		}
		return fmt.Sprintf("%d h", min/60)
	}
	if h := (min / 60) % 24; h != 0 {
		return fmt.Sprintf("%d d %d h", min/(24*60), h)
	}
	return fmt.Sprintf("%d d", min/(24*60))
}

// fmtAgo is "just now" under a minute, otherwise the duration and " ago".
func fmtAgo(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	return fmtDur(d) + " ago"
}

// clockTS is the time of day of t in UTC ("11:53"), with the date ("2026-11-05 11:53") when t is not on the day of ref.
func clockTS(t, ref time.Time) string {
	t = t.UTC()
	if ref.IsZero() || t.Format("2006-01-02") == ref.UTC().Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// shortTS is a short absolute time: "11:53 UTC", or "2026-11-05 11:53 UTC" when t is not on the day of ref (the message's
// SentAt). A zero time is "-".
func shortTS(t, ref time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return clockTS(t, ref) + " UTC"
}

// presentLine fills the presentation fields of a line; every time is relative to now (the message's SentAt).
func presentLine(l *AlarmLine, a AlarmFacts, now time.Time) {
	l.Icon = severityIcon(a.Severity)
	vdcm, entity, detail := a.whereParts()
	l.Place = strings.Join(nonEmpty(vdcm, entity), " › ")
	l.Entity = entity
	l.Detail = detail
	l.DetailShort = shortenDetail(detail, detailMax)
	if a.OpenedAt.IsZero() {
		return
	}
	end := now
	if a.ClearedAt != nil {
		end = *a.ClearedAt
	}
	if !now.IsZero() {
		if l.Age = now.Sub(a.OpenedAt); l.Age < 0 {
			l.Age = 0
		}
		l.AgeText = fmtAgo(l.Age)
	}
	if !end.IsZero() {
		if l.Duration = end.Sub(a.OpenedAt); l.Duration < 0 {
			l.Duration = 0
		}
		l.DurationText = fmtDur(l.Duration)
	}
	switch {
	case a.ClearedAt != nil:
		l.TimeText = clockTS(a.OpenedAt, now) + "–" + clockTS(*a.ClearedAt, now) + " UTC · lasted " + l.DurationText
	case l.AgeText != "":
		l.TimeText = shortTS(a.OpenedAt, now) + " · " + l.AgeText
	default:
		l.TimeText = shortTS(a.OpenedAt, now)
	}
}

func nonEmpty(s ...string) []string {
	out := make([]string, 0, len(s))
	for _, x := range s {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// showsDetail is true when the plain text lists the detail on its own line: a backup alarm's subject is long, and Where
// (unchanged, it is the webhook's "where") carries it as its last part.
func (l AlarmLine) showsDetail() bool { return l.Detail != "" && l.Category == "redundancy" }

// sevCounts orders the per-severity counts of a payload, highest severity first.
func sevCounts(n map[string]int) []SevCount {
	var out []SevCount
	for sev, c := range n {
		out = append(out, SevCount{Severity: sev, Icon: severityIcon(sev), Word: severityWord(sev), N: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := SeverityRank(out[i].Severity), SeverityRank(out[j].Severity); ri != rj {
			return ri > rj
		}
		return out[i].Severity < out[j].Severity
	})
	return out
}

// headline is line one of a message without its icon: "Major · SRT input link lost", "Resolved · …", "Critical · 14 alarms";
// 14 alarms of one name are "14 × name". The lead is the severity of an opened alarm and the event word of the others.
func headline(m Message, sameName bool) string {
	if m.Event == EventTest {
		return EventLabel(m.Event)
	}
	lead := m.EventWord
	if m.Event == EventOpen {
		lead = severityWord(m.Severity)
	}
	switch {
	case m.Total == 1 && len(m.Alarms) == 1:
		return lead + " · " + m.Alarms[0].Name
	case m.Total > 1 && sameName && len(m.Alarms) > 0:
		return fmt.Sprintf("%s · %d × %s", lead, m.Total, m.Alarms[0].Name)
	case m.Total > 1:
		return fmt.Sprintf("%s · %d alarms", lead, m.Total)
	}
	return lead
}

// subjectFor is the email subject and the Slack/Teams fallback text, without emoji and with the severity word first:
// "MAJOR · SRT input link lost", "RESOLVED · SRT input link lost (6 min)", "CRITICAL · 14 alarms opened",
// "WARNING · Backup lost · SRT caller :55012", "TEST · Service Health Monitor".
func subjectFor(m Message) string {
	sev := strings.ToUpper(m.Severity)
	if sev == "" {
		sev = "INFO"
	}
	single := m.Total == 1 && len(m.Alarms) == 1
	var what string
	if single {
		l := m.Alarms[0]
		what = clipRunes(l.Name, 60)
		if l.Category == "redundancy" && l.Entity != "" { // which leg of a backup group
			what += " · " + clipRunes(l.Entity, 30)
		}
	}
	var s string
	switch m.Event {
	case EventTest:
		return "TEST · " + ProductName
	case EventCleared:
		switch {
		case single && m.Alarms[0].ClearedAt != nil && m.Alarms[0].DurationText != "":
			s = "RESOLVED · " + what + " (" + m.Alarms[0].DurationText + ")"
		case single:
			s = "RESOLVED · " + what
		case m.Total > 1:
			s = fmt.Sprintf("RESOLVED · %d alarms", m.Total)
		default:
			s = "RESOLVED"
		}
	case EventRepeat:
		s = "STILL OPEN · " + sev
		if single {
			s += " · " + what
		} else if m.Total > 1 {
			s += fmt.Sprintf(" · %d alarms", m.Total)
		}
	case EventFlapping:
		s = "FLAPPING"
		if single {
			s += " · " + what
		} else if m.Total > 1 {
			s += fmt.Sprintf(" · %d alarms", m.Total)
		}
	default:
		switch {
		case single:
			s = sev + " · " + what
		case m.Total > 1:
			s = fmt.Sprintf("%s · %d alarms opened", sev, m.Total)
		default:
			s = sev
		}
	}
	return clipRunes(s, 100)
}

// shortenDetail makes the subject of an alarm short enough for a phone: it strips a leading "Service X: " and the
// "Backup lost: " / "Backup degraded: " marker, prefers the cause in " (feed chain: …)" plus the programme, and otherwise
// cuts at a word boundary with "…". The result is at most max runes. It parses internal strings on a best-effort basis and
// falls back to plain cutting; it never panics, whatever s holds.
func shortenDetail(s string, max int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if s == "" || max <= 0 {
		return ""
	}
	if i := strings.Index(s, "Backup lost: "); i >= 0 {
		s = s[i+len("Backup lost: "):]
	} else if i := strings.Index(s, "Backup degraded: "); i >= 0 {
		s = s[i+len("Backup degraded: "):]
	} else if strings.HasPrefix(s, "Service ") {
		if i := strings.Index(s, ": "); i >= 0 {
			s = s[i+2:]
		}
	}
	const chain = " (feed chain: "
	if i := strings.Index(s, chain); i >= 0 {
		cause := strings.TrimSpace(balanced(s[i+len(chain):]))
		if cause != "" {
			if p := programmeOf(s[:i]); p != "" {
				cause += ` · programme "` + p + `"`
			}
			return clipRunes(cause, max)
		}
	}
	return clipRunes(s, max)
}

// balanced is the text up to the parenthesis that closes the one before it (the whole text when none does).
func balanced(s string) string {
	depth := 1
	for i := 0; i < len(s); i++ { // '(' and ')' never occur inside a multibyte rune
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return s[:i]
			}
		}
	}
	return s
}

// programmeOf is the quoted programme name in `… (programme "Nova Tournament") …`.
func programmeOf(s string) string {
	const mark = `(programme "`
	i := strings.Index(s, mark)
	if i < 0 {
		return ""
	}
	rest := s[i+len(mark):]
	if j := strings.IndexByte(rest, '"'); j > 0 {
		return rest[:j]
	}
	return ""
}

// clipRunes cuts s to at most max runes: at a word boundary when there is one in the second half, with "…" in place of the rest.
func clipRunes(s string, max int) string {
	r := []rune(s)
	if max <= 0 {
		return ""
	}
	if len(r) <= max {
		return s
	}
	cut := max - 1
	for i := max - 1; i > max/2; i-- {
		if r[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimRight(string(r[:cut]), " ,;:.-·") + "…"
}

// Shared escapers. escHTML is for text nodes (Telegram HTML, email): & < > only; an attribute value also needs its quotes
// escaped (html.EscapeString). escSlack is for mrkdwn text.
func escHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func escSlack(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
