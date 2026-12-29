-- Transactional outbox + audit of domain events (§9.2). Rows hold ids and enums only, never content,
-- so a later visibility change cannot leave copies of private data behind.
-- +goose Up
CREATE TABLE events (
    id             uuid PRIMARY KEY,                -- UUIDv7: ordered, used as SSE Last-Event-ID
    kind           text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    subject_kind   text NOT NULL CHECK (subject_kind ~ '^[a-z][a-z0-9_]*$'),
    subject_id     uuid NOT NULL,
    owner_id       uuid NOT NULL REFERENCES users (id),
    household_id   uuid NOT NULL REFERENCES households (id),
    visibility     text NOT NULL CHECK (visibility IN ('private', 'household')),
    payload        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(payload) = 'object'),
    causation_id   uuid,
    correlation_id uuid NOT NULL,
    depth          int  NOT NULL DEFAULT 0 CHECK (depth >= 0),
    origin         text NOT NULL CHECK (origin IN ('ingest', 'user', 'system') OR origin ~ '^action:.+$'),
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX events_household_created_idx ON events (household_id, id);
CREATE INDEX events_subject_idx ON events (subject_kind, subject_id);
CREATE INDEX events_correlation_idx ON events (correlation_id);

ALTER TABLE events ENABLE ROW LEVEL SECURITY;
ALTER TABLE events FORCE ROW LEVEL SECURITY;
CREATE POLICY events_select ON events FOR SELECT
    USING (household_id = (SELECT lh_household_id())
           AND (visibility = 'household' OR owner_id = (SELECT lh_user_id())));
-- Events are owned by whoever publishes them. The dispatcher runs the event's rules in the owner's
-- scope, so letting a member publish an event owned by the spouse would let them start the spouse's
-- rules on a subject of their choosing. A change to a shared object the spouse owns is published by
-- the actor (owner_id = actor, visibility household) instead.
CREATE POLICY events_insert ON events FOR INSERT
    WITH CHECK (household_id = (SELECT lh_household_id()) AND owner_id = (SELECT lh_user_id()));

-- Append-only for the app: the outbox is also the audit log.
REVOKE ALL ON events FROM lifeholder_app;
GRANT SELECT, INSERT ON events TO lifeholder_app;
REVOKE ALL ON events FROM lifeholder_system;
GRANT SELECT (id, owner_id, household_id) ON events TO lifeholder_system;
GRANT SELECT ON events TO lifeholder_backup;

-- +goose Down
DROP TABLE events;
