package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file is the SMTP transport of the email channel (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 4.1, 8.1, 8.4). It speaks the
// protocol itself on top of net/textproto instead of net/smtp, because the test button must show the server's real answers
// (net/smtp throws the text of a success reply away), recipients are accepted one by one, and sign-in must choose between PLAIN
// and LOGIN from what the server advertises.

// smtpMaxReplyBytes bounds what a server may send in all its replies of one session: a hostile or broken server cannot make the
// notifier read without end.
const smtpMaxReplyBytes = 1 << 20

// smtpJob is one message to send: what Send prepared before it connects.
type smtpJob struct {
	data    []byte
	from    string   // envelope sender (MAIL FROM)
	rcpts   []string // envelope recipients
	helo    string   // name for EHLO
	secrets []string // values that must never appear in an error, step or reply
}

// capConn limits how much can be read from a connection (see smtpMaxReplyBytes).
type capConn struct {
	net.Conn
	left int64
}

func (c *capConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errors.New("the server sent too much data")
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.Conn.Read(p)
	c.left -= int64(n)
	return n, err
}

// smtpRun is the state of one SMTP session.
type smtpRun struct {
	s      *emailSender
	job    smtpJob
	ctx    context.Context
	info   SendInfo
	conn   net.Conn
	tp     *textproto.Conn
	ext    map[string]string // extensions of the last EHLO, upper-case keys
	secure bool              // TLS is on (implicit or STARTTLS): credentials may be sent
	tlsCfg *tls.Config
	// failNote prefixes the note of the step that fails (the sign-in mechanism that was tried).
	failNote string
}

func (r *smtpRun) scrub(text string) string { return scrubText(text, r.job.secrets...) }

