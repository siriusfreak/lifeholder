package migtest

import (
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// sqlFile is one migration file reduced to what the checks look at.
type sqlFile struct {
	name    string
	version int64
	// sections are the goose Up part (with anything before the first annotation) and the Down
	// part.
	up, down section
	// headers are the "-- +lh <key>: <value>" comment lines, by key.
	headers map[string][]string
}

// section is SQL normalised for matching: comments removed, keywords and unquoted identifiers
// lower-cased, quoted identifiers unquoted, every string literal replaced by 'L<n>' (its text is
// literals[n]), dollar-quote delimiters dropped (the bodies of functions and DO blocks are SQL
// too and stay), runs of whitespace collapsed to one space. line[i] is the source line of code[i].
type section struct {
	code     string
	line     []int
	literals []string
}

// lineAt is the source line of a byte offset into code.
func (s section) lineAt(off int) int {
	if off < len(s.line) {
		return s.line[off]
	}
	if len(s.line) > 0 {
		return s.line[len(s.line)-1]
	}
	return 1
}

// readSQLFiles parses every *.sql file at the root of fsys that goose would run, by version.
func readSQLFiles(fsys fs.FS) ([]sqlFile, error) {
	versions, err := db.Versions(fsys)
	if err != nil {
		return nil, err
	}
	out := make([]sqlFile, 0, len(versions))
	for _, v := range slices.Sorted(func(yield func(int64) bool) {
		for v := range versions {
			if !yield(v) {
				return
			}
		}
	}) {
		b, err := fs.ReadFile(fsys, versions[v])
		if err != nil {
			return nil, err
		}
		f := parseSQL(string(b))
		f.name, f.version = versions[v], v
		out = append(out, f)
	}
	return out, nil
}

// sectionBuilder collects one section's normalised code.
type sectionBuilder struct {
	code         []byte
	line         []int
	literals     []string
	pendingSpace bool
}

func (b *sectionBuilder) emit(c byte, line int) {
	if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
		b.pendingSpace = len(b.code) > 0
		return
	}
	if b.pendingSpace {
		b.code = append(b.code, ' ')
		b.line = append(b.line, line)
		b.pendingSpace = false
	}
	if 'A' <= c && c <= 'Z' {
		c += 'a' - 'A'
	}
	b.code = append(b.code, c)
	b.line = append(b.line, line)
}

func (b *sectionBuilder) section() section {
	return section{code: string(b.code), line: b.line, literals: b.literals}
}

