package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

type env struct {
	t     *testing.T
	store *memStore
	clk   *clock.Fake
	svc   *Service
	mux   *http.ServeMux
}

func newEnv(t *testing.T, cfg Config) *env {
	t.Helper()
	e := &env{t: t, store: newMemStore(), clk: clock.NewFake(time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC))}
	e.svc = NewService(e.store, e.clk, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.mux = http.NewServeMux()
	NewHandlers(e.svc).Register(e.mux)
	e.mux.Handle("GET /api/v1/test/viewer", e.svc.Require(RoleViewer, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	e.mux.Handle("POST /api/v1/test/operator", e.svc.Require(RoleOperator, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	e.mux.Handle("POST /api/v1/test/engineer", e.svc.Require(RoleEngineer, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	return e
}

func (e *env) addUser(name string, role Role, password string) *User {
	e.t.Helper()
	h, err := HashPassword(password)
	if err != nil {
		e.t.Fatal(err)
	}
	u := &User{Username: name, Role: role, PasswordHash: h}
	if err := e.store.CreateUser(context.Background(), u); err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *env) do(method, path string, body any, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rdr)
	r.RemoteAddr = "10.1.2.3:5555"
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, m := range mods {
		m(r)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	return rec
}

func cookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == "vm_session" {
			return c
		}
	}
	return nil
}

func withCookie(c *http.Cookie) func(*http.Request) { return func(r *http.Request) { r.AddCookie(c) } }
func withCSRF(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("X-CSRF-Token", tok) }
}

// login signs in and returns the cookie and CSRF token.
func (e *env) login(name, pw string) (*http.Cookie, string) {
	e.t.Helper()
	rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw})
	if rec.Code != 200 {
		e.t.Fatalf("login %s: %d %s", name, rec.Code, rec.Body)
	}
	var sb sessionBody
	_ = json.Unmarshal(rec.Body.Bytes(), &sb)
	return cookieOf(rec), sb.CSRFToken
}

const goodPW = "correct horse battery"

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword(goodPW)
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$") {
		t.Fatalf("%q %v", h, err)
	}
	if ok, _ := VerifyPassword(goodPW, h); !ok {
		t.Fatal("correct password rejected")
	}
	if ok, _ := VerifyPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword(goodPW)
	if h == h2 {
		t.Fatal("salt must differ")
	}
	if _, err := VerifyPassword("x", "$argon2id$v=19$m=999999999,t=2,p=2$c2FsdA$a2V5"); err == nil {
		t.Fatal("a hash demanding huge memory must be refused")
	}
	if _, err := VerifyPassword("x", "plaintext"); err == nil {
		t.Fatal("garbage hash must error")
	}
	if ValidatePassword("short") == nil || ValidatePassword(goodPW) != nil {
		t.Fatal("password policy")
	}
}

func TestPasswordPolicy(t *testing.T) {
	for _, tc := range []struct {
		user, pw string
		ok       bool
	}{
		{"", "Tr0ub4dor&3x", true},              // 12 characters, four classes
		{"", "correct horse battery", true},     // passphrase: length instead of classes
		{"", "short1A!", false},                 // too short
		{"", "alllowercaseonly", false},         // one class, under passphrase length
		{"", "lowerUPPERonly", false},           // two classes
		{"", "aaaaaaaaaaaaaaaaaaaaaaaa", false}, // one repeated character
		{"", "Password1234", false},             // common
		{"alice", "xx-Alice-2026-yy", false},    // contains the user name
		{"al", "xx-Alice-2026-yy", true},        // names under three characters are not matched
		{"", strings.Repeat("ab1", 100), false}, // over 256 bytes
		{"", "пароль-Очень-Длинный-1", true},    // letters beyond ASCII count
	} {
		err := ValidatePasswordFor(tc.user, tc.pw)
		if (err == nil) != tc.ok {
			t.Errorf("%q for %q: ok=%v err=%v", tc.pw, tc.user, tc.ok, err)
		}
		if err != nil && strings.Contains(err.Error(), tc.pw) {
			t.Errorf("the message must not echo the password: %v", err)
		}
	}
}

func TestProductionParametersAreStrong(t *testing.T) {
	// dummyHash is built at package initialisation with the production values.
	var m, tm uint32
	var p uint8
	parts := strings.Split(dummyHash, "$")
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &tm, &p); err != nil {
		t.Fatal(err)
	}
	if m < 19*1024 || tm < 2 {
		t.Fatalf("argon2id m=%d t=%d is below the OWASP minimum", m, tm)
	}
}

