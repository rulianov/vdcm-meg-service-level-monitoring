package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/api/secure"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// routeRoles is the authorisation table of the API: every route registered by
// the api role, with the lowest role that may call it (docs/API_SPEC.md §3).
// TestEveryRouteHasAnExplicitMinimumRole fails when a route is registered that
// is not listed here, or listed here but not registered; add the route with the
// role the spec gives it.
//
// Where a route deliberately differs from the spec the difference is listed in
// specDeviations below, so that it is a decision on record rather than a
// surprise.
var routeRoles = []struct {
	pattern string
	min     auth.Role
}{
	{"GET /api/v1/metrics/catalogue", auth.RoleViewer},
	{"POST /api/v1/metrics/query", auth.RoleViewer},
	{"GET /api/v1/metrics/query", auth.RoleViewer},
	{"GET /api/v1/services/{id}/metrics", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/metrics", auth.RoleViewer},
	{"GET /api/v1/notification-channels", auth.RoleOperator},
	{"POST /api/v1/notification-channels", auth.RoleEngineer},
	{"GET /api/v1/notification-channels/{id}", auth.RoleOperator},
	{"PATCH /api/v1/notification-channels/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/notification-channels/{id}", auth.RoleEngineer},
	{"POST /api/v1/notification-channels/{id}/test", auth.RoleEngineer},
	{"GET /api/v1/notification-rules", auth.RoleOperator},
	{"POST /api/v1/notification-rules", auth.RoleEngineer},
	{"PUT /api/v1/notification-rules/order", auth.RoleEngineer},
	{"GET /api/v1/notification-rules/{id}", auth.RoleOperator},
	{"PATCH /api/v1/notification-rules/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/notification-rules/{id}", auth.RoleEngineer},
	{"POST /api/v1/notification-rules/{id}/test", auth.RoleEngineer},
	{"GET /api/v1/notifications/deliveries", auth.RoleOperator},
	{"GET /api/v1/notifications/deliveries/{id}", auth.RoleOperator},
	{"GET /api/v1/maintenance-windows", auth.RoleOperator},
	{"POST /api/v1/maintenance-windows", auth.RoleOperator},
	{"GET /api/v1/maintenance-windows/{id}", auth.RoleOperator},
	{"PATCH /api/v1/maintenance-windows/{id}", auth.RoleOperator},
	{"DELETE /api/v1/maintenance-windows/{id}", auth.RoleOperator},
	{"GET /api/v1/silences", auth.RoleOperator},
	{"POST /api/v1/silences", auth.RoleOperator},
	{"GET /api/v1/silences/{id}", auth.RoleOperator},
	{"PATCH /api/v1/silences/{id}", auth.RoleOperator},
	{"DELETE /api/v1/silences/{id}", auth.RoleOperator},
	{"GET /api/v1/alarm-audit/profiles", auth.RoleViewer},
	{"GET /api/v1/alarm-audit/summary", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/alarm-audit", auth.RoleViewer},
	{"POST /api/v1/vdcms/{id}/alarm-audit/run", auth.RoleEngineer},
	{"POST /api/v1/vdcms/{id}/alarm-audit/remediate", auth.RoleAdmin},
	{"GET /api/v1/vdcms/{id}/readiness", auth.RoleViewer},
	{"POST /api/v1/vdcms/{id}/readiness/check", auth.RoleEngineer},
	{"POST /api/v1/vdcms/{id}/readiness/enable", auth.RoleEngineer}, // alarms in the body need an administrator (checked in the handler)
	{"POST /api/v1/vdcms/readiness/enable", auth.RoleEngineer},      // same
	// Device software upgrade (§3.10b): engineers read; everything that writes to a device, uses the privileged
	// credential, uploads or deletes a package or hands out a settings backup is administrator-only.
	{"GET /api/v1/upgrade/storage", auth.RoleEngineer},
	{"GET /api/v1/upgrade/packages", auth.RoleEngineer},
	{"POST /api/v1/upgrade/packages", auth.RoleAdmin},
	{"GET /api/v1/upgrade/packages/{id}", auth.RoleEngineer},
	{"PUT /api/v1/upgrade/packages/{id}/content", auth.RoleAdmin},
	{"DELETE /api/v1/upgrade/packages/{id}", auth.RoleAdmin},
	{"POST /api/v1/upgrade/plan", auth.RoleEngineer},
	{"GET /api/v1/upgrade/jobs", auth.RoleEngineer},
	{"POST /api/v1/upgrade/jobs", auth.RoleAdmin},
	{"GET /api/v1/upgrade/jobs/{id}", auth.RoleEngineer},
	{"GET /api/v1/upgrade/jobs/{id}/events", auth.RoleEngineer},
	{"POST /api/v1/upgrade/jobs/{id}/preflight", auth.RoleAdmin},
	{"POST /api/v1/upgrade/jobs/{id}/start", auth.RoleAdmin},
	{"POST /api/v1/upgrade/jobs/{id}/continue", auth.RoleAdmin},
	{"POST /api/v1/upgrade/jobs/{id}/cancel", auth.RoleAdmin},
	{"GET /api/v1/vdcms/{id}/backups", auth.RoleEngineer},
	{"POST /api/v1/vdcms/{id}/backups", auth.RoleAdmin},
	{"GET /api/v1/upgrade/backups/{id}/download", auth.RoleAdmin},
	{"GET /api/v1/services/{id}/thumbnails", auth.RoleViewer},
	{"GET /api/v1/services/{id}/thumbnails/{position}/image", auth.RoleViewer},
	{"GET /api/v1/entities/{id}/pids", auth.RoleViewer},
	{"GET /api/v1/entities/{id}/pids/bitrates", auth.RoleViewer},
	{"POST /api/v1/auth/logout", auth.RoleViewer},
	{"GET /api/v1/auth/session", auth.RoleViewer},
	{"PATCH /api/v1/auth/session/preferences", auth.RoleViewer},
	{"GET /api/v1/users", auth.RoleAdmin},
	{"POST /api/v1/users", auth.RoleAdmin},
	{"PATCH /api/v1/users/{id}", auth.RoleAdmin},
	{"POST /api/v1/users/{id}/reset-password", auth.RoleAdmin},
	{"DELETE /api/v1/users/{id}", auth.RoleAdmin},
	{"GET /api/v1/api-tokens", auth.RoleAdmin},
	{"POST /api/v1/api-tokens", auth.RoleAdmin},
	{"DELETE /api/v1/api-tokens/{id}", auth.RoleAdmin},
	{"GET /api/v1/admin/retention", auth.RoleAdmin},
	{"PUT /api/v1/admin/retention", auth.RoleAdmin},
	{"POST /api/v1/admin/retention/run", auth.RoleAdmin},
	{"POST /api/v1/admin/purge", auth.RoleAdmin},
	{"GET /api/v1/admin/purge/{id}", auth.RoleAdmin},
	// Rebuild of discovery, services and paths (§3.12.9): administrators only, the dry run too.
	{"POST /api/v1/admin/rebuild/plan", auth.RoleAdmin},
	{"POST /api/v1/admin/rebuild", auth.RoleAdmin},
	{"GET /api/v1/admin/rebuild/jobs", auth.RoleAdmin},
	{"GET /api/v1/admin/rebuild/jobs/{id}", auth.RoleAdmin},
	{"GET /api/v1/admin/rebuild/jobs/{id}/snapshot", auth.RoleAdmin},
	{"GET /api/v1/system/storage", auth.RoleViewer},
	{"GET /api/v1/admin/storage/settings", auth.RoleEngineer},
	{"PUT /api/v1/admin/storage/settings", auth.RoleAdmin},
	{"GET /api/v1/admin/storage/cleanup", auth.RoleEngineer},
	{"POST /api/v1/admin/storage/cleanup", auth.RoleEngineer}, // a real run (dryRun false) needs an administrator, checked in the handler
	{"GET /api/v1/vdcms/{id}/health", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/interfaces", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/processes", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/licences", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/application", auth.RoleViewer},
	{"GET /api/v1/services/{id}/path", auth.RoleViewer},
	{"GET /api/v1/services/{id}/shared-path", auth.RoleViewer},
	{"GET /api/v1/alarm-policy/alarms", auth.RoleEngineer},
	{"GET /api/v1/alarm-policy/alarms/{key}", auth.RoleEngineer},
	{"PUT /api/v1/alarm-policy/alarms/{key}", auth.RoleEngineer},
	{"DELETE /api/v1/alarm-policy/alarms/{key}", auth.RoleEngineer},
	{"GET /api/v1/correlation/links", auth.RoleViewer},
	{"GET /api/v1/correlation/review", auth.RoleViewer},
	{"POST /api/v1/correlation/links/{id}/confirm", auth.RoleOperator},
	{"POST /api/v1/correlation/links/{id}/pin", auth.RoleOperator},
	{"POST /api/v1/correlation/links/{id}/reject", auth.RoleOperator},
	{"POST /api/v1/correlation/links/{id}/reset", auth.RoleOperator},
	{"GET /api/v1/correlation/rules", auth.RoleEngineer},
	{"PUT /api/v1/correlation/rules", auth.RoleEngineer},
	{"GET /api/v1/correlation/unbound", auth.RoleEngineer},
	{"GET /api/v1/correlation/explain", auth.RoleViewer},
	{"GET /api/v1/correlation/identity", auth.RoleViewer},
	{"GET /api/v1/correlation/overrides", auth.RoleViewer},
	{"POST /api/v1/correlation/overrides", auth.RoleEngineer},
	{"PATCH /api/v1/correlation/overrides/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/correlation/overrides/{id}", auth.RoleEngineer},
	{"GET /api/v1/ha-groups", auth.RoleViewer},
	{"GET /api/v1/ha-groups/suggestions", auth.RoleEngineer},
	{"POST /api/v1/ha-groups/suggestions/{id}/confirm", auth.RoleEngineer},
	{"POST /api/v1/ha-groups/suggestions/{id}/dismiss", auth.RoleEngineer},
	{"GET /api/v1/ha-groups/suggestions/dismissed", auth.RoleEngineer},
	{"DELETE /api/v1/ha-groups/suggestions/dismissed/{id}", auth.RoleEngineer},
	{"POST /api/v1/ha-groups", auth.RoleEngineer},
	{"GET /api/v1/ha-groups/{id}", auth.RoleViewer},
	{"PATCH /api/v1/ha-groups/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/ha-groups/{id}", auth.RoleEngineer},
	{"GET /api/v1/search", auth.RoleViewer},
	{"GET /api/v1/admin/system", auth.RoleEngineer},
	{"GET /api/v1/system/health", auth.RoleEngineer},
	{"GET /api/v1/health-summary", auth.RoleViewer},
	{"GET /api/v1/audit-log", auth.RoleAdmin},
	{"GET /api/v1/audit-log/facets", auth.RoleAdmin},
	{"GET /api/v1/audit-log/export.csv", auth.RoleAdmin},
	{"GET /api/v1/audit-log/{id}", auth.RoleAdmin},
	{"GET /api/v1/vdcms/export.xlsx", auth.RoleViewer},
	{"GET /api/v1/vdcms/import-template.xlsx", auth.RoleViewer},
	{"POST /api/v1/vdcms/import", auth.RoleAdmin},
	{"GET /api/v1/alarm-masks", auth.RoleEngineer},
	{"POST /api/v1/alarm-masks", auth.RoleEngineer},
	{"POST /api/v1/alarm-masks/dry-run", auth.RoleEngineer},
	{"PATCH /api/v1/alarm-masks/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/alarm-masks/{id}", auth.RoleEngineer},
	{"GET /api/v1/services/{id}/actions", auth.RoleOperator},
	{"POST /api/v1/services/{id}/actions/{actionId}", auth.RoleEngineer},
	{"GET /api/v1/settings/services", auth.RoleViewer},
	{"PUT /api/v1/settings/services", auth.RoleAdmin},
	{"GET /api/v1/settings/thumbnails", auth.RoleViewer},
	{"PUT /api/v1/settings/thumbnails", auth.RoleAdmin},
	{"GET /api/v1/settings/pids", auth.RoleViewer},
	{"PUT /api/v1/settings/pids", auth.RoleAdmin},
	{"GET /api/v1/settings/protection", auth.RoleViewer},
	{"PUT /api/v1/settings/protection", auth.RoleAdmin},
	{"GET /api/v1/settings/redundancy-model", auth.RoleEngineer},
	{"PUT /api/v1/settings/redundancy-model", auth.RoleAdmin},
	{"GET /api/v1/settings/password-policy", auth.RoleEngineer},
	{"PUT /api/v1/settings/password-policy", auth.RoleAdmin},
	{"GET /api/v1/settings/metrics", auth.RoleEngineer},
	{"PUT /api/v1/settings/metrics", auth.RoleAdmin},
	{"GET /api/v1/settings/metrics/families", auth.RoleEngineer},
	{"POST /api/v1/settings/metrics/preview", auth.RoleAdmin},
	{"GET /api/v1/device-tags", auth.RoleViewer},
	{"GET /api/v1/service-tags", auth.RoleViewer},
	{"GET /api/v1/vdcms", auth.RoleViewer},
	{"POST /api/v1/vdcms", auth.RoleEngineer},
	{"POST /api/v1/vdcms/test", auth.RoleEngineer},
	{"GET /api/v1/vdcms/{id}", auth.RoleViewer},
	{"PATCH /api/v1/vdcms/{id}", auth.RoleEngineer},
	{"DELETE /api/v1/vdcms/{id}", auth.RoleEngineer},
	{"POST /api/v1/vdcms/{id}/test", auth.RoleEngineer},
	{"POST /api/v1/vdcms/{id}/discover", auth.RoleEngineer},
	{"GET /api/v1/overview", auth.RoleViewer},
	{"GET /api/v1/services", auth.RoleViewer},
	{"GET /api/v1/services/{id}", auth.RoleViewer},
	{"PATCH /api/v1/services/{id}", auth.RoleEngineer},
	{"GET /api/v1/services/{id}/issues", auth.RoleViewer},
	{"GET /api/v1/alarms", auth.RoleViewer},
	{"GET /api/v1/alarms/{id}", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/entities", auth.RoleViewer},
	{"GET /api/v1/services/{id}/timeline", auth.RoleViewer},
	{"GET /api/v1/alarm-policy", auth.RoleAdmin},
	{"PUT /api/v1/alarm-policy", auth.RoleAdmin},
	{"GET /api/v1/incidents", auth.RoleViewer},
	{"POST /api/v1/incidents/ack", auth.RoleOperator},
	{"GET /api/v1/incidents/{id}", auth.RoleViewer},
	{"GET /api/v1/incidents/{id}/services", auth.RoleViewer},
	{"POST /api/v1/incidents/{id}/ack", auth.RoleOperator},
	{"DELETE /api/v1/incidents/{id}/ack", auth.RoleOperator},
	{"POST /api/v1/incidents/{id}/comments", auth.RoleOperator},
	{"POST /api/v1/alarms/{id}/ack", auth.RoleOperator},
	{"POST /api/v1/alarms/ack", auth.RoleOperator},
	{"POST /api/v1/alarms/ack-matching", auth.RoleOperator},
	{"POST /api/v1/incidents/ack-matching", auth.RoleOperator},
	{"DELETE /api/v1/alarms/{id}/ack", auth.RoleOperator},
	{"DELETE /api/v1/alarms/{id}", auth.RoleEngineer},
	{"POST /api/v1/alarms/delete", auth.RoleEngineer},
	{"GET /api/v1/alarms/{id}/comments", auth.RoleViewer},
	{"POST /api/v1/alarms/{id}/comments", auth.RoleOperator},
	{"GET /api/v1/services/{id}/alarm-timeline", auth.RoleViewer},
	{"GET /api/v1/vdcms/{id}/alarm-timeline", auth.RoleViewer},
	{"GET /api/v1/reports/{name}", auth.RoleViewer},
	{"GET /api/v1/services/{id}/availability", auth.RoleViewer},
}

// publicRoutes are registered without a role guard on purpose.
var publicRoutes = map[string]string{
	"POST /api/v1/auth/login":  "credentials are the point; throttled per account and address, Origin checked",
	"/healthz":                 "liveness probe, no data",
	"/readyz":                  "readiness probe, check names only",
	"GET /metrics":             "loopback callers, or an engineer with a session or token (checked in the handler)",
	"GET /tls":                 "TLS auto mode only: the CA's trust page, which a device that trusts nothing yet must reach (internal/tlsserve); no secret on it",
	"GET /tls/{$}":             "the same page with a trailing slash",
	"GET /tls/ca.crt":          "the CA certificate (public by nature), PEM",
	"GET /tls/ca.cer":          "the CA certificate, DER",
	"GET /tls/ca.mobileconfig": "the CA certificate as an iOS profile",
	"/api/":                    "JSON 404 for unknown API paths",
	"/":                        "the web UI (static files)",
}

// handlerGuarded routes check the caller inside the handler instead of through
// Require, because they need a different answer (a WebSocket handshake checks
// Origin before it authenticates). Their checks are tested separately.
var handlerGuarded = map[string]string{
	"GET /api/v1/ws": "internal/live: Origin check, then Authenticate and a viewer role, before the upgrade",
}

// specDeviations lists routes whose role in the code differs from docs/API_SPEC.md.
// They were found by the security review of M7-05 and are reported for a decision;
// the test pins the current behaviour so that a change is deliberate.
var specDeviations = map[string]string{
	"POST /api/v1/correlation/links/{id}/confirm": "spec: engineer, code: operator",
	"POST /api/v1/correlation/links/{id}/pin":     "spec: engineer, code: operator",
	"POST /api/v1/correlation/links/{id}/reject":  "spec: engineer, code: operator",
	"POST /api/v1/correlation/links/{id}/reset":   "spec: engineer, code: operator",
	"GET /api/v1/correlation/links":               "spec: engineer, code: viewer",
	"GET /api/v1/correlation/review":              "spec: engineer, code: viewer",
}

// tokenStore is the part of auth.Store the guard uses, for sessions and API
// tokens of every role; any other method panics, which the tests treat as
// "reached the handler's dependencies".
type tokenStore struct {
	auth.Store
	byHash map[string]*auth.APIToken
	sess   map[string]*auth.Session
	users  map[string]*auth.User
}

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

const csrfOfTests = "csrf-token-of-tests"

func newTokenStore() *tokenStore {
	ts := &tokenStore{byHash: map[string]*auth.APIToken{}, sess: map[string]*auth.Session{}, users: map[string]*auth.User{}}
	for _, r := range []auth.Role{auth.RoleViewer, auth.RoleOperator, auth.RoleEngineer, auth.RoleAdmin, "root", ""} {
		ts.byHash[sha("token-"+string(r))] = &auth.APIToken{ID: "t-" + string(r), Name: "t-" + string(r), Role: r}
		id := sha("session-" + string(r))
		now := time.Now()
		ts.sess[id] = &auth.Session{ID: id, UserID: "u-" + string(r), CSRFToken: csrfOfTests, CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(time.Hour)}
		ts.users["u-"+string(r)] = &auth.User{ID: "u-" + string(r), Username: "user-" + string(r), Role: r}
	}
	return ts
}

func (s *tokenStore) TokenByHash(_ context.Context, h string) (*auth.APIToken, error) {
	if t := s.byHash[h]; t != nil {
		return t, nil
	}
	return nil, auth.ErrNotFound
}

func (s *tokenStore) SessionByID(_ context.Context, id string) (*auth.Session, *auth.User, error) {
	if x := s.sess[id]; x != nil {
		return x, s.users[x.UserID], nil
	}
	return nil, nil, auth.ErrNotFound
}

func (s *tokenStore) TouchSession(context.Context, string, time.Time, time.Time) error { return nil }
func (s *tokenStore) DeleteSession(context.Context, string) error                      { return nil }
func (s *tokenStore) InsertAudit(context.Context, auth.AuditEntry) error               { return nil }

// buildMux registers the real route table of the api role on a mux, with every
// dependency that would need a database left empty: only the guard in front of
// each handler runs for the requests these tests send.
func buildMux(t *testing.T) *http.ServeMux {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Default()
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	regStore := registry.NewPGStore(nil)
	d := apiDeps{keys: keys, regStore: regStore, regSource: &monitor.RegistrySource{Store: regStore},
		audit: monitor.NewAuditService(nil, regStore, keys, log), self: newSelfMonitor(cfg).svc, masks: newMaskRetention(nil, cfg, log), disk: newDiskHealth(nil, cfg, log, nil, nil, false)}
	authSvc := auth.NewService(newTokenStore(), clock.Real{}, auth.Config{}, log)
	mux := http.NewServeMux()
	// Background loops that some routes start (the live feed) end at once with a cancelled context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	registerRoutes(ctx, mux, authSvc, nil, cfg, log, d)
	return mux
}

var wildcard = regexp.MustCompile(`{[^}]+}`)

// split returns the method and a concrete request path for a pattern.
func split(pattern string) (method, path string) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		return "", pattern
	}
	return method, wildcard.ReplaceAllString(path, "x1")
}

// send sends one request and reports whether the guard in front of the handler
// let it through (the handler may then fail or panic on its missing database).
func send(h http.Handler, method, path string, mods ...func(*http.Request)) (rec *httptest.ResponseRecorder, passed bool) {
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = "192.0.2.10:4000"
	for _, m := range mods {
		m(r)
	}
	rec = httptest.NewRecorder()
	defer func() {
		if recover() != nil { // the handler ran and hit its missing database
			passed = true
		}
	}()
	h.ServeHTTP(rec, r)
	body := rec.Body.String()
	denied := rec.Code == http.StatusUnauthorized ||
		rec.Code == http.StatusForbidden && (strings.Contains(body, "your role does not allow") || strings.Contains(body, "CSRF check failed"))
	return rec, !denied
}

func bearer(role auth.Role) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer token-"+string(role)) }
}

