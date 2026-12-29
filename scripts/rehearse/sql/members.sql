-- HOUSEHOLD_MEMBERS for the runs of the app: every existing user, owners first, so identity's
-- seeding at start finds them all and adds nobody.
SELECT coalesce(string_agg(email, ',' ORDER BY (role = 'owner') DESC, created_at, email), '')
  FROM users;
