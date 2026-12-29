-- Partner aggregates only for the tax unit's members (docs/adr/0006-tax-system-seam.md §5; roadmap T9b, owner
-- decision #27). T9 (20270204200000_tax_unit_facts.sql) wrote a member's shared aggregates with household visibility:
-- every member of the household could read them, also an adult who files in another unit. Now only the members of
-- the aggregate's unit read it:
--
--   * a RESTRICTIVE SELECT policy on tax_unit_facts, which Postgres ANDs with the permissive policies of
--     lh_enable_rls: the owner always reads their own rows; anyone else only when their person is a member of the
--     row's unit (tax_unit_members, any period). UPDATE and DELETE read through it too. It lives in the database, so
--     the previous release, rolled back onto this schema, cannot show an aggregate to a non-member either;
--   * the guard trigger lh_tax_unit_facts_check also refuses an opt-in (tax_unit_fact_shares) of someone who is not
--     a member of the unit: the service refused it already (SetUnitSharing), now the database does too.
--
-- A household of one couple unit with both members sees exactly what it saw: both are members of the unit.
-- tax_unit_fact_shares stays household-visible (who shares is no figure). The system role bypasses RLS and reads
-- only ids, as before.
--
-- Expand only (ADR 0011): a new policy that can only take rows away, a replaced trigger function whose new check
-- existing rows are not re-run against (and that the previous release never fails: it opts in only members). No
-- table is rewritten.
-- +goose Up
CREATE POLICY tax_unit_facts_unit_members ON tax_unit_facts AS RESTRICTIVE FOR SELECT
    USING (owner_id = (SELECT lh_user_id()) OR EXISTS (
        SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
        WHERE m.tax_unit_id = tax_unit_facts.tax_unit_id AND hp.user_id = (SELECT lh_user_id())));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_tax_unit_facts_check() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tax_units WHERE id = NEW.tax_unit_id AND household_id = NEW.household_id) THEN
        RAISE EXCEPTION '%: the unit must be of the row''s household', TG_TABLE_NAME
            USING ERRCODE = 'foreign_key_violation';
    END IF;
    IF TG_TABLE_NAME = 'tax_unit_fact_shares' AND NOT EXISTS (
        SELECT 1 FROM tax_unit_members m JOIN household_persons hp ON hp.id = m.person_id
        WHERE m.tax_unit_id = NEW.tax_unit_id AND hp.user_id = NEW.owner_id) THEN
        RAISE EXCEPTION 'tax_unit_fact_shares: only a member of the unit opts in for it'
            USING ERRCODE = 'check_violation';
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

-- The share trigger now also reads the owner: an UPDATE of owner_id is checked too (lh_guard_owner refuses it
-- anyway).
DROP TRIGGER tax_unit_fact_shares_check ON tax_unit_fact_shares;
CREATE TRIGGER tax_unit_fact_shares_check BEFORE INSERT OR UPDATE OF tax_unit_id, household_id, owner_id
    ON tax_unit_fact_shares FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_facts_check();

-- +goose Down
DROP TRIGGER tax_unit_fact_shares_check ON tax_unit_fact_shares;
CREATE TRIGGER tax_unit_fact_shares_check BEFORE INSERT OR UPDATE OF tax_unit_id, household_id
    ON tax_unit_fact_shares FOR EACH ROW EXECUTE FUNCTION lh_tax_unit_facts_check();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION lh_tax_unit_facts_check() RETURNS trigger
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
DROP POLICY tax_unit_facts_unit_members ON tax_unit_facts;
