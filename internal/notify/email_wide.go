package notify

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

// The wide email layout (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md section 6): a 760 px card for a big screen, made of tables
// only so that Outlook's Word engine lays it out like the other clients. Nothing here changes Message, Title, Text() or
// the compact HTML; everything shown derives from fields a message already has (a stream ID has none).
//
// The HTML (this file) and the plain text (email_text.go) are two renderers over one wideView, so the sentences, the times
// and the numbers cannot differ between the parts of one mail.

// wideFont is emailFont without BlinkMacSystemFont and Helvetica: the font is written on every cell (Outlook does not inherit it
// through a table), so a shorter list keeps the mail small.
const wideFont = `-apple-system,'Segoe UI',Roboto,Arial,sans-serif`

const (
	wideWidth    = 760   // the card
	wideInnerW   = 720   // what the alarm table spans: the card without its 20 px gutters
	wideCellMax  = 100   // longest value in a table cell; the single alarm's facts and the text carry more
	wideSubMax   = 50    // longest value in the line a narrow screen shows under the name
	wideHTMLMax  = 64000 // the HTML part stays under this many bytes: rows are dropped (and counted in "+ N more") until it does
	wideTextMax  = 22000 // the same for the plain-text part
	wideDetail   = 1000
	wideNameSolo = 200
	tblAttrs     = `role="presentation" cellpadding="0" cellspacing="0" border="0"`

	colStrip  = "#eef0f3"
	colZebra  = "#f6f7f9"
	colRuleBg = "#cfd5db"
)

// wideView is a message prepared for the two wide renderers.
type wideView struct {
	m         Message
	o         emailOpts
	loc       *time.Location // never nil
	utc       bool           // the zone is UTC: times show "11:53 UTC" only
	lines     []AlarmLine    // every listed alarm: Alarms then Extra
	more      int            // alarms of the group that are not listed
	single    bool           // exactly one real alarm (the facts layout)
	test      bool
	collapsed bool   // every alarm has one name and the heading says "14 × name": the table drops the Alarm column
	heading   string // the h2
	link      string // the message's link when it is a web address and has no control characters, else ""
}

func newWideView(m Message, o emailOpts) wideView {
	v := wideView{m: m, o: o, loc: time.UTC, utc: true, test: m.Event == EventTest}
	if o.TimeZone != nil {
		if n := o.TimeZone.String(); n != "UTC" && n != "" && n != "Etc/UTC" {
			v.loc, v.utc = o.TimeZone, false
		}
	}
	v.lines = m.wideLines()
	v.more = m.Total - len(v.lines)
	if v.more < 0 {
		v.more = 0
	}
	v.single = m.Total == 1 && len(m.Alarms) == 1
	v.link = safeLink(m.Link)
	switch {
	case v.test:
		v.heading = "Notification test"
	case v.single:
		v.heading = m.Alarms[0].Name
	case m.Total > 1 && strings.Contains(m.Headline, fmt.Sprintf(" · %d × ", m.Total)):
		v.collapsed = true
		v.heading = m.Headline[strings.Index(m.Headline, " · ")+len(" · "):]
	case strings.Contains(m.Headline, " · "):
		v.heading = m.Headline // "Critical · 14 alarms"
	default:
		v.heading = m.Title
	}
	return v
}

// wideLines are the alarms the wide layout lists: Alarms and the lines BuildMessage kept beyond them, at most WideMaxListed.
func (m Message) wideLines() []AlarmLine {
	if len(m.Extra) == 0 {
		return m.Alarms
	}
	out := make([]AlarmLine, 0, len(m.Alarms)+len(m.Extra))
	out = append(out, m.Alarms...)
	return append(out, m.Extra...)
}

// safeLink is a link a mail may carry: a web address without space or control characters.
func safeLink(s string) string {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	return s
}

// wideClean makes a value from the monitor fit one line of a mail: valid UTF-8, no control character (a line break becomes
// a space), no bidirectional embedding or override (they can make text read as something else), white space collapsed.
func wideClean(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(cleanLine(s)), " ")
}

// wclip is a cleaned value of at most max runes.
func wclip(s string, max int) string { return clipRunes(wideClean(s), max) }

// wt is wclip escaped for a text node.
func wt(s string, max int) string { return escHTML(wclip(s, max)) }

