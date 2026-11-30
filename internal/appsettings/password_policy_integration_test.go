//go:build integration

package appsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// Fake test strings only: none of these is a real password.
const (
	fakeStrong  = "Fake-Strong-Test-Phrase-001"
	fakeSimple  = "1234"
	fakeSimple2 = "x"
)

type pwEnv struct {
	t   *testing.T
	st  *Store
	svc *auth.Service
	mux *http.ServeMux
}

type session struct {
	cookie *http.Cookie
	csrf   string
}

func (e *pwEnv) do(method, path string, body any, s *session, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.RemoteAddr = "10.1.2.3:5555"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s != nil {
		req.AddCookie(s.cookie)
		req.Header.Set("X-CSRF-Token", s.csrf)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *pwEnv) login(name, pw string) (*session, int) {
	e.t.Helper()
	rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw}, nil, nil)
	if rec.Code != 200 {
		return nil, rec.Code
	}
	var b struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.DefaultCookieName {
			return &session{c, b.CSRFToken}, 200
		}
	}
	e.t.Fatal("no session cookie")
	return nil, 0
}

type policyBody struct {
	auth.PasswordPolicy
	Custom    bool                `json:"custom"`
	UpdatedBy string              `json:"updatedBy"`
	Defaults  auth.PasswordPolicy `json:"defaults"`
	Simple    auth.PasswordPolicy `json:"simple"`
	ETag      string              `json:"etag"`
}

