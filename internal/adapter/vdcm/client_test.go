package vdcm

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// fakeVDCM is a minimal TLS server that behaves like a vDCM REST agent.
type fakeVDCM struct {
	*httptest.Server
	mu          sync.Mutex
	logins      int
	token       string // token currently accepted
	issue       func(n int) string
	authStatus  int // status to answer authenticate with (default 200)
	requests    []string
	authHeaders []string
	handler     func(w http.ResponseWriter, r *http.Request) bool
}

func newFake(t *testing.T) *fakeVDCM {
	t.Helper()
	f := &fakeVDCM{authStatus: 200}
	f.issue = func(n int) string { return fmt.Sprintf("Bearer tok-%d", n) }
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if f.handler != nil && f.handler(w, r) {
			return
		}
		switch {
		case r.URL.Path == "/api/authenticate" && r.Method == http.MethodPost:
			if f.authStatus != 200 {
				w.WriteHeader(f.authStatus)
				return
			}
			f.mu.Lock()
			f.logins++
			f.token = f.issue(f.logins)
			tok := f.token
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"token": tok, "user": "guest", "group": "Rest guest"})
		case r.URL.Path == "/State":
			_, _ = w.Write([]byte(`{"appState":"Ready"}`))
		default:
			f.mu.Lock()
			want := f.token
			f.mu.Unlock()
			if f.authStatus != 404 && r.Header.Get("Authorization") != want {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeVDCM) cfg(t *testing.T) Config {
	t.Helper()
	u, _ := url.Parse(f.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	p, _ := strconv.Atoi(port)
	return Config{Host: host, Port: p, Login: "guest", Password: "guest", TLS: TLSInsecure,
		Backoff: time.Millisecond, RatePerSec: 1000, Burst: 1000}
}

func (f *fakeVDCM) client(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient(f.cfg(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func (f *fakeVDCM) fingerprint() string {
	sum := sha256.Sum256(f.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

func TestProbeNeedsNoAuth(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	st, err := c.Probe(context.Background())
	if err != nil || st.AppState != "Ready" {
		t.Fatalf("probe: %+v, %v", st, err)
	}
	if c.LoginCount() != 0 {
		t.Fatal("probe must not log in")
	}
	if got := f.authHeaders[0]; got != "" {
		t.Fatalf("probe sent Authorization %q", got)
	}
}

func TestLoginOnceAndReuseToken(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	for i := 0; i < 3; i++ {
		if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
			t.Fatal(err)
		}
	}
	if c.LoginCount() != 1 {
		t.Fatalf("logins = %d, want 1", c.LoginCount())
	}
}

func TestTokenWithPrefixIsSentUnchanged(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatal(err)
	}
	if got := f.authHeaders[len(f.authHeaders)-1]; got != "Bearer tok-1" {
		t.Fatalf("header = %q; a token that already has the prefix must be sent unchanged", got)
	}
}

func TestBareTokenGetsPrefix(t *testing.T) {
	f := newFake(t)
	f.issue = func(n int) string { return "abc" }
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/Sources" {
			if r.Header.Get("Authorization") != "Bearer abc" {
				w.WriteHeader(http.StatusUnauthorized)
				return true
			}
			_, _ = w.Write([]byte(`{}`))
			return true
		}
		return false
	}
	if _, err := f.client(t).Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatalf("bare token should be sent as 'Bearer abc': %v", err)
	}
}

func TestRelogsInOnceOn401(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatal(err)
	}
	// The device forgets the token (expiry on the device side).
	f.mu.Lock()
	f.token = "something-else"
	f.mu.Unlock()
	if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatalf("should recover with one re-login: %v", err)
	}
	if c.LoginCount() != 2 {
		t.Fatalf("logins = %d, want 2", c.LoginCount())
	}
}

func TestPersistent401IsAnAuthError(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/Sources" {
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		return false
	}
	c := f.client(t)
	_, err := c.Get(context.Background(), "/api/v2/Sources")
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
	if c.LoginCount() != 2 {
		t.Fatalf("logins = %d: exactly one retry is allowed", c.LoginCount())
	}
}

func TestWrongCredentials(t *testing.T) {
	f := newFake(t)
	f.authStatus = http.StatusUnauthorized
	_, err := f.client(t).Get(context.Background(), "/api/v2/Sources")
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
}

