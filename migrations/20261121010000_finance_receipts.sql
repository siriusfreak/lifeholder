-- Receipts, invoices and orders from mail ↔ bank transactions, and names for nameless bookings.
--
-- transactions.display_name is what the UI, search and categorisation call the other side of a
-- booking. counterparty stays the bank's raw text; for a booking without one (card payments and
-- direct debits often arrive nameless) the name is derived: a name other bookings to the same IBAN
-- carry, the Enable Banking creditor/debtor fields, or the bank's transaction code text plus the
-- masked IBAN. display_name_source says which. Existing rows are filled by the owner-scoped upkeep
-- job (FORCE ROW LEVEL SECURITY hides them from the migration role), new rows at ingest.
--
-- finance_receipt_matches holds the matcher's verdict per mail extraction (receipt, invoice, order):
-- matched / unmatched (+ probable reason and candidates) / paid otherwise / awaiting payment. The
-- links themselves are evidence_links rows mail_extraction → transaction (role payment or refund).
-- Both live in the EXTRACTION OWNER's scope with the extraction's visibility: a private receipt's
-- verdict and links are invisible to the spouse, even when the transaction is on a shared account.
-- extraction_id has no FK (mail_extractions is another module's table, §9.7); mail calls finance's
-- hook in the same transaction when an extraction is shared or unshared.
-- +goose Up
ALTER TABLE transactions
    ADD COLUMN display_name text NOT NULL DEFAULT '' CONSTRAINT transactions_display_name_check CHECK (length(display_name) <= 200),
    ADD COLUMN display_name_source text CONSTRAINT transactions_display_name_source_check
        CHECK (display_name_source IN ('counterparty', 'iban', 'party', 'code'));

-- The spouse may categorise a shared booking but not rename it: the derived name joins the
-- owner-only columns of the co-owner guard.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_transactions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.account_id, NEW.import_id, NEW.booking_date, NEW.value_date, NEW.amount, NEW.currency, NEW.counterparty,
        NEW.counterparty_iban, NEW.creditor_id, NEW.mandate_ref, NEW.end_to_end_id, NEW.purpose, NEW.bank_tx_code,
        NEW.mcc, NEW.source, NEW.source_tx_id, NEW.dedupe_hash, NEW.raw, NEW.merchant_key, NEW.merchant_name,
        NEW.is_transfer, NEW.embedding, NEW.display_name, NEW.display_name_source
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding, OLD.display_name, OLD.display_name_source
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE INDEX transactions_counterparty_iban_idx ON transactions (household_id, counterparty_iban)
    WHERE counterparty_iban IS NOT NULL;

CREATE TABLE finance_receipt_matches (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    -- Always the extraction's visibility (kept in step by finance's hook in mail's share use case).
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    extraction_id uuid NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('receipt', 'invoice', 'order')),
    status        text NOT NULL CHECK (status IN ('matched', 'unmatched', 'paid_other', 'awaiting')),
    -- Set by a person (manual match, paid otherwise, unlink): the matcher leaves the row alone.
    manual        boolean NOT NULL DEFAULT false,
    paid_method   text CHECK (paid_method IN ('cash', 'card', 'other')),
    reason        text CHECK (reason ~ '^[a-z_]{1,40}$'),
    confidence    numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    -- Transactions that fit by amount and date but not clearly enough: [{"id": uuid, "confidence": n}].
    candidates    jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(candidates) = 'array'),
    due_on        date,
    checked_at    timestamptz NOT NULL DEFAULT now(),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'paid_other') = (paid_method IS NOT NULL)),
    UNIQUE (owner_id, extraction_id)
);
CREATE INDEX finance_receipt_matches_household_idx ON finance_receipt_matches (household_id, status);

SELECT lh_enable_rls('finance_receipt_matches');
CREATE TRIGGER finance_receipt_matches_touch BEFORE UPDATE ON finance_receipt_matches
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON finance_receipt_matches TO lifeholder_app;
GRANT SELECT ON finance_receipt_matches TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_receipt_matches;
DROP INDEX transactions_counterparty_iban_idx;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_transactions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.account_id, NEW.import_id, NEW.booking_date, NEW.value_date, NEW.amount, NEW.currency, NEW.counterparty,
        NEW.counterparty_iban, NEW.creditor_id, NEW.mandate_ref, NEW.end_to_end_id, NEW.purpose, NEW.bank_tx_code,
        NEW.mcc, NEW.source, NEW.source_tx_id, NEW.dedupe_hash, NEW.raw, NEW.merchant_key, NEW.merchant_name,
        NEW.is_transfer, NEW.embedding
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
ALTER TABLE transactions DROP COLUMN display_name_source, DROP COLUMN display_name;
