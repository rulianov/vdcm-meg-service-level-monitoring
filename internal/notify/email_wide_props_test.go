package notify

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// hostile is text that no mail may be broken by: markup, quotes, an emoji with joiners, right-to-left text, a bidirectional
// override, the line and paragraph separators, controls of every kind.
const hostile = "<b>&\"'</td></table><script>alert(1)</script>\x00\x01\x1b\u202e\u2066\u2028\u2029\r\n\t\u0085 " +
	"שלום עולם مرحبا بالعالم 日本語 🔴👩‍👩‍👧 "

// wideProps are the messages every wide property is checked on: every event with 1, 2, 14 and 300 alarms, in clean and
// hostile data, in UTC and in Europe/Berlin, plus the goldens' own cases.
func wideProps(t *testing.T) map[string]struct {
	m Message
	o emailOpts
} {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tzdata: ", err)
	}
	out := map[string]struct {
		m Message
		o emailOpts
	}{}
	add := func(name string, m Message, o emailOpts) {
		out[name] = struct {
			m Message
			o emailOpts
		}{m, o}
	}
	for _, c := range wideCases() {
		add("golden/"+c.name, c.message(), c.o)
	}
	for _, odd := range []bool{false, true} {
		for name, m := range emailMessages(odd) {
			add(fmt.Sprintf("emailMessages/%s/odd=%v", name, odd), m, wideOpts())
		}
	}
	for _, ev := range []Event{EventOpen, EventCleared, EventRepeat, EventFlapping, EventTest} {
		for _, n := range []int{1, 2, 14, 300} {
			p := manyPayload(ev, n)
			p.Rule = hostile
			for i := range p.Alarms {
				a := &p.Alarms[i]
				a.Name, a.VDCMName, a.EntityName = hostile+strings.Repeat("n", 5000), hostile, hostile+strings.Repeat("e", 5000)
				a.EntityNet = ":34004 " + hostile
				a.Subject, a.Category = hostile+strings.Repeat("s", 5000), []string{"redundancy", "loss"}[i%2]
				a.Services = []ServiceRef{{Name: hostile}, {Name: strings.Repeat("v", 5000)}, {Name: "c"}, {Name: "d"}, {Name: "e"}}
			}
			m := BuildMessage("d-"+hostile, p, "https://monitor.example.com", goldenNow)
			o := wideOpts()
			add(fmt.Sprintf("hostile/%s/%d", ev, n), m, o)
			o.TimeZone = berlin
			add(fmt.Sprintf("hostile-berlin/%s/%d", ev, n), m, o)
		}
	}
	return out
}

// rowRE matches the line of an alarm's row of the table (a zebra row has its colour on the <tr>).
var rowRE = regexp.MustCompile(`^<tr valign="top"[^>]*><td width="4" bgcolor="`)

func countRows(h string) int {
	n := 0
	for _, line := range strings.Split(h, "\n") {
		if rowRE.MatchString(line) {
			n++
		}
	}
	return n
}

var anyTagRE = regexp.MustCompile(`<[^>]*>`)

func hasBadRune(s string, allowNL bool) (rune, bool) {
	for _, r := range s {
		switch {
		case r == '\n' && allowNL:
		case unicode.IsControl(r), r == 0x2028, r == 0x2029, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0xFFFD:
			return r, true
		}
	}
	return 0, false
}

