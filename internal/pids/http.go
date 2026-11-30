package pids

import (
	"context"
	"errors"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Source is the service the handlers call (*Service).
type Source interface {
	Structure(ctx context.Context, entityID, serviceID string, fresh bool) (Structure, error)
	Bitrates(ctx context.Context, entityID string, fresh bool) (Bitrates, error)
}

// Handlers serves GET /api/v1/entities/{id}/pids and GET /api/v1/entities/{id}/pids/bitrates
// (docs/API_SPEC.md §3.8). Both are for viewers: the list is what the device reports about a stream the viewer can
// already see on the path, and the load it puts on a device is bounded by the service, not by the caller's role.
type Handlers struct {
	Service Source
	Auth    Guard
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/entities/{id}/pids", h.Auth.Require(auth.RoleViewer, h.structure))
	mux.Handle("GET /api/v1/entities/{id}/pids/bitrates", h.Auth.Require(auth.RoleViewer, h.bitrates))
}

// fresh reads ?fresh=1|0 (also true|false); anything else is a 400, answered here.
func fresh(w http.ResponseWriter, r *http.Request) (bool, bool) {
	switch r.URL.Query().Get("fresh") {
	case "", "0", "false":
		return false, true
	case "1", "true":
		return true, true
	}
	httpx.WriteProblem(w, r, http.StatusBadRequest, "fresh must be 1 or 0",
		httpx.FieldError{Field: "fresh", Code: "invalid", Message: "1 or 0"})
	return false, false
}

func (h *Handlers) structure(w http.ResponseWriter, r *http.Request) {
	f, ok := fresh(w, r)
	if !ok {
		return
	}
	serviceID := r.URL.Query().Get("serviceId")
	if serviceID != "" && !httpx.IsUUID(serviceID) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "serviceId must be a service id",
			httpx.FieldError{Field: "serviceId", Code: "invalid", Message: "a service id"})
		return
	}
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		h.problem(w, r, &Error{Code: ReasonNoEntity})
		return
	}
	s, err := h.Service.Structure(r.Context(), id, serviceID, f)
	if err != nil {
		h.problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

func (h *Handlers) bitrates(w http.ResponseWriter, r *http.Request) {
	f, ok := fresh(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		h.problem(w, r, &Error{Code: ReasonNoEntity})
		return
	}
	b, err := h.Service.Bitrates(r.Context(), id, f)
	if err != nil {
		h.problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

// problem maps an error to a status and a problem document. The document carries the reason code in errors[0].code,
// which the page turns into its message.
func (h *Handlers) problem(w http.ResponseWriter, r *http.Request, err error) {
	var pe *Error
	switch {
	case r.Context().Err() != nil:
		// The viewer left; nobody reads an answer.
	case errors.Is(err, ErrNoEntity):
		httpx.WriteProblem(w, r, http.StatusNotFound, ReasonText(ReasonNoEntity),
			httpx.FieldError{Field: "entityId", Code: ReasonNoEntity, Message: ReasonText(ReasonNoEntity)})
	case errors.As(err, &pe):
		status := StatusOf(pe.Code)
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "2")
		}
		httpx.WriteProblem(w, r, status, ReasonText(pe.Code),
			httpx.FieldError{Field: "entityId", Code: pe.Code, Message: ReasonText(pe.Code)})
	default:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the PID list")
	}
}

// StatusOf is the HTTP status of a reason code. An entity that cannot have a list (switched off, unknown, not
// supported) is 404; a busy device is 429; a device that does not answer in time is 504; every other failure of the
// device is a gateway problem.
func StatusOf(code string) int {
	switch code {
	case ReasonDisabled, ReasonNoEntity, ReasonNotSupported:
		return http.StatusNotFound
	case ReasonBusy:
		return http.StatusTooManyRequests
	case ReasonTimeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}
