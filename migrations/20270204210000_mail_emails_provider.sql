-- The mailbox provider of an email (roadmap X6, ADR 0002 list 26): the Gmail API became a plugin
-- (plugins/gmail), and emails.provider names the mailbox plugin that read a row. Every row read so
-- far, and every row a release before this one writes, is Gmail's: the column defaults to 'gmail'.
-- google_accounts stays core-owned and Google-shaped (ADR 0003 §2); a second provider (IMAP) opens
-- gmail_id and account_id in its own expand/contract change.
--
-- Expand only (ADR 0011): a NOT NULL column with a constant default is a catalogue change in
-- PostgreSQL (no table rewrite); the shape check is added NOT VALID and then validated (one scan of
-- the rows, which all hold the default). Both run in the migration's one transaction, so the scan
-- still holds the ADD COLUMN's ACCESS EXCLUSIVE lock: on the reference deployment's table it takes
-- milliseconds (rehearsal wave6-x6). The previous release neither reads nor writes the column: its
-- inserts get the default.
-- +goose Up
ALTER TABLE emails ADD COLUMN provider text NOT NULL DEFAULT 'gmail';
ALTER TABLE emails ADD CONSTRAINT emails_provider_shape CHECK (provider ~ '^[a-z][a-z0-9_]*$') NOT VALID;
ALTER TABLE emails VALIDATE CONSTRAINT emails_provider_shape;

-- +goose Down
ALTER TABLE emails DROP COLUMN provider;
