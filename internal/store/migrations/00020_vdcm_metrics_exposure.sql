-- +goose Up
-- The last read of RestConfig.ApiMetricsMode of each vDCM (monitoring readiness,
-- internal/readiness): whether the REST metric calls /metrics/system and
-- /metrics/application are switched on on the device. One row per vDCM, replaced
-- by every check; it is a fact read from the device, not a setting of the monitor.
CREATE TABLE IF NOT EXISTS vdcm_metrics_exposure (
  vdcm_id          uuid PRIMARY KEY REFERENCES vdcm(id) ON DELETE CASCADE,
  checked_at       timestamptz NOT NULL,
  -- ApiMetricsMode as the device reports it; empty when RestConfig has no such member (before V22_02_00).
  api_metrics_mode text NOT NULL DEFAULT '',
  -- false: RestConfig could not be read (error says why); the mode is then not known.
  readable         boolean NOT NULL DEFAULT true,
  error            text NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE IF EXISTS vdcm_metrics_exposure;