// parseSQL normalises a goose SQL file (see section).
func parseSQL(src string) sqlFile {
	f := sqlFile{headers: map[string][]string{}}
	var up, down sectionBuilder
	cur := &up
	line := 1
	emit := func(c byte) { cur.emit(c, line) }
	emitString := func(s string) {
		for i := 0; i < len(s); i++ {
			emit(s[i])
		}
	}
	isIdent := func(c byte) bool {
		return c == '_' || c == '$' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c >= 0x80
	}
	n := len(src)
	// dollar holds the open dollar-quote delimiters, innermost last. Postgres ends a dollar-quoted
	// body at the first copy of its delimiter, whatever precedes it and whatever quotes or
	// comments the body seems to hold; closing reports whether src[i:] starts with that copy.
	var dollar []string
	closing := func(i int) bool { return len(dollar) > 0 && strings.HasPrefix(src[i:], dollar[len(dollar)-1]) }
	for i := 0; i < n; {
		c := src[i]
		switch {
		case closing(i):
			i += len(dollar[len(dollar)-1])
			dollar = dollar[:len(dollar)-1]
			emit(' ')
		case c == '\n':
			emit(c)
			line++
			i++
		case c == '-' && i+1 < n && src[i+1] == '-':
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = n - i
			}
			if len(dollar) > 0 {
				if k := strings.Index(src[i:i+end], dollar[len(dollar)-1]); k >= 0 {
					end = k
				}
			}
			comment := strings.TrimSpace(src[i+2 : i+end])
			switch {
			case strings.HasPrefix(comment, "+goose Up"):
				cur = &up
			case strings.HasPrefix(comment, "+goose Down"):
				cur = &down
			case strings.HasPrefix(comment, "+lh "):
				key, val, _ := strings.Cut(strings.TrimPrefix(comment, "+lh "), ":")
				f.headers[strings.TrimSpace(key)] = append(f.headers[strings.TrimSpace(key)], strings.TrimSpace(val))
			}
			i += end
		case c == '/' && i+1 < n && src[i+1] == '*':
			depth := 0
			for i < n {
				switch {
				case src[i] == '/' && i+1 < n && src[i+1] == '*':
					depth++
					i += 2
				case src[i] == '*' && i+1 < n && src[i+1] == '/':
					depth--
					i += 2
				case src[i] == '\n':
					line++
					i++
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}
			emit(' ')
		case c == '\'':
			escapes := i > 0 && (src[i-1] == 'e' || src[i-1] == 'E') && (i < 2 || !isIdent(src[i-2]))
			var lit strings.Builder
			i++
			for i < n {
				// A quote cannot outlive the dollar-quoted body it is in: an apostrophe in a
				// dollar-quoted text ($$don't$$) must not swallow the statements after it.
				if closing(i) {
					break
				}
				if src[i] == '\\' && escapes && i+1 < n {
					lit.WriteByte(src[i+1])
					i += 2
					continue
				}
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						lit.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				if src[i] == '\n' {
					line++
				}
				lit.WriteByte(src[i])
				i++
			}
			emitString("'L" + strconv.Itoa(len(cur.literals)) + "'")
			cur.literals = append(cur.literals, lit.String())
		case c == '"':
			end := strings.IndexByte(src[i+1:], '"')
			if end < 0 {
				end = n - i - 1
			}
			emitString(src[i+1 : i+1+end])
			i += end + 2
		case c == '$' && (i == 0 || !isIdent(src[i-1])):
			// A dollar-quote delimiter ($$ or $tag$); $1 is a parameter.
			j := i + 1
			for j < n && isIdent(src[j]) && src[j] != '$' {
				j++
			}
			if j < n && src[j] == '$' && (j == i+1 || !('0' <= src[i+1] && src[i+1] <= '9')) {
				dollar = append(dollar, src[i:j+1]) // an opening one: closing(i) caught the end
				emit(' ')
				i = j + 1
				continue
			}
			emit(c)
			i++
		default:
			emit(c)
			i++
		}
	}
	f.up, f.down = up.section(), down.section()
	return f
}

// ident matches a possibly schema-qualified identifier of normalised SQL.
const ident = `(?:[a-z_][a-z0-9_$]*\.)?[a-z_][a-z0-9_$]*`

// tableName strips the public schema; another schema stays (it never matches an Owns entry).
func tableName(s string) string { return strings.TrimPrefix(s, "public.") }

// tableRef is one statement that names a table.
type tableRef struct {
	kind  string // see refPatterns
	table string
	line  int
}

// Kinds of tableRef. refCreate creates the table, refReferences points a foreign key at it, every
// other kind changes it or its rows.
const (
	refCreate     = "creates"
	refReferences = "references"
)

