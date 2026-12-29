-- Messages inside mail (ARCHITECTURE.md §9.85): a mail forwarded «as attachment» carries the original
-- messages as .eml or Outlook .msg attachments; their headers, text and own attachments are parsed and
-- kept with the outer mail so the extractors (documents, workday scan, trips, classifier) see them.
--  * email_parts: one row per inner message of an email, keyed by its attachment path ("3", "3/1"),
--    strictly private to the mailbox owner like emails (CHECK visibility = 'private', owner-only RLS).
--  * email_attachments.message_path: the inner message an attachment belongs to ('' = the outer mail);
--    the unique key becomes (email_id, message_path, part_index).
--  * emails.nested_version: NestedParseVersion the stored raw mail was last parsed with (the retro job
--    mail.reparse_nested re-reads older ones that carry messages or are forwards).
--  * mail_workday_signals.part: the inner message a signal was read from ('' = the mail itself), so one
--    mail with 34 attached desk bookings yields 34 office days; unique (email_id, part).
--    reimbursed/currency: what an employer's travel expense statement says was reimbursed tax-free
--    (§3 Nr. 16 EStG), read by the tax trips register (R101).
-- +goose Up
CREATE TABLE email_parts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    email_id     uuid NOT NULL REFERENCES emails (id) ON DELETE CASCADE,
    path         text NOT NULL CHECK (path ~ '^[0-9]{1,4}(/[0-9]{1,4}){0,3}$'),
    format       text NOT NULL CHECK (format IN ('eml', 'msg')),
    from_addr    text NOT NULL DEFAULT '' CHECK (length(from_addr) <= 320),
    from_name    text NOT NULL DEFAULT '' CHECK (length(from_name) <= 300),
    subject      text NOT NULL DEFAULT '' CHECK (length(subject) <= 1000),
    sent_at      timestamptz,
    body_text    text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (email_id, path)
);
CREATE INDEX email_parts_owner_idx ON email_parts (owner_id, sent_at);
SELECT lh_enable_rls('email_parts');
CREATE TRIGGER email_parts_touch BEFORE UPDATE ON email_parts FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON email_parts TO lifeholder_app;
GRANT SELECT ON email_parts TO lifeholder_backup;

ALTER TABLE email_attachments ADD COLUMN message_path text NOT NULL DEFAULT ''
    CHECK (message_path ~ '^([0-9]{1,4}(/[0-9]{1,4}){0,3})?$');
ALTER TABLE email_attachments DROP CONSTRAINT email_attachments_email_id_part_index_key;
ALTER TABLE email_attachments ADD CONSTRAINT email_attachments_email_path_part_key UNIQUE (email_id, message_path, part_index);

ALTER TABLE emails ADD COLUMN nested_version smallint NOT NULL DEFAULT 0 CHECK (nested_version BETWEEN 0 AND 1000);

ALTER TABLE mail_workday_signals ADD COLUMN part text NOT NULL DEFAULT ''
    CHECK (part ~ '^([0-9]{1,4}(/[0-9]{1,4}){0,3})?$');
ALTER TABLE mail_workday_signals ADD COLUMN reimbursed numeric(12, 2) CHECK (reimbursed >= 0);
ALTER TABLE mail_workday_signals ADD COLUMN currency text NOT NULL DEFAULT '' CHECK (currency ~ '^([A-Z]{3})?$');
ALTER TABLE mail_workday_signals DROP CONSTRAINT mail_workday_signals_email_id_key;
ALTER TABLE mail_workday_signals ADD CONSTRAINT mail_workday_signals_email_part_key UNIQUE (email_id, part);

-- +goose Down
ALTER TABLE mail_workday_signals DROP CONSTRAINT mail_workday_signals_email_part_key;
DELETE FROM mail_workday_signals WHERE part <> '';
ALTER TABLE mail_workday_signals ADD CONSTRAINT mail_workday_signals_email_id_key UNIQUE (email_id);
ALTER TABLE mail_workday_signals DROP COLUMN currency;
ALTER TABLE mail_workday_signals DROP COLUMN reimbursed;
ALTER TABLE mail_workday_signals DROP COLUMN part;
ALTER TABLE emails DROP COLUMN nested_version;
ALTER TABLE email_attachments DROP CONSTRAINT email_attachments_email_path_part_key;
DELETE FROM email_attachments WHERE message_path <> '';
ALTER TABLE email_attachments ADD CONSTRAINT email_attachments_email_id_part_index_key UNIQUE (email_id, part_index);
ALTER TABLE email_attachments DROP COLUMN message_path;
DROP TABLE email_parts;