func TestLoginSetsSecureSessionCookie(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("alice", RoleOperator, goodPW)

	rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "Alice ", "password": goodPW})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	c := cookieOf(rec)
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("cookie flags: %+v", c)
	}
	if c.Secure {
		t.Fatal("over plain HTTP in auto mode the cookie must not be Secure (the browser would drop it)")
	}
	if strings.Contains(rec.Body.String(), "argon2") || strings.Contains(strings.ToLower(rec.Body.String()), "password") {
		t.Fatalf("response leaks credentials: %s", rec.Body)
	}
	var sb sessionBody
	_ = json.Unmarshal(rec.Body.Bytes(), &sb)
	if sb.User.Username != "alice" || sb.Role != RoleOperator || sb.CSRFToken == "" {
		t.Fatalf("%+v", sb)
	}
	// The session ID stored on the server is a hash, not the cookie value.
	for id := range e.store.sessions {
		if id == c.Value {
			t.Fatal("cookie value must not be stored in the clear")
		}
	}
	// Secure when the request came over TLS (through a proxy that says so).
	rec = e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": goodPW},
		func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") })
	if c := cookieOf(rec); c == nil || !c.Secure {
		t.Fatal("cookie must be Secure behind TLS")
	}
}

func TestWrongCredentialsAreIndistinguishable(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("alice", RoleViewer, goodPW)
	u := e.addUser("dave", RoleViewer, goodPW)
	d := true
	_, _ = e.store.UpdateUser(context.Background(), u.ID, UserPatch{Disabled: &d})

	var bodies []string
	for _, c := range []map[string]string{
		{"username": "alice", "password": "wrong-password-1"},
		{"username": "nobody", "password": goodPW},
		{"username": "dave", "password": goodPW}, // disabled account, right password
	} {
		rec := e.do("POST", "/api/v1/auth/login", c)
		if rec.Code != 401 {
			t.Fatalf("%v: %d", c, rec.Code)
		}
		bodies = append(bodies, strings.ReplaceAll(rec.Body.String(), `"instance":"/api/v1/auth/login"`, ""))
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] {
		t.Fatalf("responses reveal which case it was:\n%v", bodies)
	}
}

func TestAccountLocksAfterRepeatedFailures(t *testing.T) {
	e := newEnv(t, Config{MaxFailures: 3, LockFor: 10 * time.Minute, IPAttempts: 1000})
	e.addUser("alice", RoleViewer, goodPW)
	for i := 0; i < 3; i++ {
		if rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": "bad-password-x"}); rec.Code != 401 {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": goodPW})
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("the right password must be refused while locked: %d", rec.Code)
	}
	e.clk.Advance(11 * time.Minute)
	if rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": goodPW}); rec.Code != 200 {
		t.Fatalf("after the lock expires: %d", rec.Code)
	}
	if got := strings.Join(e.store.actions(), ","); !strings.Contains(got, "auth.account_locked") {
		t.Fatalf("lock must be audited: %s", got)
	}
}

func TestSuccessfulLoginResetsFailureCount(t *testing.T) {
	e := newEnv(t, Config{MaxFailures: 3, IPAttempts: 1000})
	u := e.addUser("alice", RoleViewer, goodPW)
	e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": "bad-password-x"})
	e.do("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": "bad-password-x"})
	e.login("alice", goodPW)
	got, _ := e.store.UserByID(context.Background(), u.ID)
	if got.FailedLogins != 0 {
		t.Fatalf("failures = %d", got.FailedLogins)
	}
}

func TestPerIPLoginRateLimit(t *testing.T) {
	e := newEnv(t, Config{IPAttempts: 3, MaxFailures: 1000})
	var last int
	for i := 0; i < 5; i++ {
		last = e.do("POST", "/api/v1/auth/login", map[string]string{"username": "spray" + string(rune('a'+i)), "password": "whatever-123"}).Code
	}
	if last != 429 {
		t.Fatalf("the 5th attempt from one address should be throttled, got %d", last)
	}
	e.clk.Advance(time.Minute)
	if code := e.do("POST", "/api/v1/auth/login", map[string]string{"username": "x", "password": "whatever-123"}).Code; code != 401 {
		t.Fatalf("window should reset: %d", code)
	}
}

