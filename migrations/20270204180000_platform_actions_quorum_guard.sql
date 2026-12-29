-- Approval quorum guard (docs/adr/0008-household-members.md §2, owner decision 24): the database refuses a
-- plan the household's approval quorum governs (C3 on shared records) that becomes approved without the
-- approvals the quorum asks, whatever statement the application role runs. Before this the rule lived only in
-- Go (Proposals.approveTx, SecondApprove, Veto); this mirrors it in SQL, on the rows Go already writes:
--
--   1. The snapshot is honest. When a plan becomes one the quorum governs (inserted as C3 on shared records,
--      or raised to C3 later), its approvers, approvals_needed, vetoes_needed and needs_second must be what
--      the household's policy computes for the other members at that moment, as Go's applyQuorum computes
--      them (lh_action_quorum_of mirrors Quorum.of / VetoRule.of / parsePolicy). A row in the shape of the
--      release before the quorum (needs_second, nothing else) is accepted only when the policy asks at most
--      one approval: that is how Go reads it.
--   2. The snapshot is fixed. Once a plan carries a quorum (C3 on shared records, approvals_needed > 0 or
--      needs_second) its approvers, approvals_needed and vetoes_needed never change, and needs_second never
--      goes back to false. Nor does what it does: a member's statement changes none of its owner, household,
--      kind, params, diff, preview and preview digest (Go never does; an edit supersedes the plan), so the
--      approvals cannot be moved onto another change.
--   3. The approval counts. A plan that carries a quorum becomes approved (or executed) only with its
--      author's approval and as many distinct approvals of its approvers, each without a veto of the same
--      member, as approvals_needed, and while the approvers' vetoes are fewer than vetoes_needed. The
--      reactions are action_reactions, as Go counts them (quorum.count). A plan of the previous release's
--      shape needs one approval of the other members now, and one veto stops it.
--   4. Plans of kinds other guards trust (actions.approval_policy: households_approval_policy_guard;
--      identity.invite: household_invites_guard; identity.relationship; identity.birth_date:
--      household_persons_birth_date_guard) become approved only as C3 on shared records, i.e. under rules 1-3
--      (lh_action_kind_needs_quorum lists them), so rule 2 also fixes their params once the plan is made.
--   5. action_shared, the other members' copy, takes the decision columns from its plan on every INSERT and
--      UPDATE (status, class, author's approval, quorum), so it cannot show a plan approved that is not; a
--      member's UPDATE keeps what the other members approve (kind, origin, surface, only_shared, diff) and
--      never lowers the mail taint.
--
-- What it does not cover: the class and the shared flag are the Go classifier's verdict (the database cannot
-- read a diff's meaning), and the application role chooses its scope (app.user_id): a role that impersonates
-- the other member can still forge that member's approval. The guard closes code paths that skip the quorum
-- (a bug, a module or plugin writing proposed_actions, one injected statement), not a role that is wholly
-- compromised.
--
-- Expand only (ADR 0011): new functions and triggers, no column, no rewrite. Every row the previous release
-- writes passes (it computes the same quorum); a migration's data rewrite that touches none of the guarded
-- columns passes untouched (it changes no status and no quorum).
-- +goose Up
-- +goose StatementBegin
-- The approvals and vetoes a policy asks of n other members (Go: parsePolicy, Quorum.of, VetoRule.of). A
-- missing or null rule is the default's, an unknown one the strictest; a rule that is not a string makes
-- both rules the strictest (Go's json.Unmarshal fails on the whole policy).
CREATE FUNCTION lh_action_quorum_of(policy jsonb, n integer, OUT needed integer, OUT vetoes integer)
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
DECLARE
    q text := 'any_other_adult';
    v text := 'any';
    maj integer := CASE WHEN n <= 0 THEN 0 ELSE n / 2 + 1 END;
BEGIN
    IF policy IS NULL OR jsonb_typeof(policy) <> 'object'
       OR COALESCE(jsonb_typeof(policy -> 'shared_c3'), 'null') NOT IN ('string', 'null')
       OR COALESCE(jsonb_typeof(policy -> 'veto'), 'null') NOT IN ('string', 'null') THEN
        q := 'all_adults';
    ELSE
        q := COALESCE(policy ->> 'shared_c3', q);
        v := COALESCE(policy ->> 'veto', v);
    END IF;
    needed := CASE q WHEN 'any_other_adult' THEN least(1, n) WHEN 'majority' THEN maj WHEN 'none' THEN 0 ELSE n END;
    vetoes := CASE v WHEN 'majority' THEN maj WHEN 'none' THEN 0 ELSE least(1, n) END;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Kinds whose approved plans other guards trust: they are approved only as C3 on shared records.
CREATE FUNCTION lh_action_kind_needs_quorum(kind text) RETURNS boolean
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$ SELECT kind IN ('actions.approval_policy', 'identity.invite', 'identity.relationship', 'identity.birth_date') $$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION lh_guard_action_quorum() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    governed boolean := NEW.risk_class IS NOT DISTINCT FROM 'C3' AND NEW.shared;
    legacy boolean := NEW.needs_second AND NEW.approvals_needed = 0 AND NEW.vetoes_needed = 0
                      AND cardinality(NEW.approvers) = 0;
    others uuid[];
    pol jsonb;
    want record;
    q_approvers uuid[];
    q_needed integer;
    q_vetoes integer;
    vetoers uuid[];
    given integer;
BEGIN
    -- 2. A quorum, once a plan has one, is fixed.
    IF TG_OP = 'UPDATE'
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0 OR OLD.needs_second)
       AND ((NEW.approvers, NEW.approvals_needed, NEW.vetoes_needed)
                IS DISTINCT FROM (OLD.approvers, OLD.approvals_needed, OLD.vetoes_needed)
            OR (OLD.needs_second AND NOT NEW.needs_second)) THEN
        RAISE EXCEPTION 'proposed_actions: the approval quorum of a plan is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- 2b. So is what its approvers approve: a member's statement does not swap the kind, the parameters, the diff
    -- or the preview of a plan that carries a quorum (Go never rewrites them; an edit supersedes the plan). A
    -- statement without a member scope (a migration's data rewrite) is not limited.
    IF TG_OP = 'UPDATE' AND lh_user_id() IS NOT NULL
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0 OR OLD.needs_second)
       AND ((NEW.owner_id, NEW.household_id, NEW.action_kind, NEW.params, NEW.diff, NEW.preview, NEW.preview_digest)
                IS DISTINCT FROM
            (OLD.owner_id, OLD.household_id, OLD.action_kind, OLD.params, OLD.diff, OLD.preview, OLD.preview_digest)) THEN
        RAISE EXCEPTION 'proposed_actions: what a plan under the approval quorum does is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    IF governed OR legacy OR NEW.approvals_needed > 0 OR lh_action_kind_needs_quorum(NEW.action_kind) THEN
        SELECT COALESCE(array_agg(u.id), '{}') INTO others
          FROM users u WHERE u.household_id = NEW.household_id AND u.id <> NEW.owner_id;
    END IF;

    -- 1. The quorum a plan takes when the quorum starts to govern it is the household's.
    IF governed AND (TG_OP = 'INSERT' OR NOT (OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared)) THEN
        SELECT h.approval_policy INTO pol FROM households h WHERE h.id = NEW.household_id;
        IF NOT FOUND OR cardinality(others) > 20 THEN
            RAISE EXCEPTION 'proposed_actions: no approval quorum for this plan' USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT * INTO want FROM lh_action_quorum_of(pol, cardinality(others));
        IF legacy THEN
            IF want.needed > least(1, cardinality(others)) THEN
                RAISE EXCEPTION 'proposed_actions: the household''s approval policy asks more than one approval'
                    USING ERRCODE = 'insufficient_privilege';
            END IF;
        ELSIF NOT (NEW.approvers @> others AND others @> NEW.approvers
                   AND cardinality(NEW.approvers) = cardinality(others)
                   AND NEW.approvals_needed = want.needed AND NEW.vetoes_needed = want.vetoes
                   AND NEW.needs_second = (want.needed > 0)) THEN
            RAISE EXCEPTION 'proposed_actions: the approval quorum is not the household''s'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
    END IF;

    IF NEW.status NOT IN ('approved', 'executed')
       OR (TG_OP = 'UPDATE' AND OLD.status IN ('approved', 'executed')) THEN
        RETURN NEW;
    END IF;

    -- 4. Kinds other guards trust are approved only under the quorum.
    IF lh_action_kind_needs_quorum(NEW.action_kind) AND NOT governed THEN
        RAISE EXCEPTION 'proposed_actions: a plan of kind % is approved only as C3 on shared records', NEW.action_kind
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    -- 3. The approvals the quorum asks.
    IF NOT (governed OR legacy OR NEW.approvals_needed > 0) THEN
        RETURN NEW;
    END IF;
    IF legacy THEN
        q_approvers := others;
        q_needed := least(1, cardinality(others));
        q_vetoes := least(1, cardinality(others));
    ELSE
        q_approvers := NEW.approvers;
        q_needed := NEW.approvals_needed;
        q_vetoes := NEW.vetoes_needed;
    END IF;
    IF q_needed = 0 THEN
        RETURN NEW;
    END IF;
    SELECT COALESCE(array_agg(DISTINCT r.owner_id), '{}') INTO vetoers
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'veto' AND r.owner_id = ANY (q_approvers);
    SELECT count(DISTINCT r.owner_id) INTO given
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'approval' AND r.owner_id = ANY (q_approvers)
       AND NOT r.owner_id = ANY (vetoers);
    IF NEW.author_approved_at IS NULL OR given < q_needed
       OR (q_vetoes > 0 AND cardinality(vetoers) >= q_vetoes) THEN
        RAISE EXCEPTION 'proposed_actions: a plan the approval quorum governs is approved only with its approvals (% of %)',
            given, q_needed USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER proposed_actions_quorum_guard BEFORE INSERT OR UPDATE ON proposed_actions
    FOR EACH ROW EXECUTE FUNCTION lh_guard_action_quorum();

-- +goose StatementBegin
-- 5. The other members' copy of a plan shows its plan's decision, never its own.
CREATE FUNCTION lh_guard_action_shared() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    p record;
BEGIN
    SELECT pa.owner_id, pa.household_id, pa.status, pa.risk_class, pa.needs_second, pa.author_approved_at,
           pa.approvers, pa.approvals_needed, pa.vetoes_needed
      INTO p FROM proposed_actions pa WHERE pa.id = NEW.id;
    IF NOT FOUND OR p.owner_id <> NEW.owner_id OR p.household_id <> NEW.household_id THEN
        RAISE EXCEPTION 'action_shared: no plan % of this author', NEW.id USING ERRCODE = 'insufficient_privilege';
    END IF;
    NEW.status := p.status;
    NEW.risk_class := p.risk_class;
    NEW.needs_second := p.needs_second;
    NEW.author_approved_at := p.author_approved_at;
    NEW.approvers := p.approvers;
    NEW.approvals_needed := p.approvals_needed;
    NEW.vetoes_needed := p.vetoes_needed;
    -- What the other members see and approve is written once (Go never rewrites it); the mail taint only goes up.
    -- A statement without a member scope (a migration's data rewrite) is not limited.
    IF TG_OP = 'UPDATE' AND lh_user_id() IS NOT NULL THEN
        NEW.action_kind := OLD.action_kind;
        NEW.origin := OLD.origin;
        NEW.surface := OLD.surface;
        NEW.only_shared := OLD.only_shared;
        NEW.diff := OLD.diff;
        NEW.mail_taint := OLD.mail_taint OR NEW.mail_taint;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER action_shared_quorum_guard BEFORE INSERT OR UPDATE ON action_shared
    FOR EACH ROW EXECUTE FUNCTION lh_guard_action_shared();

-- +goose Down
DROP TRIGGER action_shared_quorum_guard ON action_shared;
DROP FUNCTION lh_guard_action_shared();
DROP TRIGGER proposed_actions_quorum_guard ON proposed_actions;
DROP FUNCTION lh_guard_action_quorum();
DROP FUNCTION lh_action_kind_needs_quorum(text);
DROP FUNCTION lh_action_quorum_of(jsonb, integer);
