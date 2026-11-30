package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, mux *http.ServeMux, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestHealthzIsAlwaysOK(t *testing.T) {
	r := New()
	r.Add("db", func(context.Context) error { return errors.New("down") })
	mux := http.NewServeMux()
	r.Register(mux)
	if code, _ := get(t, mux, "/healthz"); code != 200 {
		t.Fatalf("liveness must not depend on dependencies: %d", code)
	}
}

func TestReadyzReflectsChecks(t *testing.T) {
	r := New()
	var dbErr error
	r.Add("db", func(context.Context) error { return dbErr })
	mux := http.NewServeMux()
	r.Register(mux)

	if code, body := get(t, mux, "/readyz"); code != 200 || !strings.Contains(body, `"db":"ok"`) {
		t.Fatalf("%d %s", code, body)
	}
	dbErr = errors.New("connection refused")
	code, body := get(t, mux, "/readyz")
	if code != 503 || !strings.Contains(body, "connection refused") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestReadyzCacheSharesOneRunOfTheChecks(t *testing.T) {
	r := New()
	r.CacheFor = time.Hour
	runs := 0
	r.Add("db", func(context.Context) error { runs++; return nil })
	mux := http.NewServeMux()
	r.Register(mux)
	for i := 0; i < 5; i++ {
		if code, _ := get(t, mux, "/readyz"); code != 200 {
			t.Fatalf("readyz %d", code)
		}
	}
	if runs != 1 {
		t.Fatalf("checks ran %d times for 5 requests within the cache period, want 1", runs)
	}
}