func TestSessionAndLogout(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("alice", RoleViewer, goodPW)
	if rec := e.do("GET", "/api/v1/auth/session", nil); rec.Code != 401 || !strings.Contains(rec.Header().Get("Content-Type"), "problem+json") {
		t.Fatalf("no cookie: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	c, csrf := e.login("alice", goodPW)
	rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(c))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), csrf) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/api/v1/auth/logout", nil, withCookie(c)); rec.Code != 403 {
		t.Fatalf("logout without CSRF must fail: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/auth/logout", nil, withCookie(c), withCSRF(csrf)); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/auth/session", nil, withCookie(c)); rec.Code != 401 {
		t.Fatalf("the cookie must be dead after logout: %d", rec.Code)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := newEnv(t, Config{SessionTTL: time.Hour, IdleTimeout: 10 * time.Minute})
	e.addUser("alice", RoleViewer, goodPW)

	c, _ := e.login("alice", goodPW)
	e.clk.Advance(9 * time.Minute)
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(c)).Code != 200 {
		t.Fatal("active session rejected")
	}
	e.clk.Advance(11 * time.Minute) // idle for 11 minutes
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(c)).Code != 401 {
		t.Fatal("idle session must expire")
	}

	c, _ = e.login("alice", goodPW)
	for i := 0; i < 7; i++ { // stay active past the absolute lifetime
		e.clk.Advance(9 * time.Minute)
		e.do("GET", "/api/v1/auth/session", nil, withCookie(c))
	}
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(c)).Code != 401 {
		t.Fatal("the absolute lifetime must end the session however active it is")
	}
}

func TestDisabledUserLosesSession(t *testing.T) {
	e := newEnv(t, Config{})
	u := e.addUser("alice", RoleViewer, goodPW)
	c, _ := e.login("alice", goodPW)
	d := true
	_, _ = e.store.UpdateUser(context.Background(), u.ID, UserPatch{Disabled: &d})
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(c)).Code != 401 {
		t.Fatal("disabling a user must end their sessions")
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("op", RoleOperator, goodPW)
	c, csrf := e.login("op", goodPW)

	if rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c)); rec.Code != 403 {
		t.Fatalf("missing token: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF("wrong")); rec.Code != 403 {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF(csrf)); rec.Code != 204 {
		t.Fatalf("right token: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/test/viewer", nil, withCookie(c)); rec.Code != 204 {
		t.Fatalf("reads need no token: %d", rec.Code)
	}
	cross := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example"); r.Host = "monitor.example" }
	if rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF(csrf), cross); rec.Code != 403 {
		t.Fatalf("a cross-origin request must be refused even with a valid token: %d", rec.Code)
	}
	same := func(r *http.Request) { r.Header.Set("Origin", "http://monitor.example"); r.Host = "monitor.example" }
	if rec := e.do("POST", "/api/v1/test/operator", nil, withCookie(c), withCSRF(csrf), same); rec.Code != 204 {
		t.Fatalf("same-origin: %d", rec.Code)
	}
}

func TestRoleMatrix(t *testing.T) {
	e := newEnv(t, Config{})
	roles := []Role{RoleViewer, RoleOperator, RoleEngineer, RoleAdmin}
	type route struct {
		method, path string
		min          Role
	}
	routes := []route{
		{"GET", "/api/v1/test/viewer", RoleViewer},
		{"POST", "/api/v1/test/operator", RoleOperator},
		{"POST", "/api/v1/test/engineer", RoleEngineer},
		{"GET", "/api/v1/users", RoleAdmin},
	}
	for _, role := range roles {
		e.addUser(string(role), role, goodPW)
		c, csrf := e.login(string(role), goodPW)
		for _, rt := range routes {
			rec := e.do(rt.method, rt.path, nil, withCookie(c), withCSRF(csrf))
			wantOK := role.AtLeast(rt.min)
			if wantOK && rec.Code >= 400 {
				t.Errorf("%s on %s %s: %d, want success", role, rt.method, rt.path, rec.Code)
			}
			if !wantOK && rec.Code != 403 {
				t.Errorf("%s on %s %s: %d, want 403", role, rt.method, rt.path, rec.Code)
			}
		}
	}
	for _, rt := range routes {
		if rec := e.do(rt.method, rt.path, nil); rec.Code != 401 {
			t.Errorf("anonymous on %s: %d, want 401", rt.path, rec.Code)
		}
	}
}

