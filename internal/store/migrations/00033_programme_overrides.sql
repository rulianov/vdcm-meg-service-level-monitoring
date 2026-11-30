-- +goose Up
-- Operator overrides of the programme split (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4): two new kinds next to same_service and
-- never_merge. "different_programme": the entities are separate services. "one_programme": the entities are one service. The entity_ids
-- column holds the entities as before; the engine and the Syncer read both kinds.
--
-- The two kinds also exist as "released" (`different_programme_released`, `one_programme_released`): what an engineer's DELETE leaves for
-- one engine run. The run reads it as "these entities were an operator decision a moment ago", so that the services that merge back or
-- split are forwarded (tags, masks, silences, windows follow) instead of being vetoed as two programmes of different names; the engine
-- deletes the row in the transaction that applied it. Nothing else reads it: the builder, the Syncer, the list and an older binary
-- ignore a type they do not know.
--
-- The only change is the list of allowed types. An older binary starts on this schema: it lists the rows in its fingerprint and ignores a
-- type it does not know (correlation.overrideEdges switches on the two it knows). Rolling back therefore leaves the rows in place and
-- unused; the Down below removes them only when the schema itself is taken back.
ALTER TABLE correlation_override DROP CONSTRAINT IF EXISTS correlation_override_type_check;
ALTER TABLE correlation_override ADD CONSTRAINT correlation_override_type_check
  CHECK (type IN ('same_service','never_merge','different_programme','one_programme','different_programme_released','one_programme_released'));

-- +goose Down
DELETE FROM correlation_override WHERE type IN ('different_programme','one_programme','different_programme_released','one_programme_released');
ALTER TABLE correlation_override DROP CONSTRAINT IF EXISTS correlation_override_type_check;
ALTER TABLE correlation_override ADD CONSTRAINT correlation_override_type_check CHECK (type IN ('same_service','never_merge'));
