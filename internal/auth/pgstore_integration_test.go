//go:build integration

package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return d
}

func suffix() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Full sign-in flow against the real database: users, sessions, lock-out,
// audit rows and cleanup.
func TestPGStoreEndToEnd(t *testing.T) {
	ctx := context.Background()
	d := dsn(t)
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := NewPGStore(pool)
	svc := NewService(st, clock.Real{}, Config{MaxFailures: 3, IPAttempts: 1000}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	NewHandlers(svc).Register(mux)

	name := "it-" + suffix()
	pw := "a-long-test-password"
	h, _ := HashPassword(pw)
	u := &User{Username: name, Role: RoleAdmin, PasswordHash: h, DisplayName: "Integration"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM app_user WHERE username=$1`, name)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE actor=$1 OR target=$1`, name)
	})
	if err := st.CreateUser(ctx, &User{Username: name, Role: RoleViewer}); err != ErrConflict {
		t.Fatalf("duplicate user: %v", err)
	}

	do := func(method, path string, body any, mods ...func(*http.Request)) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = strings.NewReader(string(b))
		}
		r := httptest.NewRequest(method, path, rdr)
		r.RemoteAddr = "10.9.9.9:1"
		for _, m := range mods {
			m(r)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}

	rec := do("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": pw})
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	var sb sessionBody
	_ = json.Unmarshal(rec.Body.Bytes(), &sb)
	cookie := cookieOf(rec)
	if sb.User.Username != name || sb.Role != RoleAdmin || cookie == nil {
		t.Fatalf("%+v", sb)
	}
	rec = do("GET", "/api/v1/auth/session", nil, withCookie(cookie))
	if rec.Code != 200 {
		t.Fatalf("session: %d %s", rec.Code, rec.Body)
	}

	// Preferences round-trip through jsonb.
	if rec := do("PATCH", "/api/v1/auth/session/preferences", map[string]any{"density": "wall"}, withCookie(cookie), withCSRF(sb.CSRFToken)); rec.Code != 200 {
		t.Fatalf("prefs: %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/v1/auth/session", nil, withCookie(cookie)); !strings.Contains(rec.Body.String(), `"density":"wall"`) {
		t.Fatalf("preferences lost: %s", rec.Body)
	}

	// User administration, including the last-admin guard (other admins may exist in this DB, so only create/update/delete is checked).
	rec = do("POST", "/api/v1/users", map[string]any{"username": name + "-v", "role": "viewer", "password": pw}, withCookie(cookie), withCSRF(sb.CSRFToken))
	if rec.Code != 201 {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body)
	}
	var nu userBody
	_ = json.Unmarshal(rec.Body.Bytes(), &nu)
	// A new account has never signed in; a reset stores when the password changed (migration 00012).
	if nu.LastLoginAt != nil || nu.PasswordChangedAt != nil {
		t.Fatalf("a new user has neither: %+v", nu)
	}
	if rec := do("POST", "/api/v1/users/"+nu.ID+"/reset-password", map[string]any{"password": "Another-Long-Pass-9"}, withCookie(cookie), withCSRF(sb.CSRFToken)); rec.Code != 200 {
		t.Fatalf("reset password: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/v1/auth/login", map[string]string{"username": name + "-v", "password": "Another-Long-Pass-9"}); rec.Code != 200 {
		t.Fatalf("sign in with the reset password: %d", rec.Code)
	}
	reread, err := st.UserByID(ctx, nu.ID)
	if err != nil || reread.LastLoginAt == nil || reread.PasswordChangedAt == nil {
		t.Fatalf("last login and password change must be stored: %+v %v", reread, err)
	}
	if rec := do("DELETE", "/api/v1/users/"+nu.ID, map[string]any{"confirm": name + "-v"}, withCookie(cookie), withCSRF(sb.CSRFToken)); rec.Code != 204 {
		t.Fatalf("delete user: %d", rec.Code)
	}

	// Lock-out persists in the database.
	other := "it-lock-" + suffix()
	oh, _ := HashPassword(pw)
	ou := &User{Username: other, Role: RoleViewer, PasswordHash: oh}
	_ = st.CreateUser(ctx, ou)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM app_user WHERE username=$1`, other) })
	for i := 0; i < 3; i++ {
		do("POST", "/api/v1/auth/login", map[string]string{"username": other, "password": "wrong-password-1"})
	}
	if rec := do("POST", "/api/v1/auth/login", map[string]string{"username": other, "password": pw}); rec.Code != 429 {
		t.Fatalf("locked account: %d", rec.Code)
	}
	got, _ := st.UserByUsername(ctx, other)
	if got.LockedUntil == nil || got.LockedUntil.Before(time.Now()) {
		t.Fatalf("lock not stored: %+v", got)
	}

	// Logout kills the session; the audit trail has the events.
	if rec := do("POST", "/api/v1/auth/logout", nil, withCookie(cookie), withCSRF(sb.CSRFToken)); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := do("GET", "/api/v1/auth/session", nil, withCookie(cookie)); rec.Code != 401 {
		t.Fatalf("session after logout: %d", rec.Code)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor=$1 AND action IN ('auth.login','auth.logout','user.create','user.password_reset')`, name).Scan(&n)
	if n < 4 {
		t.Fatalf("audit rows = %d, want at least 4", n)
	}
	var leaked int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE (before::text || after::text) ILIKE '%argon2%' OR (before::text || after::text) ILIKE '%'||$1||'%'`, pw).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("audit log contains a password or hash")
	}

	// Expired sessions are cleaned up.
	if err := st.CreateSession(ctx, &Session{ID: "expired-" + suffix(), UserID: u.ID, CSRFToken: "x", CreatedAt: time.Now().Add(-48 * time.Hour),
		ExpiresAt: time.Now().Add(-24 * time.Hour), LastSeen: time.Now().Add(-48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.DeleteExpiredSessions(ctx, time.Now()); err != nil || n < 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
}

// API tokens against the real database: only the hash is stored, listing never
// shows a value, and a revoked token stops authenticating.
func TestPGTokens(t *testing.T) {
	ctx := context.Background()
	d := dsn(t)
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := NewPGStore(pool)

	h, _ := HashPassword("a-long-test-password")
	admin := &User{Username: "tok-" + suffix(), Role: RoleAdmin, PasswordHash: h}
	if err := st.CreateUser(ctx, admin); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.DeleteUser(ctx, admin.ID) }()

	value := TokenPrefix + suffix() + suffix()
	exp := time.Now().Add(time.Hour)
	tok := &APIToken{Name: "it-" + suffix(), Role: RoleOperator, ExpiresAt: &exp}
	if err := st.CreateToken(ctx, tok, hashToken(value), admin.ID); err != nil || tok.ID == "" || tok.CreatedAt.IsZero() {
		t.Fatalf("%+v %v", tok, err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM api_token WHERE id::text=$1`, tok.ID).Scan(&stored); err != nil || stored != hashToken(value) || strings.Contains(stored, value) {
		t.Fatalf("stored %q: %v", stored, err)
	}
	got, err := st.TokenByHash(ctx, hashToken(value))
	if err != nil || got.Role != RoleOperator || got.Name != tok.Name {
		t.Fatalf("%+v %v", got, err)
	}
	list, err := st.ListTokens(ctx)
	found := false
	for _, x := range list {
		if x.ID == tok.ID {
			found = x.CreatedBy == admin.Username && x.LastUsed != nil
		}
	}
	if err != nil || !found {
		t.Fatalf("list: %+v %v", list, err)
	}
	// A second use within the minute does not write the row again.
	var first, second time.Time
	if err := pool.QueryRow(ctx, `SELECT last_used FROM api_token WHERE id::text=$1`, tok.ID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TokenByHash(ctx, hashToken(value)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT last_used FROM api_token WHERE id::text=$1`, tok.ID).Scan(&second); err != nil || !second.Equal(first) {
		t.Fatalf("last_used rewritten within a minute: %v -> %v (%v)", first, second, err)
	}
	if err := st.DeleteToken(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TokenByHash(ctx, hashToken(value)); err != ErrNotFound {
		t.Fatalf("revoked token still resolves: %v", err)
	}
	if err := st.DeleteToken(ctx, tok.ID); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
}
