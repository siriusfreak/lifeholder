-- «Истории»: chains of bookings that belong together (a purchase, its resale to a colleague, the
-- money returned, the organiser's refund). The links are evidence_links rows transaction →
-- transaction (roles refund_of, reimbursed_by, returned_to, same_story; ARCHITECTURE.md §9.17),
-- made by the stories run of the bookings' owner (both ends are always the caller's own bookings,
-- so a story never spans the household boundary) or by hand.
--
-- finance_story_members is the derived membership (one row per booking in a story): the story and
-- how the booking counts in the totals (net: own — as it is; purchase — as spending of the purchase
-- anchor_tx_id, for a refund, a reimbursement or the return of one; none — nowhere, for a loan and
-- its repayment). Household only when every booking of the story is shared and the story is more
-- than one booking the owner marked: a story with a private end is private, and the other member
-- infers nothing from it.
--
-- finance_story_marks are the owner's decisions about a story: «ждём возврат» (expect_refund),
-- «коллега должен мне X» (owed), «закрыть историю» (closed), and the to-do the run created for a
-- refund that is overdue (task; note = its dedupe key). Always private.
--
-- finance_people names a private person behind an IBAN («коллега Аня»). Always private.
--
-- finance_link_rejections gets kind story: «not one story», never linked automatically again.
-- transactions.category_source gets story: the run categorised a reimbursement or a P2P
-- reversal (income.reimbursement, transfers.people); a person's category always wins.
-- +goose Up
CREATE TABLE finance_story_members (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    story_id     uuid NOT NULL,
    anchor_tx_id uuid REFERENCES transactions (id) ON DELETE SET NULL,
    net          text NOT NULL DEFAULT 'own' CHECK (net IN ('own', 'purchase', 'none')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tx_id)
);
CREATE INDEX finance_story_members_tx_idx ON finance_story_members (tx_id);
CREATE INDEX finance_story_members_story_idx ON finance_story_members (household_id, story_id);

SELECT lh_enable_rls('finance_story_members');
CREATE TRIGGER finance_story_members_touch BEFORE UPDATE ON finance_story_members
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_story_members TO lifeholder_app;
GRANT SELECT ON finance_story_members TO lifeholder_backup;

CREATE TABLE finance_story_marks (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    tx_id        uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('expect_refund', 'owed', 'closed', 'task')),
    amount       numeric(14, 2) CHECK (amount > 0),
    counterparty text NOT NULL DEFAULT '' CHECK (length(counterparty) <= 200),
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    resolved_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tx_id, kind)
);
CREATE INDEX finance_story_marks_tx_idx ON finance_story_marks (tx_id);

SELECT lh_enable_rls('finance_story_marks');
CREATE TRIGGER finance_story_marks_touch BEFORE UPDATE ON finance_story_marks
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_story_marks TO lifeholder_app;
GRANT SELECT ON finance_story_marks TO lifeholder_backup;

CREATE TABLE finance_people (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    iban         text NOT NULL CHECK (iban ~ '^[A-Z]{2}[0-9]{2}[A-Z0-9]{8,30}$'),
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, iban)
);

SELECT lh_enable_rls('finance_people');
CREATE TRIGGER finance_people_touch BEFORE UPDATE ON finance_people
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT, INSERT, UPDATE, DELETE ON finance_people TO lifeholder_app;
GRANT SELECT ON finance_people TO lifeholder_backup;

ALTER TABLE finance_link_rejections DROP CONSTRAINT finance_link_rejections_kind_check;
ALTER TABLE finance_link_rejections ADD CONSTRAINT finance_link_rejections_kind_check
    CHECK (kind IN ('pair', 'duplicate', 'broker', 'story'));

ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user', 'pair', 'story'));

-- +goose Down
-- Rows of the new values are invisible to the migration role (FORCE ROW LEVEL SECURITY), so the
-- old checks come back NOT VALID (they bind new rows only); the old code never writes them.
ALTER TABLE transactions DROP CONSTRAINT transactions_category_source_check;
ALTER TABLE transactions ADD CONSTRAINT transactions_category_source_check
    CHECK (category_source IN ('rule', 'merchant', 'user_rule', 'knn', 'llm', 'user', 'pair')) NOT VALID;
ALTER TABLE finance_link_rejections DROP CONSTRAINT finance_link_rejections_kind_check;
ALTER TABLE finance_link_rejections ADD CONSTRAINT finance_link_rejections_kind_check
    CHECK (kind IN ('pair', 'duplicate', 'broker')) NOT VALID;
DROP TABLE finance_people;
DROP TABLE finance_story_marks;
DROP TABLE finance_story_members;
