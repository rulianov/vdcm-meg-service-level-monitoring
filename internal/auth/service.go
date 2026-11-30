package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// DefaultCookieName is the session cookie unless Config.CookieName says otherwise.
const DefaultCookieName = "vm_session"

// Config tunes sessions and login protection.
type Config struct {
	SessionTTL  time.Duration // absolute lifetime of a session (default 12h)
	IdleTimeout time.Duration // sign-out after this long without a request (default 2h)
	MaxFailures int           // failed logins before the account locks (default 5)
	LockFor     time.Duration // how long it stays locked (default 15m)
	CookieName  string        // default "vm_session"
	// CookieSecure: "auto" (Secure when the request came over TLS or via a
	// proxy that says so), "always" or "never".
	CookieSecure string
	// IPAttempts is the number of login attempts per minute allowed from one
	// address, to slow password spraying across many usernames (default 20).
	IPAttempts int
	// HashConcurrency bounds how many password hashes run at once (default 4).
	// One Argon2id hash takes 64 MiB; without a bound, a burst of sign-in
	// attempts from many addresses could use all the memory of the process.
	HashConcurrency int
}

func (c Config) withDefaults() Config {
	if c.SessionTTL <= 0 {
		c.SessionTTL = 12 * time.Hour
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = 2 * time.Hour
	}
	if c.MaxFailures <= 0 {
		c.MaxFailures = 5
	}
	if c.LockFor <= 0 {
		c.LockFor = 15 * time.Minute
	}
	if c.CookieName == "" {
		c.CookieName = DefaultCookieName
	}
	if c.CookieSecure == "" {
		c.CookieSecure = "auto"
	}
	if c.IPAttempts <= 0 {
		c.IPAttempts = 20
	}
	if c.HashConcurrency <= 0 {
		c.HashConcurrency = 4
	}
	return c
}

var (
	// ErrInvalidCredentials is returned for an unknown user, a wrong password
	// or a disabled account: callers must not be able to tell which.
	ErrInvalidCredentials = errors.New("invalid username or password")
	// ErrLocked is returned while an account is locked after repeated failures.
	ErrLocked = errors.New("too many failed attempts; try again later")
	// ErrUnauthenticated means no valid session or token was presented.
	ErrUnauthenticated = errors.New("not authenticated")
	// ErrBusy means the server is hashing as many passwords as it allows and
	// the attempt waited too long for its turn.
	ErrBusy = errors.New("too many sign-in attempts at once; try again")
)

// Service is the auth core: logins, sessions and token checks.
type Service struct {
	store Store
	clock clock.Clock
	cfg   Config
	log   *slog.Logger

	limMu   sync.Mutex
	limiter map[string]*ipWindow

	// ghost holds the failure counters of user names that do not exist, so
	// that an unknown name locks after the same number of attempts as a real
	// one and "too many attempts" does not reveal which accounts exist.
	ghostMu sync.Mutex
	ghost   map[string]*ghostLock

	hashSlots chan struct{}

	// policy gives the password policy in force when a password is set (see SetPolicySource).
	policy PolicySource
}

type ipWindow struct {
	start time.Time
	count int
}

type ghostLock struct {
	failures int
	last     time.Time
	until    time.Time
}

// NewService builds the service.
func NewService(store Store, clk clock.Clock, cfg Config, log *slog.Logger) *Service {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, clock: clk, cfg: cfg.withDefaults(), log: log, limiter: map[string]*ipWindow{}, ghost: map[string]*ghostLock{},
		hashSlots: make(chan struct{}, cfg.withDefaults().HashConcurrency)}
}

// CookieName is the session cookie name.
func (s *Service) CookieName() string { return s.cfg.CookieName }

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// allowIP applies the per-address login rate limit.
func (s *Service) allowIP(ip string) bool {
	now := s.clock.Now()
	s.limMu.Lock()
	defer s.limMu.Unlock()
	if len(s.limiter) > 10000 { // bound memory
		for k, w := range s.limiter {
			if now.Sub(w.start) > time.Minute {
				delete(s.limiter, k)
			}
		}
	}
	w := s.limiter[ip]
	if w == nil || now.Sub(w.start) >= time.Minute {
		s.limiter[ip] = &ipWindow{start: now, count: 1}
		return true
	}
	w.count++
	return w.count <= s.cfg.IPAttempts
}

// unknownActor stands in for a login name that does not belong to an account.
const unknownActor = "(unknown user)"

// verifyPassword is VerifyPassword; tests replace it to watch the concurrency.
var verifyPassword = VerifyPassword

// hashWait is how long a sign-in waits for its turn to hash.
const hashWait = 10 * time.Second

