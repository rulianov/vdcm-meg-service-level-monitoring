-- +goose Up
-- A "one programme" override can name the service it makes (docs/API_SPEC.md section 3.6, docs/DESIGN_PROGRAMME_LEVEL.md section 8.3). The name is a
-- property of the override, not of a service row: the Syncer and the correlation engine both read it and give the service that holds the override's
-- entities exactly that name, so that it survives every later sync and the Admin rebuild (which keeps the overrides). NULL: the automatic name.
--
-- Additive: one nullable column. An older binary does not select it and ignores it; rolling back leaves the names in place and unused.
ALTER TABLE correlation_override ADD COLUMN IF NOT EXISTS service_name text;
ALTER TABLE correlation_override ADD CONSTRAINT correlation_override_service_name_check
  CHECK (service_name IS NULL OR (
    type IN ('one_programme','one_programme_released')
    AND service_name = btrim(service_name)
    AND char_length(service_name) BETWEEN 1 AND 120));

-- +goose Down
ALTER TABLE correlation_override DROP CONSTRAINT IF EXISTS correlation_override_service_name_check;
ALTER TABLE correlation_override DROP COLUMN IF EXISTS service_name;
