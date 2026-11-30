package metrics

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the metrics API (docs/API_SPEC.md §3.8 and the metric
// catalogues of §3.3 and §3.5). All routes need the viewer role.
type Handlers struct {
	Service *Service
	Auth    Guard
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/metrics/catalogue", h.Auth.Require(auth.RoleViewer, h.catalogue))
	mux.Handle("POST /api/v1/metrics/query", h.Auth.Require(auth.RoleViewer, h.queryPost))
	mux.Handle("GET /api/v1/metrics/query", h.Auth.Require(auth.RoleViewer, h.queryGet))
	mux.Handle("GET /api/v1/services/{id}/metrics", h.Auth.Require(auth.RoleViewer, h.serviceCatalogue))
	mux.Handle("GET /api/v1/vdcms/{id}/metrics", h.Auth.Require(auth.RoleViewer, h.vdcmCatalogue))
}

func (h *Handlers) catalogue(w http.ResponseWriter, _ *http.Request) {
	secs, panels := h.Service.PanelCatalogue()
	// defaultHidden: the chart ids an administrator hides for everyone who has not chosen for himself (custom.go).
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"groups": h.Service.Catalogue(), "sections": secs, "panels": panels, "defaultHidden": h.Service.Custom.DefaultHidden()})
}

func (h *Handlers) queryPost(w http.ResponseWriter, r *http.Request) {
	var req Request
	if !httpx.Decode(w, r, &req) {
		return
	}
	h.answer(w, r, req)
}

// queryGet is the same query for a single subject with the parameters in the
// URL: serviceId, entityId, vdcmId; metric (repeated or comma-separated);
// from, to (RFC 3339 or unix seconds); step (seconds); maxPoints; raw.
func (h *Handlers) queryGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := Request{Subject: Subject{ServiceID: q.Get("serviceId"), EntityID: q.Get("entityId"), VDCMID: q.Get("vdcmId")}}
	for _, v := range q["metric"] {
		for _, k := range strings.Split(v, ",") {
			if k = strings.TrimSpace(k); k != "" {
				req.Metrics = append(req.Metrics, k)
			}
		}
	}
	var errs []httpx.FieldError
	for _, p := range []struct {
		name string
		dst  **time.Time
	}{{"from", &req.From}, {"to", &req.To}} {
		if v := q.Get(p.name); v != "" {
			t, ok := parseTime(v)
			if !ok {
				errs = append(errs, httpx.FieldError{Field: p.name, Code: "invalid", Message: "want RFC 3339 or unix seconds"})
				continue
			}
			*p.dst = &t
		}
	}
	for _, p := range []struct {
		name string
		dst  *int
	}{{"step", &req.StepSeconds}, {"maxPoints", &req.MaxPoints}} {
		if v := q.Get(p.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				errs = append(errs, httpx.FieldError{Field: p.name, Code: "invalid", Message: "want a non-negative integer"})
				continue
			}
			*p.dst = n
		}
	}
	if v := q.Get("raw"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, httpx.FieldError{Field: "raw", Code: "invalid", Message: "want true or false"})
		}
		req.Raw = b
	}
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid parameters", errs...)
		return
	}
	h.answer(w, r, req)
}

func parseTime(v string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, true
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
		return time.Unix(n, 0), true
	}
	return time.Time{}, false
}

func (h *Handlers) answer(w http.ResponseWriter, r *http.Request, req Request) {
	resp, err := h.Service.Query(r.Context(), req)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handlers) serviceCatalogue(w http.ResponseWriter, r *http.Request) {
	c, err := h.Service.ServiceCatalogue(r.Context(), r.PathValue("id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
}

func (h *Handlers) vdcmCatalogue(w http.ResponseWriter, r *http.Request) {
	c, err := h.Service.VDCMCatalogue(r.Context(), r.PathValue("id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
}

// fail maps a service error to a problem response. Database and store errors
// are not sent: they may contain addresses.
func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var re *RequestError
	switch {
	case errors.As(err, &re):
		httpx.WriteProblem(w, r, http.StatusBadRequest, re.Detail, re.Fields...)
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service, entity or device")
	default:
		if r.Context().Err() == nil {
			h.Service.log().Warn("metrics request failed", "path", r.URL.Path, "error", err.Error())
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read metrics")
	}
}

// New builds the query service on the inventory in the database and the store
// at storeURL (empty: queries answer partial). Limits take their defaults.
func New(inv Inventory, store Store) *Service {
	s := &Service{Inv: inv, Cat: Default()}
	if store != nil {
		s.Store = store
	}
	return s
}
