package auth

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var tlsState = tls.ConnectionState{}

func loginAs(e *env, name, pw string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	return e.do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw}, mods...)
}

// An unknown user name must lock after the same number of attempts as a real
// one, so that "too many attempts" is no oracle for which accounts exist.
func TestUnknownUserLocksLikeARealOne(t *testing.T) {
	e := newEnv(t, Config{MaxFailures: 3, LockFor: 10 * time.Minute, IPAttempts: 1000})
	e.addUser("real-user", RoleViewer, goodPW)
	for i := 1; i <= 5; i++ {
		a := loginAs(e, "real-user", "wrong password "+strings.Repeat("x", i))
		b := loginAs(e, "no-such-user", "wrong password "+strings.Repeat("x", i))
		if a.Code != b.Code {
			t.Fatalf("attempt %d: real user answered %d, unknown user %d", i, a.Code, b.Code)
		}
		wantLocked := i > 3
		if (a.Code == http.StatusTooManyRequests) != wantLocked && i != 3 {
			t.Fatalf("attempt %d: status %d", i, a.Code)
		}
	}
	if a, b := loginAs(e, "real-user", goodPW), loginAs(e, "no-such-user", goodPW); a.Code != http.StatusTooManyRequests || b.Code != http.StatusTooManyRequests {
		t.Fatalf("both must be locked, even with the right password: %d %d", a.Code, b.Code)
	}
	if a, b := loginAs(e, "real-user", "x"), loginAs(e, "no-such-user", "x"); a.Body.String() != b.Body.String() {
		// Instance and title are identical; only the user name may differ, and it is not echoed.
		t.Fatalf("bodies differ:\n%s\n%s", a.Body, b.Body)
	}
	e.clk.Advance(11 * time.Minute)
	if rec := loginAs(e, "real-user", goodPW); rec.Code != 200 {
		t.Fatalf("a real user must be able to sign in once the lock has run out: %d", rec.Code)
	}
	// The counters do not decay, as for a real account: the first failure locks again.
	if a, b := loginAs(e, "no-such-user", "wrong"), loginAs(e, "no-such-user", "wrong"); a.Code != 401 && a.Code != 429 || b.Code != 429 {
		t.Fatalf("%d %d", a.Code, b.Code)
	}
}

func TestLoginDoesNotLockOutANormalUser(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	for i := 0; i < 3; i++ { // typos
		if rec := loginAs(e, "admin", "typo typo typo"); rec.Code != 401 {
			t.Fatalf("%d", rec.Code)
		}
	}
	if rec := loginAs(e, "Admin ", goodPW); rec.Code != 200 { // user names are trimmed and case-insensitive
		t.Fatalf("a normal sign-in after a few typos: %d %s", rec.Code, rec.Body)
	}
	if rec := loginAs(e, "admin", goodPW); rec.Code != 200 {
		t.Fatalf("second sign-in: %d", rec.Code)
	}
}

