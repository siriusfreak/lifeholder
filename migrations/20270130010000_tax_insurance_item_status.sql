-- A policy's tax items take its status (ARCHITECTURE.md §9.73): a confirmed (or ended) policy's R036 items are
-- confirmed, a detected or dismissed one's are suggestions, a rejected part stays rejected. Before, confirming or typing
-- a policy left its items suggested, so the sheet (Kz 338, 502) and R036/R037 read it as unconfirmed. One-off and
-- idempotent: a detected policy the person already decided (typed by hand, or one of its parts confirmed) becomes
-- confirmed, then every R036 item takes its policy's status. FORCE RLS is lifted for the statements, as in
-- 20270122010000_shipments_expire.sql.
-- +goose Up
ALTER TABLE tax_insurances NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_items NO FORCE ROW LEVEL SECURITY;
UPDATE tax_insurances i SET status = 'confirmed'
 WHERE i.status = 'detected'
   AND (i.type_source = 'user'
        OR EXISTS (SELECT 1 FROM tax_items t
                    WHERE t.insurance_id = i.id AND t.origin = 'rule:R036' AND t.status = 'confirmed'));
UPDATE tax_items t SET status = CASE WHEN i.status IN ('confirmed', 'ended') THEN 'confirmed' ELSE 'suggested' END
  FROM tax_insurances i
 WHERE t.insurance_id = i.id AND t.origin = 'rule:R036' AND t.status <> 'rejected'
   AND t.status <> CASE WHEN i.status IN ('confirmed', 'ended') THEN 'confirmed' ELSE 'suggested' END;
ALTER TABLE tax_items FORCE ROW LEVEL SECURITY;
ALTER TABLE tax_insurances FORCE ROW LEVEL SECURITY;

-- +goose Down
-- Data only: the statuses stay as the person's decisions left them.
SELECT 1;
