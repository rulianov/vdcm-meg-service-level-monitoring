package search

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

type passGuard struct{}

func (passGuard) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }

func TestShortQueryNeedsNoDatabase(t *testing.T) {
	mux := http.NewServeMux()
	(&Handlers{Auth: passGuard{}}).Register(mux) // nil pool: a short query must not reach it
	for _, q := range []string{"", "a", "%20a%20"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/search?q="+q, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"groups":[]`) {
			t.Fatalf("%q: %d %s", q, rec.Code, rec.Body)
		}
	}
}

func TestRejectsBadInput(t *testing.T) {
	mux := http.NewServeMux()
	(&Handlers{Auth: passGuard{}}).Register(mux)
	for _, u := range []string{"?q=" + strings.Repeat("x", 121), "?q=ab&limit=abc", "?q=ab&limit=99"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/search"+u, nil))
		if rec.Code != 400 || rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Fatalf("%s: %d %s", u, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
}

func TestSnippet(t *testing.T) {
	if got := snippet("short", "sh"); got != "short" {
		t.Fatal(got)
	}
	long := strings.Repeat("a", 300) + "NEEDLE" + strings.Repeat("b", 300)
	got := snippet(long, "needle")
	if !strings.Contains(got, "NEEDLE") || len([]rune(got)) > snippetRunes+2 || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatal(got)
	}
	if got := snippet(strings.Repeat("é", 300), "é"); len([]rune(got)) > snippetRunes+1 {
		t.Fatal(len([]rune(got)))
	}
}
