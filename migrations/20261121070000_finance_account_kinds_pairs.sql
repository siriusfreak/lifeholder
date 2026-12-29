-- Account kinds and cross-account de-duplication (PayPal, credit cards, Klarna, Vivid).
--
-- accounts.kind says what an account is: checking, savings, card (credit card: purchases are the
-- spending, the monthly settlement from the checking account is not), wallet (PayPal) or bnpl
-- (Klarna). It is guessed from the Enable Banking account details (cash_account_type CACC/CARD/...,
-- kept in provider_type), the bank and the product name; kind_manual = a person set it and the
-- guess leaves it alone. Existing accounts are guessed by the owner-scoped upkeep job (FORCE ROW
-- LEVEL SECURITY hides them from the migration role).
--
-- finance_tx_pairs links two bookings that are one movement of money between the household's own
-- accounts: a transfer (Sparkasse → Vivid), a card settlement (Sparkasse debit ↔ the card
-- account's payment), a wallet funding (Sparkasse debit ↔ PayPal/Klarna credit) or a wallet
-- purchase (the Sparkasse debit «PayPal … Ihr Einkauf bei REWE» ↔ the PayPal booking of the same
-- purchase, which carries the merchant). a_tx_id is the side that leaves (or the bank debit), b_tx_id
-- the other. Both sides of a transfer, settlement or funding count as transfers.internal; of a
-- wallet purchase only a (the purchase is counted once, on the wallet side).
--
-- A pair is made in one member's scope and only between bookings that member owns (private pair)
-- or between two shared bookings (household pair). A shared booking may pair with the owner's
-- private one only in the owner's scope; the pair is private then, so the spouse never learns the
-- private account (the shared row only shows it is a transfer, as an IBAN transfer already does).
-- Each booking is in at most one pair, except a BNPL purchase repaid in instalments (the b side of
-- one wallet_purchase pair per instalment).
--
-- transactions.pre_pair keeps the categorisation a booking had before the pairing (or an
-- «this is a transfer» override) made it transfers.internal, so un-pairing restores it.
-- transactions.pair_override is the owner's decision: internal (always a transfer between own
-- accounts) or spending (never paired, counts as spending).
-- +goose Up
ALTER TABLE accounts
    ADD COLUMN kind text NOT NULL DEFAULT 'checking'
        CONSTRAINT accounts_kind_check CHECK (kind IN ('checking', 'savings', 'card', 'wallet', 'bnpl', 'other')),
    ADD COLUMN kind_manual boolean NOT NULL DEFAULT false,
    ADD COLUMN provider_type text CONSTRAINT accounts_provider_type_check CHECK (provider_type ~ '^[A-Z]{4}$');

ALTER TABLE transactions
    ADD COLUMN pair_override text CONSTRAINT transactions_pair_override_check CHECK (pair_override IN ('internal', 'spending')),
    ADD COLUMN pre_pair jsonb CONSTRAINT transactions_pre_pair_check CHECK (jsonb_typeof(pre_pair) = 'object');

ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user', 'pair'));

-- Amex «Aktivität» downloads come as CSV or XLSX.
ALTER TABLE finance_imports DROP CONSTRAINT finance_imports_format_check;
ALTER TABLE finance_imports ADD CONSTRAINT finance_imports_format_check
    CHECK (format ~ '^(camt053|mt940|csv:[a-z0-9_]{1,30}|xlsx:[a-z0-9_]{1,30})$');

-- The pairing columns join the owner-only columns of the co-owner guard: the spouse categorises a
-- shared booking but does not pair or un-pair it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_transactions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.account_id, NEW.import_id, NEW.booking_date, NEW.value_date, NEW.amount, NEW.currency, NEW.counterparty,
        NEW.counterparty_iban, NEW.creditor_id, NEW.mandate_ref, NEW.end_to_end_id, NEW.purpose, NEW.bank_tx_code,
        NEW.mcc, NEW.source, NEW.source_tx_id, NEW.dedupe_hash, NEW.raw, NEW.merchant_key, NEW.merchant_name,
        NEW.is_transfer, NEW.embedding, NEW.display_name, NEW.display_name_source, NEW.pair_override, NEW.pre_pair
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding, OLD.display_name, OLD.display_name_source, OLD.pair_override, OLD.pre_pair
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TABLE finance_tx_pairs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    -- household only when both bookings are shared.
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind         text NOT NULL CHECK (kind IN ('transfer', 'card_settlement', 'wallet_funding', 'wallet_purchase')),
    a_tx_id      uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    b_tx_id      uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    confidence   numeric(4, 3) NOT NULL CHECK (confidence BETWEEN 0 AND 1),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (a_tx_id <> b_tx_id)
);
CREATE UNIQUE INDEX finance_tx_pairs_a_idx ON finance_tx_pairs (a_tx_id);
-- A Klarna purchase repaid in instalments is the b side of one wallet_purchase pair per instalment.
CREATE UNIQUE INDEX finance_tx_pairs_b_idx ON finance_tx_pairs (b_tx_id) WHERE kind <> 'wallet_purchase';
CREATE INDEX finance_tx_pairs_b_all_idx ON finance_tx_pairs (b_tx_id);
CREATE INDEX finance_tx_pairs_household_idx ON finance_tx_pairs (household_id);

SELECT lh_enable_rls('finance_tx_pairs');
CREATE TRIGGER finance_tx_pairs_touch BEFORE UPDATE ON finance_tx_pairs
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON finance_tx_pairs TO lifeholder_app;
GRANT SELECT ON finance_tx_pairs TO lifeholder_backup;

-- +goose Down
DROP TABLE finance_tx_pairs;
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
-- RLS hides the rows from the migration role, so rows written with the new values cannot be
-- rewritten here: the old checks come back NOT VALID (they bind new rows only).
ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user')) NOT VALID;
ALTER TABLE finance_imports DROP CONSTRAINT finance_imports_format_check;
ALTER TABLE finance_imports ADD CONSTRAINT finance_imports_format_check
    CHECK (format ~ '^(camt053|mt940|csv:[a-z0-9_]{1,30})$') NOT VALID;
ALTER TABLE transactions DROP COLUMN pre_pair, DROP COLUMN pair_override;
ALTER TABLE accounts DROP COLUMN provider_type, DROP COLUMN kind_manual, DROP COLUMN kind;
