-- Household settings (ADR 0004 §4, Settings → Household): where the household lives. country
-- (ISO 3166-1 alpha-2), region (ISO 3166-2, or the country code where there is none), timezone
-- (IANA), currency (ISO 4217), locale_default (the language of a member without one of their own)
-- and the postal address (jsonb {street, postal_code, locality}, the place of the household's
-- letters).
--
-- Expand only (ADR 0011): nullable columns or columns with a constant default, no data written
-- here, so the core ledger carries no country literal. identity fills the empty columns in Go at
-- every start, in a member's scope (Service.FillSettings): HOUSEHOLD_COUNTRY / HOUSEHOLD_REGION,
-- else DE / DE-BE (an existing household with an empty country counts as DE); HOUSEHOLD_TZ, else
-- Europe/Berlin; the installation's language; SHIPMENTS_RECIPIENT_PLZ into the address. NOT NULL on
-- country and timezone is a contract step one release later. The households_update policy
-- (platform_households_users) already limits a member to their own household; that only the
-- owner role changes these settings is the service's rule, as history_start is either member's.
-- +goose Up
ALTER TABLE households
    ADD COLUMN country char(2)
        CONSTRAINT households_country_check CHECK (country ~ '^[A-Z]{2}$'),
    ADD COLUMN region text
        CONSTRAINT households_region_check CHECK (region ~ '^[A-Z]{2}(-[A-Z0-9]{1,3})?$'),
    ADD COLUMN timezone text
        CONSTRAINT households_timezone_check CHECK (length(timezone) BETWEEN 1 AND 64),
    ADD COLUMN currency char(3) NOT NULL DEFAULT 'EUR'
        CONSTRAINT households_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    ADD COLUMN locale_default text
        CONSTRAINT households_locale_default_check CHECK (locale_default ~ '^[a-z]{2,3}(-[A-Z]{2})?$'),
    ADD COLUMN address jsonb NOT NULL DEFAULT '{}'
        CONSTRAINT households_address_check CHECK (jsonb_typeof(address) = 'object');

-- +goose Down
ALTER TABLE households
    DROP COLUMN address,
    DROP COLUMN locale_default,
    DROP COLUMN currency,
    DROP COLUMN timezone,
    DROP COLUMN region,
    DROP COLUMN country;
