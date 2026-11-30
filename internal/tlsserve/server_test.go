package tlsserve

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// testServer runs an http.Server behind a SniffListener on a random loopback port with a real auto-mode manager.
type testServer struct {
	mgr   *Manager
	addr  string
	port  string
	roots *x509.CertPool
	srv   *http.Server
}

func newTestServer(t *testing.T, hosts ...string) *testServer {
	t.Helper()
	mgr, err := New(Config{Mode: ModeAuto, Dir: t.TempDir(), Hosts: hosts, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "proto=%s tls=%v host=%s path=%s", r.Proto, r.TLS != nil, r.Host, r.URL.RequestURI())
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
	Mount(mux, mgr)
	srv := &http.Server{ErrorLog: stdlog.New(io.Discard, "", 0), Handler: Gate(mux, PlainPaths(true)), ReadHeaderTimeout: 5 * time.Second, TLSConfig: mgr.TLSConfig()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(NewSniffListener(ln, srv.TLSConfig))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	roots := x509.NewCertPool()
	p, _, _ := mgr.CA()
	roots.AppendCertsFromPEM(p)
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return &testServer{mgr: mgr, addr: ln.Addr().String(), port: port, roots: roots, srv: srv}
}

func (s *testServer) client(cfg *tls.Config, redirect bool) *http.Client {
	if cfg == nil {
		cfg = &tls.Config{RootCAs: s.roots}
	}
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: true}, Timeout: 5 * time.Second}
	if !redirect {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return c
}

func get(t *testing.T, c *http.Client, method, u string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, u, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, u, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestHandshakeTrustingOnlyTheGeneratedCA(t *testing.T) {
	s := newTestServer(t, "192.0.2.105", "monitor.example.net")
	for _, tc := range []struct {
		name       string
		min, max   uint16
		serverName string
	}{
		{"TLS 1.2 by IP address", tls.VersionTLS12, tls.VersionTLS12, "127.0.0.1"},
		{"TLS 1.3 by IP address", tls.VersionTLS13, tls.VersionTLS13, "127.0.0.1"},
		{"TLS 1.3 by IPv6 loopback", tls.VersionTLS13, tls.VersionTLS13, "::1"},
		{"TLS 1.3 by a listed DNS name", tls.VersionTLS13, tls.VersionTLS13, "monitor.example.net"},
		{"TLS 1.2 by localhost", tls.VersionTLS12, tls.VersionTLS12, "localhost"},
		{"the listed host address, as a browser verifies it", tls.VersionTLS12, tls.VersionTLS13, "192.0.2.105"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := tls.Dial("tcp", s.addr, &tls.Config{RootCAs: s.roots, ServerName: tc.serverName, MinVersion: tc.min, MaxVersion: tc.max, NextProtos: []string{"h2", "http/1.1"}})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			st := conn.ConnectionState()
			if st.Version < tc.min || st.Version > tc.max {
				t.Errorf("version %x", st.Version)
			}
			if st.NegotiatedProtocol != "h2" {
				t.Errorf("ALPN %q, want h2", st.NegotiatedProtocol)
			}
			if st.Version == tls.VersionTLS12 {
				ok := false
				for _, c := range s.mgr.TLSConfig().CipherSuites {
					ok = ok || c == st.CipherSuite
				}
				if !ok {
					t.Errorf("TLS 1.2 suite %s is not in the allowed list", tls.CipherSuiteName(st.CipherSuite))
				}
			}
			if len(st.PeerCertificates) != 1 || st.PeerCertificates[0].IsCA {
				t.Errorf("the server sends its leaf only: %d", len(st.PeerCertificates))
			}
		})
	}
}

func TestHandshakeRefusals(t *testing.T) {
	s := newTestServer(t, "192.0.2.105")
	dial := func(cfg *tls.Config) error {
		d := &net.Dialer{Timeout: 3 * time.Second}
		conn, err := tls.DialWithDialer(d, "tcp", s.addr, cfg)
		if err == nil {
			conn.Close()
		}
		return err
	}
	if err := dial(&tls.Config{RootCAs: s.roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}); err == nil {
		t.Error("a client limited to TLS 1.1 was served")
	}
	if err := dial(&tls.Config{RootCAs: s.roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10}); err == nil {
		t.Error("a client limited to TLS 1.0 was served")
	}
	// A CBC-only TLS 1.2 client has no suite in common.
	if err := dial(&tls.Config{RootCAs: s.roots, ServerName: "127.0.0.1", MaxVersion: tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA}}); err == nil {
		t.Error("CBC suites were accepted")
	}
	// Without trusting the CA the verification fails: that is the browser warning.
	if err := dial(&tls.Config{ServerName: "127.0.0.1"}); err == nil {
		t.Error("a client that does not trust the CA verified the certificate")
	}
	// A name that is not in the certificate fails, though the CA is trusted.
	if err := dial(&tls.Config{RootCAs: s.roots, ServerName: "10.9.9.9"}); err == nil || !strings.Contains(err.Error(), "10.9.9.9") {
		t.Errorf("a wrong address: %v", err)
	}
	// Another installation's CA does not validate this server.
	other := newTestServer(t)
	if err := dial(&tls.Config{RootCAs: other.roots, ServerName: "127.0.0.1"}); err == nil {
		t.Error("the CA of another installation was accepted")
	}
}

