-- +goose Up
-- Receive-only inputs (docs/ARCHITECTURE.md §7.3 step 6a): a receiver that gets a service's stream but forwards
-- none of it joins the service as a member with role 'receiver'.
--
-- 1. The impact of an alarm that sits on such an input is 'receiver': the service shows it as a warning at most
--    (it neither alarms the service nor counts as an outage), like 'redundancy' for a standby leg. The three
--    CHECK constraints that list the impacts take the new value. Dropped by name when they have the default
--    names, and by looking them up otherwise, so the statement does not depend on how the baseline named them.
-- 2. service.receivers_omitted counts the receivers a service has but does not list, because it has more than the
--    cap (internal/correlation, MaxReceivers); the path shows "N more receivers not shown".
-- service_member.role is free text already; 'receiver' needs no change there.
-- +goose StatementBegin
DO $$
DECLARE r record;
BEGIN
  FOR r IN
    SELECT c.conrelid::regclass AS tbl, c.conname
    FROM pg_constraint c
    WHERE c.contype = 'c'
      AND c.conrelid IN ('alarm'::regclass, 'alarm_impact'::regclass, 'incident_service'::regclass)
      AND pg_get_constraintdef(c.oid) LIKE '%impact%'
  LOOP
    EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', r.tbl, r.conname);
  END LOOP;
END
$$;
-- +goose StatementEnd
ALTER TABLE alarm ADD CONSTRAINT alarm_impact_check CHECK (impact IN ('service','redundancy','receiver','none'));
ALTER TABLE alarm_impact ADD CONSTRAINT alarm_impact_impact_check CHECK (impact IN ('service','redundancy','receiver','none'));
ALTER TABLE incident_service ADD CONSTRAINT incident_service_impact_check CHECK (impact IN ('service','redundancy','receiver'));

ALTER TABLE service ADD COLUMN IF NOT EXISTS receivers_omitted int NOT NULL DEFAULT 0;

-- +goose Down
-- The receivers go with their role: the rows are deleted (the next correlation run of the old binary never
-- writes them) and the impact 'receiver' becomes 'redundancy', the nearest value the old constraints allow.
DELETE FROM service_member WHERE role = 'receiver';
UPDATE alarm SET impact = 'redundancy' WHERE impact = 'receiver';
UPDATE alarm_impact SET impact = 'redundancy' WHERE impact = 'receiver';
UPDATE incident_service SET impact = 'redundancy' WHERE impact = 'receiver';
ALTER TABLE service DROP COLUMN IF EXISTS receivers_omitted;
ALTER TABLE alarm DROP CONSTRAINT IF EXISTS alarm_impact_check;
ALTER TABLE alarm_impact DROP CONSTRAINT IF EXISTS alarm_impact_impact_check;
ALTER TABLE incident_service DROP CONSTRAINT IF EXISTS incident_service_impact_check;
ALTER TABLE alarm ADD CONSTRAINT alarm_impact_check CHECK (impact IN ('service','redundancy','none'));
ALTER TABLE alarm_impact ADD CONSTRAINT alarm_impact_impact_check CHECK (impact IN ('service','redundancy','none'));
ALTER TABLE incident_service ADD CONSTRAINT incident_service_impact_check CHECK (impact IN ('service','redundancy'));
