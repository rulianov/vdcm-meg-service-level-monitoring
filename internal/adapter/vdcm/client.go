// Package vdcm is the adapter layer between the monitor and a vDCM device. It
// is the only code that knows vDCM's REST paths, payloads and metric names.
package vdcm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
)

// TLSMode selects how the device certificate is checked.
type TLSMode string

const (
	// TLSVerify validates against the system roots (or CABundle).
	TLSVerify TLSMode = "verify"
	// TLSPinned accepts only the certificate whose SHA-256 matches Fingerprint.
	TLSPinned TLSMode = "pinned"
	// TLSInsecure skips verification. Offered, never the default.
	TLSInsecure TLSMode = "insecure"
)

const (
	defaultRESTPort   = 8443
	defaultTokenTTL   = 10 * time.Minute
	refreshFraction   = 0.8
	maxResponseBytes  = 50 << 20
	loginPath         = "/api/authenticate"
	statePath         = "/State"
	defaultRatePerSec = 5
	defaultBurst      = 10
)

// Config describes how to reach one vDCM.
type Config struct {
	Host     string
	Port     int
	Login    string
	Password crypto.Secret

	TLS         TLSMode
	Fingerprint string // hex SHA-256 of the leaf certificate, for TLSPinned
	CABundle    []byte // optional PEM bundle for TLSVerify

	RatePerSec float64
	Burst      int
	Timeout    time.Duration // per request; default 20s
	MaxRetries int           // retries on 429/503/connection errors; default 2
	Backoff    time.Duration // base retry delay; default 500ms

	Clock     clock.Clock
	UserAgent string
}

// Response is a successful HTTP response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Decode unmarshals the body into v, mapping failures to ErrDecode.
func (r *Response) Decode(v any) error {
	if err := json.Unmarshal(r.Body, v); err != nil {
		return fmt.Errorf("%w: %v", ErrDecode, err)
	}
	return nil
}

// Client is a read-only HTTP session with one vDCM. It is safe for concurrent use.
type Client struct {
	cfg     Config
	base    string
	http    *http.Client
	limiter *rate.Limiter
	clock   clock.Clock

	mu         sync.Mutex
	token      string
	expiresAt  time.Time
	refreshAt  time.Time
	noAuth     bool // device answered 404 to authenticate: authentication disabled
	loginCount int
	group      string // "Rest user" or "Rest guest", from the login response
}

// NewClient builds a client. It performs no network I/O.
func NewClient(cfg Config) (*Client, error) {
	if cfg.Host == "" {
		return nil, errors.New("vdcm: host is required")
	}
	if cfg.Port == 0 {
		cfg.Port = defaultRESTPort
	}
	if cfg.TLS == "" {
		cfg.TLS = TLSVerify
	}
	if cfg.RatePerSec <= 0 {
		cfg.RatePerSec = defaultRatePerSec
	}
	if cfg.Burst <= 0 {
		cfg.Burst = defaultBurst
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	} else if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.Backoff <= 0 {
		cfg.Backoff = 500 * time.Millisecond
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "vdcm-monitor"
	}
	tlsCfg, err := buildTLS(cfg)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		TLSClientConfig:     tlsCfg,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   false,
	}
	return &Client{
		cfg:     cfg,
		base:    "https://" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		http:    &http.Client{Transport: tr, Timeout: cfg.Timeout, CheckRedirect: sameHostRedirects},
		limiter: rate.NewLimiter(rate.Limit(cfg.RatePerSec), cfg.Burst),
		clock:   cfg.Clock,
	}, nil
}

// sameHostRedirects lets a device redirect within itself (a trailing slash, a
// path move) but never to another host or port: a followed redirect would
// replay the login request, password included, to wherever the answer points
// (a compromised device, or anyone in the path when TLS is not verified), and
// would turn a registered device into a way to reach other hosts.
func sameHostRedirects(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return http.ErrUseLastResponse
	}
	if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
		return http.ErrUseLastResponse
	}
	return nil
}

// Close releases idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// LoginCount reports how many times the client authenticated (for tests and
// self-metrics).
func (c *Client) LoginCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginCount
}

