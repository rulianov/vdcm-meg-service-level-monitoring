-- +goose Up
-- Latest observed status of an entity, from the status gauges of the service
-- metrics (docs/API_SPEC.md §8.2): one row per entity, with the gauge values
-- as {"Input_TSLoss": 0, "Input_InBackup": 0, ...}. A row is written when its
-- flags change; observed_at is refreshed for the whole vDCM on the periodic
-- full snapshot (every 5 minutes), so write volume follows what happens.
CREATE TABLE entity_status (
  entity_id   uuid PRIMARY KEY REFERENCES entity(id) ON DELETE CASCADE,
  vdcm_id     uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  flags       jsonb NOT NULL,
  changed_at  timestamptz NOT NULL,          -- when the flags last changed (monitor clock)
  observed_at timestamptz NOT NULL           -- last full snapshot that confirmed them
);
CREATE INDEX entity_status_vdcm_idx ON entity_status (vdcm_id);

-- Device clock minus monitor clock, from node_time_seconds of the host
-- metrics, refreshed with the full snapshot. The UTC offset already has its
-- column (tz_offset_s).
ALTER TABLE vdcm ADD COLUMN clock_skew_ms bigint;
ALTER TABLE vdcm ADD COLUMN clock_checked_at timestamptz;

-- +goose Down
ALTER TABLE vdcm DROP COLUMN clock_checked_at;
ALTER TABLE vdcm DROP COLUMN clock_skew_ms;
DROP TABLE entity_status;
