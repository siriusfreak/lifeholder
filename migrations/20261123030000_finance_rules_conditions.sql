-- Visible, editable categorisation rules (roadmap #13).
--
-- A rule matches a text field (merchant, counterparty, purpose, IBAN, SEPA creditor id) by equality,
-- containment or a case-insensitive regular expression, or no text at all (field 'any'), and may
-- narrow that by the absolute amount (amount_min..amount_max), the direction (debit / credit) and
-- one account. It sets a category and optionally a tax tag. priority orders a person's rules
-- (lower first); a disabled rule stays listed and does nothing. A rule naming an account is the
-- owner's, for an account they own (or, for a household rule, a shared one): the account FK
-- cascades. applied_at is when the owner last applied the rule to bookings already categorised
-- (opt-in, «apply to existing»).
--
-- Rules the owner's corrections suggest keep op 'equals' on the merchant or counterparty.
-- +goose Up
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_owner_id_field_op_value_key;
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_field_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_field_check
    CHECK (field IN ('merchant', 'counterparty', 'purpose', 'iban', 'creditor_id', 'any'));
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_op_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_op_check CHECK (op IN ('equals', 'contains', 'regex'));
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_value_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_value_check
    CHECK (length(value) <= 120 AND (field = 'any') = (value = ''));
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_status_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_status_check
    CHECK (status IN ('active', 'suggested', 'dismissed', 'disabled'));
ALTER TABLE finance_rules
    ADD COLUMN name       text NOT NULL DEFAULT '' CHECK (length(name) <= 80),
    ADD COLUMN priority   int NOT NULL DEFAULT 100 CHECK (priority BETWEEN 0 AND 1000000),
    ADD COLUMN amount_min numeric(14, 2) CHECK (amount_min >= 0),
    ADD COLUMN amount_max numeric(14, 2) CHECK (amount_max >= 0),
    ADD COLUMN direction  text NOT NULL DEFAULT 'any' CHECK (direction IN ('any', 'debit', 'credit')),
    ADD COLUMN account_id uuid REFERENCES accounts (id) ON DELETE CASCADE,
    ADD COLUMN applied_at timestamptz,
    ADD CONSTRAINT finance_rules_amount_range_check
        CHECK (amount_min IS NULL OR amount_max IS NULL OR amount_min <= amount_max),
    ADD CONSTRAINT finance_rules_any_check
        CHECK (field <> 'any' OR amount_min IS NOT NULL OR amount_max IS NOT NULL OR account_id IS NOT NULL);
-- Every match ignores case, so two rules differing only in case are the same rule. The old
-- uniqueness was case-sensitive (a suggestion «PayPal Europe» next to a dismissed «PAYPAL EUROPE»):
-- one of each case group stays, the active one before a suggested before a dismissed, then the oldest;
-- bookings the others categorised keep their category (category_rule_id is set null). The table
-- forces RLS, which the migration role would otherwise be subject to as well.
ALTER TABLE finance_rules NO FORCE ROW LEVEL SECURITY;
DELETE FROM finance_rules r WHERE EXISTS (
    SELECT 1 FROM finance_rules o
    WHERE o.owner_id = r.owner_id AND o.field = r.field AND o.op = r.op AND lower(o.value) = lower(r.value)
      AND o.id <> r.id
      AND (array_position(ARRAY['active', 'suggested', 'dismissed'], o.status), o.created_at, o.id)
        < (array_position(ARRAY['active', 'suggested', 'dismissed'], r.status), r.created_at, r.id));
ALTER TABLE finance_rules FORCE ROW LEVEL SECURITY;
CREATE UNIQUE INDEX finance_rules_match_idx ON finance_rules (owner_id, field, op, lower(value), direction,
    COALESCE(amount_min, -1), COALESCE(amount_max, -1), COALESCE(account_id, '00000000-0000-0000-0000-000000000000'));
CREATE INDEX finance_rules_account_idx ON finance_rules (account_id) WHERE account_id IS NOT NULL;
CREATE INDEX transactions_rule_idx ON transactions (category_rule_id) WHERE category_rule_id IS NOT NULL;

-- +goose Down
DROP INDEX transactions_rule_idx;
DROP INDEX finance_rules_account_idx;
DROP INDEX finance_rules_match_idx;
-- Rules the old schema cannot hold go; their bookings keep their categories (category_rule_id is set null).
ALTER TABLE finance_rules NO FORCE ROW LEVEL SECURITY;
DELETE FROM finance_rules WHERE field = 'any' OR op = 'regex' OR amount_min IS NOT NULL OR amount_max IS NOT NULL
    OR direction <> 'any' OR account_id IS NOT NULL;
DELETE FROM finance_rules r WHERE EXISTS (SELECT 1 FROM finance_rules o WHERE o.owner_id = r.owner_id
    AND o.field = r.field AND o.op = r.op AND o.value = r.value AND o.id < r.id);
ALTER TABLE finance_rules FORCE ROW LEVEL SECURITY;
UPDATE finance_rules SET status = 'dismissed' WHERE status = 'disabled';
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_any_check, DROP CONSTRAINT finance_rules_amount_range_check,
    DROP COLUMN applied_at, DROP COLUMN account_id, DROP COLUMN direction, DROP COLUMN amount_max,
    DROP COLUMN amount_min, DROP COLUMN priority, DROP COLUMN name;
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_status_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_status_check CHECK (status IN ('active', 'suggested', 'dismissed'));
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_value_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_value_check CHECK (length(value) BETWEEN 1 AND 120);
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_op_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_op_check CHECK (op IN ('equals', 'contains'));
ALTER TABLE finance_rules DROP CONSTRAINT finance_rules_field_check;
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_field_check
    CHECK (field IN ('merchant', 'counterparty', 'purpose', 'iban', 'creditor_id'));
ALTER TABLE finance_rules ADD CONSTRAINT finance_rules_owner_id_field_op_value_key UNIQUE (owner_id, field, op, value);
