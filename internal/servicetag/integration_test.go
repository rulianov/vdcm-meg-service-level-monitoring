//go:build integration

package servicetag

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/query"
	"vdcm-monitor/internal/store"
)

// guard picks the caller's role with X-Test-Role and writes the audit through the real service (and its redaction)
// into audit_log.
type guard struct{ svc *auth.Service }

func (g guard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tagger", Role: role})))
	})
}

func (g guard) Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any) {
	g.svc.Audit(ctx, p, action, target, before, after)
}

type kit struct {
	t    *testing.T
	pool *pgxpool.Pool
	mux  *http.ServeMux
	vid  string
	tag  string // a prefix that no other test's tags have
	n    int
}

func newKit(t *testing.T) *kit {
	t.Helper()
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	k := &kit{t: t, pool: pool, tag: "st" + hex.EncodeToString(b), mux: http.NewServeMux()}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, k.tag, fmt.Sprintf("10.251.%d.%d", b[0], b[1])).Scan(&k.vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, k.tag+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM audit_log WHERE actor = 'tagger' AND action = 'service.update' AND after::text LIKE $1`, "%"+k.tag+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, k.vid)
	})
	g := guard{auth.NewService(auth.NewPGStore(pool), clock.Real{}, auth.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	(&Handlers{Store: NewPGStore(pool), Auth: g}).Register(k.mux)
	(&query.Handlers{Pool: pool, Auth: g, Clock: clock.Real{}}).Register(k.mux)
	return k
}

func (k *kit) one(q string, args ...any) string {
	k.t.Helper()
	var v string
	if err := k.pool.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (k *kit) exec(q string, args ...any) {
	k.t.Helper()
	if _, err := k.pool.Exec(context.Background(), q, args...); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
}

func (k *kit) entity(kind string) string {
	k.n++
	return k.one(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`, k.vid, kind, fmt.Sprintf("n%d", k.n), fmt.Sprintf("%s %s %d", k.tag, kind, k.n))
}

// service creates a service named after the kit (so the list can find it) holding the entities.
func (k *kit) service(name string, tags []string, members ...string) string {
	k.n++
	id := k.one(`INSERT INTO service (name, anchor_key, tags) VALUES ($1,$2,$3::text[]) RETURNING id::text`, k.tag+" "+name, fmt.Sprintf("%s:%d", k.tag, k.n), append([]string{}, tags...))
	for _, e := range members {
		k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, id, e)
	}
	return id
}

func (k *kit) tagsOf(id string) (tags []string) {
	k.t.Helper()
	if err := k.pool.QueryRow(context.Background(), `SELECT tags FROM service WHERE id = $1::uuid`, id).Scan(&tags); err != nil {
		k.t.Fatal(err)
	}
	return tags
}

func (k *kit) call(role, method, path, body string, out any) int {
	k.t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	k.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			k.t.Fatalf("%s %s: %v\n%s", method, path, err, rec.Body)
		}
	}
	return rec.Code
}

type setAnswer struct {
	ID   string   `json:"id"`
	Tags []string `json:"tags"`
}

func (k *kit) patch(id, tags string) (int, setAnswer) {
	k.t.Helper()
	var a setAnswer
	code := k.call("engineer", "PATCH", "/api/v1/services/"+id, `{"tags":`+tags+`}`, &a)
	return code, a
}

type listAnswer struct {
	Items []struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Tags        []string `json:"tags"`
		MemberCount int      `json:"memberCount"`
	} `json:"items"`
	Total int `json:"total"`
}

func minOf(ids ...string) string {
	s := slices.Clone(ids)
	slices.Sort(s)
	return s[0]
}

