-- +goose Up
-- One clock for an alarm's two times, and the vDCM message numbers of its raise and its clear.
--
-- Until now opened_at of an alarm first seen in the open set was the monitor's observation time with its
-- fraction of a second, while cleared_at was the device's generationTime (whole seconds), so a clear that came
-- within the same second ended up before the raise (88 cleared alarms up to 1 s negative, 8 of length zero on
-- the lab database). The ingestion now stamps both with whole seconds and never lets a clear precede its raise.
-- This repairs the rows already stored. Nothing is deleted.

-- 1. The observation fraction is the defect: drop it. Idempotent (the rows no longer match afterwards).
UPDATE alarm SET opened_at = date_trunc('second', opened_at)
 WHERE cleared_at IS NOT NULL AND cleared_at < opened_at;

-- 2. Rows still negative after that (the device's clock and ours differ by more than the fraction): the clear is
--    moved up to the raise, the same rule the ingestion applies (a duration of zero, never a negative one).
UPDATE alarm SET cleared_at = opened_at
 WHERE cleared_at IS NOT NULL AND cleared_at < opened_at;

-- The vDCM's own sequence numbers of the raise and the clear message (alarm_event payloads carry them as
-- messageNumber for new events as well). Null when unknown: an alarm first seen in the open set has no raise
-- message, one cleared by inference or by the monitor has no clear message.
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS raise_number integer;
ALTER TABLE alarm ADD COLUMN IF NOT EXISTS clear_number integer;

-- The last guard, for every writer (the ingestion, the lifecycle tick, masks, the monitor's own alarms and
-- whatever comes next): a clear is never dated before its raise.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alarm_clear_not_before_raise() RETURNS trigger AS $$
BEGIN
  IF NEW.cleared_at IS NOT NULL AND NEW.cleared_at < NEW.opened_at THEN
    NEW.cleared_at := NEW.opened_at;
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS alarm_clear_not_before_raise ON alarm;
CREATE TRIGGER alarm_clear_not_before_raise BEFORE INSERT OR UPDATE OF cleared_at, opened_at ON alarm
  FOR EACH ROW EXECUTE FUNCTION alarm_clear_not_before_raise();

-- +goose Down
-- The repair of opened_at cannot be undone (the original observation time is not kept) and is not meant to be:
-- Down is a no-op for the data. It only removes the guard and the two message-number columns.
DROP TRIGGER IF EXISTS alarm_clear_not_before_raise ON alarm;
DROP FUNCTION IF EXISTS alarm_clear_not_before_raise();
ALTER TABLE alarm DROP COLUMN IF EXISTS clear_number;
ALTER TABLE alarm DROP COLUMN IF EXISTS raise_number;
