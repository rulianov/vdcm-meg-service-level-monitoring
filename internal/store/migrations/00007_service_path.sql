-- +goose Up
-- Service paths (docs/TASKS.md M4-06). service_path and hop come from the
-- baseline; this migration adds what versioning needs.
--
-- content_hash is the SHA-256 of the canonical graph. A recomputation whose
-- hash equals the latest version's writes nothing, so a version exists only
-- when the path really changed (no churn), and ?at= reads see real history.
ALTER TABLE service_path ADD COLUMN content_hash text NOT NULL DEFAULT '';

-- "The version valid at time t" is the newest one computed at or before t.
CREATE INDEX service_path_computed_idx ON service_path (service_id, computed_at DESC);

-- A vDCM can sit at two stages of one service (a stream that leaves a device
-- and comes back), so the stage belongs in the key.
ALTER TABLE hop DROP CONSTRAINT hop_pkey;
ALTER TABLE hop ADD PRIMARY KEY (service_id, path_version, stage, vdcm_id, leg);

-- +goose Down
DELETE FROM hop h USING hop h2
 WHERE h.service_id = h2.service_id AND h.path_version = h2.path_version
   AND h.vdcm_id = h2.vdcm_id AND h.leg = h2.leg AND h.stage > h2.stage;
ALTER TABLE hop DROP CONSTRAINT hop_pkey;
ALTER TABLE hop ADD PRIMARY KEY (service_id, path_version, vdcm_id, leg);
DROP INDEX service_path_computed_idx;
ALTER TABLE service_path DROP COLUMN content_hash;