// PATCH on a service of its own: normalised, replaces the list, [] clears; GET /services shows it and filters by it
// (`tag`, any case); the audit row carries the service and the tags before and after.
func TestPatchSingleService(t *testing.T) {
	k := newKit(t)
	svc := k.service("solo", []string{k.tag + " old"}, k.entity("input_service"))
	other := k.service("other", []string{k.tag + " keep"}, k.entity("input_service"))

	code, a := k.patch(svc, fmt.Sprintf(`["  %s Sports ","%s sports","","%s  News"]`, k.tag, k.tag, k.tag))
	if want := []string{k.tag + " Sports", k.tag + " News"}; code != 200 || a.ID != svc || !slices.Equal(a.Tags, want) {
		t.Fatalf("%d %+v, want %v", code, a, want)
	}
	if got := k.tagsOf(svc); !slices.Equal(got, a.Tags) {
		t.Fatalf("stored %v", got)
	}
	if got := k.tagsOf(other); !slices.Equal(got, []string{k.tag + " keep"}) {
		t.Fatalf("another service changed: %v", got)
	}

	// GET /services: tags and the `tag` filter, whatever the case.
	var list listAnswer
	if c := k.call("viewer", "GET", "/api/v1/services?merge=off&tag="+strings.ToUpper(k.tag)+"%20SPORTS", "", &list); c != 200 {
		t.Fatalf("list: %d", c)
	}
	if len(list.Items) != 1 || list.Items[0].ID != svc || len(list.Items[0].Tags) != 2 {
		t.Fatalf("filter tag: %+v", list)
	}
	if c := k.call("viewer", "GET", "/api/v1/services?tag="+k.tag+"%20old", "", &list); c != 200 || len(list.Items) != 0 {
		t.Fatalf("the replaced tag still matches: %d %+v", c, list)
	}
	var detail struct {
		Service struct{ Tags []string } `json:"service"`
	}
	if c := k.call("viewer", "GET", "/api/v1/services/"+svc, "", &detail); c != 200 || len(detail.Service.Tags) != 2 {
		t.Fatalf("detail: %d %+v", c, detail)
	}

	// The audit row.
	var action, target, before, after string
	if err := k.pool.QueryRow(context.Background(), `SELECT action, target, before::text, after::text FROM audit_log
		WHERE action = 'service.update' AND actor = 'tagger' AND target = $1 ORDER BY at DESC LIMIT 1`, svc).Scan(&action, &target, &before, &after); err != nil {
		t.Fatalf("no audit row: %v", err)
	}
	var b, af struct {
		ServiceID  string   `json:"serviceId"`
		ServiceIDs []string `json:"serviceIds"`
		Tags       []string `json:"tags"`
	}
	if json.Unmarshal([]byte(before), &b) != nil || json.Unmarshal([]byte(after), &af) != nil ||
		b.ServiceID != svc || !slices.Equal(b.ServiceIDs, []string{svc}) || !slices.Equal(b.Tags, []string{k.tag + " old"}) ||
		!slices.Equal(af.Tags, a.Tags) || af.ServiceID != svc {
		t.Fatalf("audit before %s after %s", before, after)
	}

	// [] clears; a repeated identical PATCH is fine.
	if code, a := k.patch(svc, `[]`); code != 200 || a.Tags == nil || len(a.Tags) != 0 || len(k.tagsOf(svc)) != 0 {
		t.Fatalf("clear: %d %+v", code, a)
	}
	if code, _ := k.patch(svc, `[]`); code != 200 {
		t.Fatalf("clear twice: %d", code)
	}
}

