-- The language of an export archive (export_runs.lang: CSV headers, labels, the README order)
-- becomes the shape of a locale (ADR 0009 §3): which languages an archive may use is the export
-- catalogue's (internal/export, the locale registry), checked in Go. Expand only: de, en and ru
-- keep passing; the previous release writes any other value's archive in German, its default.
-- +goose Up
ALTER TABLE export_runs
    DROP CONSTRAINT export_runs_lang_check,
    ADD CONSTRAINT export_runs_lang_check CHECK (lang ~ '^[a-z]{2,3}(-[A-Z]{2})?$');

-- +goose Down
ALTER TABLE export_runs NO FORCE ROW LEVEL SECURITY;
UPDATE export_runs SET lang = 'de' WHERE lang NOT IN ('de', 'en', 'ru');
ALTER TABLE export_runs FORCE ROW LEVEL SECURITY;
ALTER TABLE export_runs
    DROP CONSTRAINT export_runs_lang_check,
    ADD CONSTRAINT export_runs_lang_check CHECK (lang IN ('de', 'en', 'ru'));
