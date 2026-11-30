package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/api/httpx"
)

type ctxKey struct{}

// PrincipalFrom returns the authenticated caller of a request handled by Require.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

// Require wraps a handler so that it runs only for callers with at least the
// given role. It answers 401 without credentials, 403 for a missing role or a
// failed CSRF check, and attaches the Principal to the request context.
func (s *Service) Require(min Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Authenticate(r)
		if err != nil {
			if errors.Is(err, ErrUnauthenticated) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="vdcm-monitor"`)
				httpx.WriteProblem(w, r, http.StatusUnauthorized, "authentication required")
				return
			}
			if errors.Is(r.Context().Err(), context.Canceled) {
				// The browser left the page or dropped the request: nobody reads the answer and nothing failed.
				s.log.Debug("authenticating request: the client went away", "error", err.Error())
				return
			}
			s.log.Error("authenticating request", "error", err.Error())
			httpx.WriteProblem(w, r, http.StatusInternalServerError, "authentication is unavailable")
			return
		}
		if !p.Role.AtLeast(min) {
			httpx.WriteProblem(w, r, http.StatusForbidden, "your role does not allow this action")
			return
		}
		if !CheckCSRF(r, p) {
			httpx.WriteProblem(w, r, http.StatusForbidden, "CSRF check failed")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, p)))
	})
}

// Handlers serves the authentication and user-management endpoints.
//
// Changes that could remove the last administrator are serialised by guard.
// That protects one process; two API replicas changing two different
// administrators at the same instant are not covered (documented limitation).
type Handlers struct {
	svc   *Service
	guard sync.Mutex
}

// NewHandlers returns the handlers for svc.
func NewHandlers(svc *Service) *Handlers { return &Handlers{svc: svc} }

// Register mounts the routes under /api/v1.
func (h *Handlers) Register(mux *http.ServeMux) {
	s := h.svc
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
	mux.Handle("POST /api/v1/auth/logout", s.Require(RoleViewer, h.logout))
	mux.Handle("GET /api/v1/auth/session", s.Require(RoleViewer, h.session))
	mux.Handle("PATCH /api/v1/auth/session/preferences", s.Require(RoleViewer, h.preferences))
	mux.Handle("GET /api/v1/users", s.Require(RoleAdmin, h.listUsers))
	mux.Handle("POST /api/v1/users", s.Require(RoleAdmin, h.createUser))
	mux.Handle("PATCH /api/v1/users/{id}", s.Require(RoleAdmin, h.updateUser))
	mux.Handle("POST /api/v1/users/{id}/reset-password", s.Require(RoleAdmin, h.resetPassword))
	mux.Handle("DELETE /api/v1/users/{id}", s.Require(RoleAdmin, h.deleteUser))
	mux.Handle("GET /api/v1/api-tokens", s.Require(RoleAdmin, h.listTokens))
	mux.Handle("POST /api/v1/api-tokens", s.Require(RoleAdmin, h.createToken))
	mux.Handle("DELETE /api/v1/api-tokens/{id}", s.Require(RoleAdmin, h.revokeToken))
}

type sessionBody struct {
	User struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName,omitempty"`
	} `json:"user"`
	Role        Role            `json:"role"`
	CSRFToken   string          `json:"csrfToken"`
	Preferences json.RawMessage `json:"preferences"`
}

func newSessionBody(u *User, sess *Session) sessionBody {
	var b sessionBody
	b.User.ID, b.User.Username, b.User.DisplayName = u.ID, u.Username, u.DisplayName
	b.Role, b.CSRFToken = u.Role, sess.CSRFToken
	b.Preferences = u.Preferences
	if len(b.Preferences) == 0 {
		b.Preferences = json.RawMessage(`{}`)
	}
	return b
}