func session(role auth.Role, csrf bool, mods ...func(*http.Request)) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.DefaultCookieName, Value: "session-" + string(role)})
		if csrf {
			r.Header.Set("X-CSRF-Token", csrfOfTests)
		}
		for _, m := range mods {
			m(r)
		}
	}
}

func below(r auth.Role) auth.Role {
	switch r {
	case auth.RoleAdmin:
		return auth.RoleEngineer
	case auth.RoleEngineer:
		return auth.RoleOperator
	case auth.RoleOperator:
		return auth.RoleViewer
	}
	return ""
}

func TestRegisteredRoutesAreTheListedOnes(t *testing.T) {
	mux := buildMux(t)
	for _, rt := range routeRoles {
		method, path := split(rt.pattern)
		_, got := mux.Handler(httptest.NewRequest(method, path, nil))
		if got != rt.pattern {
			t.Errorf("%s is not registered (the mux answers with %q)", rt.pattern, got)
		}
	}
}

func TestEveryRouteHasAnExplicitMinimumRole(t *testing.T) {
	listed := map[string]bool{}
	for _, rt := range routeRoles {
		if listed[rt.pattern] {
			t.Errorf("%s is listed twice", rt.pattern)
		}
		listed[rt.pattern] = true
		if !rt.min.Valid() {
			t.Errorf("%s has no valid minimum role", rt.pattern)
		}
	}
	for p := range specDeviations {
		if !listed[p] {
			t.Errorf("specDeviations names an unknown route %s", p)
		}
	}
	found, problems := scanRoutes(t)
	for _, p := range problems {
		t.Error(p)
	}
	for _, f := range found {
		_, public := publicRoutes[f.pattern]
		if _, own := handlerGuarded[f.pattern]; own && !f.guarded {
			continue
		}
		switch {
		case public && f.guarded:
			t.Errorf("%s: listed as public but registered behind Require (%s)", f.pattern, f.where)
		case public:
		case !f.guarded:
			t.Errorf("%s (%s) is registered WITHOUT an authorization guard; wrap it in Require(role, ...) or, if it must be public, list it in publicRoutes with the reason", f.pattern, f.where)
		case !listed[f.pattern]:
			t.Errorf("%s (%s) is not in routeRoles: add it with the role docs/API_SPEC.md gives it", f.pattern, f.where)
		}
	}
	registered := map[string]bool{}
	for _, f := range found {
		registered[f.pattern] = true
	}
	var stale []string
	for p := range listed {
		if !registered[p] {
			stale = append(stale, p)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("routeRoles lists routes no source file registers: %v", stale)
	}
}

type foundRoute struct {
	pattern string
	guarded bool
	where   string
}

// scanRoutes parses the non-test sources of the monitor and returns every
// pattern passed to a Handle or HandleFunc call, and whether the handler is
// wrapped in a Require call.
func scanRoutes(t *testing.T) (found []foundRoute, problems []string) {
	t.Helper()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	for _, dir := range []string{filepath.Join(root, "cmd", "vdcm-monitor"), filepath.Join(root, "internal")} {
		err := filepath.WalkDir(dir, func(path string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") || len(call.Args) != 2 {
					return true
				}
				where := fset.Position(call.Pos()).String()
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					problems = append(problems, where+": the route pattern is not a string literal, so its guard cannot be checked")
					return true
				}
				pattern, _ := strconv.Unquote(lit.Value)
				guarded := false
				if c, ok := call.Args[1].(*ast.CallExpr); ok {
					if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Require" {
						guarded = true
					}
				}
				found = append(found, foundRoute{pattern, guarded, where})
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) < 100 {
		t.Fatalf("the scan found only %d routes: the test is not looking in the right place", len(found))
	}
	return found, problems
}