func buildTLS(cfg Config) (*tls.Config, error) {
	switch cfg.TLS {
	case TLSInsecure:
		return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, nil //nolint:gosec // explicit operator choice
	case TLSPinned:
		want, err := hex.DecodeString(strings.ReplaceAll(strings.ToLower(cfg.Fingerprint), ":", ""))
		if err != nil || len(want) != sha256.Size {
			return nil, fmt.Errorf("vdcm: pinned mode needs a 64-hex-digit SHA-256 fingerprint")
		}
		return &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec // verification is done by VerifyPeerCertificate below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509Cert) error {
				if len(raw) == 0 {
					return fmt.Errorf("%w: no certificate presented", ErrTLS)
				}
				got := sha256.Sum256(raw[0])
				if !bytes.Equal(got[:], want) {
					return fmt.Errorf("%w: certificate fingerprint %s does not match the pinned value",
						ErrTLS, hex.EncodeToString(got[:]))
				}
				return nil
			},
		}, nil
	case TLSVerify:
		cfgTLS := &tls.Config{MinVersion: tls.VersionTLS12}
		if len(cfg.CABundle) > 0 {
			pool, err := certPool(cfg.CABundle)
			if err != nil {
				return nil, err
			}
			cfgTLS.RootCAs = pool
		}
		return cfgTLS, nil
	default:
		return nil, fmt.Errorf("vdcm: unknown TLS mode %q", cfg.TLS)
	}
}

// CertificateFingerprint connects to host:port and returns the SHA-256 of the
// certificate it presents, without trusting it. Used by "test connection" so
// the operator can pin the certificate at onboarding.
func CertificateFingerprint(ctx context.Context, host string, port int, timeout time.Duration) (string, error) {
	d := &net.Dialer{Timeout: timeout}
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer raw.Close()
	conn := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, ServerName: host, MinVersion: tls.VersionTLS12}) //nolint:gosec // only reads the certificate
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return "", classifyTransport(err)
	}
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", fmt.Errorf("%w: no certificate presented", ErrTLS)
	}
	sum := sha256.Sum256(certs[0].Raw)
	return hex.EncodeToString(sum[:]), nil
}

// Probe calls GET /State, which needs no authentication.
func (c *Client) Probe(ctx context.Context) (State, error) {
	resp, err := c.do(ctx, http.MethodGet, statePath, false)
	if err != nil {
		return State{}, err
	}
	var s State
	if err := resp.Decode(&s); err != nil {
		return State{}, err
	}
	return s, nil
}

// State is the body of GET /State.
type State struct {
	AppState string `json:"appState"` // Ready, NotReady, Unknown (may be extended)
}

// Get performs an authenticated GET. The path must start with "/". This is the
// only request method the read interface exposes.
func (c *Client) Get(ctx context.Context, path string) (*Response, error) {
	return c.do(ctx, http.MethodGet, path, true)
}

// GetJSON performs Get and decodes the body into v.
func (c *Client) GetJSON(ctx context.Context, path string, v any) error {
	resp, err := c.Get(ctx, path)
	if err != nil {
		return err
	}
	return resp.Decode(v)
}

// Login authenticates now and caches the token. Normally implicit.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loginLocked(ctx)
}

// permitted is the allow-list of everything this client may ever send.
func permitted(method, path string) bool {
	if method == http.MethodGet {
		return strings.HasPrefix(path, "/")
	}
	return method == http.MethodPost && path == loginPath
}

func (c *Client) do(ctx context.Context, method, path string, auth bool) (*Response, error) {
	if !permitted(method, path) {
		return nil, fmt.Errorf("%w: %s %s", ErrMethodNotAllowed, method, path)
	}
	reloggedIn := false
	attempt := 0
	for {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, err
		}
		var authHeader string
		if auth {
			h, err := c.authHeader(ctx)
			if err != nil {
				return nil, err
			}
			authHeader = h
		}
		resp, err := c.once(ctx, method, path, nil, authHeader)
		if err != nil {
			err = classifyTransport(err)
			if errors.Is(err, ErrUnreachable) && attempt < c.retriesOf(ctx) && ctx.Err() == nil {
				attempt++
				c.sleep(ctx, c.delay(attempt, nil))
				continue
			}
			return nil, err
		}
		serr := classifyStatus(path, resp.Status, resp.Body)
		switch {
		case serr == nil:
			return resp, nil
		case errors.Is(serr, ErrAuth) && auth && !reloggedIn:
			// Expired or invalid token: log in once more and retry.
			reloggedIn = true
			c.invalidate(authHeader)
			continue
		case errors.Is(serr, ErrBusy) && attempt < c.retriesOf(ctx):
			attempt++
			c.sleep(ctx, c.delay(attempt, resp.Header))
			continue
		default:
			return nil, serr
		}
	}
}

