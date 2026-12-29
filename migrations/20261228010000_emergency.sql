-- Emergency binder («Папка на случай ЧП», Notfallordner; ARCHITECTURE.md §9.39). A member marks items
-- of the registers (accounts, brokers, insurances, contracts, the landlord and Kaution, employers, the
-- Krankenkasse, the pension insurer, documents) or enters contacts by hand; each marked item is a
-- snapshot of an allowlist of non-secret fields (never a password, PIN, token, mail text or note of
-- the register), refreshed by its owner's run. Strict opt-in: only a marked item exists here, and an
-- item is visible to the spouse (visibility = 'household') only when its owner marked it and either
-- the dead-man switch is off or it fired. Mail never reaches these tables (source_key allowlist).
-- +goose Up
CREATE TABLE emergency_items (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    -- <kind>:<id> of the register row the item snapshots (manual:<uuid> for a hand-entered one). No
    -- mail kind exists: an email, its attachment or an extraction can never be a source.
    source_key   text NOT NULL CHECK (source_key ~ '^(account|broker|subscription|receivable|employer|pension|health|document|permit|rent|manual):[^[:cntrl:]]{1,200}$'),
    section      text NOT NULL CHECK (section IN ('contacts', 'accounts', 'brokers', 'insurance', 'health', 'pension',
                                                  'income', 'housing', 'contracts', 'subscriptions', 'claims',
                                                  'documents', 'other')),
    title        text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    -- [{"key": "<field key>", "value": "<text>"}]: allowlisted keys only (emergency/model.go).
    fields       jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(fields) = 'array'),
    -- What the owner tells the spouse about it, and where the paper original is kept.
    note         text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
    location     text NOT NULL DEFAULT '' CHECK (length(location) <= 300),
    manual       boolean NOT NULL DEFAULT false,
    -- The source row belongs to the other member (a household row they shared). When it is no longer
    -- visible to the item's owner (deleted or made private again) the item is deleted, not kept as a
    -- snapshot: the other member's data never outlives their sharing it.
    foreign_source boolean NOT NULL DEFAULT false,
    -- The register no longer lists the owner's own source (closed account, deleted contract): the last
    -- snapshot stays.
    gone         boolean NOT NULL DEFAULT false,
    as_of        timestamptz NOT NULL DEFAULT now(),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (manual = (source_key LIKE 'manual:%')),
    CHECK (NOT (manual AND foreign_source)),
    UNIQUE (owner_id, source_key)
);
CREATE INDEX emergency_items_household_idx ON emergency_items (household_id, visibility);
SELECT lh_enable_rls('emergency_items');
CREATE TRIGGER emergency_items_touch BEFORE UPDATE ON emergency_items FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- One row per member: the dead-man switch (off when deadman_days is NULL), when the member last opened
-- the app, the warning and review to-dos the runs opened. Private: the spouse never learns whether the
-- switch is armed or when the member was last seen.
CREATE TABLE emergency_settings (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    deadman_days integer CHECK (deadman_days BETWEEN 7 AND 365),
    last_seen_at timestamptz,
    released_at  timestamptz,
    warn_key     text NOT NULL DEFAULT '' CHECK (length(warn_key) <= 120),
    review_key   text NOT NULL DEFAULT '' CHECK (length(review_key) <= 120),
    reviewed_on  date,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (released_at IS NULL OR deadman_days IS NOT NULL),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('emergency_settings');
CREATE TRIGGER emergency_settings_touch BEFORE UPDATE ON emergency_settings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- A dead-man release the spouse may see: since when the owner's marked items are open and how long the
-- owner had been away. ended_at is set when the owner comes back (the items are private again).
CREATE TABLE emergency_releases (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    released_at  timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    days         integer NOT NULL CHECK (days BETWEEN 7 AND 365),
    ended_at     timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX emergency_releases_open_idx ON emergency_releases (owner_id) WHERE ended_at IS NULL;
SELECT lh_enable_rls('emergency_releases');
CREATE TRIGGER emergency_releases_touch BEFORE UPDATE ON emergency_releases FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE emergency_releases;
DROP TABLE emergency_settings;
DROP TABLE emergency_items;
