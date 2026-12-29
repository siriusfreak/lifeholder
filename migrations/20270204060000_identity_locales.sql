-- Locales as BCP 47 strings (ADR 0009 §1, §3) and the household's content languages.
--
-- users.locale: the closed pair ('ru', 'en') becomes the shape of a locale (a language and an
-- optional country, "nl-BE"); which locales a member may choose is the locale registry's
-- (internal/platform/i18n), checked in Go. Expand only (ADR 0011): every value the previous
-- release wrote keeps passing, and the previous release reads any other value as en.
--
-- households.content_languages: the languages the household's records are written in, which
-- drive full-text search, query expansion and the language enums of extraction schemas. NULL is
-- the default, computed when read: the pack's languages, the members' languages, en. Existing
-- households are filled once, here, with today's fixed set (search ORs German, English and
-- Russian), so an upgrade never narrows search; a household created later starts at NULL. The
-- table is a few rows: FORCE ROW LEVEL SECURITY is lifted for the fill (ADR 0011 §2, as in
-- 20261122040000_calendar_workday_rules.sql). The previous release ignores the column.
-- +goose Up
ALTER TABLE users
    DROP CONSTRAINT users_locale_check,
    ADD CONSTRAINT users_locale_check CHECK (locale ~ '^[a-z]{2,3}(-[A-Z]{2})?$');

ALTER TABLE households
    ADD COLUMN content_languages text[]
        -- 1 to 16 language codes: joined by commas they have the shape, and split again they are as
        -- many (so no element holds a comma, and none is NULL, which array_to_string drops).
        CONSTRAINT households_content_languages_check CHECK (
            array_ndims(content_languages) = 1
            AND cardinality(content_languages) BETWEEN 1 AND 16
            AND array_to_string(content_languages, ',') ~ '^[a-z]{2,3}(,[a-z]{2,3})*$'
            AND cardinality(string_to_array(array_to_string(content_languages, ','), ','))
                = cardinality(content_languages));

ALTER TABLE households NO FORCE ROW LEVEL SECURITY;
UPDATE households SET content_languages = ARRAY['de', 'en', 'ru'] WHERE content_languages IS NULL;
ALTER TABLE households FORCE ROW LEVEL SECURITY;

-- +goose Down
ALTER TABLE households DROP COLUMN content_languages;
-- A member who chose another locale goes back to the default before the pair returns.
ALTER TABLE users NO FORCE ROW LEVEL SECURITY;
UPDATE users SET locale = 'en' WHERE locale NOT IN ('ru', 'en');
ALTER TABLE users FORCE ROW LEVEL SECURITY;
ALTER TABLE users
    DROP CONSTRAINT users_locale_check,
    ADD CONSTRAINT users_locale_check CHECK (locale IN ('ru', 'en'));
