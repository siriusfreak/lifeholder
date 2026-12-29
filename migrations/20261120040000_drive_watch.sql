-- Drive watcher (ARCHITECTURE.md §3 drive, §5.2, §9.6): one watched folder per person (the Brother
-- scanner's "From_BrotherDevice"), the Drive changes page token, and the log of imported files.
-- Both tables are connection state of one person and stay private; the documents created from the
-- files carry the visibility the person chose as default for new scans.
-- +goose Up
CREATE TABLE drive_watches (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    enabled            boolean NOT NULL DEFAULT true,
    folder_name        text NOT NULL CHECK (length(folder_name) BETWEEN 1 AND 200),
    -- Resolved from folder_name on the first sync; reset when the name changes.
    folder_id          text CHECK (folder_id ~ '^[A-Za-z0-9_-]{1,200}$'),
    -- Visibility of documents created from new files ("Новые документы и сканы": Личные | Общие).
    default_visibility text NOT NULL DEFAULT 'private' CHECK (default_visibility IN ('private', 'household')),
    -- Drive changes.list position; NULL until the first full listing of the folder ran.
    page_token         text CHECK (length(page_token) <= 500),
    -- Newest modifiedTime seen, for the listing fallback when the page token is rejected.
    modified_cursor    timestamptz,
    status             text NOT NULL DEFAULT 'pending'
                       CHECK (status IN ('pending', 'ok', 'not_connected', 'needs_reauth', 'folder_not_found', 'error')),
    last_sync_at       timestamptz,
    last_error         text CHECK (length(last_error) <= 300),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);

SELECT lh_enable_rls('drive_watches');
CREATE TRIGGER drive_watches_touch BEFORE UPDATE ON drive_watches FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The periodic fan-out selects enabled watches on the system path.
GRANT SELECT (enabled) ON drive_watches TO lifeholder_system;

-- One row per Drive file revision seen in the folder: idempotency by (file id, md5).
CREATE TABLE drive_files (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    watch_id      uuid NOT NULL REFERENCES drive_watches (id) ON DELETE CASCADE,
    drive_file_id text NOT NULL CHECK (drive_file_id ~ '^[A-Za-z0-9_-]{1,200}$'),
    md5           text NOT NULL DEFAULT '' CHECK (md5 ~ '^[0-9a-f]{0,32}$'),
    name          text NOT NULL CHECK (length(name) <= 300),
    mime_type     text NOT NULL CHECK (length(mime_type) <= 200),
    size_bytes    bigint CHECK (size_bytes >= 0),
    modified_time timestamptz,
    status        text NOT NULL CHECK (status IN ('imported', 'skipped')),
    skip_reason   text CHECK (skip_reason IN ('too_large', 'unsupported_type', 'rejected')),
    -- The document stays even when it is deleted later: the row then keeps the file from coming back.
    document_id   uuid REFERENCES documents (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, drive_file_id, md5)
);
CREATE INDEX drive_files_owner_created_idx ON drive_files (owner_id, created_at DESC, id DESC);

SELECT lh_enable_rls('drive_files');
CREATE TRIGGER drive_files_touch BEFORE UPDATE ON drive_files FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON drive_watches, drive_files TO lifeholder_app;
GRANT SELECT ON drive_watches, drive_files TO lifeholder_backup;

-- +goose Down
DROP TABLE drive_files;
DROP TABLE drive_watches;