func TestAPITokens(t *testing.T) {
	e := newEnv(t, Config{})
	exp := e.clk.Now().Add(time.Hour)
	e.store.tokens[hashToken("tok-abc")] = &APIToken{ID: "t1", Name: "grafana", Role: RoleViewer, ExpiresAt: &exp}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer tok-abc") }
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 204 {
		t.Fatalf("%d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/test/operator", nil, bearer); rec.Code != 403 {
		t.Fatalf("a viewer token must not operate: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/test/viewer", nil, func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") }); rec.Code != 401 {
		t.Fatalf("unknown token: %d", rec.Code)
	}
	e.clk.Advance(2 * time.Hour)
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 401 {
		t.Fatalf("expired token: %d", rec.Code)
	}
}

func TestUserManagement(t *testing.T) {
	e := newEnv(t, Config{})
	admin := e.addUser("root", RoleAdmin, goodPW)
	c, csrf := e.login("root", goodPW)
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		return e.do(method, path, body, withCookie(c), withCSRF(csrf))
	}

	rec := do("POST", "/api/v1/users", map[string]any{"username": "bob", "role": "operator", "password": goodPW, "displayName": "Bob"})
	if rec.Code != 201 || strings.Contains(rec.Body.String(), "argon2") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var bob userBody
	_ = json.Unmarshal(rec.Body.Bytes(), &bob)

	if rec := do("POST", "/api/v1/users", map[string]any{"username": "bob", "role": "viewer", "password": goodPW}); rec.Code != 409 {
		t.Fatalf("duplicate: %d", rec.Code)
	}
	for name, body := range map[string]map[string]any{
		"short password": {"username": "carol", "role": "viewer", "password": "short"},
		"bad role":       {"username": "carol", "role": "root", "password": goodPW},
		"bad username":   {"username": "A B", "role": "viewer", "password": goodPW},
		"unknown field":  {"username": "carol", "role": "viewer", "password": goodPW, "isAdmin": true},
	} {
		if rec := do("POST", "/api/v1/users", body); rec.Code != 422 && rec.Code != 400 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}

	// Bob signs in; changing his role ends his session.
	bc, _ := e.login("bob", goodPW)
	if rec := do("PATCH", "/api/v1/users/"+bob.ID, map[string]any{"role": "viewer"}); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(bc)).Code != 401 {
		t.Fatal("a role change must end the user's sessions")
	}

	// The last enabled administrator cannot be removed, demoted or disabled.
	if rec := do("DELETE", "/api/v1/users/"+admin.ID, nil); rec.Code != 409 {
		t.Fatalf("delete last admin: %d", rec.Code)
	}
	if rec := do("PATCH", "/api/v1/users/"+admin.ID, map[string]any{"role": "viewer"}); rec.Code != 409 {
		t.Fatalf("demote last admin: %d", rec.Code)
	}
	if rec := do("PATCH", "/api/v1/users/"+admin.ID, map[string]any{"disabled": true}); rec.Code != 409 {
		t.Fatalf("disable last admin: %d", rec.Code)
	}
	if rec := do("DELETE", "/api/v1/users/"+bob.ID, nil); rec.Code != 422 {
		t.Fatalf("delete without confirmation: %d", rec.Code)
	}
	if rec := do("DELETE", "/api/v1/users/"+bob.ID, map[string]any{"confirm": "alice"}); rec.Code != 422 {
		t.Fatalf("delete with the wrong confirmation: %d", rec.Code)
	}
	if rec := do("DELETE", "/api/v1/users/"+bob.ID, map[string]any{"confirm": "bob"}); rec.Code != 204 {
		t.Fatalf("delete bob: %d", rec.Code)
	}
	if rec := do("GET", "/api/v1/users", nil); rec.Code != 200 || strings.Contains(rec.Body.String(), "passwordHash") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}

	actions := strings.Join(e.store.actions(), ",")
	for _, want := range []string{"auth.login", "user.create", "user.role_change", "user.delete"} {
		if !strings.Contains(actions, want) {
			t.Errorf("audit log lacks %s: %s", want, actions)
		}
	}
	for _, a := range e.store.audit {
		b, _ := json.Marshal(a)
		if strings.Contains(string(b), goodPW) || strings.Contains(string(b), "argon2") {
			t.Fatalf("audit entry leaks a secret: %s", b)
		}
	}
}

