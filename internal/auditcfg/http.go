package auditcfg

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/registry"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves the alarm-settings audit API (docs/API_SPEC.md §3.10).
//
// Roles: viewers read profiles, results and the fleet summary; engineers run an
// audit (docs/API_SPEC.md: audit run is E); remediation, including its dry-run,
// is admin-only (ARCHITECTURE §5.12: "offered to admins only").
type Handlers struct {
	Service  *Service
	Registry Registry
	Auth     Authorizer
	// RunTimeout bounds one on-demand audit; default 60 s.
	RunTimeout time.Duration
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/alarm-audit/profiles", h.Auth.Require(auth.RoleViewer, h.profiles))
	mux.Handle("GET /api/v1/alarm-audit/summary", h.Auth.Require(auth.RoleViewer, h.summary))
	mux.Handle("GET /api/v1/vdcms/{id}/alarm-audit", h.Auth.Require(auth.RoleViewer, h.latest))
	mux.Handle("POST /api/v1/vdcms/{id}/alarm-audit/run", h.Auth.Require(auth.RoleEngineer, h.run))
	mux.Handle("POST /api/v1/vdcms/{id}/alarm-audit/remediate", h.Auth.Require(auth.RoleAdmin, h.remediate))
}

func (h *Handlers) runTimeout() time.Duration {
	if h.RunTimeout > 0 {
		return h.RunTimeout
	}
	return 60 * time.Second
}

// profileFor resolves a profile id (empty: the default profile).
func (h *Handlers) profileFor(w http.ResponseWriter, r *http.Request, id string) (*Profile, bool) {
	p, err := h.Service.Store.Profile(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such audit profile")
		return nil, false
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit profile")
		return nil, false
	}
	return p, true
}

func (h *Handlers) vdcm(w http.ResponseWriter, r *http.Request) (*registry.VDCM, bool) {
	v, err := h.Registry.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return nil, false
	}
	return v, true
}

// ---- reads ------------------------------------------------------------------

func (h *Handlers) profiles(w http.ResponseWriter, r *http.Request) {
	ps, err := h.Service.Store.Profiles(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list the audit profiles")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": ps, "total": len(ps)})
}

type summaryTotals struct {
	VDCMs     int `json:"vdcms"`
	Audited   int `json:"audited"`   // at least one successful audit
	Compliant int `json:"compliant"` // audited with nothing drifted
	Drifted   int `json:"drifted"`   // audited with at least one drifted alarm
	Never     int `json:"never"`     // never attempted
	Errors    int `json:"errors"`    // the latest attempt failed
	// DriftedAlarms is the sum of the drifted alarms over the fleet.
	DriftedAlarms int `json:"driftedAlarms"`
}

func (h *Handlers) summary(w http.ResponseWriter, r *http.Request) {
	p, ok := h.profileFor(w, r, r.URL.Query().Get("profileId"))
	if !ok {
		return
	}
	rows, err := h.Service.Store.Summary(r.Context(), p.ID)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit summary")
		return
	}
	var t summaryTotals
	for _, row := range rows {
		t.VDCMs++
		if row.Status == RunNever {
			t.Never++
			continue
		}
		if row.Status == RunError {
			t.Errors++
		}
		if row.CheckedAt == nil {
			continue // only failed attempts so far: no counts to add
		}
		t.Audited++
		if row.Drifted > 0 {
			t.Drifted++
			t.DriftedAlarms += row.Drifted
		} else {
			t.Compliant++
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"profile": map[string]any{"id": p.ID, "name": p.Name, "required": len(p.Items)},
		"items":   rows, "totals": t,
	})
}

