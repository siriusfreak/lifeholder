-- Tax years, contract step (docs/adr/0006-tax-system-seam.md §4 "Uniqueness, expand/contract"; roadmap T10). A
-- rollback boundary: the previous release inserts years without a unit and relies on UNIQUE (owner_id, year).
--
--   * UNIQUE (owner_id, year) and the household index (one household-visible year per household and year) go: a
--     household may hold several units in one year (several adults who file apart, a second jurisdiction in the
--     year of a move). The engine reads the constraint's absence at its start (tax.MultiUnitEnabled).
--   * tax_unit_id is NOT NULL: a year is written with its unit (the preflight 20270204230100 found every year
--     linked). The unit's index (tax_unit_id, year), unique since T8 for linked years, is what a concurrent second
--     creation of the same year now runs into.
--   * jurisdiction loses its default 'DE', which only the previous release's inserts used; the code names it.
-- +goose Up
ALTER TABLE tax_years DROP CONSTRAINT tax_years_owner_id_year_key;
DROP INDEX tax_years_household_year_idx;
ALTER TABLE tax_years ALTER COLUMN tax_unit_id SET NOT NULL, ALTER COLUMN jurisdiction DROP DEFAULT;

-- +goose Down
-- Fails while a household or an owner holds two years of one year number (a second unit).
ALTER TABLE tax_years ALTER COLUMN jurisdiction SET DEFAULT 'DE', ALTER COLUMN tax_unit_id DROP NOT NULL;
CREATE UNIQUE INDEX tax_years_household_year_idx ON tax_years (household_id, year) WHERE visibility = 'household';
ALTER TABLE tax_years ADD CONSTRAINT tax_years_owner_id_year_key UNIQUE (owner_id, year);
