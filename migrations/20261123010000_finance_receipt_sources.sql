-- Receipt matching, second pass (roadmap #3): documents as a source and learnt merchant aliases.
--
-- finance_receipt_matches.source says whose verdict a row is: 'mail' (extraction_id = a
-- mail_extractions id, as before) or 'document' (extraction_id = a documents id: a Drive scan, an
-- upload, a mail attachment whose email gave no receipt). A document's verdict and its
-- evidence_links rows (document → transaction, role payment/refund) live in the DOCUMENT OWNER's
-- scope with the document's visibility; a link is household only when its booking is shared too.
-- No FK to documents (§9.7: documents → finance goes through finance's Derived hook in documents'
-- own transaction, which also drops the rows when the document is deleted).
--
-- finance_merchant_aliases: what a person taught the matcher by matching a receipt by hand to a
-- booking whose name did not look like the receipt's merchant (merchant_key = the receipt
-- merchant's alias group or words, alias = the booking name's distinctive words). Always private:
-- the merchant comes from the owner's receipt (mail is private, §9.11).
-- +goose Up
ALTER TABLE finance_receipt_matches
    ADD COLUMN source text NOT NULL DEFAULT 'mail'
        CONSTRAINT finance_receipt_matches_source_check CHECK (source IN ('mail', 'document'));
ALTER TABLE finance_receipt_matches DROP CONSTRAINT finance_receipt_matches_kind_check;
ALTER TABLE finance_receipt_matches ADD CONSTRAINT finance_receipt_matches_kind_check
    CHECK (kind IN ('receipt', 'invoice', 'order') AND (source = 'mail' OR kind IN ('receipt', 'invoice')));
CREATE INDEX finance_receipt_matches_source_idx ON finance_receipt_matches (household_id, source);

CREATE TABLE finance_merchant_aliases (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    merchant_key text NOT NULL CHECK (length(merchant_key) BETWEEN 1 AND 200),
    alias        text NOT NULL CHECK (length(alias) BETWEEN 1 AND 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, merchant_key, alias)
);

SELECT lh_enable_rls('finance_merchant_aliases');
CREATE TRIGGER finance_merchant_aliases_touch BEFORE UPDATE ON finance_merchant_aliases
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON finance_merchant_aliases TO lifeholder_app;
GRANT SELECT ON finance_merchant_aliases TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_merchant_aliases;
-- Document verdicts and links must not survive as mail ones (FORCE RLS lifted for the cleanup, as
-- in 20261122040000_calendar_workday_rules.sql).
ALTER TABLE finance_receipt_matches NO FORCE ROW LEVEL SECURITY;
ALTER TABLE evidence_links NO FORCE ROW LEVEL SECURITY;
DELETE FROM evidence_links WHERE from_kind = 'document' AND to_kind = 'transaction' AND role IN ('payment', 'refund');
DELETE FROM finance_receipt_matches WHERE source = 'document';
ALTER TABLE evidence_links FORCE ROW LEVEL SECURITY;
ALTER TABLE finance_receipt_matches FORCE ROW LEVEL SECURITY;
DROP INDEX finance_receipt_matches_source_idx;
ALTER TABLE finance_receipt_matches DROP CONSTRAINT finance_receipt_matches_kind_check;
ALTER TABLE finance_receipt_matches ADD CONSTRAINT finance_receipt_matches_kind_check
    CHECK (kind IN ('receipt', 'invoice', 'order'));
ALTER TABLE finance_receipt_matches DROP COLUMN source;
