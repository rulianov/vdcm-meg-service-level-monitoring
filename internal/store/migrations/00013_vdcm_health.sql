-- +goose Up
-- vDCM host and application health (docs/TASKS.md M3-03, M3-07).
--
-- vdcm_health_state holds the latest summary the collector built for one vDCM,
-- so that the API role can serve it from any process and a monitor restart
-- keeps what it knew. One row per vDCM; every column group has its own
-- observed-at time because the groups are refreshed by different loops (host
-- metrics every 30 s, device status every 30 s, licence and time sync hourly).
-- The host group is written at most once a minute unless an interface, bond,
-- process set or boot time changed.
--
-- tracker is the memory of the restart detection (process counts, cumulative
-- CPU time, since when each process has been running, last boot time). It is
-- stored so that a monitor restart neither misses a restart that happened
-- while it was down nor reports every process as new.
CREATE TABLE vdcm_health_state (
  vdcm_id     uuid PRIMARY KEY REFERENCES vdcm(id) ON DELETE CASCADE,
  host        jsonb,
  host_at     timestamptz,
  tracker     jsonb,
  app         jsonb,
  app_at      timestamptz,
  licence     jsonb,
  licence_at  timestamptz
);

-- What happened on a vDCM host: process restarts and stops, reboots. Rows are
-- facts with the monitor-clock time at which they were noticed (a restart
-- between two scrapes is stamped with the scrape that saw it).
CREATE TABLE vdcm_health_event (
  id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  vdcm_id  uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  at       timestamptz NOT NULL,
  kind     text NOT NULL CHECK (kind IN ('process_restart','process_stopped','reboot')),
  subject  text NOT NULL DEFAULT '',   -- the process name; empty for a reboot
  detail   jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX vdcm_health_event_vdcm_idx ON vdcm_health_event (vdcm_id, at DESC);

-- +goose Down
DROP TABLE vdcm_health_event;
DROP TABLE vdcm_health_state;
