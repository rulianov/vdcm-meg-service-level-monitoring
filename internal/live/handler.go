package live

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/coder/websocket"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authenticator identifies the caller of a request; *auth.Service is one.
type Authenticator interface {
	Authenticate(r *http.Request) (*auth.Principal, error)
}

// Handler serves GET /api/v1/ws.
type Handler struct {
	Hub  *Hub
	Auth Authenticator
	Log  *slog.Logger
	// Ctx ends every open connection when the process shuts down (hijacked
	// connections are not closed by http.Server.Shutdown). Nil means never.
	Ctx context.Context
}

// Register mounts the route.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ws", h.serve)
}

// originAllowed is the cross-site WebSocket hijacking check: a browser always
// sends Origin on the handshake, and the page that opened the socket must come
// from the host that serves it (or one the operator listed). Cookies are sent
// on cross-site handshakes, so without this any web page could ride on a
// signed-in user's session. A request without Origin is not from a browser
// page; it still has to authenticate (cookie or bearer token).
func originAllowed(r *http.Request, extra []string) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, p := range extra {
		if ok, _ := path.Match(strings.ToLower(p), strings.ToLower(u.Host)); ok {
			return true
		}
	}
	return false
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	if !originAllowed(r, h.Hub.cfg.OriginPatterns) {
		httpx.WriteProblem(w, r, http.StatusForbidden, "origin not allowed")
		return
	}
	p, err := h.Auth.Authenticate(r)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthenticated) {
			httpx.WriteProblem(w, r, http.StatusUnauthorized, "authentication required")
			return
		}
		if h.Log != nil {
			h.Log.Error("authenticating websocket", "error", err.Error())
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "authentication is unavailable")
		return
	}
	if !p.Role.AtLeast(auth.RoleViewer) {
		httpx.WriteProblem(w, r, http.StatusForbidden, "your role does not allow this action")
		return
	}
	// A check before the upgrade so the refusal is a normal HTTP answer.
	if st := h.Hub.Stats(); st.Clients >= h.Hub.cfg.MaxConns {
		w.Header().Set("Retry-After", "30")
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "too many live connections")
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  h.Hub.cfg.OriginPatterns,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept has answered
	}
	user := p.UserID
	if user == "" {
		user = p.Username
	}
	c := newConn(h.Hub, ws, user, p.Role)
	if err := h.Hub.register(c); err != nil {
		_ = ws.Close(websocket.StatusTryAgainLater, err.Error())
		return
	}
	revalidate := func(ctx context.Context) (auth.Role, error) {
		np, err := h.Auth.Authenticate(r.Clone(ctx))
		if err != nil {
			return "", err
		}
		return np.Role, nil
	}
	base := h.Ctx
	if base == nil {
		base = context.Background()
	}
	c.run(base, revalidate)
}
