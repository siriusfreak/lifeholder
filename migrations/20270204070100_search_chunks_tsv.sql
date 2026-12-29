-- chunks.tsv over lh_fts_config (ADR 0009 §5), expand only: the passage's language picks its
-- configuration through the language table instead of a CASE of de, ru and en, so a passage in
-- Dutch (or any language Go's index table maps) is stemmed without another schema change. For
-- the languages stored so far (chunks_lang_check allowed de, ru, en, simple) the vector is the
-- same as before, byte for byte. chunks_lang_check takes every code shape: Go stores only codes
-- with a configuration (index.ChunkLang), the previous release only de, ru, en and simple.
--
-- Two paths, chosen by the setting lifeholder.chunks_tsv of the migrating session (ADR 0011 §2):
--
--   trigger (default)  tsv becomes a plain column that keeps every stored value (DROP EXPRESSION
--                      changes the catalogue only) and a trigger computes it on every insert and
--                      on every update of lang, header, content or tsv. No rewrite, no gap. A
--                      partial index finds rows without a vector, which the search module's
--                      startup backfill fills per member (none after this migration: it is the
--                      safety net of the plain column).
--   rewrite            tsv stays a generated column, its expression replaced. Postgres rewrites
--                      the table and rebuilds every index on it, the HNSW index of the embeddings
--                      included: the one expensive migration of R2.
--
-- The default is the trigger path, decided by the wave-1 rehearsal (ADR 0009 §5): the rewrite of a
-- large chunks table (say 200,000 passages with embeddings, 2 GB) can take minutes on slow
-- storage, too close to the startup allowance in which migrations run, while the trigger path
-- changes the catalogue only. An installation that wants the generated column picks the rewrite in
-- the migration role's connection: MIGRATE_DATABASE_URL=...&options=-c%20lifeholder.chunks_tsv%3Drewrite
-- (or ALTER ROLE lifeholder_owner SET lifeholder.chunks_tsv = 'rewrite' as the superuser, reset
-- after the upgrade). The search module reads which shape the column has; both serve the previous
-- release unchanged (it never writes tsv).
-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION search_chunks_tsv(lang text, header text, content text) RETURNS tsvector
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT setweight(to_tsvector(public.lh_fts_config(lang), header), 'A') ||
           setweight(to_tsvector('simple'::regconfig, header), 'A') ||
           to_tsvector(public.lh_fts_config(lang), content) ||
           to_tsvector('simple'::regconfig, content)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION search_chunks_tsv_fill() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.tsv := public.search_chunks_tsv(NEW.lang, NEW.header, NEW.content);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    path text := COALESCE(NULLIF(current_setting('lifeholder.chunks_tsv', true), ''), 'trigger');
BEGIN
    IF path = 'rewrite' THEN
        ALTER TABLE chunks
            ALTER COLUMN tsv SET EXPRESSION AS (search_chunks_tsv(lang, header, content)),
            DROP CONSTRAINT chunks_lang_check,
            ADD CONSTRAINT chunks_lang_check CHECK (lang ~ '^([a-z]{2,3}|simple)$');
    ELSIF path = 'trigger' THEN
        ALTER TABLE chunks
            ALTER COLUMN tsv DROP EXPRESSION,
            DROP CONSTRAINT chunks_lang_check,
            ADD CONSTRAINT chunks_lang_check CHECK (lang ~ '^([a-z]{2,3}|simple)$');
        CREATE TRIGGER chunks_tsv BEFORE INSERT OR UPDATE OF lang, header, content, tsv ON chunks
            FOR EACH ROW EXECUTE FUNCTION search_chunks_tsv_fill();
        CREATE INDEX chunks_tsv_pending_idx ON chunks (owner_id) WHERE tsv IS NULL;
    ELSE
        RAISE EXCEPTION 'lifeholder.chunks_tsv is %, want rewrite or trigger', path;
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- Back to the generated column of 20261120080000 (a rewrite on either path); rows in a language
-- the old CHECK does not know are indexed unstemmed, as the old expression would have.
DROP TRIGGER IF EXISTS chunks_tsv ON chunks;
DROP INDEX IF EXISTS chunks_tsv_pending_idx;
ALTER TABLE chunks DROP CONSTRAINT chunks_lang_check;
ALTER TABLE chunks NO FORCE ROW LEVEL SECURITY;
UPDATE chunks SET lang = 'simple' WHERE lang NOT IN ('de', 'ru', 'en', 'simple');
ALTER TABLE chunks FORCE ROW LEVEL SECURITY;
ALTER TABLE chunks DROP COLUMN tsv;
ALTER TABLE chunks
    ADD COLUMN tsv tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector(CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                                        WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END, header), 'A') ||
        setweight(to_tsvector('simple'::regconfig, header), 'A') ||
        to_tsvector(CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                              WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END, content) ||
        to_tsvector('simple'::regconfig, content)
    ) STORED,
    ADD CONSTRAINT chunks_lang_check CHECK (lang IN ('de', 'ru', 'en', 'simple'));
CREATE INDEX chunks_tsv_idx ON chunks USING gin (tsv);
DROP FUNCTION search_chunks_tsv_fill();
DROP FUNCTION search_chunks_tsv(text, text, text);
