-- +goose Up
-- An engineer can say "these devices are not an HA pair" about a detected suggestion (POST /api/v1/ha-groups/suggestions/
-- {id}/dismiss). The dismissal is kept per unordered set of devices (a pair in practice), so it is stable across
-- restarts and across suggestion ids: a dismissed set is never proposed again, whatever its evidence says, until the
-- engineer restores it (DELETE /api/v1/ha-groups/suggestions/dismissed/{id}). Additive only: no existing table or
-- column changes, so an older binary starts on this schema and simply ignores the table.
--   id          the suggestion id of the set (sha1 of the sorted device ids, as correlation.suggestionID)
--   vdcm_ids    the device ids, sorted
--   members     a snapshot of {vdcmId, name} for the list (names are refreshed from the registry when it is read)
--   note        the optional reason the engineer gave
CREATE TABLE ha_suggestion_dismissal (
  id            text PRIMARY KEY,
  vdcm_ids      text[] NOT NULL,
  members       jsonb NOT NULL DEFAULT '[]',
  note          text NOT NULL DEFAULT '',
  dismissed_by  text NOT NULL DEFAULT '',
  dismissed_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS ha_suggestion_dismissal;
