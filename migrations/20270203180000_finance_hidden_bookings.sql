-- Bookings of a shared account hidden from the other member («Скрыть от …», ARCHITECTURE.md §9.99).
--
-- A hidden booking is a private booking on a household account: transactions.visibility becomes
-- 'private', so the standard RLS predicate (household match AND (visibility = 'household' OR
-- owner = me)) keeps it from the spouse in every reader at once — lists, search, the agent and MCP
-- tools, exports, every module reading through finance's ports and every job running in the
-- spouse's scope. hidden_by says why it is private although its account is shared (the owner
-- hid it by hand, or one of the owner's hiding rules matched); an account shared again keeps it
-- private, and «Показать снова» gives it the account's visibility back.
--
-- finance_hide_rules: the owner's own «hide everything paid to this merchant/counterparty/IBAN»,
-- always private (the spouse never sees that a rule exists). New bookings matching one are stored
-- private from the start; existing ones are hidden when the rule is made.
--
-- finance_undisclosed_days: what the other member may know about hidden bookings, per account,
-- day and currency: their sum and count, nothing else (no ids, names, categories). Maintained by a
-- trigger on transactions in the owner's scope (only the owner can change a private booking) and
-- read only where the spouse's figures must agree with the bank's balance (a reconciliation of the
-- shared account, net worth walked back from the reported balance).
-- +goose Up
CREATE TABLE finance_hide_rules (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- merchant: the normalised merchant key; counterparty: the bank's name or the display name
    -- (lower case); iban: the counterparty IBAN (upper case, no spaces).
    field        text NOT NULL CHECK (field IN ('merchant', 'counterparty', 'iban')),
    op           text NOT NULL DEFAULT 'equals' CHECK (op IN ('equals', 'contains')),
    value        text NOT NULL CHECK (length(value) BETWEEN 1 AND 120),
    -- What the settings list shows (the booking's name when the rule was made from one).
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 120),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, field, op, value)
);
SELECT lh_enable_rls('finance_hide_rules');
CREATE TRIGGER finance_hide_rules_touch BEFORE UPDATE ON finance_hide_rules
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON finance_hide_rules TO lifeholder_backup;

ALTER TABLE transactions
    ADD COLUMN hidden_by text CHECK (hidden_by IN ('user', 'rule')),
    ADD COLUMN hidden_rule_id uuid REFERENCES finance_hide_rules (id) ON DELETE SET NULL,
    ADD CONSTRAINT transactions_hidden_private CHECK (hidden_by IS NULL OR visibility = 'private'),
    ADD CONSTRAINT transactions_hidden_rule CHECK (hidden_rule_id IS NULL OR hidden_by = 'rule');
CREATE INDEX transactions_hidden_idx ON transactions (account_id, booking_date) WHERE hidden_by IS NOT NULL;

