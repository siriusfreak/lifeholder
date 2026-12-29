-- Balances on a date (ADR 0006 §5): a value a person entered for an account on a day, or took from the
-- institution's annual statement (the Dutch jaaroverzicht states the 1 January value). Such a value
-- overrides what finance computes from the bank's balance and the bookings (port.BalanceReader), and what
-- the tax engine reads for a broker account (invest's valuation). A core table hosted by finance: the
-- subject is an account of finance ('account') or of invest ('broker_account') by its refs kind and id
-- (ADR 0003 §2), so no foreign key. A row has the visibility of the account it is about: one value per
-- household, subject and day. Standard RLS; only the row's owner changes or deletes it. Expand only (ADR
-- 0011): a new table nobody reads before this release; the previous release ignores it.
-- +goose Up
CREATE TABLE balance_statements (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    subject_kind text NOT NULL CHECK (subject_kind ~ '^[a-z][a-z0-9_]{0,62}$'),
    subject_id   uuid NOT NULL,
    on_date      date NOT NULL CHECK (on_date BETWEEN DATE '2000-01-01' AND DATE '2100-12-31'),
    amount       numeric(14, 2) NOT NULL CHECK (amount BETWEEN -1000000000 AND 1000000000),
    currency     char(3) NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    origin       text NOT NULL CHECK (origin IN ('entered', 'statement')),
    -- The statement's document, when the person attached it (documents.id; no FK across modules).
    document_id  uuid,
    note         text CHECK (length(note) BETWEEN 1 AND 300),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (household_id, subject_kind, subject_id, on_date)
);
CREATE INDEX balance_statements_subject_idx ON balance_statements (subject_kind, subject_id, on_date);

SELECT lh_enable_rls('balance_statements');
CREATE TRIGGER balance_statements_touch BEFORE UPDATE ON balance_statements FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON balance_statements TO lifeholder_backup;

-- +goose Down
DROP TABLE balance_statements;
