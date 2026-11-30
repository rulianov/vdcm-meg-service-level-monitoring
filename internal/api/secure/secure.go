// Package secure wraps the whole HTTP handler of the api role with the
// protections that do not belong to any single endpoint: security response
// headers, a request body cap, and rate limits on the expensive endpoints
// (docs/ARCHITECTURE.md §11).
package secure

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// APICSP is the Content-Security-Policy of the JSON endpoints: they serve no
// page, so nothing may load or embed anything.
const APICSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// ImportPath is the one endpoint that takes a file; its own handler enforces
// the 5 MB file limit and this wrapper only adds an outer bound.
const ImportPath = "/api/v1/vdcms/import"

// ImportBodyLimit bounds the request body of ImportPath (the 5 MB file plus
// multipart framing).
const ImportBodyLimit = 6 << 20

// UploadChunkPath matches PUT /api/v1/upgrade/packages/{id}/content, the chunked upload of a
// device software package (internal/upgrade). Its handler bounds each chunk itself
// (upgrade.MaxChunk); this wrapper only adds the outer bound UploadChunkLimit.
var UploadChunkPath = regexp.MustCompile(`^/api/v1/upgrade/packages/[0-9a-fA-F-]{36}/content$`)

// UploadChunkLimit bounds one chunk request (32 MiB of data and a little room).
const UploadChunkLimit = 33 << 20

// Rule limits one group of expensive requests per caller.
type Rule struct {
	Name   string
	Match  func(r *http.Request) bool
	PerMin int
}

// Options configures Wrap.
type Options struct {
	// CookieName is the session cookie, so that callers are told apart by
	// session rather than only by address.
	CookieName string
	// Rules are the rate limits; DefaultRules when nil.
	Rules []Rule
	// Now is the clock (tests).
	Now func() time.Time
	// NoHSTS never sends Strict-Transport-Security. The monitor sets it for a
	// generated, self-signed certificate: a browser that has stored the header
	// refuses to let its user click through a certificate error, so a CA that
	// was never trusted, was removed or was replaced would lock the user out.
	NoHSTS bool
}

// DefaultRules are generous: a person using the UI never meets them; a script
// hammering search, exports or reports does. Limits are per caller (session,
// token or address) and per minute.
func DefaultRules() []Rule {
	isGet := func(r *http.Request, p string) bool { return r.Method == http.MethodGet && r.URL.Path == p }
	return []Rule{
		{"search", func(r *http.Request) bool { return isGet(r, "/api/v1/search") }, 600},
		{"export", func(r *http.Request) bool {
			return isGet(r, "/api/v1/vdcms/export.xlsx") || isGet(r, "/api/v1/audit-log/export.csv")
		}, 12},
		{"import", func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == ImportPath }, 12},
		{"reports", func(r *http.Request) bool {
			return r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/reports/")
		}, 120},
		{"metric-query", func(r *http.Request) bool { return r.URL.Path == "/api/v1/metrics/query" }, 900},
		// Requests that make the server open connections to other hosts.
		{"outbound-test", func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/") && strings.HasSuffix(r.URL.Path, "/test") ||
				r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/alarm-audit/run")
		}, 60},
	}
}

// Wrap returns next with the protections applied.
func Wrap(next http.Handler, opt Options) http.Handler {
	if opt.Rules == nil {
		opt.Rules = DefaultRules()
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	lim := &limiter{now: opt.Now, windows: map[string]*window{}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w, r, opt.NoHSTS)
		if limitBody(w, r) {
			return
		}
		for _, rule := range opt.Rules {
			if !rule.Match(r) {
				continue
			}
			if wait := lim.take(rule.Name+"|"+callerKey(r, opt.CookieName), rule.PerMin); wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
				httpx.WriteProblem(w, r, http.StatusTooManyRequests, "too many "+rule.Name+" requests; try again shortly")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isAPI reports paths that serve data rather than the web UI.
func isAPI(p string) bool {
	return strings.HasPrefix(p, "/api/") || p == "/metrics" || p == "/healthz" || p == "/readyz"
}

func setHeaders(w http.ResponseWriter, r *http.Request, noHSTS bool) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	if isAPI(r.URL.Path) {
		// Handlers may relax these (a thumbnail may be cached for seconds).
		h.Set("Content-Security-Policy", APICSP)
		h.Set("Cache-Control", "no-store")
	}
	// HSTS only where TLS is terminated: a browser ignores the header on plain
	// HTTP, and sending it there would only mislead.
	if !noHSTS && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// limitBody caps request bodies. JSON handlers already read through
// httpx.Decode with the same limit; this is the outer bound for everything
// else. It returns true when it has answered the request.
func limitBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return false
	}
	max := int64(httpx.MaxBody)
	if r.URL.Path == ImportPath {
		max = ImportBodyLimit
	}
	if r.Method == http.MethodPut && UploadChunkPath.MatchString(r.URL.Path) {
		max = UploadChunkLimit
	}
	if r.ContentLength > max {
		httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request body too large")
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, max)
	return false
}

// callerKey identifies who is asking: the API token or session when there is
// one (many people can share an address behind a proxy), else the address.
func callerKey(r *http.Request, cookieName string) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return "t:" + short(h)
	}
	if cookieName != "" {
		if c, err := r.Cookie(cookieName); err == nil && c.Value != "" {
			return "s:" + short(c.Value)
		}
	}
	return "ip:" + auth.ClientIP(r)
}

func short(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

type window struct {
	start time.Time
	n     int
}

type limiter struct {
	mu      sync.Mutex
	now     func() time.Time
	windows map[string]*window
}

// take counts one request and returns 0 if it is allowed, else how long until
// the window ends.
func (l *limiter) take(key string, perMin int) time.Duration {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.windows) > 20000 { // bound memory
		for k, w := range l.windows {
			if now.Sub(w.start) >= time.Minute {
				delete(l.windows, k)
			}
		}
		if len(l.windows) > 20000 { // a flood of distinct callers: start over rather than grow
			l.windows = map[string]*window{}
		}
	}
	w := l.windows[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		l.windows[key] = &window{start: now, n: 1}
		return 0
	}
	w.n++
	if w.n <= perMin {
		return 0
	}
	return w.start.Add(time.Minute).Sub(now)
}
