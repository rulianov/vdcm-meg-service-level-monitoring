package notify

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

const testPW = "s3cret-Passw0rd"

// tlsFake is a STARTTLS server with a certificate from a private CA, and the CA as PEM.
func tlsFake(t *testing.T, mod func(*fakeSMTP)) (*fakeSMTP, string) {
	t.Helper()
	ca, cfg := privateCA(t)
	f := &fakeSMTP{tlsCfg: cfg, offerTLS: true, auth: "PLAIN LOGIN", user: "monitor", pass: testPW}
	if mod != nil {
		mod(f)
	}
	return startFake(t, f), ca
}

func startTLSCfg(srv *fakeSMTP, ca string, extra ChannelConfig) ChannelConfig {
	extra.Security, extra.Username, extra.TLSCAPem = "starttls", "monitor", ca
	return extra
}

func TestSMTPAuthMechanisms(t *testing.T) {
	cases := []struct {
		name, advertise, configured, want string
	}{
		{"auto prefers PLAIN", "LOGIN PLAIN", "", "PLAIN"},
		{"auto, empty means auto", "PLAIN LOGIN", "auto", "PLAIN"},
		{"auto falls back to LOGIN", "LOGIN", "", "LOGIN"},
		{"auto reads the legacy list too", "LOGIN CRAM-MD5", "auto", "LOGIN"},
		{"plain forced", "PLAIN LOGIN", "plain", "PLAIN"},
		{"login forced although PLAIN is offered", "PLAIN LOGIN", "login", "LOGIN"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, ca := tlsFake(t, func(f *fakeSMTP) { f.auth = c.advertise })
			s := smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{AuthMechanism: c.configured}), testPW)
			info, err := s.Send(context.Background(), sampleMsg())
			if err != nil {
				t.Fatal(err)
			}
			if _, mech, _, _, _, delivered := srv.snapshot(); mech != c.want || delivered != 1 {
				t.Errorf("mechanism = %q (want %s), delivered = %d", mech, c.want, delivered)
			}
			var auth *SendStep
			for i := range info.Steps {
				if info.Steps[i].Name == "auth" {
					auth = &info.Steps[i]
				}
			}
			if auth == nil || !auth.OK || auth.Note != c.want {
				t.Errorf("auth step = %+v", auth)
			}
			if srv.clearAuth() {
				t.Error("credentials were sent without TLS")
			}
		})
	}
}

func TestSMTPAutoWithoutAUsableMechanismIsPermanent(t *testing.T) {
	srv, ca := tlsFake(t, func(f *fakeSMTP) { f.auth = "XOAUTH2 CRAM-MD5" })
	s := smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), testPW)
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "XOAUTH2, CRAM-MD5") {
		t.Fatalf("err = %v", err)
	}
	if srv.sawCmd("AUTH") || srv.sawCmd("MAIL") {
		t.Error("the client went on after it found no mechanism")
	}
	// A server with no AUTH at all, and a user name set.
	srv2, ca2 := tlsFake(t, func(f *fakeSMTP) { f.auth = "" })
	_, err = smtpSenderFor(srv2, startTLSCfg(srv2, ca2, ChannelConfig{}), testPW).Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "does not offer sign-in") {
		t.Errorf("no AUTH: %v", err)
	}
}

func TestSMTPAuthFailureIsPermanentWithHint(t *testing.T) {
	srv, ca := tlsFake(t, nil)
	s := smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), "wrong-"+testPW)
	info, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
	text := err.Error()
	if !strings.Contains(text, "535 5.7.8 bad credentials") { // the server's words, as sent
		t.Errorf("the server's reply is missing: %s", text)
	}
	if !strings.Contains(text, "(hint: The server rejected the user name or password") {
		t.Errorf("no hint: %s", text)
	}
	if strings.Contains(text, "wrong-"+testPW) {
		t.Error("password in the error")
	}
	last := info.Steps[len(info.Steps)-1]
	if last.Name != "auth" || last.OK || !strings.HasPrefix(last.Note, "PLAIN: ") {
		t.Errorf("last step = %+v", last)
	}
	if srv.sawCmd("MAIL") {
		t.Error("MAIL went on after a failed sign-in")
	}
}

