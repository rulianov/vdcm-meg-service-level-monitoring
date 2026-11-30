-- +goose Up
-- Consecutive open-set polls in which a live vDCM alarm was absent. Two in a
-- row clear the alarm with clear_inferred (docs/ARCHITECTURE.md §8.1).
ALTER TABLE alarm ADD COLUMN missed_polls int NOT NULL DEFAULT 0;
-- Device time of the last raise or clear message that touched the alarm.
ALTER TABLE alarm ADD COLUMN device_time text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE alarm DROP COLUMN device_time;
ALTER TABLE alarm DROP COLUMN missed_polls;
