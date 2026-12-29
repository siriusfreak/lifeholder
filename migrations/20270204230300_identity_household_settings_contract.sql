-- Household settings, contract step (docs/adr/0004-country-packs.md §4; roadmap T10, wave 0's K2 named it). A
-- rollback boundary: households.country and timezone are NOT NULL. The preflight (20270204230100) found every
-- household filled; identity writes both when it creates a household (the first household of a fresh installation
-- with the installation's defaults, which the first-run setup may change; `lifeholder household create` with the
-- given country and the installation's zone when none is given). No default: the core ledger names no country.
-- +goose Up
ALTER TABLE households ALTER COLUMN country SET NOT NULL, ALTER COLUMN timezone SET NOT NULL;

-- +goose Down
ALTER TABLE households ALTER COLUMN country DROP NOT NULL, ALTER COLUMN timezone DROP NOT NULL;