func TestWideEmailHTMLProperties(t *testing.T) {
	for name, c := range wideProps(t) {
		h := c.m.wideHTML(c.o)
		if err := tagsBalance(h); err != nil {
			t.Errorf("%s: tags: %v", name, err)
		}
		low := strings.ToLower(h)
		for _, bad := range []string{"<img", "<script", "<link", "@import", "url(", "<iframe", "<form", "javascript:", "<svg", "<video", "<object", "<embed", "<base", "<canvas", "<input"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s: contains %q", name, bad)
			}
		}
		// The only web addresses are the message's own links.
		for _, u := range regexp.MustCompile(`https?://[^"'<> ]*`).FindAllString(h, -1) {
			if !strings.HasPrefix(u, "https://monitor.example.com/") {
				t.Errorf("%s: foreign address %q", name, u)
			}
		}
		// No angle bracket outside a tag: whatever a value holds, it was escaped.
		if rest := anyTagRE.ReplaceAllString(h, ""); strings.ContainsAny(rest, "<>") {
			i := strings.IndexAny(rest, "<>")
			t.Errorf("%s: raw angle bracket in text: ...%s...", name, rest[max(0, i-40):min(len(rest), i+40)])
		}
		if r, bad := hasBadRune(h, true); bad {
			t.Errorf("%s: control or bidirectional character %U", name, r)
		}
		if !utf8.ValidString(h) {
			t.Errorf("%s: invalid UTF-8", name)
		}
		if strings.Count(h, "<h2") != 1 || !strings.Contains(h, `<meta name="color-scheme"`) || !strings.Contains(h, "display:none") {
			t.Errorf("%s: h2 / color-scheme / preheader", name)
		}
		if strings.Contains(h, `height:44px`) != (safeLink(c.m.Link) != "") {
			t.Errorf("%s: the button and the link disagree", name)
		}
		if strings.Count(h, "<a ") != strings.Count(h, "</a>") || strings.Contains(h, "<a href=\"\"") {
			t.Errorf("%s: links", name)
		}
		if len(h) > 70*1024 {
			t.Errorf("%s: %d bytes", name, len(h))
		}
		if !strings.HasPrefix(h, "<!doctype html>") || !strings.Contains(h, ProductName) || !strings.Contains(h, `width="760"`) {
			t.Errorf("%s: skeleton", name)
		}
		// Rows: at most 25, never more than the message lists, and the count line says what is left.
		rows := countRows(h)
		if rows > WideMaxListed || rows > len(c.m.wideLines()) {
			t.Errorf("%s: %d rows", name, rows)
		}
		if c.m.Event != EventTest && !(c.m.Total == 1 && len(c.m.Alarms) == 1) {
			listed := rows
			if m := regexp.MustCompile(`\+ (\d+) more`).FindStringSubmatch(h); m != nil {
				n, _ := strconv.Atoi(m[1])
				if listed+n != c.m.Total {
					t.Errorf("%s: %d rows and +%d more, total %d", name, listed, n, c.m.Total)
				}
			} else if listed != c.m.Total {
				t.Errorf("%s: %d rows, total %d, no more-line", name, listed, c.m.Total)
			}
		}
		if strings.Contains(name, "hostile") {
			if strings.Contains(h, "<b>") || !strings.Contains(h, `&lt;b&gt;&amp;"'&lt;/td&gt;&lt;/table&gt;&lt;script&gt;`) {
				t.Errorf("%s: values are not escaped", name)
			}
		}
	}
}

var (
	tagFullRE   = regexp.MustCompile(`<([A-Za-z][A-Za-z0-9]*)\b([^>]*)>`)
	styleAttrRE = regexp.MustCompile(`\sstyle="([^"]*)"`)
	styleElemRE = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	fontSizeRE  = regexp.MustCompile(`font-size:(\d+)px`)
)

