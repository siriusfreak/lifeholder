-- Tax rule ids, contract step (docs/adr/0006-tax-system-seam.md §3 step 3; roadmap T10). Part of the contract release,
-- a rollback boundary (ADR 0011 §1): the image of the expand release (wave 1, T2) writes bare ids and no longer runs
-- on this schema. The previous release (the rewrite, T7, and every release since) writes qualified ids only, so this
-- file alone does not stop it.
--
-- 1. T7's two idempotent UPDATEs (20270204120000_tax_rule_ids_rewrite.sql), word for word, for the rows an expand
--    release wrote bare after a rollback to it. A bare row whose qualified twin exists is left as T7 left it.
-- 2. Every stored rule id and rule origin must now be qualified. A row that is not (a bare twin beside its qualified
--    row, which no release writes: each looks for the other form first; or a year whose jurisdiction gives no
--    namespace) stops the migration with the counts and how to find the rows, before anything is tightened; the
--    transaction rolls back and the previous release still starts.
-- 3. The CHECKs require the namespace: tax_findings.rule_id "<ns>:<local>", tax_items.origin "manual" or
--    "rule:<ns>:<local>".
--
-- FORCE ROW LEVEL SECURITY is lifted on the three tables the statements read or write (the owner is NOBYPASSRLS,
-- ADR 0011 §2); the touch triggers are off around the updates, as in T7.
-- +goose Up
ALTER TABLE tax_years NO FORCE ROW LEVEL SECURITY;

ALTER TABLE tax_findings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_findings DISABLE TRIGGER tax_findings_touch;
UPDATE tax_findings f SET rule_id = lower(y.jurisdiction) || ':' || f.rule_id
  FROM tax_years y
 WHERE y.id = f.tax_year_id AND f.rule_id ~ '^R[0-9]{3}$'
   AND NOT EXISTS (SELECT 1 FROM tax_findings q
                    WHERE q.tax_year_id = f.tax_year_id AND q.key = f.key AND q.visibility = f.visibility
                      AND (f.visibility = 'household' OR q.owner_id = f.owner_id)
                      AND q.rule_id = lower(y.jurisdiction) || ':' || f.rule_id);
ALTER TABLE tax_findings ENABLE TRIGGER tax_findings_touch;

ALTER TABLE tax_items NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_items DISABLE TRIGGER tax_items_touch;
UPDATE tax_items i SET origin = 'rule:' || lower(y.jurisdiction) || ':' || substr(i.origin, 6)
  FROM tax_years y
 WHERE y.id = i.tax_year_id AND i.origin ~ '^rule:R[0-9]{3}$'
   AND (i.origin_key IS NULL OR NOT EXISTS (SELECT 1 FROM tax_items q
                    WHERE q.tax_year_id = i.tax_year_id AND q.origin_key = i.origin_key AND q.visibility = i.visibility
                      AND (i.visibility = 'household' OR q.owner_id = i.owner_id)
                      AND q.origin = 'rule:' || lower(y.jurisdiction) || ':' || substr(i.origin, 6)));
ALTER TABLE tax_items ENABLE TRIGGER tax_items_touch;

-- +goose StatementBegin
DO $$
DECLARE
    findings integer;
    items integer;
BEGIN
    SELECT count(*) INTO findings FROM tax_findings
     WHERE rule_id !~ '^[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$';
    SELECT count(*) INTO items FROM tax_items
     WHERE origin !~ '^(manual|rule:[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39})$';
    IF findings > 0 OR items > 0 THEN
        RAISE EXCEPTION 'contract release (T10): % tax finding(s) and % tax item(s) still have a rule id without a namespace after the rewrite', findings, items
            USING ERRCODE = 'check_violation',
                  DETAIL = 'Such a row is a bare twin beside its qualified row (the store reads both as one), which no release writes. Nothing was changed; the previous release still starts on this database.',
                  HINT = 'List them with SELECT id, tax_year_id, rule_id, key FROM tax_findings WHERE rule_id ~ ''^R[0-9]{3}$'' (and tax_items WHERE origin ~ ''^rule:R[0-9]{3}$''), delete the bare twin of each pair as the database owner with FORCE ROW LEVEL SECURITY lifted, then start this release again.';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_rule_id_check,
    ADD CONSTRAINT tax_findings_rule_id_check
    CHECK (rule_id ~ '^[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$');
ALTER TABLE tax_items DROP CONSTRAINT tax_items_origin_check,
    ADD CONSTRAINT tax_items_origin_check
    CHECK (origin ~ '^(manual|rule:[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39})$');

ALTER TABLE tax_items FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_findings FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_years FORCE ROW LEVEL SECURITY;

-- +goose Down
-- The expand CHECKs again (both forms); the ids stay qualified, which those accept.
ALTER TABLE tax_findings DROP CONSTRAINT tax_findings_rule_id_check,
    ADD CONSTRAINT tax_findings_rule_id_check
    CHECK (rule_id ~ '^(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39})$');
ALTER TABLE tax_items DROP CONSTRAINT tax_items_origin_check,
    ADD CONSTRAINT tax_items_origin_check
    CHECK (origin ~ '^(manual|rule:(R[0-9]{3}|[a-z]{2,8}:[A-Za-z0-9][A-Za-z0-9_.-]{0,39}))$');
