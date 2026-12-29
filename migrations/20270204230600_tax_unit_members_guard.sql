-- Who belongs to a tax unit (docs/adr/0006-tax-system-seam.md §5, the open item of wave 6's final review; roadmap
-- T10). Part of the contract release: several units per household year are possible from now on
-- (20270204230200), and the unit's members are who may read its shared aggregates (T9b, owner decision #27), so
-- membership needs a writer the database trusts:
--
--   * A member row is written only by the engine's derivation: in the transaction that creates its unit, by the
--     unit's creator (the year's owner, tax.linkYearUnit), or by a statement without a member scope (the system
--     role, a migration). "The transaction that creates it" is the unit's created_at = now(), which no member can
--     move (below).
--   * Or through a plan the added person approves (owner decisions #21 and #23): the transaction names, in
--     lh.tax_unit_member_plan, an approved plan of kind tax.unit_member of the writer for this household whose
--     params name the unit and the person; the person has a login, and that login approved it (as its author, or
--     with an approval reaction and no veto), and so did every login already in the unit: the added person reads
--     their shared aggregates from then on, so a third adult cannot add themselves with another adult's approval
--     alone. The kind is one the quorum governs (lh_action_kind_needs_quorum), so
--     the household's other adults approve it too and its params are fixed once made. No code writes such a plan
--     yet; a person without a login joins a unit only through the derivation.
--   * A stored unit never changes (ADR 0006 §4): no member scope updates a tax_units or tax_unit_members row.
--   * A member row has its unit's visibility (final review of wave 7d): a private member of a household unit is one
--     the household's other logins cannot see, so tax.findUnit would match the unit to a derivation without that
--     member and link another login's year to a unit with a hidden reader.
--
-- The RESTRICTIVE read policy of 20270204220000 and the service's own check (tax.listUnitFacts) also require the
-- member's period (from_date, to_date) to overlap the aggregate's year: a partner who left the unit reads none of its
-- later years. Every stored member row has both dates NULL (the German derivation never sets them), so every
-- household reads what it read.
--
-- Every function and trigger is CREATE OR REPLACE: this release's rollback is a restore of the dump taken before it
-- (pg_restore --clean --if-exists over the live database), which drops what the dump holds and leaves this file's
-- functions behind, so the next upgrade must not stop here with five of seven contract files already applied.
-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_action_kind_needs_quorum(kind text) RETURNS boolean
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$ SELECT kind IN ('actions.approval_policy', 'identity.invite', 'identity.relationship', 'identity.birth_date',
                      'tax.unit_member') $$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Whether login p_who approved plan p_plan: as its author, or with an approval reaction and no veto.
CREATE OR REPLACE FUNCTION lh_tax_unit_plan_approved_by(p_plan uuid, p_author uuid, p_author_approved_at timestamptz, p_who uuid)
RETURNS boolean
LANGUAGE sql STABLE
AS $$
    SELECT (p_author = p_who AND p_author_approved_at IS NOT NULL)
        OR (EXISTS (SELECT 1 FROM action_reactions r WHERE r.proposal_id = p_plan AND r.owner_id = p_who AND r.kind = 'approval')
            AND NOT EXISTS (SELECT 1 FROM action_reactions r WHERE r.proposal_id = p_plan AND r.owner_id = p_who
                               AND r.kind = 'veto'))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_tax_unit_member() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    plan_s text := current_setting('lh.tax_unit_member_plan', true);
    added uuid;
BEGIN
    IF lh_user_id() IS NULL THEN
        RETURN NEW; -- the system role, a migration
    END IF;
    IF TG_OP = 'UPDATE' THEN
        RAISE EXCEPTION 'tax_unit_members: a stored unit never changes' USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- A member row is as visible as its unit: a private row in a household unit would be a member the other logins
    -- do not see, so the engine's comparison with the derived unit (tax.findUnit) and the check of every login
    -- already in the unit (below) would both miss it, and a year would link a unit with a hidden reader.
    IF NOT EXISTS (SELECT 1 FROM tax_units u WHERE u.id = NEW.tax_unit_id AND u.visibility = NEW.visibility) THEN
        RAISE EXCEPTION 'tax_unit_members: a member row has its unit''s visibility' USING ERRCODE = 'insufficient_privilege';
    END IF;
    -- The derivation: the unit's creator, in the transaction that created it.
    IF NEW.owner_id = lh_user_id() AND EXISTS (
        SELECT 1 FROM tax_units u WHERE u.id = NEW.tax_unit_id AND u.owner_id = lh_user_id() AND u.created_at = now()) THEN
        RETURN NEW;
    END IF;
    -- A plan the added person approved.
    SELECT hp.user_id INTO added FROM household_persons hp WHERE hp.id = NEW.person_id;
    IF added IS NOT NULL AND plan_s IS NOT NULL
       AND plan_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
       AND EXISTS (SELECT 1 FROM proposed_actions p
                    WHERE p.id = plan_s::uuid AND p.owner_id = lh_user_id() AND p.household_id = NEW.household_id
                      AND p.action_kind = 'tax.unit_member' AND p.status = 'approved'
                      AND p.params ->> 'tax_unit_id' = NEW.tax_unit_id::text
                      AND p.params ->> 'person_id' = NEW.person_id::text
                      AND lh_tax_unit_plan_approved_by(p.id, p.owner_id, p.author_approved_at, added)
                      -- and every login already in the unit, whose aggregates the added person reads from now on
                      AND NOT EXISTS (SELECT 1 FROM tax_unit_members m JOIN household_persons mp ON mp.id = m.person_id
                                       WHERE m.tax_unit_id = NEW.tax_unit_id AND mp.user_id IS NOT NULL AND mp.user_id <> added
                                         AND NOT lh_tax_unit_plan_approved_by(p.id, p.owner_id, p.author_approved_at, mp.user_id))) THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'tax_unit_members: a person joins a tax unit only through its derivation or a plan that person approved'
        USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER tax_unit_members_guard BEFORE INSERT OR UPDATE ON tax_unit_members
    FOR EACH ROW EXECUTE FUNCTION lh_guard_tax_unit_member();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_guard_tax_unit() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF lh_user_id() IS NOT NULL THEN
        RAISE EXCEPTION 'tax_units: a stored unit never changes' USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER tax_units_guard BEFORE UPDATE ON tax_units FOR EACH ROW EXECUTE FUNCTION lh_guard_tax_unit();

DROP POLICY tax_unit_facts_unit_members ON tax_unit_facts;
CREATE POLICY tax_unit_facts_unit_members ON tax_unit_facts AS RESTRICTIVE FOR SELECT
    USING (owner_id = (SELECT lh_user_id()) OR EXISTS (
        SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
        WHERE m.tax_unit_id = tax_unit_facts.tax_unit_id AND hp.user_id = (SELECT lh_user_id())
          AND (m.from_date IS NULL OR m.from_date <= make_date(tax_unit_facts.year, 12, 31))
          AND (m.to_date IS NULL OR m.to_date >= make_date(tax_unit_facts.year, 1, 1))));

-- +goose Down
DROP POLICY tax_unit_facts_unit_members ON tax_unit_facts;
CREATE POLICY tax_unit_facts_unit_members ON tax_unit_facts AS RESTRICTIVE FOR SELECT
    USING (owner_id = (SELECT lh_user_id()) OR EXISTS (
        SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
        WHERE m.tax_unit_id = tax_unit_facts.tax_unit_id AND hp.user_id = (SELECT lh_user_id())));
DROP TRIGGER tax_units_guard ON tax_units;
DROP FUNCTION lh_guard_tax_unit();
DROP TRIGGER tax_unit_members_guard ON tax_unit_members;
DROP FUNCTION lh_guard_tax_unit_member();
DROP FUNCTION lh_tax_unit_plan_approved_by(uuid, uuid, timestamptz, uuid);
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_action_kind_needs_quorum(kind text) RETURNS boolean
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$ SELECT kind IN ('actions.approval_policy', 'identity.invite', 'identity.relationship', 'identity.birth_date') $$;
-- +goose StatementEnd