// Outlook (the Word engine) lint over every wide HTML (design 6.5 and 10.1).
func TestWideEmailOutlookLint(t *testing.T) {
	forbidden := []string{"display:flex", "display:inline-flex", "display:grid", "position:", "float:", "calc(", "var(", "rgba(", "background-image", "@font-face", "!ie", "filter:", "box-shadow", "transform:"}
	for name, c := range wideProps(t) {
		h := c.m.wideHTML(c.o)
		norm := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), " ", "") }
		for _, sm := range styleElemRE.FindAllStringSubmatch(h, -1) {
			for _, f := range forbidden {
				if strings.Contains(norm(sm[1]), f) {
					t.Errorf("%s: <style> has %q", name, f)
				}
			}
		}
		for _, tag := range tagFullRE.FindAllStringSubmatch(h, -1) {
			el, attrs := strings.ToLower(tag[1]), tag[2]
			var style string
			if sm := styleAttrRE.FindStringSubmatch(attrs); sm != nil {
				style = norm(sm[1])
			}
			for _, f := range forbidden {
				if strings.Contains(style, f) {
					t.Errorf("%s: <%s> style has %q", name, el, f)
				}
			}
			if el == "table" {
				for _, a := range []string{`role="presentation"`, `cellpadding="`, `cellspacing="`, `border="`} {
					if !strings.Contains(attrs, a) {
						t.Errorf("%s: a table lacks %s: <%s%s>", name, a, el, attrs)
					}
				}
			}
			if strings.Contains(style, "background:") && !strings.Contains(attrs, `bgcolor="#`) {
				t.Errorf("%s: <%s> has a background and no bgcolor", name, el)
			}
			if strings.Contains(style, "max-width") && !strings.Contains(attrs, ` width="`) {
				t.Errorf("%s: <%s> has max-width and no width attribute", name, el)
			}
			if strings.Contains(style, "padding") && el != "td" {
				t.Errorf("%s: padding on <%s>", name, el)
			}
			if !strings.Contains(style, "display:none") {
				for _, fs := range fontSizeRE.FindAllStringSubmatch(style, -1) {
					if n, _ := strconv.Atoi(fs[1]); n < 13 {
						t.Errorf("%s: <%s> font-size %dpx", name, el, n)
					}
				}
			}
			if strings.Contains(norm(attrs), "<!--[ifmso") {
				t.Errorf("%s: conditional comment", name)
			}
		}
		if strings.Contains(h, "<!--") {
			t.Errorf("%s: contains a comment", name)
		}
		// The columns of the alarm table add up to the container.
		for _, line := range strings.Split(h, "\n") {
			if !rowRE.MatchString(line) {
				continue
			}
			sum := 0
			for _, m := range regexp.MustCompile(`<td width="(\d+)"`).FindAllStringSubmatch(line, -1) {
				n, _ := strconv.Atoi(m[1])
				sum += n
			}
			if sum != wideInnerW {
				t.Errorf("%s: columns add up to %d, not %d", name, sum, wideInnerW)
				break
			}
		}
	}
}

