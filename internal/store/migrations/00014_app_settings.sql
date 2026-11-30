-- +goose Up
-- Global settings an administrator changes at run time (docs/API_SPEC.md "Settings"). One row per
-- setting; the value is JSON so that a setting can grow a field without a migration. A setting
-- without a row uses the default in code (internal/appsettings).
CREATE TABLE IF NOT EXISTS app_setting (
  key        text PRIMARY KEY,
  value      jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by text NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE IF EXISTS app_setting;
