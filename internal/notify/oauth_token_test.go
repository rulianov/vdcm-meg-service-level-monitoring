package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	gtTenant = "11111111-2222-3333-4444-555555555555"
	gtClient = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	gtSecret = "S3cr3t~value-with+odd/chars=="
)

var gtBase = time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)

// gtClock is a hand-advanced clock shared by the code under test.
type gtClock struct {
	mu sync.Mutex
	t  time.Time
}

func newGTClock() *gtClock { return &gtClock{t: gtBase} }

func (c *gtClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *gtClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeIdP is a token endpoint. serve is called with the 1-based request number; nil answers a fresh token with an hour of life.
type fakeIdP struct {
	srv   *httptest.Server
	n     atomic.Int32
	mu    sync.Mutex
	forms []url.Values
	paths []string
	ctype []string
	serve func(w http.ResponseWriter, r *http.Request, n int)
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	p := &fakeIdP{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(p.n.Add(1))
		_ = r.ParseForm()
		p.mu.Lock()
		p.forms = append(p.forms, r.PostForm)
		p.paths = append(p.paths, r.URL.Path)
		p.ctype = append(p.ctype, r.Header.Get("Content-Type"))
		serve := p.serve
		p.mu.Unlock()
		if serve != nil {
			serve(w, r, n)
			return
		}
		idpToken(w, fmt.Sprintf("tok-%d", n), 3600)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func idpToken(w http.ResponseWriter, tok string, expires int) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"token_type":"Bearer","expires_in":%d,"ext_expires_in":%d,"access_token":%q}`, expires, expires, tok)
}

func idpError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":%q,"error_description":%q,"error_codes":[0]}`, code, desc)
}

func (p *fakeIdP) requests() int { return int(p.n.Load()) }

// gtSource builds a token source against the fake IdP with its own cache and clock.
func gtSource(p *fakeIdP, clk *gtClock, secret string) (*tokenSource, *secretScrubber) {
	sc := &secretScrubber{}
	return newTokenSource(devGuard.HTTPClient(5*time.Second), p.srv.URL, "graph.microsoft.com", "global", gtTenant, gtClient, secret, &tokenCache{}, clk.now, sc), sc
}

func TestTokenRequestShape(t *testing.T) {
	p := newFakeIdP(t)
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	tok, cached, err := ts.Token(context.Background())
	if err != nil || tok != "tok-1" || cached {
		t.Fatalf("Token = %q cached=%v err=%v", tok, cached, err)
	}
	if p.paths[0] != "/"+gtTenant+"/oauth2/v2.0/token" || p.ctype[0] != "application/x-www-form-urlencoded" {
		t.Errorf("path %q, content type %q", p.paths[0], p.ctype[0])
	}
	f := p.forms[0]
	if f.Get("grant_type") != "client_credentials" || f.Get("client_id") != gtClient || f.Get("client_secret") != gtSecret ||
		f.Get("scope") != "https://graph.microsoft.com/.default" {
		t.Errorf("form = %v", f)
	}
}

func TestTokenCacheHitRefreshAndExpiry(t *testing.T) {
	p := newFakeIdP(t)
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	ctx := context.Background()

	tok1, cached, _ := ts.Token(ctx)
	if cached || tok1 != "tok-1" {
		t.Fatalf("first: %q %v", tok1, cached)
	}
	clk.advance(54 * time.Minute) // an hour minus the 5 minute margin is 55 minutes
	if tok, cached, _ := ts.Token(ctx); !cached || tok != tok1 || p.requests() != 1 {
		t.Fatalf("at 54 min: token %q cached=%v requests=%d, want the cached one", tok, cached, p.requests())
	}
	clk.advance(2 * time.Minute) // 56 minutes: inside the margin
	tok2, cached, _ := ts.Token(ctx)
	if cached || tok2 != "tok-2" || p.requests() != 2 {
		t.Fatalf("at 56 min: token %q cached=%v requests=%d, want a refresh", tok2, cached, p.requests())
	}
	// Drop removes only the token that was refused; a stale drop does not discard the fresh one.
	ts.Drop(tok1)
	if tok, cached, _ := ts.Token(ctx); !cached || tok != tok2 {
		t.Fatalf("a stale Drop discarded the fresh token: %q %v", tok, cached)
	}
	ts.Drop(tok2)
	if tok, cached, _ := ts.Token(ctx); cached || tok != "tok-3" {
		t.Fatalf("after Drop: %q %v, want a new token", tok, cached)
	}
}

