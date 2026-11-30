package notify

import (
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"
	"unicode"
)

// This file composes the RFC 5322 message of an email notification. It knows nothing about transports: the SMTP sender sends
// the bytes with an envelope made from emailOpts.envelope, and the Graph transport (a later work package) posts the very same
// bytes, so there is one renderer and one set of goldens (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 4.1, 6.6, 8.3).

// maxMIMEBytes is a defensive cap: a message bounded by 100 alarms is far below it, anything above is a bug.
const maxMIMEBytes = 1 << 20

// emailOpts is everything buildMIME needs besides the message. It is supplied by the sender, never stored in Message: a
// recipient list must not reach a renderer that could print it (Bcc is never printed anywhere).
type emailOpts struct {
	From          string   // the From header, as configured: "Name <box@example.com>" or "box@example.com"
	To, Cc, Bcc   []string // recipients, as configured (addresses, display names are ignored)
	ReplyTo       string   // one address, or ""
	SubjectPrefix string
	SubjectStyle  string // "" or status: today's subject; thread: stable subject, see threadSubject
	Importance    string // "" or auto: high for a critical alarm that is open; normal: never
	Layout        string // "" or compact, wide (wide is added by renderEmailText / renderEmailHTML)
	TimeZone      *time.Location
	// Domain is used for the Message-ID when the From address has no usable domain (Factory.Hostname); "localhost.localdomain"
	// when that is empty too.
	Domain string
	// BccHeader writes a Bcc header. Only the Graph transport sets it: it reads the recipients from the message. On the SMTP path
	// the Bcc recipients are in the envelope only.
	BccHeader bool
	Now       func() time.Time // nil: time.Now
}

func (o emailOpts) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// recipients returns the parsed, de-duplicated (case-insensitive) address lists. An address that is already in To is not
// repeated in Cc or Bcc, one in Cc not in Bcc.
func (o emailOpts) recipients() (to, cc, bcc []*mail.Address, err error) {
	seen := map[string]bool{}
	parse := func(list []string) ([]*mail.Address, error) {
		var out []*mail.Address
		for _, raw := range list {
			a, ok := cleanAddr(raw)
			if !ok {
				return nil, fmt.Errorf("%q is not an e-mail address", raw)
			}
			if k := strings.ToLower(a.Address); !seen[k] {
				seen[k] = true
				out = append(out, a)
			}
		}
		return out, nil
	}
	if to, err = parse(o.To); err != nil {
		return
	}
	if cc, err = parse(o.Cc); err != nil {
		return
	}
	bcc, err = parse(o.Bcc)
	return
}

// envelope is the RCPT list of the SMTP path: to, cc and bcc, each address once.
func (o emailOpts) envelope() ([]string, error) {
	to, cc, bcc, err := o.recipients()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range [][]*mail.Address{to, cc, bcc} {
		for _, a := range l {
			out = append(out, a.Address)
		}
	}
	return out, nil
}

// cleanLine makes s one line: every control character, line and paragraph separator included, becomes a space, so nothing
// can end a header or start another one.
func cleanLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, oneLine(s))
}

// headerSafe reports whether v can be a header value: no control character, no line or paragraph separator.
func headerSafe(v string) bool {
	for _, r := range v {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return false
		}
	}
	return true
}

// mimeWriter writes the header block. Every header goes through hdr, the one place that refuses a value that could end the
// header or start another one.
type mimeWriter struct {
	b   strings.Builder
	err error
}

func (w *mimeWriter) hdr(k, v string) {
	if w.err != nil {
		return
	}
	if !headerSafe(v) {
		w.err = fmt.Errorf("header %s contains a control character", k)
		return
	}
	w.b.WriteString(k + ": " + v + "\r\n")
}

// addrHeader formats a list of addresses the way the message always has: the bare address in angle brackets.
func addrHeader(l []*mail.Address) string {
	parts := make([]string, len(l))
	for i, a := range l {
		parts[i] = (&mail.Address{Address: a.Address}).String()
	}
	return strings.Join(parts, ", ")
}

// idToken makes s usable inside a Message-ID or a boundary: other characters become '-'.
func idToken(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("._+=~-", r):
			return r
		}
		return '-'
	}, s)
}

// msgDomain is the domain of the Message-ID and of the thread root: the From domain (a mail that claims one host and carries
// an id of another looks forged), else the configured host name, else "localhost.localdomain".
func (o emailOpts) msgDomain(from *mail.Address) string {
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		if d := strings.ToLower(from.Address[i+1:]); hostRE.MatchString(d) {
			return d
		}
	}
	if o.Domain != "" && hostRE.MatchString(o.Domain) {
		return strings.ToLower(o.Domain)
	}
	return "localhost.localdomain"
}

var validEmailEvent = map[Event]bool{EventOpen: true, EventCleared: true, EventFlapping: true, EventRepeat: true, EventTest: true}

// singleAlarm reports whether m is about exactly one real alarm (not a group, not the test sample).
func singleAlarm(m Message) bool {
	return m.Total == 1 && len(m.Alarms) == 1 && m.Event != EventTest
}

// threadSubject is the subject of subjectStyle "thread": the subject of the opening mail ("MAJOR · name", severity first, the
// state is in the band) for every mail of one alarm, with "Re: " in front of the later ones. A group, the test mail and a
// message without an alarm keep their ordinary subject: they never thread.
func threadSubject(m Message) (string, bool) {
	if !singleAlarm(m) {
		return "", false
	}
	open := m
	open.Event = EventOpen
	s := subjectFor(open)
	if m.Event != EventOpen {
		s = "Re: " + s
	}
	return s, true
}

