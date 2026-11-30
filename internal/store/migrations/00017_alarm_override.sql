-- +goose Up
-- Operator overrides of the alarm policy (docs/ARCHITECTURE.md §8.2, task M5-08).
--
-- One row changes how the monitor treats one kind of alarm, identified by the vDCM alarm ID or, when
-- there is no ID, by name. A NULL column inherits the built-in classification and the class policy
-- (alarm_class_policy); a row never decides whether an alarm is recorded (that is alarm_mask).
-- The bounds mirror internal/alarm OverrideBounds; the API validates first, these are the backstop.
CREATE SEQUENCE IF NOT EXISTS alarm_override_revision_seq;

CREATE TABLE IF NOT EXISTS alarm_override (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  type_id       int CHECK (type_id IS NULL OR type_id > 0),
  -- The key when type_id is NULL, the display label otherwise.
  name          text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
  severity      text CHECK (severity IS NULL OR severity IN ('critical','major','minor','warning','info')),
  category      text CHECK (category IS NULL OR category IN ('loss','etr290_p1','etr290_p2','etr290_p3','av','redundancy',
                                                              'equipment','ca','packager','timing','licence','other')),
  raise_soak_s  int CHECK (raise_soak_s IS NULL OR raise_soak_s BETWEEN 0 AND 600),
  clear_soak_s  int CHECK (clear_soak_s IS NULL OR clear_soak_s BETWEEN 0 AND 3600),
  flap_count    int CHECK (flap_count IS NULL OR flap_count BETWEEN 2 AND 100),
  flap_window_s int CHECK (flap_window_s IS NULL OR flap_window_s BETWEEN 10 AND 86400),
  flap_hold_s   int CHECK (flap_hold_s IS NULL OR flap_hold_s BETWEEN 10 AND 86400),
  -- false: keep the row, ignore it (the defaults apply). Not a way to stop recording alarms.
  enabled       boolean NOT NULL DEFAULT true,
  note          text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
  -- Taken from a sequence at every write, so it never repeats, not even after a delete and a re-create: it
  -- is the ETag of the row (optimistic concurrency without an ABA gap).
  revision      bigint NOT NULL DEFAULT nextval('alarm_override_revision_seq'),
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    text NOT NULL DEFAULT 'system',
  CHECK (severity IS NOT NULL OR category IS NOT NULL OR raise_soak_s IS NOT NULL OR clear_soak_s IS NOT NULL
         OR flap_count IS NOT NULL OR flap_window_s IS NOT NULL OR flap_hold_s IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS alarm_override_type_uidx ON alarm_override (type_id) WHERE type_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS alarm_override_name_uidx ON alarm_override (lower(name)) WHERE type_id IS NULL;

-- +goose Down
DROP TABLE IF EXISTS alarm_override;
DROP SEQUENCE IF EXISTS alarm_override_revision_seq;
