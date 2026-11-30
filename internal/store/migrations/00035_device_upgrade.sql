-- +goose Up
-- Software upgrade of vDCMs from the monitor (docs/DESIGN_VDCM_UPGRADE.md, internal/upgrade).
--
-- upgrade_package  the metadata of an upgrade file kept by the monitor. The bytes are NOT here: they are on disk in
--                  VDCM_MON_UPGRADE_DIR (2-3 GB each), off the database volume.
-- upgrade_job      one upgrade run of one package on one or more devices; the state machine is persisted here so that
--                  a job resumes after the monitor restarts (lease_owner / lease_until: the process driving it).
-- upgrade_target   one device of a job: its wave, phase, state and what was found (versions, the installer id on the
--                  device). install_requested is set BEFORE the install request is sent, so a resumed job never sends
--                  it twice.
-- upgrade_backup   the settings backup (.tgz) pulled from a device before its upgrade. Small (kilobytes to a few MB), and
--                  kept in the database so that the nightly database backup has it too.
-- upgrade_event    the log of a job (shown live in the UI).
CREATE TABLE upgrade_package (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  file_name       text NOT NULL,
  size_bytes      bigint NOT NULL CHECK (size_bytes > 0),
  received_bytes  bigint NOT NULL DEFAULT 0,
  expected_sha256 text NOT NULL DEFAULT '',
  sha256          text NOT NULL DEFAULT '',
  version         text NOT NULL DEFAULT '',
  state           text NOT NULL DEFAULT 'uploading' CHECK (state IN ('uploading','ready','failed')),
  error           text NOT NULL DEFAULT '',
  created_by      text NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  completed_at    timestamptz
);

CREATE TABLE upgrade_job (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name             text NOT NULL DEFAULT '',
  package_id       uuid NOT NULL REFERENCES upgrade_package(id) ON DELETE RESTRICT,
  options          jsonb NOT NULL,
  state            text NOT NULL DEFAULT 'planned'
                   CHECK (state IN ('planned','scheduled','running','paused','succeeded','failed','cancelled')),
  message          text NOT NULL DEFAULT '',
  reason           text NOT NULL DEFAULT '',
  created_by       text NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  started_by       text NOT NULL DEFAULT '',
  start_at         timestamptz,
  started_at       timestamptz,
  finished_at      timestamptz,
  window_id        uuid,
  current_wave     int NOT NULL DEFAULT 0,
  preflight        jsonb,
  cancel_requested boolean NOT NULL DEFAULT false,
  mute_alarms      boolean NOT NULL DEFAULT false,
  muted_window_id  uuid,
  lease_owner      text NOT NULL DEFAULT '',
  lease_until      timestamptz
);
CREATE INDEX upgrade_job_created_idx ON upgrade_job (created_at DESC);
CREATE INDEX upgrade_job_open_idx ON upgrade_job (state) WHERE state IN ('scheduled','running','paused');

CREATE TABLE upgrade_target (
  job_id            uuid NOT NULL REFERENCES upgrade_job(id) ON DELETE CASCADE,
  vdcm_id           uuid NOT NULL,                    -- no foreign key: the history outlives a removed device
  position          int NOT NULL,
  wave              int NOT NULL,
  name              text NOT NULL DEFAULT '',
  mgmt_host         text NOT NULL DEFAULT '',
  ha_group_id       text NOT NULL DEFAULT '',
  ha_group_name     text NOT NULL DEFAULT '',
  ha_role           text NOT NULL DEFAULT 'standalone',
  was_active        boolean,
  needs_switchover  boolean NOT NULL DEFAULT false,
  gate_override     boolean NOT NULL DEFAULT false,
  phase             text NOT NULL DEFAULT 'pending',
  state             text NOT NULL DEFAULT 'waiting'
                    CHECK (state IN ('waiting','running','awaiting_switchover','succeeded','failed','skipped','cancelled')),
  progress          int NOT NULL DEFAULT 0,
  message           text NOT NULL DEFAULT '',
  version_before    text NOT NULL DEFAULT '',
  version_after     text NOT NULL DEFAULT '',
  backup_id         uuid,
  device_package    text NOT NULL DEFAULT '',          -- installer id on the device
  follow_url        text NOT NULL DEFAULT '',
  install_requested boolean NOT NULL DEFAULT false,
  upload_attempts   int NOT NULL DEFAULT 0,
  started_at        timestamptz,
  finished_at       timestamptz,
  phase_since       timestamptz,
  PRIMARY KEY (job_id, vdcm_id)
);
CREATE INDEX upgrade_target_vdcm_idx ON upgrade_target (vdcm_id);

CREATE TABLE upgrade_backup (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vdcm_id     uuid NOT NULL,
  job_id      uuid REFERENCES upgrade_job(id) ON DELETE SET NULL,
  file_name   text NOT NULL,
  size_bytes  bigint NOT NULL,
  sha256      text NOT NULL,
  version     text NOT NULL DEFAULT '',
  content     bytea NOT NULL,
  created_by  text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX upgrade_backup_vdcm_idx ON upgrade_backup (vdcm_id, created_at DESC);

CREATE TABLE upgrade_event (
  id       bigserial PRIMARY KEY,
  job_id   uuid NOT NULL REFERENCES upgrade_job(id) ON DELETE CASCADE,
  vdcm_id  text NOT NULL DEFAULT '',
  at       timestamptz NOT NULL DEFAULT now(),
  level    text NOT NULL DEFAULT 'info',
  message  text NOT NULL
);
CREATE INDEX upgrade_event_job_idx ON upgrade_event (job_id, id);

-- +goose Down
DROP TABLE IF EXISTS upgrade_event;
DROP TABLE IF EXISTS upgrade_backup;
DROP TABLE IF EXISTS upgrade_target;
DROP TABLE IF EXISTS upgrade_job;
DROP TABLE IF EXISTS upgrade_package;
