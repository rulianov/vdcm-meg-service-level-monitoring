package notify

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// smtpServer is a small SMTP server for tests: EHLO, STARTTLS, AUTH PLAIN,
// MAIL, RCPT, DATA, QUIT. Nothing leaves the machine.
type smtpServer struct {
	ln         net.Listener
	tlsCfg     *tls.Config
	implicit   bool // TLS from the first byte
	offerTLS   bool // advertise STARTTLS
	user, pass string
	rejectRcpt string // address answered with 550

	mu      sync.Mutex
	mail    []smtpMail
	authed  bool
	sawTLS  bool
	cmdLog  []string
	plain   bool // an AUTH happened without TLS
	started chan struct{}
}

type smtpMail struct {
	from  string
	rcpts []string
	data  string
}

func selfSigned(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func startSMTP(t *testing.T, s *smtpServer) *smtpServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *smtpServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *smtpServer) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if s.implicit {
		tc := tls.Server(c, s.tlsCfg)
		if tc.Handshake() != nil {
			return
		}
		c = tc
		s.mu.Lock()
		s.sawTLS = true
		s.mu.Unlock()
	}
	r, w := bufio.NewReader(c), c
	say := func(f string, a ...any) { fmt.Fprintf(w, f+"\r\n", a...) }
	say("220 test ESMTP")
	var cur smtpMail
	isTLS := s.implicit
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.cmdLog = append(s.cmdLog, strings.SplitN(line, " ", 2)[0])
		s.mu.Unlock()
		cmd := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250-test")
			if s.offerTLS && !isTLS {
				say("250-STARTTLS")
			}
			if s.user != "" {
				say("250-AUTH PLAIN")
			}
			say("250 8BITMIME")
		case cmd == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, s.tlsCfg)
			if tc.Handshake() != nil {
				return
			}
			c, r, w, isTLS = tc, bufio.NewReader(tc), tc, true
			s.mu.Lock()
			s.sawTLS = true
			s.mu.Unlock()
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			parts := strings.Split(string(raw), "\x00")
			s.mu.Lock()
			if !isTLS {
				s.plain = true
			}
			ok := len(parts) == 3 && parts[1] == s.user && parts[2] == s.pass
			s.authed = s.authed || ok
			s.mu.Unlock()
			if ok {
				say("235 ok")
			} else {
				say("535 5.7.8 bad credentials")
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			cur = smtpMail{from: strings.Trim(line[len("MAIL FROM:"):], "<> ")}
			if i := strings.Index(cur.from, ">"); i >= 0 {
				cur.from = cur.from[:i]
			}
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			addr := strings.Trim(line[len("RCPT TO:"):], "<> ")
			if s.rejectRcpt != "" && strings.EqualFold(addr, s.rejectRcpt) {
				say("550 5.1.1 no such user")
				continue
			}
			cur.rcpts = append(cur.rcpts, addr)
			say("250 ok")
		case cmd == "DATA":
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				l = strings.TrimPrefix(l, ".") // dot-unstuffing
				b.WriteString(l)
			}
			cur.data = b.String()
			s.mu.Lock()
			s.mail = append(s.mail, cur)
			s.mu.Unlock()
			say("250 queued")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 unsupported")
		}
	}
}

func (s *smtpServer) state() (authed, sawTLS, plain bool, cmds int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authed, s.sawTLS, s.plain, len(s.cmdLog)
}

func (s *smtpServer) mails() []smtpMail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]smtpMail(nil), s.mail...)
}

func emailSenderFor(s *smtpServer, cfg ChannelConfig, pass string) Sender {
	cfg.Host, cfg.Port = "127.0.0.1", s.port()
	if cfg.From == "" {
		cfg.From = "Monitor <monitor@example.com>"
	}
	if len(cfg.To) == 0 {
		cfg.To = []string{"noc@example.com", "Duty Engineer <duty@example.com>"}
	}
	return &emailSender{cfg: cfg, pass: pass, guard: devGuard, timeout: 5 * time.Second, now: func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) }}
}

// parts returns the text and HTML bodies of a multipart/alternative mail.
func parts(t *testing.T, data string) (hdr mail.Header, text, html string) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatalf("not a mail: %v\n%s", err, data)
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/alternative" {
		t.Fatalf("content type %q: %v", msg.Header.Get("Content-Type"), err)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p) // multipart decodes a quoted-printable part by itself
		switch ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); ct {
		case "text/plain":
			text = string(b)
		case "text/html":
			html = string(b)
		}
	}
	return msg.Header, text, html
}

func TestEmailPlainDelivery(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, ChannelConfig{Security: "none", SubjectPrefix: "[vDCM]"}, "")
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	mails := srv.mails()
	if len(mails) != 1 {
		t.Fatalf("mails = %d", len(mails))
	}
	m := mails[0]
	if m.from != "monitor@example.com" || len(m.rcpts) != 2 || m.rcpts[0] != "noc@example.com" || m.rcpts[1] != "duty@example.com" {
		t.Errorf("envelope: %+v", m)
	}
	hdr, text, html := parts(t, m.data)
	subj, _ := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject"))
	if subj != "[vDCM] MAJOR · Sample alarm: SRT input link lost" {
		t.Errorf("subject = %q", subj)
	}
	if hdr.Get("From") != `"Monitor" <monitor@example.com>` && hdr.Get("From") != "Monitor <monitor@example.com>" {
		t.Errorf("From = %q", hdr.Get("From"))
	}
	if !strings.Contains(hdr.Get("To"), "duty@example.com") || hdr.Get("Message-ID") != "<11111111-2222-4333-8444-555555555555@example.com>" || hdr.Get("Auto-Submitted") != "auto-generated" {
		t.Errorf("headers: %v", hdr)
	}
	if !strings.Contains(text, "Where: vdcm-sample › SRT input 1") || !strings.Contains(text, "Open in Service Health Monitor: https://mon.example/") {
		t.Errorf("text part:\n%s", text)
	}
	if !strings.Contains(html, "<h2") || !strings.Contains(html, "Sports &lt;1&gt; &amp; co") || !strings.Contains(html, `href="https://mon.example/`) {
		t.Errorf("html part:\n%s", html)
	}
}

