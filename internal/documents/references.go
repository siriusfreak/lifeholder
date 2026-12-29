package documents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Case references (§9.44): the file numbers a letter carries about one matter (in Germany the
// Aktenzeichen, Geschäftszeichen, Schadennummer, Vorgangsnummer, Kassenzeichen, Steuernummer, the
// Rentenversicherungsnummer; the pack's documents.case_refs). Documents naming the same one belong
// to one case («Vorgang»). Customer and contract numbers are left out on purpose: every bill
// repeats them.

// CaseRef is one reference a document names: its kind and the folded value (letters and digits).
type CaseRef struct {
	Kind    string
	Value   string
	Display string
}

// CaseDocument is an extracted document visible to the caller with the case references it names.
type CaseDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	DocType    string
	Date       *time.Time
	CreatedAt  time.Time
	// SupersededBy: a newer version replaces it (the case keeps the chain's current one).
	Superseded bool
	Refs       []CaseRef
}

// The documents module's catalogues (ADR 0004 §3): the case references, payment wordings and the
// SQL preselections of German letters are the country pack's (packs/<id>/data/documents), bound at
// the start by UseCatalogs; the readers take no household, so they read the installation's pack
// (one country per installation, owner decision 2). Without a pack no reference or payment fact is
// read from a transcription and the preselections find nothing: the registers that read them
// (cases, dunning, pension, the tax statements, permits) work without these documents.
//
//   - documents.case_refs: the case references a letter names, in the order they are tried (the
//     first kind that reads a value keeps it). key is the reference kind (CaseRef.Kind), pattern an
//     RE2 pattern whose first group is the reference; tokens keeps only the leading tokens of a
//     reference that belong to it (refTokens: numbers and register letters, «12 C 345/26»).
//   - documents.patterns: the payment wordings (payment.*) and the SQL preselections (*.sql_*,
//     Postgres regular expressions); docPatterns lists the keys and the groups each reader reads.
var (
	caseRefsKind = catalog.Kind[caseRefsFile, *caseRefsFile]{ID: "documents.case_refs", Schema: 1, UniqueKeys: true,
		Check: checkCaseRefs}
	docPatternsKind = catalog.Kind[docPatternsFile, *docPatternsFile]{ID: "documents.patterns", Schema: 1, UniqueKeys: true,
		Check: checkDocPatterns}
)

func init() {
	catalog.Declare(caseRefsKind)
	catalog.Declare(docPatternsKind)
}

// caseRefEntry is one kind of case reference (documents.case_refs).
type caseRefEntry struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `yaml:"pattern"`
	Tokens        bool   `yaml:"tokens,omitempty"`
}

type caseRefsFile = catalog.File[caseRefEntry, *caseRefEntry]

// docPatternEntry is one named pattern (documents.patterns).
type docPatternEntry struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `yaml:"pattern"`
}

type docPatternsFile = catalog.File[docPatternEntry, *docPatternEntry]

// Keys of documents.patterns and the capturing groups each reader reads (-1: only matched, or SQL).
const (
	patPaymentRef        = "payment.ref"
	patPaymentAccountRef = "payment.account_ref"
	patPaymentLast4      = "payment.card_last4"
	patPaymentPaid       = "payment.paid"
	patPaymentNotPaid    = "payment.not_paid_before"
	patPaymentHint       = "payment.hint." // + the hint

	sqlDeadlineTitle  = "deadlines.sql_title"
	sqlDeadlineText   = "deadlines.sql_text"
	sqlIdentityText   = "identity.sql_text"
	sqlIdentityTitle  = "identity.sql_title"
	sqlDunningWords   = "dunning.sql_words"
	sqlStatementWords = "statements.sql_words"
	sqlPensionWords   = "pension.sql_words"
)

// paymentHints are the payment hints scanPaymentText tries, in this order (the first that matches).
var paymentHints = []string{"paypal", "klarna", "direct_debit", "card", "transfer", "cash"}

var docPatterns = func() map[string]int {
	m := map[string]int{patPaymentRef: 1, patPaymentAccountRef: 1, patPaymentLast4: 1, patPaymentPaid: -1, patPaymentNotPaid: -1,
		sqlDeadlineTitle: -1, sqlDeadlineText: -1, sqlIdentityText: -1, sqlIdentityTitle: -1, sqlDunningWords: -1,
		sqlStatementWords: -1, sqlPensionWords: -1}
	for _, h := range paymentHints {
		m[patPaymentHint+h] = -1
	}
	return m
}()

