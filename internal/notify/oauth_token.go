package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OAuth 2.0 client-credentials token source for Microsoft Entra (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 4.2, 8.1, 8.2, 8.4, 8.7).
//
// Clock (8.7): a client-secret credential does not depend on this host's clock. The request carries no timestamp or signature
// and the token's lifetime is relative (expires_in), measured here with the monotonic clock of time.Now. A wrong clock therefore
// cannot make the token endpoint refuse the secret; it can only make the Date header and the relative ages of a message wrong.
// A certificate credential (signed JWT assertion with nbf/exp) would be clock-sensitive to about plus or minus five minutes;
// it is not part of this work package.

const (
	// tokenRefreshMargin is how long before its real expiry a cached token stops being used.
	tokenRefreshMargin = 5 * time.Minute
	// tokenMinLife is the least time a fetched token is cached for (design: expires_in minus 5 minutes, at least 60 s).
	tokenMinLife = 60 * time.Second
	// maxResponseBytes limits what is read of any response body from the token or Graph endpoint.
	maxResponseBytes = 64 << 10
	// maxErrorText limits the server text kept in an error (4 KB, one line).
	maxErrorText = 4 << 10
	// maxServerWait bounds a Retry-After value taken from the server (a hostile or broken server must not park a delivery).
	maxServerWait = 15 * time.Minute
	// tokenCacheMax bounds the process-wide cache; each entry is one channel's credentials.
	tokenCacheMax = 256
)

// transportError is a failed exchange with a Microsoft endpoint, classified for the engine (8.1). Its text never holds a secret
// or a token: it is scrubbed where it is made.
type transportError struct {
	msg        string
	permanent  bool
	retryAfter time.Duration
}

func (e *transportError) Error() string { return e.msg }

// secretScrubber removes secret values (the client secret, the access tokens) from text. It also removes their URL-encoded
// form, which is how a server that echoes the request body would show a secret.
type secretScrubber struct {
	mu   sync.Mutex
	vals []string
}

func (s *secretScrubber) add(vals ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range vals {
		if v == "" {
			continue
		}
		s.vals = append(s.vals, v)
		if q := url.QueryEscape(v); q != v {
			s.vals = append(s.vals, q)
		}
		if q := url.PathEscape(v); q != v {
			s.vals = append(s.vals, q)
		}
	}
}

func (s *secretScrubber) scrub(text string) string {
	s.mu.Lock()
	vals := append([]string(nil), s.vals...)
	s.mu.Unlock()
	for _, v := range vals {
		text = strings.ReplaceAll(text, v, "***")
	}
	return text
}

// oneLineMax collapses all white space (and so every line break) to single spaces and cuts the text to max bytes.
func oneLineMax(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "") + "..."
	}
	return s
}

// parseRetryAfter reads a Retry-After header: delta-seconds or an HTTP date. Zero when absent, malformed or in the past;
// never more than maxServerWait.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > int64(maxServerWait/time.Second) {
			return maxServerWait
		}
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
		if d <= 0 {
			return 0
		}
	} else {
		return 0
	}
	if d > maxServerWait {
		d = maxServerWait
	}
	return d
}

// readBody reads at most maxResponseBytes of a response.
func readBody(resp *http.Response) []byte {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	return b
}

// noRedirectClient returns a copy of hc that never follows a redirect: a 307 or 308 would re-send the request body, which for
// the token endpoint holds the client secret, to whatever host answered.
func noRedirectClient(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// tokenCache keeps access tokens for the whole process. The dispatcher builds a new sender for every send, so a cache inside
// the sender would never be hit. One refresh at a time per key: concurrent senders wait for the one in flight.
type tokenCache struct {
	mu sync.Mutex
	m  map[string]*tokenEntry
}

type tokenEntry struct {
	token   string
	expires time.Time // monotonic when made from time.Now
	flight  *tokenFlight
}

type tokenFlight struct {
	done  chan struct{}
	token string
	life  time.Duration
	err   error
}

// sharedTokens is the process-wide cache used by every Graph sender built by Factory.New.
var sharedTokens = &tokenCache{}

// get returns a valid cached token, or fetches one (once, however many callers ask at the same time). fetch returns the token
// and how long it may be cached.
func (c *tokenCache) get(ctx context.Context, key string, now func() time.Time, fetch func(context.Context) (string, time.Duration, error)) (tok string, cached bool, err error) {
	for {
		c.mu.Lock()
		if c.m == nil {
			c.m = map[string]*tokenEntry{}
		}
		e := c.m[key]
		if e != nil && e.token != "" && now().Before(e.expires) {
			t := e.token
			c.mu.Unlock()
			return t, true, nil
		}
		if e != nil && e.flight != nil {
			f := e.flight
			c.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return "", false, ctx.Err()
			}
			if f.err == nil {
				return f.token, false, nil
			}
			// The one that fetched was cancelled or ran out of time; this caller may still have time left, so it tries itself.
			if (errors.Is(f.err, context.Canceled) || errors.Is(f.err, context.DeadlineExceeded)) && ctx.Err() == nil {
				continue
			}
			return "", false, f.err
		}
		if e == nil {
			c.pruneLocked(now())
			e = &tokenEntry{}
			c.m[key] = e
		}
		f := &tokenFlight{done: make(chan struct{})}
		e.flight = f
		c.mu.Unlock()

		t, life, ferr := fetch(ctx)

		c.mu.Lock()
		f.token, f.life, f.err = t, life, ferr
		e.flight = nil
		if ferr == nil {
			e.token, e.expires = t, now().Add(life)
		} else {
			e.token = ""
		}
		close(f.done)
		c.mu.Unlock()
		return t, false, ferr
	}
}

