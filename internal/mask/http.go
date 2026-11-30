package mask

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves /api/v1/alarm-masks (docs/API_SPEC.md "Alarm masks").
// Every route needs the engineer role.
type Handlers struct {
	Service *Service
	Auth    Authorizer
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/alarm-masks", h.Auth.Require(auth.RoleEngineer, h.list))
	mux.Handle("POST /api/v1/alarm-masks", h.Auth.Require(auth.RoleEngineer, h.create))
	mux.Handle("POST /api/v1/alarm-masks/dry-run", h.Auth.Require(auth.RoleEngineer, h.dryRun))
	mux.Handle("PATCH /api/v1/alarm-masks/{id}", h.Auth.Require(auth.RoleEngineer, h.patch))
	mux.Handle("DELETE /api/v1/alarm-masks/{id}", h.Auth.Require(auth.RoleEngineer, h.remove))
}

// Body is the JSON form of a rule in a response.
type Body struct {
	Rule
	Status string    `json:"status"`
	Refs   ScopeRefs `json:"scopeRefs"`
}

func (h *Handlers) bodies(ctx context.Context, rules []Rule) ([]Body, error) {
	refs, err := h.Service.store().Refs(ctx, rules)
	if err != nil {
		return nil, err
	}
	now := h.Service.now()
	out := make([]Body, len(rules))
	for i, r := range rules {
		out[i] = Body{Rule: r, Status: r.Status(now), Refs: refs[r.ID]}
	}
	return out, nil
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

// problem maps a service error to a response; false means it was not a known error.
func problem(w http.ResponseWriter, r *http.Request, err error) bool {
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		fes := make([]httpx.FieldError, len(ve.Fields))
		for i, f := range ve.Fields {
			fes[i] = httpx.FieldError{Field: f.Field, Code: f.Code, Message: f.Message}
		}
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid alarm mask", fes...)
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such alarm mask")
	case errors.Is(err, ErrBadReference):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the scope refers to a device, entity or service that does not exist",
			httpx.FieldError{Field: "scope", Code: "unknown", Message: "no such device, entity or service"})
	default:
		return false
	}
	return true
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	rules, err := h.Service.store().List(r.Context())
	if err != nil {
		h.fail(w, r, "list the alarm masks")
		return
	}
	items, err := h.bodies(r.Context(), rules)
	if err != nil {
		h.fail(w, r, "list the alarm masks")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// auditView is what the audit log keeps of a rule: everything the rule says, nothing else.
func auditView(r Rule) map[string]any {
	return map[string]any{"selector": r.Selector, "scope": r.Scope, "reason": r.Reason, "enabled": r.Enabled, "expiresAt": r.ExpiresAt}
}

func (h *Handlers) create(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Decode(w, r, &in) {
		return
	}
	res, err := h.Service.Create(r.Context(), in, actor(r))
	if err != nil {
		if !problem(w, r, err) {
			h.fail(w, r, "create the alarm mask")
		}
		return
	}
	after := auditView(res.Rule)
	after["closedAlarms"] = res.Closed
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "alarm_mask.create", res.Rule.ID, nil, after)
	bs, err := h.bodies(r.Context(), []Rule{res.Rule})
	if err != nil {
		h.fail(w, r, "read the alarm mask")
		return
	}
	w.Header().Set("Location", "/api/v1/alarm-masks/"+res.Rule.ID)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"mask": bs[0], "closedAlarms": res.Closed})
}

func (h *Handlers) dryRun(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !httpx.Decode(w, r, &in) {
		return
	}
	res, err := h.Service.DryRun(r.Context(), in)
	if err != nil {
		if !problem(w, r, err) {
			h.fail(w, r, "preview the alarm mask")
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// patchReq lists the fields that can change. expiresAt: a time sets it, null
// removes it; absent leaves it.
type patchReq struct {
	Selector  *Selector                 `json:"selector"`
	Scope     *Target                   `json:"scope"`
	Reason    *string                   `json:"reason"`
	Enabled   *bool                     `json:"enabled"`
	ExpiresAt optional[json.RawMessage] `json:"expiresAt"`
}

// optional records whether a JSON field was present, to tell null from absent.
type optional[T any] struct {
	Set   bool
	Value T
}

func (o *optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	return json.Unmarshal(b, &o.Value)
}

func (h *Handlers) patch(w http.ResponseWriter, r *http.Request) {
	var req patchReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	p := Patch{Selector: req.Selector, Scope: req.Scope, Reason: req.Reason, Enabled: req.Enabled}
	if req.ExpiresAt.Set {
		if string(req.ExpiresAt.Value) == "null" {
			p.ExpiresAt = &time.Time{}
		} else {
			var t time.Time
			if err := json.Unmarshal(req.ExpiresAt.Value, &t); err != nil {
				httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid alarm mask",
					httpx.FieldError{Field: "expiresAt", Code: "invalid", Message: "must be an RFC 3339 time or null"})
				return
			}
			p.ExpiresAt = &t
		}
	}
	if p.Selector == nil && p.Scope == nil && p.Reason == nil && p.Enabled == nil && p.ExpiresAt == nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "nothing to change: send selector, scope, reason, enabled or expiresAt")
		return
	}
	before, after, closed, err := h.Service.Update(r.Context(), r.PathValue("id"), p)
	if err != nil {
		if !problem(w, r, err) {
			h.fail(w, r, "update the alarm mask")
		}
		return
	}
	a := auditView(after)
	a["closedAlarms"] = closed
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "alarm_mask.update", after.ID, auditView(before), a)
	bs, err := h.bodies(r.Context(), []Rule{after})
	if err != nil {
		h.fail(w, r, "read the alarm mask")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"mask": bs[0], "closedAlarms": closed})
}

func (h *Handlers) remove(w http.ResponseWriter, r *http.Request) {
	old, err := h.Service.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		if !problem(w, r, err) {
			h.fail(w, r, "delete the alarm mask")
		}
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "alarm_mask.delete", old.ID, auditView(old), nil)
	w.WriteHeader(http.StatusNoContent)
}

func actor(r *http.Request) string {
	if p := auth.PrincipalFrom(r.Context()); p != nil {
		return p.Username
	}
	return "system"
}
