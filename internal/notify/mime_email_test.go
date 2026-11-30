package notify

import (
	"context"
	"fmt"
	"mime"
	"net/mail"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func optsFor() emailOpts {
	return emailOpts{From: "Monitor <monitor@example.com>", To: []string{"noc@example.com"},
		Now: func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) }}
}

func parseMIME(t *testing.T, b []byte) (mail.Header, string, string) {
	t.Helper()
	return parts(t, string(b))
}

func subjectOf(t *testing.T, h mail.Header) string {
	t.Helper()
	s, err := new(mime.WordDecoder).DecodeHeader(h.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func caseMsg(t *testing.T, name string) Message {
	t.Helper()
	for _, c := range mimeCases() {
		if c.name == name {
			return c.msg
		}
	}
	t.Fatalf("no case %s", name)
	return Message{}
}

func TestBuildMIMEStructureAndBodies(t *testing.T) {
	m := caseMsg(t, "opened")
	b, err := buildMIME(m, optsFor())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "\n") && !strings.Contains(string(b), "\r\n") {
		t.Error("no CRLF line ends")
	}
	h, text, html := parseMIME(t, b)
	norm := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if norm(text) != norm(m.Text()) || norm(html) != norm(m.HTML()) {
		t.Error("the compact layout must carry Text() and HTML() unchanged")
	}
	if h.Get("Content-Type") == "" || h.Get("MIME-Version") != "1.0" || h.Get("Auto-Submitted") != "auto-generated" || h.Get("X-Auto-Response-Suppress") != "All" {
		t.Errorf("headers: %v", h)
	}
	if h.Get("Precedence") != "" || h.Get("List-Id") != "" {
		t.Error("design 6.6: no Precedence and no List-Id")
	}
	// An unknown layout is the compact one (wide has its own renderer since WP4: email_wide_golden_test.go).
	for _, l := range []string{"nonsense"} {
		o := optsFor()
		o.Layout = l
		b2, err := buildMIME(m, o)
		if err != nil || string(b2) != string(b) {
			t.Errorf("layout %q changed the message (err %v)", l, err)
		}
	}
}

func TestBuildMIMERecipientsAndBcc(t *testing.T) {
	o := optsFor()
	o.To = []string{"a@example.com", "Bee <b@example.com>"}
	o.Cc = []string{"c@example.com", "A@EXAMPLE.COM"} // a duplicate of a To address
	o.Bcc = []string{"secret-bcc@example.com", "c@example.com"}
	o.ReplyTo = "Duty Team <duty@example.com>"
	b, err := buildMIME(sampleMsg(), o)
	if err != nil {
		t.Fatal(err)
	}
	h, _, _ := parseMIME(t, b)
	if h.Get("To") != "<a@example.com>, <b@example.com>" || h.Get("Cc") != "<c@example.com>" {
		t.Errorf("To=%q Cc=%q", h.Get("To"), h.Get("Cc"))
	}
	if strings.Contains(strings.ToLower(string(b)), "secret-bcc") || h.Get("Bcc") != "" {
		t.Error("a Bcc recipient is visible in the message of the SMTP path")
	}
	if got := h.Get("Reply-To"); !strings.Contains(got, "duty@example.com") {
		t.Errorf("Reply-To = %q", got)
	}
	env, err := o.envelope()
	if err != nil || fmt.Sprint(env) != "[a@example.com b@example.com c@example.com secret-bcc@example.com]" {
		t.Errorf("envelope = %v %v", env, err)
	}
	// The Graph path writes the Bcc header (design 4.2, point 2).
	o.BccHeader = true
	b, _ = buildMIME(sampleMsg(), o)
	h, _, _ = parseMIME(t, b)
	if h.Get("Bcc") != "<secret-bcc@example.com>" {
		t.Errorf("Bcc header = %q", h.Get("Bcc"))
	}
}

func TestBuildMIMEMessageIDDomain(t *testing.T) {
	m := sampleMsg()
	for _, tc := range []struct{ from, domain, want string }{
		{"Monitor <monitor@example.com>", "mon.lab", "<11111111-2222-4333-8444-555555555555@example.com>"},
		{"monitor@Mixed.Example.COM", "", "<11111111-2222-4333-8444-555555555555@mixed.example.com>"},
		{"monitor@[192.0.2.1]", "mon.lab", "<11111111-2222-4333-8444-555555555555@mon.lab>"},
		{"monitor@[192.0.2.1]", "", "<11111111-2222-4333-8444-555555555555@localhost.localdomain>"},
		{"monitor@[192.0.2.1]", "bad host name", "<11111111-2222-4333-8444-555555555555@localhost.localdomain>"},
	} {
		o := optsFor()
		o.From, o.Domain = tc.from, tc.domain
		b, err := buildMIME(m, o)
		if err != nil {
			t.Fatalf("%s: %v", tc.from, err)
		}
		h, _, _ := parseMIME(t, b)
		if h.Get("Message-ID") != tc.want {
			t.Errorf("from %q domain %q: Message-ID = %q, want %q", tc.from, tc.domain, h.Get("Message-ID"), tc.want)
		}
		if root := h.Get("References"); !strings.HasSuffix(root, tc.want[strings.Index(tc.want, "@"):]) {
			t.Errorf("thread root %q is not on the same domain as %q", root, tc.want)
		}
	}
	// The id of a retry is the same: it depends on the delivery only.
	a, _ := buildMIME(m, optsFor())
	o := optsFor()
	o.Now = func() time.Time { return time.Date(2026, 11, 6, 13, 0, 0, 0, time.UTC) }
	b, _ := buildMIME(m, o)
	ha, _, _ := parseMIME(t, a)
	hb, _, _ := parseMIME(t, b)
	if ha.Get("Message-ID") != hb.Get("Message-ID") {
		t.Error("the Message-ID changed between two attempts of one delivery")
	}
}

func TestBuildMIMESubjectStyles(t *testing.T) {
	subj := func(name, style, prefix string) string {
		o := optsFor()
		o.SubjectStyle, o.SubjectPrefix = style, prefix
		b, err := buildMIME(caseMsg(t, name), o)
		if err != nil {
			t.Fatal(err)
		}
		h, _, _ := parseMIME(t, b)
		return subjectOf(t, h)
	}
	for _, tc := range []struct{ name, style, prefix, want string }{
		{"opened", "", "", "MAJOR · SRT input link lost"},
		{"opened", "status", "[vDCM]", "[vDCM] MAJOR · SRT input link lost"},
		{"resolved", "", "", "RESOLVED · SRT input link lost (6 min)"},
		{"resolved", "status", "", "RESOLVED · SRT input link lost (6 min)"},
		// thread: the opening subject, "Re: " on every later mail of the alarm
		{"opened", "thread", "", "MAJOR · SRT input link lost"},
		{"resolved", "thread", "", "Re: MAJOR · SRT input link lost"},
		{"repeat", "thread", "", "Re: MAJOR · SRT input link lost"},
		{"flapping", "thread", "", "Re: MINOR · SRT input link lost"},
		{"resolved", "thread", "[vDCM]", "[vDCM] Re: MAJOR · SRT input link lost"},
		{"backup", "thread", "", "WARNING · Backup lost · SRT caller :55012"},
		// a group and the test mail never thread
		{"grouped", "thread", "", "CRITICAL · 14 alarms opened"},
		{"test", "thread", "", "TEST · Service Health Monitor"},
	} {
		if got := subj(tc.name, tc.style, tc.prefix); got != tc.want {
			t.Errorf("%s/%q/%q: subject = %q, want %q", tc.name, tc.style, tc.prefix, got, tc.want)
		}
	}
	// The open and the resolved mail of one alarm get the same subject apart from "Re: ".
	open, res := subj("opened", "thread", ""), subj("resolved", "thread", "")
	if "Re: "+open != res {
		t.Errorf("%q vs %q", open, res)
	}
	// The default is byte-identical to the subject the message carries.
	for _, c := range mimeCases() {
		if got := subj(c.name, "", ""); got != cleanLine(c.msg.Subject) {
			t.Errorf("%s: default subject %q != %q", c.name, got, c.msg.Subject)
		}
	}
}

func TestBuildMIMEImportance(t *testing.T) {
	for _, tc := range []struct {
		name, importance string
		high             bool
	}{
		{"critical-open", "", true}, {"critical-open", "auto", true}, {"critical-open", "normal", false},
		{"critical-repeat", "auto", true}, {"critical-flapping", "auto", true},
		{"critical-cleared", "auto", false}, {"opened", "auto", false}, {"flapping", "auto", false},
		{"grouped", "auto", true}, {"test", "auto", false},
	} {
		o := optsFor()
		o.Importance = tc.importance
		b, _ := buildMIME(caseMsg(t, tc.name), o)
		h, _, _ := parseMIME(t, b)
		if got := h.Get("Importance") == "high" && h.Get("X-Priority") == "1"; got != tc.high {
			t.Errorf("%s/%q: high=%v want %v (%v/%v)", tc.name, tc.importance, got, tc.high, h.Get("Importance"), h.Get("X-Priority"))
		}
		if !tc.high && (h.Get("Importance") != "" || h.Get("X-Priority") != "") {
			t.Errorf("%s/%q: a priority header without high importance", tc.name, tc.importance)
		}
	}
}

// Only validated values reach the X-VDCM headers and the thread root: UUIDs and the fixed event and severity names.
func TestBuildMIMEMachineHeadersAreValidated(t *testing.T) {
	m := caseMsg(t, "opened")
	m.DeliveryID = "not-a-uuid\r\nBcc: x@example.com"
	m.Event = Event("evil\r\nBcc: x")
	m.Severity = "extreme"
	m.Alarms[0].ID = "alarm-1\r\nBcc: y@example.com"
	b, err := buildMIME(m, optsFor())
	if err != nil {
		t.Fatal(err)
	}
	h, _, _ := parseMIME(t, b)
	for _, k := range []string{"X-Vdcm-Delivery", "X-Vdcm-Event", "X-Vdcm-Severity", "X-Vdcm-Alarm-Id", "References", "In-Reply-To", "Importance", "Bcc"} {
		if h.Get(k) != "" {
			t.Errorf("%s = %q must not be written for invalid input", k, h.Get(k))
		}
	}
	if id := h.Get("Message-ID"); strings.ContainsAny(id, " \r\n") || !strings.HasSuffix(id, "@example.com>") {
		t.Errorf("Message-ID = %q", id)
	}
}

// Every user-controlled field with CR, LF, NUL and U+2028: the parsed message has exactly the headers it should have.
func TestBuildMIMEHeaderInjection(t *testing.T) {
	const evil = "x\r\nBcc: attacker@example.com\nCc: attacker@example.com X-Evil: 1 Y: 2\x00Z"
	base := func() (Message, emailOpts) {
		m := caseMsg(t, "opened")
		return m, optsFor()
	}
	m, o := base()
	wantHdr := func(o emailOpts) []string {
		b, err := buildMIME(m, o)
		if err != nil {
			t.Fatal(err)
		}
		h, _, _ := parseMIME(t, b)
		var names []string
		for k := range h {
			names = append(names, k)
		}
		sort.Strings(names)
		return names
	}
	want := wantHdr(o)

	// Fields that are neutralised into one line of text: the subject (name, prefix) and the bodies.
	m, o = base()
	m.Alarms[0].Name, m.Alarms[0].Detail, m.Alarms[0].Where, m.Rule, m.Title = evil, evil, evil, evil, evil
	m.Subject = "MAJOR · " + evil
	o.SubjectPrefix = evil
	b, err := buildMIME(m, o)
	if err != nil {
		t.Fatal(err)
	}
	h, _, _ := parseMIME(t, b)
	var got []string
	for k := range h {
		got = append(got, k)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("header set changed:\n got %v\nwant %v", got, want)
	}
	if s := subjectOf(t, h); strings.ContainsAny(s, "\r\n  ") || !strings.HasPrefix(s, "x  Bcc: attacker@example.com") {
		t.Errorf("subject = %q", s)
	}

	// Fields that are refused outright: an address with a line break is not an address.
	for name, mod := range map[string]func(*emailOpts){
		"from":     func(o *emailOpts) { o.From = "Mon\r\nBcc: z@example.com <monitor@example.com>" },
		"to":       func(o *emailOpts) { o.To = []string{"a@example.com\r\nBcc: z@example.com"} },
		"cc":       func(o *emailOpts) { o.Cc = []string{"a@example.com\nBcc: z@example.com"} },
		"bcc":      func(o *emailOpts) { o.Bcc = []string{"a@example.com\x00"} },
		"reply-to": func(o *emailOpts) { o.ReplyTo = "a@example.com\r\nBcc: z@example.com" },
	} {
		m, o = base()
		mod(&o)
		if b, err := buildMIME(m, o); err == nil {
			t.Errorf("%s: accepted, headers: %s", name, string(b)[:200])
		}
	}
	// A line separator in a display name is not refused: it is RFC 2047 encoded, so no raw separator reaches the header.
	m, o = base()
	o.From = "\"Mon\u2028itor\" <monitor@example.com>"
	if b, err := buildMIME(m, o); err != nil || strings.ContainsAny(string(b[:strings.Index(string(b), "\r\n\r\n")]), "\u2028\u2029") {
		t.Errorf("display name with U+2028: %v", err)
	}
	// A display name with a tab or a line separator that mail.Address cannot be parsed from is refused by the header helper.
	var w mimeWriter
	for _, v := range []string{"a\rb", "a\nb", "a\x00b", "a\tb", "a b", "a b", "a\x7fb"} {
		w = mimeWriter{}
		w.hdr("X-Test", v)
		if w.err == nil {
			t.Errorf("header value %q was accepted", v)
		}
	}
	w = mimeWriter{}
	w.hdr("X-Test", "plain ünïcode")
	if w.err != nil || w.b.String() != "X-Test: plain ünïcode\r\n" {
		t.Errorf("a clean value was refused: %v %q", w.err, w.b.String())
	}
}

// Over SMTP a message that cannot be built is permanent and nothing is sent, not even a connection.
func TestEmailSendWithInvalidOptionsIsPermanentAndSendsNothing(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, ChannelConfig{Security: "none", ReplyTo: "bad\r\nBcc: x@example.com"}, "")
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, cmds := srv.state(); cmds != 0 || len(srv.mails()) != 0 {
		t.Error("something was sent")
	}
}

