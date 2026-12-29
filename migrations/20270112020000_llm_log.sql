-- «Какая модель что видела» (ARCHITECTURE.md §9.62): the per-member log of LLM calls and the member's
-- redaction switches (module internal/llmlog).
--
-- llm_calls: one row per request a backend received under the member's scope (a fallback adds a
-- second row: both providers saw the request). Never content: task, provider, model, timing, token
-- counts, outcome, and per class how many distinct values were masked and how many went out as
-- they are (with the reason: the task needs them, or the member switched the class off), plus the
-- number of files (PDFs, images) sent unmasked. Private to the member (CHECK) and append-only for
-- the app role (no UPDATE); the member may clear it, and rows older than 400 days are pruned on the
-- member's next call.
--
-- llm_redaction_settings: the classes the member switched masking off for (default: none, every
-- class is masked). Private to the member; one row per member.
-- +goose Up
CREATE TABLE llm_calls (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id           uuid NOT NULL REFERENCES users (id),
    household_id       uuid NOT NULL REFERENCES households (id),
    visibility         text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    task               text NOT NULL CHECK (length(task) BETWEEN 1 AND 80),
    provider           text NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
    model              text NOT NULL CHECK (length(model) BETWEEN 1 AND 120),
    started_at         timestamptz NOT NULL,
    duration_ms        integer NOT NULL CHECK (duration_ms >= 0),
    outcome            text NOT NULL CHECK (outcome IN ('ok', 'error', 'refused')),
    input_tokens       bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens      bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cache_read_tokens  bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_write_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    -- {"iban": 2, "phone": 1}: distinct values masked per class.
    masked             jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(masked) = 'object'),
    -- {"iban": {"n": 1, "reason": "task"}}: values sent as they are, and why.
    kept               jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(kept) = 'object'),
    attachments        integer NOT NULL DEFAULT 0 CHECK (attachments >= 0),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('llm_calls');
REVOKE UPDATE ON llm_calls FROM lifeholder_app;
CREATE INDEX llm_calls_owner_started ON llm_calls (owner_id, started_at DESC);

CREATE TABLE llm_redaction_settings (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    disabled     text[] NOT NULL DEFAULT '{}'
        CHECK (disabled <@ ARRAY['iban', 'tax_id', 'social_security', 'id_document', 'card', 'phone']::text[]),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('llm_redaction_settings');
CREATE TRIGGER llm_redaction_settings_touch BEFORE UPDATE ON llm_redaction_settings
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE llm_redaction_settings;
DROP TABLE llm_calls;
