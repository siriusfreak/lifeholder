-- Approval quorum (docs/adr/0008-household-members.md §2): a C3 plan on shared records needs the approvals the
-- household's policy asks of the other adults, instead of exactly one other member's.
--
--   households.approval_policy        {"shared_c3": any_other_adult | all_adults | majority | none,
--                                      "veto": any | majority | none}; the default is today's rule
--   proposed_actions / action_shared  approvers: the other adults when the plan was made (a snapshot, so
--     .approvers, .approvals_needed,  a member who joins later does not change an open plan);
--     .vetoes_needed                  approvals_needed: the policy's count clamped to them (0 in a
--                                     one-member household: the author's approval completes the plan);
--                                     vetoes_needed: how many of them reject it by a veto (0 = no veto)
--
-- Expand only (ADR 0011): columns with constant defaults (no rewrite), a replaced trigger function that also
-- copies the new columns, and a guard on the new column. The previous release inserts plans without the new
-- columns and gets the defaults; this release reads such a row (needs_second, no approvers) as one approval
-- of the other adults, and keeps writing needs_second = (approvals_needed > 0), so the previous release still
-- works on the plans this one makes. needs_second goes in a contract release.
--
-- The policy is changed only by an approved plan of kind actions.approval_policy (SetApprovalPolicy, itself a
-- C3 plan on shared records under the current policy): RLS lets any member update their household row, so
-- the trigger below refuses a member's change of the column unless the transaction names such a plan, which
-- the action does while it applies. The system role (no member scope) is not limited.
-- +goose Up
ALTER TABLE households ADD COLUMN approval_policy jsonb NOT NULL
    DEFAULT '{"shared_c3": "any_other_adult", "veto": "any"}'
    CONSTRAINT households_approval_policy_check CHECK (jsonb_typeof(approval_policy) = 'object');

ALTER TABLE proposed_actions
    ADD COLUMN approvals_needed smallint NOT NULL DEFAULT 0
        CONSTRAINT proposed_actions_approvals_needed_check CHECK (approvals_needed BETWEEN 0 AND 20),
    ADD COLUMN approvers uuid[] NOT NULL DEFAULT '{}',
    ADD COLUMN vetoes_needed smallint NOT NULL DEFAULT 0
        CONSTRAINT proposed_actions_vetoes_needed_check CHECK (vetoes_needed BETWEEN 0 AND 20);
ALTER TABLE action_shared
    ADD COLUMN approvals_needed smallint NOT NULL DEFAULT 0
        CONSTRAINT action_shared_approvals_needed_check CHECK (approvals_needed BETWEEN 0 AND 20),
    ADD COLUMN approvers uuid[] NOT NULL DEFAULT '{}',
    ADD COLUMN vetoes_needed smallint NOT NULL DEFAULT 0
        CONSTRAINT action_shared_vetoes_needed_check CHECK (vetoes_needed BETWEEN 0 AND 20);

-- +goose StatementBegin
-- Every state change of a plan reaches its shared view in the same transaction (the author's: only
-- the author updates proposed_actions). The mail taint only goes up. Since the approval quorum, the
-- quorum's columns follow too (a plan re-classed on approval gets its quorum then).
CREATE OR REPLACE FUNCTION lh_action_shared_sync() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE action_shared SET status = NEW.status, error = NEW.error, risk_class = NEW.risk_class,
        needs_second = NEW.needs_second, decided_by = NEW.decided_by, consent = NEW.consent,
        author_approved_at = NEW.author_approved_at, decided_at = NEW.decided_at,
        executed_at = NEW.executed_at, reverted_at = NEW.reverted_at, reverted_by = NEW.reverted_by,
        expires_at = NEW.expires_at,
        mail_taint = mail_taint OR COALESCE((NEW.provenance ->> 'mail_taint')::boolean, false),
        approvals_needed = NEW.approvals_needed, approvers = NEW.approvers, vetoes_needed = NEW.vetoes_needed
    WHERE id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- A member changes the approval policy only while an approved actions.approval_policy plan of theirs
-- for this household applies (lh.approval_policy_plan names it, transaction-local).
CREATE FUNCTION lh_guard_approval_policy() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    plan_s text := current_setting('lh.approval_policy_plan', true);
BEGIN
    IF NEW.approval_policy IS NOT DISTINCT FROM OLD.approval_policy OR lh_user_id() IS NULL THEN
        RETURN NEW;
    END IF;
    IF plan_s IS NULL
       OR plan_s !~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
       OR NOT EXISTS (SELECT 1 FROM proposed_actions p
                       WHERE p.id = plan_s::uuid AND p.owner_id = lh_user_id() AND p.household_id = NEW.id
                         AND p.action_kind = 'actions.approval_policy' AND p.status = 'approved') THEN
        RAISE EXCEPTION 'households: the approval policy changes only through an approved plan'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER households_approval_policy_guard BEFORE UPDATE OF approval_policy ON households
    FOR EACH ROW EXECUTE FUNCTION lh_guard_approval_policy();

-- +goose Down
DROP TRIGGER households_approval_policy_guard ON households;
DROP FUNCTION lh_guard_approval_policy();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_action_shared_sync() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE action_shared SET status = NEW.status, error = NEW.error, risk_class = NEW.risk_class,
        needs_second = NEW.needs_second, decided_by = NEW.decided_by, consent = NEW.consent,
        author_approved_at = NEW.author_approved_at, decided_at = NEW.decided_at,
        executed_at = NEW.executed_at, reverted_at = NEW.reverted_at, reverted_by = NEW.reverted_by,
        expires_at = NEW.expires_at,
        mail_taint = mail_taint OR COALESCE((NEW.provenance ->> 'mail_taint')::boolean, false)
    WHERE id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
ALTER TABLE action_shared
    DROP COLUMN vetoes_needed,
    DROP COLUMN approvers,
    DROP COLUMN approvals_needed;
ALTER TABLE proposed_actions
    DROP COLUMN vetoes_needed,
    DROP COLUMN approvers,
    DROP COLUMN approvals_needed;
ALTER TABLE households DROP COLUMN approval_policy;
