package readiness

import (
	"context"
	"errors"
	"net/http"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/registry"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the monitoring-readiness API (docs/API_SPEC.md §3.10a).
//
// Roles: a viewer sees the summary (state per item). An engineer sees the details, checks a device
// live (a read with the read credential, like an audit run) and switches thumbnails and metrics
// exposure on (like the redundancy actions, which also write to a device on an engineer's say).
// Switching alarms on is administrator-only because the remediation of alarm settings is
// (docs/ARCHITECTURE.md §5.12); a call that includes alarms therefore needs an administrator, except a
// dry run, which only reads.
type Handlers struct {
	Service *Service
	Auth    Authorizer
}

// MinRoleEnable is the lowest role that may call the enable routes; the alarms item needs admin.
const (
	MinRoleDetail = auth.RoleEngineer
	MinRoleEnable = auth.RoleEngineer
	MinRoleAlarms = auth.RoleAdmin
)

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/vdcms/{id}/readiness", h.Auth.Require(auth.RoleViewer, h.get))
	mux.Handle("POST /api/v1/vdcms/{id}/readiness/check", h.Auth.Require(MinRoleDetail, h.check))
	mux.Handle("POST /api/v1/vdcms/{id}/readiness/enable", h.Auth.Require(MinRoleEnable, h.enable))
	mux.Handle("POST /api/v1/vdcms/readiness/enable", h.Auth.Require(MinRoleEnable, h.enableMany))
}

func (h *Handlers) vdcm(w http.ResponseWriter, r *http.Request) (*registry.VDCM, bool) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return nil, false
	}
	v, err := h.Service.Registry.Get(r.Context(), id)
	if err != nil || v == nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return nil, false
	}
	return v, true
}

func mayDetail(r *http.Request) bool {
	p := auth.PrincipalFrom(r.Context())
	return p != nil && p.Role.AtLeast(MinRoleDetail)
}

// summary strips a Readiness to what a viewer may see: the state of each item.
func summary(rd Readiness) Readiness {
	out := Readiness{VDCM: rd.VDCM, Overall: rd.Overall, Checked: rd.Checked, Items: make([]ItemState, 0, len(rd.Items))}
	out.VDCM.HasPrivilegedCredential = nil
	for _, it := range rd.Items {
		out.Items = append(out.Items, ItemState{Item: it.Item, Label: it.Label, State: it.State, Source: it.Source, CheckedAt: it.CheckedAt})
	}
	return out
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	rd, err := h.Service.Status(r.Context(), v)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the readiness of the device")
		return
	}
	if !mayDetail(r) {
		rd = summary(rd)
	}
	httpx.WriteJSON(w, http.StatusOK, rd)
}

func (h *Handlers) check(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.Service.timeout())
	defer cancel()
	rd, err := h.Service.Check(ctx, v)
	var rf *RefusedError
	switch {
	case errors.As(err, &rf):
		refusedProblem(w, r, rf.Refusal)
		return
	case err != nil:
		checkProblem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rd)
}

// checkProblem maps a failed live read to a response.
func checkProblem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auditcfg.ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error(), httpx.FieldError{Field: "vdcm", Code: ReasonBusy, Message: err.Error()})
	case errors.Is(err, vdcm.ErrAuth):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the device rejected the read account (or none is stored)")
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the device cannot be reached")
	case errors.Is(err, context.DeadlineExceeded):
		httpx.WriteProblem(w, r, http.StatusGatewayTimeout, "the device did not answer in time")
	case errors.Is(err, vdcm.ErrForbidden):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the read account is not allowed to read the settings")
	default:
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the device could not be read: "+readError(err))
	}
}

func refusedProblem(w http.ResponseWriter, r *http.Request, rf Refusal) {
	status := http.StatusConflict
	switch rf.Code {
	case ReasonNotFound:
		status = http.StatusNotFound
	case ReasonReadFailed:
		status = http.StatusBadGateway
	case ReasonTimeout:
		status = http.StatusGatewayTimeout
	case ReasonRoleRequired:
		status = http.StatusForbidden
	}
	httpx.WriteProblem(w, r, status, rf.Message, httpx.FieldError{Field: "vdcm", Code: rf.Code, Message: rf.Message})
}

func invalidProblem(w http.ResponseWriter, r *http.Request, err error) bool {
	var inv *InvalidError
	if errors.As(err, &inv) {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request",
			httpx.FieldError{Field: inv.Field, Code: "invalid", Message: inv.Message})
		return true
	}
	return false
}

// needAdmin refuses a request that includes alarms from a caller below the administrator role.
func needAdmin(w http.ResponseWriter, r *http.Request, req EnableRequest) bool {
	p := auth.PrincipalFrom(r.Context())
	// A dry run only reads (like an audit run, which an engineer may start), so it is open to engineers.
	if req.HasAlarms() && !req.DryRun && (p == nil || !p.Role.AtLeast(MinRoleAlarms)) {
		msg := "switching alarm settings on needs the administrator role; choose thumbnails or metrics only, or ask an administrator"
		httpx.WriteProblem(w, r, http.StatusForbidden, msg, httpx.FieldError{Field: "items", Code: ReasonRoleRequired, Message: msg})
		return false
	}
	return true
}

func statusOf(failed bool) int {
	if failed {
		return http.StatusMultiStatus
	}
	return http.StatusOK
}

func (h *Handlers) enable(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	var req EnableRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	if !needAdmin(w, r, req) {
		return
	}
	res, err := h.Service.Enable(r.Context(), auth.PrincipalFrom(r.Context()), v, req)
	if err != nil {
		if !invalidProblem(w, r, err) {
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not run the request")
		}
		return
	}
	if res.Refused != nil {
		refusedProblem(w, r, *res.Refused)
		return
	}
	httpx.WriteJSON(w, statusOf(res.Status == string(StatusFailed) || res.Status == string(StatusUnverified)), res)
}

func (h *Handlers) enableMany(w http.ResponseWriter, r *http.Request) {
	var req BulkRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	if !needAdmin(w, r, req.EnableRequest) {
		return
	}
	for _, id := range req.VDCMIDs {
		if !httpx.IsUUID(id) {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid request",
				httpx.FieldError{Field: "vdcmIds", Code: "invalid", Message: "every id must be a device id (a UUID)"})
			return
		}
	}
	res, err := h.Service.EnableMany(r.Context(), auth.PrincipalFrom(r.Context()), req)
	if err != nil {
		if !invalidProblem(w, r, err) {
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not run the request")
		}
		return
	}
	httpx.WriteJSON(w, statusOf(res.Totals.Failed+res.Totals.Unverified > 0), res)
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return 90 * time.Second
}
