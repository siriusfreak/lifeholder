-- Approval quorum, contract step (docs/adr/0008-household-members.md §2; roadmap T10, wave 1's H2 named it). A
-- rollback boundary: proposed_actions.needs_second and action_shared.needs_second go. The quorum columns
-- (approvers, approvals_needed, vetoes_needed) are the whole record of who must approve; "needs a second approval"
-- is approvals_needed > 0.
--
-- 1. Plans in the shape of the release before the quorum (needs_second alone: no approvers, no counts; written
--    before wave 1, or by that release after a rollback) get the quorum the code has read them with until now
--    (actions.storedQuorum): the household's other users, oldest first, one approval of them, one veto stops it (in a
--    one-member household: nobody, 0 and 0). Every status: an executed plan keeps showing what it needed. The guard
--    triggers are off for these statements only (they fix a quorum once a plan has one; a migration's rewrite is what
--    their rule 2b exempts too), the touch triggers keep updated_at, and the other members' copies (action_shared)
--    take the same columns.
-- 2. The guard functions (lh_guard_action_quorum, lh_guard_action_shared) and the sync (lh_action_shared_sync) are
--    replaced by versions without the column and without the legacy shape; the columns are dropped.
--
-- FORCE ROW LEVEL SECURITY is lifted on the three tables read or written (ADR 0011 §2).
-- +goose Up
ALTER TABLE users NO FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE action_shared NO FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions DISABLE TRIGGER proposed_actions_quorum_guard;
ALTER TABLE proposed_actions DISABLE TRIGGER proposed_actions_touch;
ALTER TABLE proposed_actions DISABLE TRIGGER proposed_actions_shared_sync;
ALTER TABLE action_shared DISABLE TRIGGER action_shared_quorum_guard;
ALTER TABLE action_shared DISABLE TRIGGER action_shared_touch;

WITH legacy AS (
    SELECT p.id, COALESCE((SELECT array_agg(u.id ORDER BY u.created_at, u.id) FROM users u
                            WHERE u.household_id = p.household_id AND u.id <> p.owner_id), '{}') AS others
      FROM proposed_actions p
     WHERE p.needs_second AND p.approvals_needed = 0 AND p.vetoes_needed = 0 AND cardinality(p.approvers) = 0)
UPDATE proposed_actions p
   SET approvers = l.others,
       approvals_needed = least(1, cardinality(l.others)),
       vetoes_needed = least(1, cardinality(l.others))
  FROM legacy l
 WHERE l.id = p.id;

UPDATE action_shared s
   SET approvers = p.approvers, approvals_needed = p.approvals_needed, vetoes_needed = p.vetoes_needed
  FROM proposed_actions p
 WHERE p.id = s.id AND s.needs_second AND s.approvals_needed = 0 AND s.vetoes_needed = 0 AND cardinality(s.approvers) = 0
   AND (s.approvers, s.approvals_needed, s.vetoes_needed) IS DISTINCT FROM (p.approvers, p.approvals_needed, p.vetoes_needed);

ALTER TABLE action_shared ENABLE TRIGGER action_shared_touch;
ALTER TABLE action_shared ENABLE TRIGGER action_shared_quorum_guard;
ALTER TABLE proposed_actions ENABLE TRIGGER proposed_actions_shared_sync;
ALTER TABLE proposed_actions ENABLE TRIGGER proposed_actions_touch;
ALTER TABLE proposed_actions ENABLE TRIGGER proposed_actions_quorum_guard;
ALTER TABLE action_shared FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions FORCE ROW LEVEL SECURITY;
ALTER TABLE users FORCE ROW LEVEL SECURITY;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_action_shared_sync() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    UPDATE action_shared SET status = NEW.status, error = NEW.error, risk_class = NEW.risk_class,
        decided_by = NEW.decided_by, consent = NEW.consent,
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
-- 20270204180000's guard without needs_second and the shape of the release before the quorum (rules 1-4 there).
CREATE OR REPLACE FUNCTION lh_guard_action_quorum() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    governed boolean := NEW.risk_class IS NOT DISTINCT FROM 'C3' AND NEW.shared;
    others uuid[];
    pol jsonb;
    want record;
    vetoers uuid[];
    given integer;
