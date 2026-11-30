package query

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"vdcm-monitor/internal/auth"
)

type openGuard struct{}

func (openGuard) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }

// The id in a URL is compared with the uuid column itself (so that the primary key is used), which PostgreSQL rejects
// for text that is not a UUID. The handlers answer "no such ..." for such an id before they reach the database; the
// handlers here have no pool, so a request that got past the guard would panic.
func TestNonUUIDIdsAreNotFoundWithoutTouchingTheDatabase(t *testing.T) {
	mux := http.NewServeMux()
	(&Handlers{Auth: openGuard{}}).Register(mux)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/services/not-a-uuid"},
		{"GET", "/api/v1/services/not-a-uuid/issues"},
		{"GET", "/api/v1/alarms/not-a-uuid"},
		{"GET", "/api/v1/alarms/not-a-uuid/comments"},
		{"GET", "/api/v1/incidents/not-a-uuid"},
		{"GET", "/api/v1/incidents/not-a-uuid/services"},
		{"POST", "/api/v1/incidents/not-a-uuid/ack"},
		{"POST", "/api/v1/alarms/not-a-uuid/ack"},
		{"GET", "/api/v1/services/0192f5a0-7c1e-7d2a-8b3c-4d5e6f70819"}, // one character short
	} {
		req := httptest.NewRequest(c.method, c.path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d, want 404", c.method, c.path, rec.Code)
		}
	}
}
