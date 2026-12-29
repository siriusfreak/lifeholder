-- Full-text search languages as data (ADR 0009 §5), expand only: lh_fts_config maps a language code
-- to its text search configuration for every built-in Snowball configuration of Postgres 18, so a
-- new search language is an entry in Go's table (internal/platform/index/lang.go, held to this
-- function and to pg_ts_config by TestLanguagesMatchPostgres), never another CASE branch.
--
-- The function is IMMUTABLE: generated columns and stored vectors are not recomputed when it
-- changes, so a code's configuration never changes once rows may carry it. Adding a code is safe:
-- no row carries one before Go's table names it (index.ChunkLang stores the others as 'simple').
-- 'et' (estonian) is new in Postgres 18; on an older server the cast fails only for that code,
-- which nothing stores.
--
-- Function bodies name public.* explicitly: pg_restore runs with an empty search_path while it
-- computes generated columns (documents.search_tsv calls documents_lang_config).
--
-- documents_lang_config becomes a wrapper with the same answers for every language the
-- extraction writes (de, ru, en, other; the e-invoice path de, other), so stored
-- documents.search_tsv stay valid. documents_query gains a variant over the household's
-- configurations; the one-argument version, which the previous release calls, keeps its answers
-- (german, russian, english).
-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION lh_fts_config(lang text) RETURNS regconfig
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT (CASE lang
        WHEN 'de' THEN 'german'     WHEN 'en' THEN 'english'    WHEN 'ru' THEN 'russian'    WHEN 'nl' THEN 'dutch'
        WHEN 'fr' THEN 'french'     WHEN 'es' THEN 'spanish'    WHEN 'it' THEN 'italian'    WHEN 'pt' THEN 'portuguese'
        WHEN 'da' THEN 'danish'     WHEN 'sv' THEN 'swedish'    WHEN 'nb' THEN 'norwegian'  WHEN 'fi' THEN 'finnish'
        WHEN 'hu' THEN 'hungarian'  WHEN 'ro' THEN 'romanian'   WHEN 'tr' THEN 'turkish'    WHEN 'et' THEN 'estonian'
        WHEN 'ar' THEN 'arabic'     WHEN 'hy' THEN 'armenian'   WHEN 'eu' THEN 'basque'     WHEN 'ca' THEN 'catalan'
        WHEN 'el' THEN 'greek'      WHEN 'hi' THEN 'hindi'      WHEN 'id' THEN 'indonesian' WHEN 'ga' THEN 'irish'
        WHEN 'lt' THEN 'lithuanian' WHEN 'ne' THEN 'nepali'     WHEN 'sr' THEN 'serbian'    WHEN 'ta' THEN 'tamil'
        WHEN 'yi' THEN 'yiddish'
        ELSE 'simple' END)::regconfig
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION documents_lang_config(lang text) RETURNS regconfig
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT public.lh_fts_config(lang)
$$;
-- +goose StatementEnd

-- The documents search query over the given configurations: the 20261121020000 function with
-- its fixed german, russian, english replaced by configs (in that order: the household's
-- languages, as Go's index.Configs orders them). A typed word is an unstemmed prefix or a stemmed
-- word of any of them, a synonym (=word) a whole word, a punctuated token a simple phrase.
-- +goose StatementBegin
CREATE FUNCTION documents_query(groups text[], configs regconfig[]) RETURNS tsquery
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
DECLARE
    g text;
    w text;
    p text;
    c regconfig;
    phrase text;
    wq tsquery;
    gq tsquery;
    q tsquery;
BEGIN
    IF groups IS NULL THEN
        RETURN NULL;
    END IF;
    FOREACH g IN ARRAY groups LOOP
        gq := NULL;
        FOREACH w IN ARRAY regexp_split_to_array(btrim(g), '\s+') LOOP
            IF w ~ '^=[[:alnum:]]+$' THEN
                w := lower(substr(w, 2));
                wq := to_tsquery('simple'::regconfig, quote_literal(w));
                FOREACH c IN ARRAY COALESCE(configs, '{}'::regconfig[]) LOOP
                    wq := wq || plainto_tsquery(c, w);
                END LOOP;
            ELSIF w ~ '^[[:alnum:]]+$' THEN
                wq := to_tsquery('simple'::regconfig, quote_literal(lower(w)) || ':*');
                FOREACH c IN ARRAY COALESCE(configs, '{}'::regconfig[]) LOOP
                    wq := wq || plainto_tsquery(c, w);
                END LOOP;
            ELSIF w ~ '^[[:alnum:]]+(\.[[:alnum:]]+)+$' THEN
                phrase := NULL;
                FOREACH p IN ARRAY string_to_array(lower(w), '.') LOOP
                    phrase := CASE WHEN phrase IS NULL THEN quote_literal(p) ELSE phrase || ' <-> ' || quote_literal(p) END;
                END LOOP;
                wq := to_tsquery('simple'::regconfig, phrase || ':*');
            ELSE
                CONTINUE;
            END IF;
            gq := CASE WHEN gq IS NULL THEN wq ELSE gq || wq END;
        END LOOP;
        CONTINUE WHEN gq IS NULL;
        q := CASE WHEN q IS NULL THEN gq ELSE q && gq END;
    END LOOP;
    RETURN q;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION documents_query(groups text[]) RETURNS tsquery
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT public.documents_query(groups, ARRAY['german', 'russian', 'english']::regconfig[])
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION documents_query(groups text[]) RETURNS tsquery
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
DECLARE
    g text;
    w text;
    p text;
    phrase text;
    wq tsquery;
    gq tsquery;
    q tsquery;
BEGIN
    IF groups IS NULL THEN
        RETURN NULL;
    END IF;
    FOREACH g IN ARRAY groups LOOP
        gq := NULL;
        FOREACH w IN ARRAY regexp_split_to_array(btrim(g), '\s+') LOOP
            IF w ~ '^=[[:alnum:]]+$' THEN
                w := lower(substr(w, 2));
                wq := to_tsquery('simple'::regconfig, quote_literal(w))
                      || plainto_tsquery('german'::regconfig, w)
                      || plainto_tsquery('russian'::regconfig, w)
                      || plainto_tsquery('english'::regconfig, w);
            ELSIF w ~ '^[[:alnum:]]+$' THEN
                wq := to_tsquery('simple'::regconfig, quote_literal(lower(w)) || ':*')
                      || plainto_tsquery('german'::regconfig, w)
                      || plainto_tsquery('russian'::regconfig, w)
                      || plainto_tsquery('english'::regconfig, w);
            ELSIF w ~ '^[[:alnum:]]+(\.[[:alnum:]]+)+$' THEN
                phrase := NULL;
                FOREACH p IN ARRAY string_to_array(lower(w), '.') LOOP
                    phrase := CASE WHEN phrase IS NULL THEN quote_literal(p) ELSE phrase || ' <-> ' || quote_literal(p) END;
                END LOOP;
                wq := to_tsquery('simple'::regconfig, phrase || ':*');
            ELSE
                CONTINUE;
            END IF;
            gq := CASE WHEN gq IS NULL THEN wq ELSE gq || wq END;
        END LOOP;
        CONTINUE WHEN gq IS NULL;
        q := CASE WHEN q IS NULL THEN gq ELSE q && gq END;
    END LOOP;
    RETURN q;
END
$$;
-- +goose StatementEnd
DROP FUNCTION documents_query(text[], regconfig[]);
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION documents_lang_config(lang text) RETURNS regconfig
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                     WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END
$$;
-- +goose StatementEnd
DROP FUNCTION lh_fts_config(text);