func TestTokenShortLifetime(t *testing.T) {
	for _, tc := range []struct {
		expires        int
		stillUsedAt    time.Duration
		refreshedAfter time.Duration
	}{
		{120, 59 * time.Second, 61 * time.Second},    // life = max(120 s - 5 min, 60 s) = 60 s
		{3600, 54 * time.Minute, 56 * time.Minute},   // life = 55 min
		{30, 14 * time.Second, 16 * time.Second},     // never cached past its own expiry: half of it
		{0, 59 * time.Second, 61 * time.Second},      // no expires_in: a minute
		{86400 * 30, 23 * time.Hour, 25 * time.Hour}, // implausible values are capped to a day
	} {
		p := newFakeIdP(t)
		p.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
			if tc.expires == 0 {
				fmt.Fprintf(w, `{"token_type":"Bearer","access_token":"tok-%d"}`, n)
				return
			}
			idpToken(w, fmt.Sprintf("tok-%d", n), tc.expires)
		}
		clk := newGTClock()
		ts, _ := gtSource(p, clk, gtSecret)
		ts.Token(context.Background())
		clk.advance(tc.stillUsedAt)
		if _, cached, _ := ts.Token(context.Background()); !cached {
			t.Errorf("expires_in %d: refreshed too early (at %s)", tc.expires, tc.stillUsedAt)
		}
		clk.advance(tc.refreshedAfter - tc.stillUsedAt)
		if _, cached, _ := ts.Token(context.Background()); cached {
			t.Errorf("expires_in %d: still cached at %s", tc.expires, tc.refreshedAfter)
		}
	}
}

func TestTokenExpiresInAsString(t *testing.T) {
	p := newFakeIdP(t)
	p.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		fmt.Fprintf(w, `{"token_type":"bearer","expires_in":"3599","access_token":"tok-%d"}`, n)
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	ts.Token(context.Background())
	clk.advance(30 * time.Minute)
	if _, cached, _ := ts.Token(context.Background()); !cached {
		t.Error("a string expires_in was not understood")
	}
}

func TestTokenConcurrentCallersShareOneRequest(t *testing.T) {
	p := newFakeIdP(t)
	release := make(chan struct{})
	p.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		<-release
		idpToken(w, fmt.Sprintf("tok-%d", n), 3600)
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	var wg sync.WaitGroup
	toks := make([]string, 24)
	for i := range toks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tok, _, err := ts.Token(context.Background())
			if err != nil {
				t.Error(err)
			}
			toks[i] = tok
		}(i)
	}
	time.Sleep(100 * time.Millisecond) // let them all queue behind the one in flight
	close(release)
	wg.Wait()
	if p.requests() != 1 {
		t.Fatalf("%d token requests for 24 concurrent callers, want 1", p.requests())
	}
	for _, tok := range toks {
		if tok != "tok-1" {
			t.Fatalf("tokens = %v", toks)
		}
	}
}

