package notify

import (
	"context"
	"fmt"
	"mime"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// oddText is what a name, a place or a detail can hold that a mail must survive.
const oddText = `<b>&"'` + ` </div><script>alert(1)</script> 日本語 🔴 `

var tagRE = regexp.MustCompile(`<(/?)([A-Za-z][A-Za-z0-9]*)\b[^>]*>`)

// tagsBalance checks that every element the document opens it closes, in order (void elements aside).
func tagsBalance(doc string) error {
	void := map[string]bool{"meta": true, "br": true, "hr": true, "img": true, "link": true, "input": true}
	var stack []string
	for _, m := range tagRE.FindAllStringSubmatch(doc, -1) {
		name := strings.ToLower(m[2])
		switch {
		case void[name]:
		case m[1] == "":
			stack = append(stack, name)
		case len(stack) == 0 || stack[len(stack)-1] != name:
			return fmt.Errorf("</%s> closes %v", name, stack)
		default:
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) != 0 {
		return fmt.Errorf("unclosed %v", stack)
	}
	return nil
}

// emailMessages are messages of every event with 1, 2, 14 and 300 alarms; odd adds hostile text to every field.
func emailMessages(odd bool) map[string]Message {
	out := map[string]Message{}
	for _, ev := range []Event{EventOpen, EventCleared, EventRepeat, EventFlapping, EventTest} {
		for _, n := range []int{1, 2, 14, 300} {
			p := DeliveryPayload{Rule: "Rule", Event: ev, Total: n}
			for i := 0; i < n && i < MaxPayloadAlarms; i++ {
				a := goldenAlarm(i+1, "Alarm", []string{"critical", "major", "minor", "warning", "info"}[i%5])
				if odd {
					a.Name = oddText + strings.Repeat("n", 5000)
					a.VDCMName = oddText
					a.EntityName = oddText + strings.Repeat("e", 5000)
					a.Subject = oddText + strings.Repeat("s", 5000)
					a.Category = "redundancy"
					a.Services = []ServiceRef{{Name: oddText}, {Name: strings.Repeat("v", 5000)}}
					p.Rule = oddText
				}
				if ev == EventCleared {
					end := goldenNow.Add(-time.Minute)
					a.ClearedAt = &end
				}
				p.Alarms = append(p.Alarms, a)
			}
			out[fmt.Sprintf("%s/%d", ev, n)] = BuildMessage("d", p, "https://monitor.example.com", goldenNow)
		}
	}
	return out
}

func TestEmailHTMLProperties(t *testing.T) {
	for _, odd := range []bool{false, true} {
		for name, m := range emailMessages(odd) {
			h := m.HTML()
			where := fmt.Sprintf("%s odd=%v", name, odd)
			if err := tagsBalance(h); err != nil {
				t.Errorf("%s: tags: %v", where, err)
			}
			for _, bad := range []string{"<img", "<script", "<link", "@import", "url(", "<iframe", "<form", "javascript:"} {
				if strings.Contains(strings.ToLower(h), bad) {
					t.Errorf("%s: contains %q", where, bad)
				}
			}
			// The only web addresses are the message's own links; the XHTML namespace is the one attribute that is not a link.
			for _, u := range regexp.MustCompile(`https?://[^"'<> ]*`).FindAllString(strings.ReplaceAll(h, `xmlns="http://www.w3.org/1999/xhtml"`, ""), -1) {
				if !strings.HasPrefix(u, "https://monitor.example.com/") {
					t.Errorf("%s: foreign address %q", where, u)
				}
			}
			if strings.Count(h, "<h2") != 1 || !strings.Contains(h, `<meta name="color-scheme"`) || !strings.Contains(h, `display:none`) {
				t.Errorf("%s: h2 / color-scheme / preheader", where)
			}
			if strings.Contains(h, `height:48px`) != (m.Link != "") {
				t.Errorf("%s: the button and the link disagree", where)
			}
			if len(h) > 60*1024 {
				t.Errorf("%s: %d bytes (Gmail clips at 102 KB)", where, len(h))
			}
			if odd {
				if strings.Contains(h, "<b>") || strings.Contains(h, "</div><script>") || !strings.Contains(h, `&lt;b&gt;&amp;"'`) {
					t.Errorf("%s: values are not escaped", where)
				}
			}
			// The doctype, the text lines and the band come in every message.
			if !strings.HasPrefix(h, "<!doctype html>") || !strings.Contains(h, ProductName) {
				t.Errorf("%s: skeleton", where)
			}
		}
	}
}

// The listed alarms of a group are all there, up to ten, then "+ N more"; one alarm is a block of labelled rows.
func TestEmailHTMLLayout(t *testing.T) {
	ms := emailMessages(false)
	g := ms["open/14"].HTML()
	if got := strings.Count(g, `width="4"`); got != 10 {
		t.Errorf("rows = %d", got)
	}
	if !strings.Contains(g, "+ 4 more") || !strings.Contains(g, "Open all alarms") || !strings.Contains(g, "14 alarms") {
		t.Errorf("group:\n%s", g)
	}
	one := ms["open/1"].HTML()
	for _, want := range []string{">Where<", ">Services<", ">Since<", "Open alarm", "7 min ago", "ALARM OPENED", "Rule: Rule", "sent 12:00 UTC"} {
		if !strings.Contains(one, want) {
			t.Errorf("single lacks %q", want)
		}
	}
	if strings.Contains(one, "+ ") {
		t.Error("a single alarm has no more-line")
	}
	// Dark text on the yellow band, green for resolved, no pill on the test.
	warn := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{goldenAlarm(1, "x", "warning")}, Total: 1}, "", goldenNow).HTML()
	if !strings.Contains(warn, `bgcolor="#f9a825" style="background:#f9a825;color:#1a1d21`) {
		t.Errorf("the yellow band has light text:\n%s", warn)
	}
	if res := ms["cleared/1"].HTML(); !strings.Contains(res, `bgcolor="#2e7d32"`) || !strings.Contains(res, "WAS CRITICAL") || !strings.Contains(res, "lasted 6 min") {
		t.Errorf("resolved:\n%s", res)
	}
	if test := ms["test/1"].HTML(); strings.Contains(test, "border-radius:10px") || !strings.Contains(test, "Your email channel works") || !strings.Contains(test, "Open notifications") {
		t.Errorf("test:\n%s", test)
	}
	// Without a link there is no button and no href at all.
	m := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{goldenAlarm(1, "x", "major")}, Total: 1}, "", goldenNow)
	if h := m.HTML(); strings.Contains(h, "href") || strings.Contains(h, "height:48px") {
		t.Error("a button without a link")
	}
	// A base URL that is not a web address is never put into an href; quotes in one cannot leave the attribute.
	m = BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{goldenAlarm(1, "x", "major")}, Total: 1}, `javascript:alert(1)//`, goldenNow)
	if h := m.HTML(); strings.Contains(h, "href") {
		t.Errorf("a script address became a link:\n%s", h)
	}
	m = BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{goldenAlarm(1, "x", "major")}, Total: 1}, `https://m.example/"onmouseover="x`, goldenNow)
	if h := m.HTML(); strings.Contains(h, `"onmouseover`) || !strings.Contains(h, `&#34;onmouseover`) {
		t.Errorf("the link broke out of its attribute:\n%s", h)
	}
	// A backup alarm shows its full text, italic, in the single layout and the short form in a group.
	bk := emailPayloads()["backup"]
	if h := goldenMessage("backup", bk).HTML(); !strings.Contains(h, "font-style:italic") || !strings.Contains(h, "a failure of the active leg would take it off air") {
		t.Errorf("backup:\n%s", h)
	}
}