func (h *Handlers) secureCookie(r *http.Request) bool {
	switch h.svc.cfg.CookieSecure {
	case "always":
		return true
	case "never":
		return false
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !SameOrigin(r) { // a page on another site must not sign a browser in (login CSRF)
		httpx.WriteProblem(w, r, http.StatusForbidden, "cross-origin login refused")
		return
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	h.dropPresentedSession(r)
	cookie, sess, u, err := h.svc.Login(r.Context(), req.Username, req.Password, ClientIP(r))
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		httpx.WriteProblem(w, r, http.StatusUnauthorized, err.Error())
		return
	case errors.Is(err, ErrLocked):
		w.Header().Set("Retry-After", "900")
		httpx.WriteProblem(w, r, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, ErrBusy):
		w.Header().Set("Retry-After", "5")
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, err.Error())
		return
	case err != nil:
		h.svc.log.Error("login", "error", err.Error())
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "login is unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: h.svc.cfg.CookieName, Value: cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: h.secureCookie(r), Expires: sess.ExpiresAt,
	})
	httpx.WriteJSON(w, http.StatusOK, newSessionBody(u, sess))
}

// dropPresentedSession ends the session whose cookie came with a login
// request: signing in again must not leave the old identity behind. Sessions
// are always created with a server-chosen ID, so a cookie planted by someone
// else cannot become the new session (no session fixation).
func (h *Handlers) dropPresentedSession(r *http.Request) {
	if c, err := r.Cookie(h.svc.cfg.CookieName); err == nil && c.Value != "" {
		if err := h.svc.store.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			h.svc.log.Warn("dropping the previous session", "error", err.Error())
		}
	}
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	_ = h.svc.Logout(r.Context(), PrincipalFrom(r.Context()))
	http.SetCookie(w, &http.Cookie{Name: h.svc.cfg.CookieName, Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: h.secureCookie(r), MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) session(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFrom(r.Context())
	if p.IsToken() {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "API tokens have no session")
		return
	}
	u, err := h.svc.store.UserByID(r.Context(), p.UserID)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusUnauthorized, "authentication required")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, newSessionBody(u, p.Session))
}

func (h *Handlers) preferences(w http.ResponseWriter, r *http.Request) {
	p := PrincipalFrom(r.Context())
	if p.IsToken() {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "API tokens have no preferences")
		return
	}
	var prefs map[string]any
	if !httpx.Decode(w, r, &prefs) {
		return
	}
	b, _ := json.Marshal(prefs)
	if len(b) > 16<<10 {
		httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, "preferences are limited to 16 KiB")
		return
	}
	if err := h.svc.store.SetPreferences(r.Context(), p.UserID, b); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not save preferences")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prefs)
}

// userBody never contains the password hash.
type userBody struct {
	ID                string     `json:"id"`
	Username          string     `json:"username"`
	DisplayName       string     `json:"displayName"`
	Email             string     `json:"email"`
	Role              Role       `json:"role"`
	Disabled          bool       `json:"disabled"`
	Locked            bool       `json:"locked"`
	CreatedAt         time.Time  `json:"createdAt"`
	LastLoginAt       *time.Time `json:"lastLoginAt"`
	PasswordChangedAt *time.Time `json:"passwordChangedAt"`
}

func (h *Handlers) body(u *User) userBody {
	return userBody{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Email: u.Email, Role: u.Role,
		Disabled: u.Disabled, Locked: u.LockedUntil != nil && h.svc.clock.Now().Before(*u.LockedUntil), CreatedAt: u.CreatedAt,
		LastLoginAt: u.LastLoginAt, PasswordChangedAt: u.PasswordChangedAt}
}

