-- +goose Up
-- Splice channels (docs/REDUNDANCY_DELTAS.md section 3, WP12). A splice channel is an output service whose Processing
-- configuration has DPI (ad insertion, LPI, seamless alternates ...) or LSS enabled. It is a timed substitution of the
-- service content (Primary to Insertion and back), not a redundancy group: nothing here is read by the redundancy
-- rules. Written only by internal/splice, and only while RedundancyModel.SpliceMonitor is true.
CREATE TABLE splice_channel (
  entity_id     uuid PRIMARY KEY REFERENCES entity(id) ON DELETE CASCADE,  -- the output service
  vdcm_id       uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  mode          text NOT NULL DEFAULT '',      -- dpi.mode as the device says it ('' when only LSS is configured)
  lss_mode      text NOT NULL DEFAULT '',      -- lss.mode as the device says it
  paused        boolean NOT NULL DEFAULT false,
  splice_name   text NOT NULL DEFAULT '',      -- dpi.outputSpliceName
  state         text NOT NULL DEFAULT '' CHECK (state IN ('','primary','insertion','alternate')),  -- '' = unknown
  state_since   timestamptz,                   -- when the monitor saw the state change
  last_error    int,                           -- DpiStatus.error: the last code sent back to the ad server
  next_splice_s bigint,                        -- DpiStatus.nextSpliceInterval, seconds
  ad_servers    text[] NOT NULL DEFAULT '{}',  -- DpiStatus.adServers
  configured_at timestamptz NOT NULL DEFAULT now(),  -- when discovery last confirmed the configuration
  observed_at   timestamptz                    -- when DpiStatus was last read
);
CREATE INDEX splice_channel_vdcm_idx ON splice_channel (vdcm_id);

-- +goose Down
DROP TABLE IF EXISTS splice_channel;