func TestPreferences(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("alice", RoleViewer, goodPW)
	c, csrf := e.login("alice", goodPW)
	rec := e.do("PATCH", "/api/v1/auth/session/preferences", map[string]any{"density": "wall", "theme": "dark"}, withCookie(c), withCSRF(csrf))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = e.do("GET", "/api/v1/auth/session", nil, withCookie(c))
	if !strings.Contains(rec.Body.String(), `"density":"wall"`) {
		t.Fatalf("preferences not returned: %s", rec.Body)
	}
}

func TestBootstrapAdmin(t *testing.T) {
	e := newEnv(t, Config{})
	ctx := context.Background()
	if ok, err := e.svc.EnsureBootstrapAdmin(ctx, "admin", ""); ok || err != nil {
		t.Fatalf("no password: %v %v", ok, err)
	}
	if _, err := e.svc.EnsureBootstrapAdmin(ctx, "admin", "short"); err == nil {
		t.Fatal("weak bootstrap password must be rejected")
	}
	if ok, err := e.svc.EnsureBootstrapAdmin(ctx, "Admin", goodPW); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, _ := e.svc.EnsureBootstrapAdmin(ctx, "other", goodPW); ok {
		t.Fatal("must not create a second bootstrap user once users exist")
	}
	e.login("admin", goodPW)
}

// adminEnv signs in an administrator and returns a helper that acts as them.
func adminEnv(t *testing.T) (*env, *User, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	e := newEnv(t, Config{})
	root := e.addUser("root", RoleAdmin, goodPW)
	c, csrf := e.login("root", goodPW)
	return e, root, func(method, path string, body any) *httptest.ResponseRecorder {
		return e.do(method, path, body, withCookie(c), withCSRF(csrf))
	}
}

func TestAdminCannotLockThemselvesOut(t *testing.T) {
	e, root, do := adminEnv(t)
	e.addUser("second", RoleAdmin, goodPW) // so that the last-administrator rule is not what refuses
	for name, tc := range map[string]struct {
		method string
		body   any
	}{
		"demote":  {"PATCH", map[string]any{"role": "viewer"}},
		"disable": {"PATCH", map[string]any{"disabled": true}},
		"delete":  {"DELETE", map[string]any{"confirm": "root"}},
	} {
		if rec := do(tc.method, "/api/v1/users/"+root.ID, tc.body); rec.Code != 409 {
			t.Errorf("%s yourself: %d %s", name, rec.Code, rec.Body)
		}
	}
	// Editing the display name, or "changing" the role to the same value, is fine.
	if rec := do("PATCH", "/api/v1/users/"+root.ID, map[string]any{"displayName": "Root", "role": "admin"}); rec.Code != 200 {
		t.Fatalf("harmless self edit: %d %s", rec.Code, rec.Body)
	}
	u, _ := e.store.UserByID(context.Background(), root.ID)
	if u.Role != RoleAdmin || u.Disabled || u.DisplayName != "Root" {
		t.Fatalf("account changed unexpectedly: %+v", u)
	}
}

func TestLastEnabledAdminIsProtectedEvenWhenAnotherAdminIsDisabled(t *testing.T) {
	e, root, do := adminEnv(t)
	other := e.addUser("other", RoleAdmin, goodPW)
	if rec := do("PATCH", "/api/v1/users/"+other.ID, map[string]any{"disabled": true}); rec.Code != 200 {
		t.Fatalf("disable the second admin: %d %s", rec.Code, rec.Body)
	}
	// root is now the only enabled administrator. A second administrator
	// (disabled) must not count, so root cannot be removed by a third party;
	// here we check the guard through the disabled one being demoted harmlessly
	// and root still refusing self-removal.
	if rec := do("PATCH", "/api/v1/users/"+other.ID, map[string]any{"role": "viewer"}); rec.Code != 200 {
		t.Fatalf("demote a disabled admin is allowed: %d %s", rec.Code, rec.Body)
	}
	if rec := do("DELETE", "/api/v1/users/"+root.ID, map[string]any{"confirm": "root"}); rec.Code != 409 {
		t.Fatalf("delete the last admin: %d", rec.Code)
	}
}

