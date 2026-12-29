-- The language of a share link's page (share_bundles.lang) becomes the shape of a locale (ADR
-- 0009 §3): which languages a link may use is the share page catalogue's (internal/share, the
-- locale registry), checked in Go. Expand only: de, en and ru keep passing; the previous release
-- renders any other value in German, its default.
-- +goose Up
ALTER TABLE share_bundles
    DROP CONSTRAINT share_bundles_lang_check,
    ADD CONSTRAINT share_bundles_lang_check CHECK (lang ~ '^[a-z]{2,3}(-[A-Z]{2})?$');

-- +goose Down
ALTER TABLE share_bundles NO FORCE ROW LEVEL SECURITY;
UPDATE share_bundles SET lang = 'de' WHERE lang NOT IN ('de', 'en', 'ru');
ALTER TABLE share_bundles FORCE ROW LEVEL SECURITY;
ALTER TABLE share_bundles
    DROP CONSTRAINT share_bundles_lang_check,
    ADD CONSTRAINT share_bundles_lang_check CHECK (lang IN ('de', 'en', 'ru'));
