-- Invites and household administration (docs/adr/0008-household-members.md §1, §8; owner decisions 17, 21, 22).
--
--   household_invites  an address an owner-role member invites into the household: on the first login of a
--                      verified address that matches an open invite (not accepted, revoked or expired), the
--                      app creates the member's login and binds the OIDC subject to it, as HOUSEHOLD_MEMBERS
--                      seeding binds a seeded member (identity.Service.ResolveUser). token_hash is the SHA-256
--                      of the invite link's token, which only the inviter sees, once.
--
-- An invite changes who decides (ADR 0008 §8): every plan made after a member joins asks that member, so in a
-- household with other adults an invite is a C3 plan on shared records under the approval policy
-- (identity.invite), approved by its author and decided by the other adults; in a household of one the owner
-- invites directly. The owner role alone does not add a member: the insert guard below lets a member write an
-- invite only while an approved identity.invite plan of theirs for the household names it (proposal_id) and
-- holds exactly this invite (its id, address, name, role and token hash, so a plan writes one invite, the one
-- the others approved), or while they are the household's only login, and only with the owner role. Accepting
-- is the system role's (the first login happens before a scope exists): it reads the open invites of an
-- address and records the acceptance, nothing else (column grants below). Any member revokes an open invite
-- (it only takes access away); nothing else of an invite changes once written, and a member deletes none.
--
-- A person's login stays identity's (ADR 0008 §1, review notes of wave 2): household_persons.user_id is bound
-- when the row is written (the start's fill, an invite's acceptance) and never changed by a member afterwards,
-- a person with a login is never private, and a member never deletes it (the fill writes every login's person
-- in the owner-role member's scope, so RLS alone would let that member delete the others'), so a member can
-- neither bind nor unbind another member's login nor hide a member's person from the others. The co-owned
-- UPDATE policy of household_persons stays; the trigger is the backstop of the Go rules (identity's person
-- editing).
--
-- Expand only (ADR 0011): a new table, a new trigger on household_persons that every row the previous release
-- writes (the fill's household rows, inserted once, never deleted) passes. The previous release never reads the table: it
-- binds HOUSEHOLD_MEMBERS only, so after a rollback an open invite simply waits, and a member who joined by
-- invite keeps working (an ordinary users row with a person).
-- +goose Up
CREATE TABLE household_invites (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    email        text NOT NULL CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254
                                      AND email ~ '^[^@[:space:]]+@[^@[:space:]]+$'),
    display_name text NOT NULL DEFAULT '' CHECK (length(display_name) <= 100),
    role         text NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member')),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    expires_at   timestamptz NOT NULL,
    -- The approved identity.invite plan that wrote the row; NULL: nobody else was asked (a household of one).
    proposal_id  uuid,
    accepted_at  timestamptz,
    accepted_by  uuid REFERENCES users (id),
    revoked_at   timestamptz,
    revoked_by   uuid REFERENCES users (id),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT household_invites_accepted CHECK ((accepted_at IS NULL) = (accepted_by IS NULL)),
    CONSTRAINT household_invites_revoked CHECK ((revoked_at IS NULL) = (revoked_by IS NULL)),
    CONSTRAINT household_invites_closed CHECK (accepted_at IS NULL OR revoked_at IS NULL),
    CONSTRAINT household_invites_expiry CHECK (expires_at > created_at)
);
CREATE INDEX household_invites_household_idx ON household_invites (household_id, created_at);
CREATE INDEX household_invites_open_email_idx ON household_invites (email) WHERE accepted_at IS NULL AND revoked_at IS NULL;

SELECT lh_enable_rls('household_invites');

-- A revocation is any member's: household rows, co-owned like household_persons; lh_guard_owner keeps owner,
-- household and visibility, the guard below everything but the revocation.
CREATE POLICY household_invites_update_household ON household_invites FOR UPDATE
    USING (household_id = (SELECT lh_household_id()) AND (SELECT lh_user_id()) IS NOT NULL)
    WITH CHECK (household_id = (SELECT lh_household_id()));