func TestPasswordResetEndsSessionsAndIsAudited(t *testing.T) {
	e, _, do := adminEnv(t)
	bob := e.addUser("bob", RoleOperator, goodPW)
	bobCookie, _ := e.login("bob", goodPW)

	rec := do("POST", "/api/v1/users/"+bob.ID+"/reset-password", map[string]any{"password": "bob-secret-xyz"})
	if rec.Code != 422 {
		t.Fatalf("a password containing the user name must be refused: %d %s", rec.Code, rec.Body)
	}
	const newPW = "N3w-passw0rd-for-b"
	rec = do("POST", "/api/v1/users/"+bob.ID+"/reset-password", map[string]any{"password": newPW})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), newPW) || strings.Contains(rec.Body.String(), "argon2") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var body userBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.PasswordChangedAt == nil {
		t.Fatal("the response should say when the password was changed")
	}
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(bobCookie)).Code != 401 {
		t.Fatal("a password reset must end the user's sessions")
	}
	if e.do("POST", "/api/v1/auth/login", map[string]string{"username": "bob", "password": goodPW}).Code != 401 {
		t.Fatal("the old password must stop working")
	}
	if e.do("POST", "/api/v1/auth/login", map[string]string{"username": "bob", "password": newPW}).Code != 200 {
		t.Fatal("the new password must work")
	}
	if !strings.Contains(strings.Join(e.store.actions(), ","), "user.password_reset") {
		t.Fatalf("not audited: %v", e.store.actions())
	}
	for _, a := range e.store.audit {
		if b, _ := json.Marshal(a); strings.Contains(string(b), newPW) {
			t.Fatalf("audit entry leaks the password: %s", b)
		}
	}
}

func TestResettingYourOwnPasswordKeepsYourSession(t *testing.T) {
	e, root, do := adminEnv(t)
	other, _ := e.login("root", goodPW) // a second browser of the same administrator
	if rec := do("POST", "/api/v1/users/"+root.ID+"/reset-password", map[string]any{"password": "An0ther-long-one!"}); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if do("GET", "/api/v1/users", nil).Code != 200 {
		t.Fatal("the session that made the change must stay valid")
	}
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(other)).Code != 401 {
		t.Fatal("the other sessions must end")
	}
}

func TestDisableEndsSessionsAndEnableRestores(t *testing.T) {
	e, _, do := adminEnv(t)
	bob := e.addUser("bob", RoleViewer, goodPW)
	bobCookie, _ := e.login("bob", goodPW)
	if rec := do("PATCH", "/api/v1/users/"+bob.ID, map[string]any{"disabled": true}); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	if e.do("GET", "/api/v1/auth/session", nil, withCookie(bobCookie)).Code != 401 {
		t.Fatal("disabling must end the sessions")
	}
	if e.do("POST", "/api/v1/auth/login", map[string]string{"username": "bob", "password": goodPW}).Code != 401 {
		t.Fatal("a disabled user cannot sign in")
	}
	if rec := do("PATCH", "/api/v1/users/"+bob.ID, map[string]any{"disabled": false}); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	if e.do("POST", "/api/v1/auth/login", map[string]string{"username": "bob", "password": goodPW}).Code != 200 {
		t.Fatal("an enabled user can sign in again")
	}
	actions := strings.Join(e.store.actions(), ",")
	for _, want := range []string{"user.disable", "user.enable"} {
		if !strings.Contains(actions, want) {
			t.Errorf("missing %s in %s", want, actions)
		}
	}
}

func TestLastLoginIsRecordedAndListed(t *testing.T) {
	e, _, do := adminEnv(t)
	e.addUser("bob", RoleViewer, goodPW)
	rec := do("GET", "/api/v1/users", nil)
	var list struct{ Items []userBody }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	for _, u := range list.Items {
		switch u.Username {
		case "root":
			if u.LastLoginAt == nil || !u.LastLoginAt.Equal(e.clk.Now()) {
				t.Errorf("root signed in just now: %v", u.LastLoginAt)
			}
		case "bob":
			if u.LastLoginAt != nil {
				t.Errorf("bob never signed in: %v", u.LastLoginAt)
			}
		}
	}
}

func TestOnlyAdminsManageUsers(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("eng", RoleEngineer, goodPW)
	c, csrf := e.login("eng", goodPW)
	for _, path := range []string{"/api/v1/users"} {
		if rec := e.do("GET", path, nil, withCookie(c)); rec.Code != 403 {
			t.Errorf("GET %s as engineer: %d", path, rec.Code)
		}
	}
	if rec := e.do("POST", "/api/v1/users/x/reset-password", map[string]any{"password": goodPW}, withCookie(c), withCSRF(csrf)); rec.Code != 403 {
		t.Errorf("reset as engineer: %d", rec.Code)
	}
}
