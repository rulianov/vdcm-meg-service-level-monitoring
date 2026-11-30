package devicetag

import (
	"context"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Lister is what the endpoint reads; PGStore is the implementation.
type Lister interface {
	List(ctx context.Context) (tags []Count, untagged int, err error)
}

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves GET /api/v1/device-tags. Everyone signed in reads it (the global tag filter needs it). There is
// nothing to create or delete: a tag exists while a device carries it.
type Handlers struct {
	Store Lister
	Auth  Authorizer
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/device-tags", h.Auth.Require(auth.RoleViewer, h.list))
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	tags, untagged, err := h.Store.List(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list the device tags")
		return
	}
	if tags == nil {
		tags = []Count{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags, "untagged": untagged})
}
