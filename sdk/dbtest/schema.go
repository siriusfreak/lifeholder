package dbtest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// schemaSnapshotSQL lists what defines schema public, one line per object, with the privileges
// on it: relations (kind, RLS switches, ACL), columns (type, NOT NULL, default, ACL),
// constraints, indexes, policies, triggers, views and functions (by a hash of their definition).
// Row data is not in it; the migration ledgers' rows are compared separately (LedgerRows).
const schemaSnapshotSQL = `
SELECT format('rel %s %s rls=%s force=%s acl=%s', c.relname, c.relkind, c.relrowsecurity, c.relforcerowsecurity, c.relacl::text)
  FROM pg_class c WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
UNION ALL
SELECT format('col %s.%s %s notnull=%s default=%s acl=%s', c.relname, a.attname, format_type(a.atttypid, a.atttypmod),
              a.attnotnull, pg_get_expr(d.adbin, d.adrelid), a.attacl::text)
  FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
  LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
 WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p', 'v', 'm', 'f') AND a.attnum > 0 AND NOT a.attisdropped
UNION ALL
SELECT format('con %s.%s %s', c.relname, co.conname, pg_get_constraintdef(co.oid))
  FROM pg_constraint co JOIN pg_class c ON c.oid = co.conrelid WHERE c.relnamespace = 'public'::regnamespace
UNION ALL
SELECT format('idx %s', pg_get_indexdef(i.indexrelid))
  FROM pg_index i JOIN pg_class c ON c.oid = i.indrelid WHERE c.relnamespace = 'public'::regnamespace
UNION ALL
SELECT format('pol %s.%s cmd=%s permissive=%s roles=%s using=%s check=%s', c.relname, p.polname, p.polcmd, p.polpermissive,
              p.polroles::regrole[]::text, pg_get_expr(p.polqual, p.polrelid), pg_get_expr(p.polwithcheck, p.polrelid))
  FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid WHERE c.relnamespace = 'public'::regnamespace
UNION ALL
SELECT format('trg %s enabled=%s', pg_get_triggerdef(t.oid), t.tgenabled)
  FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid WHERE c.relnamespace = 'public'::regnamespace AND NOT t.tgisinternal
UNION ALL
SELECT format('view %s %s', c.relname, md5(pg_get_viewdef(c.oid)))
  FROM pg_class c WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('v', 'm')
UNION ALL
SELECT format('fn %s %s acl=%s', p.oid::regprocedure, md5(pg_get_functiondef(p.oid)), p.proacl::text)
  FROM pg_proc p WHERE p.pronamespace = 'public'::regnamespace AND p.prokind IN ('f', 'p')`

// SchemaSnapshot returns the definition of schema public as sorted lines (schemaSnapshotSQL), for
// comparing a database before and after a migration run or a fresh install with an upgraded one.
// Any role that can read the catalogs can take it.
func SchemaSnapshot(ctx context.Context, dsn string) ([]string, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	rows, err := conn.Query(ctx, schemaSnapshotSQL)
	if err != nil {
		return nil, err
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	slices.Sort(lines)
	return lines, nil
}

// LedgerRows returns every row of every migration ledger (goose_db_version and each
// goose_<kind>_<id>_version) as "table id version applied tstamp" lines: two databases with equal
// rows applied the same migrations at the same moments.
func LedgerRows(ctx context.Context, dsn string) ([]string, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	rows, err := conn.Query(ctx, `SELECT relname FROM pg_class
		WHERE relnamespace = 'public'::regnamespace AND relkind = 'r' AND relname LIKE 'goose\_%\_version' ORDER BY relname`)
	if err != nil {
		return nil, err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range tables {
		rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT format('%%s %%s %%s %%s %%s', %s, id, version_id, is_applied, tstamp) FROM %s ORDER BY id`,
			quoteLiteral(t), pgx.Identifier{t}.Sanitize()))
		if err != nil {
			return nil, err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		out = append(out, lines...)
	}
	return out, nil
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// DiffLines returns the lines only in a ("- ") and only in b ("+ "), both sorted, for a readable
// failure message.
func DiffLines(a, b []string) []string {
	in := func(xs []string) map[string]int {
		m := map[string]int{}
		for _, x := range xs {
			m[x]++
		}
		return m
	}
	ma, mb := in(a), in(b)
	var out []string
	for _, x := range a {
		if mb[x] > 0 {
			mb[x]--
			continue
		}
		out = append(out, "- "+x)
	}
	mb = in(b)
	for _, x := range b {
		if ma[x] > 0 {
			ma[x]--
			continue
		}
		out = append(out, "+ "+x)
	}
	return out
}
