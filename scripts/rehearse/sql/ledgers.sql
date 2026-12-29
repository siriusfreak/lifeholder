-- Applied versions of every migration ledger: goose's tables (goose_db_version, and one per
-- source once ledgers are per source, ADR 0003) and River's. ledger|version.
SELECT format('SELECT DISTINCT %L, version_id::text FROM public.%I WHERE is_applied AND version_id > 0 ORDER BY 2',
              tablename, tablename)
  FROM pg_tables
 WHERE schemaname = 'public' AND tablename LIKE 'goose%'
 ORDER BY tablename
\gexec
SELECT format('SELECT DISTINCT %L || line, version::text FROM public.river_migration ORDER BY 1, 2', 'river_migration:')
  FROM pg_tables
 WHERE schemaname = 'public' AND tablename = 'river_migration'
\gexec
