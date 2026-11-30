package auth

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"vdcm-monitor/internal/api/httpx"
)

// TokenPrefix starts every API token, so that a leaked one is recognisable in
// a log or a repository (secret scanners can match it).
const TokenPrefix = "vmt_"

const (
	defaultTokenDays = 90
	maxTokenDays     = 365
)

var tokenNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

type tokenBody struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Role      Role       `json:"role"`
	CreatedAt time.Time  `json:"createdAt"`
	CreatedBy string     `json:"createdBy,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt"`
	Expired   bool       `json:"expired"`
	LastUsed  *time.Time `json:"lastUsed"`
}

func (h *Handlers) tokenBody(t *APIToken) tokenBody {
	b := tokenBody{ID: t.ID, Name: t.Name, Role: t.Role, CreatedAt: t.CreatedAt, CreatedBy: t.CreatedBy, ExpiresAt: t.ExpiresAt, LastUsed: t.LastUsed}
	b.Expired = t.ExpiresAt != nil && !h.svc.clock.Now().Before(*t.ExpiresAt)
	return b
}

// callerMayManageTokens refuses API tokens as callers: a stolen token must not
// be able to mint or revoke others.
func callerMayManageTokens(w http.ResponseWriter, r *http.Request) bool {
	if PrincipalFrom(r.Context()).IsToken() {
		httpx.WriteProblem(w, r, http.StatusForbidden, "API tokens are managed by signed-in administrators, not by tokens")
		return false
	}
	return true
}

func (h *Handlers) listTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := h.svc.store.ListTokens(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list API tokens")
		return
	}
	items := make([]tokenBody, 0, len(ts))
	for i := range ts {
		items = append(items, h.tokenBody(&ts[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// createToken makes a token. The value is in this response and nowhere else:
// only its SHA-256 is stored.
func (h *Handlers) createToken(w http.ResponseWriter, r *http.Request) {
	if !callerMayManageTokens(w, r) {
		return
	}
	var req struct {
		Name          string `json:"name"`
		Role          Role   `json:"role"`
		ExpiresInDays *int   `json:"expiresInDays"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	var errs []httpx.FieldError
	if !tokenNameRE.MatchString(req.Name) {
		errs = append(errs, httpx.FieldError{Field: "name", Code: "invalid", Message: "1-64 characters: letters, digits, space, '.', '_' or '-'"})
	}
	if !req.Role.Valid() {
		errs = append(errs, httpx.FieldError{Field: "role", Code: "invalid", Message: "must be viewer, operator, engineer or admin"})
	}
	days := defaultTokenDays
	if req.ExpiresInDays != nil {
		days = *req.ExpiresInDays
	}
	if days < 1 || days > maxTokenDays {
		errs = append(errs, httpx.FieldError{Field: "expiresInDays", Code: "invalid", Message: "between 1 and 365 days; tokens always expire"})
	}
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid token", errs...)
		return
	}
	ctx := r.Context()
	existing, err := h.svc.store.ListTokens(ctx)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not create the API token")
		return
	}
	for _, t := range existing {
		if strings.EqualFold(t.Name, req.Name) {
			httpx.WriteProblem(w, r, http.StatusConflict, "a token with this name already exists")
			return
		}
	}
	value, err := randomToken(32)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not create the API token")
		return
	}
	value = TokenPrefix + value
	exp := h.svc.clock.Now().Add(time.Duration(days) * 24 * time.Hour)
	t := &APIToken{Name: req.Name, Role: req.Role, ExpiresAt: &exp}
	caller := PrincipalFrom(ctx)
	if err := h.svc.store.CreateToken(ctx, t, hashToken(value), caller.UserID); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not create the API token")
		return
	}
	t.CreatedBy = caller.Username
	h.svc.Audit(ctx, caller, "token.create", t.Name, nil, map[string]any{"role": t.Role, "expiresAt": exp})
	w.Header().Set("Location", "/api/v1/api-tokens/"+t.ID)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"token": value, // shown once
		"item":  h.tokenBody(t),
	})
}

// revokeToken deletes a token. The request repeats the token's name in
// "confirm", like deleting a user.
func (h *Handlers) revokeToken(w http.ResponseWriter, r *http.Request) {
	if !callerMayManageTokens(w, r) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Confirm string `json:"confirm"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	all, err := h.svc.store.ListTokens(ctx)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not revoke the API token")
		return
	}
	var tok *APIToken
	for i := range all {
		if all[i].ID == id {
			tok = &all[i]
		}
	}
	if tok == nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such API token")
		return
	}
	if req.Confirm != tok.Name {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "revoking a token needs a confirmation",
			httpx.FieldError{Field: "confirm", Code: "mismatch", Message: "send the name of the token to revoke"})
		return
	}
	if err := h.svc.store.DeleteToken(ctx, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteProblem(w, r, http.StatusNotFound, "no such API token")
			return
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not revoke the API token")
		return
	}
	h.svc.Audit(ctx, PrincipalFrom(ctx), "token.revoke", tok.Name, map[string]any{"role": tok.Role}, nil)
	w.WriteHeader(http.StatusNoContent)
}