func TestAuthenticationDisabled(t *testing.T) {
	f := newFake(t)
	f.authStatus = http.StatusNotFound
	c := f.client(t)
	if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatalf("with authentication disabled the request should go out unauthenticated: %v", err)
	}
	if got := f.authHeaders[len(f.authHeaders)-1]; got != "" {
		t.Fatalf("Authorization = %q, want none", got)
	}
}

func TestBusyIsRetriedThenSucceeds(t *testing.T) {
	f := newFake(t)
	var n atomic.Int32
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/Sources" && n.Add(1) <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		return false
	}
	if _, err := f.client(t).Get(context.Background(), "/api/v2/Sources"); err != nil {
		t.Fatalf("two 429s then 200 should succeed: %v", err)
	}
}

func TestBusyGivesUp(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/Sources" {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}
	_, err := f.client(t).Get(context.Background(), "/api/v2/Sources")
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestStatusClassification(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{403, ErrForbidden}, {404, ErrNotSupported}, {410, ErrNotSupported}, {500, ErrEndpointFailed},
	} {
		f := newFake(t)
		st := tc.status
		f.handler = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/api/v2/X" {
				w.WriteHeader(st)
				return true
			}
			return false
		}
		_, err := f.client(t).Get(context.Background(), "/api/v2/X")
		var se *StatusError
		if !errors.Is(err, tc.want) || !errors.As(err, &se) || se.Status != tc.status {
			t.Errorf("status %d: err = %v, want %v", tc.status, err, tc.want)
		}
	}
}

func TestPinnedFingerprint(t *testing.T) {
	f := newFake(t)
	cfg := f.cfg(t)
	cfg.TLS, cfg.Fingerprint = TLSPinned, f.fingerprint()
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Probe(context.Background()); err != nil {
		t.Fatalf("matching pin must work: %v", err)
	}

	cfg.Fingerprint = hex.EncodeToString(make([]byte, 32))
	c2, _ := NewClient(cfg)
	if _, err := c2.Probe(context.Background()); !errors.Is(err, ErrTLS) {
		t.Fatalf("mismatching pin: err = %v, want ErrTLS", err)
	}
}