func luminance(hex string) float64 {
	hex = strings.TrimPrefix(hex, "#")
	ch := func(s string) float64 {
		n, _ := strconv.ParseUint(s, 16, 8)
		c := float64(n) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(hex[0:2]) + 0.7152*ch(hex[2:4]) + 0.0722*ch(hex[4:6])
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Every pair of colours a wide mail puts text on has a contrast ratio of at least 4.5 to 1.
func TestWideEmailContrast(t *testing.T) {
	type pair struct{ what, fg, bg string }
	var ps []pair
	for _, ev := range []Event{EventOpen, EventCleared, EventRepeat, EventFlapping, EventTest} {
		for _, sev := range append([]string{""}, Severities...) {
			b := wideBand(Message{Event: ev, Severity: sev})
			ps = append(ps, pair{fmt.Sprintf("band %s/%s", ev, sev), b.fg, b.bg}, pair{fmt.Sprintf("band pill %s/%s", ev, sev), b.pillFg, b.pillBg})
		}
	}
	for _, sev := range append([]string{""}, Severities...) {
		bg, fg := pillColors(sev)
		ps = append(ps, pair{"row pill " + sev, fg, bg})
		ps = append(ps, pair{"band " + sev, wideBand(Message{Event: EventOpen, Severity: sev}).fg, wideBand(Message{Event: EventOpen, Severity: sev}).bg})
	}
	ps = append(ps,
		pair{"button", "#ffffff", colButton},
		pair{"text on card", colText, "#ffffff"}, pair{"muted on card", colMuted, "#ffffff"},
		pair{"text on strip", colText, colStrip}, pair{"muted on strip", colMuted, colStrip},
		pair{"text on zebra", colText, colZebra}, pair{"muted on zebra", colMuted, colZebra},
		pair{"lasted on strip", "#1b5e20", colStrip},
		pair{"dark text on card", "#e8eaed", "#1e2227"}, pair{"dark muted on card", "#9aa4ae", "#1e2227"},
		pair{"dark text on strip", "#e8eaed", "#272c32"}, pair{"dark muted on strip", "#9aa4ae", "#272c32"},
		pair{"dark text on zebra", "#e8eaed", "#242930"}, pair{"dark muted on zebra", "#9aa4ae", "#242930"},
		pair{"dark muted on header", "#9aa4ae", "#2b3138"},
	)
	for _, p := range ps {
		if r := contrast(p.fg, p.bg); r < 4.5 {
			t.Errorf("%s: %s on %s is %.2f:1", p.what, p.fg, p.bg, r)
		}
	}
}

func TestWideEmailTextProperties(t *testing.T) {
	for name, c := range wideProps(t) {
		s := c.m.emailText(c.o)
		if len(s) > 25*1024 {
			t.Errorf("%s: %d bytes", name, len(s))
		}
		if !utf8.ValidString(s) {
			t.Errorf("%s: invalid UTF-8", name)
		}
		if r, bad := hasBadRune(s, true); bad {
			t.Errorf("%s: control or bidirectional character %U", name, r)
		}
		if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") || strings.HasPrefix(s, "\n") || strings.Contains(s, "\n\n\n") {
			t.Errorf("%s: blank lines at the ends or in runs", name)
		}
		for i, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
			if line != strings.TrimRight(line, " \t") {
				t.Errorf("%s: line %d has trailing white space", name, i+1)
			}
			if utf8.RuneCountInString(line) > 78 && !strings.Contains(line, "http") {
				t.Errorf("%s: line %d is %d columns: %q", name, i+1, utf8.RuneCountInString(line), line)
			}
			if utf8.RuneCountInString(line) > 78 && !strings.HasPrefix(strings.TrimSpace(line), "http") {
				t.Errorf("%s: line %d is long and is not a URL: %q", name, i+1, line)
			}
		}
		// Nothing of the HTML layout: no tag of ours, no entity.
		for _, bad := range []string{"<table", "<td", "<tr", "<div", "<span", "<html", "&nbsp;", "&middot;", "&rarr;", "&zwnj;", "&amp;amp;"} {
			if strings.Contains(s, bad) && !strings.Contains(name, "hostile") {
				t.Errorf("%s: contains %q", name, bad)
			}
		}
		for _, bad := range []string{"&nbsp;", "&middot;", "&rarr;", "&zwnj;", "›", " · "} {
			if strings.Contains(s, bad) {
				t.Errorf("%s: contains %q", name, bad)
			}
		}
		// The sections come in the design's order.
		last := -1
		for _, sec := range []string{"WHAT HAPPENED", "NEXT STEP", "\n--\n"} {
			i := strings.Index(s, sec)
			if i < 0 || i < last {
				t.Errorf("%s: section %q missing or out of order", name, sec)
			}
			last = i
		}
		if strings.Contains(s, "\r") {
			t.Errorf("%s: carriage return", name)
		}
	}
}

// Every fact of the HTML is in the text, and the other way round for the sections both have.
func TestWideEmailFactsInBothParts(t *testing.T) {
	ps := emailPayloads()
	for _, name := range []string{"opened", "resolved", "repeat", "flapping", "backup"} {
		m := goldenMessage(name, ps[name])
		o := wideOpts()
		h, s := m.wideHTML(o), m.emailText(o)
		l := m.Alarms[0]
		wantBoth := []string{wclip(l.Name, 200), m.Link, m.Rule, "12:00 UTC", "Ref " + idToken("d-" + name)[:8], ProductName, l.Services[0], clockTS(l.Since, m.SentAt) + " UTC"}
		if l.ClearedAt != nil {
			wantBoth = append(wantBoth, l.DurationText, clockTS(*l.ClearedAt, m.SentAt)+" UTC")
		} else {
			wantBoth = append(wantBoth, l.AgeText)
		}
		if l.Detail != "" {
			wantBoth = append(wantBoth, wclip(l.Detail, 1000))
		}
		for _, want := range wantBoth {
			if want == "" {
				continue
			}
			if !strings.Contains(h, escHTML(want)) {
				t.Errorf("%s: the HTML lacks %q", name, want)
			}
			if !strings.Contains(strings.Join(strings.Fields(s), " "), want) {
				t.Errorf("%s: the text lacks %q", name, want)
			}
		}
		place := l.Place
		if !strings.Contains(h, escHTML(place)) || !strings.Contains(s, strings.ReplaceAll(place, " › ", " > ")) {
			t.Errorf("%s: where %q", name, place)
		}
	}
	// A group: every listed alarm's name, place, link and age in both.
	m := goldenMessage("grouped-mixed", emailPayloads()["grouped-mixed"])
	h, s := m.wideHTML(wideOpts()), m.emailText(wideOpts())
	flat := strings.Join(strings.Fields(s), " ")
	for _, l := range m.wideLines() {
		for _, want := range []string{l.Name, l.Link, l.AgeText} {
			if want != "" && l.AgeText != want && !strings.Contains(h, escHTML(want)) {
				t.Errorf("group HTML lacks %q", want)
			}
			if want != "" && !strings.Contains(flat, want) {
				t.Errorf("group text lacks %q", want)
			}
		}
		if !strings.Contains(h, escHTML(l.Place)) || !strings.Contains(flat, strings.ReplaceAll(l.Place, " › ", " > ")) {
			t.Errorf("group lacks the place %q", l.Place)
		}
	}
	if !strings.Contains(h, "+ 5 more") || !strings.Contains(s, "... and 5 more") {
		t.Error("the group says 5 more in both")
	}
}

