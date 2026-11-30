package readiness

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MetricsFact is the last read of RestConfig.ApiMetricsMode of a vDCM.
type MetricsFact struct {
	CheckedAt time.Time
	// Mode is ApiMetricsMode as reported; "" when the member is absent.
	Mode string
	// Readable is false when RestConfig could not be read (Error says why).
	Readable bool
	Error    string
}

// Exposed reports whether the REST metric calls answer.
func (f MetricsFact) Exposed() bool {
	return f.Readable && f.Mode != "" && f.Mode != "Disabled"
}

// Store keeps the last read of RestConfig per vDCM.
type Store interface {
	// Metrics returns the stored fact, nil when the vDCM was never read.
	Metrics(ctx context.Context, vdcmID string) (*MetricsFact, error)
	SaveMetrics(ctx context.Context, vdcmID string, f MetricsFact) error
}

// PGStore is the PostgreSQL implementation (table vdcm_metrics_exposure).
type PGStore struct{ Pool *pgxpool.Pool }

// Metrics implements Store.
func (s PGStore) Metrics(ctx context.Context, vdcmID string) (*MetricsFact, error) {
	var f MetricsFact
	err := s.Pool.QueryRow(ctx,
		`SELECT checked_at, api_metrics_mode, readable, error FROM vdcm_metrics_exposure WHERE vdcm_id = $1::uuid`, vdcmID).
		Scan(&f.CheckedAt, &f.Mode, &f.Readable, &f.Error)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// SaveMetrics implements Store. A vDCM that was removed meanwhile is ignored.
func (s PGStore) SaveMetrics(ctx context.Context, vdcmID string, f MetricsFact) error {
	_, err := s.Pool.Exec(ctx, `
INSERT INTO vdcm_metrics_exposure (vdcm_id, checked_at, api_metrics_mode, readable, error)
SELECT id, $2, $3, $4, $5 FROM vdcm WHERE id = $1::uuid
ON CONFLICT (vdcm_id) DO UPDATE
   SET checked_at = EXCLUDED.checked_at, api_metrics_mode = EXCLUDED.api_metrics_mode,
       readable = EXCLUDED.readable, error = EXCLUDED.error`,
		vdcmID, f.CheckedAt, f.Mode, f.Readable, truncate(f.Error, 500))
	return err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
