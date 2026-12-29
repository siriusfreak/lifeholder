-- Full open-format export per member («Экспорт архива», ARCHITECTURE.md §9.61). A member asks for a ZIP of
-- everything they see — their own rows and, when ticked, the household's shared ones — as CSV + JSON per
-- module, their documents as a folder tree, a manifest with the schema version and a README in ru/en/de; or
-- the Steuerberater preset for one tax year. The archive is built by a job into the blob store (envelope
-- encrypted, split into parts of at most 32 MiB so no part is held in memory beyond that) and downloaded
-- through the app until it expires (7 days). Everything here is private to the member (CHECK): the spouse
-- never learns that an export was made. Mail (§9.11) is in an archive only when its mailbox owner ticked it
-- and confirmed (mail_confirmed_at).
-- +goose Up
CREATE TABLE export_runs (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id),
    household_id      uuid NOT NULL REFERENCES households (id),
    visibility        text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    preset            text NOT NULL CHECK (preset IN ('full', 'tax_advisor')),
    tax_year          integer CHECK (tax_year BETWEEN 2000 AND 2100),
    lang              text NOT NULL DEFAULT 'de' CHECK (lang IN ('de', 'en', 'ru')),
    include_household boolean NOT NULL DEFAULT true,
    include_files     boolean NOT NULL DEFAULT true,
    include_mail      boolean NOT NULL DEFAULT false,
    mail_confirmed_at timestamptz,
    status            text NOT NULL DEFAULT 'queued'
                      CHECK (status IN ('queued', 'running', 'done', 'failed', 'expired')),
    -- A content-free cause class (timeout, too_large, storage, source, interrupted); never a message.
    error_class       text CHECK (error_class IS NULL OR error_class ~ '^[a-z_]{1,40}$'),
    -- The archive's parts in order (blob keys; never sent to the client) and their plaintext sizes.
    part_keys         uuid[] NOT NULL DEFAULT '{}',
    part_sizes        bigint[] NOT NULL DEFAULT '{}',
    size_bytes        bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    table_count       integer NOT NULL DEFAULT 0 CHECK (table_count >= 0),
    row_count         integer NOT NULL DEFAULT 0 CHECK (row_count >= 0),
    file_count        integer NOT NULL DEFAULT 0 CHECK (file_count >= 0),
    skipped_count     integer NOT NULL DEFAULT 0 CHECK (skipped_count >= 0),
    downloads         integer NOT NULL DEFAULT 0 CHECK (downloads >= 0),
    last_download_at  timestamptz,
    started_at        timestamptz,
    finished_at       timestamptz,
    expires_at        timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CHECK ((preset = 'tax_advisor') = (tax_year IS NOT NULL)),
    CHECK (include_mail = (mail_confirmed_at IS NOT NULL)),
    CHECK (cardinality(part_keys) = cardinality(part_sizes)),
    CHECK (status <> 'done' OR (finished_at IS NOT NULL AND expires_at IS NOT NULL))
);
CREATE INDEX export_runs_owner_idx ON export_runs (owner_id, created_at DESC);
-- One archive in the making per member at a time.
CREATE UNIQUE INDEX export_runs_active_idx ON export_runs (owner_id) WHERE status IN ('queued', 'running');
CREATE INDEX export_runs_due_idx ON export_runs (expires_at) WHERE status = 'done';
SELECT lh_enable_rls('export_runs');
CREATE TRIGGER export_runs_touch BEFORE UPDATE ON export_runs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The hourly fan-out filters on these non-content columns only.
GRANT SELECT (status, expires_at, started_at, finished_at, created_at) ON export_runs TO lifeholder_system;
GRANT SELECT ON export_runs TO lifeholder_backup;

-- +goose Down
DROP TABLE export_runs;
