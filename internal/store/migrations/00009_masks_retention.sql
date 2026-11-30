-- +goose Up
-- Alarm masks, alarm clear reasons and data retention (docs/API_SPEC.md,
-- "Alarm masks", "Retention" and "Purge").

-- ---------------------------------------------------------------------------
-- Alarm masks
-- ---------------------------------------------------------------------------

-- A mask blocks an alarm from being stored: matching observations are dropped
-- before they reach the alarm table. The selector says which alarm, the scope
-- says where. See internal/mask for the exact meaning of the three scopes.
CREATE TABLE IF NOT EXISTS alarm_mask (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  -- source: the alarm on this entity and on everything correlated to it
  -- vdcm:   the alarm on this vDCM (optionally on one entity of it)
  -- service: the alarm on every member entity of this service
  scope_kind     text NOT NULL CHECK (scope_kind IN ('source','vdcm','service')),
  vdcm_id        uuid REFERENCES vdcm(id) ON DELETE CASCADE,
  entity_id      uuid REFERENCES entity(id) ON DELETE CASCADE,
  service_id     uuid REFERENCES service(id) ON DELETE CASCADE,
  -- Selector: the vDCM alarm ID and/or the alarm name (the name of a monitor
  -- alarm such as ts_loss too), narrowed by the PID or port in the alarm
  -- identity and by exact values of the measure detail.
  alarm_type_id  int,
  alarm_name     text,
  pid            int,
  port           int,
  detail         jsonb NOT NULL DEFAULT '{}',
  reason         text NOT NULL CHECK (length(btrim(reason)) > 0),
  created_by     text NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  expires_at     timestamptz,
  enabled        boolean NOT NULL DEFAULT true,
  -- Observations dropped by the mask since it was created. Written in
  -- batches by the collector; they do not change updated_at.
  hits           bigint NOT NULL DEFAULT 0,
  last_hit_at    timestamptz,
  CHECK (alarm_type_id IS NOT NULL OR alarm_name IS NOT NULL),
  CHECK ((scope_kind = 'source'  AND entity_id IS NOT NULL)
      OR (scope_kind = 'vdcm'    AND vdcm_id IS NOT NULL)
      OR (scope_kind = 'service' AND service_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS alarm_mask_active_idx ON alarm_mask (enabled, expires_at);
CREATE INDEX IF NOT EXISTS alarm_mask_vdcm_idx ON alarm_mask (vdcm_id) WHERE vdcm_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS alarm_mask_entity_idx ON alarm_mask (entity_id) WHERE entity_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS alarm_mask_service_idx ON alarm_mask (service_id) WHERE service_id IS NOT NULL;

-- Suppressed observations per mask and day: the history behind alarm_mask.hits,
-- trimmed by the retention job.
CREATE TABLE IF NOT EXISTS alarm_mask_hit_daily (
  mask_id uuid NOT NULL REFERENCES alarm_mask(id) ON DELETE CASCADE,
  day     date NOT NULL,
  hits    bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (mask_id, day)
);
CREATE INDEX IF NOT EXISTS alarm_mask_hit_daily_day_idx ON alarm_mask_hit_daily (day);

-- Why an alarm was cleared when it was not the device: 'masked' for an alarm
-- closed because a mask was created or enabled, with the mask in masked_by
-- (no foreign key: the explanation outlives the mask, and the mask's reason
-- and scope are copied into the alarm detail as "maskedBy").
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS clear_reason text NOT NULL DEFAULT '';
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS masked_by uuid;

-- ---------------------------------------------------------------------------
-- Retention
-- ---------------------------------------------------------------------------

-- One row per retention policy that was ever changed; policies without a row
-- use the default registered in code (internal/retention). days = 0 keeps the
-- data forever.
CREATE TABLE IF NOT EXISTS retention_setting (
  key        text PRIMARY KEY,
  days       int NOT NULL CHECK (days >= 0),
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by text NOT NULL DEFAULT ''
);

-- One row per run of the retention job (daily or on demand).
CREATE TABLE IF NOT EXISTS retention_run (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  started_at  timestamptz NOT NULL,
  finished_at timestamptz,
  trigger     text NOT NULL CHECK (trigger IN ('schedule','api')),
  started_by  text NOT NULL DEFAULT '',
  status      text NOT NULL CHECK (status IN ('running','ok','error')),
  -- [{"key":..,"deleted":..,"cutoff":..,"error":..}]
  results     jsonb NOT NULL DEFAULT '[]',
  error       text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS retention_run_started_idx ON retention_run (started_at DESC);

-- Index support for bounded deletes of old rows.
CREATE INDEX IF NOT EXISTS alarm_cleared_idx ON alarm (cleared_at) WHERE state = 'cleared';
CREATE INDEX IF NOT EXISTS event_at_idx ON event (at);
CREATE INDEX IF NOT EXISTS state_interval_to_idx ON state_interval (to_at) WHERE to_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS incident_resolved_idx ON incident (resolved_at) WHERE resolved_at IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS incident_resolved_idx;
DROP INDEX IF EXISTS state_interval_to_idx;
DROP INDEX IF EXISTS event_at_idx;
DROP INDEX IF EXISTS alarm_cleared_idx;
DROP TABLE IF EXISTS retention_run;
DROP TABLE IF EXISTS retention_setting;
ALTER TABLE alarm DROP COLUMN IF EXISTS masked_by;
ALTER TABLE alarm DROP COLUMN IF EXISTS clear_reason;
DROP TABLE IF EXISTS alarm_mask_hit_daily;
DROP TABLE IF EXISTS alarm_mask;
