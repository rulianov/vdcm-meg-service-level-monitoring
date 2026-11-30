-- +goose Up
-- Indexes found by the load test at 10,000 services and 1.5M alarms (docs/LOAD_TEST.md).
-- The Overview activity feed reads the newest raised/cleared/flap events: 123 ms -> 0.4 ms.
CREATE INDEX IF NOT EXISTS alarm_event_feed_idx ON alarm_event (at DESC) WHERE kind IN ('raised','cleared','flap_start');
-- A service timeline reads the alarms of its entities, newest first: 499 ms -> 6 ms.
CREATE INDEX IF NOT EXISTS alarm_entity_opened_idx ON alarm (entity_id, opened_at DESC);

-- +goose Down
DROP INDEX IF EXISTS alarm_entity_opened_idx;
DROP INDEX IF EXISTS alarm_event_feed_idx;
