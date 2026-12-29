-- Privileges held on objects in public, by grantee: relations (tables, views, sequences),
-- columns and functions. kind|object|grantee|privileges.
SELECT 'relation', c.relname, coalesce(r.rolname, 'PUBLIC'),
       string_agg(a.privilege_type, ',' ORDER BY a.privilege_type)
  FROM pg_class c
  JOIN pg_namespace n ON n.oid = c.relnamespace
 CROSS JOIN LATERAL aclexplode(c.relacl) a
  LEFT JOIN pg_roles r ON r.oid = a.grantee
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
 GROUP BY 1, 2, 3
UNION ALL
SELECT 'column', c.relname || '.' || at.attname, coalesce(r.rolname, 'PUBLIC'),
       string_agg(a.privilege_type, ',' ORDER BY a.privilege_type)
  FROM pg_attribute at
  JOIN pg_class c ON c.oid = at.attrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace
 CROSS JOIN LATERAL aclexplode(at.attacl) a
  LEFT JOIN pg_roles r ON r.oid = a.grantee
 WHERE n.nspname = 'public' AND at.attacl IS NOT NULL AND NOT at.attisdropped
 GROUP BY 1, 2, 3
UNION ALL
SELECT 'function', p.oid::regprocedure::text, coalesce(r.rolname, 'PUBLIC'),
       string_agg(a.privilege_type, ',' ORDER BY a.privilege_type)
  FROM pg_proc p
  JOIN pg_namespace n ON n.oid = p.pronamespace
 CROSS JOIN LATERAL aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) a
  LEFT JOIN pg_roles r ON r.oid = a.grantee
 WHERE n.nspname = 'public'
   AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
 GROUP BY 1, 2, 3
 ORDER BY 1, 2, 3;
