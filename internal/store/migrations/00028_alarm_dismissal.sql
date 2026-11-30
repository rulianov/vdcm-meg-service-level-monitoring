-- +goose Up
-- An operator can delete one alarm, in any state (DELETE /api/v1/alarms/{id}). When the alarm is still active on the
-- device, deleting the row alone would be undone at the next poll: the open set still carries the condition, so the
-- monitor would raise a new alarm and notify again. A dismissal is the memory of the delete: while a row exists the
-- ingestion does not raise a new alarm for that identity on that device. It ends by itself when the condition ends:
-- a clear message from the device, or the condition missing from MissedPollsToClear complete reads (the same rule that
-- clears an alarm). Nothing here is shown as an alarm: the audit log (action alarm.delete) records who held what.
-- A device that is deleted takes its dismissals with it.
CREATE TABLE alarm_dismissal (
  vdcm_id       uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  origin        text NOT NULL CHECK (origin IN ('vdcm','monitor')),
  identity_key  text NOT NULL,
  alarm_name    text NOT NULL DEFAULT '',
  dismissed_by  text NOT NULL DEFAULT '',
  dismissed_at  timestamptz NOT NULL DEFAULT now(),
  missed_polls  int NOT NULL DEFAULT 0,
  PRIMARY KEY (vdcm_id, origin, identity_key)
);

-- +goose Down
DROP TABLE IF EXISTS alarm_dismissal;