// step records one finished step. note is scrubbed here, so no caller can forget it.
func (r *smtpRun) step(name string, started time.Time, ok bool, note string) {
	r.info.Steps = append(r.info.Steps, SendStep{Name: name, OK: ok, Ms: time.Since(started).Milliseconds(), Note: r.scrub(shorten(oneLine(note), 300))})
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// fail ends the session with err for the named step. A context that ended wins over the connection error it caused (the
// connection is closed when the context ends), and is retryable.
func (r *smtpRun) fail(name string, started time.Time, err error) (SendInfo, error) {
	if r.ctx.Err() != nil && !IsPermanent(err) {
		err = fmt.Errorf("smtp %s: %w", name, r.ctx.Err())
	}
	r.step(name, started, false, r.failNote+err.Error())
	return r.done(err)
}

func (r *smtpRun) done(err error) (SendInfo, error) {
	if r.conn != nil {
		r.conn.Close()
	}
	if err != nil {
		return r.info, scrubErr(err, r.job.secrets...)
	}
	return r.info, nil
}

// reply reads one (possibly multi-line) reply. The text of a multi-line reply is joined with newlines.
func (r *smtpRun) reply() (int, string, error) { return r.tp.ReadResponse(0) }

// cmd sends one command and reads its reply.
func (r *smtpRun) cmd(format string, args ...any) (int, string, error) {
	if err := r.tp.PrintfLine(format, args...); err != nil {
		return 0, "", err
	}
	return r.reply()
}

// replyError turns an unexpected reply into an error: 5xx is permanent (a refused recipient or password does not get better),
// 4xx and anything else is retried.
func replyError(step string, code int, msg string) error {
	var err error = &smtpReplyError{Step: step, Code: code, Msg: msg}
	if code >= 500 {
		return Permanent(err)
	}
	return err
}

// smtpReplyError is a reply the client did not expect, shown the way the server sent it ("550 5.1.1 no such user"; net/textproto's
// own error quotes the text).
type smtpReplyError struct {
	Step string
	Code int
	Msg  string
}

func (e *smtpReplyError) Error() string {
	return fmt.Sprintf("smtp %s: %d %s", e.Step, e.Code, strings.ReplaceAll(e.Msg, "\n", " "))
}

// expect sends a command and requires the reply code class (2 for 2xx, 3 for 3xx). It returns the reply text.
func (r *smtpRun) expect(step string, class int, format string, args ...any) (int, string, error) {
	code, msg, err := r.cmd(format, args...)
	if err != nil {
		return code, msg, err
	}
	if code/100 != class {
		return code, msg, replyError(step, code, msg)
	}
	return code, msg, nil
}

// hello sends EHLO and records the extensions; a server that does not know EHLO gets HELO and has none.
func (r *smtpRun) hello() error {
	code, msg, err := r.cmd("EHLO %s", r.job.helo)
	if err != nil {
		return err
	}
	if code/100 != 2 {
		if code >= 500 { // a very old server: HELO
			code, msg, err = r.cmd("HELO %s", r.job.helo)
			if err != nil {
				return err
			}
			if code/100 != 2 {
				return replyError("helo", code, msg)
			}
			r.ext = map[string]string{}
			return nil
		}
		return replyError("ehlo", code, msg)
	}
	r.ext = map[string]string{}
	for i, line := range strings.Split(msg, "\n") {
		if i == 0 { // the first line is the server's greeting, not an extension
			continue
		}
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		k = strings.ToUpper(k)
		if k == "" {
			continue
		}
		if strings.HasPrefix(k, "AUTH=") { // the pre-RFC 2554 spelling some servers still send next to AUTH
			v, k = strings.TrimPrefix(k, "AUTH=")+" "+v, "AUTH"
			if old := r.ext["AUTH"]; old != "" {
				v += " " + old
			}
		}
		r.ext[k] = strings.TrimSpace(v)
	}
	return nil
}

// authOffered lists the mechanisms the server advertised, upper-case.
func (r *smtpRun) authOffered() []string { return strings.Fields(strings.ToUpper(r.ext["AUTH"])) }

// authMechanism picks the mechanism: the configured one, or for auto (the default) PLAIN, else LOGIN, from the server's list.
func (r *smtpRun) authMechanism() (string, error) {
	switch r.s.cfg.AuthMechanism {
	case "plain":
		return "PLAIN", nil
	case "login":
		return "LOGIN", nil
	}
	offered := r.authOffered()
	for _, want := range []string{"PLAIN", "LOGIN"} {
		for _, o := range offered {
			if o == want {
				return want, nil
			}
		}
	}
	if len(offered) == 0 {
		return "", Permanent(errors.New("the server does not offer sign-in (no AUTH in its answer to EHLO), but a user name is set"))
	}
	return "", Permanent(fmt.Errorf("the server offers no sign-in mechanism this monitor supports (PLAIN or LOGIN); it offers: %s", strings.Join(offered, ", ")))
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// auth signs in. Credentials only ever go over TLS: with security "none" this refuses, whatever the server advertises.
func (r *smtpRun) auth() (string, error) {
	mech, err := r.authMechanism()
	if err != nil {
		return "", err
	}
	user, pass := r.s.cfg.Username, authPassword(r.s.cfg.Host, r.s.pass)
	switch mech {
	case "PLAIN":
		code, msg, err := r.cmd("AUTH PLAIN %s", b64("\x00"+user+"\x00"+pass))
		if err != nil {
			return mech, err
		}
		if code == 334 { // the server wanted the response in a second line
			code, msg, err = r.cmd("%s", b64("\x00"+user+"\x00"+pass))
			if err != nil {
				return mech, err
			}
		}
		if code != 235 {
			return mech, replyError("auth", code, msg)
		}
	case "LOGIN":
		code, msg, err := r.cmd("AUTH LOGIN")
		if err != nil {
			return mech, err
		}
		for _, answer := range []string{user, pass} {
			if code != 334 {
				return mech, replyError("auth", code, msg)
			}
			if code, msg, err = r.cmd("%s", b64(answer)); err != nil {
				return mech, err
			}
		}
		if code != 235 {
			return mech, replyError("auth", code, msg)
		}
	}
	return mech, nil
}

// tlsConfig builds the client TLS settings: the system roots plus the channel's own CA certificates (never instead of them).
func (s *emailSender) tlsConfig() (*tls.Config, error) {
	cfg := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: s.cfg.TLSSkipVerify} //nolint:gosec // an explicit per-channel option for lab relays with self-signed certificates
	if s.cfg.TLSCAPem != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(s.cfg.TLSCAPem)) {
			return nil, Permanent(errors.New("the trusted CA certificate (tlsCaPem) contains no certificate"))
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

// smtpSend runs the whole session. Every return carries the steps done so far, so the test result can show where it stopped.
func (s *emailSender) smtpSend(ctx context.Context, job smtpJob) (SendInfo, error) {
	r := &smtpRun{s: s, job: job, ctx: ctx}
	if s.pass != "" { // the server may echo what it was sent, in the clear or as the base64 of the AUTH line
		r.job.secrets = append(append([]string(nil), job.secrets...), s.pass, b64(s.pass), b64("\x00"+s.cfg.Username+"\x00"+s.pass))
	}
	tlsCfg, err := s.tlsConfig()
	if err != nil {
		return r.done(err)
	}
	r.tlsCfg = tlsCfg
	if s.cfg.Username != "" && s.cfg.Security != "starttls" && s.cfg.Security != "tls" {
		return r.done(Permanent(errors.New("refusing to send the password without encryption: set the encryption to starttls or tls")))
	}

	// connect: TCP through the Guard, implicit TLS, greeting, EHLO
	started := time.Now()
	conn, err := s.guard.DialContext(ctx, "tcp", net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)))
	if err != nil {
		return r.fail("connect", started, err)
	}
	r.conn = conn
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // a cancelled or expired context ends a blocked read at once
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		// A backstop only: the context ends the session by closing the connection, so the error that comes back is the
		// context's, not a bare "i/o timeout".
		_ = conn.SetDeadline(deadline.Add(2 * time.Second))
	}
	var nc net.Conn = conn
	if s.cfg.Security == "tls" {
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return r.fail("connect", started, err)
		}
		nc, r.secure = tc, true
	}
	r.tp = textproto.NewConn(&capConn{Conn: nc, left: smtpMaxReplyBytes})
	code, greeting, err := r.reply()
	if err != nil {
		return r.fail("connect", started, err)
	}
	if code != 220 {
		return r.fail("connect", started, replyError("connect", code, greeting))
	}
	if err := r.hello(); err != nil {
		return r.fail("connect", started, err)
	}
	note := fmt.Sprintf("%d %s", code, greeting)
	if r.secure {
		note += " (TLS)"
	}
	r.step("connect", started, true, note)

	// starttls: never silently skipped
	if s.cfg.Security == "starttls" {
		started = time.Now()
		if _, ok := r.ext["STARTTLS"]; !ok {
			return r.fail("starttls", started, Permanent(errors.New("the server does not offer STARTTLS")))
		}
		if _, _, err := r.expect("starttls", 2, "STARTTLS"); err != nil {
			return r.fail("starttls", started, err)
		}
		tc := tls.Client(nc, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return r.fail("starttls", started, err)
		}
		nc, r.secure = tc, true
		r.tp = textproto.NewConn(&capConn{Conn: nc, left: smtpMaxReplyBytes})
		if err := r.hello(); err != nil {
			return r.fail("starttls", started, err)
		}
		r.step("starttls", started, true, "TLS established")
	}

	// the size limit is known after the last EHLO
	if v, ok := r.ext["SIZE"]; ok {
		if limit, err := strconv.ParseInt(firstField(v), 10, 64); err == nil && limit > 0 && int64(len(job.data)) > limit {
			return r.fail("size", time.Now(), Permanent(fmt.Errorf("the message is %d bytes, the server accepts at most %d", len(job.data), limit)))
		}
	}

	if s.cfg.Username != "" {
		started = time.Now()
		if !r.secure {
			return r.fail("auth", started, Permanent(errors.New("refusing to send the password without encryption")))
		}
		mech, err := r.auth()
		if err != nil {
			if mech != "" {
				r.failNote = mech + ": "
			}
			return r.fail("auth", started, err)
		}
		r.step("auth", started, true, mech)
	}

	// MAIL FROM and one RCPT per recipient
	started = time.Now()
	if _, msg, err := r.expect("mail", 2, "MAIL FROM:<%s>", job.from); err != nil {
		return r.fail("mail", started, err)
	} else {
		r.step("mail", started, true, "<"+job.from+"> "+msg)
	}
	accepted := 0
	var rejected []error
	for _, to := range job.rcpts {
		started = time.Now()
		code, msg, err := r.cmd("RCPT TO:<%s>", to)
		if err != nil {
			return r.fail("rcpt", started, err)
		}
		switch {
		case code/100 == 2:
			accepted++
			r.step("rcpt", started, true, fmt.Sprintf("<%s> %d %s", to, code, msg))
		case code/100 == 4:
			// Not now: the whole attempt is retried. Nothing has been sent yet (no DATA), so no recipient gets a duplicate.
			r.step("rcpt", started, false, fmt.Sprintf("<%s> %d %s", to, code, msg))
			return r.done(replyError("rcpt <"+to+">", code, msg))
		default:
			r.step("rcpt", started, false, fmt.Sprintf("<%s> %d %s", to, code, msg))
			rejected = append(rejected, replyError("rcpt <"+to+">", code, msg))
			r.info.Warnings = append(r.info.Warnings, r.scrub(shorten(oneLine(fmt.Sprintf("recipient %s was rejected: %d %s", to, code, msg)), 300))+hintSuffix(replyHint(code, msg, true)))
		}
	}
	if accepted == 0 {
		// Every recipient was refused. No Warnings: the error says it.
		r.info.Warnings = nil
		err := rejected[0]
		if len(rejected) > 1 {
			err = Permanent(fmt.Errorf("all %d recipients were rejected, the first: %w", len(rejected), err))
		}
		return r.done(err)
	}

	// DATA
	started = time.Now()
	if _, _, err := r.expect("data", 3, "DATA"); err != nil {
		return r.fail("data", started, err)
	}
	w := r.tp.DotWriter()
	if _, err := w.Write(job.data); err != nil {
		return r.fail("data", started, err)
	}
	if err := w.Close(); err != nil {
		return r.fail("data", started, err)
	}
	code, msg, err := r.reply()
	if err != nil {
		return r.fail("data", started, err)
	}
	if code/100 != 2 {
		return r.fail("data", started, replyError("data", code, msg))
	}
	r.info.Reply = r.scrub(shorten(oneLine(fmt.Sprintf("%d %s", code, msg)), 500))
	r.step("data", started, true, fmt.Sprintf("%d %s", code, msg))
	_, _, _ = r.cmd("QUIT") // the message is delivered; a failing goodbye changes nothing
	return r.done(nil)
}

