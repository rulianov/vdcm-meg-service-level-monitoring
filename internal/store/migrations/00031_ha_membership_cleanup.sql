-- +goose Up
-- Data-only clean-up of HA membership (docs/DESIGN_HA_SINGLE_PLACE.md, step 6). No column changes, no new group.
--
-- vdcm.ha_group_id and vdcm.ha_role are one fact (the device's place in a group); from this release one function
-- writes them (correlation.ApplyMembershipTx). Older releases let the two halves drift apart. This migration repairs
-- only the cases that have exactly one right answer and touches nothing else:
--
--   1. A removed device holds no place in a group. Its membership is cleared (group NULL, role standalone). The
--      group stays, with a vacancy.
--   2. A device in a group with the role 'standalone' (a half edit): in a pair whose other member is main it
--      becomes backup, and the other way round; in a pool it becomes member. A pair whose members are both
--      standalone, and a pair with a single member, are NOT touched: the monitor does not guess who is main.
--
-- Not done on purpose: no group is created for devices that only declare a role (an implicit pair such as MUX 01 /
-- MUX 02 stays implicit until an operator confirms it), no group row, id, name or mode is changed, and a row that
-- is consistent already is not written, so the group ids (ha:<id> sender identities), the notification rules, the
-- maintenance windows and the content hash of every stored path stay as they are. Running it twice changes nothing.
UPDATE vdcm SET ha_group_id = NULL, ha_role = 'standalone'
 WHERE removed_at IS NOT NULL AND ha_group_id IS NOT NULL;

UPDATE vdcm v SET ha_role = CASE p.ha_role WHEN 'main' THEN 'backup' ELSE 'main' END
  FROM ha_group g, vdcm p
 WHERE v.ha_group_id = g.id AND g.type = 'pair' AND v.removed_at IS NULL AND v.ha_role = 'standalone'
   AND p.ha_group_id = g.id AND p.id <> v.id AND p.removed_at IS NULL AND p.ha_role IN ('main', 'backup', 'spare')
   AND (SELECT count(*) FROM vdcm x WHERE x.ha_group_id = g.id AND x.removed_at IS NULL) = 2;

UPDATE vdcm v SET ha_role = 'member'
  FROM ha_group g
 WHERE v.ha_group_id = g.id AND g.type = 'pool' AND v.removed_at IS NULL AND v.ha_role = 'standalone';

-- +goose Down
-- Nothing to undo: the rows it repaired were inconsistent, and the old values are not kept.
SELECT 1;