func TestTokenConcurrentMixedWithDropIsRaceFree(t *testing.T) {
	p := newFakeIdP(t)
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				tok, _, err := ts.Token(context.Background())
				if err != nil || tok == "" {
					t.Error("no token", err)
					return
				}
				if (i+j)%7 == 0 {
					ts.Drop(tok)
				}
				if (i+j)%11 == 0 {
					clk.advance(time.Minute)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestTokenFollowersRetryWhenTheFetcherIsCancelled(t *testing.T) {
	p := newFakeIdP(t)
	started := make(chan struct{})
	p.serve = func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 1 {
			close(started)
			<-r.Context().Done() // the first request hangs until its client gives up
			return
		}
		idpToken(w, fmt.Sprintf("tok-%d", n), 3600)
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	ctx1, cancel1 := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() { _, _, err := ts.Token(ctx1); leaderErr <- err }()
	<-started
	followerTok := make(chan string, 1)
	go func() { tok, _, _ := ts.Token(context.Background()); followerTok <- tok }()
	time.Sleep(50 * time.Millisecond)
	cancel1()
	if err := <-leaderErr; err == nil {
		t.Fatal("the cancelled caller got a token")
	}
	select {
	case tok := <-followerTok:
		if tok != "tok-2" {
			t.Fatalf("follower token = %q", tok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the follower stayed blocked behind a cancelled fetch")
	}
}

func TestTokenChangedCredentialsMissTheCache(t *testing.T) {
	p := newFakeIdP(t)
	clk := newGTClock()
	cache := &tokenCache{}
	mk := func(tenant, secret string) *tokenSource {
		return newTokenSource(devGuard.HTTPClient(5*time.Second), p.srv.URL, "graph.microsoft.com", "global", tenant, gtClient, secret, cache, clk.now, &secretScrubber{})
	}
	a := mk(gtTenant, "secret-one")
	a.Token(context.Background())
	if _, cached, _ := mk(gtTenant, "secret-one").Token(context.Background()); !cached {
		t.Error("a second source with the same credentials missed the shared cache")
	}
	if _, cached, _ := mk(gtTenant, "secret-two").Token(context.Background()); cached {
		t.Error("a changed secret hit the old token")
	}
	if _, cached, _ := mk("other.example.com", "secret-one").Token(context.Background()); cached {
		t.Error("a changed tenant hit the old token")
	}
	if p.requests() != 3 {
		t.Errorf("requests = %d, want 3", p.requests())
	}
	// The key holds a hash, not the secret.
	for k := range cache.m {
		if strings.Contains(k, "secret-one") || strings.Contains(k, "secret-two") {
			t.Errorf("cache key %q contains a secret", k)
		}
	}
}

func TestTokenPermanentRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, code, desc, hint string
		status                 int
	}{
		{"wrong secret", "invalid_client", "AADSTS7000215: Invalid client secret provided. Trace ID: x Correlation ID: y", "The client secret is wrong or has expired", 401},
		{"expired secret", "invalid_client", "AADSTS7000222: The provided client secret keys are expired.", "The client secret is wrong or has expired", 401},
		{"unknown tenant", "invalid_request", "AADSTS90002: Tenant 'x' not found.", "Microsoft does not know this tenant ID", 400},
		{"bad tenant text", "invalid_request", "AADSTS900023: Specified tenant identifier 'x' is neither a valid DNS name", "Microsoft does not know this tenant ID", 400},
		{"unknown application", "unauthorized_client", "AADSTS700016: Application with identifier 'x' was not found in the directory", "No application with this client ID exists", 400},
		{"invalid_client without a code", "invalid_client", "something else", "The client ID or the client secret is wrong", 401},
		{"unauthorized_client", "unauthorized_client", "not allowed", "may not sign in with a client secret", 400},
		{"other 400", "invalid_scope", "AADSTS70011: scope", "Check the tenant ID", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeIdP(t)
			p.serve = func(w http.ResponseWriter, _ *http.Request, _ int) { idpError(w, tc.status, tc.code, tc.desc) }
			clk := newGTClock()
			ts, _ := gtSource(p, clk, gtSecret)
			_, _, err := ts.Token(context.Background())
			var te *transportError
			if !errors.As(err, &te) || !te.permanent {
				t.Fatalf("err = %v, want a permanent transportError", err)
			}
			if !strings.Contains(err.Error(), tc.hint) {
				t.Errorf("no hint %q in %q", tc.hint, err.Error())
			}
			if !strings.Contains(err.Error(), "Microsoft said: ") || !strings.Contains(err.Error(), tc.code) {
				t.Errorf("the server's own text is missing: %q", err.Error())
			}
			// A permanent refusal is not cached: the next send asks again (the operator may have fixed the secret).
			ts.Token(context.Background())
			if p.requests() != 2 {
				t.Errorf("requests = %d, a failure must not be cached", p.requests())
			}
		})
	}
}

func TestTokenRetryableFailures(t *testing.T) {
	clk := newGTClock()
	for _, tc := range []struct {
		name       string
		status     int
		retryAfter string
		want       time.Duration
	}{
		{"500", 500, "", 0},
		{"503 with seconds", 503, "17", 17 * time.Second},
		{"429 with seconds", 429, "120", 2 * time.Minute},
		{"429 with a date", 429, gtBase.Add(90 * time.Second).UTC().Format(http.TimeFormat), 90 * time.Second},
		{"429 absurd value is capped", 429, "999999", 15 * time.Minute},
		{"429 negative is ignored", 429, "-5", 0},
		{"408", 408, "", 0},
		{"unlisted 403 is retried", 403, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeIdP(t)
			p.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "temporarily unavailable")
			}
			ts, _ := gtSource(p, clk, gtSecret)
			_, _, err := ts.Token(context.Background())
			var te *transportError
			if err == nil || !errors.As(err, &te) || te.permanent {
				t.Fatalf("err = %v, want a retryable transportError", err)
			}
			if te.retryAfter != tc.want {
				t.Errorf("retryAfter = %s, want %s", te.retryAfter, tc.want)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", tc.status)) {
				t.Errorf("status missing: %q", err.Error())
			}
		})
	}
}

func TestTokenNetworkErrorIsRetryable(t *testing.T) {
	p := newFakeIdP(t)
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	p.srv.Close()
	_, _, err := ts.Token(context.Background())
	if err == nil || IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
	var te *transportError
	if errors.As(err, &te) && te.permanent {
		t.Fatal("a network error was classified as permanent")
	}
	if strings.Contains(err.Error(), gtSecret) {
		t.Fatal("the secret is in the error")
	}
}

