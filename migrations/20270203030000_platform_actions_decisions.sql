-- Decisions on agent plans (AGENT-FIRST §1.1–§1.6, §2.2, §2.3; A0.1–A0.3).
--
-- proposed_actions gets what the server knows about a plan, kept apart from the agent's summary:
--   session_id    the agent session (agent_sessions) that made it; NULL for rules and the app
--   plan_group    a scenario key (close_month:2026-10): a newer schedule plan of the same group
--                 supersedes the older open one
--   diff          the typed field diff the server built from the stored preview (or the params of
--                 a proposal without one): [{entity, id, label, field, before, after, reason,
--                 shared, free_text}]
--   risk_class    R/P/C1/C2/C3/X, computed by the server from the diff and the session and only
--                 ever raised; risk_reasons say why (shared_record, many_records, ...)
--   approval      agent_apply (an MCP client may apply it after the person agreed in the
--                 conversation) or human_in_app (only the author, in the app)
--   needs_second  C3 on shared records: the spouse approves too (author_approved_at = the author's)
--   provenance    the session's server-computed read_untrusted, sources and mail_taint at plan time
--   cites         instruction_id@version / rule ids the plan cites
--   decided_by, consent (app / conversation / policy), decision_note (the person's reason, to the agent)
--   expires_at    every origin: MCP plans 30 minutes, everything else 7 days
--   revert_report what a revert did: {reverted, skipped: [{ref, reason}], not_undone: [...]}
--   reverted_by   the member who reverted (the author or, on shared records, the spouse)
-- New values: status superseded; origin schedule (a scheduled run) and user (a person's edit of a
-- plan). A scheduled run never applies anything itself: its plans have no consent but the app's.
--
-- action_shared is the spouse's view of a plan that touches household-visible records (§2.3): the
-- diff rows of shared records only, the author, class, state and consent, never the agent's summary,
-- the params, the other rows or the session. A plan of a mail-tainted session is invisible to the
-- spouse until the author approved it, and then shows only «private source». The author's
-- transactions write it (insert with the plan, a trigger mirrors every state change), so it
-- cannot drift from the plan.
--
-- action_reactions are the spouse's answers to a shared plan: objection (shown to the author
-- before the decision), approval (the second approval of C3), veto (rejects a C3 plan waiting for
-- the second approval) and revert (who reverted it). Household-visible; a trigger lets only a
-- member who sees the shared plan react, and never the author with approval, veto or revert.
-- +goose Up
ALTER TABLE proposed_actions
    ADD COLUMN session_id uuid REFERENCES agent_sessions (id),
    ADD COLUMN plan_group text CHECK (length(plan_group) BETWEEN 1 AND 120),
    ADD COLUMN diff jsonb CHECK (diff IS NULL OR jsonb_typeof(diff) = 'array'),
    ADD COLUMN risk_class text CHECK (risk_class IN ('R', 'P', 'C1', 'C2', 'C3', 'X')),
    ADD COLUMN risk_reasons text[] NOT NULL DEFAULT '{}',
    ADD COLUMN approval text CHECK (approval IN ('agent_apply', 'human_in_app')),
    ADD COLUMN needs_second boolean NOT NULL DEFAULT false,
    ADD COLUMN shared boolean NOT NULL DEFAULT false,
    ADD COLUMN provenance jsonb CHECK (provenance IS NULL OR jsonb_typeof(provenance) = 'object'),
    ADD COLUMN cites text[] NOT NULL DEFAULT '{}',
    ADD COLUMN decided_by uuid REFERENCES users (id),
    ADD COLUMN consent text CHECK (consent IN ('app', 'conversation', 'policy')),
    ADD COLUMN decision_note text CHECK (length(decision_note) <= 500),
    ADD COLUMN author_approved_at timestamptz,
    ADD COLUMN expires_at timestamptz,
    ADD COLUMN revert_report jsonb CHECK (revert_report IS NULL OR jsonb_typeof(revert_report) = 'object'),
    ADD COLUMN reverted_by uuid REFERENCES users (id);

ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_status_check;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_status_check
    CHECK (status IN ('proposed', 'approved', 'rejected', 'executed', 'reverted', 'failed', 'superseded'));
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_origin_check;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_origin_check
    CHECK (origin IN ('chat', 'rule', 'agent', 'mcp', 'schedule', 'user'));
-- A scheduled run only plans (ag-schedule-autonomy: nothing); consent in the conversation is an MCP
-- client's apply_changes.
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_schedule_consent_check
    CHECK (origin <> 'schedule' OR consent IS NULL OR consent = 'app');
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_conversation_check
    CHECK (consent IS DISTINCT FROM 'conversation' OR origin = 'mcp');
CREATE INDEX proposed_actions_session_idx ON proposed_actions (session_id, executed_at DESC) WHERE session_id IS NOT NULL;
CREATE INDEX proposed_actions_expiry_idx ON proposed_actions (owner_id, expires_at) WHERE status = 'proposed';
CREATE INDEX proposed_actions_group_idx ON proposed_actions (owner_id, plan_group) WHERE status = 'proposed' AND plan_group IS NOT NULL;

-- +goose StatementBegin
-- An approved plan a person edited (origin user) is the person's change in the history.
CREATE OR REPLACE FUNCTION lh_history_actor(OUT actor text, OUT run uuid, OUT label text)
LANGUAGE plpgsql STABLE
AS $$
DECLARE
    run_s text := current_setting('lh.run_id', true);
BEGIN
    actor := COALESCE(NULLIF(current_setting('lh.actor', true), ''), 'system');
    label := left(NULLIF(current_setting('lh.run_label', true), ''), 120);
    IF run_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
        run := run_s::uuid;
    END IF;
    IF actor = 'action' THEN
        actor := NULL;
        SELECT CASE p.origin WHEN 'rule' THEN 'pipeline' WHEN 'mcp' THEN 'mcp' WHEN 'user' THEN 'user' ELSE 'agent' END INTO actor
          FROM proposed_actions p WHERE p.id = run;
        actor := COALESCE(actor, 'agent');
    ELSIF actor NOT IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system') THEN
        actor := 'system';
    END IF;
END
$$;
-- +goose StatementEnd

CREATE TABLE action_shared (
    id                 uuid PRIMARY KEY REFERENCES proposed_actions (id),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    action_kind        text NOT NULL,
    origin             text NOT NULL,
    surface            text NOT NULL DEFAULT '' CHECK (surface IN ('', 'mcp', 'chat', 'schedule', 'rule')),
    risk_class         text CHECK (risk_class IN ('R', 'P', 'C1', 'C2', 'C3', 'X')),
    needs_second       boolean NOT NULL DEFAULT false,
    mail_taint         boolean NOT NULL DEFAULT false,
    -- Every changed record is household-visible: only then may the spouse revert the plan.
    only_shared        boolean NOT NULL,
    diff               jsonb NOT NULL CHECK (jsonb_typeof(diff) = 'array'),
    status             text NOT NULL,
    error              text,
    decided_by         uuid REFERENCES users (id),
    consent            text,
    author_approved_at timestamptz,
    decided_at         timestamptz,
    executed_at        timestamptz,
    reverted_at        timestamptz,
    reverted_by        uuid REFERENCES users (id),
    expires_at         timestamptz,
    revert_report      jsonb,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX action_shared_household_idx ON action_shared (household_id, status, created_at DESC);
ALTER TABLE action_shared ENABLE ROW LEVEL SECURITY;
ALTER TABLE action_shared FORCE ROW LEVEL SECURITY;
-- The spouse sees a shared plan unless it came from a mail-tainted session and its author has not
-- approved it yet.
CREATE POLICY action_shared_select ON action_shared FOR SELECT
    USING (household_id = (SELECT lh_household_id())
           AND (owner_id = (SELECT lh_user_id()) OR NOT mail_taint OR author_approved_at IS NOT NULL));
CREATE POLICY action_shared_insert ON action_shared FOR INSERT
    WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()));
