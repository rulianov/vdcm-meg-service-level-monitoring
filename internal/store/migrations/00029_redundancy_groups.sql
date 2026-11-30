-- +goose Up
-- Redundancy groups (docs: redundancy rebuild). A group is the set of legs a device chooses between or merges for one
-- protected owner entity. Written by discovery (and the fast state loop), read by the correlation, path, redundancy and incident
-- engines. Nothing here changes the legacy model: the legacy code never reads these tables.
CREATE TABLE redundancy_group (
  id           text PRIMARY KEY,                       -- '<owner entity uuid>:<level>'
  vdcm_id      uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  owner_entity uuid NOT NULL REFERENCES entity(id) ON DELETE CASCADE,
  level        text NOT NULL CHECK (level IN ('input_ts','input_merge','input_url','svc_alternate','out_alternate','out_merge')),
  selection    text NOT NULL CHECK (selection IN ('select','merge')),
  policy       jsonb NOT NULL DEFAULT '{}'::jsonb,
  observed_at  timestamptz NOT NULL DEFAULT now(),     -- when the legs' active flags were last read from the device
  content_hash text NOT NULL DEFAULT '',               -- hash of everything but the active flags and observed_at
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (owner_entity, level)
);
CREATE INDEX redundancy_group_vdcm_idx ON redundancy_group (vdcm_id);

CREATE TABLE redundancy_leg (
  group_id     text NOT NULL REFERENCES redundancy_group(id) ON DELETE CASCADE,
  pos          int  NOT NULL CHECK (pos >= 0),
  entity_id    uuid REFERENCES entity(id) ON DELETE CASCADE,       -- NULL only for role 'virtual'
  raw_id       text NOT NULL DEFAULT '',
  sub          text NOT NULL DEFAULT '',
  role         text NOT NULL CHECK (role IN ('main','backup','alternate','merged','virtual')),
  idx          int  NOT NULL DEFAULT 0,
  parent       int,
  alternate_id int,
  name         text NOT NULL DEFAULT '',
  active       boolean,                                -- NULL: the device does not say
  state        text NOT NULL DEFAULT '',
  programme    text NOT NULL DEFAULT '' CHECK (programme IN ('','same','other')),
  PRIMARY KEY (group_id, pos)
);
CREATE INDEX redundancy_leg_entity_idx ON redundancy_leg (entity_id);
ALTER TABLE redundancy_leg ADD CONSTRAINT redundancy_leg_entity_chk CHECK (entity_id IS NOT NULL OR role = 'virtual');

-- The state of a service's path when an incident opened and when it resolved, so that the incident shows the
-- picture it had even though health is no longer part of the stored path version.
CREATE TABLE incident_path_state (
  incident_id  uuid NOT NULL REFERENCES incident(id) ON DELETE CASCADE,
  service_id   uuid NOT NULL REFERENCES service(id) ON DELETE CASCADE,
  kind         text NOT NULL CHECK (kind IN ('open','resolved')),
  path_version int  NOT NULL,
  taken_at     timestamptz NOT NULL DEFAULT now(),
  state        jsonb NOT NULL,                         -- a path.StateSnapshot
  PRIMARY KEY (incident_id, service_id, kind)
);

-- Shadow mode: what the new model would do, next to what the legacy one did (redgroup.ShadowRecord).
CREATE TABLE redundancy_shadow (
  id         bigserial PRIMARY KEY,
  run_at     timestamptz NOT NULL DEFAULT now(),
  scope      text NOT NULL CHECK (scope IN ('membership','path','state','alarm','relation')),
  service_id uuid,
  subject    text NOT NULL DEFAULT '',
  change     text NOT NULL,
  detail     jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX redundancy_shadow_run_idx ON redundancy_shadow (run_at DESC, scope);

-- +goose Down
DROP TABLE IF EXISTS redundancy_shadow;
DROP TABLE IF EXISTS incident_path_state;
DROP TABLE IF EXISTS redundancy_leg;
DROP TABLE IF EXISTS redundancy_group;
