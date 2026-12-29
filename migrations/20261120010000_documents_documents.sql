-- Documents: scans and uploads with their extraction (ARCHITECTURE.md §3 documents, §9.1, §9.5).
-- The file itself is a blob under a random key; it is served only through the documents API after
-- this row was read under RLS, so the row's visibility is the file's visibility.
-- +goose Up
CREATE TABLE documents (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    blob_key            uuid NOT NULL UNIQUE,
    sha256              bytea NOT NULL CHECK (octet_length(sha256) = 32),
    mime_type           text NOT NULL,
    size_bytes          bigint NOT NULL CHECK (size_bytes >= 0),
    filename            text NOT NULL DEFAULT '',
    title               text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    source              text NOT NULL CHECK (source IN ('upload', 'gmail', 'drive', 'broker')),
    -- Opaque id in the source system (Drive file id, Gmail message/attachment id) for idempotent ingest.
    source_ref          text,
    status              text NOT NULL DEFAULT 'uploaded'
                        CHECK (status IN ('uploaded', 'extracting', 'extracted', 'failed')),
    doc_type            text,
    extracted           jsonb CHECK (extracted IS NULL OR jsonb_typeof(extracted) = 'object'),
    extraction_provider text,
    extraction_model    text,
    extracted_at        timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    -- The same bytes uploaded twice by one person are one document; the spouse may hold their own copy.
    UNIQUE (owner_id, sha256)
);
CREATE UNIQUE INDEX documents_source_ref_idx ON documents (owner_id, source, source_ref) WHERE source_ref IS NOT NULL;
CREATE INDEX documents_household_created_idx ON documents (household_id, created_at DESC, id DESC);

SELECT lh_enable_rls('documents');
CREATE TRIGGER documents_touch BEFORE UPDATE ON documents FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON documents TO lifeholder_app;
GRANT SELECT ON documents TO lifeholder_backup;

-- +goose Down
DROP TABLE documents;
