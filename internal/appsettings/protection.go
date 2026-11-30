package appsettings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// When a service counts as running on its backup (service.protected, the PROTECTED badge, the
// running_on_backup alarm). The pure evaluation is path.ProtectionReasons; this file only holds the
// setting.
const (
	// ProtectionFailover is the default: only the path that carries the service counts. A backup leg
	// that is powered and receiving next to an active main leg is a hot standby and is ignored.
	ProtectionFailover = "failover"
	// ProtectionAnyBackup is the strict rule: any active backup leg, or any active hop on a backup
	// input, protects the service, even when the main leg carries it.
	ProtectionAnyBackup = "any_backup"
	// ProtectionOff never sets the flag from the path. redundancy_lost and the redundancy actions are
	// not affected.
	ProtectionOff = "off"
)

// Protection is the setting "protection": the rule that decides when a service is running on its
// backup.
type Protection struct {
	Mode string `json:"mode"`
}

// DefaultProtection is what applies until an administrator saves another.
func DefaultProtection() Protection { return Protection{Mode: ProtectionFailover} }

// Validate reports the first thing wrong with the setting.
func (p Protection) Validate() error {
	switch p.Mode {
	case ProtectionFailover, ProtectionAnyBackup, ProtectionOff:
		return nil
	}
	return errors.New(`mode must be "failover", "any_backup" or "off"`)
}

const protectionKey = "protection"

// Protection returns the setting in force. A stored value that no longer validates is ignored in
// favour of the default.
func (s *Store) Protection(ctx context.Context) (Protection, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, protectionKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultProtection(), Meta{}, nil
	}
	if err != nil {
		return DefaultProtection(), Meta{}, err
	}
	v := DefaultProtection()
	if json.Unmarshal(raw, &v) != nil || v.Validate() != nil {
		return DefaultProtection(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetProtection stores the setting.
func (s *Store) SetProtection(ctx context.Context, v Protection, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	raw, _ := json.Marshal(v)
	_, err := s.Pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, protectionKey, raw, by)
	return err
}

// ProtectionCacheTTL is how long a loop remembers the setting. A change reaches every process within
// this time; the process that serves the PUT sees it at once.
const ProtectionCacheTTL = 5 * time.Second

// ProtectionCache remembers the protection mode for a few seconds so that the engine loops and the
// list handlers do not read the database per service. A nil cache answers with the default.
type ProtectionCache struct {
	Store *Store
	// TTL defaults to ProtectionCacheTTL.
	TTL time.Duration
	// Now is for tests; it defaults to time.Now.
	Now func() time.Time

	mu   sync.Mutex
	val  string
	at   time.Time
	have bool
}

// Mode returns the mode in force. When the setting cannot be read it keeps answering with the last
// mode known (the default before the first read) and tries again after the TTL.
func (c *ProtectionCache) Mode(ctx context.Context) string {
	if c == nil || c.Store == nil {
		return ProtectionFailover
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	ttl := c.TTL
	if ttl <= 0 {
		ttl = ProtectionCacheTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.have && now().Sub(c.at) < ttl {
		return c.val
	}
	v, _, err := c.Store.Protection(ctx)
	if err == nil {
		c.val = v.Mode
	} else if !c.have {
		c.val = ProtectionFailover
	}
	c.have, c.at = true, now()
	return c.val
}

// Invalidate makes the next Mode read the database.
func (c *ProtectionCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.have = false
	c.mu.Unlock()
}

type protectionBody struct {
	Protection
	Meta
	Defaults Protection `json:"defaults"`
}

func (h *Handlers) respondProtection(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.Protection(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, protectionBody{Protection: v, Meta: m, Defaults: DefaultProtection()})
}

func (h *Handlers) getProtection(w http.ResponseWriter, r *http.Request) { h.respondProtection(w, r) }

func (h *Handlers) putProtection(w http.ResponseWriter, r *http.Request) {
	var req Protection
	if !httpx.Decode(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	before, _, err := h.Store.Protection(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	if err := h.Store.SetProtection(r.Context(), req, actor); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.ProtectionCache.Invalidate()
	h.Auth.Audit(r.Context(), p, "settings.protection.update", "app_setting:protection", before, req)
	h.respondProtection(w, r)
}