// refPatterns find the statements of ADR 0003 §2 (REFERENCES, ALTER TABLE, CREATE INDEX … ON,
// INSERT INTO, UPDATE) and the other ways a file changes a table: MERGE, DELETE, TRUNCATE, DROP
// TABLE, triggers, policies, lh_enable_rls, grants and comments. The table is the last group.
var refPatterns = []struct {
	kind string
	re   *regexp.Regexp
	// list: the group is a comma-separated list of tables.
	list bool
}{
	{kind: refCreate, re: regexp.MustCompile(`\bcreate (?:(?:global |local )?(?:temporary |temp )|unlogged )?table (?:if not exists )?(` + ident + `)`)},
	{kind: refReferences, re: regexp.MustCompile(`\breferences (` + ident + `)`)},
	{kind: "alters", re: regexp.MustCompile(`\balter table (?:if exists )?(?:only )?(` + ident + `)`)},
	{kind: "indexes", re: regexp.MustCompile(`\bcreate (?:unique )?index (?:concurrently )?(?:if not exists )?(?:` + ident + ` )?on (?:only )?(` + ident + `)`)},
	{kind: "inserts into", re: regexp.MustCompile(`\binsert into (` + ident + `)`)},
	{kind: "merges into", re: regexp.MustCompile(`\bmerge into (?:only )?(` + ident + `)`)},
	{kind: "updates", re: regexp.MustCompile(`\bupdate (?:only )?(` + ident + `)(?: (?:as )?[a-z_][a-z0-9_]*)? set\b`)},
	{kind: "deletes from", re: regexp.MustCompile(`\bdelete from (?:only )?(` + ident + `)`)},
	{kind: "truncates", re: regexp.MustCompile(`\btruncate (?:table )?(?:only )?(` + ident + `(?: ?, ?` + ident + `)*)`), list: true},
	{kind: "drops", re: regexp.MustCompile(`\bdrop table (?:if exists )?(` + ident + `(?: ?, ?` + ident + `)*)`), list: true},
	{kind: "adds a trigger to", re: regexp.MustCompile(`\bcreate (?:or replace )?(?:constraint )?trigger [a-z_][a-z0-9_]* (?:before|after|instead of) [^;]*? on (` + ident + `)`)},
	{kind: "changes a policy of", re: regexp.MustCompile(`\b(?:create|alter|drop) policy (?:if exists )?[a-z_][a-z0-9_]* on (` + ident + `)`)},
	{kind: "grants on", re: regexp.MustCompile(`\b(?:grant|revoke) [^;]*? on (?:table )?(` + ident + `)`)},
	{kind: "comments on", re: regexp.MustCompile(`\bcomment on table (` + ident + `)`)},
}

// notTables are words the patterns can capture where SQL names no table: GRANT … ON SCHEMA,
// GRANT REFERENCES ON, ON CONFLICT … DO UPDATE SET and the like.
var notTables = map[string]bool{
	"on": true, "set": true, "all": true, "schema": true, "function": true, "functions": true, "sequence": true,
	"sequences": true, "type": true, "types": true, "database": true, "procedure": true, "procedures": true,
	"routine": true, "routines": true, "large": true, "foreign": true, "domain": true, "language": true,
	"tablespace": true, "parameter": true, "tables": true,
}

// enableRLS is lh_enable_rls('<table>') (migrations/20261120000000_platform_helpers.sql).
var enableRLS = regexp.MustCompile(`\blh_enable_rls ?\( ?'l(\d+)'`)

// tableRefs lists every table a section names, in order.
func (s section) tableRefs() []tableRef {
	var out []tableRef
	for _, p := range refPatterns {
		for _, m := range p.re.FindAllStringSubmatchIndex(s.code, -1) {
			g := s.code[m[2]:m[3]]
			names := []string{g}
			if p.list {
				names = strings.Split(g, ",")
			}
			for _, n := range names {
				n = tableName(strings.TrimSpace(n))
				if notTables[n] {
					continue
				}
				out = append(out, tableRef{kind: p.kind, table: n, line: s.lineAt(m[2])})
			}
		}
	}
	for _, m := range enableRLS.FindAllStringSubmatchIndex(s.code, -1) {
		i, _ := strconv.Atoi(s.code[m[2]:m[3]])
		if i < len(s.literals) {
			out = append(out, tableRef{kind: "enables RLS on", table: tableName(strings.ToLower(s.literals[i])), line: s.lineAt(m[0])})
		}
	}
	slices.SortStableFunc(out, func(a, b tableRef) int { return a.line - b.line })
	return out
}