func TestBuildMIMESizeCap(t *testing.T) {
	m := caseMsg(t, "opened")
	m.Alarms[0].Name = strings.Repeat("x", 2<<20)
	if _, err := buildMIME(m, optsFor()); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("err = %v", err)
	}
	if _, err := buildMIME(caseMsg(t, "grouped"), optsFor()); err != nil {
		t.Errorf("a normal group is over the cap: %v", err)
	}
}

// The SMTP path sends to + cc + bcc and the message names only to and cc.
func TestEmailSendEnvelopeAndHeaders(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, ChannelConfig{Security: "none", To: []string{"a@example.com", "b@example.com"}, Cc: []string{"c@example.com"},
		Bcc: []string{"hidden@example.com"}, ReplyTo: "boss@example.com", SubjectStyle: "thread", Importance: "normal"}, "")
	m := caseMsg(t, "critical-open")
	if _, err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := srv.mails()[0]
	if fmt.Sprint(got.rcpts) != "[a@example.com b@example.com c@example.com hidden@example.com]" {
		t.Errorf("RCPT = %v", got.rcpts)
	}
	h, _, _ := parseMIME(t, []byte(got.data))
	if h.Get("Cc") != "<c@example.com>" || h.Get("Reply-To") != "<boss@example.com>" || h.Get("Importance") != "" {
		t.Errorf("headers: %v", h)
	}
	if strings.Contains(got.data, "hidden@example.com") {
		t.Error("the Bcc address is in the message")
	}
}

// No stream ID reaches the headers: the sample alarm of the reflection guard carries none, and the mail of every case is
// scanned for the stream-ID-like strings used in fixtures elsewhere.
func TestMIMECarriesNoStreamID(t *testing.T) {
	const streamID = "srt-stream-id-0123456789abcdef"
	for _, c := range mimeCases() {
		raw := sendOverSMTP(t, c).data
		if strings.Contains(raw, streamID) {
			t.Errorf("%s: stream id in the message", c.name)
		}
		head, _, _ := strings.Cut(raw, "\r\n\r\n")
		for _, l := range strings.Split(head, "\r\n") {
			k, _, _ := strings.Cut(l, ":")
			if strings.HasPrefix(strings.ToLower(k), "x-vdcm-") && !addedMIMEHeaders[strings.ToLower(k)] {
				t.Errorf("%s: unexpected machine header %s", c.name, k)
			}
		}
	}
}
