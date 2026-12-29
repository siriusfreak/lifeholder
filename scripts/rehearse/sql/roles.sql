-- The four roles of deploy/db-init.sql and their attributes: role|login|superuser|bypassrls.
SELECT rolname, rolcanlogin, rolsuper, rolbypassrls
  FROM pg_roles
 WHERE rolname LIKE 'lifeholder\_%'
 ORDER BY rolname;
