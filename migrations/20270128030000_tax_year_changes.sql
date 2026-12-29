-- Shared changes of a tax year (ARCHITECTURE.md §9.88). A member's decision on a shared year queues the evaluation of
-- every member, but tax_year_freshness is private: the decider cannot stamp the spouse's row, so her
-- list_tax_findings read fresh while her evaluation was still queued. A change that queues every member's evaluation
-- also stamps the decider's row here, visible to the household; a member's findings are stale when her own
-- changed_at or any member's row here is later than her evaluated_at. One row per member and year (RLS standard:
-- each member updates only their own).
-- +goose Up
CREATE TABLE tax_year_changes (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    tax_year_id  uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    changed_at   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tax_year_id)
);
CREATE INDEX tax_year_changes_year_idx ON tax_year_changes (tax_year_id);
SELECT lh_enable_rls('tax_year_changes');
CREATE TRIGGER tax_year_changes_touch BEFORE UPDATE ON tax_year_changes FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE tax_year_changes;
