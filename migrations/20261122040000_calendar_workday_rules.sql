-- Calendar (ARCHITECTURE.md §9.10, roadmap #5 / T03): per-person classification rules and a filled
-- workday log.
--  * calendar_settings gets the office address (an event at that address is an office day) and the
--    "no other workplace" flag (§4 Abs. 5 Satz 1 Nr. 6c Satz 3 EStG: the Homeoffice-Tagespauschale
--    also on days with a trip to the office when no other workplace is permanently available).
--  * workday_log now holds every classified weekday, not only the person's corrections: rows with
--    source 'user' are corrections and win; rows with source 'calendar' / 'rule' / 'default' are what
--    the classifier derived from the calendar and are rewritten after every sync and settings change.
--    conflict marks a day with both a trip (office or business trip) and home office (T03);
--    home_office says whether the day earns the Homeoffice-Tagespauschale.
-- Everything stays private to its owner (existing RLS on both tables).
-- +goose Up
ALTER TABLE calendar_settings
    ADD COLUMN office_address     text NOT NULL DEFAULT '' CHECK (length(office_address) <= 300),
    ADD COLUMN no_other_workplace boolean NOT NULL DEFAULT false;

ALTER TABLE workday_log
    ADD COLUMN source      text NOT NULL DEFAULT 'user' CHECK (source IN ('user', 'calendar', 'rule', 'default')),
    ADD COLUMN reason      text NOT NULL DEFAULT '' CHECK (length(reason) <= 200),
    ADD COLUMN conflict    text CHECK (conflict IN ('office_and_home_office', 'trip_and_home_office')),
    ADD COLUMN home_office boolean NOT NULL DEFAULT false;
-- Existing rows are corrections; their Tagespauschale follows the kind. FORCE RLS hides every row from
-- the migrating owner, so it is lifted for the backfill (as in 20261121060000_invest_multi_ibkr.sql).
ALTER TABLE workday_log NO FORCE ROW LEVEL SECURITY;
UPDATE workday_log SET home_office = (kind = 'home_office');
ALTER TABLE workday_log FORCE ROW LEVEL SECURITY;
CREATE INDEX workday_log_owner_source_idx ON workday_log (owner_id, source, day);

-- +goose Down
-- Derived rows must not survive as corrections (RLS lifted for the cleanup as above).
ALTER TABLE workday_log NO FORCE ROW LEVEL SECURITY;
DELETE FROM workday_log WHERE source <> 'user';
ALTER TABLE workday_log FORCE ROW LEVEL SECURITY;
DROP INDEX workday_log_owner_source_idx;
ALTER TABLE workday_log DROP COLUMN home_office, DROP COLUMN conflict, DROP COLUMN reason, DROP COLUMN source;
ALTER TABLE calendar_settings DROP COLUMN no_other_workplace, DROP COLUMN office_address;
