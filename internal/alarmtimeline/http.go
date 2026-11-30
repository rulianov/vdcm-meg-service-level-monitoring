package alarmtimeline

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

// Handlers serves the alarm timeline (docs/API_SPEC.md §3.4). Both routes need the viewer role.
type Handlers struct {
	Service *Service
	Auth    Guard
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/services/{id}/alarm-timeline", h.Auth.Require(auth.RoleViewer, h.get(ScopeService)))
	mux.Handle("GET /api/v1/vdcms/{id}/alarm-timeline", h.Auth.Require(auth.RoleViewer, h.get(ScopeVDCM)))
}

func parseTime(v string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		return time.Unix(n, 0).UTC(), true
	}
	return time.Time{}, false
}

func (h *Handlers) get(kind ScopeKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var errs []httpx.FieldError
		var from, to *time.Time
		for _, p := range []struct {
			name string
			dst  **time.Time
		}{{"from", &from}, {"to", &to}} {
			if v := q.Get(p.name); v != "" {
				t, ok := parseTime(v)
				if !ok {
					errs = append(errs, httpx.FieldError{Field: p.name, Code: "invalid", Message: "want RFC 3339 or unix seconds"})
					continue
				}
				*p.dst = &t
			}
		}
		limit := 0
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				errs = append(errs, httpx.FieldError{Field: "limit", Code: "invalid", Message: "want a positive integer"})
			} else {
				limit = n
			}
		}
		if len(errs) > 0 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid parameters", errs...)
			return
		}
		f, t, err := h.Service.Window(from, to)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		resp, err := h.Service.Timeline(r.Context(), Request{Kind: kind, ID: r.PathValue("id"), From: f, To: t, Limit: limit})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
	}
}

// fail maps a service error to a problem response. Database errors are not
// sent: they may contain addresses.
func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var re *RequestError
	switch {
	case errors.As(err, &re):
		httpx.WriteProblem(w, r, http.StatusBadRequest, re.Detail, httpx.FieldError{Field: re.Field, Code: "range", Message: re.Detail})
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service or device")
	default:
		if r.Context().Err() == nil {
			h.Service.log().Warn("alarm timeline failed", "path", r.URL.Path, "error", err.Error())
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the alarm timeline")
	}
}
