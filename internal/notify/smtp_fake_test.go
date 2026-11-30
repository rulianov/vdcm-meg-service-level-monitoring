package notify

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a configurable in-process SMTP server for the transport tests (smtp_*_test.go). Nothing leaves the machine and no
// real credential is involved. It records what it saw and can be told to refuse, echo secrets back, or stay silent.
type fakeSMTP struct {
	ln       net.Listener
	tlsCfg   *tls.Config
	implicit bool   // TLS from the first byte
	offerTLS bool   // advertise STARTTLS
	auth     string // the AUTH list to advertise after TLS (or at once without TLS when authInClear), "" none
	user     string
	pass     string
	size     int // advertise SIZE n when > 0

	// refusals, each a complete reply line such as "550 5.1.1 no such user"; %PW% is replaced by the password the client sent
	rcptReply map[string]string // lower-case address -> reply
	mailReply string
	dataReply string // the reply after the message, default "250 2.6.0 queued"
	authFail  string // reply to a wrong password, default "535 5.7.8 bad credentials"
	silent    bool   // never answer after the greeting
	echo      bool   // put the password (and base64 forms) in every reply

	mu         sync.Mutex
	helo       string
	mech       string // PLAIN or LOGIN, as used by the client
	gotPass    string
	authInClr  bool // AUTH seen before TLS
	from       string
	rcptSeen   []string
	data       string
	cmds       []string
	delivered  int
	authTried  int
	sawMailCmd bool
}

func startFake(t *testing.T, s *fakeSMTP) *fakeSMTP {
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

func (s *fakeSMTP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeSMTP) cmdNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

func (s *fakeSMTP) sawCmd(name string) bool {
	for _, c := range s.cmdNames() {
		if c == name {
			return true
		}
	}
	return false
}

// secretsEchoed is every form of the password the fake server may print.
func (s *fakeSMTP) pwForms(sent string) string {
	if !s.echo {
		return ""
	}
	return sent + " " + base64.StdEncoding.EncodeToString([]byte(sent)) + " " + base64.StdEncoding.EncodeToString([]byte("\x00"+s.user+"\x00"+sent))
}

func (s *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	isTLS := false
	if s.implicit {
		tc := tls.Server(c, s.tlsCfg)
		if tc.Handshake() != nil {
			return
		}
		c, isTLS = tc, true
	}
	r, w := bufio.NewReader(c), c
	say := func(f string, a ...any) { fmt.Fprintf(w, f+"\r\n", a...) }
	say("220 fake.example ESMTP ready")
	if s.silent {
		time.Sleep(5 * time.Second)
		return
	}
	var sentPass string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.cmds = append(s.cmds, strings.ToUpper(strings.SplitN(line, " ", 2)[0]))
		s.mu.Unlock()
		cmd := strings.ToUpper(line)
		reply := func(def string, custom string) {
			text := def
			if custom != "" {
				text = custom
			}
			if s.echo {
				text += " " + s.pwForms(sentPass)
			}
			say("%s", text)
		}
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			s.mu.Lock()
			s.helo = strings.TrimSpace(line[4:])
			s.mu.Unlock()
			say("250-fake.example")
			if s.offerTLS && !isTLS {
				say("250-STARTTLS")
			}
			if s.size > 0 {
				say("250-SIZE %d", s.size)
			}
			if s.auth != "" {
				say("250-AUTH %s", s.auth)
			}
			say("250 8BITMIME")
		case strings.HasPrefix(cmd, "HELO"):
			say("250 fake.example")
		case cmd == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, s.tlsCfg)
			if tc.Handshake() != nil {
				return
			}
			c, r, w, isTLS = tc, bufio.NewReader(tc), tc, true
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(line[len("AUTH PLAIN"):]))
			parts := strings.Split(string(raw), "\x00")
			sentPass = ""
			if len(parts) == 3 {
				sentPass = parts[2]
			}
			s.finishAuth(say, "PLAIN", len(parts) == 3 && parts[1] == s.user, sentPass, isTLS, reply)
		case cmd == "AUTH LOGIN":
			say("334 VXNlcm5hbWU6")
			u, _ := r.ReadString('\n')
			user, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(u))
			say("334 UGFzc3dvcmQ6")
			p, _ := r.ReadString('\n')
			pw, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(p))
			sentPass = string(pw)
			s.finishAuth(say, "LOGIN", string(user) == s.user, sentPass, isTLS, reply)
		case strings.HasPrefix(cmd, "AUTH"):
			say("504 5.5.4 unrecognized authentication type")
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			s.mu.Lock()
			s.from = strings.Trim(line[len("MAIL FROM:"):], "<> ")
			s.sawMailCmd = true
			s.mu.Unlock()
			if s.mailReply != "" {
				reply("", s.mailReply)
				continue
			}
			say("250 2.1.0 sender ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			addr := strings.Trim(line[len("RCPT TO:"):], "<> ")
			if rep, ok := s.rcptReply[strings.ToLower(addr)]; ok {
				reply("", rep)
				continue
			}
			s.mu.Lock()
			s.rcptSeen = append(s.rcptSeen, addr)
			s.mu.Unlock()
			say("250 2.1.5 Recipient OK")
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
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			s.mu.Lock()
			s.data = b.String()
			s.delivered++
			s.mu.Unlock()
			reply("250 2.6.0 queued", s.dataReply)
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 unsupported")
		}
	}
}

func (s *fakeSMTP) finishAuth(say func(string, ...any), mech string, userOK bool, pw string, isTLS bool, reply func(string, string)) {
	s.mu.Lock()
	s.authTried++
	s.mech, s.gotPass = mech, pw
	if !isTLS {
		s.authInClr = true
	}
	s.mu.Unlock()
	if userOK && pw == s.pass {
		say("235 2.7.0 authenticated")
		return
	}
	reply("535 5.7.8 bad credentials", s.authFail)
}

func (s *fakeSMTP) snapshot() (helo, mech, from string, rcpts []string, data string, delivered int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.helo, s.mech, s.from, append([]string(nil), s.rcptSeen...), s.data, s.delivered
}

// privateCA makes a CA and a server certificate for 127.0.0.1 and localhost signed by it. It returns the CA as PEM (what an
// administrator pastes into tlsCaPem) and the server's TLS settings.
func privateCA(t *testing.T) (caPEM string, server *tls.Config) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(10), Subject: pkix.Name{CommonName: "Test Private CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(11), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		&tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}}
}

// smtpSenderFor builds an emailSender for the fake with two recipients.
func smtpSenderFor(s *fakeSMTP, cfg ChannelConfig, pass string) *emailSender {
	cfg.Host, cfg.Port = "127.0.0.1", s.port()
	if cfg.From == "" {
		cfg.From = "Monitor <monitor@example.com>"
	}
	if len(cfg.To) == 0 {
		cfg.To = []string{"noc@example.com", "duty@example.com"}
	}
	return &emailSender{cfg: cfg, pass: pass, guard: devGuard, timeout: 5 * time.Second, now: func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) }}
}

func stepNames(info SendInfo) []string {
	var out []string
	for _, st := range info.Steps {
		out = append(out, st.Name)
	}
	return out
}

func (s *fakeSMTP) clearAuth() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authInClr
}

func (s *fakeSMTP) tries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authTried
}
