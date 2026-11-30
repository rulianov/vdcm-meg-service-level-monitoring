// Package webui serves the built React application from the binary. The build
// output of web/ is copied into internal/webui/dist by "make web"; a stub
// index.html is committed so the binary always builds.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the single-page application: files that exist are served as
// they are (assets with long-lived cache headers), every other path under it
// returns index.html so client-side routes work on reload.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return handler(sub)
}

func handler(root fs.FS) http.Handler {
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(root, p); err == nil && !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				// Vite names assets by content hash.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			setSecurityHeaders(w)
			files.ServeHTTP(w, r)
			return
		}
		// Unknown API paths must not turn into HTML.
		if strings.HasPrefix(p, "api/") || p == "api" {
			http.NotFound(w, r)
			return
		}
		// A missing file with an extension is a real 404, not a client route.
		if path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
		b, err := fs.ReadFile(root, "index.html")
		if err != nil {
			http.Error(w, "web UI not built", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		setSecurityHeaders(w)
		_, _ = w.Write(b)
	})
}

// CSP is the Content-Security-Policy of the web UI. Scripts and styles come
// from the same origin only (the build has no inline script); inline styles are
// allowed because the UI sets style attributes. connect-src 'self' also covers
// the WebSocket of the same origin in current browsers.
const CSP = "default-src 'self'; script-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; " +
	"connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", CSP)
}
