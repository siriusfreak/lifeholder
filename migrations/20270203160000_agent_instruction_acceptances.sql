-- Which version of a shared standing instruction each member's agent follows (owner decision D1:
-- an instruction the spouse edited must not steer my agent until I accept it).
--
-- agent_instruction_acceptances: one row per member and instruction, private to the member:
-- accepted_version is the version their agents follow (NULL: never accepted, so not followed),
-- rejected_version the newest version they turned down (it stops waiting in «Нужно решить»).
-- The author's own saves are accepted for the author by the save itself. A private instruction
-- needs none: only its owner sees and saves it.
-- +goose Up
CREATE TABLE agent_instruction_acceptances (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    instruction_id   uuid NOT NULL REFERENCES agent_instructions (id) ON DELETE CASCADE,
    accepted_version integer CHECK (accepted_version > 0),
    rejected_version integer CHECK (rejected_version > 0),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instruction_id, owner_id)
);
SELECT lh_enable_rls('agent_instruction_acceptances');
CREATE TRIGGER agent_instruction_acceptances_touch BEFORE UPDATE ON agent_instruction_acceptances
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON agent_instruction_acceptances TO lifeholder_backup;

-- The instructions saved so far: whoever saved the current version follows it.
INSERT INTO agent_instruction_acceptances (owner_id, household_id, instruction_id, accepted_version)
SELECT edited_by, household_id, id, version FROM agent_instructions;

-- +goose Down
DROP TABLE agent_instruction_acceptances;