// importanceHigh: a critical alarm that is open, repeated or flapping, unless the channel switched it off. The severity is the
// highest of the group.
func importanceHigh(m Message, o emailOpts) bool {
	if o.Importance == "normal" || !strings.EqualFold(m.Severity, "critical") {
		return false
	}
	return m.Event == EventOpen || m.Event == EventRepeat || m.Event == EventFlapping
}

// renderEmailText and renderEmailHTML pick the body of the layout. The wide layout (email_wide.go, email_text.go) is added
// here as one more case; an unknown layout is compact.
func renderEmailText(m Message, o emailOpts) string {
	switch o.Layout {
	case "wide":
		return m.emailText(o)
	default:
		return m.Text()
	}
}

func renderEmailHTML(m Message, o emailOpts) string {
	switch o.Layout {
	case "wide":
		return m.wideHTML(o)
	default:
		return m.HTML()
	}
}

// buildMIME composes the complete message: a multipart/alternative of a plain-text and an HTML part, both quoted-printable.
// The same bytes go over SMTP and to Microsoft Graph. It writes no Bcc header unless o.BccHeader. The errors (an address that
// is not one, a control character in a header, an oversized message) cannot be cured by a retry.
func buildMIME(m Message, o emailOpts) ([]byte, error) {
	from, ok := cleanAddr(o.From)
	if !ok {
		return nil, errors.New("the From address is not valid")
	}
	to, cc, bcc, err := o.recipients()
	if err != nil {
		return nil, err
	}
	if len(to) == 0 {
		return nil, errors.New("no recipient")
	}
	domain := o.msgDomain(from)
	boundary := "vdcm-" + strings.NewReplacer("-", "").Replace(m.DeliveryID)
	if m.DeliveryID == "" {
		boundary = "vdcm-boundary"
	}
	boundary = idToken(boundary)

	subject := subjectLine(o.SubjectPrefix, m)
	if o.SubjectStyle == "thread" {
		if ts, ok := threadSubject(m); ok {
			m2 := m
			m2.Subject = ts
			subject = subjectLine(o.SubjectPrefix, m2)
		}
	}

	w := &mimeWriter{}
	w.hdr("From", from.String())
	w.hdr("To", addrHeader(to))
	if len(cc) > 0 {
		w.hdr("Cc", addrHeader(cc))
	}
	if o.BccHeader && len(bcc) > 0 {
		w.hdr("Bcc", addrHeader(bcc))
	}
	if o.ReplyTo != "" {
		ra, ok := cleanAddr(o.ReplyTo)
		if !ok {
			return nil, errors.New("the Reply-To address is not valid")
		}
		w.hdr("Reply-To", ra.String())
	}
	w.hdr("Subject", mime.QEncoding.Encode("utf-8", subject))
	w.hdr("Date", o.now().UTC().Format(time.RFC1123Z))
	id := idToken(m.DeliveryID)
	if id == "" {
		id = "unknown"
	}
	w.hdr("Message-ID", "<"+id+"@"+domain+">")
	// The thread root of one alarm: open, repeat, flapping and resolved mails reference the same id, although no mail has it as
	// its Message-ID. Only for a message about exactly one real alarm, whose id is a UUID.
	alarmID := ""
	if singleAlarm(m) && IsID(m.Alarms[0].ID) {
		alarmID = strings.ToLower(m.Alarms[0].ID)
		root := "<alarm." + alarmID + "@" + domain + ">"
		w.hdr("References", root)
		w.hdr("In-Reply-To", root)
	}
	w.hdr("MIME-Version", "1.0")
	w.hdr("Auto-Submitted", "auto-generated")
	w.hdr("X-Auto-Response-Suppress", "All")
	if importanceHigh(m, o) {
		w.hdr("Importance", "high")
		w.hdr("X-Priority", "1")
	}
	// Machine-readable facts for mail rules. Enumerations and UUIDs only, validated here: nothing free-form, no stream data.
	if IsID(m.DeliveryID) {
		w.hdr("X-VDCM-Delivery", strings.ToLower(m.DeliveryID))
	}
	if validEmailEvent[m.Event] {
		w.hdr("X-VDCM-Event", string(m.Event))
	}
	if sev := strings.ToLower(m.Severity); SeverityRank(sev) >= 0 && sev != "" {
		w.hdr("X-VDCM-Severity", sev)
	}
	if alarmID != "" {
		w.hdr("X-VDCM-Alarm-Id", alarmID)
	}
	w.hdr("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	if w.err != nil {
		return nil, w.err
	}

	b := &w.b
	b.WriteString("\r\n")
	part := func(ctype, body string) {
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + ctype + "; charset=utf-8\r\n")
		b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		q := quotedprintable.NewWriter(b)
		_, _ = q.Write([]byte(body))
		_ = q.Close()
		b.WriteString("\r\n")
	}
	part("text/plain", renderEmailText(m, o))
	part("text/html", renderEmailHTML(m, o))
	b.WriteString("--" + boundary + "--\r\n")
	if b.Len() > maxMIMEBytes {
		return nil, fmt.Errorf("the message is %d bytes, more than the limit of %d", b.Len(), maxMIMEBytes)
	}
	return []byte(b.String()), nil
}
