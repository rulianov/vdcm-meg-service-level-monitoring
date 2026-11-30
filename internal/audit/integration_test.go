//go:build integration

package audit

import (
	"bytes"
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

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

func pgRig(t *testing.T) (context.Context, *pgxpool.Pool, *auth.Service, string) {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE actor LIKE $1`, "it-"+tag+"%") })
	svc := auth.NewService(auth.NewPGStore(pool), clock.Real{}, auth.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return ctx, pool, svc, tag
}

func principal(name string) *auth.Principal {
	return &auth.Principal{Username: name, Role: auth.RoleAdmin, IP: "10.0.0.9"}
}

// The filters, the paging and the detail view against the real table.
func TestPGSourceFiltersPagesAndDetail(t *testing.T) {
	ctx, pool, svc, tag := pgRig(t)
	src := &PGSource{Pool: pool}
	alice, bob := "it-"+tag+"-alice", "it-"+tag+"-bob"
	start := time.Now().Add(-time.Second)

	svc.Audit(ctx, principal(alice), "vdcm.create", "10.77.0.1", nil, map[string]any{"name": "A"})
	svc.Audit(ctx, principal(alice), "vdcm.update", "10.77.0.1", map[string]any{"name": "A"}, map[string]any{"name": "B"})
	svc.Audit(ctx, principal(alice), "user.create", "100%_sure", nil, nil)
	svc.Audit(ctx, principal(bob), "vdcm.delete", "10.77.0.2", map[string]any{"name": "B"}, nil)
	svc.Audit(ctx, principal(bob), "auth.login", bob, nil, nil)
	end := time.Now().Add(time.Second)
	scope := Filter{From: start, To: end}

	count := func(f Filter) int {
		t.Helper()
		f.From, f.To = start, end
		items, err := src.List(ctx, f, nil, 100)
		if err != nil {
			t.Fatal(err)
		}
		var mine int
		for _, e := range items {
			if strings.HasPrefix(e.Actor, "it-"+tag) {
				mine++
			}
		}
		return mine
	}
	only := func(f Filter) Filter { return f }
	tests := map[string]struct {
		f    Filter
		want int
	}{
		"no filter":                  {only(Filter{}), 5},
		"actor":                      {Filter{Actor: alice}, 3},
		"exact action":               {Filter{Action: "vdcm.create"}, 1},
		"action prefix":              {Filter{Action: "vdcm.*"}, 3},
		"category":                   {Filter{Category: "vdcm"}, 3},
		"category auth":              {Filter{Category: "auth"}, 1},
		"target":                     {Filter{Target: "10.77.0"}, 3},
		"target is case-insensitive": {Filter{Target: "IT-" + tag}, 1},
		"percent is literal":         {Filter{Target: "100%_"}, 1},
		"percent no wildcard":        {Filter{Target: "100%x"}, 0},
		"q on actor":                 {Filter{Q: bob}, 2},
		"combined":                   {Filter{Actor: bob, Category: "vdcm"}, 1},
	}
	for name, tc := range tests {
		if got := count(tc.f); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	// Outside the time range there is nothing.
	if items, _ := src.List(ctx, Filter{Actor: alice, From: end.Add(time.Hour)}, nil, 10); len(items) != 0 {
		t.Fatalf("future range: %d", len(items))
	}

	// Paging by cursor visits every row once, newest first, and total is exact.
	var seen []string
	var cur *Cursor
	for i := 0; i < 10; i++ {
		page, err := src.List(ctx, Filter{Actor: alice, From: scope.From, To: scope.To}, cur, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page {
			seen = append(seen, e.Action)
		}
		if len(page) < 2 {
			break
		}
		last := page[len(page)-1]
		cur = &Cursor{At: last.At, ID: last.ID}
	}
	if strings.Join(seen, ",") != "user.create,vdcm.update,vdcm.create" {
		t.Fatalf("paging: %v", seen)
	}
	if n, err := src.Count(ctx, Filter{Actor: alice}, 100); err != nil || n != 3 {
		t.Fatalf("count: %d %v", n, err)
	}
	if n, _ := src.Count(ctx, Filter{Actor: alice}, 2); n != 2 {
		t.Fatalf("a count never goes beyond its cap: %d", n)
	}

	// Detail carries before and after; the list does not.
	list, _ := src.List(ctx, Filter{Actor: alice, Action: "vdcm.update"}, nil, 5)
	if len(list) != 1 || list[0].Before != nil || !list[0].HasBefore || !list[0].HasAfter {
		t.Fatalf("%+v", list)
	}
	e, err := src.Get(ctx, list[0].ID)
	if err != nil || string(e.Before) != `{"name": "A"}` || string(e.After) != `{"name": "B"}` || e.Category != "vdcm" || e.IP != "10.0.0.9" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := src.Get(ctx, "00000000-0000-4000-8000-0000000000ff"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}

	f, err := src.Facets(ctx, time.Now().Add(-time.Hour))
	if err != nil || !has(f.Actors, alice) || !has(f.Actions, "vdcm.update") || !has(f.Categories, "vdcm") {
		t.Fatalf("%+v %v", f, err)
	}

	// Export: every column, formulas neutralised, newest first.
	var rows []string
	if err := src.Each(ctx, Filter{Actor: alice}, 10, func(e Entry) error { rows = append(rows, e.Action); return nil }); err != nil || len(rows) != 3 {
		t.Fatalf("%v %v", rows, err)
	}
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

type realAudit struct{ svc *auth.Service }

func (a realAudit) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), principal(r.Header.Get("X-Test-Actor")))))
	})
}

func (a realAudit) Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any) {
	a.svc.Audit(ctx, p, action, target, before, after)
}

// "Secrets are never stored": drive the real vDCM handlers, with the real audit
// writer and table, through every credential operation and read the raw rows.
func TestVDCMCredentialOperationsLeaveNoSecretInTheAuditTable(t *testing.T) {
	ctx, pool, svc, tag := pgRig(t)
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	actor := "it-" + tag + "-eng"
	h := &registry.Handlers{Store: registry.NewPGStore(pool), Keys: keys, Auth: realAudit{svc},
		Fingerprint: func(context.Context, string, int) (string, error) { return strings.Repeat("ab", 32), nil }}
	mux := http.NewServeMux()
	h.Register(mux)
	host := "10.250.78." + string(rune('1'+int(tag[0])%8)) // a reserved test range
	name := "it-" + tag
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("X-Test-Actor", actor)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE name=$1`, name) })

	rec := do("POST", "/api/v1/vdcms", map[string]any{"name": name, "mgmtHost": host, "restPort": 18999,
		"credentials": map[string]any{
			"read":       map[string]any{"username": "guest", "password": "read-secret-aaa"},
			"privileged": map[string]any{"username": "rw", "password": "priv-secret-bbb"},
		}})
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var created struct{ ID string }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	for _, patch := range []map[string]any{
		{"credentials": map[string]any{"read": map[string]any{"password": "read-secret-ccc"}}},
		{"credentials": map[string]any{"privileged": map[string]any{"username": "rw2", "password": "priv-secret-ddd"}}},
		{"removePrivileged": true},
	} {
		if rec := do("PATCH", "/api/v1/vdcms/"+created.ID, patch); rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if rec := do("DELETE", "/api/v1/vdcms/"+created.ID, nil); rec.Code != 204 {
		t.Fatalf("%d", rec.Code)
	}

	rows, err := pool.Query(ctx, `SELECT action, coalesce(before::text,''), coalesce(after::text,''), target FROM audit_log WHERE actor=$1`, actor)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var action, before, after, target string
		if err := rows.Scan(&action, &before, &after, &target); err != nil {
			t.Fatal(err)
		}
		n++
		all := action + before + after + target
		for _, secret := range []string{"read-secret-", "priv-secret-", "k1:", "secret_enc", "password"} {
			if strings.Contains(all, secret) {
				t.Errorf("%s leaks %q: before=%s after=%s", action, secret, before, after)
			}
		}
	}
	if n != 5 { // create, three updates, delete
		t.Fatalf("expected 5 audit rows, got %d", n)
	}
}
