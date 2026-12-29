-- Workday evidence (ARCHITECTURE.md §9.73): days the person's own mail and HR system say they spent in
-- the office, on a business trip, on vacation or sick, feeding the workday classification (§9.10) as a
-- source between the person's corrections and the default office weekdays.
--  * mail_workday_signals (mail module): one row per scanned email of the owner's mailbox (also forwarded
--    ones, read from the forwarded header block), with only what the classification needs: the kind, the
--    days, the destination city/country of a trip and the sender's domain. Never a subject or text.
--    kind 'none' marks a scanned mail without evidence so the scan does not read it again (version bumps
--    rescan). kind 'revoke' is an HR notice that a leave was cancelled or withdrawn: it removes an earlier
--    approval of the same days (mail_at orders them).
--  * workday_evidence (calendar module): what the calendar classification reads, from mail (refreshed from
--    mail's port) and from HiBob (the «Sync time off to calendar» ICS feed or a «My time off» CSV/XLSX
--    export). Re-imports upsert by (origin, ref).
--  * workday_sources (calendar module): per person, the HiBob ICS feed URL (a credential: sealed like the
--    Google tokens, never logged or returned) and the import state.
--  * workday_log.source gains 'mail' and 'hibob'.
-- Everything is private to its owner: mail evidence must never reach the spouse.
-- +goose Up
CREATE TABLE mail_workday_signals (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    email_id     uuid NOT NULL REFERENCES emails (id) ON DELETE CASCADE,
    version      smallint NOT NULL CHECK (version BETWEEN 1 AND 1000),
    kind         text NOT NULL CHECK (kind IN ('none', 'office', 'business_trip', 'vacation', 'sick', 'revoke')),
    start_date   date,
    end_date     date,
    half_day     boolean NOT NULL DEFAULT false,
    place        text NOT NULL DEFAULT '' CHECK (length(place) <= 80),
    country      text NOT NULL DEFAULT '' CHECK (country ~ '^([A-Z]{2})?$'),
    provider     text NOT NULL DEFAULT '' CHECK (length(provider) <= 100),
    forwarded    boolean NOT NULL DEFAULT false,
    method       text NOT NULL CHECK (method IN ('rule', 'llm')),
    mail_at      timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (email_id),
    CHECK ((kind = 'none') = (start_date IS NULL)),
    CHECK (start_date IS NULL OR (end_date IS NOT NULL AND end_date >= start_date AND end_date - start_date <= 92))
);
CREATE INDEX mail_workday_signals_owner_idx ON mail_workday_signals (owner_id, start_date) WHERE kind <> 'none';
SELECT lh_enable_rls('mail_workday_signals');
CREATE TRIGGER mail_workday_signals_touch BEFORE UPDATE ON mail_workday_signals FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE workday_sources (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id            uuid NOT NULL REFERENCES users (id),
    household_id        uuid NOT NULL REFERENCES households (id),
    visibility          text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    -- The HiBob calendar feed URL, sealed (crypto.Sealer, AD workday_sources|id|owner|hibob_ics).
    hibob_feed_sealed   text CHECK (length(hibob_feed_sealed) <= 4000),
    hibob_feed_host     text NOT NULL DEFAULT '' CHECK (length(hibob_feed_host) <= 200),
    hibob_status        text NOT NULL DEFAULT 'none' CHECK (hibob_status IN ('none', 'pending', 'ok', 'error')),
    hibob_last_fetch_at timestamptz,
    hibob_last_error    text CHECK (length(hibob_last_error) <= 300),
    hibob_file_at       timestamptz,
    hibob_file_name     text NOT NULL DEFAULT '' CHECK (length(hibob_file_name) <= 255),
    mail_refreshed_at   timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('workday_sources');
-- The feed poll fans out on the system path to people with a feed (ids and the status only).
GRANT SELECT (hibob_status) ON workday_sources TO lifeholder_system;
CREATE TRIGGER workday_sources_touch BEFORE UPDATE ON workday_sources FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE workday_evidence (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    source       text NOT NULL CHECK (source IN ('mail', 'hibob')),
    -- mail: one email; ics: one feed event (UID); file: one export row.
    origin       text NOT NULL CHECK (origin IN ('mail', 'ics', 'file')),
    ref          text NOT NULL CHECK (length(ref) BETWEEN 1 AND 300),
    kind         text NOT NULL CHECK (kind IN ('office', 'home_office', 'business_trip', 'vacation', 'sick')),
    start_date   date NOT NULL,
    -- Inclusive.
    end_date     date NOT NULL,
    half_day     boolean NOT NULL DEFAULT false,
    label        text NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    location     text NOT NULL DEFAULT '' CHECK (length(location) <= 200),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, origin, ref),
    CHECK (end_date >= start_date AND end_date - start_date <= 400),
    CHECK ((source = 'mail') = (origin = 'mail'))
);
CREATE INDEX workday_evidence_owner_days_idx ON workday_evidence (owner_id, start_date, end_date);
SELECT lh_enable_rls('workday_evidence');
CREATE TRIGGER workday_evidence_touch BEFORE UPDATE ON workday_evidence FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON mail_workday_signals, workday_sources, workday_evidence TO lifeholder_app;
GRANT SELECT ON mail_workday_signals, workday_sources, workday_evidence TO lifeholder_backup;

ALTER TABLE workday_log DROP CONSTRAINT workday_log_source_check;
ALTER TABLE workday_log ADD CONSTRAINT workday_log_source_check
    CHECK (source IN ('user', 'calendar', 'rule', 'default', 'mail', 'hibob'));

-- +goose Down
-- Derived rows from the new sources are rewritten by the next fill; drop them so the old check holds.
ALTER TABLE workday_log NO FORCE ROW LEVEL SECURITY;
DELETE FROM workday_log WHERE source IN ('mail', 'hibob');
ALTER TABLE workday_log FORCE ROW LEVEL SECURITY;
ALTER TABLE workday_log DROP CONSTRAINT workday_log_source_check;
ALTER TABLE workday_log ADD CONSTRAINT workday_log_source_check CHECK (source IN ('user', 'calendar', 'rule', 'default'));
DROP TABLE workday_evidence;
DROP TABLE workday_sources;
DROP TABLE mail_workday_signals;
