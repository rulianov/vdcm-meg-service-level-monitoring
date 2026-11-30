-- +goose Up
-- Service and vDCM health history and the SLA roll-up (docs/TASKS.md M3-08,
-- M5-06, M6-10).
--
-- The history itself is the baseline table state_interval, which the health
-- updater has always written. This migration adds what makes it usable for
-- availability: the alarm behind a transition, the periods in which the
-- monitor was actually watching, and the roll-up columns and tables.

-- The alarm that put the subject in WARNING or ALARM when the interval began,
-- if one is known (cause_incident_id already exists for the incident).
ALTER TABLE state_interval ADD COLUMN IF NOT EXISTS cause_alarm_id uuid;

-- Coverage: time ranges in which the engine was computing health. State
-- intervals stay open while the monitor is down, so without this a stopped
-- monitor would look like a perfectly healthy service. Availability is only
-- ever computed over covered time; the rest is reported as "unmonitored".
-- There is no backfill: coverage, and so availability, starts at the first
-- heartbeat after this migration.
CREATE TABLE IF NOT EXISTS sla_coverage (
  id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  from_at timestamptz NOT NULL,
  to_at   timestamptz NOT NULL,
  CHECK (to_at >= from_at)
);
CREATE INDEX IF NOT EXISTS sla_coverage_to_idx ON sla_coverage (to_at);

-- Daily roll-up per service. seconds_* are exact whole seconds of UTC days.
-- outages counts the outages that started on the day; restored_count and
-- restored_s count the outages that ended on the day and their full length,
-- so that mean time to restore is the sum over days (mttr_s = restored_s /
-- restored_count, kept for readers that only want the day's figure).
-- availability is the default policy (maintenance excluded, unknown
-- excluded); reports recompute it from the seconds when asked otherwise.
ALTER TABLE kpi_daily ADD COLUMN IF NOT EXISTS seconds_unmonitored int NOT NULL DEFAULT 0;
ALTER TABLE kpi_daily ADD COLUMN IF NOT EXISTS restored_count int NOT NULL DEFAULT 0;
ALTER TABLE kpi_daily ADD COLUMN IF NOT EXISTS restored_s bigint NOT NULL DEFAULT 0;
ALTER TABLE kpi_daily ADD COLUMN IF NOT EXISTS computed_at timestamptz NOT NULL DEFAULT now();

-- The same for vDCMs (kpi_daily has a foreign key to service).
CREATE TABLE IF NOT EXISTS kpi_vdcm_daily (
  vdcm_id     uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  day         date NOT NULL,
  seconds_ok          int NOT NULL DEFAULT 0,
  seconds_warning     int NOT NULL DEFAULT 0,
  seconds_alarm       int NOT NULL DEFAULT 0,
  seconds_unknown     int NOT NULL DEFAULT 0,
  seconds_maintenance int NOT NULL DEFAULT 0,
  seconds_unmonitored int NOT NULL DEFAULT 0,
  availability        double precision,
  outages             int NOT NULL DEFAULT 0,
  longest_outage_s    int NOT NULL DEFAULT 0,
  restored_count      int NOT NULL DEFAULT 0,
  restored_s          bigint NOT NULL DEFAULT 0,
  mttr_s              int,
  computed_at         timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (vdcm_id, day)
);

-- +goose Down
DROP TABLE IF EXISTS kpi_vdcm_daily;
ALTER TABLE kpi_daily DROP COLUMN IF EXISTS computed_at;
ALTER TABLE kpi_daily DROP COLUMN IF EXISTS restored_s;
ALTER TABLE kpi_daily DROP COLUMN IF EXISTS restored_count;
ALTER TABLE kpi_daily DROP COLUMN IF EXISTS seconds_unmonitored;
DROP TABLE IF EXISTS sla_coverage;
ALTER TABLE state_interval DROP COLUMN IF EXISTS cause_alarm_id;
