package path

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves GET /api/v1/services/{id}/path (docs/API_SPEC.md §3.3).
type Handlers struct {
	Store *Store
	Auth  Guard
}

// Register mounts the route.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/services/{id}/path", h.Auth.Require(auth.RoleViewer, h.get))
	mux.Handle("GET /api/v1/services/{id}/shared-path", h.Auth.Require(auth.RoleViewer, h.shared))
}

// get answers with the current path, or with a historical one: ?version=N
// the exact version, ?at=<RFC 3339 time> the version that was valid then (the
// newest one computed at or before that time).
//
// In model groups (docs/REDUNDANCY_REBUILD.md A.8) the current path carries fresh state (liveAt), a historic one says
// stateFrozen (its health is as of the write), and ?incident=<id> (with ?kind=open|resolved, default open) lays the
// state snapshot the incident engine took (table incident_path_state) over the historic version: without ?version the
// version the snapshot was taken on. An incident that has no snapshot for the service gets the plain frozen version.
// In the other models all three are ignored.
func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) { // the store compares the uuid column itself; anything else names no service
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	q := r.URL.Query()
	var sel Selector
	if v := q.Get("version"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "version must be a positive integer",
				httpx.FieldError{Field: "version", Code: "invalid", Message: "a positive integer"})
			return
		}
		sel.Version = n
	}
	if v := q.Get("at"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "at must be an RFC 3339 time",
				httpx.FieldError{Field: "at", Code: "invalid", Message: "an RFC 3339 time such as 2026-11-05T21:04:12Z"})
			return
		}
		sel.At = t.UTC()
	}
	if sel.Version > 0 && !sel.At.IsZero() {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "use either version or at, not both")
		return
	}

	groups := h.Store.GroupsModel(r.Context())
	incident, kind := "", ""
	if groups {
		if incident = q.Get("incident"); incident != "" {
			if !httpx.IsUUID(incident) {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "incident must be an incident id",
					httpx.FieldError{Field: "incident", Code: "invalid", Message: "a uuid"})
				return
			}
			if kind = q.Get("kind"); kind == "" {
				kind = "open"
			}
			if kind != "open" && kind != "resolved" {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "kind must be open or resolved",
					httpx.FieldError{Field: "kind", Code: "invalid", Message: "open or resolved"})
				return
			}
		}
	}

	var st Stored
	var err error
	var snap StateSnapshot
	overlay := false
	if incident != "" {
		var version int
		snap, version, overlay, err = h.Store.IncidentState(r.Context(), incident, id, kind)
		if err == nil && overlay && sel == (Selector{}) {
			sel.Version = version
		}
		if err == nil && sel == (Selector{}) {
			// No snapshot and no version: the incident's view is still a historic one, the latest stored version.
			sel.At = h.Store.Clock.Now().UTC()
		}
	}
	switch {
	case err != nil:
	case sel == (Selector{}):
		st, err = h.Store.Current(r.Context(), id)
	default:
		if err = h.Store.exists(r.Context(), id); err == nil {
			st, err = h.Store.Get(r.Context(), id, sel)
		}
		if err == nil && groups {
			st.StateFrozen = true
			if overlay {
				st.Graph = OverlayState(st.Graph, snap)
			}
		}
	}
	switch {
	case errors.Is(err, ErrNoService):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
	case errors.Is(err, ErrNoVersion):
		httpx.WriteProblem(w, r, http.StatusNotFound, "the service has no path version that matches")
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the service path")
	default:
		httpx.WriteJSON(w, http.StatusOK, st)
	}
}

// shared answers with the path of the merged service the id belongs to: the union of the paths of every service that
// reads the same input service (shared.go), whichever member id is asked for, with the chain of each backup service of
// those services drawn into it (backup_chain.go). A service that stands alone and has no backup service gets its own
// path. It is always the current state.
func (h *Handlers) shared(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	sh, err := h.Store.Shared(r.Context(), id)
	switch {
	case errors.Is(err, ErrNoService):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not build the service path")
	default:
		httpx.WriteJSON(w, http.StatusOK, sh)
	}
}
