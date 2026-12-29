-- How a person claims the commute of a year (ARCHITECTURE.md §9.86, R010): 'auto' lets the year's actual
-- public-transport pass costs replace the Entfernungspauschale when higher (§9 Abs. 2 S. 2 EStG);
-- 'pauschale' claims the Entfernungspauschale only (office days × km), never the pass costs.
-- +goose Up
ALTER TABLE tax_persons ADD COLUMN commute_mode text NOT NULL DEFAULT 'auto'
    CHECK (commute_mode IN ('auto', 'pauschale'));

-- +goose Down
ALTER TABLE tax_persons DROP COLUMN commute_mode;
