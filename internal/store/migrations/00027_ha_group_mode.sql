-- +goose Up
-- Operating mode of an HA pair (docs/ARCHITECTURE.md §7.4, "HA group mode").
--
-- ha_group.mode says how the two devices of a 1:1 pair work together:
--   active_standby  the backup is idle until the main fails (today's behaviour, the default);
--   active_active   both devices carry the service all the time, so "the backup leg is active" is the normal
--                   state and neither a failover nor running on the backup.
-- Only a pair (type 'pair') can be active_active; a pool always is active_standby. The default and every
-- existing group stay active_standby, so nothing changes until an operator sets the mode.
--
-- hop.ha_mode records the mode the stage had in the path version the row belongs to ('' for active_standby and
-- for versions written before this migration). The failover figures of the SLA, the timeline and the reports read
-- the hop rows, and a change of the active hop inside an active_active pair is not a failover.
ALTER TABLE ha_group ADD COLUMN mode text NOT NULL DEFAULT 'active_standby'
  CONSTRAINT ha_group_mode_check CHECK (mode IN ('active_standby','active_active'));
ALTER TABLE ha_group ADD CONSTRAINT ha_group_mode_pair_check CHECK (mode = 'active_standby' OR type = 'pair');
ALTER TABLE hop ADD COLUMN ha_mode text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE hop DROP COLUMN IF EXISTS ha_mode;
ALTER TABLE ha_group DROP CONSTRAINT IF EXISTS ha_group_mode_pair_check;
ALTER TABLE ha_group DROP COLUMN IF EXISTS mode;
