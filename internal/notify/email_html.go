package notify

import (
	"fmt"
	"html"
	"strings"
)

// The email HTML (docs/DESIGN_NOTIFICATIONS.md, "Email"): one column read first on a phone. Table layout with inline styles
// and bgcolor attributes (Outlook), no images and no external resources, a card of at most 600 px, dark text on a white card
// so that Gmail's automatic inversion stays legible, and a prefers-color-scheme block for clients that honour it.

const (
	emailFont   = `-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif`
	colText     = "#1a1d21"
	colMuted    = "#5f6b76"
	colRule     = "#e3e6ea"
	colPage     = "#f4f5f7"
	colButton   = "#1f6feb"
	colResolved = "#2e7d32"
	colTest     = "#1565c0"
	colInfo     = "#546e7a"

	// Longest values the HTML part shows; the plain part carries the full text. Gmail clips a message at about 102 KB.
	htmlNameMax   = 200
	htmlDetailMax = 1000
)

// sevColor is the colour of a severity (the band of an opened alarm, the bar of a row in a group).
func sevColor(sev string) string {
	switch strings.ToLower(sev) {
	case "critical":
		return "#c62828"
	case "major":
		return "#d84315"
	case "minor", "warning":
		return "#f9a825"
	}
	return colInfo
}

// band is the colours of the coloured header: its background, its text, and the pill beside the event word.
type band struct{ bg, fg, pillBg, pillFg string }

func bandFor(m Message) band {
	switch {
	case m.Event == EventCleared:
		return band{colResolved, "#ffffff", "#ffffff", "#1b5e20"}
	case m.Event == EventTest:
		return band{colTest, "#ffffff", "#ffffff", "#0d47a1"}
	}
	switch c := sevColor(m.Severity); c {
	case "#f9a825": // dark text on yellow
		return band{c, colText, colText, "#ffd54f"}
	default:
		return band{c, "#ffffff", "#ffffff", c}
	}
}

// txt makes a value fit the mail: valid UTF-8, at most max runes, escaped for a text node.
func txt(s string, max int) string {
	return escHTML(clipRunes(strings.ToValidUTF8(s, "�"), max))
}

// href is the escaped link for an attribute, or "" when it is not a web address (the link comes from the public base URL
// setting; a mail never carries any other kind).
func href(link string) string {
	if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
		return ""
	}
	return html.EscapeString(link)
}

// countsText is "3 Critical · 5 Major · 6 Minor".
func countsText(m Message) string {
	var parts []string
	for _, c := range m.Counts {
		parts = append(parts, fmt.Sprintf("%d %s", c.N, c.Word))
	}
	return strings.Join(parts, " · ")
}

// lineAge is how long a group row says an alarm has been (or was) open: "opened 7 min ago", "lasted 6 min".
func lineAge(l AlarmLine) string {
	switch {
	case l.ClearedAt != nil && l.DurationText != "":
		return "lasted " + l.DurationText
	case l.AgeText != "":
		return "opened " + l.AgeText
	}
	return ""
}

func joinDot(parts ...string) string { return strings.Join(nonEmpty(parts...), " · ") }

// preheader is the grey text a phone's mail list shows after the subject.
func (m Message) preheader() string {
	if m.Event == EventTest {
		return "Your email channel works. Sent by " + ProductName + "."
	}
	if m.Total == 1 && len(m.Alarms) == 1 {
		l := m.Alarms[0]
		if m.Event == EventCleared {
			lead := "Resolved"
			if l.ClearedAt != nil && l.DurationText != "" {
				lead += " after " + l.DurationText
			}
			return joinDot(lead, l.Place)
		}
		return joinDot(severityWord(m.Severity), l.Place, l.AgeText)
	}
	lead := m.EventWord
	if lead == "" {
		lead = EventLabel(m.Event)
	}
	return joinDot(lead, countsText(m))
}