// A merged service: the id of any member is accepted, the answer names the canonical id, and the same list is written
// on every live member in one go. A retired service of the group, a service that only shares a source and a service of
// another group are not touched.
func TestPatchMergedServiceWritesEveryLiveMember(t *testing.T) {
	k := newKit(t)
	shared, ownA, ownB := k.entity("input_service"), k.entity("output_service"), k.entity("output_service")
	src := k.entity("source")
	a := k.service("a", []string{k.tag + " a-old"}, shared, ownA)
	b := k.service("b", nil, shared, ownB)
	c := k.service("c", []string{k.tag + " from-c"}, shared)
	srcOnly := k.service("srconly", []string{k.tag + " other"}, src, k.entity("input_service"))
	_ = k.service("withsrc", nil, src, shared) // links through the shared input service: a fourth member
	retired := k.service("gone", []string{k.tag + " gone"}, shared)
	k.exec(`UPDATE service SET retired_at = now() WHERE id = $1::uuid`, retired)
	canon := minOf(a, b, c, k.one(`SELECT id::text FROM service WHERE name = $1`, k.tag+" withsrc"))

	ask := b
	if ask == canon {
		ask = c
	}
	code, got := k.patch(ask, fmt.Sprintf(`["%s Sports","%s News"]`, k.tag, k.tag))
	if code != 200 || got.ID != canon {
		t.Fatalf("%d %+v, want the canonical id %s", code, got, canon)
	}
	want := []string{k.tag + " Sports", k.tag + " News"}
	rows, err := k.pool.Query(context.Background(), `SELECT id::text, tags FROM service WHERE anchor_key LIKE $1 AND retired_at IS NULL`, k.tag+":%")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	members := 0
	for rows.Next() {
		var id string
		var tags []string
		_ = rows.Scan(&id, &tags)
		if id == srcOnly {
			if !slices.Equal(tags, []string{k.tag + " other"}) {
				t.Errorf("the service of another group changed: %v", tags)
			}
			continue
		}
		members++
		if !slices.Equal(tags, want) {
			t.Errorf("member %s has %v, want %v", id, tags, want)
		}
	}
	rows.Close()
	if members != 4 {
		t.Errorf("%d members written, want 4", members)
	}
	if got := k.tagsOf(retired); !slices.Equal(got, []string{k.tag + " gone"}) {
		t.Errorf("the retired member changed: %v", got)
	}

	// The audit row names every service written.
	var after string
	if err := k.pool.QueryRow(context.Background(), `SELECT after::text FROM audit_log WHERE action='service.update' AND target = $1 ORDER BY at DESC LIMIT 1`, canon).Scan(&after); err != nil {
		t.Fatal(err)
	}
	var af struct {
		ServiceIDs []string `json:"serviceIds"`
	}
	_ = json.Unmarshal([]byte(after), &af)
	if len(af.ServiceIDs) != 4 || !slices.Contains(af.ServiceIDs, c) || slices.Contains(af.ServiceIDs, retired) {
		t.Errorf("audit serviceIds %v", af.ServiceIDs)
	}

	// The merged row of GET /services carries the tags once, and the filter finds it.
	var list listAnswer
	if code := k.call("viewer", "GET", "/api/v1/services?tag="+k.tag+"%20news", "", &list); code != 200 || len(list.Items) != 1 || list.Items[0].ID != canon || list.Items[0].MemberCount != 4 {
		t.Fatalf("merged list: %d %+v", code, list)
	}
	if got := list.Items[0].Tags; len(got) != 2 {
		t.Errorf("the merged service shows %v", got)
	}
	// The same through merge=off finds every member.
	if code := k.call("viewer", "GET", "/api/v1/services?merge=off&tag="+k.tag+"%20news", "", &list); code != 200 || len(list.Items) != 4 {
		t.Fatalf("members: %d %d", code, len(list.Items))
	}
}

// Retired services: one that was merged away resolves through forwarded_to (as GET does), one that nothing took over
// and an unknown or malformed id are 404.
func TestPatchRetiredAndUnknownServices(t *testing.T) {
	k := newKit(t)
	live := k.service("live", nil, k.entity("input_service"))
	mid := k.service("mid", nil)
	old := k.service("old", nil)
	lone := k.service("lone", nil)
	k.exec(`UPDATE service SET retired_at = now(), forwarded_to = $2::uuid WHERE id = $1::uuid`, mid, live)
	k.exec(`UPDATE service SET retired_at = now(), forwarded_to = $2::uuid WHERE id = $1::uuid`, old, mid)
	k.exec(`UPDATE service SET retired_at = now() WHERE id = $1::uuid`, lone)

	for name, id := range map[string]string{"forwarded": mid, "forwarded through a chain": old} {
		code, a := k.patch(id, fmt.Sprintf(`["%s %s"]`, k.tag, strings.ReplaceAll(name, " ", "-")))
		if code != 200 || a.ID != live {
			t.Errorf("%s: %d %+v, want the live service %s", name, code, a, live)
		}
		if got := k.tagsOf(live); !slices.Equal(got, a.Tags) {
			t.Errorf("%s: the live service has %v", name, got)
		}
	}
	if got := k.tagsOf(mid); len(got) != 0 {
		t.Errorf("the retired row was written: %v", got)
	}
	for name, id := range map[string]string{"retired without a forward": lone, "unknown": "00000000-0000-4000-8000-000000000001", "not an id": "nope"} {
		if code, _ := k.patch(id, `["x"]`); code != 404 {
			t.Errorf("%s: %d, want 404", name, code)
		}
	}
	if got := k.tagsOf(lone); len(got) != 0 {
		t.Errorf("the retired service without a forward was written: %v", got)
	}
}

