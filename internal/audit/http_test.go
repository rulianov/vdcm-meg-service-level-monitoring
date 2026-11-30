package audit

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

type fakeSource struct {
	entries []Entry // newest first
	lastF   Filter
	err     error
}

func (f *fakeSource) List(_ context.Context, flt Filter, cur *Cursor, limit int) ([]Entry, error) {
	f.lastF = flt
	if f.err != nil {
		return nil, f.err
	}
	start := 0
	if cur != nil {
		for i, e := range f.entries {
			if e.ID == cur.ID {
				start = i + 1
			}
		}
	}
	out := []Entry{}
	for _, e := range f.entries[start:] {
		if len(out) == limit {
			break
		}
		e.Before, e.After = nil, nil
		out = append(out, e)
	}
	return out, nil
}

func (f *fakeSource) Count(_ context.Context, flt Filter, max int) (int, error) {
	f.lastF = flt
	return min(len(f.entries), max), f.err
}

func (f *fakeSource) Get(_ context.Context, id string) (*Entry, error) {
	for _, e := range f.entries {
		if e.ID == id {
			return &e, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeSource) Each(_ context.Context, flt Filter, max int, fn func(Entry) error) error {
	f.lastF = flt
	for i, e := range f.entries {
		if i == max {
			break
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeSource) Facets(context.Context, time.Time) (Facets, error) {
	return Facets{Actors: []string{"alice"}, Actions: []string{"vdcm.create"}, Categories: []string{"vdcm"}}, f.err
}

type fakeAuth struct{ audits []string }

func (a *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		switch {
		case role == "":
			w.WriteHeader(401)
		case !role.AtLeast(min):
			w.WriteHeader(403)
		default:
			next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "root", Role: role})))
		}
	})
}

func (a *fakeAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, _, after any) {
	b, _ := json.Marshal(after)
	a.audits = append(a.audits, action+" "+target+" "+string(b))
}

type rig struct {
	src *fakeSource
	a   *fakeAuth
	mux *http.ServeMux
}

const id1, id2, id3 = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"

func newRig() *rig {
	t0 := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	r := &rig{src: &fakeSource{entries: []Entry{
		{ID: id3, At: t0.Add(2 * time.Minute), Actor: "alice", IP: "10.0.0.1", Action: "user.password_reset", Category: "user", Target: "=cmd|' /C calc'!A0", HasAfter: true, After: json.RawMessage(`{"passwordChanged":true}`)},
		{ID: id2, At: t0.Add(time.Minute), Actor: "token:ci", IP: "10.0.0.2", Action: "vdcm.update", Category: "vdcm", Target: "192.0.2.103", HasBefore: true, HasAfter: true, Before: json.RawMessage(`{"name":"A"}`), After: json.RawMessage(`{"name":"B","credentialsChanged":true}`)},
		{ID: id1, At: t0, Actor: "alice", Action: "auth.login", Category: "auth", Target: "alice"},
	}}, a: &fakeAuth{}, mux: http.NewServeMux()}
	(&Handlers{Source: r.src, Auth: r.a, Clock: clock.NewFake(t0.Add(time.Hour))}).Register(r.mux)
	return r
}

func (r *rig) do(role, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	return rec
}

func TestOnlyAdministratorsMayRead(t *testing.T) {
	r := newRig()
	for _, p := range []string{"/api/v1/audit-log", "/api/v1/audit-log/facets", "/api/v1/audit-log/export.csv", "/api/v1/audit-log/" + id1} {
		for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 403, "engineer": 403, "admin": 200} {
			if got := r.do(role, p).Code; got != want {
				t.Errorf("%s as %q: %d, want %d", p, role, got, want)
			}
		}
	}
}

func TestListPassesFiltersAndHidesValues(t *testing.T) {
	r := newRig()
	rec := r.do("admin", "/api/v1/audit-log?actor=alice&action=vdcm.*&category=vdcm&target=10.4&q=x&from=2026-11-06T08:00:00Z&to=2026-11-06T10:00:00%2B01:00")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	f := r.src.lastF
	if f.Actor != "alice" || f.Action != "vdcm.*" || f.Category != "vdcm" || f.Target != "10.4" || f.Q != "x" {
		t.Fatalf("filter: %+v", f)
	}
	if !f.From.Equal(time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)) || !f.To.Equal(time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("times: %v %v", f.From, f.To)
	}
	var body listResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if len(body.Items) != 3 || body.Total != 3 || body.TotalCapped {
		t.Fatalf("%+v", body)
	}
	if strings.Contains(rec.Body.String(), "credentialsChanged") || !body.Items[1].HasBefore || !body.Items[1].HasAfter {
		t.Fatalf("the list says whether values exist but does not carry them: %s", rec.Body)
	}
}