func TestSMTPCredentialsNeverWithoutTLS(t *testing.T) {
	// security none with a user name: refused by the sender itself, nothing is dialled.
	srv := startFake(t, &fakeSMTP{auth: "PLAIN", user: "monitor", pass: testPW})
	s := smtpSenderFor(srv, ChannelConfig{Security: "none", Username: "monitor"}, testPW)
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "without encryption") {
		t.Fatalf("err = %v", err)
	}
	if len(srv.cmdNames()) != 0 {
		t.Errorf("the server saw %v", srv.cmdNames())
	}
	// starttls configured, the server does not offer it: permanent, and no AUTH line.
	srv = startFake(t, &fakeSMTP{auth: "PLAIN", user: "monitor", pass: testPW})
	s = smtpSenderFor(srv, ChannelConfig{Security: "starttls", Username: "monitor"}, testPW)
	info, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v", err)
	}
	if srv.sawCmd("AUTH") || srv.clearAuth() || srv.sawCmd("MAIL") {
		t.Error("credentials or mail went out in the clear")
	}
	if last := info.Steps[len(info.Steps)-1]; last.Name != "starttls" || last.OK {
		t.Errorf("last step = %+v", last)
	}
}

func TestSMTPTrustsPrivateCAOnlyWhenGiven(t *testing.T) {
	for _, security := range []string{"starttls", "tls"} {
		t.Run(security, func(t *testing.T) {
			srv, ca := tlsFake(t, func(f *fakeSMTP) { f.implicit = security == "tls"; f.offerTLS = security == "starttls" })
			cfg := ChannelConfig{Security: security, Username: "monitor"}
			// without the CA: the certificate is not trusted, retryable like any handshake failure, with the explaining hint
			_, err := smtpSenderFor(srv, cfg, testPW).Send(context.Background(), sampleMsg())
			if err == nil || !strings.Contains(err.Error(), "certificate") || !strings.Contains(err.Error(), "Trusted CA certificate") {
				t.Fatalf("without the CA: %v", err)
			}
			if _, _, _, _, _, delivered := srv.snapshot(); delivered != 0 || srv.tries() != 0 {
				t.Error("something was sent over an untrusted connection")
			}
			// with the CA, and verification still on
			cfg.TLSCAPem = ca
			if _, err := smtpSenderFor(srv, cfg, testPW).Send(context.Background(), sampleMsg()); err != nil {
				t.Fatalf("with the CA: %v", err)
			}
			if _, _, _, _, _, delivered := srv.snapshot(); delivered != 1 {
				t.Errorf("delivered = %d", delivered)
			}
		})
	}
}

func TestSMTPCAPemAddsToTheSystemPoolAndMustHoldACertificate(t *testing.T) {
	srv, _ := tlsFake(t, nil)
	s := smtpSenderFor(srv, ChannelConfig{Security: "starttls", Username: "monitor", TLSCAPem: "not a pem"}, testPW)
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "no certificate") {
		t.Errorf("err = %v", err)
	}
	if len(srv.cmdNames()) != 0 {
		t.Error("connected with a broken CA setting")
	}
}

