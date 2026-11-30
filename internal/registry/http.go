package registry

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/textmatch"
)

// Authorizer is the part of auth.Service the registry handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves /api/v1/vdcms.
type Handlers struct {
	Store  Store
	Keys   *crypto.Keyring
	Auth   Authorizer
	Tester Tester
	// Fingerprint reads the certificate a device presents (default: the adapter's).
	Fingerprint func(ctx context.Context, host string, port int) (string, error)
	// AllowLoopback permits 127.0.0.0/8 targets (simulator and development).
	AllowLoopback bool
	// OnChange is called after a vDCM is created, changed or removed, so that
	// collectors pick the change up without a restart.
	OnChange func()
	// Discover asks for an immediate discovery of one vDCM; nil means unavailable.
	Discover func(ctx context.Context, id string) error
}

func (h *Handlers) fingerprint(ctx context.Context, host string, port int) (string, error) {
	if h.Fingerprint != nil {
		return h.Fingerprint(ctx, host, port)
	}
	return vdcm.CertificateFingerprint(ctx, host, port, 10*time.Second)
}

func (h *Handlers) changed() {
	if h.OnChange != nil {
		h.OnChange()
	}
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/vdcms", h.Auth.Require(auth.RoleViewer, h.list))
	mux.Handle("POST /api/v1/vdcms", h.Auth.Require(auth.RoleEngineer, h.create))
	mux.Handle("POST /api/v1/vdcms/test", h.Auth.Require(auth.RoleEngineer, h.testDefinition))
	mux.Handle("GET /api/v1/vdcms/{id}", h.Auth.Require(auth.RoleViewer, h.get))
	mux.Handle("PATCH /api/v1/vdcms/{id}", h.Auth.Require(auth.RoleEngineer, h.update))
	mux.Handle("DELETE /api/v1/vdcms/{id}", h.Auth.Require(auth.RoleEngineer, h.remove))
	mux.Handle("POST /api/v1/vdcms/{id}/test", h.Auth.Require(auth.RoleEngineer, h.testStored))
	mux.Handle("POST /api/v1/vdcms/{id}/discover", h.Auth.Require(auth.RoleEngineer, h.discover))
}

// ---- request and response shapes (docs/API_SPEC.md §2) ---------------------

type credIn struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type createReq struct {
	Name            string `json:"name"`
	MgmtHost        string `json:"mgmtHost"`
	RESTPort        int    `json:"restPort"`
	MetricsSvcPort  int    `json:"metricsServicePort"`
	MetricsHostPort int    `json:"metricsHostPort"`
	TLS             struct {
		Mode        string `json:"mode"`
		Fingerprint string `json:"fingerprint"`
	} `json:"tls"`
	Credentials struct {
		Read       *credIn `json:"read"`
		Privileged *credIn `json:"privileged"`
	} `json:"credentials"`
	HA struct {
		GroupID *string `json:"groupId"`
		Role    string  `json:"role"`
	} `json:"ha"`
	Tags    []string `json:"tags"`
	Enabled *bool    `json:"enabled"`
	// Product is vdcm (the default) or meg.
	Product string `json:"product"`
	// skipHA: the import judges the HA membership of all its rows together (PlanImport), not row by row.
	skipHA bool
}

func (r *createReq) defaults() {
	if r.RESTPort == 0 {
		r.RESTPort = 8443
	}
	if r.MetricsSvcPort == 0 {
		r.MetricsSvcPort = 9123
	}
	if r.MetricsHostPort == 0 {
		r.MetricsHostPort = 9103
	}
	if r.TLS.Mode == "" {
		r.TLS.Mode = TLSPinned
	}
	// No role: standalone, unless the device is put in a group; then the role is the free slot (prepareCreate).
	if r.HA.Role == "" && r.HA.GroupID == nil {
		r.HA.Role = "standalone"
	}
	r.Product = strings.ToLower(strings.TrimSpace(r.Product))
	if r.Product == "" {
		r.Product = ProductVDCM
	}
	r.MgmtHost = strings.TrimSpace(r.MgmtHost)
	r.Name = strings.TrimSpace(r.Name)
	if r.Tags == nil {
		r.Tags = []string{}
	}
}

