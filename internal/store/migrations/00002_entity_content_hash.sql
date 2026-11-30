-- +goose Up
-- A hash of everything discovery reads for an entity, so that an unchanged
-- inventory writes nothing (docs/TASKS.md M1-10).
ALTER TABLE entity ADD COLUMN content_hash text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE entity DROP COLUMN content_hash;
