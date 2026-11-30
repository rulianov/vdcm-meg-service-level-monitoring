-- +goose Up
-- Alarm intelligence (docs/TASKS.md M5-01..M5-03, M5-05): soak and flap state
-- machine, impact, root-cause roll-up, incidents, acknowledge and comments.

-- ---------------------------------------------------------------------------
-- The state machine of an alarm (docs/ARCHITECTURE.md §8.3)
-- ---------------------------------------------------------------------------

-- cond_active is the raw condition as the last observation left it: true while
-- the vDCM says the alarm is raised. state says what the monitor makes of it
-- (soaking, open, flapping, clearing, cleared); the two differ while a raise
-- soaks, while a clear is held down and while an alarm flaps.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS cond_active boolean NOT NULL DEFAULT true;
-- When the condition last changed (raw raise or clear, on the device's clock
-- when the history carried it). With cond_active = false this is the time the
-- alarm cleared, whatever state it is in.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS cond_changed_at timestamptz;
-- When the alarm entered its current state (the monitor's clock).
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS state_since timestamptz;
-- Raw transitions inside the flap window, oldest first. A new occurrence of
-- the same identity inherits the list of the one that cleared just before, so
-- flapping is recognised across occurrences.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS flap_times timestamptz[] NOT NULL DEFAULT '{}';
-- An occurrence that ended inside its raise soak: it never became open, is
-- recorded (alarm_event 'blip') and does not count as an alarm anywhere.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS suppressed boolean NOT NULL DEFAULT false;
-- The root-cause alarm of a consequential alarm.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS root_alarm_id uuid;

-- Acknowledgement of a single alarm. Acknowledging an incident acknowledges
-- its alarms, and the incident carries its own record (incident.ack_*).
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS ack_by text;
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS ack_at timestamptz;
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS ack_comment text;

UPDATE alarm SET cond_changed_at = coalesce(cleared_at, opened_at), state_since = coalesce(cleared_at, opened_at)
 WHERE cond_changed_at IS NULL;
UPDATE alarm SET cond_active = false WHERE state = 'cleared';

-- The previous occurrence of an identity, for the flap history.
CREATE INDEX IF NOT EXISTS alarm_identity_cleared_idx ON alarm (vdcm_id, origin, identity_key, cleared_at DESC)
  WHERE state = 'cleared';
-- Alarms with a timer running: the lifecycle tick reads only these.
CREATE INDEX IF NOT EXISTS alarm_timer_idx ON alarm (state) WHERE state IN ('soaking','clearing','flapping');

-- Event kinds and sources of the state machine.
ALTER TABLE alarm_event DROP CONSTRAINT IF EXISTS alarm_event_kind_check;
ALTER TABLE alarm_event ADD CONSTRAINT alarm_event_kind_check CHECK (kind IN
  ('raised','cleared','severity_changed','bound','flap',
   'soaking','blip','flap_start','flap_end','ack','unack','comment','incident'));
ALTER TABLE alarm_event DROP CONSTRAINT IF EXISTS alarm_event_source_check;
ALTER TABLE alarm_event ADD CONSTRAINT alarm_event_source_check CHECK (source IN
  ('history','open_set','metric','rule','status','engine','operator'));

-- ---------------------------------------------------------------------------
-- Policy: soak and flap parameters
-- ---------------------------------------------------------------------------

-- Defaults per alarm category. The row '*' is the fallback for a category
-- that has no row. alarm_policy (per alarm ID or name, baseline) overrides a
-- class where its columns are set; a NULL there means "use the class".
CREATE TABLE IF NOT EXISTS alarm_class_policy (
  category      text PRIMARY KEY,
  raise_soak_s  int NOT NULL CHECK (raise_soak_s >= 0),
  clear_soak_s  int NOT NULL CHECK (clear_soak_s >= 0),
  -- flap_count raw transitions within flap_window_s make the alarm flap; it
  -- stays flapping until flap_hold_s without a transition.
  flap_count    int NOT NULL CHECK (flap_count >= 2),
  flap_window_s int NOT NULL CHECK (flap_window_s > 0),
  flap_hold_s   int NOT NULL CHECK (flap_hold_s > 0),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    text NOT NULL DEFAULT 'system'
);

INSERT INTO alarm_class_policy (category, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s) VALUES
  ('*',          15, 15, 5, 600, 300),
  ('loss',        0, 10, 5, 600, 300),
  ('etr290_p1',   5, 15, 5, 600, 300),
  ('etr290_p2',  15, 15, 5, 600, 300),
  ('etr290_p3',  15, 15, 5, 600, 300),
  ('av',          5, 15, 5, 600, 300),
  ('redundancy',  5, 15, 5, 600, 300),
  ('equipment',   5, 15, 5, 600, 300),
  ('ca',         15, 15, 5, 600, 300),
  ('packager',    5, 15, 5, 600, 300),
  ('timing',      5, 15, 5, 600, 300),
  ('licence',    30, 30, 5, 600, 300),
  ('other',      15, 15, 5, 600, 300)
ON CONFLICT (category) DO NOTHING;

ALTER TABLE alarm_policy ALTER COLUMN raise_soak_s DROP NOT NULL;
ALTER TABLE alarm_policy ALTER COLUMN raise_soak_s DROP DEFAULT;
ALTER TABLE alarm_policy ALTER COLUMN clear_soak_s DROP NOT NULL;
ALTER TABLE alarm_policy ALTER COLUMN clear_soak_s DROP DEFAULT;
ALTER TABLE alarm_policy ADD COLUMN IF NOT EXISTS flap_count int CHECK (flap_count IS NULL OR flap_count >= 2);
ALTER TABLE alarm_policy ADD COLUMN IF NOT EXISTS flap_window_s int CHECK (flap_window_s IS NULL OR flap_window_s > 0);
ALTER TABLE alarm_policy ADD COLUMN IF NOT EXISTS flap_hold_s int CHECK (flap_hold_s IS NULL OR flap_hold_s > 0);

-- ---------------------------------------------------------------------------
-- Impact, incidents, comments
-- ---------------------------------------------------------------------------

-- What an alarm means for each service it touches: 'service' (on the active
-- path), 'redundancy' (on a standby leg or a redundancy alarm) or 'none'.
-- alarm.impact is the strongest of these. The engine rewrites the rows; a
-- service with no row for an alarm is treated as impact 'service' by health.
CREATE TABLE IF NOT EXISTS alarm_impact (
  alarm_id   uuid NOT NULL REFERENCES alarm(id) ON DELETE CASCADE,
  service_id uuid NOT NULL REFERENCES service(id) ON DELETE CASCADE,
  impact     text NOT NULL CHECK (impact IN ('service','redundancy','none')),
  PRIMARY KEY (alarm_id, service_id)
);
CREATE INDEX IF NOT EXISTS alarm_impact_service_idx ON alarm_impact (service_id);

ALTER TABLE incident ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'alarm';
ALTER TABLE incident ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
-- The highest severity the incident reached; escalation compares against it.
ALTER TABLE incident ADD COLUMN IF NOT EXISTS peak_severity text;
ALTER TABLE incident ADD COLUMN IF NOT EXISTS root_vdcm_id uuid;
ALTER TABLE incident ADD COLUMN IF NOT EXISTS merged_into uuid;

-- Membership of alarms in incidents, including the alarms that cleared: the
-- history of what rolled up into what. An alarm promoted out of an incident
-- when its root cleared has removed_at set there.
CREATE TABLE IF NOT EXISTS incident_alarm (
  incident_id uuid NOT NULL REFERENCES incident(id) ON DELETE CASCADE,
  alarm_id    uuid NOT NULL REFERENCES alarm(id) ON DELETE CASCADE,
  role        text NOT NULL CHECK (role IN ('root','consequential')),
  added_at    timestamptz NOT NULL,
  removed_at  timestamptz,
  PRIMARY KEY (incident_id, alarm_id)
);
CREATE INDEX IF NOT EXISTS incident_alarm_alarm_idx ON incident_alarm (alarm_id);

-- Comments on an alarm or on an incident.
CREATE TABLE IF NOT EXISTS alarm_comment (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  alarm_id    uuid REFERENCES alarm(id) ON DELETE CASCADE,
  incident_id uuid REFERENCES incident(id) ON DELETE CASCADE,
  author      text NOT NULL,
  body        text NOT NULL CHECK (length(body) BETWEEN 1 AND 4000),
  created_at  timestamptz NOT NULL DEFAULT now(),
  CHECK (alarm_id IS NOT NULL OR incident_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS alarm_comment_alarm_idx ON alarm_comment (alarm_id, created_at);
CREATE INDEX IF NOT EXISTS alarm_comment_incident_idx ON alarm_comment (incident_id, created_at);

-- +goose Down
DROP TABLE IF EXISTS alarm_comment;
DROP TABLE IF EXISTS incident_alarm;
ALTER TABLE incident DROP COLUMN IF EXISTS merged_into, DROP COLUMN IF EXISTS root_vdcm_id,
  DROP COLUMN IF EXISTS peak_severity, DROP COLUMN IF EXISTS updated_at, DROP COLUMN IF EXISTS kind;
DROP TABLE IF EXISTS alarm_impact;
ALTER TABLE alarm_policy DROP COLUMN IF EXISTS flap_hold_s, DROP COLUMN IF EXISTS flap_window_s, DROP COLUMN IF EXISTS flap_count;
UPDATE alarm_policy SET raise_soak_s = coalesce(raise_soak_s, 0), clear_soak_s = coalesce(clear_soak_s, 15);
ALTER TABLE alarm_policy ALTER COLUMN clear_soak_s SET DEFAULT 15;
ALTER TABLE alarm_policy ALTER COLUMN clear_soak_s SET NOT NULL;
ALTER TABLE alarm_policy ALTER COLUMN raise_soak_s SET DEFAULT 0;
ALTER TABLE alarm_policy ALTER COLUMN raise_soak_s SET NOT NULL;
DROP TABLE IF EXISTS alarm_class_policy;
ALTER TABLE alarm_event DROP CONSTRAINT IF EXISTS alarm_event_source_check;
ALTER TABLE alarm_event ADD CONSTRAINT alarm_event_source_check CHECK (source IN ('history','open_set','metric','rule','status'));
ALTER TABLE alarm_event DROP CONSTRAINT IF EXISTS alarm_event_kind_check;
ALTER TABLE alarm_event ADD CONSTRAINT alarm_event_kind_check CHECK (kind IN ('raised','cleared','severity_changed','bound','flap'));
DROP INDEX IF EXISTS alarm_timer_idx;
DROP INDEX IF EXISTS alarm_identity_cleared_idx;
ALTER TABLE alarm DROP COLUMN IF EXISTS ack_comment, DROP COLUMN IF EXISTS ack_at, DROP COLUMN IF EXISTS ack_by,
  DROP COLUMN IF EXISTS root_alarm_id, DROP COLUMN IF EXISTS suppressed, DROP COLUMN IF EXISTS flap_times,
  DROP COLUMN IF EXISTS state_since, DROP COLUMN IF EXISTS cond_changed_at, DROP COLUMN IF EXISTS cond_active;