CREATE POLICY action_shared_update ON action_shared FOR UPDATE
    USING (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()))
    WITH CHECK (owner_id = (SELECT lh_user_id()) AND household_id = (SELECT lh_household_id()));
CREATE TRIGGER action_shared_guard_owner BEFORE UPDATE ON action_shared FOR EACH ROW EXECUTE FUNCTION lh_guard_owner();
CREATE TRIGGER action_shared_touch BEFORE UPDATE ON action_shared FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
REVOKE ALL ON action_shared FROM lifeholder_system;
GRANT SELECT (id, owner_id, household_id) ON action_shared TO lifeholder_system;
GRANT SELECT, INSERT, UPDATE ON action_shared TO lifeholder_app;
REVOKE DELETE ON action_shared FROM lifeholder_app;
GRANT SELECT ON action_shared TO lifeholder_backup;

-- +goose StatementBegin
-- Every state change of a plan reaches its shared view in the same transaction (the author's: only
-- the author updates proposed_actions). The mail taint only goes up.
CREATE FUNCTION lh_action_shared_sync() RETURNS trigger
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
CREATE TRIGGER proposed_actions_shared_sync AFTER UPDATE ON proposed_actions FOR EACH ROW EXECUTE FUNCTION lh_action_shared_sync();

CREATE TABLE action_reactions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    proposal_id  uuid NOT NULL REFERENCES action_shared (id),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    kind         text NOT NULL CHECK (kind IN ('objection', 'approval', 'veto', 'revert')),
    -- The member's own words (to the author and the agent): plain text, no links.
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (proposal_id, owner_id, kind)
);
SELECT lh_enable_rls('action_reactions');
CREATE TRIGGER action_reactions_touch BEFORE UPDATE ON action_reactions FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose StatementBegin
-- Only a member who sees the shared plan reacts to it (RLS of action_shared decides), and its author
-- neither approves a second time, vetoes nor is recorded as the spouse who reverted.
CREATE FUNCTION lh_action_reaction_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    author uuid;
BEGIN
    SELECT s.owner_id INTO author FROM action_shared s WHERE s.id = NEW.proposal_id;
    IF author IS NULL THEN
        RAISE EXCEPTION 'no shared plan %', NEW.proposal_id USING ERRCODE = 'foreign_key_violation';
    END IF;
    IF author = NEW.owner_id AND NEW.kind IN ('approval', 'veto', 'revert') THEN
        RAISE EXCEPTION 'the author does not react to their own plan with %', NEW.kind
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER action_reactions_check BEFORE INSERT ON action_reactions FOR EACH ROW EXECUTE FUNCTION lh_action_reaction_check();
GRANT SELECT, INSERT, UPDATE ON action_reactions TO lifeholder_app;
REVOKE DELETE ON action_reactions FROM lifeholder_app;
GRANT SELECT ON action_reactions TO lifeholder_backup;

