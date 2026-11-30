package servicetag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
)

type fakeStore struct {
	got  [][]string
	ids  []string
	fail error
}

func (f *fakeStore) Set(_ context.Context, id string, tags []string) (*Change, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	f.ids, f.got = append(f.ids, id), append(f.got, tags)
	return &Change{ID: "canon", ServiceIDs: []string{"canon", id}, Before: []string{"old"}, After: tags}, nil
}

func (f *fakeStore) List(context.Context) ([]Count, error) { return nil, nil }

type fakeAuth struct {
	mu     sync.Mutex
	audits []string
}

func (f *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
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
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "tester", Role: role})))
	})
}

func (f *fakeAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, before, after any) {
	b, _ := json.Marshal([]any{before, after})
	f.mu.Lock()
	f.audits = append(f.audits, action+" "+target+" "+string(b))
	f.mu.Unlock()
}

func rig(t *testing.T) (*http.ServeMux, *fakeStore, *fakeAuth) {
	t.Helper()
	st, au := &fakeStore{}, &fakeAuth{}
	mux := http.NewServeMux()
	(&Handlers{Store: st, Auth: au}).Register(mux)
	return mux, st, au
}

func patch(mux *http.ServeMux, role, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PATCH", "/api/v1/services/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPatchNormalisesTagsLikeDeviceTags(t *testing.T) {
	mux, st, au := rig(t)
	rec := patch(mux, "engineer", "S1", `{"tags":["  Sports  ", "sports", "", "News  Desk", "SPORTS"]}`)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if want := []string{"Sports", "News Desk"}; len(st.got) != 1 || !slices.Equal(st.got[0], want) {
		t.Fatalf("stored %v, want %v", st.got, want)
	}
	var out struct {
		ID   string   `json:"id"`
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID != "canon" || !slices.Equal(out.Tags, []string{"Sports", "News Desk"}) {
		t.Fatalf("answer %s (%v)", rec.Body, err)
	}
	if len(au.audits) != 1 || !strings.HasPrefix(au.audits[0], "service.update canon ") ||
		!strings.Contains(au.audits[0], `"tags":["old"]`) || !strings.Contains(au.audits[0], `"tags":["Sports","News Desk"]`) {
		t.Fatalf("audit %v", au.audits)
	}
}

func TestPatchEmptyListClears(t *testing.T) {
	mux, st, _ := rig(t)
	rec := patch(mux, "admin", "S1", `{"tags":[]}`)
	if rec.Code != 200 || len(st.got) != 1 || st.got[0] == nil || len(st.got[0]) != 0 || !strings.Contains(rec.Body.String(), `"tags":[]`) {
		t.Fatalf("%d %s stored %#v", rec.Code, rec.Body, st.got)
	}
}

func TestPatchRefusesWhatDeviceTagsRefuse(t *testing.T) {
	mux, st, au := rig(t)
	var many []string
	for i := 0; i < devicetag.MaxTagsPerDevice+1; i++ {
		many = append(many, fmt.Sprintf("t%d", i))
	}
	manyJSON, _ := json.Marshal(map[string]any{"tags": many})
	for name, tc := range map[string]struct{ body, msg string }{
		"21 tags":         {string(manyJSON), "a device carries at most 20 tags, got 21"},
		"41 characters":   {`{"tags":["` + strings.Repeat("x", 41) + `"]}`, "is too long: at most 40 characters"},
		"control":         {`{"tags":["a\u0007b"]}`, "must not contain control characters"},
		"tab inside":      {`{"tags":["a\u0000b"]}`, "must not contain control characters"},
		"absent":          {`{}`, "tags is required"},
		"null":            {`{"tags":null}`, "tags is required"},
		"rename":          {`{"name":"x"}`, "unknown field"},
		"rename and tags": {`{"name":"x","tags":[]}`, "unknown field"},
		"not a list":      {`{"tags":"a"}`, "invalid JSON"},
		"empty body":      {``, "empty"},
	} {
		rec := patch(mux, "engineer", "S1", tc.body)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.msg) {
			t.Errorf("%s: %d %s, want 400 with %q", name, rec.Code, rec.Body, tc.msg)
		}
	}
	// 20 tags of 40 characters pass (boundaries); a repeat does not count twice.
	var ok []string
	for i := 0; i < devicetag.MaxTagsPerDevice; i++ {
		ok = append(ok, fmt.Sprintf("%039d%d", i, i%10))
	}
	ok = append(ok, strings.ToUpper(ok[0]))
	okJSON, _ := json.Marshal(map[string]any{"tags": ok})
	if rec := patch(mux, "engineer", "S1", string(okJSON)); rec.Code != 200 {
		t.Errorf("20 tags of 40 characters: %d %s", rec.Code, rec.Body)
	}
	if len(st.got) != 1 || len(au.audits) != 1 {
		t.Errorf("a refused request wrote: %d writes, %d audits", len(st.got), len(au.audits))
	}
	// The field is `tags`.
	rec := patch(mux, "engineer", "S1", string(manyJSON))
	var p struct {
		Errors []struct{ Field, Code string } `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || len(p.Errors) != 1 || p.Errors[0].Field != "tags" {
		t.Errorf("field errors %s (%v)", rec.Body, err)
	}
}

func TestPatchRolesAndErrors(t *testing.T) {
	mux, st, _ := rig(t)
	for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 403, "engineer": 200, "admin": 200} {
		if rec := patch(mux, role, "S1", `{"tags":["a"]}`); rec.Code != want {
			t.Errorf("role %q: %d, want %d", role, rec.Code, want)
		}
	}
	if len(st.got) != 2 {
		t.Errorf("writes %d, want 2 (engineer and admin)", len(st.got))
	}
	st.fail = ErrNotFound
	if rec := patch(mux, "engineer", "S1", `{"tags":["a"]}`); rec.Code != 404 {
		t.Errorf("unknown service: %d", rec.Code)
	}
	st.fail = fmt.Errorf("boom")
	if rec := patch(mux, "engineer", "S1", `{"tags":["a"]}`); rec.Code != 500 || strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("a store failure: %d %s", rec.Code, rec.Body)
	}
}

func TestCountsGroupWithoutRegardToCase(t *testing.T) {
	got := Counts([]devicetag.Pair{
		{Device: "g1", Tag: "sports"}, {Device: "g1", Tag: "Sports"}, {Device: "g2", Tag: "Sports"}, {Device: "g3", Tag: "SPORTS"},
		{Device: "g1", Tag: "news"}, {Device: "g2", Tag: "  "}, {Device: "g2", Tag: "Alpha"},
	})
	want := []Count{{"Alpha", 1}, {"news", 1}, {"Sports", 3}}
	if !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := Counts(nil); got == nil || len(got) != 0 {
		t.Errorf("no pairs: %#v, want an empty non-nil list", got)
	}
}

func TestListAnswersAnEmptyListNotNull(t *testing.T) {
	mux, _, _ := rig(t)
	req := httptest.NewRequest("GET", "/api/v1/service-tags", bytes.NewReader(nil))
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"tags":[]}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	req = httptest.NewRequest("GET", "/api/v1/service-tags", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("anonymous: %d", rec.Code)
	}
}