func TestSMTPPartialRecipients(t *testing.T) {
	srv := startFake(t, &fakeSMTP{rcptReply: map[string]string{"duty@example.com": "550 5.1.10 RESOLVER.ADR.RecipientNotFound; Recipient not found"}})
	s := smtpSenderFor(srv, ChannelConfig{Security: "none", Cc: []string{"cc@example.com"}}, "")
	info, err := s.Send(context.Background(), sampleMsg())
	if err != nil {
		t.Fatalf("a rejected recipient failed the whole send: %v", err)
	}
	_, _, _, rcpts, _, delivered := srv.snapshot()
	if delivered != 1 || strings.Join(rcpts, ",") != "noc@example.com,cc@example.com" {
		t.Errorf("delivered=%d rcpts=%v", delivered, rcpts)
	}
	if len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "duty@example.com") || !strings.Contains(info.Warnings[0], "550 5.1.10") ||
		!strings.Contains(info.Warnings[0], "The others were delivered") {
		t.Errorf("warnings = %q", info.Warnings)
	}
	var okN, badN int
	for _, st := range info.Steps {
		if st.Name == "rcpt" {
			if st.OK {
				okN++
			} else {
				badN++
			}
		}
	}
	if okN != 2 || badN != 1 {
		t.Errorf("rcpt steps ok=%d bad=%d: %+v", okN, badN, info.Steps)
	}
}

func TestSMTPAllRecipientsRejected(t *testing.T) {
	srv := startFake(t, &fakeSMTP{rcptReply: map[string]string{
		"noc@example.com": "550 5.1.1 no such user", "duty@example.com": "550 5.1.10 not found"}})
	_, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "all 2 recipients were rejected") || !strings.Contains(err.Error(), "550 5.1.1") {
		t.Fatalf("err = %v", err)
	}
	if srv.sawCmd("DATA") {
		t.Error("DATA was sent with no accepted recipient")
	}
}

func TestSMTPTemporaryRecipientRefusalIsRetried(t *testing.T) {
	srv := startFake(t, &fakeSMTP{rcptReply: map[string]string{"duty@example.com": "451 4.7.651 greylisted, try again"}})
	info, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg())
	if err == nil || IsPermanent(err) || !strings.Contains(err.Error(), "451 4.7.651") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "try again later") {
		t.Errorf("no hint: %v", err)
	}
	// Nothing was delivered, so the retry cannot make a duplicate.
	if srv.sawCmd("DATA") {
		t.Error("DATA was sent although a recipient was deferred")
	}
	if last := info.Steps[len(info.Steps)-1]; last.Name != "rcpt" || last.OK {
		t.Errorf("last step = %+v", last)
	}
	// 4xx at other stages is retryable too
	srv = startFake(t, &fakeSMTP{mailReply: "452 4.3.1 insufficient system storage"})
	if _, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg()); err == nil || IsPermanent(err) {
		t.Errorf("MAIL 452: %v", err)
	}
	srv = startFake(t, &fakeSMTP{dataReply: "451 4.3.0 temporary failure"})
	if _, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg()); err == nil || IsPermanent(err) {
		t.Errorf("DATA 451: %v", err)
	}
}

func TestSMTPPermanentRefusalsAtEveryStage(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fakeSMTP
		want []string
	}{
		{"anonymous not allowed", &fakeSMTP{mailReply: "530 5.7.57 Client not authenticated to send mail"}, []string{"530 5.7.57", "requires sign-in"}},
		{"relay denied", &fakeSMTP{mailReply: "550 5.7.1 Unable to relay"}, []string{"550 5.7.1 Unable to relay", "relay connector"}},
		{"submission refused", &fakeSMTP{dataReply: "554 5.2.0 STOREDRV.Submission.Exception"}, []string{"554 5.2.0 STOREDRV", "message tracking log"}},
		{"send as", &fakeSMTP{mailReply: "550 5.7.60 SMTP; Client does not have permissions to send as this sender"}, []string{"may not send as this From"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := startFake(t, c.f)
			_, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg())
			if err == nil || !IsPermanent(err) {
				t.Fatalf("err = %v", err)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("missing %q in %s", w, err)
				}
			}
		})
	}
}

