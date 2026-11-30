package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/tlsserve"
)

// syncBuffer is a log sink the test can read while the server writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// startServer runs serve() (no database: the health routes, the web UI and TLS are all that exist) and returns
// when the port answers. The returned stop function shuts it down and checks serve returned cleanly.
func startServer(t *testing.T, cfg config.Config) (port string, logs *syncBuffer, stop func()) {
	t.Helper()
	port = freePort(t)
	cfg.ListenAddr = "127.0.0.1:" + port
	cfg.ShutdownGrace = 2 * time.Second
	logs = &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", cfg.ListenAddr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve returned early: %v\n%s", err, logs)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server did not start\n%s", logs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return port, logs, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("serve did not return")
		}
	}
}

func poolFromFile(t *testing.T, path string) *x509.CertPool {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(b) {
		t.Fatal("no certificate in " + path)
	}
	return p
}

func httpsClient(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func fetchURL(t *testing.T, c *http.Client, url string) (*http.Response, string) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// The server starts in auto mode on a random port, makes its CA and certificate for the configured addresses, serves
// HTTPS (HTTP/2) that a client trusting only that CA accepts, redirects plain HTTP on the same port, keeps the probes
// and the CA download on plain HTTP, sends no HSTS, and says in the log how to verify the CA.
func TestServerInAutoModeEndToEnd(t *testing.T) {
	cfg := config.Default()
	cfg.TLSMode = "auto"
	cfg.TLSDir = filepath.Join(t.TempDir(), "tls")
	cfg.TLSHosts = []string{"192.0.2.105", "monitor.example.net"}
	cfg.TLSDetect = "false"
	port, logs, stop := startServer(t, cfg)
	defer stop()

	roots := poolFromFile(t, filepath.Join(cfg.TLSDir, tlsserve.CAFile))
	c := httpsClient(roots)

	resp, body := fetchURL(t, c, "https://127.0.0.1:"+port+"/readyz")
	if resp.StatusCode != 200 || resp.ProtoMajor != 2 || !strings.Contains(body, "ok") {
		t.Fatalf("readyz: %d %s %s", resp.StatusCode, resp.Proto, body)
	}
	if resp.Header.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS with a self-signed certificate would lock users out")
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("the security wrapper is missing")
	}
	// The certificate carries the configured addresses; verify as a browser does, by each name.
	conn, err := tls.Dial("tcp", "127.0.0.1:"+port, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	leaf := conn.ConnectionState().PeerCertificates[0]
	conn.Close()
	for _, h := range []string{"192.0.2.105", "monitor.example.net", "localhost", "127.0.0.1", "::1"} {
		if err := leaf.VerifyHostname(h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	// The web UI over HTTPS.
	if resp, _ := fetchURL(t, c, "https://127.0.0.1:"+port+"/"); resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("web UI: %d", resp.StatusCode)
	}

	// Plain HTTP on the same port: redirect, except the probes (health check) and the trust pages.
	plain := httpsClient(nil)
	resp, _ = fetchURL(t, plain, "http://127.0.0.1:"+port+"/some/page?x=1")
	if resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != "https://127.0.0.1:"+port+"/some/page?x=1" {
		t.Fatalf("plain redirect: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := fetchURL(t, plain, "http://127.0.0.1:"+port+"/readyz"); resp.StatusCode != 200 {
		t.Errorf("readyz over plain HTTP, which the container health check uses: %d", resp.StatusCode)
	}
	resp, body = fetchURL(t, plain, "http://127.0.0.1:"+port+"/tls/ca.crt")
	onDisk, _ := os.ReadFile(filepath.Join(cfg.TLSDir, tlsserve.CAFile))
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-x509-ca-cert" || body != string(onDisk) {
		t.Fatalf("ca.crt over plain HTTP: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if resp, body := fetchURL(t, plain, "http://127.0.0.1:"+port+"/tls"); resp.StatusCode != 200 || !strings.Contains(body, "Trust the monitor") {
		t.Errorf("/tls: %d", resp.StatusCode)
	}

	// The log gives the fingerprint to verify the CA with, and never a key.
	block, _ := pem.Decode(onDisk)
	want := tlsserve.Fingerprint(block.Bytes)
	out := logs.String()
	if !strings.Contains(out, "ca_sha256="+want) {
		t.Errorf("the log lacks the CA fingerprint %s:\n%s", want, out)
	}
	keyPEM, _ := os.ReadFile(filepath.Join(cfg.TLSDir, tlsserve.CAKeyFile))
	keyBlock, _ := pem.Decode(keyPEM)
	if strings.Contains(out, "PRIVATE") || strings.Contains(out, fmt.Sprintf("%x", keyBlock.Bytes[len(keyBlock.Bytes)-16:])) {
		t.Error("key material in the log")
	}
	if !strings.Contains(out, "192.0.2.105") {
		t.Error("the log lacks the certificate names")
	}
}

// A restart keeps the CA: what a device trusted yesterday it trusts today.
func TestRestartKeepsTheCA(t *testing.T) {
	cfg := config.Default()
	cfg.TLSMode = "auto"
	cfg.TLSDir = filepath.Join(t.TempDir(), "tls")
	cfg.TLSDetect = "false"
	_, _, stop := startServer(t, cfg)
	first, _ := os.ReadFile(filepath.Join(cfg.TLSDir, tlsserve.CAFile))
	stop()
	_, logs, stop2 := startServer(t, cfg)
	defer stop2()
	second, _ := os.ReadFile(filepath.Join(cfg.TLSDir, tlsserve.CAFile))
	if !bytes.Equal(first, second) {
		t.Fatal("the CA changed across a restart")
	}
	if strings.Contains(logs.String(), "created the certificate authority") {
		t.Error("the second start created a CA")
	}
}

// With TLS off, the default, nothing changes: plain HTTP, no redirect, no trust pages, and no SIGHUP handler.
func TestServerWithoutTLSIsUnchanged(t *testing.T) {
	cfg := config.Default()
	port, logs, stop := startServer(t, cfg)
	defer stop()
	c := httpsClient(nil)
	resp, body := fetchURL(t, c, "http://127.0.0.1:"+port+"/readyz")
	if resp.StatusCode != 200 || !strings.Contains(body, "ok") || resp.Header.Get("Strict-Transport-Security") != "" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if resp, _ := fetchURL(t, c, "http://127.0.0.1:"+port+"/anything"); resp.StatusCode == http.StatusTemporaryRedirect {
		t.Error("redirect with TLS off")
	}
	if resp, _ := fetchURL(t, c, "http://127.0.0.1:"+port+"/tls/ca.crt"); resp.StatusCode == 200 && resp.Header.Get("Content-Type") == "application/x-x509-ca-cert" {
		t.Error("a CA is offered with TLS off")
	}
	if strings.Contains(logs.String(), "tls:") {
		t.Errorf("TLS logged with TLS off:\n%s", logs)
	}
	// A TLS client gets nothing sensible from a plain server.
	if _, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", "127.0.0.1:"+port, &tls.Config{InsecureSkipVerify: true}); err == nil {
		t.Error("TLS handshake succeeded on a plain port")
	}
}

// File mode: the operator's own RSA certificate is served (ECDHE-RSA), HSTS stays on as it always was with TLS, and
// the CA download does not exist.
func TestServerInFileModeWithAnRSACertificate(t *testing.T) {
	dir := t.TempDir()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42), Subject: pkix.Name{CommonName: "own"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"own.lab"},
	}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)

	cfg := config.Default()
	cfg.TLSMode, cfg.TLSCertFile, cfg.TLSKeyFile = "file", certFile, keyFile
	port, _, stop := startServer(t, cfg)
	defer stop()

	roots := x509.NewCertPool()
	roots.AddCert(mustParse(t, der))
	conn, err := tls.Dial("tcp", "127.0.0.1:"+port, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MaxVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	if got := tls.CipherSuiteName(conn.ConnectionState().CipherSuite); !strings.Contains(got, "ECDHE_RSA") {
		t.Errorf("suite %s", got)
	}
	conn.Close()
	resp, _ := fetchURL(t, httpsClient(roots), "https://127.0.0.1:"+port+"/readyz")
	if resp.Header.Get("Strict-Transport-Security") == "" {
		t.Error("file mode keeps HSTS, as before")
	}
	if resp, _ := fetchURL(t, httpsClient(roots), "https://127.0.0.1:"+port+"/tls/ca.crt"); resp.StatusCode == 200 {
		t.Error("no CA is offered with a supplied certificate")
	}
	// Plain HTTP is redirected here too, but the trust pages are not exempt.
	resp, _ = fetchURL(t, httpsClient(nil), "http://127.0.0.1:"+port+"/tls")
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Errorf("/tls over plain HTTP in file mode: %d", resp.StatusCode)
	}
}

func mustParse(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAnUnusableTLSSettingStopsTheStart(t *testing.T) {
	cfg := config.Default()
	cfg.ListenAddr = "127.0.0.1:" + freePort(t)
	cfg.TLSMode = "file"
	cfg.TLSCertFile, cfg.TLSKeyFile = "/nonexistent/c.pem", "/nonexistent/k.pem"
	err := serve(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "tls") {
		t.Fatalf("%v", err)
	}
}

func TestHandshakeErrorsAreNotLoggedAsWarnings(t *testing.T) {
	var buf syncBuffer
	l := httpErrorLog(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	l.Print("http: TLS handshake error from 10.0.0.5:5000: remote error: tls: unknown certificate")
	if buf.String() != "" {
		t.Errorf("a browser rejecting the certificate is not a server warning: %s", buf.String())
	}
	l.Print("http: Accept error: too many open files")
	if !strings.Contains(buf.String(), "level=WARN") {
		t.Errorf("other http errors stay visible: %q", buf.String())
	}
}
