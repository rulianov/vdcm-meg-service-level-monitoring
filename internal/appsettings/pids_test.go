package appsettings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

func TestPidsDefaultIsOn(t *testing.T) {
	if !DefaultPids().Enabled || DefaultPids().Validate() != nil {
		t.Fatalf("the PID list is on until an administrator switches it off: %+v", DefaultPids())
	}
}

func TestPidsRoutes(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	// The store has no pool: a bad body is refused before it is touched.
	for body, want := range map[string]int{
		`{}`:                       http.StatusUnprocessableEntity,
		`{"enabled":null}`:         http.StatusUnprocessableEntity,
		`{"enabled":"yes"}`:        http.StatusBadRequest,
		`{"enabled":true,"x":1}`:   http.StatusBadRequest,
		``:                         http.StatusBadRequest,
		`{"enabled":true} {"a":1}`: http.StatusBadRequest,
		`not json`:                 http.StatusBadRequest,
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/pids", strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("PUT %q: %d, want %d: %s", body, rec.Code, want, rec.Body)
		}
	}
	if g.min[http.MethodPut] != auth.RoleAdmin {
		t.Fatalf("changing the setting is for administrators, got %v", g.min[http.MethodPut])
	}
	func() {
		defer func() { _ = recover() }() // no pool behind the store
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/settings/pids", nil))
	}()
	if g.min[http.MethodGet] != auth.RoleViewer {
		t.Fatalf("reading is for any signed-in user, got %v", g.min[http.MethodGet])
	}
}
