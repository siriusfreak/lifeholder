-- HiBob time-off exports between their upload and the import (ARCH-V2 §2.5): POST
-- /api/calendar/sources/hibob-file/uploads keeps the file here and answers an UploadResult; the
-- RPC ImportHiBobFile reads it by id. A row is the uploader's alone (visibility is always private:
-- the export lists the person's absences) and lives for an hour: the import deletes it, a later
-- upload of the owner deletes the owner's expired ones and the daily upkeep the rest (its fan-out
-- reads expires_at). The content is sealed (app-side AES-GCM bound to the row), like the HiBob
-- feed URL.
-- +goose Up
CREATE TABLE calendar_import_uploads (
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
CREATE INDEX calendar_import_uploads_owner_idx ON calendar_import_uploads (owner_id, expires_at);

SELECT lh_enable_rls('calendar_import_uploads');
GRANT SELECT (expires_at) ON calendar_import_uploads TO lifeholder_system;

-- +goose Down
DROP TABLE calendar_import_uploads;
