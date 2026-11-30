-- +goose Up
-- Notifier (docs/TASKS.md M6-03..M6-05, M5-05 silences and maintenance windows).
-- notification_channel, notification_rule, notification_delivery, silence and
-- maintenance_window come from the baseline; this migration adds what the
-- notifier needs on top of them.

-- Channels: who created them and when. Secrets stay in secret_enc.
ALTER TABLE notification_channel ADD COLUMN IF NOT EXISTS created_at timestamptz NOT NULL DEFAULT now();

-- Rules: "also notify on resolve" is a flag of the rule, not an event in match.
ALTER TABLE notification_rule ADD COLUMN IF NOT EXISTS notify_on_resolve boolean NOT NULL DEFAULT false;
ALTER TABLE notification_rule ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS notification_rule_position_idx ON notification_rule (position);

-- Deliveries: a notification suppressed by a maintenance window or a silence is
-- logged like any other, with the reason in "note".
ALTER TABLE notification_delivery DROP CONSTRAINT IF EXISTS notification_delivery_status_check;
ALTER TABLE notification_delivery ADD CONSTRAINT notification_delivery_status_check
  CHECK (status IN ('queued','sending','sent','failed','dead','suppressed'));
ALTER TABLE notification_delivery ADD COLUMN IF NOT EXISTS note text;
ALTER TABLE notification_delivery ADD COLUMN IF NOT EXISTS alarm_count int NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS notification_delivery_channel_idx ON notification_delivery (channel_id, created_at DESC);
CREATE INDEX IF NOT EXISTS notification_delivery_created_idx ON notification_delivery (created_at DESC);

-- One row per delivery attempt: when, how long, the outcome and the error text
-- (never a secret).
CREATE TABLE IF NOT EXISTS notification_attempt (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  delivery_id uuid NOT NULL,
  at          timestamptz NOT NULL,
  ok          boolean NOT NULL,
  error       text,
  http_status int,
  duration_ms int NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS notification_attempt_delivery_idx ON notification_attempt (delivery_id, at);
CREATE INDEX IF NOT EXISTS notification_attempt_at_idx ON notification_attempt (at);

-- An item is one (alarm event, rule, channel) the notifier decided to tell
-- somebody about. dedupe_key makes the decision idempotent: re-reading an alarm
-- event after a crash cannot create a second item. Items wait here for the
-- rule's grouping window, then become one delivery per (rule, channel, event).
CREATE TABLE IF NOT EXISTS notification_item (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  dedupe_key  text NOT NULL UNIQUE,
  rule_id     uuid NOT NULL,
  channel_id  uuid NOT NULL,
  alarm_id    uuid NOT NULL,
  event       text NOT NULL,                 -- open, cleared, flapping, repeat
  event_at    timestamptz NOT NULL,
  ready_at    timestamptz NOT NULL,          -- end of the grouping window
  status      text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','grouped')),
  delivery_id uuid,
  facts       jsonb NOT NULL,                -- what the message needs, as seen when the event happened
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS notification_item_pending_idx ON notification_item (ready_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS notification_item_created_idx ON notification_item (created_at);

-- Per rule and alarm: has the rule announced the alarm (so that a resolve is
-- worth sending), and when is the next repeat due while it stays open.
CREATE TABLE IF NOT EXISTS notification_alarm_state (
  rule_id        uuid NOT NULL,
  alarm_id       uuid NOT NULL,
  announced      boolean NOT NULL DEFAULT false,   -- a message for this alarm was queued (not only suppressed)
  repeats        int NOT NULL DEFAULT 0,
  next_repeat_at timestamptz,
  updated_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (rule_id, alarm_id)
);
CREATE INDEX IF NOT EXISTS notification_alarm_state_due_idx ON notification_alarm_state (next_repeat_at)
  WHERE next_repeat_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS silence_ends_idx ON silence (ends_at);
CREATE INDEX IF NOT EXISTS maintenance_window_ends_idx ON maintenance_window (ends_at);

-- +goose Down
DROP TABLE IF EXISTS notification_alarm_state, notification_item, notification_attempt;
DROP INDEX IF EXISTS silence_ends_idx, maintenance_window_ends_idx;
DELETE FROM notification_delivery WHERE status = 'suppressed';
ALTER TABLE notification_delivery DROP CONSTRAINT IF EXISTS notification_delivery_status_check;
ALTER TABLE notification_delivery ADD CONSTRAINT notification_delivery_status_check
  CHECK (status IN ('queued','sending','sent','failed','dead'));
DROP INDEX IF EXISTS notification_delivery_channel_idx, notification_delivery_created_idx;
ALTER TABLE notification_delivery DROP COLUMN IF EXISTS note, DROP COLUMN IF EXISTS alarm_count;
DROP INDEX IF EXISTS notification_rule_position_idx;
ALTER TABLE notification_rule DROP COLUMN IF EXISTS notify_on_resolve, DROP COLUMN IF EXISTS updated_at;
ALTER TABLE notification_channel DROP COLUMN IF EXISTS created_at;