// placeOf is the "where" of a line: vDCM and entity, or the whole of Where when the line has no detail of its own.
func placeOf(l AlarmLine) string {
	if l.Place != "" {
		return l.Place
	}
	if l.Detail == "" {
		return l.Where
	}
	return ""
}

// ---- times -------------------------------------------------------------------------

// clockIn is the time of day of t in loc, with the date when t is not on the day of ref (in loc).
func clockIn(t, ref time.Time, loc *time.Location) string {
	t = t.In(loc)
	if ref.IsZero() || t.Format("2006-01-02") == ref.In(loc).Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

func zoneAbbr(t time.Time, loc *time.Location) string { return t.In(loc).Format("MST") }

// when is an absolute time: "11:53 UTC", or "11:53 CET · 10:53 UTC" in a zone other than UTC. The date is added when the day
// is not the day the message was sent (in the zone, and in UTC for the UTC part).
func (v wideView) when(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	if v.utc {
		return shortTS(t, v.m.SentAt)
	}
	return clockIn(t, v.m.SentAt, v.loc) + " " + zoneAbbr(t, v.loc) + " · " + shortTS(t, v.m.SentAt)
}

// span is "11:53 to 11:59 UTC", or "11:53 to 11:59 CET (10:53 to 10:59 UTC)" in a zone.
func (v wideView) span(a, b time.Time) string {
	utc := clockTS(a, v.m.SentAt) + " to " + clockTS(b, v.m.SentAt) + " UTC"
	if v.utc {
		return utc
	}
	za, zb := zoneAbbr(a, v.loc), zoneAbbr(b, v.loc)
	local := clockIn(a, v.m.SentAt, v.loc)
	if za != zb { // a change of the clock fell in between: each end names its own zone
		local += " " + za
	}
	return local + " to " + clockIn(b, v.m.SentAt, v.loc) + " " + zb + " (" + utc + ")"
}

// sent is the time the mail was sent: "12:00 UTC", "13:00 CET (12:00 UTC)".
func (v wideView) sent() string {
	t := v.m.SentAt
	if t.IsZero() {
		return ""
	}
	if v.utc {
		return t.UTC().Format("15:04") + " UTC"
	}
	return t.In(v.loc).Format("15:04") + " " + zoneAbbr(t, v.loc) + " (" + t.UTC().Format("15:04") + " UTC)"
}

// zoneNote says which clock the times are on.
func (v wideView) zoneNote() string {
	if v.utc {
		return "Times are UTC"
	}
	return "Times are in " + wideClean(v.loc.String()) + " and UTC"
}

// ref is the part of the delivery id an administrator can quote.
func (v wideView) ref() string {
	id := idToken(wideClean(v.m.DeliveryID))
	if len(id) > 8 {
		id = id[:8]
	}
	return id
}

// ---- sentences (shared by the HTML and the text) ---------------------------------------

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// subjectClause is "SRT input link lost on vdcm-lab-1 › SRT input 1, affecting 3 services".
func (v wideView) subjectClause(l AlarmLine) string {
	s := wclip(l.Name, wideNameSolo)
	if p := placeOf(l); p != "" {
		s += " on " + wclip(p, wideNameSolo)
	}
	if n := len(l.Services); n > 0 {
		s += ", affecting " + plural(n, "service", "services")
	}
	return s
}

// since is "Open since 11:53 UTC (7 min ago)".
func (v wideView) since(lead string, l AlarmLine) string {
	if l.Since.IsZero() {
		return ""
	}
	s := lead + " " + v.when(l.Since)
	if l.AgeText != "" {
		s += " (" + l.AgeText + ")"
	}
	return s + "."
}

func joinSentences(parts ...string) string { return strings.Join(nonEmpty(parts...), " ") }

// untruncated is true when every alarm of the group is listed, so a statement about "all of them" is a fact.
func (v wideView) untruncated() bool { return v.more == 0 && len(v.lines) == v.m.Total }

// summary is the "what happened" of the mail: a sentence made from the facts only (it never names a cause), and for a
// resolved single alarm the "Lasted 6 min" shown in large type above it.
func (v wideView) summary() (big, sentence string) {
	m := v.m
	if v.test {
		return "", "This is a test message from " + ProductName + ". Your email channel works."
	}
	if v.single {
		l := m.Alarms[0]
		base := v.subjectClause(l) + "."
		switch m.Event {
		case EventCleared:
			if l.ClearedAt != nil {
				if l.DurationText != "" {
					big = "Lasted " + l.DurationText
				}
				lead := "Resolved."
				if l.DurationText != "" {
					lead = "Resolved after " + l.DurationText + "."
				}
				return big, joinSentences(lead, base, "It was open "+v.span(l.Since, *l.ClearedAt)+".")
			}
			return "", joinSentences("Resolved.", base)
		case EventRepeat:
			lead := "Still open."
			if l.DurationText != "" {
				lead = "Still open for " + l.DurationText + "."
			}
			return "", joinSentences(lead, base, v.since("Open since", l))
		case EventFlapping:
			return "", joinSentences("This alarm keeps opening and clearing.", base, v.since("Last opened", l))
		}
		return "", joinSentences(base, v.since("Open since", l))
	}

	// A group.
	verb := map[Event]string{EventOpen: "opened", EventFlapping: "are flapping", EventRepeat: "are still open", EventCleared: "resolved"}[m.Event]
	lead := fmt.Sprintf("%d alarms %s", m.Total, verb)
	if v.collapsed && len(v.lines) > 0 {
		lead = wclip(v.lines[0].Name, wideNameSolo) + ": " + lead
	}
	if len(m.Counts) > 1 {
		var parts []string
		for _, c := range m.Counts {
			parts = append(parts, fmt.Sprintf("%d %s", c.N, c.Word))
		}
		lead += ": " + strings.Join(parts, ", ")
	}
	lead += "."
	var extra string
	if v.untruncated() && len(v.lines) > 0 {
		first, last := v.lines[0].Since, v.lines[0].Since
		var longest time.Duration
		for _, l := range v.lines {
			if l.Since.IsZero() {
				continue
			}
			if first.IsZero() || l.Since.Before(first) {
				first = l.Since
			}
			if l.Since.After(last) {
				last = l.Since
			}
			if l.Duration > longest {
				longest = l.Duration
			}
		}
		switch {
		case m.Event == EventCleared:
			if longest > 0 {
				extra = "The longest was open " + fmtDur(longest) + "."
			}
		case last.Sub(first) >= time.Minute: // a digest: a rule that collects alarms for a while
			extra = "Collected " + v.span(first, last) + "."
		case !first.IsZero():
			extra = "Open since " + v.when(first) + "."
		}
	}
	return "", joinSentences(lead, extra)
}

// nextStep is a fixed sentence per event (the system has no runbook data, so no remediation text is generated).
func (v wideView) nextStep() string {
	m := v.m
	one := v.single
	switch {
	case v.test, m.Event == EventCleared:
		return "No action needed."
	case m.Event == EventRepeat && one:
		return "Acknowledge the alarm to stop these reminders."
	case m.Event == EventRepeat:
		return "Acknowledge the alarms to stop these reminders."
	case one && v.link != "":
		return "Open the alarm to see what is affected and acknowledge it."
	case one:
		return "Acknowledge the alarm in " + ProductName + "."
	case v.link != "":
		return "Open the alarm list to see what is affected and acknowledge the alarms."
	}
	return "Acknowledge the alarms in " + ProductName + "."
}

// buttonLabel is the text of the button.
func (v wideView) buttonLabel() string {
	switch {
	case v.test:
		return "Open notifications"
	case !v.single:
		return "Open all alarms"
	}
	return "Open alarm"
}

// pillText is the severity word beside the event word ("MAJOR", "WAS MAJOR"), "" for the test mail.
func (v wideView) pillText() string {
	m := v.m
	switch {
	case v.test:
		return ""
	case m.Event == EventCleared && m.Severity != "":
		return "Was " + severityWord(m.Severity)
	case m.Severity != "" || len(m.Alarms) > 0:
		return severityWord(m.Severity)
	}
	return ""
}

func (v wideView) eventWord() string {
	if v.m.EventWord != "" {
		return v.m.EventWord
	}
	return EventLabel(v.m.Event)
}

// testTransport and testRecipients describe a test mail's sender: the transport (only the Graph one writes a Bcc header),
// the From address and the NUMBER of recipients. An address of a recipient is never printed.
func (v wideView) testTable() [][2]string {
	transport := "SMTP"
	if v.o.BccHeader {
		transport = "Microsoft Graph"
	}
	sender := "-"
	if a, ok := cleanAddr(v.o.From); ok {
		sender = wideClean(a.Address)
	}
	n := 0
	if to, cc, bcc, err := v.o.recipients(); err == nil {
		n = len(to) + len(cc) + len(bcc)
	}
	layout := "wide"
	link := "configured"
	if v.link == "" {
		link = "missing: set the public address of the monitor, the mail has no link"
	}
	return [][2]string{{"Transport", transport}, {"Sender", sender}, {"Recipients", fmt.Sprint(n)}, {"Layout", layout}, {"Link", link}}
}

// ---- the HTML ------------------------------------------------------------------------

// wideCols is the column layout of the alarm table; the widths add up to wideInnerW.
type wideCols struct{ bar, sev, name, where, services, since, age int }

func (v wideView) cols() wideCols {
	c := wideCols{bar: 4, sev: 96, name: 184, where: 180, services: 118, since: 80, age: 58}
	if !v.utc { // "11:53 CET · 10:53 UTC" needs more room
		c.name, c.where, c.services, c.since, c.age = 170, 170, 114, 112, 54
	}
	if v.collapsed {
		c.where += c.name
		c.name = 0
	}
	return c
}

func (c wideCols) count() int {
	if c.name == 0 {
		return 6
	}
	return 7
}

// colWideMajor is the compact layout's orange, a little darker: white text on it has a contrast ratio of at least 4.5 to 1.
const colWideMajor = "#d13f12"

// wideSev is the colour of a severity in the wide layout: sevColor, with the darker orange for major.
func wideSev(sev string) string {
	if c := sevColor(sev); c != "#d84315" {
		return c
	}
	return colWideMajor
}

// wideBand is bandFor with the darker orange.
func wideBand(m Message) band {
	b := bandFor(m)
	if b.bg == "#d84315" {
		b.bg = colWideMajor
	}
	if b.pillFg == "#d84315" {
		b.pillFg = colWideMajor
	}
	return b
}

// pillColors are the background and text of a severity word on its colour (dark text on the yellow).
func pillColors(sev string) (bg, fg string) {
	bg = wideSev(sev)
	if bg == "#f9a825" {
		return bg, colText
	}
	return bg, "#ffffff"
}

const wideStyle = `<style>` +
	`@media (prefers-color-scheme:dark){.bg-page{background:#121417 !important}.card{background:#1e2227 !important}` +
	`.strip{background:#272c32 !important}.zebra{background:#242930 !important}.th{background:#2b3138 !important}` +
	`.txt{color:#e8eaed !important}.mute{color:#9aa4ae !important}.rule{border-color:#343a41 !important}}` +
	`[data-ogsc] .txt{color:#e8eaed !important}[data-ogsc] .mute{color:#9aa4ae !important}` +
	`[data-ogsb] .bg-page{background-color:#121417 !important}[data-ogsb] .card{background-color:#1e2227 !important}` +
	`[data-ogsb] .strip{background-color:#272c32 !important}[data-ogsb] .zebra{background-color:#242930 !important}` +
	`[data-ogsb] .th{background-color:#2b3138 !important}` +
	`@media only screen and (max-width:640px){.stack{display:block !important;width:100% !important;box-sizing:border-box !important;padding-left:24px !important;padding-right:24px !important}` +
	`.fstack{display:block !important;width:100% !important}.hs{display:none !important}.ss{display:block !important}}` +
	`</style>`

// wideHTML renders the wide layout: docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 6.2 to 6.5.
func (m Message) wideHTML(o emailOpts) string {
	v := newWideView(m, o)
	out := v.html()
	// A mail must stay far below the size Gmail clips at (about 102 KB): hostile or merely huge values cost rows, never the
	// footer. The rows that go are counted in "+ N more".
	for len(out) > wideHTMLMax && len(v.lines) > 3 {
		v.dropRows()
		out = v.html()
	}
	return out
}

// dropRows lists fewer alarms: a quarter fewer, at least one.
func (v *wideView) dropRows() {
	n := len(v.lines) - len(v.lines)/4 - 1
	if n < 3 {
		n = 3
	}
	v.lines = v.lines[:n]
	v.more = v.m.Total - n
	if v.more < 0 {
		v.more = 0
	}
}

func (v wideView) html() string {
	m := v.m
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	bd := wideBand(m)

	w("<!doctype html>\n")
	w(`<html lang="en"><head>` + "\n")
	w(`<meta charset="utf-8">` + "\n")
	w(`<meta name="viewport" content="width=device-width,initial-scale=1">` + "\n")
	w(`<meta name="color-scheme" content="light dark">` + "\n")
	w(`<meta name="supported-color-schemes" content="light dark">` + "\n")
	w("<title>%s</title>\n", wt(m.Subject, 120))
	w("%s\n</head>\n", wideStyle)
	w(`<body bgcolor="%s" class="bg-page" style="margin:0;background:%s;font-family:%s;color:%s;-webkit-text-size-adjust:100%%;-ms-text-size-adjust:100%%">`+"\n", colPage, colPage, wideFont, colText)
	// The preheader: the grey text a mail list shows after the subject; the filler keeps the body text out of it.
	w(`<div style="display:none;max-height:0;overflow:hidden;opacity:0;font-size:1px;line-height:1px;color:%s;mso-hide:all">%s%s</div>`+"\n",
		colPage, wt(m.preheader(), 140), strings.Repeat("&zwnj;&nbsp;", 40))
	w(`<table %s width="100%%" bgcolor="%s" class="bg-page" style="background:%s"><tr><td align="center" style="padding:16px 8px">`+"\n", tblAttrs, colPage, colPage)
	w(`<table %s width="%d" bgcolor="#ffffff" class="card" style="width:100%%;max-width:%dpx;background:#ffffff;border-radius:8px">`+"\n", tblAttrs, wideWidth, wideWidth)

	// 1. The band: event word and product on the left, the severity as a word on the right, the name, the counts.
	w(`<tr><td bgcolor="%s" style="background:%s;color:%s;padding:20px 24px;border-radius:8px 8px 0 0">`+"\n", bd.bg, bd.bg, bd.fg)
	w(`<table %s width="100%%"><tr>`, tblAttrs)
	w(`<td valign="middle" style="font-family:%s;font-size:13px;line-height:22px;color:%s"><span style="font-weight:bold;letter-spacing:1px">%s</span> &middot; %s</td>`,
		wideFont, bd.fg, escHTML(strings.ToUpper(v.eventWord())), escHTML(ProductName))
	if pill := v.pillText(); pill != "" {
		w(`<td align="right" valign="middle"><table %s><tr><td bgcolor="%s" style="background:%s;color:%s;padding:2px 12px;font-family:%s;font-size:13px;line-height:20px;font-weight:bold;letter-spacing:1px;border-radius:11px;white-space:nowrap">%s</td></tr></table></td>`,
			tblAttrs, bd.pillBg, bd.pillBg, bd.pillFg, wideFont, escHTML(strings.ToUpper(pill)))
	}
	w("</tr></table>\n")
	w(`<h2 style="margin:10px 0 0;font-family:%s;font-size:24px;line-height:30px;font-weight:bold;color:%s;word-break:break-word">%s</h2>`+"\n", wideFont, bd.fg, wt(v.heading, wideNameSolo))
	if !v.single && !v.test {
		if c := countsText(m); c != "" {
			w(`<div style="margin:6px 0 0;font-family:%s;font-size:14px;line-height:20px;color:%s">%s</div>`+"\n", wideFont, bd.fg, escHTML(c))
		}
	}
	w("</td></tr>\n")

	// 2. The summary strip: what happened, the next step and the button.
	big, sentence := v.summary()
	w(`<tr><td bgcolor="%s" class="strip" style="background:%s"><table %s width="100%%"><tr>`+"\n", colStrip, colStrip, tblAttrs)
	w(`<td class="stack txt" width="62%%" valign="top" style="padding:18px 16px 18px 24px;font-family:%s;color:%s">`, wideFont, colText)
	w(`<div class="mute" style="font-size:13px;line-height:18px;font-weight:bold;letter-spacing:1px;color:%s">WHAT HAPPENED</div>`, colMuted)
	if big != "" {
		w(`<div class="txt" style="margin:6px 0 0;font-size:24px;line-height:30px;font-weight:bold;color:%s">%s</div>`, "#1b5e20", escHTML(big))
	}
	w(`<div class="txt" style="margin:6px 0 0;font-size:15px;line-height:22px;color:%s;word-break:break-word">%s</div></td>`+"\n", colText, escHTML(sentence))
	w(`<td class="stack txt" width="38%%" valign="top" style="padding:18px 24px 18px 16px;font-family:%s;color:%s">`, wideFont, colText)
	w(`<div class="mute" style="font-size:13px;line-height:18px;font-weight:bold;letter-spacing:1px;color:%s">NEXT STEP</div>`, colMuted)
	w(`<div class="txt" style="margin:6px 0 0;font-size:15px;line-height:22px;color:%s">%s</div>`, colText, escHTML(v.nextStep()))
	if link := href(v.link); link != "" {
		w(`<table %s width="100%%" style="margin:12px 0 0"><tr><td align="center" bgcolor="%s" height="44" style="background:%s;border-radius:6px;height:44px">`, tblAttrs, colButton, colButton)
		w(`<a href="%s" style="display:block;font-family:%s;font-size:16px;line-height:44px;height:44px;mso-line-height-rule:exactly;font-weight:bold;color:#ffffff;text-decoration:none;text-align:center">%s</a>`, link, wideFont, v.buttonLabel())
		w("</td></tr></table>")
	}
	w("</td>\n</tr></table></td></tr>\n")

	// 3. The facts of the only alarm, or 4. the table of a group.
	switch {
	case v.test:
	case v.single:
		v.writeFacts(&b, m.Alarms[0])
	default:
		v.writeTable(&b)
	}

	// 5. The footer, and for the test mail the table of what was sent how.
	if v.test {
		w(`<tr><td style="padding:16px 24px 4px"><table %s width="100%%">`+"\n", tblAttrs)
		for _, kv := range v.testTable() {
			w(`<tr><td width="110" valign="top" class="mute" style="padding:3px 12px 3px 0;font-family:%s;font-size:13px;line-height:20px;color:%s">%s</td>`+
				`<td valign="top" class="txt" style="padding:3px 0;font-family:%s;font-size:14px;line-height:20px;color:%s;word-break:break-word">%s</td></tr>`+"\n",
				wideFont, colMuted, escHTML(kv[0]), wideFont, colText, wt(kv[1], 200))
		}
		w("</table></td></tr>\n")
	}
	left := []string{}
	if m.Rule != "" {
		left = append(left, "Rule: "+wt(m.Rule, wideNameSolo))
	}
	if r := v.ref(); r != "" {
		left = append(left, "Ref "+escHTML(r))
	}
	w(`<tr><td class="rule" style="padding:14px 24px 18px;border-top:1px solid %s;font-family:%s;font-size:13px;line-height:20px;color:%s">`+"\n", colRule, wideFont, colMuted)
	w(`<table %s width="100%%"><tr>`, tblAttrs)
	w(`<td class="mute" valign="top" style="font-size:13px;line-height:20px;color:%s;word-break:break-word">%s</td>`, colMuted, strings.Join(left, " &middot; "))
	if s := v.sent(); s != "" {
		w(`<td class="mute" align="right" valign="top" style="font-size:13px;line-height:20px;color:%s;white-space:nowrap">Sent %s</td>`, colMuted, escHTML(s))
	}
	w("</tr></table>\n")
	w(`<div class="mute" style="font-size:13px;line-height:20px;color:%s">%s &middot; %s</div>`+"\n", colMuted, escHTML(ProductName), escHTML(v.zoneNote()))
	w("</td></tr>\n")
	w("</table>\n</td></tr></table>\n</body></html>\n")
	return b.String()
}

// writeFacts is the two-column fact table of a single alarm: a muted label above each value.
func (v wideView) writeFacts(b *strings.Builder, l AlarmLine) {
	w := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }
	cell := func(label, value string) {
		if label == "" {
			w(`<td class="fstack" width="50%%" valign="top" style="padding:0 12px 16px 0">&nbsp;</td>`)
			return
		}
		w(`<td class="fstack txt" width="50%%" valign="top" style="padding:0 12px 16px 0;font-family:%s;color:%s">`+
			`<div class="mute" style="font-size:13px;line-height:18px;color:%s">%s</div>`+
			`<div class="txt" style="font-size:16px;line-height:24px;color:%s;word-break:break-word">%s</div></td>`, wideFont, colText, colMuted, label, colText, value)
	}
	row := func(l1, v1, l2, v2 string) {
		if v1 == "" && v2 == "" {
			return
		}
		w("<tr>")
		if v1 == "" {
			l1 = ""
		}
		if v2 == "" {
			l2 = ""
		}
		cell(l1, v1)
		cell(l2, v2)
		w("</tr>\n")
	}
	w(`<tr><td style="padding:20px 24px 4px"><table %s width="100%%">`+"\n", tblAttrs)
	var where, services string
	if p := placeOf(l); p != "" {
		where = wt(p, wideNameSolo)
	}
	if s := l.servicesText(); s != "" {
		services = wt(s, wideNameSolo)
	}
	row("Where", where, "Services", services)
	if l.ClearedAt != nil {
		row("Opened &rarr; Resolved", escHTML(v.when(l.Since)+" → "+v.when(*l.ClearedAt)), "Lasted", escHTML(l.DurationText))
	} else {
		row("Since", escHTML(v.when(l.Since)), "Age", escHTML(l.AgeText))
	}
	if l.Detail != "" {
		w(`<tr><td colspan="2" style="padding:0 0 12px"><table %s width="100%%"><tr><td class="rule txt" style="padding:2px 0 2px 14px;border-left:3px solid %s;font-family:%s;font-size:15px;line-height:22px;font-style:italic;color:%s;word-break:break-word">%s</td></tr></table></td></tr>`+"\n",
			tblAttrs, colRuleBg, wideFont, colText, wt(l.Detail, wideDetail))
	}
	w("</table></td></tr>\n")
}