func (s *Service) acquireHash(ctx context.Context) error {
	select {
	case s.hashSlots <- struct{}{}:
		return nil
	default:
	}
	t := time.NewTimer(hashWait)
	defer t.Stop()
	select {
	case s.hashSlots <- struct{}{}:
		return nil
	case <-t.C:
		return ErrBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// maxLoginPassword bounds the work a login attempt can cause: the password
// policy allows at most 256 bytes, so a longer one cannot be correct.
const maxLoginPassword = 1024

// ghostKey is the map key of an unknown user name: its SHA-256, so that the memory held per name is a fixed 32 bytes
// however long the typed name is (the request body may carry up to 1 MiB of it; an audit of 2026-11-13 measured 85 MB
// of heap for 100 names of 900 KB under the plain-name key).
func ghostKey(name string) string {
	h := sha256.Sum256([]byte(name))
	return string(h[:])
}

// ghostLocked reports whether an unknown user name is in its lock period.
func (s *Service) ghostLocked(name string, now time.Time) bool {
	s.ghostMu.Lock()
	defer s.ghostMu.Unlock()
	g := s.ghost[ghostKey(name)]
	return g != nil && now.Before(g.until)
}

// ghostRetention is how long an unknown name is remembered after its last
// failed attempt.
const ghostRetention = 24 * time.Hour

// ghostFailure counts a failed attempt for an unknown user name, the way
// RecordLoginFailure counts for a real one: the counter does not decay, so the
// first failure after a lock has run out locks again.
func (s *Service) ghostFailure(name string, now time.Time) {
	s.ghostMu.Lock()
	defer s.ghostMu.Unlock()
	if len(s.ghost) > 10000 { // bound memory
		for k, g := range s.ghost {
			if now.Sub(g.last) > ghostRetention {
				delete(s.ghost, k)
			}
		}
		if len(s.ghost) > 10000 { // a flood of distinct names: the per-address limit still applies
			return
		}
	}
	key := ghostKey(name)
	g := s.ghost[key]
	if g == nil {
		g = &ghostLock{}
		s.ghost[key] = g
	}
	g.failures++
	g.last = now
	if g.failures >= s.cfg.MaxFailures {
		g.until = now.Add(s.cfg.LockFor)
	}
}

// Login checks the credentials and creates a session. It returns the cookie
// value (the only time it exists in clear text on the server).
func (s *Service) Login(ctx context.Context, username, password, ip string) (string, *Session, *User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if !s.allowIP(ip) {
		s.audit(ctx, unknownActor, ip, "auth.login_throttled", unknownActor, nil, nil)
		return "", nil, nil, ErrLocked
	}
	u, err := s.store.UserByUsername(ctx, username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", nil, nil, err
	}
	now := s.clock.Now()
	// What was typed as a user name is recorded only when it names an account:
	// people regularly type their password into that field, and the audit log
	// is readable by administrators and exportable.
	who := unknownActor
	if u != nil {
		who = u.Username
	}
	if u != nil && u.LockedUntil != nil && now.Before(*u.LockedUntil) || u == nil && s.ghostLocked(username, now) {
		s.audit(ctx, who, ip, "auth.login_locked", who, nil, nil)
		return "", nil, nil, ErrLocked
	}
	hash := dummyHash
	if u != nil && u.PasswordHash != "" {
		hash = u.PasswordHash
	}
	if err := s.acquireHash(ctx); err != nil {
		return "", nil, nil, err
	}
	ok, verr := verifyPassword(password, hash)
	<-s.hashSlots
	if len(password) > maxLoginPassword {
		ok = false
	}
	if verr != nil {
		s.log.Warn("password hash could not be verified", "user", who, "error", verr.Error())
	}
	if u == nil || u.Disabled || u.PasswordHash == "" || !ok {
		if u == nil {
			s.ghostFailure(username, now)
		}
		if u != nil && !u.Disabled {
			n, err := s.store.RecordLoginFailure(ctx, u.ID, s.cfg.MaxFailures, now.Add(s.cfg.LockFor))
			if err != nil {
				s.log.Error("recording login failure", "error", err.Error())
			} else if n >= s.cfg.MaxFailures {
				s.audit(ctx, who, ip, "auth.account_locked", who, nil, map[string]any{"failures": n})
			}
		}
		s.audit(ctx, who, ip, "auth.login_failed", who, nil, nil)
		return "", nil, nil, ErrInvalidCredentials
	}
	if err := s.store.ResetLoginFailures(ctx, u.ID); err != nil {
		s.log.Error("resetting login failures", "error", err.Error())
	}
	if err := s.store.RecordLogin(ctx, u.ID, now); err != nil {
		s.log.Error("recording the sign-in time", "error", err.Error())
	}
	u.LastLoginAt = &now
	cookie, err := randomToken(32)
	if err != nil {
		return "", nil, nil, err
	}
	csrf, err := randomToken(24)
	if err != nil {
		return "", nil, nil, err
	}
	sess := &Session{ID: hashToken(cookie), UserID: u.ID, CSRFToken: csrf, CreatedAt: now, LastSeen: now,
		ExpiresAt: now.Add(s.cfg.SessionTTL), RemoteIP: ip}
	if err := s.store.CreateSession(ctx, sess); err != nil {
		return "", nil, nil, err
	}
	s.audit(ctx, u.Username, ip, "auth.login", u.Username, nil, nil)
	return cookie, sess, u, nil
}

// Logout ends a session.
func (s *Service) Logout(ctx context.Context, p *Principal) error {
	if p == nil || p.Session == nil {
		return nil
	}
	err := s.store.DeleteSession(ctx, p.Session.ID)
	s.audit(ctx, p.Username, p.IP, "auth.logout", p.Username, nil, nil)
	return err
}

// Authenticate identifies the caller from the session cookie or a bearer token.
func (s *Service) Authenticate(r *http.Request) (*Principal, error) {
	ctx := r.Context()
	ip := ClientIP(r)
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		tok, err := s.store.TokenByHash(ctx, hashToken(strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))))
		if err != nil {
			return nil, ErrUnauthenticated
		}
		if tok.ExpiresAt != nil && !s.clock.Now().Before(*tok.ExpiresAt) {
			return nil, ErrUnauthenticated
		}
		return &Principal{Username: "token:" + tok.Name, Role: tok.Role, IP: ip}, nil
	}
	c, err := r.Cookie(s.cfg.CookieName)
	if err != nil || c.Value == "" {
		return nil, ErrUnauthenticated
	}
	id := hashToken(c.Value)
	sess, u, err := s.store.SessionByID(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrUnauthenticated
		}
		return nil, err
	}
	now := s.clock.Now()
	if !now.Before(sess.ExpiresAt) || now.Sub(sess.LastSeen) > s.cfg.IdleTimeout || u.Disabled {
		_ = s.store.DeleteSession(ctx, id)
		return nil, ErrUnauthenticated
	}
	if now.Sub(sess.LastSeen) > time.Minute { // avoid a write on every request
		if err := s.store.TouchSession(ctx, id, now, sess.ExpiresAt); err == nil {
			sess.LastSeen = now
		}
	}
	return &Principal{UserID: u.ID, Username: u.Username, Role: u.Role, Session: sess, IP: ip}, nil
}