-- The co-owner guard: hiding is the owner's alone (the spouse cannot see a hidden booking anyway;
-- this keeps her from marking a shared one).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_transactions_coowner_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.owner_id IS DISTINCT FROM lh_user_id() AND (
        NEW.account_id, NEW.import_id, NEW.booking_date, NEW.value_date, NEW.amount, NEW.currency, NEW.counterparty,
        NEW.counterparty_iban, NEW.creditor_id, NEW.mandate_ref, NEW.end_to_end_id, NEW.purpose, NEW.bank_tx_code,
        NEW.mcc, NEW.source, NEW.source_tx_id, NEW.dedupe_hash, NEW.raw, NEW.merchant_key, NEW.merchant_name,
        NEW.is_transfer, NEW.embedding, NEW.display_name, NEW.display_name_source, NEW.pair_override, NEW.pre_pair,
        NEW.hidden_by, NEW.hidden_rule_id
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding, OLD.display_name, OLD.display_name_source, OLD.pair_override, OLD.pre_pair,
        OLD.hidden_by, OLD.hidden_rule_id
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TABLE finance_undisclosed_days (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    account_id   uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    day          date NOT NULL,
    currency     char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount       numeric(14, 2) NOT NULL,
    bookings     integer NOT NULL CHECK (bookings > 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, day, currency)
);
SELECT lh_enable_rls('finance_undisclosed_days');
CREATE TRIGGER finance_undisclosed_days_touch BEFORE UPDATE ON finance_undisclosed_days
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON finance_undisclosed_days TO lifeholder_backup;

-- finance_undisclosed_refresh recomputes one (account, day, currency) cell from the hidden bookings
-- the caller sees: the owner's, since only the owner changes a private booking. A cell of an account
-- that is not shared is dropped (nothing to disclose to anyone).
-- +goose StatementBegin
CREATE FUNCTION finance_undisclosed_refresh(p_account uuid, p_day date, p_currency text) RETURNS void
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM finance_undisclosed_days WHERE account_id = p_account AND day = p_day AND currency = p_currency;
    INSERT INTO finance_undisclosed_days (owner_id, household_id, account_id, day, currency, amount, bookings)
    SELECT t.owner_id, t.household_id, t.account_id, t.booking_date, t.currency, sum(t.amount), count(*)
    FROM transactions t JOIN accounts a ON a.id = t.account_id
    WHERE t.account_id = p_account AND t.booking_date = p_day AND t.currency = p_currency
      AND t.hidden_by IS NOT NULL AND a.visibility = 'household' AND t.owner_id = lh_user_id()
    GROUP BY t.owner_id, t.household_id, t.account_id, t.booking_date, t.currency;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION finance_undisclosed_follow() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP IN ('UPDATE', 'DELETE') AND OLD.hidden_by IS NOT NULL THEN
        PERFORM finance_undisclosed_refresh(OLD.account_id, OLD.booking_date, OLD.currency);
    END IF;
    IF TG_OP IN ('UPDATE', 'INSERT') AND NEW.hidden_by IS NOT NULL THEN
        PERFORM finance_undisclosed_refresh(NEW.account_id, NEW.booking_date, NEW.currency);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER transactions_undisclosed_insert AFTER INSERT ON transactions
    FOR EACH ROW WHEN (NEW.hidden_by IS NOT NULL) EXECUTE FUNCTION finance_undisclosed_follow();
CREATE TRIGGER transactions_undisclosed_update AFTER UPDATE OF hidden_by, account_id, booking_date, amount, currency
    ON transactions
    FOR EACH ROW WHEN (OLD.hidden_by IS NOT NULL OR NEW.hidden_by IS NOT NULL) EXECUTE FUNCTION finance_undisclosed_follow();
CREATE TRIGGER transactions_undisclosed_delete AFTER DELETE ON transactions
    FOR EACH ROW WHEN (OLD.hidden_by IS NOT NULL) EXECUTE FUNCTION finance_undisclosed_follow();

-- The owner's checkpoints and unlocks follow the account when it is shared or unshared; an unlock of
-- a hidden booking stays private like the booking.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_reconcile_follow_account() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.visibility IS DISTINCT FROM OLD.visibility THEN
        UPDATE finance_reconciliations SET visibility = NEW.visibility
            WHERE account_id = NEW.id AND owner_id = lh_user_id() AND visibility <> NEW.visibility;
        UPDATE finance_tx_unlocks u SET visibility = CASE WHEN t.hidden_by IS NOT NULL THEN 'private' ELSE NEW.visibility END
            FROM transactions t WHERE t.id = u.tx_id AND t.account_id = NEW.id
                AND u.owner_id = lh_user_id()
                AND u.visibility <> CASE WHEN t.hidden_by IS NOT NULL THEN 'private' ELSE NEW.visibility END;
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_reconcile_follow_account() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.visibility IS DISTINCT FROM OLD.visibility THEN
        UPDATE finance_reconciliations SET visibility = NEW.visibility
            WHERE account_id = NEW.id AND owner_id = lh_user_id() AND visibility <> NEW.visibility;
        UPDATE finance_tx_unlocks u SET visibility = NEW.visibility
            FROM transactions t WHERE t.id = u.tx_id AND t.account_id = NEW.id
                AND u.owner_id = lh_user_id() AND u.visibility <> NEW.visibility;
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
DROP TRIGGER transactions_undisclosed_delete ON transactions;
DROP TRIGGER transactions_undisclosed_update ON transactions;
DROP TRIGGER transactions_undisclosed_insert ON transactions;
DROP FUNCTION finance_undisclosed_follow();
DROP FUNCTION finance_undisclosed_refresh(uuid, date, text);
DROP TABLE finance_undisclosed_days;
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
DROP INDEX transactions_hidden_idx;
ALTER TABLE transactions DROP CONSTRAINT transactions_hidden_rule, DROP CONSTRAINT transactions_hidden_private,
    DROP COLUMN hidden_rule_id, DROP COLUMN hidden_by;
DROP TABLE finance_hide_rules;
