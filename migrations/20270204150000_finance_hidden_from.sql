-- Hiding a booking from some members (ADR 0008 §3, roadmap H6).
--
-- Hiding from every other member stays what 20270203180000_finance_hidden_bookings.sql made it: the
-- booking becomes private. Hiding from only some keeps it household-visible and lists those members in
-- transactions.hidden_from; a RESTRICTIVE SELECT policy (lh_enable_hiding), which Postgres ANDs with the
-- permissive policies of lh_enable_rls, takes the row away from them in every reader (UPDATE and DELETE
-- read through it too). It can only take rows away, and it lives in the database: the previous release,
-- rolled back onto this schema, cannot show the booking to the members listed either. A household of two
-- never writes a list: hiding from the one other member is hiding from everyone.
--
-- Everything derived from a hidden booking stays private (finance reads every hidden booking as private,
-- hide.go). What the database derives itself follows here:
--   * finance_undisclosed_days per hidden-from member: member_id NULL is a cell for every member but the
--     owner (the private bookings, as before), a member's id a cell for that member only. A RESTRICTIVE
--     policy shows a member's cell to that member and the owner, so every reader, the previous release's
--     included (owner_id <> me), adds exactly the sums hidden from the caller. The refresh function and
--     the follow trigger (now also on hidden_from and visibility) are replaced;
--   * an unlock and a split of a hidden booking are private: the insert checks on finance_tx_unlocks,
--     finance_tx_splits and finance_tx_split_parts accepted only the booking's own visibility;
--   * finance_hide_rules.hidden_from: the members a rule hides from ('{}': everyone else).
--
-- The previous release's writes keep working on this schema. It never writes hidden_from. Its «Показать
-- снова» sets hidden_by to NULL and the normalising trigger clears the list with it; it unshares an
-- account by moving only the bookings that are not hidden, so a trigger on accounts makes the account's
-- bookings hidden from some members private (hidden from everyone: never fewer).
--
-- Expand only (ADR 0011): a column with a constant default (no table rewrite), a relaxed CHECK and new
-- CHECKs every existing row passes (hidden_from is empty everywhere), a wider unique key and new
-- policies, replaced functions and triggers that also handle the old shape. Nothing is rewritten.
-- +goose Up

-- +goose StatementBegin
-- lh_enable_hiding(table) lets the owner of a row hide it from some members of the household (ADR
-- 0008 §3): hidden_from (uuid[], '{}' = nobody beyond what visibility says), a CHECK that the list
-- holds no NULL and never the owner, and a RESTRICTIVE SELECT policy taking the row away from every
-- member listed. The owner always sees their row. A table that derives from a hidden row opts in by
-- calling it and copying the list.
CREATE FUNCTION lh_enable_hiding(tbl regclass) RETURNS void
LANGUAGE plpgsql
AS $$
DECLARE
    t text := tbl::text;
    n text := replace(tbl::text, '.', '_');
BEGIN
    EXECUTE format($q$ALTER TABLE %s ADD COLUMN IF NOT EXISTS hidden_from uuid[] NOT NULL DEFAULT '{}'$q$, t);
    EXECUTE format($q$ALTER TABLE %s ADD CONSTRAINT %I
        CHECK (array_position(hidden_from, NULL) IS NULL AND NOT (owner_id = ANY (hidden_from)))$q$,
        t, n || '_hidden_from_members');
    EXECUTE format($p$CREATE POLICY %I ON %s AS RESTRICTIVE FOR SELECT
        USING (owner_id = (SELECT lh_user_id()) OR NOT ((SELECT lh_user_id()) = ANY (hidden_from)))$p$,
        n || '_hidden_from', t);
END
$$;
-- +goose StatementEnd

ALTER TABLE transactions ADD COLUMN hidden_from uuid[] NOT NULL DEFAULT '{}';
SELECT lh_enable_hiding('transactions');
-- A hidden booking is private, or household-visible with the members it is hidden from; a list only on a
-- hidden, household-visible booking.
ALTER TABLE transactions DROP CONSTRAINT transactions_hidden_private,
    ADD CONSTRAINT transactions_hidden_private CHECK (
        hidden_by IS NULL OR visibility = 'private'
        OR (visibility = 'household' AND cardinality(hidden_from) > 0)),
    ADD CONSTRAINT transactions_hidden_from_reason CHECK (
        cardinality(hidden_from) = 0 OR (hidden_by IS NOT NULL AND visibility = 'household'));

