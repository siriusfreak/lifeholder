-- Rows and total size (table, indexes, TOAST) of every table in public, read as the superuser,
-- which RLS does not filter, and the table's file node: a rewrite (ALTER TABLE that rewrites,
-- TRUNCATE, VACUUM FULL) gives it a new one, whatever the size does; 0 for a partitioned table.
-- One line per table: name|rows|bytes|filenode.
SELECT c.relname,
       (xpath('/row/n/text()',
              query_to_xml(format('SELECT count(*) AS n FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text,
       pg_total_relation_size(c.oid),
       coalesce(pg_relation_filenode(c.oid), 0)
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
 ORDER BY c.relname;
