-- Paper work on documents (ARCHITECTURE.md §9.49-§9.51): password-protected PDFs, clean-up after
-- scanning (split, blank pages, rotate, merge, delete pages) and the GiroCode (EPC QR).
--
-- documents.status gains:
--   needs_password  a PDF that opens only with a password none of the owner's stored ones matched
--                   (a to-do asks for it; adding the password re-runs the extraction);
--   split / merged  the source of a split (children were made from it) or of a merge: kept and
--                   reachable, but no longer read by any module (they all read status 'extracted').
-- original_blob_key/original_sha256/original_size: the file as first received when the working file
-- was changed (decrypted, rotated, pages removed); the blob is the owner's like the row, and the
-- original's hash still deduplicates a re-delivery of the same bytes. pdf_unlocked: decrypted with
-- one of the owner's stored passwords. page_count: pages of a PDF (NULL = not counted).
-- pages_state/pages_proposal: a proposed clean-up of a scan (parts and blank pages to drop), its
-- state (proposed, accepted, dismissed; a decision is never overridden by a later detection).
-- epc/epc_checked_at: the decoded GiroCode (beneficiary, IBAN, amount, reference) and when the
-- document was looked at (NULL = not yet: the bounded backfill picks it up).
--
-- document_pdf_passwords: a member's passwords for locked PDFs (birth date, personnel number), each
-- with an optional sender match (mail address, domain or file name part). Always private
-- (CHECK): the spouse never sees them and they are never tried on the spouse's documents. The
-- secret is sealed with crypto.Sealer (purpose pdf_password, AD table|row|owner) and never leaves
-- the server.
-- +goose Up
ALTER TABLE documents DROP CONSTRAINT documents_status_check;
ALTER TABLE documents ADD CONSTRAINT documents_status_check
    CHECK (status IN ('uploaded', 'extracting', 'extracted', 'failed', 'needs_password', 'split', 'merged'));
ALTER TABLE documents
    ADD COLUMN original_blob_key uuid UNIQUE,
    ADD COLUMN original_sha256   bytea CHECK (octet_length(original_sha256) = 32),
    ADD COLUMN original_size     bigint CHECK (original_size >= 0),
    ADD COLUMN pdf_unlocked      boolean NOT NULL DEFAULT false,
    ADD COLUMN page_count        integer CHECK (page_count >= 0),
    ADD COLUMN pages_state       text CHECK (pages_state IN ('proposed', 'accepted', 'dismissed')),
    ADD COLUMN pages_proposal    jsonb CHECK (pages_proposal IS NULL OR jsonb_typeof(pages_proposal) = 'object'),
    ADD COLUMN epc               jsonb CHECK (epc IS NULL OR jsonb_typeof(epc) = 'object'),
    ADD COLUMN epc_checked_at    timestamptz,
    ADD CONSTRAINT documents_original_complete
        CHECK ((original_blob_key IS NULL) = (original_sha256 IS NULL) AND (original_blob_key IS NULL) = (original_size IS NULL));
CREATE INDEX documents_original_sha_idx ON documents (owner_id, original_sha256) WHERE original_sha256 IS NOT NULL;
-- The GiroCode backfill fans out per owner over documents not looked at yet.
CREATE INDEX documents_epc_unchecked_idx ON documents (owner_id) WHERE epc_checked_at IS NULL AND status = 'extracted';
GRANT SELECT (status, epc_checked_at) ON documents TO lifeholder_system;

CREATE TABLE document_pdf_passwords (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    label        text NOT NULL CHECK (length(btrim(label)) BETWEEN 1 AND 100),
    sender_match text CHECK (length(btrim(sender_match)) BETWEEN 2 AND 200),
    secret       text NOT NULL CHECK (secret LIKE 'v1:%'),
    used_count   integer NOT NULL DEFAULT 0 CHECK (used_count >= 0),
    last_used_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX document_pdf_passwords_owner_idx ON document_pdf_passwords (owner_id, created_at);
SELECT lh_enable_rls('document_pdf_passwords');
CREATE TRIGGER document_pdf_passwords_touch BEFORE UPDATE ON document_pdf_passwords
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON document_pdf_passwords TO lifeholder_app;
GRANT SELECT ON document_pdf_passwords TO lifeholder_backup;

-- +goose Down
DROP TABLE document_pdf_passwords;
REVOKE SELECT (status, epc_checked_at) ON documents FROM lifeholder_system;
DROP INDEX documents_epc_unchecked_idx;
DROP INDEX documents_original_sha_idx;
-- Rows in the new states fall back to the closest old one: a locked PDF failed, a split or merged
-- source stays as extracted. FORCE RLS is lifted for these updates (the migration role has no scope).
ALTER TABLE documents NO FORCE ROW LEVEL SECURITY;
UPDATE documents SET status = 'failed' WHERE status = 'needs_password';
UPDATE documents SET status = 'extracted' WHERE status IN ('split', 'merged');
ALTER TABLE documents FORCE ROW LEVEL SECURITY;
ALTER TABLE documents
    DROP CONSTRAINT documents_original_complete,
    DROP COLUMN epc_checked_at,
    DROP COLUMN epc,
    DROP COLUMN pages_proposal,
    DROP COLUMN pages_state,
    DROP COLUMN page_count,
    DROP COLUMN pdf_unlocked,
    DROP COLUMN original_size,
    DROP COLUMN original_sha256,
    DROP COLUMN original_blob_key;
ALTER TABLE documents DROP CONSTRAINT documents_status_check;
ALTER TABLE documents ADD CONSTRAINT documents_status_check
    CHECK (status IN ('uploaded', 'extracting', 'extracted', 'failed'));
