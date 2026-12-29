-- Proposed actions: the single mutation log for agent, rule and chat initiated changes (§9.3).
-- +goose Up
CREATE TABLE proposed_actions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    action_kind  text NOT NULL CHECK (action_kind ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    params       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(params) = 'object'),
    origin       text NOT NULL CHECK (origin IN ('chat', 'rule', 'agent')),
    origin_ref   text,                                  -- chat message / rule run id, opaque
    status       text NOT NULL DEFAULT 'proposed'
                 CHECK (status IN ('proposed', 'approved', 'rejected', 'executed', 'reverted', 'failed')),
    result       jsonb,                                 -- what Execute returned; Revert reads it
    error        text,                                  -- redacted, safe to show
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz,
    executed_at  timestamptz,
    reverted_at  timestamptz
);
CREATE INDEX proposed_actions_owner_status_idx ON proposed_actions (owner_id, status, created_at DESC);

SELECT lh_enable_rls('proposed_actions');
CREATE TRIGGER proposed_actions_touch BEFORE UPDATE ON proposed_actions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE ON proposed_actions TO lifeholder_app;
REVOKE DELETE ON proposed_actions FROM lifeholder_app;   -- the log is never deleted by the app
GRANT SELECT ON proposed_actions TO lifeholder_backup;

-- +goose Down
DROP TABLE proposed_actions;
