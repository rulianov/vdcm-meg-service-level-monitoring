package appsettings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

// roleGuard enforces the minimum role from the X-Role header, so that the unit tests can see which
// handlers refuse which role without a database or a session.
type roleGuard struct{ audits int }

func (g *roleGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.Role(r.Header.Get("X-Role")).AtLeast(min) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

func (g *roleGuard) Audit(_ context.Context, _ *auth.Principal, _, _ string, _, _ any) { g.audits++ }

func TestPasswordPolicyETagFollowsTheValue(t *testing.T) {
	d := auth.DefaultPasswordPolicy()
	if PasswordPolicyETag(d) != PasswordPolicyETag(auth.DefaultPasswordPolicy()) {
		t.Fatal("the ETag of a value is stable")
	}
	changed := d
	changed.MinLength = 1
	if PasswordPolicyETag(d) == PasswordPolicyETag(changed) {
		t.Fatal("a change must change the ETag")
	}
	if e := PasswordPolicyETag(d); !strings.HasPrefix(e, `"`) || !strings.HasSuffix(e, `"`) {
		t.Fatalf("a strong ETag is quoted: %s", e)
	}
}

func TestPasswordPolicyPutIsRefusedBeforeTheStoreIsTouched(t *testing.T) {
	g := &roleGuard{}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux) // no pool: reaching the store would panic
	put := func(role, ifMatch, body string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/password-policy", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Role", role)
		if ifMatch != "" {
			req.Header.Set("If-Match", ifMatch)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	valid := `{"minLength":1,"maxLength":256,"minClasses":0,"skipClassesFrom":0,"rejectUsernameInPassword":true}`
	for _, role := range []string{"viewer", "operator", "engineer"} {
		if c := put(role, `"x"`, valid); c != http.StatusForbidden {
			t.Errorf("%s may not change the policy: %d", role, c)
		}
	}
	if c := put("admin", "", valid); c != http.StatusPreconditionRequired {
		t.Errorf("If-Match is required: %d", c)
	}
	for name, body := range map[string]string{
		"min zero":        `{"minLength":0,"maxLength":256}`,
		"min too big":     `{"minLength":129,"maxLength":256}`,
		"max too big":     `{"minLength":1,"maxLength":257}`,
		"max below min":   `{"minLength":20,"maxLength":10}`,
		"classes":         `{"minLength":1,"maxLength":256,"minClasses":5}`,
		"empty object":    `{}`,
		"unknown field":   `{"minLength":1,"maxLength":256,"nope":true}`,
		"wrong type":      `{"minLength":"1","maxLength":256}`,
		"negative length": `{"minLength":-1,"maxLength":256}`,
	} {
		if c := put("admin", `"x"`, body); c != http.StatusUnprocessableEntity && c != http.StatusBadRequest {
			t.Errorf("%s: %d", name, c)
		}
	}
	if g.audits != 0 {
		t.Fatalf("a refused change must not be audited: %d", g.audits)
	}
}

func TestPasswordPolicyGetNeedsAnEngineer(t *testing.T) {
	mux := http.NewServeMux()
	(&Handlers{Auth: &roleGuard{}, Store: &Store{}}).Register(mux)
	for _, role := range []string{"", "viewer", "operator"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/password-policy", nil)
		req.Header.Set("X-Role", role)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%q: %d", role, rec.Code)
		}
	}
}
