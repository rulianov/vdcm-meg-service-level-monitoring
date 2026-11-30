package timeline

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/sla"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves GET /api/v1/services/{id}/timeline.
type Handlers struct {
	Builder *Builder
	Auth    Guard
}

// Register mounts the route.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/services/{id}/timeline", h.Auth.Require(auth.RoleViewer, h.get))
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	now := h.Builder.now()
	span, msg := sla.ParseRange(r, now, 24*time.Hour)
	if msg != "" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, msg)
		return
	}
	q := Query{From: span.From, To: span.To, Kinds: sla.Multi(r, "kind"), Severities: sla.Multi(r, "severity"),
		EntityID: r.URL.Query().Get("entityId"), Text: r.URL.Query().Get("q"),
		Ascending: r.URL.Query().Get("order") == "asc", Limit: sla.IntParam(r, "limit", 200, 1000)}
	valid := map[string]bool{}
	for _, k := range AllKinds {
		valid[k] = true
	}
	for _, k := range q.Kinds {
		if !valid[k] {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "unknown kind "+k, httpx.FieldError{Field: "kind", Code: "invalid", Message: "one of " + joinKinds()})
			return
		}
	}
	if c, err := strconv.Atoi(r.URL.Query().Get("cursor")); err == nil && c > 0 {
		q.Offset = c
	}
	res, err := h.Builder.Build(r.Context(), r.PathValue("id"), q)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the timeline")
		}
		return
	}
	if res.Items == nil {
		res.Items = []Item{}
	}
	if res.Bands == nil {
		res.Bands = []Band{}
	}
	if res.Notes == nil {
		res.Notes = []string{}
	}
	body := map[string]any{"from": res.From, "to": res.To, "items": res.Items, "total": res.Total, "bands": res.Bands,
		"collectingSince": res.CollectingSince, "notes": res.Notes}
	if next := q.Offset + len(res.Items); next < res.Total {
		body["nextCursor"] = strconv.Itoa(next)
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

func joinKinds() string {
	s := ""
	for i, k := range AllKinds {
		if i > 0 {
			s += ", "
		}
		s += k
	}
	return s
}