// drop forgets tok, if it is still the cached token of key (another sender may have fetched a newer one in the meantime).
func (c *tokenCache) drop(key, tok string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[key]; e != nil && e.token == tok {
		e.token = ""
	}
}

func (c *tokenCache) pruneLocked(now time.Time) {
	if len(c.m) < tokenCacheMax {
		return
	}
	for k, e := range c.m {
		if e.flight == nil && !now.Before(e.expires) {
			delete(c.m, k)
		}
	}
	for k, e := range c.m { // still full: drop one that nobody is waiting for
		if len(c.m) < tokenCacheMax {
			break
		}
		if e.flight == nil {
			delete(c.m, k)
		}
	}
}

// tokenSource gets access tokens for one application. Safe for concurrent use.
type tokenSource struct {
	hc       *http.Client
	tokenURL string
	scope    string
	clientID string
	secret   string
	key      string
	cache    *tokenCache
	now      func() time.Time
	scrub    *secretScrubber
}

// newTokenSource builds the source. loginBase is "https://<login host>" (a test may pass its own); cloud, tenant, client and the
// secret make the cache key, so a changed secret or tenant misses.
func newTokenSource(hc *http.Client, loginBase, graphHost, cloud, tenant, clientID, secret string, cache *tokenCache, now func() time.Time, scrub *secretScrubber) *tokenSource {
	if cache == nil {
		cache = sharedTokens
	}
	if now == nil {
		now = time.Now
	}
	sum := sha256.Sum256([]byte(secret))
	scrub.add(secret)
	return &tokenSource{
		hc:       noRedirectClient(hc),
		tokenURL: loginBase + "/" + url.PathEscape(tenant) + "/oauth2/v2.0/token",
		scope:    "https://" + graphHost + "/.default",
		clientID: clientID,
		secret:   secret,
		key:      strings.Join([]string{cloud, strings.ToLower(tenant), strings.ToLower(clientID), hex.EncodeToString(sum[:])}, "|"),
		cache:    cache,
		now:      now,
		scrub:    scrub,
	}
}

// Token returns a valid access token; cached reports that no request was made.
func (t *tokenSource) Token(ctx context.Context) (tok string, cached bool, err error) {
	tok, cached, err = t.cache.get(ctx, t.key, t.now, t.fetch)
	if tok != "" {
		t.scrub.add(tok)
	}
	return tok, cached, err
}

// Drop discards tok from the cache (Graph answered 401 to it).
func (t *tokenSource) Drop(tok string) { t.cache.drop(t.key, tok) }

type tokenReply struct {
	AccessToken string          `json:"access_token"`
	TokenType   string          `json:"token_type"`
	ExpiresIn   json.RawMessage `json:"expires_in"` // a number from the v2.0 endpoint; some deployments send a string
	Error       string          `json:"error"`
	Description string          `json:"error_description"`
}

func (r tokenReply) expiresIn() time.Duration {
	s := strings.Trim(strings.TrimSpace(string(r.ExpiresIn)), `"`)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	if n > 24*3600 {
		n = 24 * 3600
	}
	return time.Duration(n) * time.Second
}

// life is how long a token that expires in ttl is used: ttl minus the refresh margin, at least a minute, never past ttl itself.
// A reply without expires_in is trusted for a minute only.
func tokenLife(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return tokenMinLife
	}
	life := ttl - tokenRefreshMargin
	if life < tokenMinLife {
		life = tokenMinLife
	}
	if life > ttl {
		life = ttl / 2
	}
	return life
}

