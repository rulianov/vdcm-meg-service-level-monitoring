-- +goose Up
-- Redundancy facts of a device, read by discovery from Node/Configuration:
-- {"role":"Main","activation":"Active","peers":["10.0.0.2"],"mainPeers":[]}.
-- HA group suggestions match the peer addresses against the other registered
-- vDCMs (docs/TASKS.md M4-01). The device-level activation state itself stays
-- in node_active.
ALTER TABLE vdcm ADD COLUMN ha_info jsonb NOT NULL DEFAULT '{}';

-- A pinned or rejected link is an operator decision and survives re-runs; the
-- review queue and the link list filter on status and confidence.
CREATE INDEX link_status_idx ON link (status);
CREATE INDEX link_from_idx ON link (from_entity);

-- Derived keys (rows a correlation rule wrote, attribute "rule") are found
-- by the engine when it re-keys after a rule change.
CREATE INDEX correlation_key_derived_idx ON correlation_key (entity_id) WHERE attrs ? 'rule';

-- +goose Down
DROP INDEX correlation_key_derived_idx;
DROP INDEX link_from_idx;
DROP INDEX link_status_idx;
ALTER TABLE vdcm DROP COLUMN ha_info;