-- The list goes with the reason and with household visibility: shown again (hidden_by NULL) or private
-- (hidden from everyone) leaves nothing to list. The previous release's writes of either pass the CHECK.
-- +goose StatementBegin
CREATE FUNCTION finance_hidden_from_normalise() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.hidden_by IS NULL OR NEW.visibility <> 'household' THEN
        NEW.hidden_from := '{}';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER transactions_hidden_from_normalise BEFORE INSERT OR UPDATE OF hidden_by, hidden_from, visibility
    ON transactions FOR EACH ROW WHEN (cardinality(NEW.hidden_from) > 0) EXECUTE FUNCTION finance_hidden_from_normalise();

-- Unsharing an account makes its bookings hidden from some members private, in the owner's statement
-- (the previous release moves only the bookings that are not hidden).
-- +goose StatementBegin
CREATE FUNCTION finance_hidden_follow_account() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE transactions SET visibility = 'private'
     WHERE account_id = NEW.id AND visibility = 'household' AND hidden_by IS NOT NULL AND owner_id = lh_user_id();
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER accounts_hidden_follow AFTER UPDATE OF visibility ON accounts
    FOR EACH ROW WHEN (OLD.visibility = 'household' AND NEW.visibility <> 'household')
    EXECUTE FUNCTION finance_hidden_follow_account();

-- The co-owner guard: the list is the owner's alone, as the reason is.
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
        NEW.hidden_by, NEW.hidden_rule_id, NEW.hidden_from
    ) IS DISTINCT FROM (
        OLD.account_id, OLD.import_id, OLD.booking_date, OLD.value_date, OLD.amount, OLD.currency, OLD.counterparty,
        OLD.counterparty_iban, OLD.creditor_id, OLD.mandate_ref, OLD.end_to_end_id, OLD.purpose, OLD.bank_tx_code,
        OLD.mcc, OLD.source, OLD.source_tx_id, OLD.dedupe_hash, OLD.raw, OLD.merchant_key, OLD.merchant_name,
        OLD.is_transfer, OLD.embedding, OLD.display_name, OLD.display_name_source, OLD.pair_override, OLD.pre_pair,
        OLD.hidden_by, OLD.hidden_rule_id, OLD.hidden_from
    ) THEN
        RAISE EXCEPTION 'only the owner may change a transaction beyond its category'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- A rule's members: '{}' hides from everyone else (the private booking, as before).
ALTER TABLE finance_hide_rules ADD COLUMN hidden_from uuid[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT finance_hide_rules_hidden_from_members
        CHECK (array_position(hidden_from, NULL) IS NULL AND NOT (owner_id = ANY (hidden_from)));

-- Undisclosed sums per hidden-from member.
ALTER TABLE finance_undisclosed_days ADD COLUMN member_id uuid REFERENCES users (id),
    DROP CONSTRAINT finance_undisclosed_days_account_id_day_currency_key,
    ADD CONSTRAINT finance_undisclosed_days_cell_key UNIQUE NULLS NOT DISTINCT (account_id, day, currency, member_id);
CREATE POLICY finance_undisclosed_days_member ON finance_undisclosed_days AS RESTRICTIVE FOR SELECT
    USING (member_id IS NULL OR member_id = (SELECT lh_user_id()) OR owner_id = (SELECT lh_user_id()));

-- finance_undisclosed_refresh recomputes the cells of one (account, day, currency) from the owner's
-- hidden bookings: one for every other member (member_id NULL) from the private ones, one per member
-- listed from those hidden from some. An account that is not shared has none.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_undisclosed_refresh(p_account uuid, p_day date, p_currency text) RETURNS void
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM finance_undisclosed_days WHERE account_id = p_account AND day = p_day AND currency = p_currency;
    INSERT INTO finance_undisclosed_days (owner_id, household_id, account_id, day, currency, member_id, amount, bookings)
    SELECT t.owner_id, t.household_id, t.account_id, t.booking_date, t.currency, m.member_id, sum(t.amount), count(*)
    FROM transactions t JOIN accounts a ON a.id = t.account_id
    CROSS JOIN LATERAL (
        SELECT NULL::uuid AS member_id WHERE t.visibility = 'private'
        UNION ALL
        SELECT x FROM unnest(t.hidden_from) AS x WHERE t.visibility = 'household') m
    WHERE t.account_id = p_account AND t.booking_date = p_day AND t.currency = p_currency
      AND t.hidden_by IS NOT NULL AND a.visibility = 'household' AND t.owner_id = lh_user_id()
    GROUP BY t.owner_id, t.household_id, t.account_id, t.booking_date, t.currency, m.member_id;
END
$$;
-- +goose StatementEnd
DROP TRIGGER transactions_undisclosed_update ON transactions;
CREATE TRIGGER transactions_undisclosed_update
    AFTER UPDATE OF hidden_by, hidden_from, visibility, account_id, booking_date, amount, currency ON transactions
    FOR EACH ROW WHEN (OLD.hidden_by IS NOT NULL OR NEW.hidden_by IS NOT NULL) EXECUTE FUNCTION finance_undisclosed_follow();

-- An unlock of a hidden booking is private, as the rows that follow the booking are.
DROP POLICY finance_tx_unlocks_insert_booking ON finance_tx_unlocks;
CREATE POLICY finance_tx_unlocks_insert_booking ON finance_tx_unlocks AS RESTRICTIVE FOR INSERT
    WITH CHECK (EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id
        AND (x.visibility = finance_tx_unlocks.visibility
             OR (x.hidden_by IS NOT NULL AND finance_tx_unlocks.visibility = 'private'))));

