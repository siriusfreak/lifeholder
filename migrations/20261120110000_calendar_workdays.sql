-- Calendar (ARCHITECTURE.md §9.10): the person's Google Calendar settings and sync state, a local copy of
-- their primary calendar's events (synced with a syncToken), and their own corrections of how a day is
-- classified (workday_log), from which office / home-office days are counted for the tax return.
-- A personal calendar is private: every table here is private to its owner.
-- +goose Up
CREATE TABLE calendar_settings (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id               uuid NOT NULL REFERENCES users (id),
    household_id           uuid NOT NULL REFERENCES households (id),
    visibility             text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    enabled                boolean NOT NULL DEFAULT true,
    -- ISO weekdays (1 = Monday) spent in the office when the calendar says nothing else.
    office_days            smallint[] NOT NULL DEFAULT '{}' CHECK (office_days <@ ARRAY[1, 2, 3, 4, 5, 6, 7]::smallint[]),
    -- One-way distance home -> first workplace (Entfernungspauschale).
    commute_km             numeric(6, 1) NOT NULL DEFAULT 0 CHECK (commute_km >= 0 AND commute_km <= 1000),
    sync_token             text CHECK (length(sync_token) <= 1000),
    -- The app-created "Lifeholder" calendar deadlines and tasks are written into (calendar.app.created).
    lifeholder_calendar_id text CHECK (length(lifeholder_calendar_id) <= 300),
    status                 text NOT NULL DEFAULT 'pending'
                           CHECK (status IN ('pending', 'ok', 'not_connected', 'needs_reauth', 'error')),
    last_sync_at           timestamptz,
    last_error             text CHECK (length(last_error) <= 300),
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('calendar_settings');
CREATE TRIGGER calendar_settings_touch BEFORE UPDATE ON calendar_settings FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
-- The periodic fan-out selects enabled settings on the system path.
GRANT SELECT (enabled) ON calendar_settings TO lifeholder_system;

-- Events of the primary calendar inside the classification window. Dates are Europe/Berlin days;
-- end_date is exclusive like Google's all-day end.
CREATE TABLE calendar_events (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id         uuid NOT NULL REFERENCES users (id),
    household_id     uuid NOT NULL REFERENCES households (id),
    visibility       text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    calendar_id      text NOT NULL CHECK (length(calendar_id) BETWEEN 1 AND 300),
    event_id         text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 1024),
    summary          text NOT NULL DEFAULT '' CHECK (length(summary) <= 500),
    location         text NOT NULL DEFAULT '' CHECK (length(location) <= 500),
    event_type       text NOT NULL DEFAULT 'default' CHECK (length(event_type) <= 40),
    working_location text CHECK (working_location IN ('homeOffice', 'officeLocation', 'customLocation')),
    all_day          boolean NOT NULL,
    start_date       date NOT NULL,
    end_date         date NOT NULL CHECK (end_date > start_date),
    start_at         timestamptz,
    end_at           timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, calendar_id, event_id)
);
CREATE INDEX calendar_events_owner_days_idx ON calendar_events (owner_id, start_date, end_date);
SELECT lh_enable_rls('calendar_events');
CREATE TRIGGER calendar_events_touch BEFORE UPDATE ON calendar_events FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- The person's own classification of a day; it wins over everything derived from the calendar.
CREATE TABLE workday_log (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    day          date NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('office', 'home_office', 'business_trip', 'vacation', 'sick', 'holiday', 'weekend', 'off')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, day)
);
SELECT lh_enable_rls('workday_log');
CREATE TRIGGER workday_log_touch BEFORE UPDATE ON workday_log FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

GRANT SELECT, INSERT, UPDATE, DELETE ON calendar_settings, calendar_events, workday_log TO lifeholder_app;
GRANT SELECT ON calendar_settings, calendar_events, workday_log TO lifeholder_backup;

-- +goose Down
DROP TABLE workday_log;
DROP TABLE calendar_events;
DROP TABLE calendar_settings;
