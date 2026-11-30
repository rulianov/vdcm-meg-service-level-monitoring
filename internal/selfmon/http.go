package selfmon

import (
	"net"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Authenticate(r *http.Request) (*auth.Principal, error)
}

// Handlers serves the self-observability endpoints.
type Handlers struct {
	Service *Service
	// Auth is nil in a process without the api role: /metrics is then served to
	// loopback callers only.
	Auth Guard
}

// Register mounts the endpoints.
//
//	GET /api/v1/admin/system    engineer  the full Report
//	GET /api/v1/system/health   engineer  alias of the above (docs/API_SPEC.md §3.12)
//	GET /api/v1/health-summary  viewer    status and issues, for the banner
//	GET /metrics                see metricsAllowed
func (h *Handlers) Register(mux *http.ServeMux) {
	if h.Auth != nil {
		mux.Handle("GET /api/v1/admin/system", h.Auth.Require(auth.RoleEngineer, h.system))
		mux.Handle("GET /api/v1/system/health", h.Auth.Require(auth.RoleEngineer, h.system))
		mux.Handle("GET /api/v1/health-summary", h.Auth.Require(auth.RoleViewer, h.summary))
	}
	mux.HandleFunc("GET /metrics", h.metrics)
}

func (h *Handlers) system(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, h.Service.Report(r.Context()))
}

func (h *Handlers) summary(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, h.Service.Summary(r.Context()))
}

// isLoopback reports whether the peer address of the request is a loopback address.
func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// metricsAllowed decides who may read /metrics: a caller on the loopback
// interface (a local Prometheus agent or curl on the host), or an engineer or
// administrator with a session or an API token. Forwarding headers are not
// trusted (auth.ClientIP): behind a reverse proxy on the same host every
// request looks local, so a proxy must not forward /metrics.
func (h *Handlers) metricsAllowed(r *http.Request) bool {
	if isLoopback(r) && r.Header.Get("X-Forwarded-For") == "" {
		return true
	}
	if h.Auth == nil {
		return false
	}
	p, err := h.Auth.Authenticate(r)
	return err == nil && p.Role.AtLeast(auth.RoleEngineer)
}

func (h *Handlers) metrics(w http.ResponseWriter, r *http.Request) {
	if !h.metricsAllowed(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="vdcm-monitor"`)
		httpx.WriteProblem(w, r, http.StatusForbidden, "metrics are available to loopback callers and to engineers and administrators")
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(h.Service.Prometheus(r.Context())))
}
