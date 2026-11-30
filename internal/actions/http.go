package actions

import (
	"context"
	"errors"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/servicegroup"
)

// Roles. Listing is for operators, who see what exists; executing is for
// engineers. A switch changes what is on air and raises alarms of its own, so
// it is stricter than the operator's silences and maintenance windows, and
// looser than the admin-only remediation of alarm settings, which rewrites
// device configuration (docs/API_SPEC.md §3.10).
const (
	MinRoleList    = auth.RoleOperator
	MinRoleExecute = auth.RoleEngineer
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the redundancy actions (docs/API_SPEC.md §3.3).
type Handlers struct {
	Service *Service
	Auth    Guard
	// Groups, if set, makes the list cover the whole merged service: the actions of every member service, each action
	// once (an input switch shared by two members is one action), each marked with the member that owns it.
	Groups servicegroup.Grouper
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/services/{id}/actions", h.Auth.Require(MinRoleList, h.list))
	mux.Handle("POST /api/v1/services/{id}/actions/{actionId}", h.Auth.Require(MinRoleExecute, h.execute))
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	resp, err := h.listMerged(r.Context(), r.PathValue("id"))
	if err != nil {
		h.problem(w, r, err)
		return
	}
	if p := auth.PrincipalFrom(r.Context()); p != nil {
		resp.CanExecute = p.Role.AtLeast(MinRoleExecute)
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handlers) execute(w http.ResponseWriter, r *http.Request) {
	var req ExecuteRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	owner, err := h.ownerOf(r.Context(), r.PathValue("id"), r.PathValue("actionId"))
	if err != nil {
		h.problem(w, r, err)
		return
	}
	out, err := h.Service.Execute(r.Context(), auth.PrincipalFrom(r.Context()), owner, r.PathValue("actionId"), req)
	if err != nil {
		h.problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *Handlers) problem(w http.ResponseWriter, r *http.Request, err error) {
	var inv *InvalidError
	var un *UnavailableError
	switch {
	case errors.As(err, &inv):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request",
			httpx.FieldError{Field: inv.Field, Code: "invalid", Message: inv.Message})
	case errors.As(err, &un):
		httpx.WriteProblem(w, r, http.StatusConflict, un.Reason, httpx.FieldError{Field: "action", Code: un.Code, Message: un.Reason})
	case errors.Is(err, ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNoAction):
		httpx.WriteProblem(w, r, http.StatusNotFound, err.Error())
	case errors.Is(err, path.ErrNoService):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
	default:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not compute the redundancy actions")
	}
}

// listMerged lists the actions of the merged service the id belongs to. Every member is planned from its own path; an
// action two members have (the same input switch) is listed once, under the member with the smallest id. A member
// that cannot be planned is left out unless none can.
func (h *Handlers) listMerged(ctx context.Context, id string) (ListResponse, error) {
	members := []string{id}
	if h.Groups != nil {
		members = h.Groups.Members(ctx, id)
	}
	if len(members) < 2 {
		resp, err := h.Service.List(ctx, id)
		if err == nil {
			for i := range resp.Items {
				resp.Items[i].ServiceID = id
			}
		}
		return resp, err
	}
	out := ListResponse{ServiceID: h.Groups.Canonical(ctx, id), Items: []Action{}}
	var firstErr error
	got := false
	seen := map[string]bool{}
	for _, m := range members {
		resp, err := h.Service.List(ctx, m)
		if err != nil {
			if firstErr == nil && !errors.Is(err, path.ErrNoService) {
				firstErr = err
			}
			continue
		}
		got = true
		if resp.PathVersion > out.PathVersion {
			out.PathVersion = resp.PathVersion
		}
		if resp.ComputedAt.After(out.ComputedAt) {
			out.ComputedAt = resp.ComputedAt
		}
		for _, a := range resp.Items {
			if seen[a.ID] {
				continue
			}
			seen[a.ID] = true
			a.ServiceID = m
			out.Items = append(out.Items, a)
		}
	}
	if !got {
		if firstErr != nil {
			return ListResponse{}, firstErr
		}
		return ListResponse{}, path.ErrNoService
	}
	out.Total = len(out.Items)
	return out, nil
}

// ownerOf returns the member service whose plan has the action: the service named in the URL when it has it (the
// list tells the page which member owns each action), else the first other member of the merged service that does.
// Without a merged service, or when no member has it, the id itself is returned and Execute answers as it always did.
func (h *Handlers) ownerOf(ctx context.Context, id, actionID string) (string, error) {
	if h.Groups == nil {
		return id, nil
	}
	members := h.Groups.Members(ctx, id)
	if len(members) < 2 {
		return id, nil
	}
	ordered := []string{id}
	for _, m := range members {
		if m != id {
			ordered = append(ordered, m)
		}
	}
	for _, m := range ordered {
		resp, err := h.Service.List(ctx, m)
		if err != nil {
			continue
		}
		for _, a := range resp.Items {
			if a.ID == actionID {
				return m, nil
			}
		}
	}
	return id, nil
}
