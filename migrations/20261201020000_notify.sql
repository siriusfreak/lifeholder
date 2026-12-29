-- Notifications (backlog #2): reminders that reach the phone. Every row is the recipient's own and
-- private: a channel, a preference row, a delivery and a calendar feed token belong to one member and
-- are never shared (CHECK visibility = 'private'), so the spouse never learns where or what the
-- other is notified about.
-- +goose Up

-- Where a member's pushes go: ntfy (server + topic + optional access token) or a generic webhook
-- (URL + optional HMAC secret). The target is sealed with platform/crypto (AD
-- notify_channels|id|owner|target) and never leaves the server; target_hint is the harmless part the
-- UI shows (server host and the topic's last characters, the webhook host).
CREATE TABLE notify_channels (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      uuid NOT NULL REFERENCES users (id),
    household_id  uuid NOT NULL REFERENCES households (id),
    visibility    text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    kind          text NOT NULL CHECK (kind IN ('ntfy', 'webhook')),
    label         text NOT NULL CHECK (length(label) BETWEEN 1 AND 80),
    target_sealed text NOT NULL,
    target_hint   text NOT NULL DEFAULT '' CHECK (length(target_hint) <= 200),
    enabled       boolean NOT NULL DEFAULT true,
    -- full: title, due day and link; minimal: «a reminder in Lifeholder» and the link only (the
    -- title never reaches a third-party push server).
    detail        text NOT NULL DEFAULT 'full' CHECK (detail IN ('full', 'minimal')),
    -- Quiet hours in minutes after local midnight (household time zone), [start, end), may wrap
    -- midnight; both NULL = none. A push due inside them waits until they end.
    quiet_start   smallint CHECK (quiet_start BETWEEN 0 AND 1439),
    quiet_end     smallint CHECK (quiet_end BETWEEN 0 AND 1439),
    last_sent_at  timestamptz,
    -- A stable error code of the last failed send (never a response body).
    last_error    text CHECK (length(last_error) <= 64),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notify_channels_quiet_check CHECK ((quiet_start IS NULL) = (quiet_end IS NULL) AND
        (quiet_start IS NULL OR quiet_start <> quiet_end))
);
CREATE INDEX notify_channels_owner_idx ON notify_channels (owner_id);
SELECT lh_enable_rls('notify_channels');
CREATE TRIGGER notify_channels_touch BEFORE UPDATE ON notify_channels FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The fan-out (due scan, weekly digest) enumerates only members with an enabled channel.
GRANT SELECT (enabled) ON notify_channels TO lifeholder_system;
GRANT SELECT ON notify_channels TO lifeholder_backup;

-- What a member wants pushed. One row per member, created on first save; no row = defaults.
CREATE TABLE notify_prefs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id) UNIQUE,
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- New to-dos and alerts of the allowlisted event kinds.
    events       boolean NOT NULL DEFAULT true,
    -- «Due in N days» and «due today» reminders.
    due          boolean NOT NULL DEFAULT true,
    lead_days    smallint NOT NULL DEFAULT 3 CHECK (lead_days BETWEEN 1 AND 30),
    -- The Monday 07:00 digest.
    digest       boolean NOT NULL DEFAULT true,
    updated_at   timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('notify_prefs');
CREATE TRIGGER notify_prefs_touch BEFORE UPDATE ON notify_prefs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON notify_prefs TO lifeholder_backup;

-- One push to one channel. The dedupe key makes every producer idempotent per channel (a task due
-- in three days pushes once, however often the scan runs). Only ids, keys and enums are stored: the
-- text is composed when it is sent, after the subject was read again in the recipient's scope.
CREATE TABLE notify_deliveries (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    channel_id   uuid NOT NULL REFERENCES notify_channels (id) ON DELETE CASCADE,
    dedupe_key   text NOT NULL CHECK (length(dedupe_key) BETWEEN 1 AND 200),
    reason       text NOT NULL CHECK (reason IN ('event', 'due', 'due_today', 'digest', 'test')),
    -- reason event: the event (read again under RLS when sending); due/due_today: the deadline's
    -- key in the recipient's deadlines list (looked up again when sending).
    event_id     uuid,
    event_kind   text CHECK (length(event_kind) <= 80),
    item_key     text CHECK (length(item_key) <= 200),
    due_on       date,
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'skipped', 'failed')),
    -- Why it was skipped or failed: a stable code (gone, done, disabled, http_4xx, ...).
    status_code  text CHECK (length(status_code) <= 64),
    send_after   timestamptz NOT NULL DEFAULT now(),
    sent_at      timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, channel_id, dedupe_key)
);
CREATE INDEX notify_deliveries_recent_idx ON notify_deliveries (owner_id, created_at DESC);
SELECT lh_enable_rls('notify_deliveries');
GRANT SELECT ON notify_deliveries TO lifeholder_backup;

-- Calendar feeds (GET /ics/{token}.ics): «mine» = every deadline the member sees, «household» =
-- shared deadlines only. Only the SHA-256 of the token is stored; revoking keeps the row (404 from
-- then on). The feed request has no session, so it finds the token on the system path, which may
-- read only (id, owner_id, household_id) plus the two columns it filters on.
CREATE TABLE notify_ics_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    feed         text NOT NULL CHECK (feed IN ('mine', 'household')),
    token_hash   bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    -- The token's last four characters, so the owner can tell two links apart.
    token_hint   text NOT NULL CHECK (length(token_hint) <= 8),
    created_at   timestamptz NOT NULL DEFAULT now(),
    revoked_at   timestamptz,
    last_used_at timestamptz
);
CREATE INDEX notify_ics_tokens_owner_idx ON notify_ics_tokens (owner_id);
SELECT lh_enable_rls('notify_ics_tokens');
GRANT SELECT (token_hash, revoked_at) ON notify_ics_tokens TO lifeholder_system;
GRANT SELECT ON notify_ics_tokens TO lifeholder_backup;

-- +goose Down
DROP TABLE notify_ics_tokens;
DROP TABLE notify_deliveries;
DROP TABLE notify_prefs;
DROP TABLE notify_channels;
