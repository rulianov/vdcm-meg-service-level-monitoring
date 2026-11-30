package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

func (m *memStore) CreateToken(_ context.Context, t *APIToken, hash, createdBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	t.ID = fmt.Sprintf("t%d", m.seq)
	t.CreatedAt = time.Unix(1_700_000_000, 0)
	c := *t
	if u := m.users[createdBy]; u != nil {
		c.CreatedBy = u.Username
	}
	m.tokens[hash] = &c
	return nil
}

func (m *memStore) ListTokens(context.Context) ([]APIToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []APIToken
	for _, t := range m.tokens {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *memStore) DeleteToken(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, t := range m.tokens {
		if t.ID == id {
			delete(m.tokens, h)
			return nil
		}
	}
	return ErrNotFound
}

func TestAPITokenLifecycle(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("root-admin", RoleAdmin, goodPW)
	e.addUser("eng", RoleEngineer, goodPW)
	c, csrf := e.login("root-admin", goodPW)
	admin := func(method, path string, body any) (int, string) {
		rec := e.do(method, path, body, withCookie(c), withCSRF(csrf))
		return rec.Code, rec.Body.String()
	}

	code, body := admin("POST", "/api/v1/api-tokens", map[string]any{"name": "grafana", "role": "viewer", "expiresInDays": 30})
	if code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	var created struct {
		Token string    `json:"token"`
		Item  tokenBody `json:"item"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	if !strings.HasPrefix(created.Token, TokenPrefix) || len(created.Token) < 40 || created.Item.Role != RoleViewer || created.Item.ExpiresAt == nil {
		t.Fatalf("%+v", created)
	}
	if want := e.clk.Now().Add(30 * 24 * time.Hour); !created.Item.ExpiresAt.Equal(want) {
		t.Errorf("expiry %v, want %v", created.Item.ExpiresAt, want)
	}

	// The value works as a bearer token, with the token's role.
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+created.Token) }
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 204 {
		t.Fatalf("new token: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/test/operator", nil, bearer); rec.Code != 403 {
		t.Fatalf("a viewer token must not operate: %d", rec.Code)
	}

	// Only the hash is stored, and the value is never shown again.
	for h, tok := range e.store.tokens {
		if h == created.Token || strings.Contains(h, created.Token) || h != hashToken(created.Token) {
			t.Errorf("stored key %q for %+v", h, tok)
		}
	}
	code, body = admin("GET", "/api/v1/api-tokens", nil)
	if code != 200 || strings.Contains(body, created.Token) || strings.Contains(body, hashToken(created.Token)) || !strings.Contains(body, "grafana") {
		t.Fatalf("list: %d %s", code, body)
	}
	for _, a := range e.store.audit {
		if b, _ := json.Marshal(a); strings.Contains(string(b), created.Token) || strings.Contains(string(b), hashToken(created.Token)) {
			t.Errorf("audit entry %s holds the token", a.Action)
		}
	}
	if got := strings.Join(e.store.actions(), ","); !strings.Contains(got, "token.create") {
		t.Errorf("token.create not audited: %s", got)
	}

	// Validation and uniqueness.
	for name, req := range map[string]map[string]any{
		"no name":       {"role": "viewer"},
		"bad name":      {"name": "<script>", "role": "viewer"},
		"bad role":      {"name": "x", "role": "root"},
		"no role":       {"name": "x"},
		"never expires": {"name": "x", "role": "viewer", "expiresInDays": 0},
		"too long":      {"name": "x", "role": "viewer", "expiresInDays": 4000},
		"unknown field": {"name": "x", "role": "viewer", "token": "mine"},
	} {
		if code, body := admin("POST", "/api/v1/api-tokens", req); code != 422 && code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := admin("POST", "/api/v1/api-tokens", map[string]any{"name": "GRAFANA", "role": "viewer"}); code != 409 {
		t.Errorf("duplicate name: %d", code)
	}
	// A token without an expiry in the request still gets one.
	code, body = admin("POST", "/api/v1/api-tokens", map[string]any{"name": "default-expiry", "role": "operator"})
	var def struct{ Item tokenBody }
	_ = json.Unmarshal([]byte(body), &def)
	if code != 201 || def.Item.ExpiresAt == nil || !def.Item.ExpiresAt.Equal(e.clk.Now().Add(90*24*time.Hour)) {
		t.Errorf("default expiry: %d %s", code, body)
	}

	// Revoking needs the name; afterwards the value is dead.
	if code, _ := admin("DELETE", "/api/v1/api-tokens/"+created.Item.ID, nil); code != 422 {
		t.Errorf("revoke without confirmation: %d", code)
	}
	if code, _ := admin("DELETE", "/api/v1/api-tokens/"+created.Item.ID, map[string]any{"confirm": "other"}); code != 422 {
		t.Errorf("revoke with the wrong name: %d", code)
	}
	if code, body := admin("DELETE", "/api/v1/api-tokens/"+created.Item.ID, map[string]any{"confirm": "grafana"}); code != 204 {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 401 {
		t.Errorf("a revoked token must stop working: %d", rec.Code)
	}
	if code, _ := admin("DELETE", "/api/v1/api-tokens/"+created.Item.ID, map[string]any{"confirm": "grafana"}); code != 404 {
		t.Errorf("revoking twice: %d", code)
	}
}

func TestOnlySignedInAdminsManageTokens(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	e.addUser("eng", RoleEngineer, goodPW)
	ec, ecsrf := e.login("eng", goodPW)
	ac, acsrf := e.login("admin", goodPW)

	for _, tc := range []struct{ method, path string }{{"GET", "/api/v1/api-tokens"}, {"POST", "/api/v1/api-tokens"}, {"DELETE", "/api/v1/api-tokens/t1"}} {
		if rec := e.do(tc.method, tc.path, nil, withCookie(ec), withCSRF(ecsrf)); rec.Code != 403 {
			t.Errorf("engineer %s %s: %d", tc.method, tc.path, rec.Code)
		}
		if rec := e.do(tc.method, tc.path, nil); rec.Code != 401 {
			t.Errorf("anonymous %s %s: %d", tc.method, tc.path, rec.Code)
		}
	}
	if rec := e.do("POST", "/api/v1/api-tokens", map[string]any{"name": "ci", "role": "viewer"}, withCookie(ac)); rec.Code != 403 {
		t.Errorf("creating a token needs the CSRF token: %d", rec.Code)
	}

	// An admin-role API token cannot mint or revoke tokens.
	rec := e.do("POST", "/api/v1/api-tokens", map[string]any{"name": "ci", "role": "admin", "expiresInDays": 5}, withCookie(ac), withCSRF(acsrf))
	var created struct{ Token string }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+created.Token) }
	if rec := e.do("GET", "/api/v1/api-tokens", nil, bearer); rec.Code != 200 {
		t.Errorf("an admin token may list: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/api-tokens", map[string]any{"name": "more", "role": "admin"}, bearer); rec.Code != 403 {
		t.Errorf("a token must not mint tokens: %d", rec.Code)
	}
	if rec := e.do("DELETE", "/api/v1/api-tokens/anything", map[string]any{"confirm": "ci"}, bearer); rec.Code != 403 {
		t.Errorf("a token must not revoke tokens: %d", rec.Code)
	}
}

func TestExpiredTokenIsRefused(t *testing.T) {
	e := newEnv(t, Config{})
	e.addUser("admin", RoleAdmin, goodPW)
	c, csrf := e.login("admin", goodPW)
	rec := e.do("POST", "/api/v1/api-tokens", map[string]any{"name": "short", "role": "viewer", "expiresInDays": 1}, withCookie(c), withCSRF(csrf))
	var created struct{ Token string }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+created.Token) }
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	e.clk.Advance(25 * time.Hour)
	if rec := e.do("GET", "/api/v1/test/viewer", nil, bearer); rec.Code != 401 {
		t.Fatalf("expired: %d", rec.Code)
	}
}