func (h *Handlers) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := h.svc.store.ListUsers(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list users")
		return
	}
	out := make([]userBody, 0, len(us))
	for i := range us {
		out = append(out, h.body(&us[i]))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

func (h *Handlers) createUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Role        Role   `json:"role"`
		Password    string `json:"password"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.Email = strings.TrimSpace(req.Email)
	var errs []httpx.FieldError
	if !usernameRE.MatchString(req.Username) {
		errs = append(errs, httpx.FieldError{Field: "username", Code: "invalid", Message: "3-64 characters: lower-case letters, digits, '.', '_' or '-'"})
	}
	if !req.Role.Valid() {
		errs = append(errs, httpx.FieldError{Field: "role", Code: "invalid", Message: "must be viewer, operator, engineer or admin"})
	}
	if len(req.DisplayName) > 120 {
		errs = append(errs, httpx.FieldError{Field: "displayName", Code: "invalid", Message: "at most 120 characters"})
	}
	if len(req.Email) > 254 {
		errs = append(errs, httpx.FieldError{Field: "email", Code: "invalid", Message: "at most 254 characters"})
	}
	if err := h.svc.ValidateNewPassword(r.Context(), req.Username, req.Password); err != nil {
		errs = append(errs, httpx.FieldError{Field: "password", Code: "invalid", Message: err.Error()})
	}
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid user", errs...)
		return
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not hash password")
		return
	}
	u := &User{Username: req.Username, DisplayName: req.DisplayName, Email: req.Email, Role: req.Role, PasswordHash: hash}
	if err := h.svc.store.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, ErrConflict) {
			httpx.WriteProblem(w, r, http.StatusConflict, "a user with this name already exists")
			return
		}
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not create user")
		return
	}
	h.svc.Audit(r.Context(), PrincipalFrom(r.Context()), "user.create", u.Username, nil,
		map[string]any{"role": u.Role, "displayName": u.DisplayName})
	w.Header().Set("Location", "/api/v1/users/"+u.ID)
	httpx.WriteJSON(w, http.StatusCreated, h.body(u))
}

// isSelf reports whether the caller is the user with this ID.
func isSelf(p *Principal, id string) bool { return p != nil && p.UserID != "" && p.UserID == id }

const (
	errLastAdmin = "at least one enabled administrator must remain"
	errSelfRole  = "you cannot change your own role; ask another administrator"
	errSelfOff   = "you cannot disable your own account; ask another administrator"
	errSelfGone  = "you cannot delete your own account; ask another administrator"
)

func (h *Handlers) updateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		DisplayName *string `json:"displayName"`
		Email       *string `json:"email"`
		Role        *Role   `json:"role"`
		Disabled    *bool   `json:"disabled"`
		Password    *string `json:"password"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	caller := PrincipalFrom(ctx)
	h.guard.Lock() // the last-administrator check and the write must not interleave with another change
	defer h.guard.Unlock()
	before, err := h.svc.store.UserByID(ctx, id)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such user")
		return
	}
	var errs []httpx.FieldError
	patch := UserPatch{DisplayName: req.DisplayName, Email: req.Email, Role: req.Role, Disabled: req.Disabled}
	if req.Role != nil && !req.Role.Valid() {
		errs = append(errs, httpx.FieldError{Field: "role", Code: "invalid", Message: "must be viewer, operator, engineer or admin"})
	}
	if req.DisplayName != nil {
		trimmed := strings.TrimSpace(*req.DisplayName)
		patch.DisplayName = &trimmed
		if len(trimmed) > 120 {
			errs = append(errs, httpx.FieldError{Field: "displayName", Code: "invalid", Message: "at most 120 characters"})
		}
	}
	if req.Email != nil {
		trimmed := strings.TrimSpace(*req.Email)
		patch.Email = &trimmed
		if len(trimmed) > 254 {
			errs = append(errs, httpx.FieldError{Field: "email", Code: "invalid", Message: "at most 254 characters"})
		}
	}
	if req.Password != nil {
		if err := h.svc.ValidateNewPassword(ctx, before.Username, *req.Password); err != nil {
			errs = append(errs, httpx.FieldError{Field: "password", Code: "invalid", Message: err.Error()})
		} else if hash, err := HashPassword(*req.Password); err == nil {
			patch.PasswordHash = &hash
		}
	}
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid user", errs...)
		return
	}
	roleChanges := req.Role != nil && *req.Role != before.Role
	disables := req.Disabled != nil && *req.Disabled && !before.Disabled
	if isSelf(caller, id) {
		if roleChanges {
			httpx.WriteProblem(w, r, http.StatusConflict, errSelfRole)
			return
		}
		if disables {
			httpx.WriteProblem(w, r, http.StatusConflict, errSelfOff)
			return
		}
	}
	if before.Role == RoleAdmin && !before.Disabled && (roleChanges || disables) && !h.otherEnabledAdmin(ctx, id) {
		httpx.WriteProblem(w, r, http.StatusConflict, errLastAdmin)
		return
	}
	after, err := h.svc.store.UpdateUser(ctx, id, patch)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not update user")
		return
	}
	if patch.PasswordHash != nil || disables || roleChanges {
		h.endSessions(ctx, caller, id) // a credential, status or role change takes effect at once
	}
	h.auditUpdate(ctx, caller, before, after, patch.PasswordHash != nil)
	httpx.WriteJSON(w, http.StatusOK, h.body(after))
}

