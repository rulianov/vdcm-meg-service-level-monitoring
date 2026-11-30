-- +goose Up
-- The identity of a service is kept on the service (docs/DESIGN_PROGRAMME_LEVEL.md sections 6 and 8, P5): what its anchor and name are
-- based on (basis: sync_id, channel_id, name, generic_name or anchor) and how far that can be trusted (confidence 0..1, with the reason in
-- words). The correlation engine writes them when it applies a run, and only when they changed, so a settled installation writes nothing.
-- The list of services reads them (the Identity column and the filter "identity: unreliable") instead of computing them.
--
-- Additive and nullable: no default, no index, no constraint, no existing column changes. A row the engine has not written yet has NULLs
-- and reads as "not assessed". An older binary starts on this schema (its statements name their columns; the new ones stay NULL) and
-- never touches them.
ALTER TABLE service ADD COLUMN IF NOT EXISTS identity_basis      text;
ALTER TABLE service ADD COLUMN IF NOT EXISTS identity_confidence real;
ALTER TABLE service ADD COLUMN IF NOT EXISTS identity_reason     text;

-- +goose Down
ALTER TABLE service DROP COLUMN IF EXISTS identity_reason;
ALTER TABLE service DROP COLUMN IF EXISTS identity_confidence;
ALTER TABLE service DROP COLUMN IF EXISTS identity_basis;
