-- +goose Up
-- Admin page (docs/TASKS.md M7-04, M7-08): user management and the audit-log viewer.
--
-- last_login_at lets an administrator see which accounts are unused, and
-- password_changed_at when a credential was last reset. Both stay NULL until
-- the event happens, so existing rows need no backfill.
ALTER TABLE app_user ADD COLUMN IF NOT EXISTS last_login_at timestamptz;
ALTER TABLE app_user ADD COLUMN IF NOT EXISTS password_changed_at timestamptz;

-- The audit-log viewer filters by action (and by its prefix) within a time
-- range; the baseline only indexes time and actor. Indexes on the partitioned
-- parent are created on every partition, existing and future.
CREATE INDEX IF NOT EXISTS audit_log_action_idx ON audit_log (action, at DESC);

-- +goose Down
DROP INDEX IF EXISTS audit_log_action_idx;
ALTER TABLE app_user DROP COLUMN IF EXISTS password_changed_at;
ALTER TABLE app_user DROP COLUMN IF EXISTS last_login_at;
