-- +goose Up
-- The Admin rebuild of discovery, services and paths (docs/DESIGN_REBUILD_DISCOVERY.md, internal/rebuild). One row per run.
--
-- A run is a sequence of steps; each step commits on its own, so the row is the progress the UI shows and what is left
-- after a restart: a run whose process stopped (heartbeat_at older than the staleness limit) is marked 'interrupted'
-- and is never resumed by itself. snapshot is the snapshot point taken before anything is written: every live service
-- with its members, name, anchor, identity and latest path version, kept with the run.
--
-- Additive: a new table, nothing else changes. An older binary never reads it.
CREATE TABLE rebuild_job (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  requested_by text NOT NULL,
  options      jsonb NOT NULL DEFAULT '{}'::jsonb,
  plan         jsonb NOT NULL DEFAULT '{}'::jsonb,   -- the summary of the dry run that was confirmed (digest, counts)
  state        text NOT NULL DEFAULT 'running' CHECK (state IN ('running','done','failed','interrupted')),
  steps        jsonb NOT NULL DEFAULT '[]'::jsonb,   -- [{id, label, state, detail, startedAt, finishedAt}]
  snapshot     jsonb,
  result       jsonb,
  error        text NOT NULL DEFAULT '',
  started_at   timestamptz NOT NULL DEFAULT now(),
  finished_at  timestamptz,
  heartbeat_at timestamptz NOT NULL DEFAULT now()
);
-- At most one run at a time, whatever process starts it.
CREATE UNIQUE INDEX rebuild_job_one_running ON rebuild_job ((true)) WHERE state = 'running';
CREATE INDEX rebuild_job_started_idx ON rebuild_job (started_at DESC);

-- +goose Down
DROP TABLE IF EXISTS rebuild_job;
