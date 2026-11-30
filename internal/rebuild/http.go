package rebuild

import (
	"context"
	"errors"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves /api/v1/admin/rebuild (docs/API_SPEC.md §3.12.9). Every route needs the admin role, the dry run included: it holds the
// lock of the service writers for a few seconds.
type Handlers struct {
	Service *Service
	Auth    Authorizer
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/admin/rebuild/plan", h.Auth.Require(auth.RoleAdmin, h.plan))
	mux.Handle("POST /api/v1/admin/rebuild", h.Auth.Require(auth.RoleAdmin, h.start))
	mux.Handle("GET /api/v1/admin/rebuild/jobs", h.Auth.Require(auth.RoleAdmin, h.list))
	mux.Handle("GET /api/v1/admin/rebuild/jobs/{id}", h.Auth.Require(auth.RoleAdmin, h.get))
	mux.Handle("GET /api/v1/admin/rebuild/jobs/{id}/snapshot", h.Auth.Require(auth.RoleAdmin, h.snapshot))
}

func (h *Handlers) plan(w http.ResponseWriter, r *http.Request) {
	var o Options
	if !httpx.Decode(w, r, &o) {
		return
	}
	p, err := h.Service.Plan(r.Context(), o)
	if err != nil {
		h.fail(w, r, "compute the plan", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (h *Handlers) start(w http.ResponseWriter, r *http.Request) {
	var req StartRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	job, err := h.Service.Start(r.Context(), auth.PrincipalFrom(r.Context()), req)
	var changed *PlanChangedError
	var confirm *ConfirmError
	switch {
	case errors.Is(err, ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error(), httpx.FieldError{Field: "job", Code: "busy", Message: err.Error()})
	case errors.As(err, &changed):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error(), httpx.FieldError{Field: "digest", Code: "plan_changed", Message: err.Error()})
	case errors.As(err, &confirm):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request", httpx.FieldError{Field: "confirm", Code: "mismatch", Message: err.Error()})
	case err != nil:
		h.fail(w, r, "start the rebuild", err)
	default:
		httpx.WriteJSON(w, http.StatusAccepted, job)
	}
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	items, err := h.Service.List(r.Context(), 20)
	if err != nil {
		h.fail(w, r, "list the rebuilds", err)
		return
	}
	if items == nil {
		items = []JobSummary{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such rebuild")
		return
	}
	j, err := h.Service.Get(r.Context(), id)
	if errors.Is(err, ErrNoJob) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such rebuild")
		return
	}
	if err != nil {
		h.fail(w, r, "read the rebuild", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, j)
}

func (h *Handlers) snapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such snapshot")
		return
	}
	b, err := h.Service.SnapshotOf(r.Context(), id)
	if errors.Is(err, ErrNoJob) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such snapshot")
		return
	}
	if err != nil {
		h.fail(w, r, "read the snapshot", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="rebuild-snapshot-`+id+`.json"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	if errors.Is(r.Context().Err(), context.Canceled) {
		return // the client went away
	}
	h.Service.log().Warn("rebuild: could not "+what, "error", err.Error())
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what+": "+shortErr(err))
}
