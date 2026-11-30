//go:build integration

package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/store"
)

// HA membership through POST, PATCH and DELETE /vdcms over PostgreSQL: one writer, atomic, serialised.

func TestHAMembershipOverPostgres(t *testing.T) {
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
	defer pool.Close()
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{3}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	fa := &fakeAuth{}
	h := &Handlers{Store: NewPGStore(pool), Keys: keys, Auth: fa, Tester: &fakeTester{},
		Fingerprint: func(context.Context, string, int) (string, error) { return strings.Repeat("ab", 32), nil }, AllowLoopback: true}
	mux := http.NewServeMux()
	h.Register(mux)
	tag := suffix()
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE name LIKE $1`, "ha-"+tag+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM ha_group WHERE name LIKE $1`, "ha-"+tag+"%")
	})
	do := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("X-Test-Role", "admin")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	var seq int
	device := func(ha map[string]any) (int, map[string]any) {
		seq++
		req := valid()
		req["name"], req["mgmtHost"] = fmt.Sprintf("ha-%s-%d", tag, seq), fmt.Sprintf("10.250.%d.%d", 100+len(tag)%100, seq)
		if ha != nil {
			req["ha"] = ha
		}
		return do("POST", "/api/v1/vdcms", req)
	}
	group := func(typ string) string {
		seq++
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type) VALUES ($1,$2) RETURNING id::text`, fmt.Sprintf("ha-%s-g%d", tag, seq), typ).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	place := func(id string) (g, role string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(ha_group_id::text,''), ha_role FROM vdcm WHERE id::text=$1`, id).Scan(&g, &role); err != nil {
			t.Fatal(err)
		}
		return
	}
	pair, pool1 := group("pair"), group("pool")

	// create into a pair without a role: main, then backup, then refused
	code, a := device(map[string]any{"groupId": pair})
	if code != 201 || a["ha"].(map[string]any)["role"] != "main" || a["ha"].(map[string]any)["groupType"] != "pair" || a["ha"].(map[string]any)["state"] != "member" {
		t.Fatalf("%d %v", code, a["ha"])
	}
	aid := a["id"].(string)
	code, b := device(map[string]any{"groupId": pair})
	if code != 201 || b["ha"].(map[string]any)["role"] != "backup" {
		t.Fatalf("%d %v", code, b["ha"])
	}
	bid := b["id"].(string)
	if g := a["ha"].(map[string]any)["groupName"].(string); !strings.HasPrefix(g, "ha-"+tag) {
		t.Errorf("groupName %q", g)
	}
	if code, body := device(map[string]any{"groupId": pair}); code != 422 {
		t.Errorf("third device in a pair: %d %v", code, body)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM vdcm WHERE name LIKE $1`, "ha-"+tag+"%"); n != 2 {
		t.Errorf("a refused create stored a device: %d", n)
	}

	// role standalone leaves the group, both columns; the group stays, with a vacancy
	if code, body := do("PATCH", "/api/v1/vdcms/"+bid, map[string]any{"ha": map[string]any{"role": "standalone"}}); code != 200 || body["ha"].(map[string]any)["groupId"] != nil {
		t.Fatalf("leave: %d %v", code, body)
	}
	if g, role := place(bid); g != "" || role != "standalone" {
		t.Errorf("after leaving: %q %q", g, role)
	}
	// a pool: member by default, main refused
	code, p1 := device(map[string]any{"groupId": pool1})
	if code != 201 || p1["ha"].(map[string]any)["role"] != "member" {
		t.Fatalf("pool: %d %v", code, p1["ha"])
	}
	if code, _ := do("PATCH", "/api/v1/vdcms/"+bid, map[string]any{"ha": map[string]any{"groupId": pool1, "role": "main"}}); code != 422 {
		t.Errorf("a main in a pool: %d", code)
	}
	if code, body := do("PATCH", "/api/v1/vdcms/"+bid, map[string]any{"ha": map[string]any{"groupId": pool1, "role": "spare"}}); code != 200 || body["ha"].(map[string]any)["groupType"] != "pool" {
		t.Errorf("a spare in a pool: %d %v", code, body)
	}

	// soft delete takes the device out of its group, in the same transaction; the group stays
	if code, _ := do("DELETE", "/api/v1/vdcms/"+aid, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	var gcount int
	var g, role string
	_ = pool.QueryRow(ctx, `SELECT coalesce(ha_group_id::text,''), ha_role FROM vdcm WHERE id::text=$1`, aid).Scan(&g, &role)
	if g != "" || role != "standalone" {
		t.Errorf("a removed device keeps its place: %q %q", g, role)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM ha_group WHERE id::text=$1`, pair).Scan(&gcount)
	if gcount != 1 {
		t.Error("the group went away with its member")
	}
	fa.mu.Lock()
	var del string
	for _, x := range fa.audits {
		if strings.HasPrefix(x, "vdcm.delete") {
			del = x
		}
	}
	fa.mu.Unlock()
	if !strings.Contains(del, pair) {
		t.Errorf("the audit of a removal names the group it left: %s", del)
	}
	// the freed slot is main again: the next device takes it
	code, c := device(map[string]any{"groupId": pair})
	if code != 201 || c["ha"].(map[string]any)["role"] != "main" {
		t.Fatalf("%d %v", code, c["ha"])
	}

	// the list filter and the fields
	code, body := do("GET", "/api/v1/vdcms?haGroupId="+pair, nil)
	if code != 200 || body["total"].(float64) != 1 {
		t.Errorf("filter: %d %v", code, body["total"])
	}

	// serialised: many devices race for the last slot of an empty pair; exactly two get in, the rest are refused
	race := group("pair")
	var ids []string
	for i := 0; i < 8; i++ {
		_, d := device(nil)
		ids = append(ids, d["id"].(string))
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			code, _ := do("PATCH", "/api/v1/vdcms/"+id, map[string]any{"ha": map[string]any{"groupId": race}})
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	in := countRows(t, pool, `SELECT count(*) FROM vdcm WHERE ha_group_id::text=$1`, race)
	if in != 2 || codes[200] != 2 || codes[422] != 6 {
		t.Errorf("race: %d in the pair, answers %v", in, codes)
	}
	mains := countRows(t, pool, `SELECT count(*) FROM vdcm WHERE ha_group_id::text=$1 AND ha_role='main'`, race)
	backups := countRows(t, pool, `SELECT count(*) FROM vdcm WHERE ha_group_id::text=$1 AND ha_role='backup'`, race)
	if mains != 1 || backups != 1 {
		t.Errorf("race: %d mains %d backups", mains, backups)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, q string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