// HTML renders the message as a self-contained HTML document: inline styles, no images, no external resources.
func (m Message) HTML() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	bd := bandFor(m)
	single := m.Total == 1 && len(m.Alarms) == 1

	eventWord := m.EventWord
	if eventWord == "" {
		eventWord = EventLabel(m.Event)
	}
	pill := ""
	switch {
	case m.Event == EventTest:
	case m.Event == EventCleared && m.Severity != "":
		pill = "Was " + severityWord(m.Severity)
	case m.Severity != "" || len(m.Alarms) > 0:
		pill = severityWord(m.Severity)
	}
	// What the h2 says: the alarm's name, or "14 × name" / "14 alarms" for a group.
	var heading string
	switch {
	case single:
		heading = m.Alarms[0].Name
	case strings.Contains(m.Headline, " · "):
		heading = m.Headline[strings.Index(m.Headline, " · ")+len(" · "):]
	default:
		heading = m.Title
	}
	// A name collapsed into the header of a group ("14 × name"): its rows do not repeat it.
	collapsed := !single && strings.HasPrefix(heading, fmt.Sprintf("%d × ", m.Total))

	w(`<!doctype html>` + "\n")
	w(`<html lang="en" xmlns="http://www.w3.org/1999/xhtml"><head>` + "\n")
	w(`<meta charset="utf-8">` + "\n")
	w(`<meta name="viewport" content="width=device-width,initial-scale=1">` + "\n")
	w(`<meta name="color-scheme" content="light dark">` + "\n")
	w(`<meta name="supported-color-schemes" content="light dark">` + "\n")
	w(`<title>%s</title>`+"\n", txt(m.Subject, 120))
	w(`<style>@media (prefers-color-scheme: dark){.bg-page{background:#121417 !important}.card{background:#1e2227 !important}` +
		`.txt{color:#e8eaed !important}.mute{color:#9aa4ae !important}.rule{border-color:#343a41 !important}}</style>` + "\n")
	w(`</head>` + "\n")
	w(`<body bgcolor="%s" class="bg-page" style="margin:0;padding:0;background:%s;font-family:%s;color:%s;-webkit-text-size-adjust:100%%">`+"\n", colPage, colPage, emailFont, colText)
	w(`<div style="display:none;max-height:0;max-width:0;overflow:hidden;opacity:0;font-size:1px;line-height:1px;color:%s;mso-hide:all">%s%s</div>`+"\n",
		colPage, txt(m.preheader(), 140), strings.Repeat("&zwnj;&nbsp;", 40))
	w(`<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" bgcolor="%s" class="bg-page" style="background:%s"><tr><td align="center" style="padding:12px 8px">`+"\n", colPage, colPage)
	w(`<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" bgcolor="#ffffff" class="card" style="width:100%%;max-width:600px;background:#ffffff;border-radius:8px">` + "\n")

	// The band: event word and severity pill, the name (or the group) in the h2.
	w(`<tr><td bgcolor="%s" style="background:%s;color:%s;padding:16px 20px;border-radius:8px 8px 0 0">`+"\n", bd.bg, bd.bg, bd.fg)
	w(`<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0"><tr>`)
	w(`<td style="font-family:%s;font-size:12px;line-height:20px;font-weight:bold;letter-spacing:1px;color:%s">%s</td>`, emailFont, bd.fg, escHTML(strings.ToUpper(eventWord)))
	if pill != "" {
		w(`<td align="right" style="font-family:%s"><span style="display:inline-block;background:%s;color:%s;font-size:12px;line-height:18px;font-weight:bold;letter-spacing:1px;padding:1px 10px;border-radius:10px">%s</span></td>`,
			emailFont, bd.pillBg, bd.pillFg, escHTML(strings.ToUpper(pill)))
	}
	w(`</tr></table>` + "\n")
	w(`<h2 style="margin:8px 0 0;font-family:%s;font-size:22px;line-height:28px;font-weight:bold;color:%s;word-break:break-word">%s</h2>`+"\n", emailFont, bd.fg, txt(heading, htmlNameMax))
	if !single && m.Event != EventTest {
		if c := countsText(m); c != "" {
			w(`<div style="margin:4px 0 0;font-family:%s;font-size:14px;line-height:20px;color:%s">%s</div>`+"\n", emailFont, bd.fg, escHTML(c))
		}
	}
	w(`</td></tr>` + "\n")

	// The body.
	w(`<tr><td style="padding:8px 20px 4px;font-family:%s;color:%s" class="txt">`+"\n", emailFont, colText)
	if m.Event == EventTest {
		w(`<p class="txt" style="margin:12px 0 4px;font-size:15px;line-height:22px;color:%s">This is a test message from %s. Your email channel works.</p>`+"\n", colText, escHTML(ProductName))
	}
	for i, l := range m.Alarms {
		if single {
			writeAlarmDetails(&b, l)
			continue
		}
		writeAlarmRow(&b, l, collapsed, i == len(m.Alarms)-1 && m.more() == 0)
	}
	if n := m.more(); n > 0 {
		w(`<p class="mute" style="margin:8px 0 4px;font-size:14px;line-height:20px;color:%s">+ %d more</p>`+"\n", colMuted, n)
	}
	w(`</td></tr>` + "\n")

	// The button: a table cell with a background and a block link of 48 px, which Outlook honours too.
	if link := href(m.Link); link != "" {
		label := "Open alarm"
		switch {
		case m.Event == EventTest:
			label = "Open notifications"
		case !single:
			label = "Open all alarms"
		}
		w(`<tr><td style="padding:12px 20px 20px"><table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0"><tr>`)
		w(`<td align="center" bgcolor="%s" height="48" style="background:%s;border-radius:6px;height:48px">`, colButton, colButton)
		w(`<a href="%s" style="display:block;font-family:%s;font-size:16px;line-height:48px;height:48px;mso-line-height-rule:exactly;font-weight:bold;color:#ffffff;text-decoration:none;text-align:center">%s</a>`, link, emailFont, label)
		w(`</td></tr></table></td></tr>` + "\n")
	}

	// The footer.
	foot := []string{}
	if m.Rule != "" {
		foot = append(foot, "Rule: "+txt(m.Rule, htmlNameMax))
	}
	if !m.SentAt.IsZero() {
		foot = append(foot, "sent "+shortTS(m.SentAt, m.SentAt))
	}
	w(`<tr><td class="rule" style="padding:12px 20px 16px;border-top:1px solid %s;font-family:%s;font-size:12px;line-height:18px;color:%s">`+"\n", colRule, emailFont, colMuted)
	if len(foot) > 0 {
		w(`<span class="mute" style="color:%s">%s</span><br>`+"\n", colMuted, strings.Join(foot, " · "))
	}
	w(`<span class="mute" style="color:%s">%s</span>`+"\n", colMuted, escHTML(ProductName))
	w(`</td></tr>` + "\n")
	w(`</table>` + "\n")
	w(`</td></tr></table>` + "\n")
	w(`</body></html>` + "\n")
	return b.String()
}

