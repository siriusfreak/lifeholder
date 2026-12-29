-- Unit facts and partner privacy (docs/adr/0006-tax-system-seam.md §5; roadmap T9). A tax system that needs both
-- partners' figures (NL box 3: every partner's balances on 1 January) must never add up a member's private accounts in
-- another member's scope. Instead each member opts in for a tax unit, and that member's own scoped job writes
-- aggregates of their private items, without account ids, with household visibility:
--
--   tax_unit_fact_shares  one member's opt-in for one unit (the row exists = shared); household-visible, so every
--                         member of the unit sees who shares. Only the member writes or deletes it (standard RLS).
--   tax_unit_facts        one member's aggregate of one fact kind for one unit and year ("balances_at.20260101":
--                         the kind, and the day of a fact on a date); a household-visible row exists only while its
--                         owner's opt-in for the unit does (guard trigger), and deleting the opt-in deletes them.
--
-- Without an opt-in the system computes on what the viewer can see and the engine raises core:PRIV01.
--
-- Expand only (ADR 0011): two new tables with their triggers. The previous release never reads them.
-- +goose Up
CREATE TABLE tax_unit_fact_shares (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'household' CHECK (visibility = 'household'),
    tax_unit_id  uuid NOT NULL REFERENCES tax_units (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, tax_unit_id)
);
CREATE INDEX tax_unit_fact_shares_unit_idx ON tax_unit_fact_shares (tax_unit_id);
SELECT lh_enable_rls('tax_unit_fact_shares');
CREATE TRIGGER tax_unit_fact_shares_touch BEFORE UPDATE ON tax_unit_fact_shares
    FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();

CREATE TABLE tax_unit_facts (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    tax_unit_id  uuid NOT NULL REFERENCES tax_units (id) ON DELETE CASCADE,
    year         int  NOT NULL CHECK (year BETWEEN 2020 AND 2100),
    kind         text NOT NULL CHECK (kind ~ '^([a-z]{2}:)?[a-z0-9_.]{1,60}$'),
    figures      jsonb NOT NULL CHECK (jsonb_typeof(figures) = 'object'),
    computed_at  timestamptz NOT NULL,
    UNIQUE (owner_id, tax_unit_id, year, kind)
);
CREATE INDEX tax_unit_facts_unit_idx ON tax_unit_facts (tax_unit_id, year);
SELECT lh_enable_rls('tax_unit_facts');

-- A share's and a fact's unit is of the row's household (RLS: another household's units are unknown), and a
-- household-visible fact exists only while its owner shares the unit: the database, not only the job, keeps a
-- member's aggregate from the others until that member opts in.
-- +goose StatementBegin
CREATE FUNCTION lh_tax_unit_facts_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tax_units WHERE id = NEW.tax_unit_id AND household_id = NEW.household_id) THEN
        RAISE EXCEPTION '%: the unit must be of the row''s household', TG_TABLE_NAME
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    IF TG_TABLE_NAME = 'tax_unit_facts' AND NEW.visibility = 'household' AND NOT EXISTS (
        SELECT 1 FROM tax_unit_fact_shares WHERE owner_id = NEW.owner_id AND tax_unit_id = NEW.tax_unit_id) THEN
        RAISE EXCEPTION 'tax_unit_facts: a shared aggregate needs its owner''s opt-in for the unit'
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_unit_fact_shares_check BEFORE INSERT OR UPDATE OF tax_unit_id, household_id
    ON tax_unit_fact_shares FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_facts_check();
CREATE TRIGGER tax_unit_facts_check BEFORE INSERT OR UPDATE OF tax_unit_id, household_id, visibility, owner_id
    ON tax_unit_facts FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_facts_check();

-- Opting out takes the member's shared aggregates of the unit with it, in the same transaction.
-- +goose StatementBegin
CREATE FUNCTION lh_tax_unit_fact_shares_revoke() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM tax_unit_facts WHERE owner_id = OLD.owner_id AND tax_unit_id = OLD.tax_unit_id AND visibility = 'household';
    RETURN OLD;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER tax_unit_fact_shares_revoke AFTER DELETE ON tax_unit_fact_shares
    FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_fact_shares_revoke();

-- +goose Down
DROP TRIGGER tax_unit_fact_shares_revoke ON tax_unit_fact_shares;
DROP FUNCTION lh_tax_unit_fact_shares_revoke();
DROP TABLE tax_unit_facts;
DROP TABLE tax_unit_fact_shares;
DROP FUNCTION lh_tax_unit_facts_check();
