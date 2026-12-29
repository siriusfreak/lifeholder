-- Receivables (backlog item 7, ARCHITECTURE.md §9.28): money owed to us — Kaution, loans to people,
-- train and flight compensation, reimbursements, insurance payouts, bonuses. Private by default;
-- household only when the source is household (a Kaution paid from a joint account) or the owner
-- shares it. A proposal (from the bank data, the calendar or another module) is a row with status
-- 'proposed'; a dismissed one stays as a tombstone ('dismissed') so its source_key is never proposed
-- again. The money that settles a receivable is linked in evidence_links (receivable → transaction,
-- role 'settles'), the money that went out first (the loan, the Kaution) as role 'origin'; ids of
-- transactions, subscriptions (contract_id) and calendar events carry no FK across modules (§9.7).
-- +goose Up
CREATE TABLE receivables (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    kind               text NOT NULL CHECK (kind IN ('deposit', 'loan_to_person', 'rail_comp', 'flight_comp',
                           'reimbursement', 'insurance_payout', 'bonus', 'other')),
    status             text NOT NULL DEFAULT 'open'
                           CHECK (status IN ('proposed', 'open', 'claimed', 'paid', 'written_off', 'dismissed')),
    title              text NOT NULL DEFAULT '' CHECK (length(title) <= 200),
    counterparty       text NOT NULL DEFAULT '' CHECK (length(counterparty) <= 200),
    counterparty_iban  text NOT NULL DEFAULT '' CHECK (counterparty_iban ~ '^([A-Z]{2}[0-9A-Z]{13,32})?$'),
    -- A claim, booking or customer number the payment will carry in its purpose.
    reference          text NOT NULL DEFAULT '' CHECK (length(reference) <= 80),
    amount             numeric(14, 2) CHECK (amount > 0),
    currency           text NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$'),
    -- What arrived so far (sum of the settling credits, or the owner's figure when settled by hand).
    received           numeric(14, 2) NOT NULL DEFAULT 0 CHECK (received >= 0),
    -- When the money left / the trip happened (origin_on), the event that makes it due (move-out of a
    -- Kaution: event_on), when it should arrive and the last day to claim it.
    origin_on          date,
    event_on           date,
    event_estimated    boolean NOT NULL DEFAULT false,
    expected_by        date,
    claim_deadline     date,
    -- The owner set the dates by hand: the run no longer derives them (contract end, rent stop).
    dates_manual       boolean NOT NULL DEFAULT false,
    claimed_on         date,
    paid_on            date,
    -- The owner settled (or unsettled) it by hand: the run leaves its settle links and status alone.
    settle_manual      boolean NOT NULL DEFAULT false,
    -- The rent contract (subscriptions, category rent) a Kaution belongs to.
    contract_id        uuid,
    source             text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'bookings', 'calendar', 'module')),
    source_key         text CHECK (length(source_key) <= 120),
    note               text NOT NULL DEFAULT '' CHECK (length(note) <= 1000),
    -- Stories (§9.17) the run attached the settlement to (origin → credit) — never attached twice.
    story_attached     boolean NOT NULL DEFAULT false,
    -- Overdue to-do episodes: a new one when the expected day moves and passes again.
    overdue_seq        integer NOT NULL DEFAULT 0,
    overdue_for        date,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CHECK (expected_by IS NULL OR origin_on IS NULL OR expected_by >= origin_on),
    CHECK ((status = 'paid') = (paid_on IS NOT NULL))
);
CREATE UNIQUE INDEX receivables_source_key_idx ON receivables (owner_id, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX receivables_owner_status_idx ON receivables (owner_id, status);
SELECT lh_enable_rls('receivables');
CREATE TRIGGER receivables_touch BEFORE UPDATE ON receivables FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON receivables TO lifeholder_app;
GRANT SELECT ON receivables TO lifeholder_backup;

-- +goose Down
-- The receivable → transaction links in evidence_links stay (RLS hides them from the migration role);
-- they point at nothing once the table is gone and nothing reads from_kind 'receivable'.
DROP TABLE receivables;