-- +goose Down
DROP TABLE action_reactions;
DROP FUNCTION lh_action_reaction_check();
DROP TRIGGER proposed_actions_shared_sync ON proposed_actions;
DROP FUNCTION lh_action_shared_sync();
DROP TABLE action_shared;
DROP INDEX proposed_actions_group_idx;
DROP INDEX proposed_actions_expiry_idx;
DROP INDEX proposed_actions_session_idx;
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_conversation_check;
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_schedule_consent_check;
-- Rows of the new values go back to the closest older ones; the rewrite must see every member's
-- rows: lifeholder_owner does not bypass the forced RLS.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_history_actor(OUT actor text, OUT run uuid, OUT label text)
LANGUAGE plpgsql STABLE
AS $$
DECLARE
    run_s text := current_setting('lh.run_id', true);
BEGIN
    actor := COALESCE(NULLIF(current_setting('lh.actor', true), ''), 'system');
    label := left(NULLIF(current_setting('lh.run_label', true), ''), 120);
    IF run_s ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$' THEN
        run := run_s::uuid;
    END IF;
    IF actor = 'action' THEN
        actor := NULL;
        SELECT CASE p.origin WHEN 'rule' THEN 'pipeline' WHEN 'mcp' THEN 'mcp' ELSE 'agent' END INTO actor
          FROM proposed_actions p WHERE p.id = run;
        actor := COALESCE(actor, 'agent');
    ELSIF actor NOT IN ('user', 'agent', 'mcp', 'pipeline', 'categorizer', 'import', 'system') THEN
        actor := 'system';
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE proposed_actions NO FORCE ROW LEVEL SECURITY;
UPDATE proposed_actions SET status = 'rejected', error = 'superseded' WHERE status = 'superseded';
UPDATE proposed_actions SET origin = 'agent' WHERE origin IN ('schedule', 'user');
ALTER TABLE proposed_actions FORCE ROW LEVEL SECURITY;
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_origin_check;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_origin_check CHECK (origin IN ('chat', 'rule', 'agent', 'mcp'));
ALTER TABLE proposed_actions DROP CONSTRAINT proposed_actions_status_check;
ALTER TABLE proposed_actions ADD CONSTRAINT proposed_actions_status_check
    CHECK (status IN ('proposed', 'approved', 'rejected', 'executed', 'reverted', 'failed'));
ALTER TABLE proposed_actions
    DROP COLUMN reverted_by,
    DROP COLUMN revert_report,
    DROP COLUMN expires_at,
    DROP COLUMN author_approved_at,
    DROP COLUMN decision_note,
    DROP COLUMN consent,
    DROP COLUMN decided_by,
    DROP COLUMN cites,
    DROP COLUMN provenance,
    DROP COLUMN shared,
    DROP COLUMN needs_second,
    DROP COLUMN approval,
    DROP COLUMN risk_reasons,
    DROP COLUMN risk_class,
    DROP COLUMN diff,
    DROP COLUMN plan_group,
    DROP COLUMN session_id;