BEGIN
    -- 2. A quorum, once a plan has one, is fixed.
    IF TG_OP = 'UPDATE'
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0)
       AND (NEW.approvers, NEW.approvals_needed, NEW.vetoes_needed)
                IS DISTINCT FROM (OLD.approvers, OLD.approvals_needed, OLD.vetoes_needed) THEN
        RAISE EXCEPTION 'proposed_actions: the approval quorum of a plan is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- 2b. So is what its approvers approve; a statement without a member scope (a migration's data rewrite) is not
    -- limited.
    IF TG_OP = 'UPDATE' AND lh_user_id() IS NOT NULL
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0)
       AND ((NEW.owner_id, NEW.household_id, NEW.action_kind, NEW.params, NEW.diff, NEW.preview, NEW.preview_digest)
                IS DISTINCT FROM
            (OLD.owner_id, OLD.household_id, OLD.action_kind, OLD.params, OLD.diff, OLD.preview, OLD.preview_digest)) THEN
        RAISE EXCEPTION 'proposed_actions: what a plan under the approval quorum does is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;

    -- 1. The quorum a plan takes when the quorum starts to govern it is the household's.
    IF governed AND (TG_OP = 'INSERT' OR NOT (OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared)) THEN
        SELECT COALESCE(array_agg(u.id), '{}') INTO others
          FROM users u WHERE u.household_id = NEW.household_id AND u.id <> NEW.owner_id;
        SELECT h.approval_policy INTO pol FROM households h WHERE h.id = NEW.household_id;
        IF NOT FOUND OR cardinality(others) > 20 THEN
            RAISE EXCEPTION 'proposed_actions: no approval quorum for this plan' USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT * INTO want FROM lh_action_quorum_of(pol, cardinality(others));
        IF NOT (NEW.approvers @> others AND others @> NEW.approvers
                AND cardinality(NEW.approvers) = cardinality(others)
                AND NEW.approvals_needed = want.needed AND NEW.vetoes_needed = want.vetoes) THEN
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
    IF NOT (governed OR NEW.approvals_needed > 0) OR NEW.approvals_needed = 0 THEN
        RETURN NEW;
    END IF;
    SELECT COALESCE(array_agg(DISTINCT r.owner_id), '{}') INTO vetoers
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'veto' AND r.owner_id = ANY (NEW.approvers);
    SELECT count(DISTINCT r.owner_id) INTO given
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'approval' AND r.owner_id = ANY (NEW.approvers)
       AND NOT r.owner_id = ANY (vetoers);
    IF NEW.author_approved_at IS NULL OR given < NEW.approvals_needed
       OR (NEW.vetoes_needed > 0 AND cardinality(vetoers) >= NEW.vetoes_needed) THEN
        RAISE EXCEPTION 'proposed_actions: a plan the approval quorum governs is approved only with its approvals (% of %)',
            given, NEW.approvals_needed USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_action_shared() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    p record;
BEGIN
    SELECT pa.owner_id, pa.household_id, pa.status, pa.risk_class, pa.author_approved_at,
           pa.approvers, pa.approvals_needed, pa.vetoes_needed
      INTO p FROM proposed_actions pa WHERE pa.id = NEW.id;
    IF NOT FOUND OR p.owner_id <> NEW.owner_id OR p.household_id <> NEW.household_id THEN
        RAISE EXCEPTION 'action_shared: no plan % of this author', NEW.id USING ERRCODE = 'insufficient_privilege';
    END IF;
    NEW.status := p.status;
    NEW.risk_class := p.risk_class;
    NEW.author_approved_at := p.author_approved_at;
    NEW.approvers := p.approvers;
    NEW.approvals_needed := p.approvals_needed;
    NEW.vetoes_needed := p.vetoes_needed;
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

ALTER TABLE action_shared DROP COLUMN needs_second;
ALTER TABLE proposed_actions DROP COLUMN needs_second;

