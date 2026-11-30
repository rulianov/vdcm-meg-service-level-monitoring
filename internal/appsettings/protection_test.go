package appsettings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

func TestProtectionValidateAndDefault(t *testing.T) {
	if DefaultProtection().Mode != ProtectionFailover {
		t.Fatal("the default is failover")
	}
	for _, ok := range []string{ProtectionFailover, ProtectionAnyBackup, ProtectionOff} {
		if err := (Protection{Mode: ok}).Validate(); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Failover", "any", "none"} {
		if (Protection{Mode: bad}).Validate() == nil {
			t.Fatalf("%q must not validate", bad)
		}
	}
}

func TestNilProtectionCacheIsTheDefault(t *testing.T) {
	var c *ProtectionCache
	if got := c.Mode(context.Background()); got != ProtectionFailover {
		t.Fatalf("got %q", got)
	}
	c.Invalidate() // must not panic
	if got := (&ProtectionCache{}).Mode(context.Background()); got != ProtectionFailover {
		t.Fatalf("a cache without a store answers with the default, got %q", got)
	}
}

func TestProtectionRoutesNeedTheRightRolesAndRejectBadInput(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/protection", strings.NewReader(`{"mode":"sometimes"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a mode that does not exist is 422, got %d: %s", rec.Code, rec.Body)
	}
	if g.min[http.MethodPut] != auth.RoleAdmin {
		t.Fatalf("changing the rule is for administrators, got %v", g.min[http.MethodPut])
	}
}
