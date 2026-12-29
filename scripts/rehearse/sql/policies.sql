-- Every row-level security policy in public and every table's RLS switches:
-- table|policy|permissive|roles|command|using|with check, and table|rls|enabled|forced.
SELECT tablename, policyname, permissive, array_to_string(roles, ','), cmd,
       coalesce(qual, ''), coalesce(with_check, '')
  FROM pg_policies
 WHERE schemaname = 'public'
 ORDER BY tablename, policyname;
SELECT c.relname, 'rls', c.relrowsecurity, c.relforcerowsecurity
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
 ORDER BY c.relname;