type vdcmBody struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	MgmtHost           string `json:"mgmtHost"`
	RESTPort           int    `json:"restPort"`
	MetricsServicePort int    `json:"metricsServicePort"`
	MetricsHostPort    int    `json:"metricsHostPort"`
	TLS                struct {
		Mode        string `json:"mode"`
		Fingerprint string `json:"fingerprint,omitempty"`
	} `json:"tls"`
	Credentials struct {
		Read       credOut  `json:"read"`
		Privileged *credOut `json:"privileged,omitempty"`
	} `json:"credentials"`
	HA struct {
		GroupID *string `json:"groupId"`
		Role    string  `json:"role"`
		// GroupName and GroupType describe that group (absent when none). State is standalone (no group, no role),
		// member (in a group) or declared (a role without a group: a pair that no group confirms).
		GroupName string `json:"groupName,omitempty"`
		GroupType string `json:"groupType,omitempty"`
		State     string `json:"state"`
	} `json:"ha"`
	// Warnings is set on the answer of POST and PATCH only: what the request did that it should not have, for example
	// an HA role without a group.
	Warnings     []string `json:"warnings,omitempty"`
	DeviceName   string   `json:"deviceName,omitempty"`
	SWVersion    string   `json:"swVersion,omitempty"`
	Health       string   `json:"health"`
	Reachability struct {
		REST           string     `json:"rest"`
		ServiceMetrics string     `json:"serviceMetrics"`
		HostMetrics    string     `json:"hostMetrics"`
		Since          *time.Time `json:"since,omitempty"`
	} `json:"reachability"`
	NodeActiveState string     `json:"nodeActiveState,omitempty"`
	LastDiscoveryAt *time.Time `json:"lastDiscoveryAt,omitempty"`
	Tags            []string   `json:"tags"`
	Enabled         bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"createdAt"`
	// Product is vdcm or meg. NodeType is what the device itself reported in discovery (raw, not interpreted;
	// absent until the first discovery).
	Product  string `json:"product"`
	NodeType string `json:"nodeType,omitempty"`
}

// credOut never contains the secret, only whether one is stored.
type credOut struct {
	Username    string `json:"username"`
	PasswordSet bool   `json:"passwordSet"`
}

func body(v *VDCM) vdcmBody {
	var b vdcmBody
	b.ID, b.Name, b.MgmtHost, b.RESTPort = v.ID, v.Name, v.MgmtHost, v.RESTPort
	b.MetricsServicePort, b.MetricsHostPort = v.MetricsSvcPort, v.MetricsHostPort
	b.TLS.Mode, b.TLS.Fingerprint = v.TLSMode, v.TLSFingerprint
	b.Credentials.Read = credOut{Username: v.ReadUser, PasswordSet: v.HasReadPass}
	if v.PrivUser != "" || v.HasPrivPass {
		b.Credentials.Privileged = &credOut{Username: v.PrivUser, PasswordSet: v.HasPrivPass}
	}
	b.HA.GroupID, b.HA.Role = v.HAGroupID, v.HARole
	b.HA.GroupName, b.HA.GroupType, b.HA.State = v.HAGroupName, v.HAGroupType, HAStateOf(v)
	b.DeviceName, b.SWVersion, b.Health = v.DeviceName, v.SWVersion, v.Health
	b.Reachability.REST, b.Reachability.ServiceMetrics, b.Reachability.HostMetrics = v.RESTState, v.SvcMetricsState, v.HostMetricsState
	b.Reachability.Since = v.ReachabilitySince
	if v.NodeActive != nil {
		b.NodeActiveState = map[bool]string{true: "active", false: "inactive"}[*v.NodeActive]
	}
	b.LastDiscoveryAt, b.Tags, b.Enabled, b.CreatedAt = v.LastDiscoveryAt, v.Tags, v.Enabled, v.CreatedAt
	b.Product, b.NodeType = v.Product, v.NodeType
	if b.Product == "" {
		b.Product = ProductVDCM
	}
	if b.Tags == nil {
		b.Tags = []string{}
	}
	return b
}

// ---- handlers ---------------------------------------------------------------

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, err := h.FilterFromQuery(r.Context(), q)
	var pe *ProductError
	switch {
	case errors.As(err, &pe):
		httpx.WriteProblem(w, r, http.StatusBadRequest, pe.Error(), httpx.FieldError{Field: "product", Code: "invalid", Message: "vdcm or meg"})
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusBadRequest, err.Error())
		return
	}
	vs, err := h.Store.List(r.Context(), f)
	if textmatch.IsPatternError(err) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "q is not a regular expression the database accepts: simplify it")
		return
	}
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list devices")
		return
	}
	items := make([]vdcmBody, 0, len(vs))
	for i := range vs {
		items = append(items, body(&vs[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) {
	v, err := h.Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, body(v))
}

func credErrors(prefix string, c *credIn, required bool) []httpx.FieldError {
	if c == nil {
		if required {
			return []httpx.FieldError{{Field: prefix, Code: "required", Message: "a read credential is required"}}
		}
		return nil
	}
	var errs []httpx.FieldError
	if strings.TrimSpace(c.Username) == "" || len(c.Username) > 256 {
		errs = append(errs, httpx.FieldError{Field: prefix + ".username", Code: "invalid", Message: "required, at most 256 characters"})
	}
	if c.Password == "" || len(c.Password) > 256 {
		errs = append(errs, httpx.FieldError{Field: prefix + ".password", Code: "invalid", Message: "required, at most 256 characters"})
	}
	return errs
}

func (h *Handlers) create(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	pc, prob := h.prepareCreate(ctx, &req)
	if prob != nil {
		prob.write(w, r)
		return
	}
	v, priv := pc.V, pc.Priv
	if pc.NeedFingerprint {
		got, err := h.fingerprint(ctx, v.MgmtHost, v.RESTPort)
		if err != nil {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "cannot read the device certificate to pin: "+err.Error())
			return
		}
		v.TLSFingerprint = got
	}
	if err := h.Store.Create(ctx, v, pc.Read, priv); err != nil {
		if errors.Is(err, ErrConflict) {
			httpx.WriteProblem(w, r, http.StatusConflict, "a device with this address and port is already registered")
			return
		}
		if status, ok := haProblemStatus(err); ok { // the group changed after it was checked
			httpx.WriteProblem(w, r, status, err.Error(), haFieldErrors(err)...)
			return
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not register the device")
		return
	}
	created, err := h.Store.Get(ctx, v.ID)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "registered, but could not read it back")
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "vdcm.create", v.MgmtHost, nil,
		map[string]any{"id": v.ID, "name": v.Name, "tlsMode": v.TLSMode, "readUser": created.ReadUser, "hasPrivileged": priv != nil,
			"product": created.Product, "tags": created.Tags, "haGroupId": created.HAGroupID, "haRole": created.HARole})
	h.changed()
	w.Header().Set("Location", "/api/v1/vdcms/"+v.ID)
	b := body(created)
	b.Warnings = pc.Warnings
	httpx.WriteJSON(w, http.StatusCreated, b)
}

func (h *Handlers) encrypt(c *credIn) (CredInput, error) {
	enc, err := h.Keys.Encrypt(crypto.Secret(c.Password))
	return CredInput{Username: strings.TrimSpace(c.Username), SecretEnc: enc}, err
}

// credPatchIn is one credential in an update: a field left nil is kept.
type credPatchIn struct{ Username, Password *string }

type updateCreds struct {
	Read       *credPatchIn `json:"read"`
	Privileged *credPatchIn `json:"privileged"`
}

type updateReq struct {
	Name            *string `json:"name"`
	MgmtHost        *string `json:"mgmtHost"`
	RESTPort        *int    `json:"restPort"`
	MetricsSvcPort  *int    `json:"metricsServicePort"`
	MetricsHostPort *int    `json:"metricsHostPort"`
	TLS             *struct {
		Mode        *string `json:"mode"`
		Fingerprint *string `json:"fingerprint"`
	} `json:"tls"`
	Credentials      *updateCreds `json:"credentials"`
	RemovePrivileged bool         `json:"removePrivileged"`
	HA               *struct {
		GroupID    *string `json:"groupId"`
		Role       *string `json:"role"`
		ClearGroup bool    `json:"clearGroup"`
	} `json:"ha"`
	Tags    *[]string `json:"tags"`
	Enabled *bool     `json:"enabled"`
	Product *string   `json:"product"`
	// skipHA: the import judges the HA membership of all its rows together (PlanImport), not row by row.
	skipHA bool
}

func (h *Handlers) update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req updateReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	cur, err := h.Store.Get(ctx, id)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	}
	p, merged, warns, prob := h.prepareUpdate(ctx, cur, &req)
	if prob != nil {
		prob.write(w, r)
		return
	}
	after, err := h.Store.Update(ctx, id, p)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	case errors.Is(err, ErrConflict):
		httpx.WriteProblem(w, r, http.StatusConflict, "another device already uses this address and port")
		return
	case err != nil:
		if status, ok := haProblemStatus(err); ok { // the group changed after it was checked
			httpx.WriteProblem(w, r, status, err.Error(), haFieldErrors(err)...)
			return
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not update the device")
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "vdcm.update", after.MgmtHost,
		map[string]any{"name": cur.Name, "mgmtHost": cur.MgmtHost, "enabled": cur.Enabled, "tlsMode": cur.TLSMode,
			"product": cur.Product, "tags": cur.Tags, "haGroupId": cur.HAGroupID, "haRole": cur.HARole},
		map[string]any{"name": after.Name, "mgmtHost": after.MgmtHost, "enabled": after.Enabled, "tlsMode": after.TLSMode,
			"product": after.Product, "tags": after.Tags, "haGroupId": after.HAGroupID, "haRole": after.HARole,
			"credentialsChanged": req.Credentials != nil || req.RemovePrivileged,
			// The device now points somewhere else and brought new credentials (never any secret is recorded).
			"retargeted": len(retargetedFields(cur, &merged)) > 0})
	h.changed()
	b := body(after)
	b.Warnings = warns
	httpx.WriteJSON(w, http.StatusOK, b)
}

func (h *Handlers) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx := r.Context()
	cur, err := h.Store.Get(ctx, id)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	}
	if err := h.Store.SoftDelete(ctx, id); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not remove the device")
		return
	}
	// The device leaves its HA group with the removal (the group stays, with a vacancy): the audit entry says which.
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "vdcm.delete", cur.MgmtHost,
		map[string]any{"id": id, "name": cur.Name, "haGroupId": cur.HAGroupID, "haRole": cur.HARole}, nil)
	h.changed()
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) testDefinition(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.defaults()
	errs := validateFields(req.Name, req.MgmtHost, req.RESTPort, req.MetricsSvcPort, req.MetricsHostPort, req.TLS.Mode, req.TLS.Fingerprint, req.HA.Role)
	errs = append(errs, credErrors("credentials.read", req.Credentials.Read, true)...)
	errs = append(errs, validateProduct(req.Product)...)
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid device", errs...)
		return
	}
	if err := CheckTarget(r.Context(), req.MgmtHost, h.AllowLoopback); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid device",
			httpx.FieldError{Field: "mgmtHost", Code: "not_allowed", Message: err.Error()})
		return
	}
	res := h.Tester.Test(r.Context(), TestTarget{Host: req.MgmtHost, RESTPort: req.RESTPort, MetricsSvcPort: req.MetricsSvcPort,
		MetricsHostPort: req.MetricsHostPort, TLSMode: req.TLS.Mode, Fingerprint: req.TLS.Fingerprint,
		Username: req.Credentials.Read.Username, Password: crypto.Secret(req.Credentials.Read.Password)})
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handlers) testStored(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := h.Store.Get(ctx, r.PathValue("id"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	}
	cred, err := h.Store.Credential(ctx, v.ID, "read")
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusConflict, "this device has no stored credential")
		return
	}
	pw, err := h.Keys.Decrypt(cred.SecretEnc)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "the stored credential cannot be decrypted (was the master key changed?)")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.Tester.Test(ctx, TestTarget{Host: v.MgmtHost, RESTPort: v.RESTPort,
		MetricsSvcPort: v.MetricsSvcPort, MetricsHostPort: v.MetricsHostPort, TLSMode: v.TLSMode, Fingerprint: v.TLSFingerprint,
		Username: cred.Username, Password: pw}))
}

func (h *Handlers) discover(w http.ResponseWriter, r *http.Request) {
	if _, err := h.Store.Get(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return
	}
	if h.Discover == nil {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "discovery is not running in this process")
		return
	}
	if err := h.Discover(r.Context(), r.PathValue("id")); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not start discovery")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"status": "queued"})
}
