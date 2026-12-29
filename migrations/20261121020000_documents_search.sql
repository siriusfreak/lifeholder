-- Documents list and search: the extraction's facts (date, total, sender, tax category) as typed,
-- generated columns so the list can filter and sort on the DOCUMENT's date and amount; a full-text
-- vector over title, file name, sender and the transcription (stemmed in the document's language
-- plus unstemmed, like chunks); a trigram label for typo-tolerant matches on title/sender/file; and
-- a duplicate key that groups one person's copies of the same receipt or invoice (the same purchase
-- mailed twice arrives as different PDF bytes, so sha256 alone cannot see it; the transcription's
-- digits keep two real purchases of one day and amount apart).
--
-- Everything is GENERATED ... STORED: the columns follow every extraction without code in the write
-- path, and adding them rewrites existing rows without an UPDATE (which FORCE ROW LEVEL SECURITY
-- would hide from the migration role anyway). RLS is unchanged: these are columns of documents.
-- +goose Up

-- YYYY-MM-DD from model output, or NULL for anything else (including impossible dates): a crafted
-- document must never make an insert fail.
-- +goose StatementBegin
CREATE FUNCTION documents_parse_date(v text) RETURNS date
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
BEGIN
    IF v IS NULL OR v !~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$' THEN
        RETURN NULL;
    END IF;
    RETURN make_date(substr(v, 1, 4)::int, substr(v, 6, 2)::int, substr(v, 9, 2)::int);
EXCEPTION WHEN others THEN
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- A decimal string as the extraction schema writes it ("54.12"), bounded to numeric(14,2).
-- +goose StatementBegin
CREATE FUNCTION documents_parse_amount(v text) RETURNS numeric
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
BEGIN
    IF v IS NULL OR v !~ '^-?[0-9]{1,12}(\.[0-9]{1,2})?$' THEN
        RETURN NULL;
    END IF;
    RETURN v::numeric(14, 2);
EXCEPTION WHEN others THEN
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- The text-search configuration of the document's language (extraction "language").
-- +goose StatementBegin
CREATE FUNCTION documents_lang_config(lang text) RETURNS regconfig
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                     WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END
$$;
-- +goose StatementEnd

-- The search query: groups ANDed together, the words of a group ORed (a typed word plus its
-- cross-language synonyms, chosen by the Go side). Three kinds of word arrive, all letters and
-- digits only and quoted again here so nothing in them can be tsquery syntax:
--   word        typed by the person: an unstemmed prefix, or through the de/ru/en stemmers;
--   =word       a synonym the Go side added: whole words only ("налог" adds "steuer", which must
--               not match "Steuernummer" on every invoice, nor "tax" every "Taxi");
--   a.b.c       a typed token with punctuation inside (20.08.2025, rewe.de, 54,12): its parts as a
--               phrase, the last one a prefix; search_tsv indexes the text split the same way.
-- +goose StatementBegin
CREATE FUNCTION documents_query(groups text[]) RETURNS tsquery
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