// scrubText removes every secret from text. Longer values go first, so a secret that contains another is removed whole.
func scrubText(text string, secrets ...string) string {
	list := make([]string, 0, len(secrets))
	for _, v := range secrets {
		if v != "" {
			list = append(list, v)
		}
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, v := range list {
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}

// scrubErr makes err safe to leave the sender: every secret passed in is removed from the text, an SMTP reply is shown exactly
// as the server sent it with a plain-language hint appended (never instead of it), and a permanent error stays permanent.
func scrubErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	text := scrubText(err.Error(), secrets...)
	if h := hintFor(err); h != "" && !strings.Contains(text, h) {
		text += hintSuffix(h)
	}
	out := errors.New(text)
	if IsPermanent(err) {
		return Permanent(out)
	}
	return out
}

// authPassword is the password sent at sign-in. Google shows an app password in four groups of four letters; it never contains a
// space, and a copied one often does, so the spaces are dropped for Gmail. Every other server gets the password exactly as stored.
func authPassword(host, pass string) string {
	if isGmail(host) {
		return strings.ReplaceAll(pass, " ", "")
	}
	return pass
}

// isGmail reports whether the server is Google's mail submission host.
func isGmail(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h == "smtp.gmail.com" || h == "smtp.googlemail.com"
}

func hintSuffix(h string) string {
	if h == "" {
		return ""
	}
	return " (hint: " + h + ")"
}

var enhancedRE = regexp.MustCompile(`\b[245]\.\d{1,3}\.\d{1,3}\b`)

// hintFor explains the common failures of design 8.4. The mapping is medium confidence (outside knowledge), hence only a hint.
func hintFor(err error) string {
	var re *smtpReplyError
	if errors.As(err, &re) {
		return replyHint(re.Code, re.Msg, false)
	}
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	text := err.Error()
	switch {
	case errors.As(err, &unknown), strings.Contains(text, "x509: certificate signed by unknown authority"), strings.Contains(text, "certificate is not trusted"):
		return "The server's certificate is not trusted. Paste your CA certificate in Trusted CA certificate, or fix the server name."
	case errors.As(err, &host), strings.Contains(text, "x509: certificate is valid for"), strings.Contains(text, "x509: certificate is not valid for"):
		return "The certificate does not match the server name you entered."
	}
	return ""
}

// replyHint is the hint for an SMTP reply. recipient is true for a RCPT rejection that did not fail the send.
func replyHint(code int, msg string, recipient bool) string {
	enh := enhancedRE.FindString(msg)
	low := strings.ToLower(msg)
	switch {
	case enh == "5.7.139":
		return "SMTP sign-in with a password is switched off for this tenant or mailbox. Use the Microsoft 365 (Graph) transport."
	case enh == "5.7.57":
		return "The server requires sign-in before it accepts mail (anonymous sending is not allowed). Set a user name and password, or ask the mail administrator for a relay connector that accepts this host."
	case enh == "5.7.60":
		return "The signed-in account may not send as this From address."
	case enh == "5.7.133", enh == "5.7.134":
		return "The recipient group accepts mail only from authenticated senders."
	case code == 530 && strings.Contains(low, "starttls"):
		return "The server requires encryption before sign-in: set the encryption to starttls or tls."
	case code == 535 && (strings.Contains(low, "gsmtp") || strings.Contains(low, "support.google.com")):
		return "Gmail refused the sign-in. Gmail needs an app password, not the account password: turn on 2-Step Verification in the Google account, " +
			"create an app password (Security, App passwords) and paste its 16 letters. The user name is the full Gmail address. A Google Workspace admin may have switched app passwords off."
	case code == 535, enh == "5.7.3", enh == "5.7.8":
		return "The server rejected the user name or password, or sign-in with a password is disabled for this account or tenant."
	case enh == "5.7.1":
		return "The server refuses mail from this sender or host (often \"Unable to relay\"). Sign in, or ask the mail administrator to allow this host on a relay connector."
	case enh == "5.1.10", enh == "5.1.1", enh == "5.1.2", enh == "5.1.3":
		if recipient {
			return "The server rejected a recipient. The others were delivered."
		}
		return "The server rejected the recipient address. Check it."
	case enh == "5.2.0":
		return "The server accepted the connection but refused the message itself. Ask the mail administrator to look it up in the server's message tracking log."
	case code == 552, enh == "5.3.4", enh == "5.2.3":
		return "The message is larger than the server accepts."
	case code == 421, code == 450, code == 451, code == 452:
		return "The server asked to try again later (throttling or greylisting). The delivery is retried."
	}
	return ""
}
