-- +goose Up
-- Locations (where a device is) and the product type of a device (vDCM or MEG).
--
-- A location is a controlled list, not a tag: a device is in at most one place, names are unique without regard
-- to case or surrounding spaces, and the UI offers the list as a global view filter. It is a view filter and not
-- an access boundary: every role sees every location. Tags stay free-form and are not converted (a tag such as
-- "lab" is not a place); an engineer can turn a tag into a location with POST /locations/from-tag.
CREATE TABLE IF NOT EXISTS location (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS location_name_uidx ON location (lower(btrim(name)));

-- NULL = not assigned. RESTRICT: a location in use cannot be deleted by accident.
ALTER TABLE vdcm ADD COLUMN IF NOT EXISTS location_id uuid REFERENCES location(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS vdcm_location_idx ON vdcm (location_id) WHERE removed_at IS NULL;

-- The kind of device. A label only: nothing in the monitor switches on it. 'meg' is selected by hand (the
-- REST API is shared with the vDCM); node_type is what the device itself reports in discovery (nodeType), kept
-- raw for a later auto-detection and never interpreted.
ALTER TABLE vdcm ADD COLUMN IF NOT EXISTS product text NOT NULL DEFAULT 'vdcm';
ALTER TABLE vdcm DROP CONSTRAINT IF EXISTS vdcm_product_check;
ALTER TABLE vdcm ADD CONSTRAINT vdcm_product_check CHECK (product IN ('vdcm','meg'));
ALTER TABLE vdcm ADD COLUMN IF NOT EXISTS node_type text NOT NULL DEFAULT '';

-- +goose Down
-- Dropping location_id drops the assignments; the devices themselves stay.
DROP INDEX IF EXISTS vdcm_location_idx;
ALTER TABLE vdcm DROP COLUMN IF EXISTS location_id;
DROP TABLE IF EXISTS location;
ALTER TABLE vdcm DROP CONSTRAINT IF EXISTS vdcm_product_check;
ALTER TABLE vdcm DROP COLUMN IF EXISTS product;
ALTER TABLE vdcm DROP COLUMN IF EXISTS node_type;
