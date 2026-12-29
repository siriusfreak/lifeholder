-- Tax rule-id rewrite (docs/adr/0006-tax-system-seam.md §3 step 2; roadmap T7). A data rewrite, one release after the
-- expand (20270204020000_tax_vocabulary_expand.sql): the stored rule ids and item origins take the namespace of their
-- year's jurisdiction, "R010" → "de:R010" and "rule:R013" → "rule:de:R013" (every stored year is "DE", and a bare id is
-- a German rule's). From this release on the store writes the qualified form for new rows and still reads and matches
-- both. The previous release reads both forms and matches both on write, so a rollback to it is safe; the CHECKs stay as
-- the expand left them, and the contract release (T10) requires the namespace.
--
-- - Only tax_findings.rule_id and tax_items.origin change. Text keys stay local, tax event payloads and
--   proposed_actions.cites are not rewritten: their readers normalise (ADR 0006 §3).
-- - The rewrite is a bijection within a year, so the unique indexes over (year, rule_id, key) and (year, origin,
--   origin_key) hold. A bare row whose qualified twin is stored already (neither release inserts one: both look for
--   either form first) is left as it is instead of failing the start; the store reads both as one.
-- - FORCE ROW LEVEL SECURITY hides every row from the migrating owner (NOBYPASSRLS), so it is lifted on the three
--   tables the statements read or write (ADR 0011 §2). The touch triggers are off around the updates, so updated_at
--   keeps saying when a person or an evaluation last changed a row (as in 20270204030000_payroll_figures.sql);
--   tax_items' history trigger records nothing for a write without a scope.
-- - Idempotent: a second run finds nothing bare. Rows the previous release writes bare after a rollback stay bare
--   until this rewrite runs again (the contract release repeats it before it tightens the CHECKs).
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
ALTER TABLE tax_findings FORCE ROW LEVEL SECURITY;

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
ALTER TABLE tax_items FORCE ROW LEVEL SECURITY;

ALTER TABLE tax_years FORCE ROW LEVEL SECURITY;

-- +goose Down
-- Back to the bare form, which the expand CHECKs accept: a German-shaped id of the year's namespace ("de:R010") loses
-- it, every other id stays. Rows this release inserted become what the previous release would have written.
ALTER TABLE tax_years NO FORCE ROW LEVEL SECURITY;

ALTER TABLE tax_findings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_findings DISABLE TRIGGER tax_findings_touch;
UPDATE tax_findings f SET rule_id = split_part(f.rule_id, ':', 2)
  FROM tax_years y
 WHERE y.id = f.tax_year_id AND f.rule_id ~ ('^' || lower(y.jurisdiction) || ':R[0-9]{3}$')
   AND NOT EXISTS (SELECT 1 FROM tax_findings q
                    WHERE q.tax_year_id = f.tax_year_id AND q.key = f.key AND q.visibility = f.visibility
                      AND (f.visibility = 'household' OR q.owner_id = f.owner_id)
                      AND q.rule_id = split_part(f.rule_id, ':', 2));
ALTER TABLE tax_findings ENABLE TRIGGER tax_findings_touch;
ALTER TABLE tax_findings FORCE ROW LEVEL SECURITY;

ALTER TABLE tax_items NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_items DISABLE TRIGGER tax_items_touch;
UPDATE tax_items i SET origin = 'rule:' || split_part(i.origin, ':', 3)
  FROM tax_years y
 WHERE y.id = i.tax_year_id AND i.origin ~ ('^rule:' || lower(y.jurisdiction) || ':R[0-9]{3}$')
   AND (i.origin_key IS NULL OR NOT EXISTS (SELECT 1 FROM tax_items q
                    WHERE q.tax_year_id = i.tax_year_id AND q.origin_key = i.origin_key AND q.visibility = i.visibility
                      AND (i.visibility = 'household' OR q.owner_id = i.owner_id)
                      AND q.origin = 'rule:' || split_part(i.origin, ':', 3)));
ALTER TABLE tax_items ENABLE TRIGGER tax_items_touch;
ALTER TABLE tax_items FORCE ROW LEVEL SECURITY;

ALTER TABLE tax_years FORCE ROW LEVEL SECURITY;