// writeTable is the alarm table of a group: a header row, then a row per listed alarm (with a sub-header per severity when
// there are more than ten), and "+ N more".
func (v wideView) writeTable(b *strings.Builder) {
	w := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }
	c := v.cols()
	n := c.count()
	ageHead := "Age"
	if v.m.Event == EventCleared {
		ageHead = "Lasted"
	}
	w(`<tr><td style="padding:20px 20px 8px"><table %s width="100%%">`+"\n", tblAttrs)

	th := func(width int, text string, hide bool) {
		cls := "th mute"
		if hide {
			cls += " hs"
		}
		w(`<td width="%d" valign="bottom" bgcolor="%s" class="%s" style="background:%s;padding:8px 6px;font-family:%s;font-size:13px;line-height:18px;font-weight:bold;color:%s">%s</td>`,
			width, colStrip, cls, colStrip, wideFont, colMuted, text)
	}
	w("<tr>")
	th(c.bar, "&nbsp;", false)
	th(c.sev, "Severity", true)
	if c.name > 0 {
		th(c.name, "Alarm", false)
	}
	th(c.where, "Where", false)
	th(c.services, "Services", true)
	th(c.since, "Since", true)
	th(c.age, ageHead, true)
	w("</tr>\n")

	byGroup := len(v.lines) > MaxListed
	counts := map[string]int{}
	for _, cs := range v.m.Counts {
		counts[cs.Severity] = cs.N
	}
	listed := map[string]int{}
	for _, l := range v.lines {
		listed[strings.ToLower(l.Severity)]++
	}
	prev := "\x00"
	zebra := false
	for _, l := range v.lines {
		sev := strings.ToLower(l.Severity)
		if byGroup && sev != prev {
			head := fmt.Sprintf("%s (%d)", severityWord(sev), counts[sev])
			if listed[sev] < counts[sev] {
				head = fmt.Sprintf("%s (%d of %d)", severityWord(sev), listed[sev], counts[sev])
			}
			w(`<tr><td colspan="%d" class="txt" style="padding:14px 6px 4px;font-family:%s;font-size:13px;font-weight:bold;letter-spacing:1px;line-height:18px;color:%s">%s</td></tr>`+"\n",
				n, wideFont, colText, escHTML(strings.ToUpper(head)))
			zebra = false
		}
		prev = sev
		v.writeRow(b, l, c, zebra)
		zebra = !zebra
	}
	if v.more > 0 {
		more := fmt.Sprintf("+ %d more", v.more)
		if link := href(v.link); link != "" {
			more += fmt.Sprintf(` &middot; <a href="%s" class="txt" style="color:%s;text-decoration:underline">Show all alarms</a>`, link, colText)
		} else {
			more = escHTML(more)
		}
		w(`<tr><td colspan="%d" class="mute" style="padding:12px 6px 4px;font-family:%s;font-size:14px;line-height:20px;color:%s">%s</td></tr>`+"\n", n, wideFont, colMuted, more)
	}
	w("</table></td></tr>\n")
}

