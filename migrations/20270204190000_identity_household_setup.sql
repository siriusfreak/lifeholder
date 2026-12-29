-- The first-run setup (docs/adr/0004-country-packs.md §4, docs/adr/0008-household-members.md §8): on a fresh
-- installation the owner chooses its country pack, or no country pack, in a form; the process then restarts,
-- because packs are enabled only at startup.
--
--   households.setup  NULL: nobody is asked (every household from before this release, every household
--                     `lifeholder household create` writes, and a fresh installation whose operator chose the
--                     country in the configuration); 'pending': the first household of a fresh installation,
--                     written so by identity's seeding, whose owner has not chosen yet; 'pack': the owner chose
--                     the pack of the household's country; 'none': the owner chose no country pack (the next
--                     starts enable none, as LIFEHOLDER_PACKS=none would, unless LIFEHOLDER_PACKS is set).
--
-- Only identity writes it: the seeding inserts the first household with 'pending', and the setup's choice, in
-- the owner-role member's scope under the existing households_update policy (own household only), writes the
-- household's country, region, zone and currency and 'pack' or 'none' in one transaction. The service, not a
-- trigger, holds the rule that only the owner role chooses and only once.
--
-- Expand only (ADR 0011): a new nullable column; no row is written, so every existing household reads NULL and
-- never sees the form. The previous release neither reads nor writes the column: after a rollback a pending
-- setup simply waits, and the households it seeds stay NULL.
-- +goose Up
ALTER TABLE households ADD COLUMN setup text CHECK (setup IN ('pending', 'pack', 'none'));

-- +goose Down
ALTER TABLE households DROP COLUMN setup;