func TestOverlongPasswordIsRefusedCheaply(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	if rec := loginAs(e, "admin", strings.Repeat("a", 5000)); rec.Code != 401 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestLoginRefusesCrossOriginRequests(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	host := func(r *http.Request) { r.Host = "monitor.example" }
	for name, mod := range map[string]func(*http.Request){
		"foreign origin":  func(r *http.Request) { host(r); r.Header.Set("Origin", "https://evil.example") },
		"null origin":     func(r *http.Request) { host(r); r.Header.Set("Origin", "null") },
		"cross-site":      func(r *http.Request) { host(r); r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"same-site only":  func(r *http.Request) { host(r); r.Header.Set("Sec-Fetch-Site", "same-site") },
		"sibling origin":  func(r *http.Request) { host(r); r.Header.Set("Origin", "https://other.monitor.example") },
		"scheme-less":     func(r *http.Request) { host(r); r.Header.Set("Origin", "monitor.example") },
		"port mismatched": func(r *http.Request) { host(r); r.Header.Set("Origin", "https://monitor.example:8443") },
	} {
		if rec := loginAs(e, "admin", goodPW, mod); rec.Code != http.StatusForbidden || cookieOf(rec) != nil {
			t.Errorf("%s: %d, cookie %v", name, rec.Code, cookieOf(rec))
		}
	}
	for name, mod := range map[string]func(*http.Request){
		"no browser headers": host,
		"same origin": func(r *http.Request) {
			host(r)
			r.Header.Set("Origin", "https://monitor.example")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		},
		"typed address": func(r *http.Request) { host(r); r.Header.Set("Sec-Fetch-Site", "none") },
	} {
		if rec := loginAs(e, "admin", goodPW, mod); rec.Code != 200 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

func TestMutationsRefuseCrossSiteFetchMetadata(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("op", RoleOperator, goodPW)
	c, csrf := e.login("op", goodPW)
	for _, site := range []string{"cross-site", "same-site"} {
		rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF(csrf), func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", site) })
		if rec.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site %s: %d", site, rec.Code)
		}
	}
	rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF(csrf), func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") })
	if rec.Code != 204 {
		t.Errorf("same-origin: %d", rec.Code)
	}
}

func TestSessionFixationIsNotPossible(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)

	// An attacker plants a cookie value in the victim's browser; signing in must not adopt it.
	planted := &http.Cookie{Name: "vm_session", Value: "attacker-chosen-value"}
	rec := loginAs(e, "admin", goodPW, withCookie(planted))
	got := cookieOf(rec)
	if rec.Code != 200 || got == nil || got.Value == planted.Value {
		t.Fatalf("the session ID must be chosen by the server: %d %v", rec.Code, got)
	}
	if rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(planted)); rec.Code != 401 {
		t.Fatalf("the planted cookie must not be a session: %d", rec.Code)
	}

	// Signing in again with a live cookie ends the old session.
	old := got
	rec = loginAs(e, "admin", goodPW, withCookie(old))
	if rec.Code != 200 || cookieOf(rec).Value == old.Value {
		t.Fatalf("%d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(old)); rec.Code != 401 {
		t.Fatalf("the previous session must be gone: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(cookieOf(rec))); rec.Code != 200 {
		t.Fatalf("the new session works: %d", rec.Code)
	}
}

func TestSessionTimeouts(t *testing.T) {
	e := newEnv(t, Config{IdleTimeout: 30 * time.Minute, SessionTTL: 3 * time.Hour})
	e.addUser("admin", RoleAdmin, goodPW)
	c, _ := e.login("admin", goodPW)
	get := func() int { return e.do("GET", "/api/v1/auth/session", nil, withCookie(c)).Code }

	for i := 0; i < 5; i++ { // activity keeps the session alive past the idle limit...
		e.clk.Advance(25 * time.Minute)
		if got := get(); got != 200 {
			t.Fatalf("active session after %d steps: %d", i, got)
		}
	}
	e.clk.Advance(40 * time.Minute) // ...but not an idle gap...
	if got := get(); got != 401 {
		t.Fatalf("idle timeout: %d", got)
	}
	c, _ = e.login("admin", goodPW)
	for i := 0; i < 7; i++ { // ...and never past the absolute lifetime
		e.clk.Advance(29 * time.Minute)
		get()
	}
	if got := get(); got != 401 {
		t.Fatalf("absolute lifetime: %d", got)
	}
}

func TestLogoutInvalidatesTheSessionOnTheServer(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	c, csrf := e.login("admin", goodPW)
	rec := e.do("POST", "/api/v1/auth/logout", nil, withCookie(c), withCSRF(csrf))
	if rec.Code != 204 {
		t.Fatalf("%d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(c)); rec.Code != 401 {
		t.Fatalf("the old cookie must be dead after logout, not just cleared in the browser: %d", rec.Code)
	}
	cleared := cookieOf(rec)
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Value != "" || !cleared.HttpOnly {
		t.Fatalf("logout must expire the cookie: %+v", cleared)
	}
}

func TestSessionCookieFlags(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cfg    string
		mod    func(*http.Request)
		secure bool
	}{
		{"always", "always", nil, true},
		{"auto over TLS", "auto", func(r *http.Request) { r.TLS = &tlsState }, true},
		{"auto behind a TLS proxy", "auto", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, true},
		{"auto over plain HTTP (lab tunnel)", "auto", nil, false},
		{"never", "never", func(r *http.Request) { r.TLS = &tlsState }, false},
	} {
		e := newEnv(t, Config{CookieSecure: tc.cfg})
		e.addUser("admin", RoleAdmin, goodPW)
		var mods []func(*http.Request)
		if tc.mod != nil {
			mods = append(mods, tc.mod)
		}
		c := cookieOf(loginAs(e, "admin", goodPW, mods...))
		if c == nil || !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteLaxMode || c.Secure != tc.secure {
			t.Errorf("%s: %+v", tc.name, c)
		}
		if c != nil && (c.Expires.IsZero() || c.MaxAge != 0 && c.MaxAge < 0) {
			t.Errorf("%s: the cookie needs an expiry: %+v", tc.name, c)
		}
	}
}

// People type their password into the user name field. Whatever is typed there
// must not be copied into the audit log or the application log unless it names
// an account.
func TestTypedUserNamesThatAreNotAccountsStayOutOfTheAuditLog(t *testing.T) {
	var logs strings.Builder
	e := newEnv(t, Config{MaxFailures: 2, IPAttempts: 1000})
	e.svc.log = slog.New(slog.NewTextHandler(&logs, nil))
	e.addUser("real-user", RoleViewer, goodPW)
	typed := "Tr0ub4dor&3-my-real-password"
	for i := 0; i < 4; i++ { // fail, fail, locked, locked
		loginAs(e, typed, "whatever")
	}
	for i := 0; i < 3; i++ {
		loginAs(e, "real-user", "wrong")
	}
	sawReal := false
	for _, a := range e.store.audit {
		blob := a.Actor + "|" + a.Target + "|" + fmt.Sprint(a.Before) + "|" + fmt.Sprint(a.After)
		if strings.Contains(strings.ToLower(blob), strings.ToLower(typed)) {
			t.Errorf("audit entry %s contains what was typed as a user name: %s", a.Action, blob)
		}
		if a.Target == "real-user" && a.Action == "auth.login_failed" {
			sawReal = true
		}
	}
	if !sawReal {
		t.Error("failed sign-ins to a real account must still name it")
	}
	if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(typed)) {
		t.Errorf("application log contains it: %s", logs.String())
	}
}

// A burst of sign-ins must not run more password hashes at once than allowed.
func TestPasswordHashingConcurrencyIsBounded(t *testing.T) {
	var now, peak atomic.Int32
	orig := verifyPassword
	verifyPassword = func(p, h string) (bool, error) {
		n := now.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		defer now.Add(-1)
		return orig(p, h)
	}
	defer func() { verifyPassword = orig }()

	e := newEnv(t, Config{HashConcurrency: 2, IPAttempts: 1000})
	e.addUser("admin", RoleAdmin, goodPW)
	var wg sync.WaitGroup
	var failed atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rec := loginAs(e, "admin", goodPW); rec.Code != 200 {
				failed.Add(1)
			}
		}()
	}
	wg.Wait()
	if peak.Load() > 2 || peak.Load() < 1 {
		t.Errorf("peak concurrent hashes = %d, want at most 2", peak.Load())
	}
	if failed.Load() != 0 {
		t.Errorf("%d sign-ins failed: waiting for a turn must not fail them", failed.Load())
	}
}

