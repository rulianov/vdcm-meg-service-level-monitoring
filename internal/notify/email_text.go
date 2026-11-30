package notify

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// The plain-text part of the wide email layout (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 6.4). It is complete without the
// HTML: the same sections in the same order, wrapped at 78 columns (a URL is never broken) so that it reads in a monospace
// client. It is a function of its own: Text() is the Telegram fallback and is pinned by the golden files, it does not change.

const (
	textWidth   = 78
	textListMax = 160 // longest name, place or service list of one alarm in a list of alarms
)

// asciiText replaces the typographic separators the other renderers use with ASCII ones.
var asciiText = strings.NewReplacer(" › ", " > ", " × ", " x ", "×", "x", " · ", " / ")

func tx(s string) string { return asciiText.Replace(s) }

// tclip is a cleaned value of at most max runes with ASCII separators.
func tclip(s string, max int) string { return tx(wclip(s, max)) }

// wrapText wraps text at textWidth columns: the first line starts with first, the others with cont. A URL is never cut; any
// other word longer than a line is cut at the line's width.
func wrapText(first, cont, text string) []string {
	var lines []string
	cur, curLen, empty := first, utf8.RuneCountInString(first), true
	flush := func() {
		lines = append(lines, strings.TrimRight(cur, " "))
		cur, curLen, empty = cont, utf8.RuneCountInString(cont), true
	}
	for _, word := range strings.Fields(tx(text)) {
		isURL := strings.HasPrefix(word, "http://") || strings.HasPrefix(word, "https://")
		for word != "" {
			wl := utf8.RuneCountInString(word)
			room := textWidth - curLen
			if !empty {
				room--
			}
			switch {
			case wl <= room:
				if !empty {
					cur += " "
				}
				cur += word
				curLen += wl
				if !empty {
					curLen++
				}
				empty, word = false, ""
			case !empty:
				flush()
			case isURL:
				cur += word
				curLen += wl
				empty, word = false, ""
			default:
				if room < 1 {
					room = 1
				}
				r := []rune(word)
				cur += string(r[:room])
				word = string(r[room:])
				empty = false
				flush()
			}
		}
	}
	if !empty || len(lines) == 0 {
		flush()
	}
	return lines
}

type textOut struct{ b strings.Builder }

func (t *textOut) lines(l ...string) {
	for _, s := range l {
		t.b.WriteString(s)
		t.b.WriteString("\n")
	}
}

func (t *textOut) blank() { t.b.WriteString("\n") }

// kv writes "Label:   value" with the value wrapped under itself.
func (t *textOut) kv(width int, label, value string) {
	if value == "" {
		return
	}
	first := label + ":"
	first += strings.Repeat(" ", width-utf8.RuneCountInString(first))
	t.lines(wrapText(first, strings.Repeat(" ", width), value)...)
}

// textTitle is line one: "MAJOR - SRT input link lost", "RESOLVED - ...", "CRITICAL - 14 x Output bitrate zero".
func (v wideView) textTitle() string {
	m := v.m
	if v.test {
		return "TEST - " + ProductName
	}
	if i := strings.Index(m.Headline, " · "); i >= 0 {
		return strings.ToUpper(m.Headline[:i]) + " - " + tclip(m.Headline[i+len(" · "):], wideNameSolo)
	}
	if m.Headline != "" {
		return strings.ToUpper(tclip(m.Headline, wideNameSolo))
	}
	return tclip(m.Title, wideNameSolo)
}

// emailText renders the wide layout's plain-text part.
func (m Message) emailText(o emailOpts) string {
	v := newWideView(m, o)
	out := v.text()
	for len(out) > wideTextMax && len(v.lines) > 3 { // hostile or huge values cost rows, never the signature
		v.dropRows()
		out = v.text()
	}
	return out
}

