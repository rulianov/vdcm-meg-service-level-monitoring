package appsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Limits of the thumbnail setting. A vDCM allows ten parallel `runtime` captures; the monitor stays
// below that so the device keeps room for its own users.
const (
	MinRefreshSeconds = 2
	MaxRefreshSeconds = 300
	MaxPerDeviceLimit = 8
)

// Thumbnails is the setting "thumbnails": the kill switch and the load limits of the live
// thumbnails (internal/thumb).
type Thumbnails struct {
	// Enabled is the kill switch. Off, no request to a device is made for a thumbnail.
	Enabled bool `json:"enabled"`
	// RefreshSeconds is how long a captured picture is served to every viewer before the device is
	// asked again, and how often an open page refreshes its tiles.
	RefreshSeconds int `json:"refreshSeconds"`
	// MaxPerDevice is the most captures asked from one device at the same time.
	MaxPerDevice int `json:"maxPerDevice"`
}

// DefaultThumbnails is what applies until an administrator saves another.
func DefaultThumbnails() Thumbnails {
	return Thumbnails{Enabled: true, RefreshSeconds: 5, MaxPerDevice: 4}
}

// Validate reports the first thing wrong with the setting.
func (t Thumbnails) Validate() error {
	if t.RefreshSeconds < MinRefreshSeconds || t.RefreshSeconds > MaxRefreshSeconds {
		return fmt.Errorf("refreshSeconds must be between %d and %d", MinRefreshSeconds, MaxRefreshSeconds)
	}
	if t.MaxPerDevice < 1 || t.MaxPerDevice > MaxPerDeviceLimit {
		return fmt.Errorf("maxPerDevice must be between 1 and %d", MaxPerDeviceLimit)
	}
	return nil
}

const thumbnailsKey = "thumbnails"

// Thumbnails returns the setting in force. A stored value that no longer validates is ignored in
// favour of the default.
func (s *Store) Thumbnails(ctx context.Context) (Thumbnails, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, thumbnailsKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultThumbnails(), Meta{}, nil
	}
	if err != nil {
		return DefaultThumbnails(), Meta{}, err
	}
	v := DefaultThumbnails()
	if json.Unmarshal(raw, &v) != nil || v.Validate() != nil {
		return DefaultThumbnails(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetThumbnails stores the setting.
func (s *Store) SetThumbnails(ctx context.Context, v Thumbnails, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	raw, _ := json.Marshal(v)
	_, err := s.Pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, thumbnailsKey, raw, by)
	return err
}

type thumbnailsBody struct {
	Thumbnails
	Meta
	Defaults Thumbnails `json:"defaults"`
}

func (h *Handlers) respondThumbnails(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.Thumbnails(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, thumbnailsBody{Thumbnails: v, Meta: m, Defaults: DefaultThumbnails()})
}

func (h *Handlers) getThumbnails(w http.ResponseWriter, r *http.Request) { h.respondThumbnails(w, r) }

func (h *Handlers) putThumbnails(w http.ResponseWriter, r *http.Request) {
	var req Thumbnails
	if !httpx.Decode(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	before, _, err := h.Store.Thumbnails(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	if err := h.Store.SetThumbnails(r.Context(), req, actor); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.Auth.Audit(r.Context(), p, "settings.thumbnails.update", "app_setting:thumbnails", before, req)
	h.respondThumbnails(w, r)
}
