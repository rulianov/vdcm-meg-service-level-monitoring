package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func serve(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	root := fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
		"favicon.svg":   {Data: []byte("<svg/>")},
	}
	rec := httptest.NewRecorder()
	handler(root).ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestRootServesIndex(t *testing.T) {
	rec := serve(t, http.MethodGet, "/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatal("index must not be cached")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("security headers missing")
	}
}

func TestClientRoutesFallBackToIndex(t *testing.T) {
	for _, p := range []string{"/services", "/services/abc-123", "/dev/components"} {
		rec := serve(t, http.MethodGet, p)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
}

func TestAssetsAreCachedForever(t *testing.T) {
	rec := serve(t, http.MethodGet, "/assets/app.js")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

func TestMissingFilesAndAPIPathsAre404NotHTML(t *testing.T) {
	for _, p := range []string{"/assets/missing.js", "/nope.png", "/api/v1/unknown", "/api"} {
		if rec := serve(t, http.MethodGet, p); rec.Code != 404 {
			t.Errorf("%s: %d, want 404", p, rec.Code)
		}
	}
}

func TestPathTraversalIsContained(t *testing.T) {
	rec := serve(t, http.MethodGet, "/../../etc/passwd")
	if strings.Contains(rec.Body.String(), "root:") {
		t.Fatal("path traversal")
	}
}

func TestOnlyReadMethods(t *testing.T) {
	if rec := serve(t, http.MethodPost, "/"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("%d", rec.Code)
	}
}

func TestEmbeddedStubBuilds(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 {
		t.Fatalf("embedded handler: %d", rec.Code)
	}
}

func TestContentSecurityPolicyIsStrict(t *testing.T) {
	csp := serve(t, http.MethodGet, "/").Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "object-src 'none'", "base-uri 'self'", "form-action 'self'", "frame-ancestors 'none'", "connect-src 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	for _, bad := range []string{"'unsafe-eval'", "script-src 'self' 'unsafe-inline'", " * ", "http:", "ws:"} {
		if strings.Contains(csp, bad) {
			t.Errorf("CSP must not contain %q: %s", bad, csp)
		}
	}
	if serve(t, http.MethodGet, "/").Header().Get("X-Frame-Options") != "DENY" {
		t.Error("X-Frame-Options")
	}
}

// The embedded page must work under that policy: no inline script and no
// inline event handlers (the stub and the Vite build both load a module).
func TestEmbeddedIndexNeedsNoInlineScript(t *testing.T) {
	b, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := strings.ToLower(string(b))
	for i := strings.Index(page, "<script"); i >= 0; {
		end := strings.Index(page[i:], ">")
		if end < 0 || !strings.Contains(page[i:i+end], " src=") {
			t.Fatalf("inline <script> in index.html: %s", page[i:i+end+1])
		}
		next := strings.Index(page[i+end:], "<script")
		if next < 0 {
			break
		}
		i += end + next
	}
	for _, h := range []string{" onclick=", " onload=", " onerror=", "javascript:"} {
		if strings.Contains(page, h) {
			t.Errorf("inline handler %q in index.html", h)
		}
	}
}