// countsNoUsers makes a second replica see an empty table while the first one
// has just created the administrator.
type countsNoUsers struct{ *memStore }

func (countsNoUsers) CountUsers(context.Context) (int, error) { return 0, nil }

func TestBootstrapAdminSurvivesAStartRace(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	svc := NewService(countsNoUsers{e.store}, e.clk, Config{}, nil)
	created, err := svc.EnsureBootstrapAdmin(context.Background(), "admin", goodPW)
	if err != nil || created {
		t.Fatalf("the replica that loses the race must start normally: created=%v err=%v", created, err)
	}
}

// An unknown user name is remembered for its lock period under a fixed-size key: a very long typed name must not stay
// in memory (the audit of 2026-11-13: 100 names of 900 KB held 85 MB).
func TestGhostCounterKeyIsFixedSize(t *testing.T) {
	e := newEnv(t, Config{MaxFailures: 2})
	long := strings.Repeat("x", 900_000)
	for i := 0; i < 3; i++ {
		if _, _, _, err := e.svc.Login(context.Background(), long, "wrong-password-1", "203.0.113.5"); err == nil {
			t.Fatal("an unknown user must not sign in")
		}
	}
	e.svc.ghostMu.Lock()
	defer e.svc.ghostMu.Unlock()
	if len(e.svc.ghost) != 1 {
		t.Fatalf("one name, %d counters", len(e.svc.ghost))
	}
	for k := range e.svc.ghost {
		if len(k) != 32 {
			t.Fatalf("the counter key is %d bytes, want the 32 of a SHA-256", len(k))
		}
	}
	if g := e.svc.ghost[ghostKey(long)]; g == nil || !e.clk.Now().Before(g.until) {
		t.Fatal("after MaxFailures attempts the name must be locked")
	}
}