// An SRT or RIST stream ID is never shown: no field that could carry one is on the message the wide layout reads, and no
// variant says "stream ID".
func TestWideEmailNoStreamID(t *testing.T) {
	for _, v := range []any{Message{}, AlarmLine{}, AlarmFacts{}, wideView{}} {
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			if strings.Contains(strings.ToLower(typ.Field(i).Name), "stream") {
				t.Errorf("%s.%s: a stream ID must never reach a notification", typ.Name(), typ.Field(i).Name)
			}
		}
	}
	for name, c := range wideProps(t) {
		for part, s := range map[string]string{"html": c.m.wideHTML(c.o), "text": c.m.emailText(c.o)} {
			low := strings.ToLower(s)
			for _, bad := range []string{"streamid", "stream id", "stream_id", "streamid="} {
				if strings.Contains(low, bad) {
					t.Errorf("%s %s: contains %q", name, part, bad)
				}
			}
		}
	}
}

// A test mail names the sender and counts the recipients; no recipient's address is printed anywhere, Cc and Bcc included.
func TestWideEmailTestMailListsNoRecipients(t *testing.T) {
	o := wideOpts()
	o.Bcc = []string{"secret-bcc@example.com"}
	for _, base := range []string{"https://monitor.example.com", ""} {
		m := BuildMessage("d-t", DeliveryPayload{Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(goldenNow)}, Total: 1}, base, goldenNow)
		h, s := m.wideHTML(o), m.emailText(o)
		for _, part := range []string{h, s} {
			for _, addr := range []string{"noc@example.com", "duty@example.com", "lead@example.com", "secret-bcc"} {
				if strings.Contains(part, addr) {
					t.Errorf("base %q: the mail prints %q", base, addr)
				}
			}
			if !strings.Contains(part, "monitor@example.com") || !strings.Contains(part, "Transport") || !strings.Contains(part, "SMTP") {
				t.Errorf("base %q: the sender table is missing", base)
			}
		}
		if !strings.Contains(strings.Join(strings.Fields(s), " "), "Recipients: 4") {
			t.Errorf("base %q: recipient count:\n%s", base, s)
		}
		if (base == "") != strings.Contains(flat(s), "Link: missing") || (base == "") != strings.Contains(h, "missing: set the public address") {
			t.Errorf("base %q: the missing link is not reported", base)
		}
	}
	o.BccHeader = true
	m := BuildMessage("d-t", DeliveryPayload{Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(goldenNow)}, Total: 1}, "https://m.example", goldenNow)
	if !strings.Contains(m.emailText(o), "Microsoft Graph") {
		t.Error("the Graph transport is named")
	}
}

