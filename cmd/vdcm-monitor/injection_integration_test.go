//go:build integration

package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

// Every read endpoint gets hostile text in every query parameter it might
// understand. A quote or a keyword that reached the SQL as code would be a
// syntax error and a 500; a parameter that is bound is just text. The database
// stays empty, so a successful injection of "OR 1=1" would show as data only
// through a 500 as well: what the test pins is that nothing is ever built from
// the text.
func TestQueryParametersNeverBreakTheSQL(t *testing.T) {
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Default()
	keys, _ := crypto.NewKeyring("k1", map[string][]byte{"k1": make([]byte, 32)})
	regStore := registry.NewPGStore(pool)
	deps := apiDeps{keys: keys, regStore: regStore, regSource: &monitor.RegistrySource{Store: regStore},
		audit: monitor.NewAuditService(pool, regStore, keys, log), self: newSelfMonitor(cfg).svc, masks: newMaskRetention(pool, cfg, log)}
	mux := http.NewServeMux()
	registerRoutes(ctx, mux, auth.NewService(newTokenStore(), clock.Real{}, auth.Config{}, log), pool, cfg, log, deps)

	params := []string{"q", "state", "severity", "category", "name", "kind", "vdcmId", "serviceId", "entityId", "incidentId", "alarmId",
		"actor", "action", "target", "status", "event", "channelId", "ruleId", "tag", "groupBy", "by", "from", "to", "limit",
		"cursor", "offset", "order", "group", "function", "role", "impact", "acknowledged", "bound", "suppressed", "view", "bucket",
		"health", "haGroupId", "protocol", "address", "origin", "include", "format", "scope", "at", "version", "position"}
	payloads := []string{
		`'`, `"`, `\`, `'; DROP TABLE service; --`, `' OR '1'='1`, `") OR (1=1) --`, `%`, `_`, `$1`, `?`, `{}`, `[]`,
		`ä€😀`, strings.Repeat("a", 5000), `00000000-0000-0000-0000-000000000000`, `not-a-uuid`, `-1`, `9999999999999999999`,
	}
	// Routes that answer 500 instead of 404 when the path id is not a UUID (the id is
	// cast to uuid in SQL, as a bound parameter: robustness, not injection). Reported
	// in the M7-05 review; remove an entry when its route validates the id.
	notUUIDSafe := map[string]bool{
		"GET /api/v1/services/{id}/thumbnails":                  true,
		"GET /api/v1/services/{id}/thumbnails/{position}/image": true,
		"GET /api/v1/services/{id}/actions":                     true,
	}
	skip := func(pattern string) bool {
		return strings.Contains(pattern, "/ws") || strings.HasSuffix(pattern, "/export.xlsx") || strings.Contains(pattern, "export.csv")
	}
	bad, answered := 0, 0
	seen := map[string]bool{} // one report per route and kind of id: the same cause repeats for every parameter
	for _, rt := range routeRoles {
		method, path := split(rt.pattern)
		if method != http.MethodGet || skip(rt.pattern) {
			continue
		}
		for _, id := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid", "'"} {
			if notUUIDSafe[rt.pattern] && id != "00000000-0000-0000-0000-000000000000" {
				continue
			}
			p := strings.ReplaceAll(path, "x1", url.PathEscape(id))
			for _, payload := range payloads {
				for _, name := range params {
					rec, _ := send(mux, "GET", p+"?"+url.Values{name: {payload}}.Encode(), bearer(auth.RoleAdmin))
					if rec.Code < 300 {
						answered++
					}
					if rec.Code >= 500 && rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusBadGateway {
						bad++
						if key := rt.pattern + "|" + id; !seen[key] {
							seen[key] = true
							t.Errorf("GET %s ?%s=%.40q (id %q): %d %.120s", rt.pattern, name, payload, id, rec.Code, strings.TrimSpace(rec.Body.String()))
						}
					}
				}
			}
		}
	}
	if answered < 1000 { // the endpoints really ran against the database, they did not all refuse the request
		t.Errorf("only %d requests were answered with a success", answered)
	}
	if bad > 0 {
		t.Errorf("%d answers in all were 5xx", bad)
	}
}