func TestSMTPSizeLimit(t *testing.T) {
	srv := startFake(t, &fakeSMTP{size: 1000})
	info, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg())
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "the message is") || !strings.Contains(err.Error(), "the server accepts at most 1000") {
		t.Fatalf("err = %v", err)
	}
	if srv.sawCmd("MAIL") || srv.sawCmd("DATA") {
		t.Error("a message larger than the server's limit was offered")
	}
	if last := info.Steps[len(info.Steps)-1]; last.Name != "size" || last.OK {
		t.Errorf("last step = %+v", last)
	}
	// a limit above the message size is no obstacle
	srv = startFake(t, &fakeSMTP{size: 50 << 20})
	if _, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg()); err != nil {
		t.Errorf("a large limit: %v", err)
	}
}

func TestSMTPHeloAndReturnPath(t *testing.T) {
	srv := startFake(t, &fakeSMTP{})
	// defaults: the From domain, and the From address
	if _, err := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "").Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if helo, _, from, _, _, _ := srv.snapshot(); helo != "example.com" || from != "monitor@example.com" {
		t.Errorf("default helo = %q, from = %q", helo, from)
	}
	// configured
	srv = startFake(t, &fakeSMTP{})
	cfg := ChannelConfig{Security: "none", HeloName: "monitor.corp.example", ReturnPath: "Bounces <bounces@example.org>"}
	if _, err := smtpSenderFor(srv, cfg, "").Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	helo, _, from, _, data, _ := srv.snapshot()
	if helo != "monitor.corp.example" || from != "bounces@example.org" {
		t.Errorf("helo = %q, from = %q", helo, from)
	}
	if !strings.Contains(data, "From: \"Monitor\" <monitor@example.com>") && !strings.Contains(data, "From: Monitor <monitor@example.com>") {
		t.Errorf("the From header must not follow the return path:\n%s", data[:300])
	}
	// no usable From domain: the factory host name, then localhost.localdomain
	srv = startFake(t, &fakeSMTP{})
	s := smtpSenderFor(srv, ChannelConfig{Security: "none", From: "monitor@[127.0.0.1]"}, "")
	s.host = "mon.lab.example"
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if helo, _, _, _, _, _ := srv.snapshot(); helo != "mon.lab.example" {
		t.Errorf("helo from the factory host = %q", helo)
	}
	srv = startFake(t, &fakeSMTP{})
	if _, err := smtpSenderFor(srv, ChannelConfig{Security: "none", From: "monitor@[127.0.0.1]"}, "").Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if helo, _, _, _, _, _ := srv.snapshot(); helo != "localhost.localdomain" {
		t.Errorf("last-resort helo = %q", helo)
	}
}

func TestSMTPReplyAndSteps(t *testing.T) {
	srv, ca := tlsFake(t, func(f *fakeSMTP) { f.dataReply = "250 2.6.0 <abc@mail> [InternalId=123] Queued mail for delivery" })
	info, err := smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), testPW).Send(context.Background(), sampleMsg())
	if err != nil {
		t.Fatal(err)
	}
	if info.Reply != "250 2.6.0 <abc@mail> [InternalId=123] Queued mail for delivery" {
		t.Errorf("reply = %q", info.Reply)
	}
	if got := strings.Join(stepNames(info), ","); got != "connect,starttls,auth,mail,rcpt,rcpt,data" {
		t.Errorf("steps = %s", got)
	}
	for _, st := range info.Steps {
		if !st.OK || st.Ms < 0 {
			t.Errorf("step %+v", st)
		}
	}
	if !strings.Contains(info.Steps[0].Note, "220 fake.example") || info.Steps[2].Note != "PLAIN" ||
		!strings.Contains(info.Steps[4].Note, "<noc@example.com> 250 2.1.5 Recipient OK") {
		t.Errorf("notes: %+v", info.Steps)
	}
	if len(info.Warnings) != 0 {
		t.Errorf("warnings = %v", info.Warnings)
	}
}

