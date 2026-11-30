-- +goose Up
-- Alarm-settings audit (docs/ARCHITECTURE.md §5.12, task M6-08).
--
-- alarm_settings_profile and alarm_settings_audit come from the baseline: a
-- profile lists the required alarms, and alarm_settings_audit keeps the latest
-- finding per vDCM, profile, scope and alarm. This migration adds what the
-- audit needs on top of them.

ALTER TABLE alarm_settings_profile
  ADD COLUMN is_default boolean NOT NULL DEFAULT false,
  -- Profile-level expectations that are not alarms: {"thumbnailEnabled": bool, "generateAlarms": text}.
  ADD COLUMN options jsonb NOT NULL DEFAULT '{}';
-- At most one default profile: the one the fleet summary and the drift alarm use.
CREATE UNIQUE INDEX alarm_settings_profile_default_uidx ON alarm_settings_profile (is_default) WHERE is_default;

-- Why an alarm is not compliant: disabled, northbound_off, severity_low,
-- debounce_exceeded, missing, unknown (the family could not be read), mismatch.
ALTER TABLE alarm_settings_audit
  ADD COLUMN status text NOT NULL DEFAULT 'compliant',
  ADD COLUMN problems text[] NOT NULL DEFAULT '{}',
  ADD COLUMN position int NOT NULL DEFAULT 0;   -- order of the finding in the profile

-- One row per vDCM and profile: the outcome of the latest audit.
CREATE TABLE alarm_settings_audit_run (
  vdcm_id      uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  profile_id   uuid NOT NULL REFERENCES alarm_settings_profile(id) ON DELETE CASCADE,
  status       text NOT NULL CHECK (status IN ('ok','partial','error')),
  -- checked_at is the last audit that read the settings; attempted_at the last try.
  -- After a failed try the findings and counts of the last good audit are kept.
  checked_at   timestamptz,
  attempted_at timestamptz NOT NULL,
  error        text NOT NULL DEFAULT '',
  trigger      text NOT NULL DEFAULT 'loop',   -- loop, api, remediation
  required     int NOT NULL DEFAULT 0,
  compliant    int NOT NULL DEFAULT 0,
  drifted      int NOT NULL DEFAULT 0,
  unknown      int NOT NULL DEFAULT 0,
  -- Facts read from the device: generateAlarms, thumbnailEnabled, nodeSendNorthbound,
  -- families that could not be read, notes.
  facts        jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (vdcm_id, profile_id)
);

-- The seed profile: exactly the alarms behind the P1/P2/P3 list of the brief
-- (docs/OPEN_QUESTIONS.md C-7, C-8). SRT connection loss is deliberately absent.
UPDATE alarm_settings_profile SET is_default = false WHERE is_default;
INSERT INTO alarm_settings_profile (name, description, is_default, items) VALUES (
  'ETR 290 baseline',
  'The alarms behind the ETR 290 priority 1, 2 and 3 list must be enabled and sent northbound (enable and enableNorthbound).',
  true,
  '[
    {"alarmId": 2,   "name": "Sync Byte Error",        "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 55,  "name": "TS Loss",                "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 3,   "name": "CC Error",               "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 34,  "name": "PAT Error",              "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 35,  "name": "PMT Error",              "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 9,   "name": "PID Error",              "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 929, "name": "Transport Error",        "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 933, "name": "PTS Error",              "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 934, "name": "CAT Error",              "scope": "xgress", "enable": true, "northbound": true},
    {"alarmId": 32,  "name": "Unreferenced Pid Error", "scope": "xgress", "enable": true, "northbound": true}
  ]'::jsonb
) ON CONFLICT (name) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS alarm_settings_audit_run;
DELETE FROM alarm_settings_profile WHERE name = 'ETR 290 baseline';
ALTER TABLE alarm_settings_audit DROP COLUMN IF EXISTS position, DROP COLUMN IF EXISTS problems, DROP COLUMN IF EXISTS status;
DROP INDEX IF EXISTS alarm_settings_profile_default_uidx;
ALTER TABLE alarm_settings_profile DROP COLUMN IF EXISTS options, DROP COLUMN IF EXISTS is_default;