-- +goose Down
-- The column again, filled from the quorum (what this release's predecessor wrote), and the functions that read it.
ALTER TABLE proposed_actions ADD COLUMN needs_second boolean NOT NULL DEFAULT false;
ALTER TABLE action_shared ADD COLUMN needs_second boolean NOT NULL DEFAULT false;
ALTER TABLE proposed_actions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE action_shared NO FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions DISABLE TRIGGER proposed_actions_touch;
ALTER TABLE action_shared DISABLE TRIGGER action_shared_touch;
UPDATE proposed_actions SET needs_second = true WHERE approvals_needed > 0;
UPDATE action_shared SET needs_second = true WHERE approvals_needed > 0;
ALTER TABLE action_shared ENABLE TRIGGER action_shared_touch;
ALTER TABLE proposed_actions ENABLE TRIGGER proposed_actions_touch;
ALTER TABLE action_shared FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions FORCE ROW LEVEL SECURITY;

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
        mail_taint = mail_taint OR COALESCE((NEW.provenance ->> 'mail_taint')::boolean, false),
        approvals_needed = NEW.approvals_needed, approvers = NEW.approvers, vetoes_needed = NEW.vetoes_needed
    WHERE id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_action_shared() RETURNS trigger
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_action_quorum() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    governed boolean := NEW.risk_class IS NOT DISTINCT FROM 'C3' AND NEW.shared;
    others uuid[];
    pol jsonb;
    want record;
    vetoers uuid[];
    given integer;
BEGIN
    IF TG_OP = 'UPDATE'
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0 OR OLD.needs_second)
       AND ((NEW.approvers, NEW.approvals_needed, NEW.vetoes_needed)
                IS DISTINCT FROM (OLD.approvers, OLD.approvals_needed, OLD.vetoes_needed)
            OR (OLD.needs_second AND NOT NEW.needs_second)) THEN
        RAISE EXCEPTION 'proposed_actions: the approval quorum of a plan is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF TG_OP = 'UPDATE' AND lh_user_id() IS NOT NULL
       AND ((OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared) OR OLD.approvals_needed > 0 OR OLD.needs_second)
       AND ((NEW.owner_id, NEW.household_id, NEW.action_kind, NEW.params, NEW.diff, NEW.preview, NEW.preview_digest)
                IS DISTINCT FROM
            (OLD.owner_id, OLD.household_id, OLD.action_kind, OLD.params, OLD.diff, OLD.preview, OLD.preview_digest)) THEN
        RAISE EXCEPTION 'proposed_actions: what a plan under the approval quorum does is fixed when it is made'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF governed AND (TG_OP = 'INSERT' OR NOT (OLD.risk_class IS NOT DISTINCT FROM 'C3' AND OLD.shared)) THEN
        SELECT COALESCE(array_agg(u.id), '{}') INTO others
          FROM users u WHERE u.household_id = NEW.household_id AND u.id <> NEW.owner_id;
        SELECT h.approval_policy INTO pol FROM households h WHERE h.id = NEW.household_id;
        IF NOT FOUND OR cardinality(others) > 20 THEN
            RAISE EXCEPTION 'proposed_actions: no approval quorum for this plan' USING ERRCODE = 'insufficient_privilege';
        END IF;
        SELECT * INTO want FROM lh_action_quorum_of(pol, cardinality(others));
        IF NOT (NEW.approvers @> others AND others @> NEW.approvers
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
    IF lh_action_kind_needs_quorum(NEW.action_kind) AND NOT governed THEN
        RAISE EXCEPTION 'proposed_actions: a plan of kind % is approved only as C3 on shared records', NEW.action_kind
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF NOT (governed OR NEW.approvals_needed > 0) OR NEW.approvals_needed = 0 THEN
        RETURN NEW;
    END IF;
    SELECT COALESCE(array_agg(DISTINCT r.owner_id), '{}') INTO vetoers
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'veto' AND r.owner_id = ANY (NEW.approvers);
    SELECT count(DISTINCT r.owner_id) INTO given
      FROM action_reactions r
     WHERE r.proposal_id = NEW.id AND r.kind = 'approval' AND r.owner_id = ANY (NEW.approvers)
       AND NOT r.owner_id = ANY (vetoers);
    IF NEW.author_approved_at IS NULL OR given < NEW.approvals_needed
       OR (NEW.vetoes_needed > 0 AND cardinality(vetoers) >= NEW.vetoes_needed) THEN
        RAISE EXCEPTION 'proposed_actions: a plan the approval quorum governs is approved only with its approvals (% of %)',
            given, NEW.approvals_needed USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
