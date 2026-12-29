-- Calm mode (research3 backlog «For later» 15, 23): notifications about one cause merge into one push,
-- a member mutes an alert kind (or is offered to, after dismissing it every time), and each member
-- keeps their own shell preferences (landing page, modules pinned to «Избранное» or hidden). Every
-- row is the member's own and private (CHECK visibility = 'private'): the spouse never learns what
-- the other muted, pinned or hid.
-- +goose Up

-- topic: what a push is about, for muting (an event kind, or "task.<producer>" for a to-do made by
-- another module, e.g. task.finance.debit_alert). cause_keys: the roots it shares with others
-- ("corr:<correlation id>" of the event chain, "src:<kind>:<id>" of the record a to-do is about);
-- a push planned while another one of the same channel with an overlapping key is pending or was
-- sent within the merge window is not sent on its own: it is stored as skipped/merged with
-- merged_into = that leader, and the leader says «+N more about the same». outcome: what became of
-- the to-do a push announced (done, dismissed, gone), filled in by the hourly scan; it feeds the
-- «you always dismiss these» suggestion. Only keys and enums, as before.
ALTER TABLE notify_deliveries
    ADD COLUMN topic       text CHECK (topic ~ '^[a-z0-9_.]{1,80}$'),
    ADD COLUMN cause_keys  text[] NOT NULL DEFAULT '{}' CHECK (cardinality(cause_keys) <= 4),
    ADD COLUMN merged_into uuid,
    ADD COLUMN outcome     text CHECK (outcome IN ('done', 'dismissed', 'gone'));
CREATE INDEX notify_deliveries_merge_idx ON notify_deliveries (owner_id, channel_id, created_at DESC)
    WHERE reason = 'event' AND merged_into IS NULL;
CREATE INDEX notify_deliveries_outcome_idx ON notify_deliveries (owner_id, created_at)
    WHERE reason = 'event' AND topic IS NOT NULL AND outcome IS NULL;

-- A member's decision about one topic: muted (no push of that kind; the to-do itself stays) or
-- declined (the suggestion to mute it is not offered again). Deleting the row unmutes.
CREATE TABLE notify_mutes (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    topic        text NOT NULL CHECK (topic ~ '^[a-z0-9_.]{1,80}$'),
    state        text NOT NULL CHECK (state IN ('muted', 'declined')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, topic)
);
SELECT lh_enable_rls('notify_mutes');
CREATE TRIGGER notify_mutes_touch BEFORE UPDATE ON notify_mutes FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON notify_mutes TO lifeholder_backup;

-- The web shell per member: where «/» lands (the overview or «Сегодня»), the modules pinned to
-- «Избранное» (in order) and the modules hidden from the sidebar. Module ids are the web manifests'
-- ids; unknown ones are ignored by the shell. One row per member, created on first save.
CREATE TABLE user_prefs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id) UNIQUE,
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    landing      text NOT NULL DEFAULT 'overview' CHECK (landing IN ('overview', 'today')),
    pinned       text[] NOT NULL DEFAULT '{}' CHECK (cardinality(pinned) <= 64),
    hidden       text[] NOT NULL DEFAULT '{}' CHECK (cardinality(hidden) <= 64),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
SELECT lh_enable_rls('user_prefs');
CREATE TRIGGER user_prefs_touch BEFORE UPDATE ON user_prefs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
GRANT SELECT ON user_prefs TO lifeholder_backup;

-- +goose Down
DROP TABLE user_prefs;
DROP TABLE notify_mutes;
DROP INDEX notify_deliveries_outcome_idx;
DROP INDEX notify_deliveries_merge_idx;
ALTER TABLE notify_deliveries
    DROP COLUMN outcome,
    DROP COLUMN merged_into,
    DROP COLUMN cause_keys,
    DROP COLUMN topic;
