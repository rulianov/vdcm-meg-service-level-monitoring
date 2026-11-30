-- +goose Up
-- Disk space health (docs/ARCHITECTURE.md §13.4, internal/diskhealth).
--
-- 1. The reserved "system" vDCM row. The monitor's own alarms (disk_space_low, disk_space_critical, disk_unknown)
--    are ordinary alarms, so they need a vdcm_id. This row is soft-removed and disabled: every vDCM list, the
--    collector, the SLA and health queries skip removed rows, while the alarm lists, incidents, timelines and the
--    notifier join vdcm without that filter and so show and notify the alarms as usual.
INSERT INTO vdcm (id, name, mgmt_host, rest_port, enabled, removed_at)
VALUES ('00000000-0000-0000-0000-00000000d15c', 'Monitor (system)', 'monitor.system.invalid', 0, false, now())
ON CONFLICT (id) DO NOTHING;

-- 2. History of the preventive cleanup: one row per stage run (also dry runs and skipped stages), shown on the
--    System health page. The table keeps its own size bounded (see the cleaner).
CREATE TABLE IF NOT EXISTS disk_cleanup_action (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  started_at    timestamptz NOT NULL,
  finished_at   timestamptz,
  trigger       text NOT NULL CHECK (trigger IN ('auto','manual')),
  actor         text NOT NULL DEFAULT 'system',
  stage         text NOT NULL,
  dry_run       boolean NOT NULL,
  status        text NOT NULL CHECK (status IN ('running','ok','error','skipped')),
  rows_affected bigint NOT NULL DEFAULT 0,
  -- why it ran: the disk state and the free space at the start
  reason        text NOT NULL DEFAULT '',
  free_before_bytes bigint,
  -- what it did, per table: {"tables": {"service_path": 1200}, "notes": [...]}
  detail        jsonb NOT NULL DEFAULT '{}',
  error         text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS disk_cleanup_action_started_idx ON disk_cleanup_action (started_at DESC);

-- +goose Down
DROP TABLE IF EXISTS disk_cleanup_action;
DELETE FROM alarm WHERE vdcm_id = '00000000-0000-0000-0000-00000000d15c';
DELETE FROM vdcm WHERE id = '00000000-0000-0000-0000-00000000d15c';
