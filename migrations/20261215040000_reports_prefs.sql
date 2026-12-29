-- Reports module (backlog item 10, ARCHITECTURE.md §9.31): the month and year review is computed on
-- request from finance, payroll and subscriptions (read ports); nothing of it is stored. The only
-- table is each member's own settings: whether a private to-do «review last month» opens on the 1st
-- (and «review the year» in January). Always private: the other member never sees a row.
-- +goose Up
CREATE TABLE report_prefs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    monthly_task boolean NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id)
);
SELECT lh_enable_rls('report_prefs');
CREATE TRIGGER report_prefs_touch BEFORE UPDATE ON report_prefs FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE report_prefs;