// The variants say what the design says they say.
func TestWideEmailVariants(t *testing.T) {
	byName := map[string]wideCase{}
	for _, c := range wideCases() {
		byName[c.name] = c
	}
	html := func(n string) string { c := byName[n]; return c.message().wideHTML(c.o) }
	text := func(n string) string { c := byName[n]; return c.message().emailText(c.o) }
	has := func(n, part, s string, want bool) {
		t.Helper()
		got := html(n)
		if part == "text" {
			got = strings.Join(strings.Fields(text(n)), " ")
		}
		if strings.Contains(got, s) != want {
			t.Errorf("%s %s: contains %q = %v, want %v", n, part, s, !want, want)
		}
	}
	// Opened.
	for _, s := range []string{"ALARM OPENED", "MAJOR", `bgcolor="#d13f12"`, "WHAT HAPPENED", "NEXT STEP", "Open alarm", "Open since 11:53 UTC (7 min ago).",
		"Open the alarm to see what is affected and acknowledge it.", ">Where<", ">Services<", ">Since<", ">Age<", "Sent 12:00 UTC", "Times are UTC"} {
		has("opened", "html", s, true)
	}
	// Backup: the detail in full and in italics.
	has("opened-backup", "html", "a failure of the active leg would take it off air", true)
	has("opened-backup", "html", "font-style:italic", true)
	has("opened-backup", "text", "Detail: Service The Gold Plaza: Backup lost", true)
	// Resolved.
	for _, s := range []string{"RESOLVED", `bgcolor="#2e7d32"`, "WAS MAJOR", "Lasted 6 min", "Resolved after 6 min.", "It was open 11:53 to 11:59 UTC.", "11:53 UTC → 11:59 UTC", "No action needed."} {
		has("resolved", "html", s, true)
	}
	has("resolved", "text", "Lasted: 6 min", true)
	// Repeat and flapping.
	has("repeat", "html", "STILL OPEN", true)
	has("repeat", "html", "Still open for 7 min.", true)
	has("repeat", "html", "Acknowledge the alarm to stop these reminders.", true)
	has("flapping", "html", "FLAPPING", true)
	has("flapping", "html", "This alarm keeps opening and clearing.", true)
	// Test: blue, no pill, no alarm table, the transport table.
	has("test", "html", `bgcolor="#1565c0"`, true)
	has("test", "html", "border-radius:11px", false)
	has("test", "html", `width="4" bgcolor`, false)
	has("test", "html", ">Transport<", true)
	has("test", "text", "Recipients: 3", true)
	has("test", "html", "Open notifications", true)
	// No link: no button, no href, and the next step does not say "open".
	has("nolink", "html", "href", false)
	has("nolink", "html", "height:44px", false)
	has("nolink", "html", "Open the alarm", false)
	has("nolink", "html", "Acknowledge the alarm in "+ProductName+".", true)
	has("nolink", "text", "http", false)
	has("nolink", "html", "Rule: Critical to NOC", true)
	// A group of one name: the name is in the header, the table has no Alarm column.
	has("grouped-same", "html", "14 × Output bitrate zero", true)
	has("grouped-same", "html", ">Alarm<", false)
	has("grouped-same", "html", "Open all alarms", true)
	if n := countRows(html("grouped-same")); n != 14 {
		t.Errorf("grouped-same: %d rows, the wide layout lists all 14", n)
	}
	has("grouped-same", "html", "+ ", false)
	// A group of mixed names: the severity counts, and no sub-headers while there are ten or fewer rows.
	has("grouped-mixed", "html", "Critical · 12 alarms", true)
	has("grouped-mixed", "html", "2 Critical · 2 Major · 1 Minor · 2 Warning", true)
	has("grouped-mixed", "html", ">Alarm<", true)
	has("grouped-mixed", "html", "CRITICAL (", false)
	// More than ten rows: sub-headers per severity.
	has("n14", "html", "CRITICAL (3)", true)
	has("n14", "html", "INFO (2)", true)
	// A digest: collected between the first and the last alarm, 25 rows, no more-line.
	has("digest25", "html", "Collected 11:42 to 11:52 UTC.", true)
	has("digest25", "text", "Collected 11:42 to 11:52 UTC.", true)
	if n := countRows(html("digest25")); n != 25 {
		t.Errorf("digest25: %d rows", n)
	}
	// 300 alarms: 25 rows, the rest counted, severity sub-header says how many of the severity are listed.
	has("n300", "html", "+ 275 more", true)
	has("n300", "text", "... and 275 more", true)
	has("n300", "html", "CRITICAL (25 OF 60)", true)
	has("n300", "html", "Show all alarms", true)
	// A resolved group: "Lasted" column and the longest duration.
	has("grouped-resolved", "html", ">Lasted<", true)
	has("grouped-resolved", "html", "The longest was open 6 min.", true)
	// One and two alarms.
	has("n1", "html", ">Where<", true)
	has("n2", "html", ">Severity<", true)
}