// The subject of a delivered mail: the channel's prefix and the message's subject, on one line, whatever the subject holds.
func TestEmailSubjectLine(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, ChannelConfig{Security: "none", SubjectPrefix: "[vDCM]"}, "")
	n := 0
	for _, subject := range []string{
		"MAJOR · x\r\nBcc: a@example.com",
		"MAJOR · x\nBcc: a@example.com",
		"MAJOR · x Bcc: a@example.com\u0085y\x00z\x1b",
		"",
		strings.Repeat("日本語 ", 200),
	} {
		m := sampleMsg()
		m.Subject = subject
		if subject == "" {
			m.Title = "[MAJOR] from the title\r\nBcc: a@example.com"
		}
		if _, err := s.Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
		n++
		mails := srv.mails()
		hdr, _, _ := parts(t, mails[len(mails)-1].data)
		if hdr.Get("Bcc") != "" {
			t.Errorf("%q: a header was injected", subject)
		}
		got, _ := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject"))
		if strings.ContainsAny(got, "\r\n \u0085\x00\x1b") || !strings.HasPrefix(got, "[vDCM] ") {
			t.Errorf("%q: subject = %q", subject, got)
		}
		if subject == "" && !strings.Contains(got, "from the title") {
			t.Errorf("a message without a subject uses its title: %q", got)
		}
	}
	// A subject the builder made is short: the foundation clips it to 100 runes, the prefix comes on top.
	for name, m := range emailMessages(true) {
		if got := subjectLine("[vDCM]", m); utf8.RuneCountInString(got) > 100+len("[vDCM] ") || strings.ContainsAny(got, "\r\n") {
			t.Errorf("%s: subject of %d runes: %q", name, utf8.RuneCountInString(got), got)
		}
	}
	if n != 5 {
		t.Fatal("cases")
	}
}

// The mail stays multipart/alternative with both parts, and the HTML part is far below the size Gmail clips.
func TestEmailMultipartSizes(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, ChannelConfig{Security: "none"}, "")
	m := emailMessages(true)["open/300"]
	if _, err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	mails := srv.mails()
	if strings.Count(mails[0].data, "Content-Transfer-Encoding: quoted-printable") != 2 || strings.Count(mails[0].data, "Content-Type: text/") != 2 {
		t.Error("both parts are quoted-printable text parts")
	}
	_, text, html := parts(t, mails[0].data)
	crlf := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if crlf(text) != m.Text() || crlf(html) != m.HTML() {
		t.Error("the parts are not the message's text and HTML")
	}
	if len(html) > 60*1024 {
		t.Errorf("html part = %d bytes", len(html))
	}
}
