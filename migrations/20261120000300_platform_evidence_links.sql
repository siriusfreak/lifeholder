-- Links between records: chat citations and tax evidence (§9.7 refs). Kinds are plain text so modules
-- can add subject kinds without migrations here; resolution goes through refs.Resolver under RLS.
-- +goose Up
CREATE TABLE evidence_links (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    from_kind    text NOT NULL CHECK (from_kind ~ '^[a-z][a-z0-9_]*$'),
    from_id      uuid NOT NULL,
    to_kind      text NOT NULL CHECK (to_kind ~ '^[a-z][a-z0-9_]*$'),
    to_id        uuid NOT NULL,
    role         text NOT NULL DEFAULT 'evidence' CHECK (role ~ '^[a-z][a-z0-9_]*$'),
    confidence   numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    -- Per owner: a global key would let the spouse probe (by a duplicate-key error) whether A
    -- privately linked two ids, and would block B's own link between shared objects.
    UNIQUE (owner_id, from_kind, from_id, to_kind, to_id, role)
);
CREATE INDEX evidence_links_to_idx ON evidence_links (to_kind, to_id);

SELECT lh_enable_rls('evidence_links');
CREATE TRIGGER evidence_links_touch BEFORE UPDATE ON evidence_links FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON evidence_links TO lifeholder_app;
GRANT SELECT ON evidence_links TO lifeholder_backup;

-- +goose Down
DROP TABLE evidence_links;