// CheckCSRF enforces the CSRF token on state-changing, cookie-authenticated
// requests, plus a same-origin check when the browser sends an Origin header.
func CheckCSRF(r *http.Request, p *Principal) bool {
	if p.IsToken() {
		return true // bearer tokens are not sent by browsers on their own
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if !SameOrigin(r) {
		return false
	}
	got := r.Header.Get("X-CSRF-Token")
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(p.Session.CSRFToken)) == 1
}

// SameOrigin reports whether a state-changing request may have come from this
// application's own pages. A browser says where a request comes from in Origin
// and Sec-Fetch-Site; a request without either (curl, scripts) is not a
// browser acting on behalf of a signed-in user and passes this check.
func SameOrigin(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" && !sameHost(origin, r.Host) {
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "", "same-origin", "none":
		return true
	}
	return false // same-site (a sibling host) and cross-site
}

func sameHost(origin, host string) bool {
	i := strings.Index(origin, "://")
	if i < 0 {
		return false
	}
	return strings.EqualFold(origin[i+3:], host)
}

// ClientIP is the peer address of the request. Forwarding headers are not
// trusted: a proxy deployment must terminate the connection on the monitor's
// own address or set a trusted-proxy option (not implemented yet).
func ClientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// Audit records an action; failures are logged, never returned, so that an
// audit outage does not turn into an outage of the action itself.
func (s *Service) Audit(ctx context.Context, p *Principal, action, target string, before, after any) {
	actor, ip := "system", ""
	if p != nil {
		actor, ip = p.Username, p.IP
	}
	s.audit(ctx, actor, ip, action, target, before, after)
}

func (s *Service) audit(ctx context.Context, actor, ip, action, target string, before, after any) {
	e := AuditEntry{At: s.clock.Now(), Actor: actor, IP: ip, Action: action, Target: target, Before: Redact(before), After: Redact(after)}
	if err := s.store.InsertAudit(ctx, e); err != nil {
		s.log.Error("writing audit entry", "action", action, "error", err.Error())
	}
}

// EnsureBootstrapAdmin creates the first administrator when no user exists.
func (s *Service) EnsureBootstrapAdmin(ctx context.Context, username, password string) (created bool, err error) {
	n, err := s.store.CountUsers(ctx)
	if err != nil || n > 0 {
		return false, err
	}
	if username == "" || password == "" {
		return false, nil
	}
	if err := ValidatePassword(password); err != nil {
		return false, fmt.Errorf("bootstrap admin password: %w", err)
	}
	hash, err := HashPassword(password)
	if err != nil {
		return false, err
	}
	u := &User{Username: strings.ToLower(username), DisplayName: "Administrator", Role: RoleAdmin, PasswordHash: hash}
	if err := s.store.CreateUser(ctx, u); err != nil {
		if errors.Is(err, ErrConflict) { // another replica created it a moment ago
			return false, nil
		}
		return false, err
	}
	s.audit(ctx, "system", "", "user.bootstrap_admin", u.Username, nil, nil)
	return true, nil
}
