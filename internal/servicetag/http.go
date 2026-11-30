// Package servicetag writes and lists the tags an operator puts on a service (service.tags): PATCH /services/{id}
// and GET /service-tags (docs/API_SPEC.md §3.5b). A tag on a merged service is written on every live member service,
// so the notification rules (match.serviceTags), maintenance windows and reports, which read the rows, see it on each.
// The tags are normalised like device tags (internal/devicetag) and survive the correlation engine and the Syncer
// (internal/service/tags.go).
package servicetag

import (
	"context"
	"errors"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
)

// Store is what the handlers use; PGStore is the implementation.
type Store interface {
	Set(ctx context.Context, id string, tags []string) (*Change, error)
	List(ctx context.Context) ([]Count, error)
}

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves the routes.
type Handlers struct {
	Store Store
	Auth  Authorizer
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("PATCH /api/v1/services/{id}", h.Auth.Require(auth.RoleEngineer, h.update))
	mux.Handle("GET /api/v1/service-tags", h.Auth.Require(auth.RoleViewer, h.list))
}

type updateReq struct {
	// Tags replaces the whole list; nil (absent or null) is refused for now, there is nothing else to change.
	Tags *[]string `json:"tags"`
}

func (h *Handlers) update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.Tags == nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "tags is required",
			httpx.FieldError{Field: "tags", Code: "required", Message: "send the whole list of tags ([] clears it)"})
		return
	}
	tags, err := devicetag.Normalize(*req.Tags)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, err.Error(), httpx.FieldError{Field: "tags", Code: "invalid", Message: err.Error()})
		return
	}
	ctx := r.Context()
	ch, err := h.Store.Set(ctx, id, tags)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not update the service")
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "service.update", ch.ID,
		map[string]any{"serviceId": ch.ID, "serviceIds": ch.ServiceIDs, "tags": ch.Before},
		map[string]any{"serviceId": ch.ID, "serviceIds": ch.ServiceIDs, "tags": ch.After})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": ch.ID, "tags": ch.After})
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	tags, err := h.Store.List(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list the service tags")
		return
	}
	if tags == nil {
		tags = []Count{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
}
