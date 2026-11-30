package appsettings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// The password policy: what a password must satisfy when it is set. The rules and the validator
// are auth.PasswordPolicy; this file holds the stored setting, its ETag and the HTTP routes. The
// policy applies to passwords that are set from now on; nothing stored is re-checked and sign-in
// never looks at it.

const passwordPolicyKey = "password_policy"

// PasswordPolicyETag identifies a policy value.
func PasswordPolicyETag(p auth.PasswordPolicy) string {
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:16] + `"`
}

// ErrPolicyPrecondition means the policy changed since the caller read it.
var ErrPolicyPrecondition = errors.New("the password policy changed since you read it")

// PasswordPolicy returns the policy in force. A stored value that no longer validates (hand-edited)
// is ignored in favour of the default, which is the strict one.
func (s *Store) PasswordPolicy(ctx context.Context) (auth.PasswordPolicy, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, passwordPolicyKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.DefaultPasswordPolicy(), Meta{}, nil
	}
	if err != nil {
		return auth.DefaultPasswordPolicy(), Meta{}, err
	}
	v := auth.DefaultPasswordPolicy()
	if json.Unmarshal(raw, &v) != nil || !v.Valid() {
		return auth.DefaultPasswordPolicy(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetPasswordPolicy stores the policy when ifMatch is the ETag of the one in force. It returns the
// policy before. An advisory lock serialises two writers, so the check and the write cannot interleave.
func (s *Store) SetPasswordPolicy(ctx context.Context, ifMatch string, next auth.PasswordPolicy, by string) (before auth.PasswordPolicy, err error) {
	if !next.Valid() {
		return auth.PasswordPolicy{}, errors.New("invalid password policy")
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return auth.PasswordPolicy{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, passwordPolicyKey); err != nil {
		return auth.PasswordPolicy{}, err
	}
	before = auth.DefaultPasswordPolicy()
	var raw []byte
	switch err := tx.QueryRow(ctx, `SELECT value FROM app_setting WHERE key = $1`, passwordPolicyKey).Scan(&raw); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return auth.PasswordPolicy{}, err
	default:
		if json.Unmarshal(raw, &before) != nil || !before.Valid() {
			before = auth.DefaultPasswordPolicy()
		}
	}
	if PasswordPolicyETag(before) != ifMatch {
		return before, ErrPolicyPrecondition
	}
	b, _ := json.Marshal(next)
	if _, err := tx.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, passwordPolicyKey, b, by); err != nil {
		return auth.PasswordPolicy{}, err
	}
	return before, tx.Commit(ctx)
}

// PolicySource serves the stored policy to auth.Service (auth.PolicySource). It reads the database
// on every call: passwords are set rarely, and a change then applies at once in every process.
type PolicySource struct {
	Store *Store
	Log   *slog.Logger
}

// PasswordPolicy implements auth.PolicySource. When the setting cannot be read it answers with the
// default (strict) policy rather than a weaker one.
func (p PolicySource) PasswordPolicy(ctx context.Context) auth.PasswordPolicy {
	v, _, err := p.Store.PasswordPolicy(ctx)
	if err != nil {
		if p.Log != nil {
			p.Log.Error("reading the password policy; applying the default", "error", err.Error())
		}
		return auth.DefaultPasswordPolicy()
	}
	return v
}

type passwordPolicyBody struct {
	auth.PasswordPolicy
	Meta
	Defaults auth.PasswordPolicy `json:"defaults"`
	// Simple is the preset the UI offers for a lab.
	Simple auth.PasswordPolicy `json:"simple"`
	// Limits tell the form how far each number can go.
	Limits PasswordPolicyLimits `json:"limits"`
	ETag   string               `json:"etag"`
}

// PasswordPolicyLimits are the bounds Validate enforces on the numbers.
type PasswordPolicyLimits struct {
	MinLengthMax int `json:"minLengthMax"`
	MaxLengthMax int `json:"maxLengthMax"`
}

func (h *Handlers) respondPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.PasswordPolicy(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the password policy")
		return
	}
	etag := PasswordPolicyETag(v)
	w.Header().Set("ETag", etag)
	httpx.WriteJSON(w, http.StatusOK, passwordPolicyBody{
		PasswordPolicy: v, Meta: m, Defaults: auth.DefaultPasswordPolicy(), Simple: auth.SimplePasswordPolicy(),
		Limits: PasswordPolicyLimits{MinLengthMax: auth.MaxPolicyMinLength, MaxLengthMax: auth.HardMaxLength}, ETag: etag,
	})
}

func (h *Handlers) getPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	h.respondPasswordPolicy(w, r)
}

func (h *Handlers) putPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	match := r.Header.Get("If-Match")
	if match == "" {
		httpx.WriteProblem(w, r, http.StatusPreconditionRequired, "If-Match is required: send the ETag of the policy you edited")
		return
	}
	var req auth.PasswordPolicy
	if !httpx.Decode(w, r, &req) {
		return
	}
	if probs := req.Problems(); len(probs) > 0 {
		fes := make([]httpx.FieldError, len(probs))
		for i, p := range probs {
			fes[i] = httpx.FieldError{Field: p.Field, Code: "range", Message: p.Message}
		}
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid password policy", fes...)
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	before, err := h.Store.SetPasswordPolicy(r.Context(), match, req, actor)
	switch {
	case errors.Is(err, ErrPolicyPrecondition):
		httpx.WriteProblem(w, r, http.StatusPreconditionFailed, err.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the password policy")
		return
	}
	h.Auth.Audit(r.Context(), p, "settings.password_policy.update", "app_setting:password_policy", before, req)
	h.respondPasswordPolicy(w, r)
}