func checkCaseRefs(f *caseRefsFile) error {
	var errs []error
	for _, e := range f.Entries {
		re, err := regexp.Compile(e.Pattern)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		case re.NumSubexp() != 1:
			errs = append(errs, fmt.Errorf("entry %q: the pattern needs exactly one capturing group, the reference", e.Key))
		}
	}
	return errors.Join(errs...)
}

func checkDocPatterns(f *docPatternsFile) error {
	var errs []error
	for _, e := range f.Entries {
		groups, known := docPatterns[e.Key]
		if !known {
			errs = append(errs, fmt.Errorf("entry %q: no reader uses this pattern", e.Key))
			continue
		}
		re, err := regexp.Compile(e.Pattern)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		case groups >= 0 && re.NumSubexp() != groups:
			errs = append(errs, fmt.Errorf("entry %q has %d capturing groups, the reader reads %d", e.Key, re.NumSubexp(), groups))
		}
	}
	return errors.Join(errs...)
}

type caseRefRule struct {
	kind   string
	re     *regexp.Regexp
	tokens bool
}

// docLexicon is one pack's documents catalogues, compiled, or the neutral defaults (empty).
type docLexicon struct {
	caseRefs []caseRefRule
	re       map[string]*regexp.Regexp
	sql      map[string]string
}

var (
	neverRe     = regexp.MustCompile(`[^\x00-\x{10FFFF}]`)
	neutralDocs = &docLexicon{re: map[string]*regexp.Regexp{}, sql: map[string]string{}}
	activeDocs  atomic.Pointer[docLexicon]
)

func docLex() *docLexicon {
	if l := activeDocs.Load(); l != nil {
		return l
	}
	return neutralDocs
}

// pattern is the compiled pattern key, or one that never matches.
func (l *docLexicon) pattern(key string) *regexp.Regexp {
	if re, ok := l.re[key]; ok {
		return re
	}
	return neverRe
}

// patternRef is a pattern of the bound catalogues by its key, for the readers that keep a pattern
// in a package variable (versions.go reads docAccountRef).
type patternRef string

func (k patternRef) re() *regexp.Regexp { return docLex().pattern(string(k)) }

// FindAllStringSubmatch is regexp.Regexp's.
func (k patternRef) FindAllStringSubmatch(s string, n int) [][]string {
	return k.re().FindAllStringSubmatch(s, n)
}

// FindStringSubmatch is regexp.Regexp's.
func (k patternRef) FindStringSubmatch(s string) []string { return k.re().FindStringSubmatch(s) }

// FindAllStringIndex is regexp.Regexp's.
func (k patternRef) FindAllStringIndex(s string, n int) [][]int {
	return k.re().FindAllStringIndex(s, n)
}

// MatchString is regexp.Regexp's.
func (k patternRef) MatchString(s string) bool { return k.re().MatchString(s) }

// UseCatalogs binds the documents catalogues of the installation's country pack (its catalogue
// set; nil for an installation without a pack: the country-neutral defaults). The composition root
// calls it once at the start, after the packs are enabled.
func UseCatalogs(s *catalog.Set) error {
	l := &docLexicon{re: map[string]*regexp.Regexp{}, sql: map[string]string{}}
	seen := map[string]bool{}
	for _, f := range catalog.Docs(s, caseRefsKind) {
		for _, e := range f.Entries {
			if seen[e.Key] {
				return fmt.Errorf("documents.case_refs: %q is in two files", e.Key)
			}
			seen[e.Key] = true
			l.caseRefs = append(l.caseRefs, caseRefRule{kind: e.Key, re: regexp.MustCompile(e.Pattern), tokens: e.Tokens})
		}
	}
	for _, f := range catalog.Docs(s, docPatternsKind) {
		for _, e := range f.Entries {
			if _, dup := l.re[e.Key]; dup {
				return fmt.Errorf("documents.patterns: %q is in two files", e.Key)
			}
			l.re[e.Key] = regexp.MustCompile(e.Pattern) // the kind's check compiled it
			if strings.Contains(e.Key, ".sql_") {
				l.sql[e.Key] = e.Pattern
			}
		}
	}
	activeDocs.Store(l)
	return nil
}

// caseRefs reads the case references of a transcription.
func caseRefs(text string) []CaseRef {
	var out []CaseRef
	seen := map[string]bool{}
	for _, r := range docLex().caseRefs {
		for _, m := range r.re.FindAllStringSubmatch(text, 4) {
			raw := m[1]
			if r.tokens {
				raw = refTokens(raw)
			}
			disp := strings.TrimSpace(strings.Trim(raw, " ./-"))
			v := normRef(disp)
			if len(v) < 5 || !strings.ContainsAny(v, "0123456789") || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, CaseRef{Kind: r.kind, Value: v, Display: disp})
		}
	}
	return out
}