func TestHTTPSRequestsUseHTTP2AndKnowTheyAreTLS(t *testing.T) {
	s := newTestServer(t)
	resp, body := get(t, s.client(nil, false), "GET", "https://127.0.0.1:"+s.port+"/api/v1/x?y=1")
	if resp.ProtoMajor != 2 || resp.TLS == nil {
		t.Fatalf("proto %s", resp.Proto)
	}
	if !strings.Contains(body, "tls=true") || !strings.Contains(body, "path=/api/v1/x?y=1") {
		t.Fatalf("%s", body)
	}
	// HTTP/1.1 still works for clients that offer nothing else.
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: s.roots}, ForceAttemptHTTP2: false, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}}}
	resp, _ = get(t, c, "GET", "https://127.0.0.1:"+s.port+"/")
	if resp.ProtoMajor != 1 {
		t.Fatalf("proto %s", resp.Proto)
	}
}

func TestPlainHTTPOnTheHTTPSPortIsRedirected(t *testing.T) {
	s := newTestServer(t)
	c := s.client(nil, false)
	resp, _ := get(t, c, "GET", "http://127.0.0.1:"+s.port+"/services/abc?tab=path")
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "https://127.0.0.1:"+s.port+"/services/abc?tab=path" {
		t.Fatalf("Location %q", loc)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("a redirect that browsers keep would survive switching TLS off")
	}
	// Following the redirect reaches the page over HTTPS.
	resp, body := get(t, s.client(nil, true), "GET", "http://127.0.0.1:"+s.port+"/services/abc")
	if resp.StatusCode != 200 || !strings.Contains(body, "tls=true") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// HEAD is redirected too, without a body.
	resp, body = get(t, c, "HEAD", "http://127.0.0.1:"+s.port+"/")
	if resp.StatusCode != http.StatusTemporaryRedirect || body != "" {
		t.Fatalf("HEAD: %d %q", resp.StatusCode, body)
	}
	// A POST (a sign-in over plain HTTP) is refused, not redirected: the browser must not resend the body.
	req, _ := http.NewRequest("POST", "http://127.0.0.1:"+s.port+"/api/v1/auth/login", strings.NewReader(`{}`))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" || !strings.Contains(string(b), "https://127.0.0.1:"+s.port) {
		t.Fatalf("POST: %d %s", resp.StatusCode, b)
	}
}

func TestPlainRedirectCannotBeAimedElsewhere(t *testing.T) {
	s := newTestServer(t)
	for _, host := range []string{"evil.com/\r\nX: y", "a b", "x@evil.example", "x/evil", ""} {
		conn, err := net.Dial("tcp", s.addr)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", strings.ReplaceAll(host, "\r\n", ""))
		b, _ := io.ReadAll(conn)
		conn.Close()
		if strings.Contains(string(b), "Location:") && strings.Contains(string(b), "evil") {
			t.Errorf("Host %q produced a redirect: %s", host, b)
		}
	}
}

func TestPlainSideServesTheProbesAndTrustPages(t *testing.T) {
	s := newTestServer(t)
	c := s.client(nil, false)
	base := "http://127.0.0.1:" + s.port
	resp, body := get(t, c, "GET", base+"/readyz")
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("readyz over plain HTTP (the container health check): %d %s", resp.StatusCode, body)
	}
	for path, ctype := range map[string]string{
		"/tls":                 "text/html",
		"/tls/ca.crt":          "application/x-x509-ca-cert",
		"/tls/ca.cer":          "application/x-x509-ca-cert",
		"/tls/ca.mobileconfig": "application/x-apple-aspen-config",
	} {
		resp, _ := get(t, c, "GET", base+path)
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), ctype) {
			t.Errorf("%s over plain HTTP: %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	// Everything else, including paths that merely start like them, is redirected.
	for _, p := range []string{"/", "/api/v1/vdcms", "/tls-evil", "/readyz/x", "/metrics"} {
		if resp, _ := get(t, c, "GET", base+p); resp.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	// And the same pages work over HTTPS.
	resp, _ = get(t, s.client(nil, false), "GET", "https://127.0.0.1:"+s.port+"/tls/ca.crt")
	if resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
}

func TestASilentConnectionDoesNotBlockOthers(t *testing.T) {
	s := newTestServer(t)
	idle, err := net.Dial("tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	partial, _ := net.Dial("tcp", s.addr)
	defer partial.Close()
	partial.Write([]byte{0x16, 0x03}) // the start of a TLS record, then silence
	resp, _ := get(t, s.client(nil, false), "GET", "https://127.0.0.1:"+s.port+"/")
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
}

func TestShutdownClosesTheListener(t *testing.T) {
	s := newTestServer(t)
	get(t, s.client(nil, false), "GET", "https://127.0.0.1:"+s.port+"/") // the server is serving
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", s.addr, 200*time.Millisecond)
		if err != nil {
			return
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("still accepting")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGateLeavesTLSRequestsAlone(t *testing.T) {
	called := false
	h := Gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }), PlainPaths(false))
	req, _ := http.NewRequest("GET", "https://x/", nil)
	req.TLS = &tls.ConnectionState{}
	h.ServeHTTP(&discard{}, req)
	if !called {
		t.Fatal("TLS request was gated")
	}
	if PlainPaths(false)("/tls") || PlainPaths(false)("/tls/ca.crt") {
		t.Fatal("without a generated CA the trust paths are not served over plain HTTP")
	}
}

type discard struct{ h http.Header }

func (d *discard) Header() http.Header {
	if d.h == nil {
		d.h = http.Header{}
	}
	return d.h
}
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(int)             {}