func TestUnauthenticatedRequestsGet401OnEveryRoute(t *testing.T) {
	h := newServer(config.Default(), buildMux(t)).Handler
	for _, rt := range routeRoles {
		method, path := split(rt.pattern)
		for name, mod := range map[string]func(*http.Request){
			"no credentials":  func(*http.Request) {},
			"unknown token":   func(r *http.Request) { r.Header.Set("Authorization", "Bearer not-a-token") },
			"unknown session": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.DefaultCookieName, Value: "forged"}) },
			"empty bearer":    func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") },
		} {
			rec, _ := send(h, method, path, mod)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s with %s: %d, want 401", rt.pattern, name, rec.Code)
			}
		}
	}
}

func TestRoleGuardOnEveryRoute(t *testing.T) {
	h := buildMux(t)
	for _, rt := range routeRoles {
		method, path := split(rt.pattern)
		// The lowest role allowed passes the guard, by token and by session.
		if rec, passed := send(h, method, path, bearer(rt.min)); !passed {
			t.Errorf("%s: a %s token is refused (%d %s)", rt.pattern, rt.min, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
		if rec, passed := send(h, method, path, session(rt.min, true)); !passed {
			t.Errorf("%s: a %s session is refused (%d %s)", rt.pattern, rt.min, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
		// Every role below it is turned away with 403 (not 401, not a pass).
		for lower := below(rt.min); lower != ""; lower = below(lower) {
			for name, mod := range map[string]func(*http.Request){"token": bearer(lower), "session": session(lower, true)} {
				if rec, passed := send(h, method, path, mod); passed || rec.Code != http.StatusForbidden {
					t.Errorf("%s: a %s %s gets %d, want 403", rt.pattern, lower, name, rec.Code)
				}
			}
		}
		// A role the application does not know grants nothing, not even a read.
		for _, odd := range []auth.Role{"root", ""} {
			if rec, passed := send(h, method, path, bearer(odd)); passed || rec.Code != http.StatusForbidden {
				t.Errorf("%s: token with role %q gets %d, want 403", rt.pattern, odd, rec.Code)
			}
		}
	}
}

func TestEveryMutatingRouteEnforcesCSRFForSessions(t *testing.T) {
	h := buildMux(t)
	mutating := 0
	for _, rt := range routeRoles {
		method, path := split(rt.pattern)
		if method == http.MethodGet {
			continue
		}
		mutating++
		if rec, passed := send(h, method, path, session(rt.min, false)); passed || rec.Code != http.StatusForbidden {
			t.Errorf("%s: a session without the CSRF token gets %d, want 403", rt.pattern, rec.Code)
		}
		wrong := func(r *http.Request) { r.Header.Set("X-CSRF-Token", "guess") }
		if rec, passed := send(h, method, path, session(rt.min, false, wrong)); passed || rec.Code != http.StatusForbidden {
			t.Errorf("%s: a wrong CSRF token gets %d, want 403", rt.pattern, rec.Code)
		}
		foreign := func(r *http.Request) { r.Host = "monitor.example"; r.Header.Set("Origin", "https://evil.example") }
		if rec, passed := send(h, method, path, session(rt.min, true, foreign)); passed || rec.Code != http.StatusForbidden {
			t.Errorf("%s: a foreign Origin gets %d, want 403", rt.pattern, rec.Code)
		}
		crossSite := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
		if rec, passed := send(h, method, path, session(rt.min, true, crossSite)); passed || rec.Code != http.StatusForbidden {
			t.Errorf("%s: Sec-Fetch-Site cross-site gets %d, want 403", rt.pattern, rec.Code)
		}
		same := func(r *http.Request) {
			r.Host = "monitor.example"
			r.Header.Set("Origin", "https://monitor.example")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if rec, passed := send(h, method, path, session(rt.min, true, same)); !passed {
			t.Errorf("%s: a same-origin request with the token is refused: %d", rt.pattern, rec.Code)
		}
	}
	if mutating < 40 {
		t.Fatalf("only %d mutating routes were checked", mutating)
	}
	// The multipart upload is one of them.
	found := false
	for _, rt := range routeRoles {
		found = found || rt.pattern == "POST /api/v1/vdcms/import"
	}
	if !found {
		t.Error("POST /api/v1/vdcms/import is not in the table")
	}
}

// /metrics is outside /api/v1 and has its own rule (loopback, or an engineer):
// a remote caller without credentials, or one that merely claims to be behind a
// local proxy, is refused.
func TestMetricsEndpointRefusesRemoteAnonymousCallers(t *testing.T) {
	h := newServer(config.Default(), buildMux(t)).Handler
	for name, mods := range map[string][]func(*http.Request){
		"remote":                  nil,
		"remote, forged header":   {func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") }},
		"loopback via a proxy":    {func(r *http.Request) { r.RemoteAddr = "127.0.0.1:5000"; r.Header.Set("X-Forwarded-For", "203.0.113.9") }},
		"remote viewer token":     {bearer(auth.RoleViewer)},
		"remote operator, cookie": {session(auth.RoleOperator, false)},
	} {
		if rec, _ := send(h, "GET", "/metrics", mods...); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, rec.Code)
		}
	}
}

func TestLoginTakesNothingButAJSONBody(t *testing.T) {
	h := buildMux(t)
	rec, _ := send(h, "POST", "/api/v1/auth/login")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty login: %d", rec.Code)
	}
	if rec, _ := send(h, "GET", "/api/v1/auth/login"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET login: %d", rec.Code)
	}
}

func TestResponsesCarrySecurityHeaders(t *testing.T) {
	h := newServer(config.Default(), buildMux(t)).Handler
	rec, _ := send(h, "GET", "/api/v1/overview")
	for k, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Cache-Control":           "no-store",
		"Content-Security-Policy": secure.APICSP,
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// The WebSocket route authenticates inside its handler. When it is mounted it
// must refuse the cross-site handshake (cookies ride along on those) and an
// unauthenticated one before it upgrades anything.
func TestWebSocketHandshakeIsGuardedWhenMounted(t *testing.T) {
	mux := buildMux(t)
	if _, pattern := mux.Handler(httptest.NewRequest("GET", "/api/v1/ws", nil)); pattern != "GET /api/v1/ws" {
		t.Skip("the WebSocket route is not mounted in registerRoutes yet")
	}
	upgrade := func(r *http.Request) {
		r.Header.Set("Connection", "Upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		r.Host = "monitor.example"
	}
	foreign := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }
	if rec, _ := send(mux, "GET", "/api/v1/ws", upgrade); rec.Code != http.StatusUnauthorized {
		t.Errorf("no credentials: %d", rec.Code)
	}
	if rec, _ := send(mux, "GET", "/api/v1/ws", upgrade, session(auth.RoleAdmin, true), foreign); rec.Code != http.StatusForbidden {
		t.Errorf("a cross-site handshake with a valid session: %d", rec.Code)
	}
	if rec, _ := send(mux, "GET", "/api/v1/ws", upgrade, bearer("root")); rec.Code != http.StatusForbidden {
		t.Errorf("unknown role: %d", rec.Code)
	}
}
