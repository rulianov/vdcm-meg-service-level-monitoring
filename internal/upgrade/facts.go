package upgrade

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/registry"
)

// Registry is the part of the device registry the upgrade reads.
type Registry interface {
	Get(ctx context.Context, id string) (*registry.VDCM, error)
	List(ctx context.Context, f registry.Filter) ([]registry.VDCM, error)
}

// Facts are the stored facts the pre-flight weighs. They never contact a device.
type Facts interface {
	// OpenAlarms counts the open alarms of the device by severity (critical, major).
	OpenAlarms(ctx context.Context, vdcmID string) (critical, major int, err error)
	// Services counts the services that run through the device.
	Services(ctx context.Context, vdcmID string) (int, error)
	// GroupMode is ha_group.mode (active_standby or active_active).
	GroupMode(ctx context.Context, groupID string) (string, error)
	// InMaintenance reports whether a maintenance window covers the device at t.
	InMaintenance(ctx context.Context, vdcmID, haGroupID string, t time.Time) (bool, error)
	// DeviceDisk is the free space of the device's root filesystem (or its first data filesystem) from
	// the last host-metrics read (node exporter, port 9103): the REST API reports none. ok is false
	// when the monitor has no such read.
	DeviceDisk(ctx context.Context, vdcmID string) (d DiskFact, ok bool, err error)
}

// DiskFact is one filesystem of a device as the host metrics last showed it.
type DiskFact struct {
	Mountpoint string
	AvailBytes int64
	At         time.Time
}

// PGFacts reads the facts from the monitor's database.
type PGFacts struct {
	Pool    *pgxpool.Pool
	Windows *maintenance.Store
}

// OpenAlarms implements Facts.
func (f PGFacts) OpenAlarms(ctx context.Context, vdcmID string) (int, int, error) {
	var c, m int
	err := f.Pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE severity = 'critical'), count(*) FILTER (WHERE severity = 'major')
  FROM alarm WHERE vdcm_id = $1::uuid AND state IN ('open','flapping')`, vdcmID).Scan(&c, &m)
	return c, m, err
}

// Services implements Facts: the live services with a member entity on the device.
func (f PGFacts) Services(ctx context.Context, vdcmID string) (int, error) {
	var n int
	err := f.Pool.QueryRow(ctx, `
SELECT count(DISTINCT sm.service_id) FROM service_member sm
  JOIN entity e ON e.id = sm.entity_id
  JOIN service s ON s.id = sm.service_id
 WHERE e.vdcm_id = $1::uuid AND e.removed_at IS NULL AND s.retired_at IS NULL`, vdcmID).Scan(&n)
	return n, err
}

// GroupMode implements Facts.
func (f PGFacts) GroupMode(ctx context.Context, groupID string) (string, error) {
	var mode string
	err := f.Pool.QueryRow(ctx, `SELECT mode FROM ha_group WHERE id::text = $1`, groupID).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return mode, err
}

// InMaintenance implements Facts.
func (f PGFacts) InMaintenance(ctx context.Context, vdcmID, haGroupID string, t time.Time) (bool, error) {
	if f.Windows == nil {
		return false, nil
	}
	ws, err := f.Windows.Active(ctx, t)
	if err != nil {
		return false, err
	}
	for _, w := range ws {
		if w.Scope.CoversVDCM(vdcmID, haGroupID) {
			return true, nil
		}
	}
	return false, nil
}

// DeviceDisk implements Facts from vdcm_health_state.host, a health.Snapshot (host.disks[], DiskView).
func (f PGFacts) DeviceDisk(ctx context.Context, vdcmID string) (DiskFact, bool, error) {
	var (
		d     DiskFact
		avail float64
	)
	err := f.Pool.QueryRow(ctx, `
SELECT h.host_at, coalesce(e->>'mountpoint',''), coalesce((e->>'availBytes')::float8, 0)
  FROM vdcm_health_state h, jsonb_array_elements(coalesce(h.host->'host'->'disks','[]'::jsonb)) e
 WHERE h.vdcm_id = $1::uuid AND h.host_at IS NOT NULL
 ORDER BY (e->>'mountpoint' = '/') DESC, (e->>'availBytes')::float8 DESC
 LIMIT 1`, vdcmID).Scan(&d.At, &d.Mountpoint, &avail)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, false, nil
	}
	d.AvailBytes = int64(avail)
	return d, err == nil, err
}