func (v wideView) text() string {
	m := v.m
	t := &textOut{}
	t.lines(wrapText("", "", v.textTitle())...)
	t.blank()

	_, sentence := v.summary()
	t.lines("WHAT HAPPENED")
	t.lines(wrapText("", "", tx(sentence))...)
	t.blank()

	t.lines("NEXT STEP")
	t.lines(wrapText("", "", v.nextStep())...)
	if v.link != "" {
		t.lines(v.link)
	}
	t.blank()

	switch {
	case v.test:
		t.lines("DELIVERY")
		for _, kv := range v.testTable() {
			t.kv(12, kv[0], tx(kv[1]))
		}
		t.blank()
	case v.single:
		v.textDetails(t, m.Alarms[0])
	default:
		v.textAlarms(t)
	}

	// The signature block: the same facts as the footer of the HTML.
	t.lines("--")
	var first []string
	if m.Rule != "" {
		first = append(first, "Rule: "+tclip(m.Rule, wideNameSolo))
	}
	if r := v.ref(); r != "" {
		first = append(first, "Ref "+r)
	}
	if len(first) > 0 {
		t.lines(wrapText("", "  ", strings.Join(first, " | "))...)
	}
	second := ProductName
	if s := v.sent(); s != "" {
		second = "Sent " + s
		if v.utc {
			second += " (times are UTC)"
		}
		second += " | " + ProductName
	}
	t.lines(wrapText("", "  ", second)...)
	if !v.utc {
		t.lines(wrapText("", "  ", v.zoneNote())...)
	}
	return t.b.String()
}

// textDetails is the DETAILS block of a single alarm.
func (v wideView) textDetails(t *textOut, l AlarmLine) {
	t.lines("DETAILS")
	t.kv(11, "Where", tclip(placeOf(l), wideNameSolo))
	if len(l.Services) > 0 {
		t.kv(11, "Services", tclip(strings.Join(l.Services, ", "), 300))
	}
	if l.ClearedAt != nil {
		t.kv(11, "Opened", v.when(l.Since))
		t.kv(11, "Resolved", v.when(*l.ClearedAt))
		t.kv(11, "Lasted", l.DurationText)
	} else if !l.Since.IsZero() {
		s := v.when(l.Since)
		if l.AgeText != "" {
			s += " (" + l.AgeText + ")"
		}
		t.kv(11, "Since", s)
	}
	t.kv(11, "Detail", tclip(l.Detail, wideDetail))
	t.blank()
}

// textAlarms is the list of a group: one block per listed alarm and "... and N more".
func (v wideView) textAlarms(t *textOut) {
	t.lines(fmt.Sprintf("ALARMS (%d)", v.m.Total))
	for i, l := range v.lines {
		t.blank()
		head := fmt.Sprintf("[%s] %s", strings.ToUpper(severityWord(l.Severity)), tclip(l.Name, textListMax))
		t.lines(wrapText(fmt.Sprintf("%2d. ", i+1), "    ", head)...)
		const w = 14 // "    Services: "
		pad := func(label, value string) {
			if value == "" {
				return
			}
			first := "    " + label + ":"
			first += strings.Repeat(" ", w-utf8.RuneCountInString(first))
			t.lines(wrapText(first, strings.Repeat(" ", w), value)...)
		}
		pad("Where", tclip(placeOf(l), textListMax))
		pad("Services", tclip(l.servicesText(), textListMax))
		if !l.Since.IsZero() {
			s := v.when(l.Since)
			switch {
			case l.ClearedAt != nil && l.DurationText != "":
				s += ", lasted " + l.DurationText
			case l.AgeText != "":
				s += " (" + l.AgeText + ")"
			}
			pad("Since", s)
		}
		if l.Detail != "" {
			pad("Detail", tclip(l.DetailShort, wideDetail))
		}
		if u := safeLink(l.Link); u != "" {
			t.lines("    " + u)
		}
	}
	if v.more > 0 {
		t.blank()
		t.lines(fmt.Sprintf("... and %d more", v.more))
	}
	t.blank()
}