// A group that is cut (its payload has more alarms than the wide layout lists) makes no claim about all of them.
func TestWideEmailTruncatedGroupMakesNoClaimAboutAll(t *testing.T) {
	p := digestPayload()
	p.Total = 40
	m := BuildMessage("d", p, "https://monitor.example.com", goldenNow)
	h := m.wideHTML(wideOpts())
	if strings.Contains(h, "Collected") || strings.Contains(h, "Open since 11:42") || !strings.Contains(h, "+ 15 more") {
		t.Errorf("truncated digest:\n%s", h)
	}
}

// A mail is sent with the subject the compact layout has (subjects are not a matter of layout), and in the thread style the
// later mails of one alarm are "Re: " the first. The MIME parts are the wide renderers' output.
func TestWideEmailMIME(t *testing.T) {
	ps := emailPayloads()
	base := emailOpts{From: "Monitor <monitor@example.com>", To: []string{"noc@example.com"}, Now: func() time.Time { return goldenNow }}
	for _, name := range []string{"opened", "resolved", "repeat", "flapping", "grouped", "backup", "test"} {
		m := goldenMessage(name, ps[name])
		compact, wide := base, base
		wide.Layout = "wide"
		cb, err := buildMIME(m, compact)
		if err != nil {
			t.Fatal(err)
		}
		wb, err := buildMIME(m, wide)
		if err != nil {
			t.Fatal(err)
		}
		ch, _, chtml := parts(t, string(cb))
		wh, wtext, whtml := parts(t, string(wb))
		for _, k := range []string{"Subject", "Message-Id", "References", "Importance", "X-Vdcm-Event", "X-Vdcm-Severity"} {
			if ch.Get(k) != wh.Get(k) {
				t.Errorf("%s: header %s differs between the layouts: %q and %q", name, k, ch.Get(k), wh.Get(k))
			}
		}
		crlf := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
		if crlf(wtext) != m.emailText(wide) || crlf(whtml) != m.wideHTML(wide) || chtml == whtml {
			t.Errorf("%s: the parts are not the wide layout's", name)
		}
		if len(wb) > 200*1024 {
			t.Errorf("%s: %d bytes", name, len(wb))
		}
	}
	// Threading through the existing option.
	thread := base
	thread.Layout, thread.SubjectStyle = "wide", "thread"
	open, _ := buildMIME(goldenMessage("opened", ps["opened"]), thread)
	res, _ := buildMIME(goldenMessage("resolved", ps["resolved"]), thread)
	oh, _, _ := parts(t, string(open))
	rh, _, _ := parts(t, string(res))
	dec := func(s string) string {
		return strings.TrimSpace(strings.NewReplacer("=?utf-8?q?", "", "?=", "", "_", " ", "=C2=B7", "·").Replace(s))
	}
	if dec(oh.Get("Subject")) != "MAJOR · SRT input link lost" || dec(rh.Get("Subject")) != "Re: MAJOR · SRT input link lost" {
		t.Errorf("thread subjects: %q and %q", oh.Get("Subject"), rh.Get("Subject"))
	}
}

// The listed rows of a hostile group stay within the budget, and the footer survives the cut.
func TestWideEmailBudgetKeepsTheFooter(t *testing.T) {
	c := wideProps(t)["hostile/open/300"]
	h := c.m.wideHTML(c.o)
	s := c.m.emailText(c.o)
	if len(h) > wideHTMLMax || len(s) > wideTextMax {
		t.Errorf("html %d text %d", len(h), len(s))
	}
	if !strings.Contains(h, "Sent 12:00 UTC") || !strings.Contains(s, "Sent 12:00 UTC") || !strings.Contains(h, "+ ") {
		t.Error("the footer or the more-line is gone")
	}
}
