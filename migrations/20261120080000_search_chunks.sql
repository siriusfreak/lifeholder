-- Search index (ARCHITECTURE.md §3 search, §9.1, §9.11): one row per searchable passage of a record,
-- written by the search module from the owning module's index.Chunker. A chunk carries its source
-- row's owner, household and visibility, so the standard RLS gives search exactly the visibility of
-- the record; a visibility change or a delete of the record updates or removes its chunks in the
-- same transaction (documents) or on the record's next event (everything else).
-- +goose Up
CREATE TABLE chunks (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subject_kind text NOT NULL CHECK (subject_kind ~ '^[a-z][a-z0-9_]*$'),
    subject_id   uuid NOT NULL,
    ordinal      integer NOT NULL CHECK (ordinal >= 0),
    lang         text NOT NULL DEFAULT 'simple' CHECK (lang IN ('de', 'ru', 'en', 'simple')),
    header       text NOT NULL DEFAULT '',
    content      text NOT NULL,
    -- sha256 of header + content: an unchanged passage keeps its embedding on re-index.
    content_hash bytea NOT NULL CHECK (octet_length(content_hash) = 32),
    occurred_at  timestamptz,
    embedding    halfvec(1024),
    -- The vector space the embedding belongs to; NULL = still to embed. A model change makes every
    -- row pending again instead of mixing spaces.
    embed_model  text,
    -- Stemmed in the passage's language plus unstemmed ('simple'), so a query matches whatever
    -- language it is typed in; the header (who, what, when) weighs more than the body.
    tsv          tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector(CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                                        WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END, header), 'A') ||
        setweight(to_tsvector('simple'::regconfig, header), 'A') ||
        to_tsvector(CASE lang WHEN 'de' THEN 'german'::regconfig WHEN 'ru' THEN 'russian'::regconfig
                              WHEN 'en' THEN 'english'::regconfig ELSE 'simple'::regconfig END, content) ||
        to_tsvector('simple'::regconfig, content)
    ) STORED,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (subject_kind, subject_id, ordinal),
    -- §9.11: mail chunks are always private to the mailbox owner.
    CONSTRAINT chunks_mail_private CHECK (subject_kind !~ '^(email|mail)' OR visibility = 'private'),
    CONSTRAINT chunks_embedding_model CHECK ((embedding IS NULL) = (embed_model IS NULL))
);
CREATE INDEX chunks_tsv_idx ON chunks USING gin (tsv);
CREATE INDEX chunks_embedding_idx ON chunks USING hnsw (embedding halfvec_cosine_ops) WITH (m = 16, ef_construction = 64);
CREATE INDEX chunks_subject_idx ON chunks (subject_kind, subject_id);
CREATE INDEX chunks_pending_idx ON chunks (owner_id) WHERE embed_model IS NULL;

SELECT lh_enable_rls('chunks');
CREATE TRIGGER chunks_touch BEFORE UPDATE ON chunks FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON chunks TO lifeholder_app;
GRANT SELECT ON chunks TO lifeholder_backup;

-- +goose Down
DROP TABLE chunks;