func TestSMTPSecretsEchoedByTheServerAreScrubbed(t *testing.T) {
	pw := "Zx9-echoed-secret-Qq"
	forms := []string{pw, base64.StdEncoding.EncodeToString([]byte(pw)), base64.StdEncoding.EncodeToString([]byte("\x00monitor\x00" + pw))}
	check := func(t *testing.T, label string, info SendInfo, err error) {
		t.Helper()
		var all []string
		if err != nil {
			all = append(all, err.Error())
		}
		all = append(all, info.Reply)
		all = append(all, info.Warnings...)
		for _, st := range info.Steps {
			all = append(all, st.Note, st.Name)
		}
		for _, text := range all {
			for _, f := range forms {
				if strings.Contains(text, f) {
					t.Errorf("%s: %q leaks in %q", label, f, text)
				}
			}
		}
	}
	// the server echoes the password in the 535
	srv, ca := tlsFake(t, func(f *fakeSMTP) { f.echo = true; f.pass = "other" })
	info, err := smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), pw).Send(context.Background(), sampleMsg())
	if err == nil || !strings.Contains(err.Error(), "535") || !strings.Contains(err.Error(), "***") {
		t.Fatalf("auth echo: %v", err)
	}
	check(t, "auth", info, err)
	// echo in a rejected RCPT (a warning) and in the final reply
	srv, ca = tlsFake(t, func(f *fakeSMTP) {
		f.echo, f.pass = true, pw
		f.rcptReply = map[string]string{"duty@example.com": "550 5.1.1 unknown user"}
		f.dataReply = "250 2.6.0 queued"
	})
	info, err = smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), pw).Send(context.Background(), sampleMsg())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(info.Reply, "***") || len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "***") {
		t.Errorf("the echo was not replaced: reply=%q warnings=%q", info.Reply, info.Warnings)
	}
	check(t, "rcpt and data", info, err)
	// echo in an error at MAIL
	srv, ca = tlsFake(t, func(f *fakeSMTP) { f.echo, f.pass, f.mailReply = true, pw, "550 5.7.1 denied" })
	info, err = smtpSenderFor(srv, startTLSCfg(srv, ca, ChannelConfig{}), pw).Send(context.Background(), sampleMsg())
	if err == nil {
		t.Fatal("expected an error")
	}
	check(t, "mail", info, err)
}

func TestScrubErr(t *testing.T) {
	if scrubErr(nil, "x") != nil {
		t.Error("nil")
	}
	// secrets passed in, whatever they are, and permanence preserved
	in := Permanent(errors.New("login failed for tok-ABCDEF12 and pw hunter2hunter2"))
	out := scrubErr(in, "tok-ABCDEF12", "hunter2hunter2", "")
	if !IsPermanent(out) || strings.Contains(out.Error(), "tok-ABCDEF12") || strings.Contains(out.Error(), "hunter2") {
		t.Errorf("out = %v", out)
	}
	if IsPermanent(scrubErr(errors.New("temporary"), "x")) {
		t.Error("a transient error became permanent")
	}
	// the server's text is kept, the hint is appended once
	tp := replyError("auth", 535, "5.7.3 Authentication unsuccessful")
	once := scrubErr(tp)
	twice := scrubErr(once)
	if !strings.Contains(once.Error(), "535 5.7.3 Authentication unsuccessful (hint: ") || strings.Count(twice.Error(), "hint:") != 1 {
		t.Errorf("once = %v\ntwice = %v", once, twice)
	}
	// a longer secret that contains a shorter one is removed whole
	if got := scrubText("a abcdef b", "abc", "abcdef"); got != "a *** b" {
		t.Errorf("got %q", got)
	}
}