func TestPaginationWalksAllEntriesOnce(t *testing.T) {
	r := newRig()
	var seen []string
	path := "/api/v1/audit-log?limit=2"
	for i := 0; i < 5; i++ {
		var body listResponse
		rec := r.do("admin", path)
		if rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		for _, e := range body.Items {
			seen = append(seen, e.ID)
		}
		if body.NextCursor == "" {
			break
		}
		path = "/api/v1/audit-log?limit=2&cursor=" + body.NextCursor
	}
	if strings.Join(seen, ",") != strings.Join([]string{id3, id2, id1}, ",") {
		t.Fatalf("pages: %v", seen)
	}
}

func TestBadParametersAre400(t *testing.T) {
	r := newRig()
	for _, q := range []string{
		"from=yesterday", "to=2026-13-01T00:00:00Z", "from=2026-11-06T10:00:00Z&to=2026-11-06T09:00:00Z",
		"limit=0", "limit=201", "limit=x", "cursor=not-base64!", "cursor=YWJj", "actor=" + strings.Repeat("a", 201),
	} {
		if rec := r.do("admin", "/api/v1/audit-log?"+q); rec.Code != 400 {
			t.Errorf("%s: %d", q, rec.Code)
		}
	}
}

func TestDetailCarriesBeforeAndAfter(t *testing.T) {
	r := newRig()
	rec := r.do("admin", "/api/v1/audit-log/"+id2)
	var e Entry
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != 200 || string(e.Before) != `{"name":"A"}` || !strings.Contains(string(e.After), "credentialsChanged") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, p := range []string{"/api/v1/audit-log/00000000-0000-4000-8000-0000000000ff", "/api/v1/audit-log/not-a-uuid"} {
		if got := r.do("admin", p).Code; got != 404 {
			t.Errorf("%s: %d", p, got)
		}
	}
}

func TestExportIsCSVNeutralisesFormulasAndIsAudited(t *testing.T) {
	r := newRig()
	rec := r.do("admin", "/api/v1/audit-log/export.csv?category=user")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "attachment; filename=") {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	rows, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || strings.Join(rows[0], ",") != "id,time,actor,ip,action,target,before,after" {
		t.Fatalf("%v", rows)
	}
	if !strings.HasPrefix(rows[1][5], "'=") {
		t.Fatalf("a target starting with '=' must not reach the spreadsheet as a formula: %q", rows[1][5])
	}
	if rows[2][6] != `{"name":"A"}` {
		t.Fatalf("before value: %q", rows[2][6])
	}
	if len(r.a.audits) != 1 || !strings.HasPrefix(r.a.audits[0], "audit_log.export audit_log") || !strings.Contains(r.a.audits[0], `"rows":3`) {
		t.Fatalf("the export must be audited: %v", r.a.audits)
	}
	if r.do("admin", "/api/v1/audit-log/export.csv?from=bad").Code != 400 || len(r.a.audits) != 1 {
		t.Fatal("a rejected export is not audited")
	}
}

func TestFacets(t *testing.T) {
	r := newRig()
	var f Facets
	_ = json.Unmarshal(r.do("admin", "/api/v1/audit-log/facets").Body.Bytes(), &f)
	if len(f.Actors) != 1 || f.Categories[0] != "vdcm" {
		t.Fatalf("%+v", f)
	}
}

func TestStoreErrorIsA500WithoutDetail(t *testing.T) {
	r := newRig()
	r.src.err = context.DeadlineExceeded
	rec := r.do("admin", "/api/v1/audit-log")
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "deadline") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestCategory(t *testing.T) {
	for in, want := range map[string]string{"vdcm.create": "vdcm", "alarm_settings.remediate": "alarm_settings", "plain": "plain", ".x": ".x"} {
		if got := Category(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