// writeAlarmDetails is the label/value block of the only alarm of a message: Where, Services, Since (with its age) and the
// detail, in full and in italics.
func writeAlarmDetails(b *strings.Builder, l AlarmLine) {
	kv := func(label, value string) {
		fmt.Fprintf(b, `<tr><td width="76" valign="top" class="mute" style="width:76px;padding:6px 12px 6px 0;font-size:13px;line-height:22px;color:%s">%s</td>`+
			`<td valign="top" class="txt" style="padding:6px 0;font-size:16px;line-height:22px;color:%s;word-break:break-word">%s</td></tr>`+"\n", colMuted, label, colText, value)
	}
	fmt.Fprint(b, `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:8px 0">`+"\n")
	where := l.Place
	if where == "" && l.Detail == "" {
		where = l.Where
	}
	if where != "" {
		kv("Where", txt(where, htmlNameMax))
	}
	if s := l.servicesText(); s != "" {
		kv("Services", txt(s, htmlNameMax))
	}
	if l.TimeText != "" {
		label := "Since"
		if l.ClearedAt != nil {
			label = "When"
		}
		kv(label, escHTML(l.TimeText))
	}
	if l.Detail != "" {
		fmt.Fprintf(b, `<tr><td colspan="2" class="txt" style="padding:8px 0 4px"><div class="txt rule" style="border-left:3px solid #cfd5db;padding:2px 0 2px 12px;font-size:15px;line-height:22px;font-style:italic;color:%s;word-break:break-word">%s</div></td></tr>`+"\n", colText, txt(l.Detail, htmlDetailMax))
	}
	fmt.Fprint(b, `</table>`+"\n")
}

// writeAlarmRow is one compact row of a group: a bar in the severity colour, the name (or the place when the header already
// has the name), then severity, place and age in one muted line. A divider separates the rows.
func writeAlarmRow(b *strings.Builder, l AlarmLine, collapsed, last bool) {
	main := txt(l.Name, htmlNameMax)
	sub := []string{escHTML(severityWord(l.Severity))}
	if collapsed {
		if l.Place != "" {
			main = txt(l.Place, htmlNameMax)
		}
	} else if l.Place != "" {
		sub = append(sub, txt(l.Place, htmlNameMax))
	}
	if a := lineAge(l); a != "" {
		sub = append(sub, escHTML(a))
	}
	if h := href(l.Link); h != "" {
		main = fmt.Sprintf(`<a href="%s" class="txt" style="color:%s;text-decoration:none">%s</a>`, h, colText, main)
	}
	border := ""
	if !last {
		border = "border-bottom:1px solid " + colRule + ";"
	}
	fmt.Fprintf(b, `<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" class="rule" style="%s"><tr>`, border)
	fmt.Fprintf(b, `<td width="4" bgcolor="%s" style="width:4px;background:%s;font-size:0;line-height:0">&nbsp;</td>`, sevColor(l.Severity), sevColor(l.Severity))
	fmt.Fprintf(b, `<td class="txt" style="padding:10px 0 10px 12px;font-size:16px;line-height:22px;font-weight:bold;color:%s;word-break:break-word">%s`, colText, main)
	fmt.Fprintf(b, `<div class="mute" style="font-size:13px;line-height:20px;font-weight:normal;color:%s">%s</div>`, colMuted, strings.Join(sub, " · "))
	if l.Detail != "" {
		fmt.Fprintf(b, `<div class="txt" style="font-size:13px;line-height:20px;font-weight:normal;font-style:italic;color:%s">%s</div>`, colText, txt(l.DetailShort, htmlDetailMax))
	}
	fmt.Fprint(b, `</td></tr></table>`+"\n")
}