func TestPinnedAcceptsColonSeparatedFingerprint(t *testing.T) {
	f := newFake(t)
	cfg := f.cfg(t)
	fp := f.fingerprint()
	var colon string
	for i := 0; i < len(fp); i += 2 {
		if i > 0 {
			colon += ":"
		}
		colon += fp[i : i+2]
	}
	cfg.TLS, cfg.Fingerprint = TLSPinned, colon
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPinnedRejectsBadFingerprintConfig(t *testing.T) {
	cfg := Config{Host: "x", TLS: TLSPinned, Fingerprint: "nothex"}
	if _, err := NewClient(cfg); err == nil {
		t.Fatal("bad fingerprint must be rejected at construction")
	}
}

func TestVerifyModeRejectsSelfSigned(t *testing.T) {
	f := newFake(t)
	cfg := f.cfg(t)
	cfg.TLS = TLSVerify
	c, _ := NewClient(cfg)
	if _, err := c.Probe(context.Background()); !errors.Is(err, ErrTLS) {
		t.Fatalf("err = %v, want ErrTLS", err)
	}
}

func TestUnreachable(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	c, _ := NewClient(Config{Host: "127.0.0.1", Port: port, Login: "g", Password: "g", TLS: TLSInsecure, Backoff: time.Millisecond})
	if _, err := c.Probe(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

func TestOnlyReadRequestsArePermitted(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/v2/AlarmSettings/Xgress"},
		{http.MethodPatch, "/api/v2/AlarmSettings/Xgress"},
		{http.MethodDelete, "/api/authenticate"},
		{http.MethodPost, "/api/v2/Logs"},
		{http.MethodPost, "/api/v2/InputServices"},
		{http.MethodGet, "api/no-leading-slash"},
	} {
		if _, err := c.do(context.Background(), tc.method, tc.path, true); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("%s %s: err = %v, want ErrMethodNotAllowed", tc.method, tc.path, err)
		}
	}
	if len(f.requests) != 0 {
		t.Fatalf("forbidden requests reached the device: %v", f.requests)
	}
}

func TestEveryRequestOnTheWireIsGetOrLogin(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	ctx := context.Background()
	_, _ = c.Probe(ctx)
	_, _ = c.Get(ctx, "/api/v2/Sources")
	_, _ = c.Get(ctx, "/api/v2/Node/Status?openAlarms=FromLevel")
	for _, r := range f.requests {
		if r[:3] != "GET" && r != "POST /api/authenticate" {
			t.Errorf("unexpected request on the wire: %s", r)
		}
	}
}

func TestRateLimitIsEnforced(t *testing.T) {
	f := newFake(t)
	cfg := f.cfg(t)
	cfg.RatePerSec, cfg.Burst = 20, 1
	c, _ := NewClient(cfg)
	start := time.Now()
	for i := 0; i < 6; i++ { // login + 5 gets = 6 limiter tokens
		if _, err := c.Get(context.Background(), "/api/v2/Sources"); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 200*time.Millisecond {
		t.Fatalf("7 requests at 20/s burst 1 took only %v", el)
	}
}

func jwt(exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return "Bearer " + enc([]byte(`{"alg":"HS256"}`)) + "." + enc([]byte(fmt.Sprintf(`{"exp":%d}`, exp.Unix()))) + ".sig"
}

func TestTokenRefreshedAt80PercentOfJWTLifetime(t *testing.T) {
	start := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	fc := clock.NewFake(start)
	f := newFake(t)
	f.issue = func(n int) string { return jwt(fc.Now().Add(100 * time.Second)) }
	cfg := f.cfg(t)
	cfg.Clock = fc
	c, _ := NewClient(cfg)
	ctx := context.Background()

	if _, err := c.Get(ctx, "/api/v2/Sources"); err != nil {
		t.Fatal(err)
	}
	fc.Advance(79 * time.Second)
	if _, err := c.Get(ctx, "/api/v2/Sources"); err != nil {
		t.Fatal(err)
	}
	if c.LoginCount() != 1 {
		t.Fatalf("logins = %d at 79s, want 1", c.LoginCount())
	}
	fc.Advance(2 * time.Second) // 81s: past 80 % of 100s
	if _, err := c.Get(ctx, "/api/v2/Sources"); err != nil {
		t.Fatal(err)
	}
	if c.LoginCount() != 2 {
		t.Fatalf("logins = %d at 81s, want 2", c.LoginCount())
	}
}

func TestOpaqueTokenAssumesTenMinutes(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC))
	f := newFake(t)
	cfg := f.cfg(t)
	cfg.Clock = fc
	c, _ := NewClient(cfg)
	ctx := context.Background()
	_, _ = c.Get(ctx, "/api/v2/Sources")
	fc.Advance(7*time.Minute + 59*time.Second) // under 80 % of 10 min = 8 min
	_, _ = c.Get(ctx, "/api/v2/Sources")
	if c.LoginCount() != 1 {
		t.Fatalf("logins = %d before 8 min, want 1", c.LoginCount())
	}
	fc.Advance(2 * time.Second)
	_, _ = c.Get(ctx, "/api/v2/Sources")
	if c.LoginCount() != 2 {
		t.Fatalf("logins = %d after 8 min, want 2", c.LoginCount())
	}
}

func TestConcurrentCallsShareOneLogin(t *testing.T) {
	f := newFake(t)
	c := f.client(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.Get(context.Background(), "/api/v2/Sources")
		}()
	}
	wg.Wait()
	if c.LoginCount() != 1 {
		t.Fatalf("logins = %d, want 1", c.LoginCount())
	}
}

func TestCertificateFingerprint(t *testing.T) {
	f := newFake(t)
	cfg := f.cfg(t)
	got, err := CertificateFingerprint(context.Background(), cfg.Host, cfg.Port, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got != f.fingerprint() {
		t.Fatalf("fingerprint %s != %s", got, f.fingerprint())
	}
}

func TestPasswordNeverInRequestLogOrErrors(t *testing.T) {
	f := newFake(t)
	f.authStatus = http.StatusUnauthorized
	cfg := f.cfg(t)
	cfg.Password = "s3cr3t-pass"
	c, _ := NewClient(cfg)
	_, err := c.Get(context.Background(), "/api/v2/Sources")
	if err == nil || strings.Contains(err.Error(), "s3cr3t-pass") {
		t.Fatalf("error must not contain the password: %v", err)
	}
}