var aadstsRE = regexp.MustCompile(`AADSTS(\d{3,7})`)

// fetch asks the token endpoint for a token (one request).
func (t *tokenSource) fetch(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {t.clientID},
		"client_secret": {t.secret},
		"scope":         {t.scope},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, &transportError{msg: "could not build the token request", permanent: true}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := t.hc.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("could not get a token: %w", t.scrubbed(err))
	}
	defer resp.Body.Close()
	body := readBody(resp)
	now := t.now()
	retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), now)

	var rep tokenReply
	jsonOK := json.Unmarshal(body, &rep) == nil
	if resp.StatusCode == http.StatusOK {
		if !jsonOK || rep.AccessToken == "" {
			return "", 0, &transportError{msg: "could not get a token: the token endpoint answered 200 without an access token"}
		}
		if rep.TokenType != "" && !strings.EqualFold(rep.TokenType, "Bearer") {
			return "", 0, &transportError{msg: "could not get a token: unexpected token type " + t.scrub.scrub(oneLineMax(rep.TokenType, 40))}
		}
		t.scrub.add(rep.AccessToken)
		return rep.AccessToken, tokenLife(rep.expiresIn()), nil
	}

	// What the server said, one line, at most 4 KB, without secrets.
	said := oneLineMax(t.scrub.scrub(serverText(body, jsonOK, rep)), maxErrorText)
	switch {
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized:
		hint := tokenHint(rep.Error, rep.Description)
		return "", 0, &transportError{permanent: true,
			msg: fmt.Sprintf("Microsoft sign-in refused the application (HTTP %d %s). %s Microsoft said: %s", resp.StatusCode, rep.errorName(), hint, said)}
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode >= 500:
		return "", 0, &transportError{retryAfter: retryAfter,
			msg: fmt.Sprintf("could not get a token: the token endpoint answered HTTP %d%s. Microsoft said: %s", resp.StatusCode, waitText(retryAfter), said)}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "", 0, &transportError{msg: fmt.Sprintf("could not get a token: the token endpoint answered a redirect (HTTP %d), which is not followed", resp.StatusCode)}
	}
	return "", 0, &transportError{retryAfter: retryAfter,
		msg: fmt.Sprintf("could not get a token: the token endpoint answered HTTP %d. Microsoft said: %s", resp.StatusCode, said)}
}

func (r tokenReply) errorName() string {
	if r.Error == "" {
		return "error"
	}
	return oneLineMax(r.Error, 60)
}

// serverText is the text of an error response: the error and its description when the body is a token error, else the body.
func serverText(body []byte, jsonOK bool, rep tokenReply) string {
	if jsonOK && (rep.Error != "" || rep.Description != "") {
		return strings.TrimSpace(rep.Error + ": " + rep.Description)
	}
	return string(body)
}

func waitText(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return fmt.Sprintf(" (retry after %d s)", int((d+time.Second-1)/time.Second))
}

// tokenHint is the sentence for the operator (design 8.4); the server's own text follows it.
func tokenHint(code, desc string) string {
	sts := ""
	if m := aadstsRE.FindStringSubmatch(desc); m != nil {
		sts = m[1]
	}
	switch {
	case sts == "90002" || sts == "900023":
		return "Microsoft does not know this tenant ID. Copy the Directory (tenant) ID from the app's Overview page in the Entra admin center."
	case sts == "700016":
		return "No application with this client ID exists in this tenant."
	case sts == "7000215" || sts == "7000222":
		return "The client secret is wrong or has expired. Create a new one and paste its Value (not the Secret ID)."
	case code == "invalid_client":
		return "The client ID or the client secret is wrong, or the secret has expired. Paste the secret's Value (not the Secret ID)."
	case code == "unauthorized_client":
		return "This application may not sign in with a client secret in this tenant. Check the app registration."
	}
	return "Check the tenant ID, the client ID and the client secret."
}

// scrubbed returns err with secrets removed from its text (the error chain is kept for errors.Is/As on context errors).
func (t *tokenSource) scrubbed(err error) error {
	return scrubbedError{err: err, text: t.scrub.scrub(err.Error())}
}

// scrubbedError shows the scrubbed text and still unwraps to the original, so a context deadline is recognised.
type scrubbedError struct {
	err  error
	text string
}

func (e scrubbedError) Error() string { return e.text }
func (e scrubbedError) Unwrap() error { return e.err }
