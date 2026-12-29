-- The example plugin's notes (plugins/example): one row per note a member's feed listed or the
-- member connected, private to the member until shared.
-- +goose Up
CREATE TABLE example_notes (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    title        text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, title)
);

SELECT lh_enable_rls('example_notes');

GRANT SELECT, INSERT, UPDATE, DELETE ON example_notes TO lifeholder_app;
GRANT SELECT ON example_notes TO lifeholder_backup;

-- +goose Down
DROP TABLE example_notes;
