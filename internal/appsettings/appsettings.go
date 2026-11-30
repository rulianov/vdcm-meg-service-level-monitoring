// Package appsettings holds the global settings an administrator can change at run time. Today that
// is how the Services list groups and names channels; each setting is one JSON row of app_setting
// and falls back to a default in code, so a database without rows behaves as it always did.
package appsettings

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// How the Services list groups services.
const (
	// GroupChannelID groups by Channel ID first and falls back to the service name when a service has
	// no Channel ID. It is the default.
	GroupChannelID = "channel_id"
	// GroupChannelIDOnly groups only services that have a Channel ID; the others stay on their own.
	GroupChannelIDOnly = "channel_id_only"
	// GroupName groups services of the same name.
	GroupName = "name"
	// GroupNone lists every service on its own row.
	GroupNone = "none"
)

// What a group row is called.
const (
	// NameFromService names a group after its worst instance (the service name), the default.
	NameFromService = "service"
	// NameFromChannelID names a group after its Channel ID when it has one.
	NameFromChannelID = "channel_id"
)

// Services is the setting "services": how the Services list groups and names channels.
type Services struct {
	GroupBy  string `json:"groupBy"`
	NameFrom string `json:"nameFrom"`
}

// DefaultServices is what applies until an administrator saves another.
func DefaultServices() Services { return Services{GroupBy: GroupChannelID, NameFrom: NameFromService} }

// Validate reports the first thing wrong with the setting.
func (s Services) Validate() error {
	switch s.GroupBy {
	case GroupChannelID, GroupChannelIDOnly, GroupName, GroupNone:
	default:
		return errors.New(`groupBy must be "channel_id", "channel_id_only", "name" or "none"`)
	}
	switch s.NameFrom {
	case NameFromService, NameFromChannelID:
	default:
		return errors.New(`nameFrom must be "service" or "channel_id"`)
	}
	return nil
}

// Meta says who changed a setting and when.
type Meta struct {
	UpdatedAt *time.Time `json:"updatedAt"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
	// Custom is false while the default applies.
	Custom bool `json:"custom"`
}

// Store reads and writes app_setting.
type Store struct{ Pool *pgxpool.Pool }

const servicesKey = "services"

// Services returns the setting in force. A stored value that no longer validates (hand-edited) is
// ignored in favour of the default rather than breaking the list.
func (s *Store) Services(ctx context.Context) (Services, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, servicesKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultServices(), Meta{}, nil
	}
	if err != nil {
		return DefaultServices(), Meta{}, err
	}
	v := DefaultServices()
	if json.Unmarshal(raw, &v) != nil || v.Validate() != nil {
		return DefaultServices(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetServices stores the setting.
func (s *Store) SetServices(ctx context.Context, v Services, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	raw, _ := json.Marshal(v)
	_, err := s.Pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, servicesKey, raw, by)
	return err
}