func TestEmailStartTLSWithAuthentication(t *testing.T) {
	srv := startSMTP(t, &smtpServer{tlsCfg: selfSigned(t), offerTLS: true, user: "monitor", pass: "pw-1234"})
	s := emailSenderFor(srv, ChannelConfig{Security: "starttls", Username: "monitor", TLSSkipVerify: true}, "pw-1234")
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if authed, sawTLS, plain, _ := srv.state(); len(srv.mails()) != 1 || !authed || !sawTLS || plain {
		t.Errorf("mails=%d authed=%v tls=%v authInClear=%v", len(srv.mails()), authed, sawTLS, plain)
	}
}

func TestEmailImplicitTLS(t *testing.T) {
	srv := startSMTP(t, &smtpServer{tlsCfg: selfSigned(t), implicit: true, user: "monitor", pass: "pw"})
	s := emailSenderFor(srv, ChannelConfig{Security: "tls", Username: "monitor", TLSSkipVerify: true}, "pw")
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if authed, _, _, _ := srv.state(); len(srv.mails()) != 1 || !authed {
		t.Errorf("mails=%d authed=%v", len(srv.mails()), authed)
	}
}

func TestEmailVerifiesTheCertificateUnlessToldNot(t *testing.T) {
	srv := startSMTP(t, &smtpServer{tlsCfg: selfSigned(t), offerTLS: true})
	s := emailSenderFor(srv, ChannelConfig{Security: "starttls"}, "")
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a self-signed certificate was accepted: %v", err)
	}
	if len(srv.mails()) != 0 {
		t.Error("mail was sent over an unverified connection")
	}
}

func TestEmailNeverDowngradesFromStartTLS(t *testing.T) {
	srv := startSMTP(t, &smtpServer{offerTLS: false})
	s := emailSenderFor(srv, ChannelConfig{Security: "starttls"}, "")
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
	if len(srv.mails()) != 0 {
		t.Error("sent in clear although starttls was required")
	}
}

func TestEmailRejections(t *testing.T) {
	// A refused recipient (5xx) that is the only one will not get better: permanent. With another recipient accepted it is a
	// warning (smtp_partial_test.go).
	srv := startSMTP(t, &smtpServer{rejectRcpt: "duty@example.com"})
	_, err := emailSenderFor(srv, ChannelConfig{Security: "none", To: []string{"duty@example.com"}}, "").Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "550") {
		t.Errorf("recipient rejection: %v", err)
	}
	// Wrong password: permanent, and the password is not in the error.
	srv = startSMTP(t, &smtpServer{tlsCfg: selfSigned(t), offerTLS: true, user: "monitor", pass: "right"})
	_, err = emailSenderFor(srv, ChannelConfig{Security: "starttls", Username: "monitor", TLSSkipVerify: true}, "wrong-password").Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || strings.Contains(err.Error(), "wrong-password") {
		t.Errorf("bad credentials: %v", err)
	}
	// Nothing listening: transient.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	_, err = (&emailSender{cfg: ChannelConfig{Host: "127.0.0.1", Port: port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}, guard: devGuard, timeout: 2 * time.Second}).
		Send(context.Background(), sampleMsg())
	if err == nil || IsPermanent(err) {
		t.Errorf("connection refused should be retried: %v", err)
	}
}

func TestEmailGuardBlocksLoopbackByDefault(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	s := &emailSender{cfg: ChannelConfig{Host: "127.0.0.1", Port: srv.port(), Security: "none", From: "a@example.com", To: []string{"b@example.com"}}, guard: Guard{}, timeout: 2 * time.Second}
	if _, err := s.Send(context.Background(), sampleMsg()); err == nil {
		t.Error("the default guard let the mailer reach loopback")
	}
	if _, _, _, cmds := srv.state(); cmds != 0 {
		t.Error("the server saw a connection")
	}
}

func TestEmailHeaderInjectionIsNeutralised(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	m := sampleMsg()
	m.Title = "[MAJOR] x\r\nBcc: attacker@example.com"
	m.Subject = "MAJOR · x\r\nBcc: attacker@example.com"
	s := emailSenderFor(srv, ChannelConfig{Security: "none"}, "")
	if _, err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	hdr, _, _ := parts(t, srv.mails()[0].data)
	if hdr.Get("Bcc") != "" {
		t.Error("a header was injected through the subject")
	}
	if subj, _ := new(mime.WordDecoder).DecodeHeader(hdr.Get("Subject")); strings.ContainsAny(subj, "\r\n") || !strings.HasPrefix(subj, "MAJOR · x") {
		t.Errorf("subject = %q", subj)
	}
}

func TestEmailDotLinesSurvive(t *testing.T) {
	srv := startSMTP(t, &smtpServer{})
	m := sampleMsg()
	m.Alarms[0].Name = "Line\n.\nafter a lone dot"
	if _, err := emailSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if len(srv.mails()) != 1 {
		t.Fatal("the message was cut at a lone dot")
	}
}
