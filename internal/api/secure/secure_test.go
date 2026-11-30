package secure

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func echo() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			http.Error(w, "too big", http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("X-Read", strings.Repeat("x", int(n%7)))
		w.WriteHeader(http.StatusNoContent)
	})
}

func serve(h http.Handler, method, target string, body []byte, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	r.RemoteAddr = "10.0.0.5:4000"
	if mod != nil {
		mod(r)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestHeadersOnEveryResponse(t *testing.T) {
	h := Wrap(echo(), Options{})
	for _, path := range []string{"/api/v1/overview", "/api/nope", "/", "/assets/app.js", "/healthz", "/metrics"} {
		rec := serve(h, "GET", path, nil, nil)
		for k, want := range map[string]string{
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "DENY",
			"Referrer-Policy":              "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
			"Cross-Origin-Opener-Policy":   "same-origin",
		} {
			if got := rec.Header().Get(k); got != want {
				t.Errorf("%s %s = %q, want %q", path, k, got, want)
			}
		}
		if rec.Header().Get("Permissions-Policy") == "" {
			t.Errorf("%s: no Permissions-Policy", path)
		}
		if rec.Header().Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS over plain HTTP", path)
		}
	}
}

func TestAPIResponsesAreNotCachedAndHaveANoneCSP(t *testing.T) {
	h := Wrap(echo(), Options{})
	for _, path := range []string{"/api/v1/overview", "/api/v1/users", "/metrics", "/readyz"} {
		rec := serve(h, "GET", path, nil, nil)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s Cache-Control = %q", path, rec.Header().Get("Cache-Control"))
		}
		if csp := rec.Header().Get("Content-Security-Policy"); csp != APICSP || !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s CSP = %q", path, csp)
		}
	}
	// The web UI sets its own CSP and caching; the wrapper must not impose the API ones on it.
	rec := serve(Wrap(echo(), Options{}), "GET", "/services/abc", nil, nil)
	if rec.Header().Get("Cache-Control") != "" || rec.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("UI routes are left to the UI handler: %v", rec.Header())
	}
	// A handler may relax the default for its own response.
	relaxed := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, max-age=5")
	}), Options{})
	if got := serve(relaxed, "GET", "/api/v1/thumbnails/x", nil, nil).Header().Get("Cache-Control"); got != "private, max-age=5" {
		t.Errorf("handler override lost: %q", got)
	}
}