func TestTokenBadSuccessBodiesAreRetryable(t *testing.T) {
	for name, body := range map[string]string{
		"no token":          `{"token_type":"Bearer","expires_in":3600}`,
		"not json":          `<html>captive portal</html>`,
		"wrong token type":  `{"token_type":"MAC","expires_in":3600,"access_token":"x-token-1234"}`,
		"empty token value": `{"token_type":"Bearer","expires_in":3600,"access_token":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := newFakeIdP(t)
			p.serve = func(w http.ResponseWriter, _ *http.Request, _ int) { fmt.Fprint(w, body) }
			clk := newGTClock()
			ts, _ := gtSource(p, clk, gtSecret)
			_, _, err := ts.Token(context.Background())
			var te *transportError
			if err == nil || !errors.As(err, &te) || te.permanent {
				t.Fatalf("err = %v, want retryable", err)
			}
		})
	}
}

func TestTokenEndpointEchoesSecretsAndTheyAreScrubbed(t *testing.T) {
	p := newFakeIdP(t)
	p.serve = func(w http.ResponseWriter, r *http.Request, _ int) {
		// A hostile or careless server that repeats the whole request, raw and form-encoded, in its answer.
		raw := r.PostForm.Get("client_secret")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		fmt.Fprintf(w, `{"error":"invalid_client","error_description":"bad secret %s and form %s and body client_secret=%s"}`,
			raw, url.QueryEscape(raw), url.QueryEscape(raw))
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	_, _, err := ts.Token(context.Background())
	if err == nil {
		t.Fatal("no error")
	}
	for _, leak := range []string{gtSecret, url.QueryEscape(gtSecret), url.PathEscape(gtSecret)} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks %q: %s", leak, err.Error())
		}
	}
	if !strings.Contains(err.Error(), "***") {
		t.Errorf("expected the scrubbed marker in %q", err.Error())
	}
}

func TestTokenResponseBodyIsLimited(t *testing.T) {
	p := newFakeIdP(t)
	var served atomic.Int64
	p.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(500)
		chunk := strings.Repeat("x", 1024)
		for i := 0; i < 4096; i++ { // 4 MB
			n, err := fmt.Fprint(w, chunk)
			served.Add(int64(n))
			if err != nil {
				return
			}
		}
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	_, _, err := ts.Token(context.Background())
	if err == nil {
		t.Fatal("no error")
	}
	if len(err.Error()) > maxErrorText+300 {
		t.Errorf("error text is %d bytes, want at most about 4 KB", len(err.Error()))
	}
}

func TestTokenErrorBodyIsOneLine(t *testing.T) {
	p := newFakeIdP(t)
	p.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(502)
		fmt.Fprint(w, "line one\r\nline two\n\n\tline three")
	}
	clk := newGTClock()
	ts, _ := gtSource(p, clk, gtSecret)
	_, _, err := ts.Token(context.Background())
	if strings.ContainsAny(err.Error(), "\r\n\t") || !strings.Contains(err.Error(), "line one line two line three") {
		t.Errorf("error = %q", err.Error())
	}
}

func TestTokenRedirectIsRefusedAndTheSecretNotForwarded(t *testing.T) {
	var hits atomic.Int32
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = r.ParseForm()
		if r.PostForm.Get("client_secret") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()
	p := newFakeIdP(t)
	p.serve = func(w http.ResponseWriter, r *http.Request, _ int) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect) // 307 keeps the method and the body
	}
	clk := newGTClock()
	// A plain client follows redirects; the token source must refuse them whatever the client says.
	sc := &secretScrubber{}
	ts := newTokenSource(&http.Client{Timeout: 5 * time.Second}, p.srv.URL, "graph.microsoft.com", "global", gtTenant, gtClient, gtSecret, &tokenCache{}, clk.now, sc)
	_, _, err := ts.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err = %v, want a refused redirect", err)
	}
	if hits.Load() != 0 || leaked.Load() {
		t.Fatalf("the redirect target was contacted (hits %d, secret leaked %v)", hits.Load(), leaked.Load())
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := gtBase
	for in, want := range map[string]time.Duration{
		"":       0,
		"0":      0,
		"7":      7 * time.Second,
		" 30 ":   30 * time.Second,
		"junk":   0,
		"1.5":    0,
		"100000": 15 * time.Minute,
		now.Add(-time.Minute).Format(http.TimeFormat):     0,
		now.Add(45 * time.Second).Format(http.TimeFormat): 45 * time.Second,
		now.Add(48 * time.Hour).Format(http.TimeFormat):   15 * time.Minute,
	} {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %s, want %s", in, got, want)
		}
	}
}
