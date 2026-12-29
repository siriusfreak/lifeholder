-- Tax system seam, phase A (docs/adr/0006-tax-system-seam.md §2, §7): a tax year names the jurisdiction whose tax
-- system computes it, keeps that system's settings as a JSON object, and records the parameter set its last
-- evaluation used. Expand only (ADR 0011): no data is rewritten, and the previous release, which inserts years without
-- a jurisdiction and never reads the new columns, keeps working. DEFAULT 'DE' is that compatibility default; this
-- release always writes the jurisdiction itself, and the contract release drops the default. The German assessment
-- and with_advisor columns stay; the German settings codec reads and writes them, so settings stays '{}' for German
-- years.
-- +goose Up
ALTER TABLE tax_years
    ADD COLUMN jurisdiction   text  NOT NULL DEFAULT 'DE' CHECK (jurisdiction ~ '^[A-Z]{2}$'),
    ADD COLUMN settings       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object'),
    ADD COLUMN params_version text  CHECK (length(params_version) <= 40),
    ADD COLUMN params_state   text  CHECK (params_state IN ('proposal', 'provisional', 'final'));

-- +goose Down
ALTER TABLE tax_years
    DROP COLUMN params_state,
    DROP COLUMN params_version,
    DROP COLUMN settings,
    DROP COLUMN jurisdiction;
