-- Overrides of pack catalogue entries (ADR 0004 §3): a member adds, patches or hides one entry of a
-- catalogue that people already customise (merchants, institutions, senders, keyword rules; never a
-- legal table, which the catalog package refuses in Go). One row per member, household, catalogue
-- and key; a household row applies to every member, a private one to its owner alone
-- (internal/platform/catalog: Override, Apply, Store). value holds the entry's fields under the
-- names the catalogue files use ({} for hide).
--
-- Expand only (ADR 0011): a new table with the standard policies (lh_enable_rls), no data, no
-- country literal; the previous release never reads it. Its first client is finance's merchant
-- user layer (K6).
-- +goose Up
CREATE TABLE catalog_overrides (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility IN ('private', 'household')),
    catalog      text NOT NULL CHECK (catalog ~ '^[a-z][a-z0-9_.]{1,60}$'),
    entry_key    text NOT NULL CHECK (length(entry_key) BETWEEN 1 AND 120),
    op           text NOT NULL CHECK (op IN ('add', 'patch', 'hide')),
    value        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(value) = 'object'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, catalog, entry_key, owner_id)
);
SELECT lh_enable_rls('catalog_overrides');
CREATE TRIGGER catalog_overrides_touch BEFORE UPDATE ON catalog_overrides FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON catalog_overrides TO lifeholder_app;
GRANT SELECT ON catalog_overrides TO lifeholder_backup;

-- +goose Down
DROP TABLE catalog_overrides;
