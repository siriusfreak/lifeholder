-- Freshness of a member's findings per tax year (ARCHITECTURE.md §9.88). A change to the year's inputs (an item or
-- purchase line decided, a person's settings, a register refresh) stamps changed_at and queues the evaluation; the
-- evaluation stamps evaluated_at with the time it started reading. changed_at > evaluated_at = the findings the
-- member sees are older than the data (list_tax_findings says stale). One private row per member and year: each
-- member's evaluation runs in their own scope. A table of its own, not tax_years: the evaluation locks the year row
-- while it writes items, and a decision locking its items and then the year row would deadlock with it.
-- +goose Up
CREATE TABLE tax_year_freshness (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility = 'private'),
    tax_year_id  uuid NOT NULL REFERENCES tax_years (id) ON DELETE CASCADE,
    changed_at   timestamptz,
    evaluated_at timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tax_year_id)
);
CREATE INDEX tax_year_freshness_year_idx ON tax_year_freshness (tax_year_id);
SELECT lh_enable_rls('tax_year_freshness');
CREATE TRIGGER tax_year_freshness_touch BEFORE UPDATE ON tax_year_freshness FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

-- +goose Down
DROP TABLE tax_year_freshness;
