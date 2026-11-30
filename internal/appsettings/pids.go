package appsettings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Pids is the setting "pids": the kill switch of the PID list of an input or output (internal/pids). Off, the
// monitor makes no request to a device for a PID list or a PID bit rate and both routes answer 404 `disabled`.
type Pids struct {
	Enabled bool `json:"enabled"`
}

// DefaultPids is what applies until an administrator saves another: on.
func DefaultPids() Pids { return Pids{Enabled: true} }

// Validate reports the first thing wrong with the setting; there is nothing to get wrong in a switch.
func (Pids) Validate() error { return nil }

const pidsKey = "pids"

// Pids returns the setting in force. A stored value that does not read is ignored in favour of the default.
func (s *Store) Pids(ctx context.Context) (Pids, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, pidsKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPids(), Meta{}, nil
	}
	if err != nil {
		return DefaultPids(), Meta{}, err
	}
	var v struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Enabled == nil {
		return DefaultPids(), Meta{}, nil
	}
	return Pids{Enabled: *v.Enabled}, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetPids stores the setting.
func (s *Store) SetPids(ctx context.Context, v Pids, by string) error {
	raw, _ := json.Marshal(v)
	_, err := s.Pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, pidsKey, raw, by)
	return err
}

type pidsBody struct {
	Pids
	Meta
	Defaults Pids `json:"defaults"`
}

func (h *Handlers) respondPids(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.Pids(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, pidsBody{Pids: v, Meta: m, Defaults: DefaultPids()})
}

func (h *Handlers) getPids(w http.ResponseWriter, r *http.Request) { h.respondPids(w, r) }

func (h *Handlers) putPids(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "enabled is required",
			httpx.FieldError{Field: "enabled", Code: "required", Message: "true or false"})
		return
	}
	next := Pids{Enabled: *req.Enabled}
	before, _, err := h.Store.Pids(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	if err := h.Store.SetPids(r.Context(), next, actor); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.Auth.Audit(r.Context(), p, "settings.pids.update", "app_setting:pids", before, next)
	h.respondPids(w, r)
}