func TestPasswordPolicySettingEndToEnd(t *testing.T) {
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exec := func(q string, a ...any) { _, _ = pool.Exec(ctx, q, a...) }
	clean := func() {
		exec(`DELETE FROM app_setting WHERE key = 'password_policy'`)
		exec(`DELETE FROM audit_log WHERE action LIKE 'settings.password_policy.%' OR (action LIKE 'user.%' AND target LIKE 'pp-%')`)
		exec(`DELETE FROM app_user WHERE username LIKE 'pp-%'`)
	}
	clean()
	t.Cleanup(clean)

	pg := auth.NewPGStore(pool)
	svc := auth.NewService(pg, clock.Real{}, auth.Config{IPAttempts: 100000}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	st := &Store{Pool: pool}
	svc.SetPolicySource(PolicySource{Store: st})
	mux := http.NewServeMux()
	auth.NewHandlers(svc).Register(mux)
	(&Handlers{Auth: svc, Store: st}).Register(mux)
	e := &pwEnv{t: t, st: st, svc: svc, mux: mux}

	hash, err := auth.HashPassword(fakeStrong)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		name string
		role auth.Role
	}{{"pp-admin", auth.RoleAdmin}, {"pp-eng", auth.RoleEngineer}, {"pp-op", auth.RoleOperator}, {"pp-view", auth.RoleViewer}} {
		if err := pg.CreateUser(ctx, &auth.User{Username: u.name, Role: u.role, PasswordHash: hash}); err != nil {
			t.Fatal(err)
		}
	}
	admin, code := e.login("pp-admin", fakeStrong)
	if admin == nil {
		t.Fatalf("login: %d", code)
	}
	eng, _ := e.login("pp-eng", fakeStrong)
	op, _ := e.login("pp-op", fakeStrong)
	view, _ := e.login("pp-view", fakeStrong)

	const path = "/api/v1/settings/password-policy"
	read := func(s *session) (policyBody, *httptest.ResponseRecorder) {
		rec := e.do("GET", path, nil, s, nil)
		var b policyBody
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		return b, rec
	}

	// Who may read: engineers and administrators. Who may change: administrators.
	if _, rec := read(view); rec.Code != 403 {
		t.Fatalf("a viewer reads the policy: %d", rec.Code)
	}
	if _, rec := read(op); rec.Code != 403 {
		t.Fatalf("an operator reads the policy: %d", rec.Code)
	}
	if rec := e.do("GET", path, nil, nil, nil); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	cur, rec := read(eng)
	if rec.Code != 200 {
		t.Fatalf("an engineer reads the policy: %d", rec.Code)
	}
	if cur.PasswordPolicy != auth.DefaultPasswordPolicy() || cur.Custom || cur.Defaults != auth.DefaultPasswordPolicy() || cur.Simple != auth.SimplePasswordPolicy() {
		t.Fatalf("before any change the current values are the defaults: %s", rec.Body)
	}
	if rec.Header().Get("ETag") == "" || rec.Header().Get("ETag") != cur.ETag {
		t.Fatalf("the ETag is in the header and the body: %q %q", rec.Header().Get("ETag"), cur.ETag)
	}
	simple := auth.SimplePasswordPolicy()
	for name, s := range map[string]*session{"engineer": eng, "operator": op, "viewer": view} {
		if rec := e.do("PUT", path, simple, s, map[string]string{"If-Match": cur.ETag}); rec.Code != 403 {
			t.Fatalf("%s changes the policy: %d", name, rec.Code)
		}
	}
	if rec := e.do("PUT", path, simple, admin, nil); rec.Code != 428 {
		t.Fatalf("PUT without If-Match: %d", rec.Code)
	}
	if rec := e.do("PUT", path, auth.PasswordPolicy{MinLength: 0, MaxLength: 256}, admin, map[string]string{"If-Match": cur.ETag}); rec.Code != 422 || !strings.Contains(rec.Body.String(), "minLength") {
		t.Fatalf("an invalid policy: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("PUT", path, simple, admin, map[string]string{"If-Match": `"stale"`}); rec.Code != 412 {
		t.Fatalf("a stale ETag: %d", rec.Code)
	}
	if got, _ := read(admin); got.Custom {
		t.Fatal("refused changes store nothing")
	}

	// Before the change a simple password is refused when a user is created, with a message that never echoes it.
	create := map[string]any{"username": "pp-simple", "role": "viewer", "password": fakeSimple}
	rec = e.do("POST", "/api/v1/users", create, admin, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "at least 12 characters") || strings.Contains(rec.Body.String(), fakeSimple+`"`) {
		t.Fatalf("a simple password under the default policy: %d %s", rec.Code, rec.Body)
	}

	// An administrator relaxes it: the response carries the new values, who and when, and a new ETag.
	rec = e.do("PUT", path, simple, admin, map[string]string{"If-Match": cur.ETag})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	var after policyBody
	_ = json.Unmarshal(rec.Body.Bytes(), &after)
	if after.PasswordPolicy != simple || !after.Custom || after.UpdatedBy != "pp-admin" || after.ETag == cur.ETag || after.Defaults != auth.DefaultPasswordPolicy() {
		t.Fatalf("%s", rec.Body)
	}
	// The same ETag cannot be used twice: this is the conflict an editor with a stale form gets.
	if rec := e.do("PUT", path, auth.DefaultPasswordPolicy(), admin, map[string]string{"If-Match": cur.ETag}); rec.Code != 412 {
		t.Fatalf("second writer with the old ETag: %d", rec.Code)
	}
	if got, _ := read(eng); got.PasswordPolicy != simple {
		t.Fatalf("the engineer sees the stored policy: %+v", got)
	}

	// Effective at once, with no restart: the same request that was refused now succeeds.
	if rec := e.do("POST", "/api/v1/users", create, admin, nil); rec.Code != 201 {
		t.Fatalf("a simple password after relaxing: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), fakeSimple+`"`) || strings.Contains(strings.ToLower(rec.Body.String()), "hash") {
		t.Fatalf("the API returned a secret: %s", rec.Body)
	}
	if s, c := e.login("pp-simple", fakeSimple); s == nil {
		t.Fatalf("the user signs in with the simple password: %d", c)
	}
	var simpleID string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM app_user WHERE username = 'pp-simple'`).Scan(&simpleID)
	if rec := e.do("POST", "/api/v1/users/"+simpleID+"/reset-password", map[string]string{"password": fakeSimple2}, admin, nil); rec.Code != 200 {
		t.Fatalf("reset to a one-character password: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/api/v1/users/"+simpleID+"/reset-password", map[string]string{"password": ""}, admin, nil); rec.Code != 422 {
		t.Fatalf("an empty password is never accepted: %d", rec.Code)
	}

	// Not retroactive: the strong password of an existing user keeps working, and login never applies the policy.
	if s, c := e.login("pp-view", fakeStrong); s == nil {
		t.Fatalf("an existing strong password: %d", c)
	}
	if s, _ := e.login("pp-simple", "wrong"); s != nil {
		t.Fatal("a wrong password still fails")
	}

	// Tightening it again is immediate too, and a password stored under the relaxed policy keeps signing in.
	cur2, _ := read(admin)
	if rec := e.do("PUT", path, auth.DefaultPasswordPolicy(), admin, map[string]string{"If-Match": cur2.ETag}); rec.Code != 200 {
		t.Fatalf("reset to defaults: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", "/api/v1/users", map[string]any{"username": "pp-again", "role": "viewer", "password": fakeSimple}, admin, nil); rec.Code != 422 {
		t.Fatalf("after the reset to defaults: %d", rec.Code)
	}
	if s, c := e.login("pp-simple", fakeSimple2); s == nil {
		t.Fatalf("a password set under the relaxed policy still signs in after tightening: %d", c)
	}

	// A hand-edited row that does not validate falls back to the strict default and weakens nothing.
	exec(`UPDATE app_setting SET value = '{"minLength":0,"maxLength":9999}' WHERE key = 'password_policy'`)
	if got, _ := read(admin); got.PasswordPolicy != auth.DefaultPasswordPolicy() || got.Custom {
		t.Fatalf("an invalid stored value: %+v", got)
	}
	if rec := e.do("POST", "/api/v1/users", map[string]any{"username": "pp-bad", "role": "viewer", "password": fakeSimple}, admin, nil); rec.Code != 422 {
		t.Fatalf("an invalid stored policy must not weaken the check: %d", rec.Code)
	}

	// Audit: who, what, when; the numbers are readable; no password anywhere.
	rows, err := pool.Query(ctx, `SELECT actor, action, target, coalesce(before::text,''), coalesce(after::text,''), at FROM audit_log
		WHERE action LIKE 'settings.password_policy.%' OR (action LIKE 'user.%' AND target LIKE 'pp-%') ORDER BY at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var policyAudits int
	var all strings.Builder
	for rows.Next() {
		var actor, action, target, before, afterJSON string
		var at any
		if err := rows.Scan(&actor, &action, &target, &before, &afterJSON, &at); err != nil {
			t.Fatal(err)
		}
		all.WriteString(before + afterJSON + target)
		if action == "settings.password_policy.update" {
			policyAudits++
			if actor != "pp-admin" || target != "app_setting:password_policy" || at == nil {
				t.Fatalf("who/what/when: %s %s %v", actor, target, at)
			}
			// The first change went from the default (12) to the simple preset (1); the second back again.
			wantBefore, wantAfter := `"minLength": 12`, `"minLength": 1,`
			if policyAudits == 2 {
				wantBefore, wantAfter = wantAfter, wantBefore
			}
			if !strings.Contains(before, wantBefore) || !strings.Contains(afterJSON, wantAfter) {
				t.Fatalf("the audit entry shows the old and the new values (%d): %s -> %s", policyAudits, before, afterJSON)
			}
			if strings.Contains(before+afterJSON, "[redacted]") {
				t.Fatalf("a policy number was masked: %s %s", before, afterJSON)
			}
		}
	}
	if policyAudits != 2 {
		t.Fatalf("two successful changes, two audit entries, got %d", policyAudits)
	}
	for _, secret := range []string{fakeStrong, fakeSimple + `"`, `"` + fakeSimple2 + `"`, "argon2"} {
		if strings.Contains(all.String(), secret) {
			t.Fatalf("an audit entry holds a secret (%q): %s", secret, all.String())
		}
	}

	// Two writers racing on the same ETag: exactly one wins.
	exec(`DELETE FROM app_setting WHERE key = 'password_policy'`)
	cur3, _ := read(admin)
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := auth.SimplePasswordPolicy()
			p.MinLength = i + 1
			codes[i] = e.do("PUT", path, p, admin, map[string]string{"If-Match": cur3.ETag}).Code
		}()
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == 200 {
			ok++
		} else if c != 412 {
			t.Fatalf("unexpected status %d", c)
		}
	}
	if ok != 1 {
		t.Fatalf("one writer wins a race on one ETag, got %d: %v", ok, codes)
	}
}
