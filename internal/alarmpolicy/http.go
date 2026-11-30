package alarmpolicy

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves /api/v1/alarm-policy/alarms (docs/API_SPEC.md §3.12, "Alarm policy overrides").
// Engineers and administrators read and change overrides.
type Handlers struct {
	Service *Service
	Auth    Authorizer
	Log     *slog.Logger
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/alarm-policy/alarms", h.Auth.Require(auth.RoleEngineer, h.list))
	mux.Handle("GET /api/v1/alarm-policy/alarms/{key}", h.Auth.Require(auth.RoleEngineer, h.get))
	mux.Handle("PUT /api/v1/alarm-policy/alarms/{key}", h.Auth.Require(auth.RoleEngineer, h.put))
	mux.Handle("DELETE /api/v1/alarm-policy/alarms/{key}", h.Auth.Require(auth.RoleEngineer, h.reset))
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	if h.Log != nil {
		h.Log.Error("alarm policy: "+what, "error", err.Error(), "path", r.URL.Path)
	}
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

func bounds() map[string]any {
	b := alarm.OverrideBounds
	return map[string]any{
		"raiseSoakS":  map[string]int{"min": 0, "max": b.MaxRaiseSoakS},
		"clearSoakS":  map[string]int{"min": 0, "max": b.MaxClearSoakS},
		"flapCount":   map[string]int{"min": b.MinFlapCount, "max": b.MaxFlapCount},
		"flapWindowS": map[string]int{"min": b.MinFlapWindowS, "max": b.MaxFlapWindowS},
		"flapHoldS":   map[string]int{"min": b.MinFlapHoldS, "max": b.MaxFlapHoldS},
		"noteLength":  b.MaxNoteLen,
	}
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := Filter{Q: q.Get("q"), Source: q.Get("source"), Mapped: q.Get("mapped"), Category: q.Get("category")}
	if (f.Source != "" && f.Source != "override" && f.Source != "default") || (f.Mapped != "" && f.Mapped != "true" && f.Mapped != "false") ||
		(f.Category != "" && !alarm.ValidCategory(f.Category)) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "source must be override or default, mapped true or false, category a known category")
		return
	}
	items, total, truncated, err := h.Service.Catalogue(r.Context(), f)
	if err != nil {
		h.fail(w, r, "read the alarm policy", err)
		return
	}
	cats, sevs := make([]string, len(alarm.Categories)), make([]string, len(alarm.Severities))
	for i, c := range alarm.Categories {
		cats[i] = string(c)
	}
	for i, s := range alarm.Severities {
		sevs[i] = string(s)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "truncated": truncated,
		"bounds": bounds(), "categories": cats, "severities": sevs})
}

func (h *Handlers) key(w http.ResponseWriter, r *http.Request) (Key, bool) {
	k, err := ParseKey(r.PathValue("key"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, err.Error())
		return Key{}, false
	}
	return k, true
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	k, ok := h.key(w, r)
	if !ok {
		return
	}
	e, err := h.Service.Get(r.Context(), k)
	if err != nil {
		h.fail(w, r, "read the alarm policy", err)
		return
	}
	w.Header().Set("ETag", e.ETag)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entry": e, "bounds": bounds()})
}

func validation(w http.ResponseWriter, r *http.Request, ve *ValidationError) {
	fes := make([]httpx.FieldError, len(ve.Fields))
	for i, f := range ve.Fields {
		fes[i] = httpx.FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
	}
	httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, ve.Error(), fes...)
}

func actor(r *http.Request) (*auth.Principal, string) {
	p := auth.PrincipalFrom(r.Context())
	if p == nil {
		return nil, "system"
	}
	return p, p.Username
}

// target is what the audit log names: the alarm kind, not the override row (which may not exist any more).
func target(k Key, name string) string {
	if k.TypeID != nil {
		return "alarm_override/" + k.String()
	}
	return "alarm_override/name:" + name
}

func (h *Handlers) put(w http.ResponseWriter, r *http.Request) {
	k, ok := h.key(w, r)
	if !ok {
		return
	}
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the entry you edited")
		return
	}
	var req Request
	if !httpx.Decode(w, r, &req) {
		return
	}
	p, by := actor(r)
	res, err := h.Service.Put(r.Context(), k, req, match, by)
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		validation(w, r, ve)
		return
	case errors.Is(err, ErrPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		h.fail(w, r, "store the override", err)
		return
	}
	if res.Changed {
		h.Auth.Audit(r.Context(), p, "alarm_policy.override.set", target(k, res.Entry.Name), viewAny(res.Before),
			map[string]any{"alarm": res.Entry.Name, "override": res.After, "effective": res.Entry.Effective, "default": res.Entry.Default, "reclassifiedAlarms": res.Reclassified})
	}
	w.Header().Set("ETag", res.Entry.ETag)
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handlers) reset(w http.ResponseWriter, r *http.Request) {
	k, ok := h.key(w, r)
	if !ok {
		return
	}
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the entry you reset")
		return
	}
	p, _ := actor(r)
	res, err := h.Service.Reset(r.Context(), k, match)
	switch {
	case errors.Is(err, ErrPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		h.fail(w, r, "reset the override", err)
		return
	}
	if res.Changed {
		h.Auth.Audit(r.Context(), p, "alarm_policy.override.reset", target(k, res.Entry.Name), viewAny(res.Before),
			map[string]any{"alarm": res.Entry.Name, "override": nil, "effective": res.Entry.Effective, "reclassifiedAlarms": res.Reclassified})
	}
	w.Header().Set("ETag", res.Entry.ETag)
	httpx.WriteJSON(w, http.StatusOK, res)
}

// viewAny keeps a missing override a real nil in the audit record, not a typed nil pointer.
func viewAny(v *OverrideView) any {
	if v == nil {
		return nil
	}
	return v
}