-- Text with every run of punctuation turned into a space, so the parts of 20.08.2025, www.rewe.de,
-- info@rewe.de or 12/345 are words of their own (the parser keeps those whole).
-- +goose StatementBegin
CREATE FUNCTION documents_split_punct(v text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT regexp_replace(COALESCE(v, ''), '[^[:alnum:][:space:]]+', ' ', 'g')
$$;
-- +goose StatementEnd

-- The digits of a transcription in order: two copies of one receipt share them (receipt number,
-- time, prices), two purchases with the same sender, day and total almost never do.
-- +goose StatementBegin
CREATE FUNCTION documents_digits(v text) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT regexp_replace(left(COALESCE(v, ''), 200000), '[^0-9]+', '', 'g')
$$;
-- +goose StatementEnd

ALTER TABLE documents
    ADD COLUMN doc_date date GENERATED ALWAYS AS (documents_parse_date(extracted->>'date')) STORED,
    ADD COLUMN total numeric(14, 2) GENERATED ALWAYS AS (documents_parse_amount(extracted->'amounts'->>'total')) STORED,
    ADD COLUMN currency text GENERATED ALWAYS AS (
        CASE WHEN extracted->'amounts'->>'currency' ~ '^[A-Z]{3}$' THEN extracted->'amounts'->>'currency' END) STORED,
    ADD COLUMN merchant text GENERATED ALWAYS AS (
        NULLIF(left(btrim(extracted->'issuer'->>'name'), 200), '')) STORED,
    ADD COLUMN tax_category text GENERATED ALWAYS AS (
        NULLIF(left(extracted->'tax_relevance'->>'category', 64), 'none')) STORED,
    -- title (the person's own name for it, or the file name) + file name + sender + the model's
    -- short title weigh most; type, tax category and summary next; the transcription last.
    ADD COLUMN search_tsv tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('simple'::regconfig,
            title || ' ' || filename || ' ' || COALESCE(extracted->'issuer'->>'name', '') || ' ' ||
            COALESCE(extracted->>'title', '')), 'A') ||
        setweight(to_tsvector(documents_lang_config(extracted->>'language'),
            title || ' ' || COALESCE(extracted->'issuer'->>'name', '') || ' ' || COALESCE(extracted->>'title', '')), 'A') ||
        setweight(to_tsvector('simple'::regconfig,
            COALESCE(doc_type, '') || ' ' || COALESCE(extracted->'tax_relevance'->>'category', '') || ' ' ||
            COALESCE(extracted->>'summary', '')), 'B') ||
        setweight(to_tsvector(documents_lang_config(extracted->>'language'), COALESCE(extracted->>'summary', '')), 'B') ||
        setweight(to_tsvector('simple'::regconfig, documents_split_punct(
            title || ' ' || filename || ' ' || COALESCE(extracted->'issuer'->>'name', ''))), 'A') ||
        to_tsvector('simple'::regconfig, left(COALESCE(extracted->>'full_text', ''), 200000)) ||
        to_tsvector('simple'::regconfig, documents_split_punct(left(extracted->>'full_text', 200000))) ||
        to_tsvector(documents_lang_config(extracted->>'language'), left(COALESCE(extracted->>'full_text', ''), 200000))
    ) STORED,
    ADD COLUMN search_label text GENERATED ALWAYS AS (
        lower(title || ' ' || COALESCE(extracted->'issuer'->>'name', '') || ' ' || filename)) STORED,
    -- One purchase: same type, sender, date, total AND the same digits in the transcription
    -- (receipt number, time, prices), so two real purchases of one day and amount stay apart.
    -- NULL (a group of its own) unless all of it is known, so nothing vague is ever merged.
    -- Grouping is always per owner.
    ADD COLUMN dup_key text GENERATED ALWAYS AS (
        CASE WHEN doc_type IS NOT NULL
              AND btrim(COALESCE(extracted->'issuer'->>'name', '')) <> ''
              AND documents_parse_date(extracted->>'date') IS NOT NULL
              AND documents_parse_amount(extracted->'amounts'->>'total') IS NOT NULL
              AND length(documents_digits(extracted->>'full_text')) >= 6
             THEN doc_type || '|' || lower(btrim(extracted->'issuer'->>'name')) || '|' ||
                  (extracted->>'date') || '|' || documents_parse_amount(extracted->'amounts'->>'total')::text || '|' ||
                  md5(documents_digits(extracted->>'full_text'))
        END) STORED;

CREATE INDEX documents_search_tsv_idx ON documents USING gin (search_tsv);
CREATE INDEX documents_search_label_idx ON documents USING gin (search_label gin_trgm_ops);
CREATE INDEX documents_household_doc_date_idx ON documents (household_id, doc_date DESC NULLS LAST);
CREATE INDEX documents_dup_idx ON documents (owner_id, dup_key) WHERE dup_key IS NOT NULL;

-- +goose Down
DROP INDEX documents_dup_idx;
DROP INDEX documents_household_doc_date_idx;
DROP INDEX documents_search_label_idx;
DROP INDEX documents_search_tsv_idx;
ALTER TABLE documents
    DROP COLUMN dup_key,
    DROP COLUMN search_label,
    DROP COLUMN search_tsv,
    DROP COLUMN tax_category,
    DROP COLUMN merchant,
    DROP COLUMN currency,
    DROP COLUMN total,
    DROP COLUMN doc_date;
DROP FUNCTION documents_query(text[]);
DROP FUNCTION documents_digits(text);
DROP FUNCTION documents_split_punct(text);
DROP FUNCTION documents_lang_config(text);
DROP FUNCTION documents_parse_amount(text);
DROP FUNCTION documents_parse_date(text);