-- A split of a hidden booking is private too: its head and parts were written only with the booking's
-- own visibility.
DROP POLICY finance_tx_splits_insert_booking ON finance_tx_splits;
CREATE POLICY finance_tx_splits_insert_booking ON finance_tx_splits FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id())
        AND EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.owner_id = finance_tx_splits.owner_id
            AND x.household_id = finance_tx_splits.household_id
            AND (x.visibility = finance_tx_splits.visibility
                 OR (x.hidden_by IS NOT NULL AND finance_tx_splits.visibility = 'private'))));
DROP POLICY finance_tx_split_parts_insert_booking ON finance_tx_split_parts;
CREATE POLICY finance_tx_split_parts_insert_booking ON finance_tx_split_parts FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id())
        AND EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.owner_id = finance_tx_split_parts.owner_id
            AND x.household_id = finance_tx_split_parts.household_id
            AND (x.visibility = finance_tx_split_parts.visibility
                 OR (x.hidden_by IS NOT NULL AND finance_tx_split_parts.visibility = 'private'))));

-- +goose Down
DROP POLICY finance_tx_split_parts_insert_booking ON finance_tx_split_parts;
CREATE POLICY finance_tx_split_parts_insert_booking ON finance_tx_split_parts FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id())
        AND EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.owner_id = finance_tx_split_parts.owner_id
            AND x.household_id = finance_tx_split_parts.household_id AND x.visibility = finance_tx_split_parts.visibility));
DROP POLICY finance_tx_splits_insert_booking ON finance_tx_splits;
CREATE POLICY finance_tx_splits_insert_booking ON finance_tx_splits FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id())
        AND EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.owner_id = finance_tx_splits.owner_id
            AND x.household_id = finance_tx_splits.household_id AND x.visibility = finance_tx_splits.visibility));
DROP POLICY finance_tx_unlocks_insert_booking ON finance_tx_unlocks;
CREATE POLICY finance_tx_unlocks_insert_booking ON finance_tx_unlocks AS RESTRICTIVE FOR INSERT
    WITH CHECK (EXISTS (SELECT 1 FROM transactions x WHERE x.id = tx_id AND x.visibility = finance_tx_unlocks.visibility));

DROP TRIGGER transactions_undisclosed_update ON transactions;
CREATE TRIGGER transactions_undisclosed_update AFTER UPDATE OF hidden_by, account_id, booking_date, amount, currency
    ON transactions
    FOR EACH ROW WHEN (OLD.hidden_by IS NOT NULL OR NEW.hidden_by IS NOT NULL) EXECUTE FUNCTION finance_undisclosed_follow();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finance_undisclosed_refresh(p_account uuid, p_day date, p_currency text) RETURNS void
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
DROP POLICY finance_undisclosed_days_member ON finance_undisclosed_days;
-- Fails while a member's own cell is stored next to the everyone cell of the same day, which is the point.
ALTER TABLE finance_undisclosed_days DROP CONSTRAINT finance_undisclosed_days_cell_key,
    ADD CONSTRAINT finance_undisclosed_days_account_id_day_currency_key UNIQUE (account_id, day, currency),
    DROP COLUMN member_id;

ALTER TABLE finance_hide_rules DROP CONSTRAINT finance_hide_rules_hidden_from_members, DROP COLUMN hidden_from;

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

DROP TRIGGER accounts_hidden_follow ON accounts;
DROP FUNCTION finance_hidden_follow_account();
DROP TRIGGER transactions_hidden_from_normalise ON transactions;
DROP FUNCTION finance_hidden_from_normalise();
-- Fails while a booking is hidden from only some members (household-visible and hidden), which is the point:
-- going down would show it to them.
ALTER TABLE transactions DROP CONSTRAINT transactions_hidden_from_reason, DROP CONSTRAINT transactions_hidden_private,
    ADD CONSTRAINT transactions_hidden_private CHECK (hidden_by IS NULL OR visibility = 'private');
DROP POLICY transactions_hidden_from ON transactions;
ALTER TABLE transactions DROP CONSTRAINT transactions_hidden_from_members, DROP COLUMN hidden_from;
DROP FUNCTION lh_enable_hiding(regclass);