var (
	refDateRe  = regexp.MustCompile(`^\d{1,2}\.\d{1,2}\.(?:\d{2}|\d{4})?$`)
	refShortRe = regexp.MustCompile(`^[A-ZÄÖÜ]{1,4}$`)
)

// refTokens keeps the leading space-separated tokens of an Aktenzeichen that belong to it: tokens
// with a digit («12», «345/26», «AB-4711») and short upper-case register letters («C», «O», «UR»).
// It stops at the first ordinary word («Datum», «Ihre») or a date, so «12 C 345/26 Datum
// 03.05.2026» reads as «12 C 345/26».
func refTokens(s string) string {
	fields := strings.Fields(s)
	n := 0
	for i, f := range fields {
		t := strings.Trim(f, ".,;:")
		if t == "" || refDateRe.MatchString(f) {
			break
		}
		digit := strings.ContainsAny(t, "0123456789")
		if !digit && !refShortRe.MatchString(t) {
			break
		}
		if digit {
			n = i + 1 // trailing letters without a number after it («… AG Berlin») are not part of it
		}
	}
	return strings.Join(fields[:n], " ")
}

// refCache keeps the references read per document version (id, updated_at), so listing cases'
// suggestions does not re-read every transcription.
type refCache struct {
	mu sync.Mutex
	m  map[uuid.UUID]cachedRefs
}

type cachedRefs struct {
	at   time.Time
	refs []CaseRef
}

// caseText bounds the transcription read for references (they sit in the letterhead).
const caseText = 8000

// maxCacheEntries bounds the cache (a household holds a few thousand documents).
const maxCacheEntries = 20000

// CaseDocuments lists the extracted documents visible in sc with the case references they name
// (documents naming none are left out).
func (s *Service) CaseDocuments(ctx context.Context, sc scope.Scope) ([]CaseDocument, error) {
	var out []CaseDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (owner_id, COALESCE(dup_key, id::text))
				id, owner_id, visibility, COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), COALESCE(merchant, ''),
				COALESCE(doc_type, ''), doc_date, created_at, updated_at,
				EXISTS (SELECT 1 FROM documents n WHERE n.supersedes_id = documents.id)
			FROM documents WHERE status = 'extracted'
			ORDER BY owner_id, COALESCE(dup_key, id::text), created_at, id`)
		if err != nil {
			return err
		}
		var all []CaseDocument
		var stamps []time.Time
		for rows.Next() {
			var d CaseDocument
			var vis string
			var at time.Time
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.Issuer, &d.DocType, &d.Date, &d.CreatedAt, &at,
				&d.Superseded); err != nil {
				rows.Close()
				return err
			}
			d.Visibility = scope.Visibility(vis)
			all = append(all, d)
			stamps = append(stamps, at)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var miss []uuid.UUID
		s.caseRefs.mu.Lock()
		if s.caseRefs.m == nil {
			s.caseRefs.m = map[uuid.UUID]cachedRefs{}
		}
		for i, d := range all {
			if c, ok := s.caseRefs.m[d.ID]; ok && c.at.Equal(stamps[i]) {
				all[i].Refs = c.refs
			} else {
				miss = append(miss, d.ID)
			}
		}
		s.caseRefs.mu.Unlock()
		if len(miss) > 0 {
			rows, err := tx.Query(ctx, `SELECT id, updated_at, left(COALESCE(extracted->>'full_text', ''), $2)
				FROM documents WHERE id = ANY($1)`, miss, caseText)
			if err != nil {
				return err
			}
			got := map[uuid.UUID][]CaseRef{}
			s.caseRefs.mu.Lock()
			for rows.Next() {
				var id uuid.UUID
				var at time.Time
				var text string
				if err := rows.Scan(&id, &at, &text); err != nil {
					s.caseRefs.mu.Unlock()
					rows.Close()
					return err
				}
				r := caseRefs(text)
				got[id] = r
				if len(s.caseRefs.m) < maxCacheEntries {
					s.caseRefs.m[id] = cachedRefs{at: at, refs: r}
				}
			}
			s.caseRefs.mu.Unlock()
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for i, d := range all {
				if r, ok := got[d.ID]; ok {
					all[i].Refs = r
				}
			}
		}
		for _, d := range all {
			if len(d.Refs) > 0 {
				out = append(out, d)
			}
		}
		return nil
	})
	return out, err
}