CREATE TRIGGER household_invites_touch BEFORE UPDATE ON household_invites
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose StatementBegin
CREATE FUNCTION lh_household_invites_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF lh_user_id() IS NULL THEN
        -- the system role records an acceptance (its column grants say what it may write)
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        END IF;
        RETURN NEW;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'household_invites: an invite is revoked, never deleted' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.accepted_at IS NOT NULL OR NEW.revoked_at IS NOT NULL THEN
            RAISE EXCEPTION 'household_invites: a new invite is open' USING ERRCODE = 'check_violation';
        END IF;
        IF NOT EXISTS (SELECT 1 FROM users WHERE id = lh_user_id() AND household_id = NEW.household_id AND role = 'owner') THEN
            RAISE EXCEPTION 'household_invites: only a member with the owner role invites'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        IF NEW.proposal_id IS NULL THEN
            IF EXISTS (SELECT 1 FROM users WHERE household_id = NEW.household_id AND id <> lh_user_id()) THEN
                RAISE EXCEPTION 'household_invites: in a household with other members an invite needs their approval'
                    USING ERRCODE = 'insufficient_privilege';
            END IF;
        ELSIF NOT EXISTS (SELECT 1 FROM proposed_actions p
                           WHERE p.id = NEW.proposal_id AND p.owner_id = lh_user_id() AND p.household_id = NEW.household_id
                             AND p.action_kind = 'identity.invite' AND p.status = 'approved'
                             -- exactly the invite the others approved, and once: the plan names the row's key
                             AND p.params ->> 'invite_id' = NEW.id::text AND p.params ->> 'email' = NEW.email
                             AND p.params ->> 'display_name' = NEW.display_name AND p.params ->> 'role' = NEW.role
                             AND p.params ->> 'token_hash' = encode(NEW.token_hash, 'hex')) THEN
            RAISE EXCEPTION 'household_invites: an invite is written only by its approved plan'
                USING ERRCODE = 'insufficient_privilege';
        END IF;
        RETURN NEW;
    END IF;
    IF (NEW.email, NEW.display_name, NEW.role, NEW.token_hash, NEW.expires_at, NEW.proposal_id, NEW.accepted_at,
        NEW.accepted_by, NEW.created_at)
       IS DISTINCT FROM (OLD.email, OLD.display_name, OLD.role, OLD.token_hash, OLD.expires_at, OLD.proposal_id,
        OLD.accepted_at, OLD.accepted_by, OLD.created_at) THEN
        RAISE EXCEPTION 'household_invites: a member only revokes an invite' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF OLD.revoked_at IS NOT NULL AND (NEW.revoked_at, NEW.revoked_by) IS DISTINCT FROM (OLD.revoked_at, OLD.revoked_by) THEN
        RAISE EXCEPTION 'household_invites: a revocation stays' USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF NEW.revoked_by IS NOT NULL AND OLD.revoked_by IS NULL AND NEW.revoked_by <> lh_user_id() THEN
        RAISE EXCEPTION 'household_invites: a member revokes in their own name' USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER household_invites_guard BEFORE INSERT OR UPDATE OR DELETE ON household_invites
    FOR EACH ROW EXECUTE FUNCTION lh_household_invites_guard();

-- The first login reads the open invites of its verified address and records the acceptance as the system role
-- (before a scope exists, as the binding of a seeded member does on users); the invite link's page reads its invite
-- by the token's hash.
GRANT SELECT (email, role, display_name, expires_at, accepted_at, revoked_at, created_at, token_hash) ON household_invites TO lifeholder_system;
GRANT UPDATE (accepted_at, accepted_by) ON household_invites TO lifeholder_system;

-- A person's login is bound when the person is written and stays: a member never changes user_id, never
-- deletes a login's person, and a person with a login is household-visible.
-- +goose StatementBegin
CREATE FUNCTION lh_household_persons_login_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.user_id IS NOT NULL AND lh_user_id() IS NOT NULL THEN
            RAISE EXCEPTION 'household_persons: the person of a login stays' USING ERRCODE = 'insufficient_privilege';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.user_id IS NOT NULL AND NEW.visibility <> 'household' THEN
        RAISE EXCEPTION 'household_persons: a person with a login is visible to the household'
            USING ERRCODE = 'check_violation';
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.user_id IS DISTINCT FROM OLD.user_id AND lh_user_id() IS NOT NULL THEN
        RAISE EXCEPTION 'household_persons: the login of a person is bound when it is written and never changes'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER household_persons_login_guard BEFORE INSERT OR UPDATE OR DELETE ON household_persons
    FOR EACH ROW EXECUTE FUNCTION lh_household_persons_login_guard();

-- +goose Down
DROP TRIGGER household_persons_login_guard ON household_persons;
DROP FUNCTION lh_household_persons_login_guard();
DROP TABLE household_invites;
DROP FUNCTION lh_household_invites_guard();
