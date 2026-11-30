package appsettings

import (
	"context"
	"net/http"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// Handlers serves /api/v1/settings/services.
type Handlers struct {
	Auth  Authorizer
	Store *Store
	// ProtectionCache, if set, is dropped when the protection setting changes so that this process
	// applies it at once (other processes within ProtectionCacheTTL).
	ProtectionCache *ProtectionCache
	// RedundancyModelCache, if set, is dropped when the redundancy_model setting changes so that this process
	// applies it at once (other processes within RedundancyModelCacheTTL).
	RedundancyModelCache *RedundancyModelCache
}

// Register mounts the routes: everyone signed in reads the setting (the Services page needs it),
// an administrator changes it.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/settings/services", h.Auth.Require(auth.RoleViewer, h.get))
	mux.Handle("PUT /api/v1/settings/services", h.Auth.Require(auth.RoleAdmin, h.put))
	// The thumbnail kill switch and limits: viewers read them (the page refreshes at that pace).
	mux.Handle("GET /api/v1/settings/thumbnails", h.Auth.Require(auth.RoleViewer, h.getThumbnails))
	mux.Handle("PUT /api/v1/settings/thumbnails", h.Auth.Require(auth.RoleAdmin, h.putThumbnails))
	// The kill switch of the PID list of an input or output: viewers read it (the page hides the icon when it is off).
	mux.Handle("GET /api/v1/settings/pids", h.Auth.Require(auth.RoleViewer, h.getPids))
	mux.Handle("PUT /api/v1/settings/pids", h.Auth.Require(auth.RoleAdmin, h.putPids))
	// The rule that decides when a service counts as running on its backup.
	mux.Handle("GET /api/v1/settings/protection", h.Auth.Require(auth.RoleViewer, h.getProtection))
	mux.Handle("PUT /api/v1/settings/protection", h.Auth.Require(auth.RoleAdmin, h.putProtection))
	// Which redundancy model runs (legacy | shadow | groups) and the fast state loop period: engineers read it,
	// an administrator changes it.
	mux.Handle("GET /api/v1/settings/redundancy-model", h.Auth.Require(auth.RoleEngineer, h.getRedundancyModel))
	mux.Handle("PUT /api/v1/settings/redundancy-model", h.Auth.Require(auth.RoleAdmin, h.putRedundancyModel))
	// The password policy: engineers read it (read-only in the Admin area), an administrator changes
	// it (If-Match). Viewers and operators have no use for it and cannot read it.
	mux.Handle("GET /api/v1/settings/password-policy", h.Auth.Require(auth.RoleEngineer, h.getPasswordPolicy))
	mux.Handle("PUT /api/v1/settings/password-policy", h.Auth.Require(auth.RoleAdmin, h.putPasswordPolicy))
}

type body struct {
	Services
	Meta
	Defaults Services `json:"defaults"`
}

func (h *Handlers) respond(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.Services(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, body{Services: v, Meta: m, Defaults: DefaultServices()})
}

func (h *Handlers) get(w http.ResponseWriter, r *http.Request) { h.respond(w, r) }

func (h *Handlers) put(w http.ResponseWriter, r *http.Request) {
	var req Services
	if !httpx.Decode(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	before, _, err := h.Store.Services(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	if err := h.Store.SetServices(r.Context(), req, actor); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.Auth.Audit(r.Context(), p, "settings.services.update", "app_setting:services", before, req)
	h.respond(w, r)
}