// endSessions signs the user out everywhere, except the caller's own session
// when an administrator changes their own account.
func (h *Handlers) endSessions(ctx context.Context, caller *Principal, id string) {
	var err error
	if isSelf(caller, id) && caller.Session != nil {
		err = h.svc.store.DeleteOtherSessions(ctx, id, caller.Session.ID)
	} else {
		err = h.svc.store.DeleteUserSessions(ctx, id)
	}
	if err != nil {
		h.svc.log.Error("ending sessions", "user", id, "error", err.Error())
	}
}

// auditUpdate writes one audit record per kind of change, so that the log can
// be filtered by what happened (user.role_change, user.disable, ...).
func (h *Handlers) auditUpdate(ctx context.Context, caller *Principal, before, after *User, passwordChanged bool) {
	a := h.svc.Audit
	if before.Role != after.Role {
		a(ctx, caller, "user.role_change", after.Username, map[string]any{"role": before.Role}, map[string]any{"role": after.Role})
	}
	switch {
	case !before.Disabled && after.Disabled:
		a(ctx, caller, "user.disable", after.Username, map[string]any{"disabled": false}, map[string]any{"disabled": true})
	case before.Disabled && !after.Disabled:
		a(ctx, caller, "user.enable", after.Username, map[string]any{"disabled": true}, map[string]any{"disabled": false})
	}
	if passwordChanged {
		a(ctx, caller, "user.password_reset", after.Username, nil, map[string]any{"passwordChanged": true})
	}
	if before.DisplayName != after.DisplayName || before.Email != after.Email {
		a(ctx, caller, "user.update", after.Username,
			map[string]any{"displayName": before.DisplayName, "email": before.Email},
			map[string]any{"displayName": after.DisplayName, "email": after.Email})
	}
}

// resetPassword sets a new password for a user and ends their sessions. The
// administrator chooses the password; it is never generated, echoed or logged.
func (h *Handlers) resetPassword(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Password string `json:"password"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	u, err := h.svc.store.UserByID(ctx, id)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such user")
		return
	}
	if err := h.svc.ValidateNewPassword(ctx, u.Username, req.Password); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid password",
			httpx.FieldError{Field: "password", Code: "invalid", Message: err.Error()})
		return
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not hash password")
		return
	}
	after, err := h.svc.store.UpdateUser(ctx, id, UserPatch{PasswordHash: &hash})
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not reset the password")
		return
	}
	caller := PrincipalFrom(ctx)
	h.endSessions(ctx, caller, id)
	h.svc.Audit(ctx, caller, "user.password_reset", u.Username, nil, map[string]any{"passwordChanged": true})
	httpx.WriteJSON(w, http.StatusOK, h.body(after))
}

// deleteUser removes an account for good. The request must repeat the user
// name in "confirm" (docs/ARCHITECTURE.md §11: destructive operations are
// confirmed explicitly).
func (h *Handlers) deleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Confirm string `json:"confirm"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	h.guard.Lock()
	defer h.guard.Unlock()
	u, err := h.svc.store.UserByID(ctx, id)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such user")
		return
	}
	caller := PrincipalFrom(ctx)
	if isSelf(caller, id) {
		httpx.WriteProblem(w, r, http.StatusConflict, errSelfGone)
		return
	}
	if req.Confirm != u.Username {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "deleting a user needs a confirmation",
			httpx.FieldError{Field: "confirm", Code: "mismatch", Message: "send the user name of the account to delete"})
		return
	}
	if u.Role == RoleAdmin && !u.Disabled && !h.otherEnabledAdmin(ctx, id) {
		httpx.WriteProblem(w, r, http.StatusConflict, errLastAdmin)
		return
	}
	if err := h.svc.store.DeleteUser(ctx, id); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not delete user")
		return
	}
	h.svc.Audit(ctx, caller, "user.delete", u.Username, map[string]any{"role": u.Role, "disabled": u.Disabled}, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) otherEnabledAdmin(ctx context.Context, except string) bool {
	us, err := h.svc.store.ListUsers(ctx)
	if err != nil {
		return false // fail safe: refuse the change
	}
	for _, u := range us {
		if u.ID != except && u.Role == RoleAdmin && !u.Disabled {
			return true
		}
	}
	return false
}

// WithPrincipal attaches a Principal to a context. Require does this itself;
// the function exists so that other packages can test handlers without a
// real session.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}
