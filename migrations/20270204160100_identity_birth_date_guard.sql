-- A login's birth date is that person's (owner decision 23, roadmap T8; docs/adr/0008-household-members.md §1): only
-- the person sets it, or another member through an approved identity.birth_date plan that the person approved
-- themselves (identity's UpdatePerson and BirthDateAction). A tax system may read the date for the person's own
-- assessment (age-related allowances, ADR 0006 §4), so another member cannot change it alone. The co-owned UPDATE
-- policy of household_persons stays; the guard is the backstop of the Go rule, as household_persons_login_guard is
-- for the login. The birth date of a person without a login stays any member's, and the system role (the fill, an
-- invite's acceptance) never writes one.
--
-- Expand only (ADR 0011): a new trigger. The previous release lets any member set another login's birth date
-- (UpdatePerson); after a rollback that call fails with this guard's error and nothing changes, which is the rule
-- this release states. No row the previous release writes otherwise is refused: the fill and an invite's
-- acceptance insert persons, and the guard reads only updates of the birth date.
-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION lh_household_persons_birth_date_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF lh_user_id() IS NULL OR NEW.user_id IS NULL OR NEW.user_id = lh_user_id()
       OR NEW.birth_date IS NOT DISTINCT FROM OLD.birth_date THEN
        RETURN NEW;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM proposed_actions p
                    WHERE p.owner_id = lh_user_id() AND p.household_id = NEW.household_id
                      AND p.action_kind = 'identity.birth_date' AND p.status = 'approved'
                      AND p.params ->> 'person_id' = NEW.id::text AND p.params ->> 'approver' = NEW.user_id::text
                      AND (p.params ->> 'birth_date') IS NOT DISTINCT FROM to_char(NEW.birth_date, 'YYYY-MM-DD')
                      AND EXISTS (SELECT 1 FROM action_reactions r
                                   WHERE r.proposal_id = p.id AND r.owner_id = NEW.user_id AND r.kind = 'approval')) THEN
        RAISE EXCEPTION 'household_persons: a login''s birth date is set by that person or by a plan they approved'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER household_persons_birth_date_guard BEFORE UPDATE OF birth_date ON household_persons
    FOR EACH ROW EXECUTE FUNCTION lh_household_persons_birth_date_guard();

-- +goose Down
DROP TRIGGER household_persons_birth_date_guard ON household_persons;
DROP FUNCTION lh_household_persons_birth_date_guard();