// writeRow is one alarm of the table: bar, severity word, name, where, services, since, age; all but the name and the place are hidden on a
// narrow screen, where the first text cell shows them in a line under its text instead (the Where column stays).
func (v wideView) writeRow(b *strings.Builder, l AlarmLine, c wideCols, zebra bool) {
	w := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }
	// A zebra row carries its colour on the <tr> (bgcolor and style) once, not on each of its cells.
	trAttrs := ` valign="top"`
	if zebra {
		trAttrs = fmt.Sprintf(` valign="top" bgcolor="%s" class="zebra" style="background:%s"`, colZebra, colZebra)
	}
	const cls = "txt"
	td := func(width int, class string, extra, content string) {
		wa := ""
		if width > 0 {
			wa = fmt.Sprintf(` width="%d"`, width)
		}
		w(`<td%s class="%s" style="%s">%s</td>`, wa, class, extra, content)
	}
	cellStyle := fmt.Sprintf("padding:8px 6px;font-family:%s;font-size:14px;line-height:20px", wideFont)
	const wrap = ";word-break:break-word"

	// The line a narrow screen shows under the first text cell: everything the hidden columns say.
	var sub []string
	sub = append(sub, escHTML(severityWord(l.Severity)))
	if s := l.servicesText(); s != "" {
		sub = append(sub, wt(s, wideSubMax))
	}
	if !l.Since.IsZero() {
		sub = append(sub, escHTML(v.when(l.Since)))
	}
	if l.DurationText != "" {
		sub = append(sub, escHTML(lineAge(l)))
	}
	subDiv := fmt.Sprintf(`<div class="mute ss" style="display:none;mso-hide:all;margin:2px 0 0;font-size:13px;line-height:18px;font-weight:normal;color:%s">%s</div>`, colMuted, strings.Join(sub, " &middot; "))

	first := func(text string) string { // the bold first text cell, a link to the alarm when there is one
		if h := href(safeLink(l.Link)); h != "" {
			text = fmt.Sprintf(`<a href="%s" class="txt" style="color:%s;text-decoration:none">%s</a>`, h, colText, text)
		}
		return text + subDiv
	}

	w(`<tr%s>`, trAttrs)
	w(`<td width="%d" bgcolor="%s" style="background:%s;font-size:13px;line-height:13px">&nbsp;</td>`, c.bar, wideSev(l.Severity), wideSev(l.Severity))
	pbg, pfg := pillColors(l.Severity)
	td(c.sev, cls+" hs", "padding:8px 4px 8px 8px;font-family:"+wideFont,
		fmt.Sprintf(`<table %s><tr><td bgcolor="%s" style="background:%s;color:%s;padding:1px 7px;font-size:13px;line-height:20px;font-weight:bold;border-radius:10px">%s</td></tr></table>`,
			tblAttrs, pbg, pbg, pfg, escHTML(strings.ToUpper(severityWord(l.Severity)))))
	place := ""
	if p := placeOf(l); p != "" {
		place = wt(p, wideCellMax)
	}
	if c.name > 0 {
		td(c.name, cls, cellStyle+wrap+";font-weight:bold", first(wt(l.Name, wideCellMax)))
		td(c.where, cls, cellStyle+wrap, place)
	} else {
		if place == "" {
			place = wt(l.Name, wideCellMax)
		}
		td(c.where, cls, cellStyle+wrap+";font-weight:bold", first(place))
	}
	td(c.services, cls+" hs", cellStyle+wrap, wt(l.servicesText(), wideCellMax))
	since := ""
	if !l.Since.IsZero() {
		since = strings.ReplaceAll(escHTML(v.when(l.Since)), " · ", "<br>")
	}
	td(c.since, cls+" hs", cellStyle, since)
	td(c.age, cls+" hs", cellStyle, escHTML(l.DurationText))
	w("</tr>\n")
	if l.Detail != "" { // a backup alarm: which programme and which block failed, italic under its row
		w(`<tr%s><td colspan="%d" class="%s" style="%s">%s</td></tr>`+"\n", trAttrs, c.count(), cls,
			fmt.Sprintf("padding:0 6px 8px 14px;font-family:%s;font-size:13px;line-height:20px;font-style:italic;color:%s;word-break:break-word", wideFont, colText),
			wt(l.DetailShort, wideDetail))
	}
}