func TestPatchPermissionsAndValidationAgainstPostgres(t *testing.T) {
	k := newKit(t)
	svc := k.service("perm", []string{k.tag + " keep"}, k.entity("input_service"))
	// In order: the last successful write (admin) is what must be stored; a map would make that order random.
	for _, c := range []struct {
		role string
		want int
	}{{"", 401}, {"viewer", 403}, {"operator", 403}, {"engineer", 200}, {"admin", 200}} {
		if code := k.call(c.role, "PATCH", "/api/v1/services/"+svc, `{"tags":["`+k.tag+` `+c.role+`"]}`, nil); code != c.want {
			t.Errorf("role %q: %d, want %d", c.role, code, c.want)
		}
	}
	if got := k.tagsOf(svc); !slices.Equal(got, []string{k.tag + " admin"}) {
		t.Fatalf("tags after the roles: %v", got)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf(`"t%d"`, i)
	}
	for name, body := range map[string]string{
		"21 tags": `{"tags":[` + strings.Join(many, ",") + `]}`, "41 characters": `{"tags":["` + strings.Repeat("y", 41) + `"]}`,
		"control": `{"tags":["a\u0001"]}`, "absent": `{}`, "rename": `{"name":"x"}`,
	} {
		if code := k.call("engineer", "PATCH", "/api/v1/services/"+svc, body, nil); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if got := k.tagsOf(svc); !slices.Equal(got, []string{k.tag + " admin"}) {
		t.Fatalf("a refused request changed the tags: %v", got)
	}
}

// GET /service-tags: live services only, grouped without regard to case, the most frequent spelling (ties:
// alphabetically first), sorted without regard to case, `services` counts merged services (distinct canonical ids).
func TestServiceTagsList(t *testing.T) {
	k := newKit(t)
	p := k.tag + " "
	shared := k.entity("input_service")
	m1 := k.service("m1", []string{p + "Sports", p + "news"}, shared)
	_ = k.service("m2", []string{p + "sports", p + "NEWS"}, shared) // the same merged service as m1
	s3 := k.service("s3", []string{p + "SPORTS", p + "zeta"}, k.entity("input_service"))
	s4 := k.service("s4", []string{p + "sports", p + "Alpha"}, k.entity("input_service"))
	gone := k.service("gone", []string{p + "Gone", p + "Sports"}, k.entity("input_service"))
	k.exec(`UPDATE service SET retired_at = now() WHERE id = $1::uuid`, gone)
	_, _, _ = m1, s3, s4

	var out struct {
		Tags []Count `json:"tags"`
	}
	if code := k.call("viewer", "GET", "/api/v1/service-tags", "", &out); code != 200 {
		t.Fatalf("%d", code)
	}
	var ours []Count
	for _, c := range out.Tags {
		if strings.HasPrefix(c.Tag, p) {
			ours = append(ours, c)
		}
	}
	// news: m1 and m2 are one merged service with two spellings, one vote each: the alphabetically first wins.
	// sports: m1+m2 (one service), s3, s4 = 3 services, spellings Sports 1 (m1), sports 2 (m2, s4), SPORTS 1 -> by distinct
	// canonical services: "sports" is on {m, s4}, "Sports" on {m}, "SPORTS" on {s3}: lower-case wins.
	want := []Count{{p + "Alpha", 1}, {p + "NEWS", 1}, {p + "sports", 3}, {p + "zeta", 1}}
	if !slices.Equal(ours, want) {
		t.Errorf("tags %v, want %v", ours, want)
	}
	if code := k.call("", "GET", "/api/v1/service-tags", "", nil); code != 401 {
		t.Errorf("anonymous: %d", code)
	}
	// A PATCH shows up at once.
	if code, _ := k.patch(s3, fmt.Sprintf(`["%sNEW"]`, p)); code != 200 {
		t.Fatal(code)
	}
	_ = k.call("viewer", "GET", "/api/v1/service-tags", "", &out)
	var sports, fresh int
	for _, c := range out.Tags {
		switch c.Tag {
		case p + "sports":
			sports = c.Services
		case p + "NEW":
			fresh = c.Services
		}
	}
	if sports != 2 || fresh != 1 {
		t.Errorf("after the PATCH: sports %d (want 2), new %d (want 1)", sports, fresh)
	}
}