func TestReplyHints(t *testing.T) {
	for _, c := range []struct {
		code int
		msg  string
		want string
	}{
		{535, "5.7.3 Authentication unsuccessful", "user name or password"},
		{535, "5.7.139 Authentication unsuccessful, SmtpClientAuthentication is disabled for the Tenant", "Graph"},
		{535, "5.7.8 Error: authentication failed", "user name or password"},
		{535, "5.7.8 Username and Password not accepted. For more information, go to 5.7.8 https://support.google.com/mail/?p=BadCredentials x - gsmtp", "app password"},
		{530, "5.7.57 Client not authenticated to send mail", "requires sign-in"},
		{530, "5.7.0 Must issue a STARTTLS command first", "starttls or tls"},
		{550, "5.7.1 Unable to relay", "relay connector"},
		{550, "5.7.60 SMTP; Client does not have permissions to send as this sender", "may not send as"},
		{554, "5.2.0 STOREDRV.Submission.Exception", "message tracking log"},
		{550, "5.7.133 RESOLVER.RST.SenderNotAuthenticatedForGroup", "authenticated senders"},
		{552, "5.3.4 Message size exceeds fixed limit", "larger than the server accepts"},
		{421, "4.4.2 Timeout", "try again later"},
		{250, "2.6.0 Queued", ""},
	} {
		if got := replyHint(c.code, c.msg, false); (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("%d %s: hint %q, want %q", c.code, c.msg, got, c.want)
		}
	}
	if h := hintFor(errors.New("tls: failed to verify certificate: x509: certificate is valid for a.example, not b.example")); !strings.Contains(h, "does not match the server name") {
		t.Errorf("name hint = %q", h)
	}
}

func TestSMTPContextTimeoutAndCancel(t *testing.T) {
	// a server that greets and then says nothing
	srv := startFake(t, &fakeSMTP{silent: true})
	s := smtpSenderFor(srv, ChannelConfig{Security: "none"}, "")
	s.timeout = 300 * time.Millisecond
	started := time.Now()
	info, err := s.Send(context.Background(), sampleMsg())
	if err == nil || IsPermanent(err) {
		t.Fatalf("a timeout must be retryable: %v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Errorf("took %v", time.Since(started))
	}
	if last := info.Steps[len(info.Steps)-1]; last.Name != "connect" || last.OK {
		t.Errorf("last step = %+v", last)
	}
	if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Errorf("err = %v", err)
	}
	// the caller cancels while the server is silent
	s = smtpSenderFor(srv, ChannelConfig{Security: "none"}, "")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	started = time.Now()
	if _, err := s.Send(ctx, sampleMsg()); err == nil || IsPermanent(err) || time.Since(started) > 3*time.Second {
		t.Errorf("cancel: err=%v after %v", err, time.Since(started))
	}
	// nothing listening is retryable
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	s = &emailSender{cfg: ChannelConfig{Host: "127.0.0.1", Port: port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}, guard: devGuard, timeout: 2 * time.Second}
	if _, err := s.Send(context.Background(), sampleMsg()); err == nil || IsPermanent(err) {
		t.Errorf("refused: %v", err)
	}
}

func TestSMTPServerFloodIsBounded(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		buf := []byte(strings.Repeat("x", 64<<10))
		_, _ = c.Write([]byte("220 "))
		for i := 0; i < 64; i++ { // 4 MB without a line end
			if _, err := c.Write(buf); err != nil {
				return
			}
		}
	}()
	s := &emailSender{cfg: ChannelConfig{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: "none", From: "a@example.com", To: []string{"b@example.com"}}, guard: devGuard, timeout: 3 * time.Second}
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || !strings.Contains(err.Error(), "too much data") {
		t.Errorf("err = %v", err)
	}
}

func TestAuthPasswordDropsSpacesForGmailOnly(t *testing.T) {
	for _, c := range []struct{ host, pass, want string }{
		{"smtp.gmail.com", "abcd efgh ijkl mnop", "abcdefghijklmnop"},
		{"SMTP.Gmail.com.", "abcd efgh", "abcdefgh"},
		{"smtp.googlemail.com", "ab cd", "abcd"},
		{"mail.example.com", "pass with spaces", "pass with spaces"},
		{"smtp.gmail.com.example.com", "a b", "a b"},
	} {
		if got := authPassword(c.host, c.pass); got != c.want {
			t.Errorf("%s: got %q, want %q", c.host, got, c.want)
		}
	}
}
