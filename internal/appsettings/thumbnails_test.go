package appsettings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

func TestThumbnailsValidate(t *testing.T) {
	if err := DefaultThumbnails().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Thumbnails{
		{Enabled: true, RefreshSeconds: 1, MaxPerDevice: 4},
		{Enabled: true, RefreshSeconds: 301, MaxPerDevice: 4},
		{Enabled: true, RefreshSeconds: 5, MaxPerDevice: 0},
		{Enabled: true, RefreshSeconds: 5, MaxPerDevice: 9},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v must not validate", bad)
		}
	}
	if err := (Thumbnails{Enabled: false, RefreshSeconds: 300, MaxPerDevice: 8}).Validate(); err != nil {
		t.Errorf("the kill switch with the widest limits is valid: %v", err)
	}
}

func TestThumbnailRoutes(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/thumbnails", strings.NewReader(`{"enabled":true,"refreshSeconds":1,"maxPerDevice":4}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a refresh of 1 s is 422, got %d: %s", rec.Code, rec.Body)
	}
	if g.min[http.MethodPut] != auth.RoleAdmin {
		t.Fatalf("changing the setting is for administrators, got %v", g.min[http.MethodPut])
	}
	func() {
		defer func() { _ = recover() }()
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/settings/thumbnails", nil))
	}()
	if g.min[http.MethodGet] != auth.RoleViewer {
		t.Fatalf("reading is for any signed-in user, got %v", g.min[http.MethodGet])
	}
}
