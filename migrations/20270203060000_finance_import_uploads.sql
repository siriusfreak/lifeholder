-- Statement files between their upload and the import (ARCH-V2 §2.5): POST
-- /api/finance/imports/uploads keeps the file here and answers an UploadResult; the RPCs
-- PreviewImport and CommitImport read it by id. A row is the uploader's alone (visibility is
-- always private) and lives for an hour: CommitImport deletes it, a later upload of the owner
-- deletes the owner's expired ones and the daily upkeep the rest. The content is sealed
-- (app-side AES-GCM bound to the row), like the bank secrets.
-- +goose Up
CREATE TABLE finance_import_uploads (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    filename     text NOT NULL CHECK (length(filename) <= 255),
    size         bigint NOT NULL CHECK (size > 0),
    sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    sealed_data  text NOT NULL,
    expires_at   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finance_import_uploads_owner_idx ON finance_import_uploads (owner_id, expires_at);

SELECT lh_enable_rls('finance_import_uploads');

-- +goose Down
DROP TABLE finance_import_uploads;
