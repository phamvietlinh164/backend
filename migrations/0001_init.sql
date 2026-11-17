-- Schema for the grid asset hierarchy.
--
-- Design notes:
--  * Enums model the supported asset types and operational statuses so invalid
--    values cannot reach the table even outside the import path.
--  * assets.parent_asset_id is a self-referencing FK. It is DEFERRABLE INITIALLY
--    DEFERRED so a single import transaction can insert parents and children in
--    any order (CSV row order is not significant).
--  * ON DELETE RESTRICT protects the tree from orphaning (deletes are out of
--    scope for this assignment, but the constraint documents intent).
--  * Indexes support the three hot paths: children lookup (parent_asset_id),
--    search by type, and case-insensitive partial search by id/name (trigram).

-- +goose Up
CREATE TYPE asset_type AS ENUM (
    'SUBSTATION',
    'TRANSFORMER',
    'LV_BOARD',
    'SWITCHBOARD',
    'SWITCHBOARD_PANEL'
);

CREATE TYPE operational_status AS ENUM (
    'IN_SERVICE',
    'MAINTENANCE',
    'OUT_OF_SERVICE'
);

CREATE TABLE assets (
    asset_id           TEXT PRIMARY KEY,
    parent_asset_id    TEXT REFERENCES assets (asset_id)
                            ON DELETE RESTRICT
                            DEFERRABLE INITIALLY DEFERRED,
    asset_type         asset_type NOT NULL,
    asset_name         TEXT NOT NULL,
    operational_status operational_status,
    voltage_kv         NUMERIC,
    rating_kva         NUMERIC CHECK (rating_kva IS NULL OR rating_kva >= 0),
    manufacturer       TEXT,
    model              TEXT,
    serial_number      TEXT,
    commissioned_date  DATE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),

    -- A substation is the only root; every other asset must have a parent.
    CONSTRAINT substation_has_no_parent CHECK (
        (asset_type = 'SUBSTATION' AND parent_asset_id IS NULL)
        OR (asset_type <> 'SUBSTATION' AND parent_asset_id IS NOT NULL)
    ),
    CONSTRAINT not_self_parent CHECK (parent_asset_id IS NULL OR parent_asset_id <> asset_id)
);

CREATE INDEX idx_assets_parent ON assets (parent_asset_id);
CREATE INDEX idx_assets_type ON assets (asset_type);

-- Trigram indexes power case-insensitive partial (ILIKE '%q%') search.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX idx_assets_name_trgm ON assets USING gin (asset_name gin_trgm_ops);
CREATE INDEX idx_assets_id_trgm ON assets USING gin (asset_id gin_trgm_ops);

-- +goose Down
DROP TABLE IF EXISTS assets;
DROP TYPE IF EXISTS operational_status;
DROP TYPE IF EXISTS asset_type;
