package query

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// roleGuard enforces the minimum role from the X-Test-Role header (401 without one, 403 below it) and records the
// audit calls, like the real guard would write them. The handlers under test have no pool: every request here must be
// settled before the database is reached.
type roleGuard struct{ audits *[]auditCall }

type auditCall struct {
	Action, Target string
	After          map[string]any
}

func (g roleGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), &auth.Principal{Username: "eve", Role: role})))
	})
}

func (g roleGuard) Audit(_ context.Context, _ *auth.Principal, action, target string, _, after any) {
	c := auditCall{Action: action, Target: target}
	if m, ok := after.(map[string]any); ok {
		c.After = m
	}
	*g.audits = append(*g.audits, c)
}

func bulkDeleteMux() (*http.ServeMux, *[]auditCall) {
	var audits []auditCall
	mux := http.NewServeMux()
	(&Handlers{Auth: roleGuard{audits: &audits}, Clock: clock.NewFake(time.Now())}).Register(mux)
	return mux, &audits
}

func postDelete(mux *http.ServeMux, role string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	switch b := body.(type) {
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req := httptest.NewRequest("POST", "/api/v1/alarms/delete", rd)
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func uuids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
	}
	return out
}

func TestBulkDeleteRoleMatrix(t *testing.T) {
	mux, audits := bulkDeleteMux()
	body := map[string]any{"ids": []string{"not-a-uuid"}}
	for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 403, "engineer": 200, "admin": 200} {
		if rec := postDelete(mux, role, body); rec.Code != want {
			t.Errorf("role %q: %d, want %d (%s)", role, rec.Code, want, rec.Body)
		}
	}
	// The refused ones wrote nothing: only the two allowed calls left their summary.
	if len(*audits) != 2 {
		t.Fatalf("audit records: %+v", *audits)
	}
}

func TestBulkDeleteValidation(t *testing.T) {
	mux, audits := bulkDeleteMux()
	for name, c := range map[string]struct {
		body any
		want int
	}{
		"no ids":             {map[string]any{"ids": []string{}}, 422},
		"ids missing":        {map[string]any{}, 422},
		"null ids":           {`{"ids": null}`, 422},
		"201 ids":            {map[string]any{"ids": uuids(201)}, 422},
		"bad reraise":        {map[string]any{"ids": []string{"x"}, "reraise": "maybe"}, 422},
		"reraise wrong case": {map[string]any{"ids": []string{"x"}, "reraise": "HOLD"}, 422},
		"reraise not text":   {`{"ids":["x"],"reraise":true}`, 400},
		"unknown field":      {`{"ids":["x"],"force":true}`, 400},
		"not json":           {`ids`, 400},
		"empty body":         {``, 400},
		"ids not a list":     {`{"ids":"x"}`, 400},
		"ids not text":       {`{"ids":[1]}`, 400},
		"trailing data":      {`{"ids":["x"]} {}`, 400},
		"reraise hold":       {map[string]any{"ids": []string{"x"}, "reraise": "hold"}, 200},
		"reraise allow":      {map[string]any{"ids": []string{"x"}, "reraise": "allow"}, 200},
		"reraise empty":      {map[string]any{"ids": []string{"x"}, "reraise": ""}, 200},
	} {
		if rec := postDelete(mux, "engineer", c.body); rec.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", name, rec.Code, c.want, rec.Body)
		}
	}
	for _, a := range *audits {
		if a.Action != "alarm.delete_bulk" {
			t.Errorf("a refused or empty request wrote %q", a.Action)
		}
	}
}

// 200 ids are accepted: all of them malformed here, so none reaches the database, and each is its own notFound.
func TestBulkDeleteLimit(t *testing.T) {
	mux, _ := bulkDeleteMux()
	ids := make([]string, 200)
	for i := range ids {
		ids[i] = fmt.Sprintf("bad-%d", i)
	}
	rec := postDelete(mux, "engineer", map[string]any{"ids": ids})
	var out bulkDeleteResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Results) != 200 || out.Counts.Requested != 200 || out.Counts.NotFound != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// Malformed ids are answered per item (as the bulk acknowledge does), repeats are folded, and the summary audit record
// is written even when nothing was deleted.
func TestBulkDeleteBadIDsAndFolding(t *testing.T) {
	mux, audits := bulkDeleteMux()
	rec := postDelete(mux, "engineer", map[string]any{"ids": []string{"not-a-uuid", "", " not-a-uuid ", "NOT-A-UUID", "other", "other"}})
	var out bulkDeleteResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var got []string
	for _, it := range out.Results {
		if it.Status != delNotFound || it.Message == "" || it.Held != nil || it.WasState != "" {
			t.Errorf("item %+v", it)
		}
		got = append(got, it.ID)
	}
	if want := []string{"not-a-uuid", "", "other"}; !reflect.DeepEqual(got, want) {
		t.Errorf("results %q, want %q", got, want)
	}
	if out.Counts != (bulkDeleteCounts{Requested: 3, NotFound: 3}) {
		t.Errorf("counts %+v", out.Counts)
	}
	if len(*audits) != 1 || (*audits)[0].Action != "alarm.delete_bulk" || (*audits)[0].Target != "batch" {
		t.Fatalf("audits %+v", *audits)
	}
	a := (*audits)[0].After
	if a["reraise"] != "hold" || a["actor"] != "eve" || !reflect.DeepEqual(a["deleted"], []string{}) || !reflect.DeepEqual(a["ids"], []string{"not-a-uuid", "", "other"}) {
		t.Errorf("audit %+v", a)
	}
}

func TestFoldIDs(t *testing.T) {
	u := "0192F5A0-7C1E-7D2A-8B3C-4D5E6F708192"
	got := foldIDs([]string{u, strings.ToLower(u), " " + u + "\n", "b", "a", "b"})
	if want := []string{u, "b", "a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestParseReraise(t *testing.T) {
	for in, want := range map[string]string{"": "hold", "hold": "hold", "allow": "allow"} {
		if got, ok := parseReraise(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"maybe", "HOLD", " hold", "none"} {
		if _, ok := parseReraise(in); ok {
			t.Errorf("%q must be refused", in)
		}
	}
}