func TestHSTSOnlyWhereTLSIsTerminated(t *testing.T) {
	h := Wrap(echo(), Options{})
	tlsReq := serve(h, "GET", "/", nil, func(r *http.Request) { r.TLS = &tls.ConnectionState{} })
	if got := tlsReq.Header().Get("Strict-Transport-Security"); !strings.HasPrefix(got, "max-age=") {
		t.Errorf("HSTS over TLS = %q", got)
	}
	proxied := serve(h, "GET", "/", nil, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") })
	if proxied.Header().Get("Strict-Transport-Security") == "" {
		t.Error("HSTS behind a TLS-terminating proxy")
	}
}

func TestNoHSTSOption(t *testing.T) {
	h := Wrap(echo(), Options{NoHSTS: true})
	for name, mod := range map[string]func(*http.Request){
		"tls":     func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		"proxied": func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") },
	} {
		if got := serve(h, "GET", "/", nil, mod).Header().Get("Strict-Transport-Security"); got != "" {
			t.Errorf("%s: HSTS %q although it is switched off", name, got)
		}
	}
}

func TestBodyIsCapped(t *testing.T) {
	h := Wrap(echo(), Options{})
	big := bytes.Repeat([]byte("a"), 2<<20)
	if rec := serve(h, "POST", "/api/v1/alarm-masks", big, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("2 MiB JSON body: %d", rec.Code)
	}
	// A body with no declared length is cut off while it is read.
	rec := serve(h, "POST", "/api/v1/alarm-masks", nil, func(r *http.Request) {
		r.Body = io.NopCloser(io.LimitReader(zeros{}, 3<<20))
		r.ContentLength = -1
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("chunked body: %d", rec.Code)
	}
	if rec := serve(h, "POST", "/api/v1/alarm-masks", big[:1<<19], nil); rec.Code != http.StatusNoContent {
		t.Errorf("512 KiB body: %d", rec.Code)
	}
	// The import takes a file of up to 5 MB.
	file := bytes.Repeat([]byte("b"), 5<<20)
	if rec := serve(h, "POST", ImportPath, file, nil); rec.Code != http.StatusNoContent {
		t.Errorf("5 MB import: %d", rec.Code)
	}
	if rec := serve(h, "POST", ImportPath, bytes.Repeat([]byte("b"), 7<<20), nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("7 MB import: %d", rec.Code)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRateLimitsExpensiveEndpointsPerCaller(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	h := Wrap(echo(), Options{CookieName: "vm_session", Now: func() time.Time { return now }})

	as := func(cookie string) func(*http.Request) {
		return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "vm_session", Value: cookie}) }
	}
	for i := 1; i <= 12; i++ {
		if rec := serve(h, "GET", "/api/v1/vdcms/export.xlsx", nil, as("alice")); rec.Code != http.StatusNoContent {
			t.Fatalf("export %d: %d", i, rec.Code)
		}
	}
	rec := serve(h, "GET", "/api/v1/vdcms/export.xlsx", nil, as("alice"))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Header().Get("Content-Type"), "problem+json") {
		t.Fatalf("13th export: %d %v", rec.Code, rec.Header())
	}
	if rec := serve(h, "GET", "/api/v1/vdcms/export.xlsx", nil, as("bob")); rec.Code != http.StatusNoContent {
		t.Fatalf("another session has its own budget: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/audit-log/export.csv", nil, as("alice")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("exports share a budget: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/overview", nil, as("alice")); rec.Code != http.StatusNoContent {
		t.Fatalf("ordinary endpoints are not limited: %d", rec.Code)
	}
	now = now.Add(61 * time.Second)
	if rec := serve(h, "GET", "/api/v1/vdcms/export.xlsx", nil, as("alice")); rec.Code != http.StatusNoContent {
		t.Fatalf("the budget comes back after a minute: %d", rec.Code)
	}
}

func TestUsualUseNeverMeetsTheLimits(t *testing.T) {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	h := Wrap(echo(), Options{CookieName: "vm_session", Now: func() time.Time { return now }})
	// Typing in the search box: one request per key press for 30 seconds.
	for i := 0; i < 150; i++ {
		now = now.Add(200 * time.Millisecond)
		if rec := serve(h, "GET", "/api/v1/search?q=mux", nil, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("search %d: %d", i, rec.Code)
		}
	}
}

func TestRulesMatchTheRightRequests(t *testing.T) {
	names := func(method, path string) []string {
		var out []string
		r := httptest.NewRequest(method, path, nil)
		for _, rule := range DefaultRules() {
			if rule.Match(r) {
				out = append(out, rule.Name)
			}
		}
		return out
	}
	for _, tc := range []struct {
		method, path, want string
	}{
		{"GET", "/api/v1/search", "search"},
		{"GET", "/api/v1/vdcms/export.xlsx", "export"},
		{"GET", "/api/v1/audit-log/export.csv", "export"},
		{"POST", "/api/v1/vdcms/import", "import"},
		{"GET", "/api/v1/reports/availability", "reports"},
		{"POST", "/api/v1/metrics/query", "metric-query"},
		{"POST", "/api/v1/vdcms/test", "outbound-test"},
		{"POST", "/api/v1/vdcms/abc/test", "outbound-test"},
		{"POST", "/api/v1/notification-channels/abc/test", "outbound-test"},
		{"POST", "/api/v1/vdcms/abc/alarm-audit/run", "outbound-test"},
		{"GET", "/api/v1/overview", ""},
		{"POST", "/api/v1/incidents/ack", ""},
	} {
		got := strings.Join(names(tc.method, tc.path), ",")
		if got != tc.want {
			t.Errorf("%s %s matched %q, want %q", tc.method, tc.path, got, tc.want)
		}
	}
}