// auditBody is the response for one vDCM: the stored result plus who it is.
type auditBody struct {
	VDCM    vdcmRef `json:"vdcm"`
	Profile struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"profile"`
	Stored
}

type vdcmRef struct {
	ID                      string `json:"id"`
	Name                    string `json:"name"`
	MgmtHost                string `json:"mgmtHost"`
	HasPrivilegedCredential bool   `json:"hasPrivilegedCredential"`
}

func refOf(v *registry.VDCM) vdcmRef {
	return vdcmRef{ID: v.ID, Name: DisplayName(v), MgmtHost: v.MgmtHost, HasPrivilegedCredential: v.HasPrivPass}
}

func (h *Handlers) body(ctx context.Context, v *registry.VDCM, p *Profile) (auditBody, error) {
	b := auditBody{VDCM: refOf(v)}
	b.Profile.ID, b.Profile.Name = p.ID, p.Name
	st, err := h.Service.Store.Latest(ctx, v.ID, p.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		b.Stored = Stored{VDCMID: v.ID, ProfileID: p.ID, ProfileName: p.Name, Status: RunNever, Findings: []Finding{}}
		return b, nil
	case err != nil:
		return b, err
	}
	b.Stored = *st
	return b, nil
}

func (h *Handlers) latest(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	p, ok := h.profileFor(w, r, r.URL.Query().Get("profileId"))
	if !ok {
		return
	}
	b, err := h.body(r.Context(), v, p)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit result")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

// ---- run --------------------------------------------------------------------

// runProblem maps a failed read of a device to a response.
func runProblem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, vdcm.ErrAuth):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the device rejected the read account (or none is stored)")
	case errors.Is(err, vdcm.ErrForbidden):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the read account is not allowed to read the alarm settings")
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the device cannot be reached")
	case errors.Is(err, context.DeadlineExceeded):
		httpx.WriteProblem(w, r, http.StatusGatewayTimeout, "the device did not answer in time")
	default:
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the alarm settings could not be read: "+errText(err))
	}
}

type runReq struct {
	ProfileID string `json:"profileId"`
}

// decodeOptional reads a JSON body that may be absent. Unknown fields are rejected.
func decodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, httpx.MaxBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func (h *Handlers) run(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	var req runReq
	if !decodeOptional(w, r, &req) {
		return
	}
	if req.ProfileID == "" {
		req.ProfileID = r.URL.Query().Get("profileId")
	}
	p, ok := h.profileFor(w, r, req.ProfileID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.runTimeout())
	defer cancel()
	if _, err := h.Service.Run(ctx, v.ID, TriggerAPI); err != nil {
		runProblem(w, r, err)
		return
	}
	b, err := h.body(r.Context(), v, p)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the audit result")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, b)
}

// ---- remediation ---------------------------------------------------------------

type remediateReq struct {
	ProfileID string `json:"profileId"`
	// Apply false (the default) is a dry run: nothing is written.
	Apply bool `json:"apply"`
	// Confirm must equal the vDCM's name (confirmWith in the dry-run response)
	// when Apply is true.
	Confirm string `json:"confirm"`
	// Items restricts the remediation to some findings; empty means all.
	Items []ItemRef `json:"items"`
}

type remediateBody struct {
	DryRun  bool    `json:"dryRun"`
	VDCM    vdcmRef `json:"vdcm"`
	Profile struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"profile"`
	// ConfirmWith is the exact text to send as confirm to apply.
	ConfirmWith string    `json:"confirmWith"`
	CanApply    bool      `json:"canApply"`
	Reason      string    `json:"reason,omitempty"`
	Changes     []Change  `json:"changes"`
	Skipped     []Skipped `json:"skipped"`
	// Present after applying.
	Outcome *Outcome   `json:"outcome,omitempty"`
	Audit   *auditBody `json:"audit,omitempty"`
}

func (h *Handlers) remediate(w http.ResponseWriter, r *http.Request) {
	v, ok := h.vdcm(w, r)
	if !ok {
		return
	}
	var req remediateReq
	if !decodeOptional(w, r, &req) {
		return
	}
	p, ok := h.profileFor(w, r, req.ProfileID)
	if !ok {
		return
	}
	for _, it := range req.Items {
		if _, ok := vdcm.ParseAlarmScope(it.Scope); !ok && it.Scope != ScopeThumbnail {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid items",
				httpx.FieldError{Field: "items", Code: "invalid", Message: "scope must be node, xgress, vmfp or thumbnail"})
			return
		}
	}
	name := DisplayName(v)
	if req.Apply && strings.TrimSpace(req.Confirm) != name {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "confirmation does not match",
			httpx.FieldError{Field: "confirm", Code: "mismatch", Message: "type the name of the device to apply: " + name})
		return
	}
	// The privileged credential is a precondition of applying: refuse before the device is contacted.
	if req.Apply && !v.HasPrivPass {
		httpx.WriteProblem(w, r, http.StatusConflict, ErrNoPrivilegedCredential.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*h.runTimeout())
	defer cancel()
	plan, _, err := h.Service.Plan(ctx, v.ID, *p, req.Items)
	if err != nil {
		runProblem(w, r, err)
		return
	}
	b := remediateBody{DryRun: !req.Apply, VDCM: refOf(v), ConfirmWith: name, CanApply: v.HasPrivPass,
		Changes: plan.Changes, Skipped: plan.Skipped}
	b.Profile.ID, b.Profile.Name = p.ID, p.Name
	if !v.HasPrivPass {
		b.Reason = ErrNoPrivilegedCredential.Error()
	}
	if !req.Apply {
		httpx.WriteJSON(w, http.StatusOK, b)
		return
	}

	principal := auth.PrincipalFrom(r.Context())
	rec := func(action, target string, before, after any) {
		h.Auth.Audit(r.Context(), principal, action, target, before, after)
	}
	out, err := h.Service.Apply(ctx, v, plan, rec)
	switch {
	case errors.Is(err, ErrNoPrivilegedCredential), errors.Is(err, ErrBusy):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusBadGateway, "the remediation could not start: "+errText(err))
		return
	}
	b.Outcome = &out
	if ab, err := h.body(r.Context(), v, p); err == nil {
		b.Audit = &ab
	}
	status := http.StatusOK
	if len(out.Failed) > 0 {
		status = http.StatusMultiStatus
	}
	httpx.WriteJSON(w, status, b)
}
