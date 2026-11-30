-- +goose Up
-- Device tags replace locations as the global view filter. A device carries several free-form tags (vdcm.tags,
-- text[], as before); the first-class location table and vdcm.location_id are folded into the tags and dropped.
--
-- 1. For every device, live or removed, that has a location, the location's name becomes a tag unless a tag of the
--    device already equals it (compared without regard to case and surrounding spaces). The existing spelling wins;
--    the location name is appended after the existing tags.
-- 2. Every device's tags are normalised the way the API normalises them on write: trimmed, inner white space
--    collapsed, empty tags dropped, repeats removed without regard to case (the first spelling stays, order kept).
--    The per-device and per-tag length limits (20 tags, 40 characters) are enforced when tags are written, not
--    here: nothing is truncated or dropped silently.
-- 3. The location index, the foreign key (it goes with the column) and the column vdcm.location_id are dropped,
--    then the table location.
--
-- updated_at is left alone: it is the definition's version that makes collectors restart a device's loops, and a
-- label is not part of how a device is polled.
--
-- No GIN index on vdcm.tags: the tag filters resolve to a device-id list with one scan of the vdcm table
-- (a few hundred rows at most), and matching is on lower(btrim(tag)), which a plain GIN index on the array
-- could not serve anyway.
UPDATE vdcm v SET tags = n.tags
FROM (
  SELECT d.id, coalesce((
    SELECT array_agg(k.c ORDER BY k.n)
    FROM (
      SELECT DISTINCT ON (lower(s.c)) s.c, s.n
      FROM (
        SELECT regexp_replace(btrim(x.t), '\s+', ' ', 'g') AS c, x.n
        FROM unnest(d.tags || CASE WHEN l.id IS NULL THEN '{}'::text[] ELSE ARRAY[l.name] END) WITH ORDINALITY AS x(t, n)
      ) s
      WHERE s.c <> ''
      ORDER BY lower(s.c), s.n
    ) k
  ), '{}'::text[]) AS tags
  FROM vdcm d LEFT JOIN location l ON l.id = d.location_id
) n
WHERE n.id = v.id AND v.tags IS DISTINCT FROM n.tags;

DROP INDEX IF EXISTS vdcm_location_idx;
ALTER TABLE vdcm DROP COLUMN IF EXISTS location_id;
DROP TABLE IF EXISTS location;

-- +goose Down
-- Recreates the empty location table and the nullable vdcm.location_id exactly as 00022 had them. The location
-- names that were folded into the tags stay tags: nothing is assigned back.
CREATE TABLE IF NOT EXISTS location (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS location_name_uidx ON location (lower(btrim(name)));
ALTER TABLE vdcm ADD COLUMN IF NOT EXISTS location_id uuid REFERENCES location(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS vdcm_location_idx ON vdcm (location_id) WHERE removed_at IS NULL;
