-- The operator's step before an image older than H6 (hiding a booking from some members) starts:
-- every booking hidden from some members becomes private, hidden from everyone. Run it again: no change.
BEGIN;
ALTER TABLE transactions NO FORCE ROW LEVEL SECURITY;
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN SELECT DISTINCT owner_id, household_id FROM transactions WHERE cardinality(hidden_from) > 0 LOOP
        PERFORM set_config('app.user_id', r.owner_id::text, true);
        PERFORM set_config('app.household_id', r.household_id::text, true);
        UPDATE transactions SET visibility = 'private' WHERE owner_id = r.owner_id AND cardinality(hidden_from) > 0;
    END LOOP;
END
$$;
ALTER TABLE transactions FORCE ROW LEVEL SECURITY;
COMMIT;