func (c *Client) once(ctx context.Context, method, path string, body []byte, authHeader string) (*Response, error) {
	u, err := url.Parse(c.base + path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMethodNotAllowed, err)
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", acceptOf(ctx))
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	limit := maxBytesOf(ctx)
	lr := &io.LimitedReader{R: res.Body, N: limit + 1}
	b, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if lr.N <= 0 {
		return nil, fmt.Errorf("%w: response from %s exceeds %d bytes", ErrDecode, path, limit)
	}
	return &Response{Status: res.StatusCode, Header: res.Header, Body: b}, nil
}

// authHeader returns a valid Authorization header value, logging in when the
// cached token is missing or past its refresh point. It returns "" when the
// device has authentication disabled.
func (c *Client) authHeader(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.noAuth {
		return "", nil
	}
	if c.token == "" || !c.clock.Now().Before(c.refreshAt) {
		if err := c.loginLocked(ctx); err != nil {
			return "", err
		}
		if c.noAuth {
			return "", nil
		}
	}
	return c.token, nil
}

// invalidate drops the cached token if it is still the one that was rejected.
func (c *Client) invalidate(rejected string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == rejected {
		c.token = ""
	}
}

func (c *Client) loginLocked(ctx context.Context) error {
	if err := c.limiter.Wait(ctx); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"login": c.cfg.Login, "password": c.cfg.Password.Reveal()})
	if err != nil {
		return err
	}
	var resp *Response
	for attempt := 0; ; attempt++ {
		resp, err = c.once(ctx, http.MethodPost, loginPath, body, "")
		if err != nil {
			err = classifyTransport(err)
			if errors.Is(err, ErrUnreachable) && attempt < c.cfg.MaxRetries && ctx.Err() == nil {
				c.sleep(ctx, c.delay(attempt+1, nil))
				continue
			}
			return err
		}
		if resp.Status == http.StatusTooManyRequests || resp.Status == http.StatusServiceUnavailable {
			if attempt < c.cfg.MaxRetries {
				c.sleep(ctx, c.delay(attempt+1, resp.Header))
				continue
			}
		}
		break
	}
	switch {
	case resp.Status == http.StatusNotFound:
		// "Authentication not enabled": proceed without a token.
		c.noAuth = true
		c.token = ""
		return nil
	case resp.Status == http.StatusUnauthorized, resp.Status == http.StatusForbidden:
		return &StatusError{Kind: ErrAuth, Status: resp.Status, Path: loginPath}
	}
	if serr := classifyStatus(loginPath, resp.Status, resp.Body); serr != nil {
		return serr
	}
	var out struct {
		Token string `json:"token"`
		Group string `json:"group"`
	}
	if err := resp.Decode(&out); err != nil {
		return err
	}
	if out.Token == "" {
		return fmt.Errorf("%w: login response has no token", ErrDecode)
	}
	tok := out.Token
	// The captured devices already return the "Bearer " prefix; add it only if absent.
	if !strings.HasPrefix(strings.ToLower(tok), "bearer ") {
		tok = "Bearer " + tok
	}
	now := c.clock.Now()
	ttl := tokenTTL(tok, now)
	c.token = tok
	c.expiresAt = now.Add(ttl)
	c.refreshAt = now.Add(time.Duration(float64(ttl) * refreshFraction))
	c.noAuth = false
	c.group = out.Group
	c.loginCount++
	return nil
}

// Group returns the REST security group the account belongs to ("Rest user" or
// "Rest guest"), as reported at login; empty before the first login.
func (c *Client) Group() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.group
}

// tokenTTL reads the lifetime from the JWT "exp" claim when the token is a
// JWT, otherwise assumes the documented 10 minutes.
func tokenTTL(token string, now time.Time) time.Duration {
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(token, "Bearer "), "bearer "))
	parts := strings.Split(raw, ".")
	if len(parts) == 3 {
		if payload, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var claims struct {
				Exp int64 `json:"exp"`
			}
			if json.Unmarshal(payload, &claims) == nil && claims.Exp > 0 {
				if d := time.Unix(claims.Exp, 0).Sub(now); d > 5*time.Second {
					return d
				}
			}
		}
	}
	return defaultTokenTTL
}

func (c *Client) delay(attempt int, h http.Header) time.Duration {
	if h != nil {
		if ra := h.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
				d := time.Duration(secs) * time.Second
				if d > 30*time.Second {
					d = 30 * time.Second
				}
				return d
			}
		}
	}
	base := c.cfg.Backoff << (attempt - 1)
	jitter := time.Duration(rand.Int64N(int64(base)/2 + 1))
	return base + jitter
}

func (c *Client) sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
