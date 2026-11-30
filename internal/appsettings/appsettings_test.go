package appsettings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

func TestServicesValidate(t *testing.T) {
	if err := DefaultServices().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Services{{GroupBy: "", NameFrom: NameFromService}, {GroupBy: GroupNone, NameFrom: "x"}, {GroupBy: "channel", NameFrom: NameFromService}} {
		if bad.Validate() == nil {
			t.Fatalf("%+v must not validate", bad)
		}
	}
}

// guard records the lowest role a route asks for and lets the request through.
type guard struct{ min map[string]auth.Role }

func (g guard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.min[r.Method] = min
		next(w, r)
	})
}
func (guard) Audit(context.Context, *auth.Principal, string, string, any, any) {}

func TestRoutesNeedTheRightRolesAndRejectBadInput(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	// The store has no pool: a bad body must be refused before it is touched.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/services", strings.NewReader(`{"groupBy":"everything","nameFrom":"service"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a mode that does not exist is 422, got %d: %s", rec.Code, rec.Body)
	}
	if g.min[http.MethodPut] != auth.RoleAdmin {
		t.Fatalf("changing the setting is for administrators, got %v", g.min[http.MethodPut])
	}
	// Reading needs only a viewer; the nil pool makes the read fail, which is all the route table is checked with.
	func() {
		defer func() { _ = recover() }()
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/settings/services", nil))
	}()
	if g.min[http.MethodGet] != auth.RoleViewer {
		t.Fatalf("reading is for any signed-in user, got %v", g.min[http.MethodGet])
	}
}
