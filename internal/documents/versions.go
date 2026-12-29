package documents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Document versions (§9.44): a renewed Versicherungsschein, a Mietvertrag Nachtrag or a geänderter
// Bescheid supersedes the earlier paper. The chain lives in documents.supersedes_id (newer → older,
// one owner, no branches). The detection links an owner's documents of the same type and issuer
// that name the same contract, policy, customer or tax number, each to the latest one dated before
// it; what a person linked or unlinked by hand (versions_locked) it never touches.

// ErrConflict is returned when a link would branch or loop a version chain.
var ErrConflict = errors.New("documents: version conflict")

// MaxOriginalLocation bounds the «where is the paper original» text in runes (matches the column check).
const MaxOriginalLocation = 200

// maxChain bounds a version chain walked in either direction.
const maxChain = 50

// Version is one document of a version chain.
type Version struct {
	ID               uuid.UUID
	Title            string
	Issuer           string
	DocType          string
	Date             *time.Time
	CreatedAt        time.Time
	OriginalLocation *string
	// Source is how it was linked to its predecessor: auto | manual ("" for the oldest).
	Source string
	// Current: no newer version.
	Current bool
}

// VersionsView is a document's chain, newest first, and (for its owner) the documents it could be
// linked to as a newer version of.
type VersionsView struct {
	Chain      []Version
	Candidates []Version
	// KeepOriginal names why the paper original matters for this kind of document ("" = no hint).
	KeepOriginal string
}

// versionDocTypes are the types whose papers replace each other; receipts, invoices, payslips and
// statements are periodic, never versions of one another. Bank letters and other papers can be
// linked by hand only: a bank's letters all carry the customer number.
var versionDocTypes = []string{"contract", "insurance", "tax_notice"}

// periodicTitle marks a periodic or one-off letter (a bill, a reminder, a statement, a cancellation)
// that names a contract number but is no new version of the contract.
var periodicTitle = regexp.MustCompile(`(?i)(rechnung|mahnung|erinnerung|kontoauszug|quittung|k(ü|ue)ndigung|` +
	`bescheinigung|abrechnung|beitragsanpassung|zahlungsaufforderung|lastschrift|invoice|receipt|statement|reminder|` +
	`schaden|erstattung|leistungs|mitteilung)`)

// taxNumberRe reads a Steuernummer («Steuernummer 12/345/67890», «St.-Nr. 1234567890123»).
var taxNumberRe = regexp.MustCompile(`(?i)\b(?:steuer[-\s]?(?:nummer|nr)|st\.?[-\s]?nr)\.?\s*[:#]?\s*(\d{2,3}/\d{3,4}/\d{4,5}|\d{10,13})\b`)

// yearRe finds a year in a Bescheid's title («Einkommensteuerbescheid 2024»).
var yearRe = regexp.MustCompile(`\b20[0-9]{2}\b`)

// prepaymentRe tells a Vorauszahlungsbescheid from the assessment itself: they share number and year.
var prepaymentRe = regexp.MustCompile(`(?i)vorauszahlung`)

// versionDoc is what the detection reads of one document.
type versionDoc struct {
	ID         uuid.UUID
	DocType    string
	Issuer     string
	Title      string
	Date       *time.Time
	CreatedAt  time.Time
	Refs       []string
	TaxYear    string
	Supersedes *uuid.UUID
	Source     string
	Locked     bool
}

// normIssuer folds an issuer name for comparison: lower case, letters and digits, legal forms out.
func normIssuer(s string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		switch w {
		case "gmbh", "ag", "se", "kg", "co", "mbh", "ev", "e", "v", "kgaa", "ohg", "ug", "der", "die", "das":
			continue
		}
		b.WriteString(w)
	}
	return b.String()
}

// normRef folds a reference: upper case, letters and digits only.
func normRef(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// versionRefs reads the contract, policy, customer and tax numbers a transcription states.
func versionRefs(text string) []string {
	var out []string
	add := func(r string) {
		r = normRef(r)
		if len(r) >= 6 && strings.ContainsAny(r, "0123456789") && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	for _, m := range docAccountRef.FindAllStringSubmatch(text, 6) {
		add(m[1])
	}
	for _, m := range taxNumberRe.FindAllStringSubmatch(text, 3) {
		add(m[1])
	}
	return out
}

// versionKeys are the groups a document belongs to: type, issuer, reference (and for a tax notice
// the year and whether it is a Vorauszahlungsbescheid). None when it is not versionable.
func versionKeys(d versionDoc) []string {
	if !slices.Contains(versionDocTypes, d.DocType) || d.Date == nil || periodicTitle.MatchString(d.Title) {
		return nil
	}
	issuer := normIssuer(d.Issuer)
	if issuer == "" || len(d.Refs) == 0 {
		return nil
	}
	extra := ""
	if d.DocType == "tax_notice" {
		if d.TaxYear == "" {
			return nil // a Bescheid of another year is no version of this one
		}
		extra = "|" + d.TaxYear
		// By the title only: an assessment's text has a Vorauszahlungen section too.
		if prepaymentRe.MatchString(d.Title) {
			extra += "|vz"
		}
	}
	keys := make([]string, 0, len(d.Refs))
	for _, r := range d.Refs {
		keys = append(keys, d.DocType+"|"+issuer+"|"+r+extra)
	}
	return keys
}

// planVersions decides each document's predecessor: the latest document of a shared group dated
// strictly before it (same-day papers are copies or enclosures, not versions). A predecessor goes to
// its earliest claimant only, so the chain never branches. keys maps a document to its groups.
func planVersions(docs []versionDoc, keys map[uuid.UUID][]string) map[uuid.UUID]uuid.UUID {
	byID := make(map[uuid.UUID]versionDoc, len(docs))
	groups := map[string][]uuid.UUID{}
	for _, d := range docs {
		byID[d.ID] = d
		for _, k := range keys[d.ID] {
			groups[k] = append(groups[k], d.ID)
		}
	}
	want := map[uuid.UUID]uuid.UUID{}
	for _, d := range docs {
		var best *versionDoc
		for _, k := range keys[d.ID] {
			for _, oid := range groups[k] {
				o := byID[oid]
				if oid == d.ID || !o.Date.Before(*d.Date) {
					continue
				}
				if best == nil || o.Date.After(*best.Date) || (o.Date.Equal(*best.Date) && o.CreatedAt.After(best.CreatedAt)) {
					best = &o
				}
			}
		}
		if best != nil {
			want[d.ID] = best.ID
		}
	}
	// One successor per predecessor: the earliest claimant keeps it.
	claim := map[uuid.UUID]uuid.UUID{}
	for id, pred := range want {
		cur, ok := claim[pred]
		if !ok {
			claim[pred] = id
			continue
		}
		a, b := byID[id], byID[cur]
		if a.Date.Before(*b.Date) || (a.Date.Equal(*b.Date) && a.CreatedAt.Before(b.CreatedAt)) {
			claim[pred] = id
		}
	}
	out := map[uuid.UUID]uuid.UUID{}
	for pred, id := range claim {
		out[id] = pred
	}
	return out
}

// versionText bounds the transcription the detection reads (numbers sit in the letterhead).
const versionText = 8000

// detectVersions links the caller's own documents (in tx, the owner's scope) and returns how many
// links changed.
func detectVersions(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(doc_type, ''), COALESCE(merchant, extracted->'issuer'->>'name', ''),
			COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), doc_date, created_at,
			left(COALESCE(extracted->>'full_text', ''), $2), COALESCE(extracted->'tax_relevance'->>'year', ''),
			supersedes_id, COALESCE(version_source, ''), versions_locked
		FROM documents WHERE owner_id = lh_user_id() AND status = 'extracted' AND doc_type = ANY($1)
		ORDER BY created_at, id`, versionDocTypes, versionText)
	if err != nil {
		return 0, err
	}
	var docs []versionDoc
	keys := map[uuid.UUID][]string{}
	for rows.Next() {
		var d versionDoc
		var text string
		if err := rows.Scan(&d.ID, &d.DocType, &d.Issuer, &d.Title, &d.Date, &d.CreatedAt, &text, &d.TaxYear,
			&d.Supersedes, &d.Source, &d.Locked); err != nil {
			rows.Close()
			return 0, err
		}
		d.Refs = versionRefs(text)
		if d.DocType == "tax_notice" && d.TaxYear == "" {
			if m := yearRe.FindString(d.Title); m != "" {
				d.TaxYear = m
			}
		}
		keys[d.ID] = versionKeys(d)
		docs = append(docs, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	plan := planVersions(docs, keys)
	// Predecessors a person linked by hand stay theirs.
	held := map[uuid.UUID]bool{}
	for _, d := range docs {
		if d.Supersedes != nil && (d.Locked || d.Source == "manual") {
			held[*d.Supersedes] = true
		}
	}
	type change struct {
		id   uuid.UUID
		pred *uuid.UUID
	}
	var changes []change
	for _, d := range docs {
		if d.Locked || d.Source == "manual" {
			continue
		}
		var want *uuid.UUID
		if p, ok := plan[d.ID]; ok && !held[p] {
			want = &p
		}
		if (want == nil) != (d.Supersedes == nil) || (want != nil && *want != *d.Supersedes) {
			changes = append(changes, change{d.ID, want})
		}
	}
	// Clear first, then set: a predecessor moving between documents never trips the unique index.
	for _, c := range changes {
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = NULL, version_source = NULL
			WHERE id = $1 AND supersedes_id IS NOT NULL`, c.id); err != nil {
			return 0, err
		}
	}
	for _, c := range changes {
		if c.pred == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2, version_source = 'auto' WHERE id = $1`,
			c.id, *c.pred); err != nil {
			return 0, err
		}
	}
	return len(changes), nil
}

// DetectVersions runs the detection over the caller's own documents.
func (s *Service) DetectVersions(ctx context.Context, sc scope.Scope) (int, error) {
	var n int
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		n, err = detectVersions(ctx, tx)
		return err
	})
	return n, err
}

// chainSQL walks a document's chain both ways (older through supersedes_id, newer through the rows
// that supersede it) as far as the caller sees.
const chainSQL = `WITH RECURSIVE older(id, depth) AS (
	SELECT id, 0 FROM documents WHERE id = $1
	UNION ALL
	SELECT d.supersedes_id, o.depth + 1 FROM older o JOIN documents d ON d.id = o.id
	WHERE d.supersedes_id IS NOT NULL AND o.depth < $2
), newer(id, depth) AS (
	SELECT id, 0 FROM documents WHERE id = $1
	UNION ALL
	SELECT d.id, n.depth - 1 FROM newer n JOIN documents d ON d.supersedes_id = n.id WHERE n.depth > -$2
), chain AS (SELECT id, depth FROM older UNION SELECT id, depth FROM newer)
SELECT d.id, COALESCE(NULLIF(btrim(d.extracted->>'title'), ''), d.title), COALESCE(d.merchant, ''), COALESCE(d.doc_type, ''),
	d.doc_date, d.created_at, d.original_location, COALESCE(d.version_source, ''),
	NOT EXISTS (SELECT 1 FROM documents n WHERE n.supersedes_id = d.id)
FROM chain c JOIN documents d ON d.id = c.id ORDER BY c.depth`

func scanVersions(rows pgx.Rows) ([]Version, error) {
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.ID, &v.Title, &v.Issuer, &v.DocType, &v.Date, &v.CreatedAt, &v.OriginalLocation, &v.Source,
			&v.Current); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// maxCandidates bounds the documents offered as a predecessor.
const maxCandidates = 30

// Versions returns the chain of a visible document, newest first; its owner also gets the own
// documents of the same type (same issuer first) it could be linked to as their newer version.
func (s *Service) Versions(ctx context.Context, sc scope.Scope, id uuid.UUID) (VersionsView, error) {
	var out VersionsView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := getDocument(ctx, tx, id, false, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, chainSQL, id, maxChain)
		if err != nil {
			return err
		}
		if out.Chain, err = scanVersions(rows); err != nil {
			return err
		}
		out.KeepOriginal = KeepOriginal(deref(d.DocType), d.Label()+" "+deref(d.ExtractedTitle))
		if d.OwnerID != sc.UserID {
			return nil
		}
		inChain := make([]uuid.UUID, 0, len(out.Chain))
		for _, v := range out.Chain {
			inChain = append(inChain, v.ID)
		}
		rows, err = tx.Query(ctx, `SELECT d.id, COALESCE(NULLIF(btrim(d.extracted->>'title'), ''), d.title), COALESCE(d.merchant, ''),
				COALESCE(d.doc_type, ''), d.doc_date, d.created_at, d.original_location, COALESCE(d.version_source, ''),
				NOT EXISTS (SELECT 1 FROM documents n WHERE n.supersedes_id = d.id)
			FROM documents d
			WHERE d.owner_id = lh_user_id() AND d.id <> ALL($1) AND d.status = 'extracted'
			  AND d.doc_type IS NOT DISTINCT FROM $2
			  AND NOT EXISTS (SELECT 1 FROM documents n WHERE n.supersedes_id = d.id)
			ORDER BY (lower(COALESCE(d.merchant, '')) = lower($3)) DESC, COALESCE(d.doc_date, d.created_at::date) DESC, d.id
			LIMIT $4`, inChain, d.DocType, deref(d.Issuer), maxCandidates)
		if err != nil {
			return err
		}
		out.Candidates, err = scanVersions(rows)
		return err
	})
	return out, err
}

// SetSupersedes makes id the newer version of older (nil: unlinks its predecessor). Owner only, both
// documents the caller's own; the chain must not branch or loop. The person's choice locks the
// document against the detection.
func (s *Service) SetSupersedes(ctx context.Context, sc scope.Scope, id uuid.UUID, older *uuid.UUID) (Document, error) {
	if older != nil && *older == id {
		return Document{}, fmt.Errorf("%w: a document cannot replace itself", ErrInvalid)
	}
	var out Document
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		d, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if older != nil {
			o, err := getDocument(ctx, tx, *older, false, false)
			if err != nil {
				return err
			}
			if o.OwnerID != sc.UserID {
				return ErrForbidden
			}
			// A loop: older is already newer than id somewhere up the chain.
			var loop bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up(id, depth) AS (
					SELECT supersedes_id, 1 FROM documents WHERE id = $1 AND supersedes_id IS NOT NULL
					UNION ALL SELECT d.supersedes_id, u.depth + 1 FROM up u JOIN documents d ON d.id = u.id
					WHERE d.supersedes_id IS NOT NULL AND u.depth < $3)
				SELECT EXISTS (SELECT 1 FROM up WHERE id = $2)`, *older, id, maxChain).Scan(&loop); err != nil {
				return err
			}
			if loop {
				return fmt.Errorf("%w: that document is already a newer version of this one", ErrConflict)
			}
			// The older one's current successor (another document) loses it, unless a person set it.
			var other *uuid.UUID
			var locked bool
			err = tx.QueryRow(ctx, `SELECT id, versions_locked OR version_source = 'manual' FROM documents
				WHERE supersedes_id = $1 AND id <> $2`, *older, id).Scan(&other, &locked)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
			case err != nil:
				return err
			case locked:
				return fmt.Errorf("%w: another document is already its newer version", ErrConflict)
			default:
				if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = NULL, version_source = NULL WHERE id = $1`, *other); err != nil {
					return err
				}
			}
		}
		var src any
		if older != nil {
			src = "manual"
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET supersedes_id = $2, version_source = $3, versions_locked = true WHERE id = $1`,
			id, older, src); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23514") {
				return fmt.Errorf("%w: %s", ErrConflict, pg.Message)
			}
			return err
		}
		if err := s.publish(ctx, tx, d, KindUpdated, d.Visibility); err != nil {
			return err
		}
		out, err = getDocument(ctx, tx, id, true, false)
		return err
	})
	return out, err
}

// supersededBy returns the newer version of a document the caller sees, if any.
func supersededBy(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*uuid.UUID, error) {
	var n uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM documents WHERE supersedes_id = $1`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// keepOriginalRules name kinds of paper whose original matters, with the reason (law cited). The
// UI shows the hint next to the «оригинал» field; nothing is enforced.
var keepOriginalRules = []struct {
	re     *regexp.Regexp
	reason string
}{
	// A notarial will or an Erbvertrag (always notarial, §2276 Abs. 1 BGB) needs no handwriting
	// (§2232 BGB); its Urschrift goes into official custody (§34 BeurkG). Checked before the
	// handwritten rule, which only §2247 BGB covers.
	{regexp.MustCompile(`(?i)erbvertrag|notariell\w*\s+testament|(?:öffentlich|oeffentlich)\w*\s+testament|hinterlegungsschein|verwahrungsbuch|testamentsregister`), "will_notarial"},
	{regexp.MustCompile(`(?i)testament|letzter\s+wille`), "testament"},
	{regexp.MustCompile(`(?i)aufenthaltstitel|aufenthaltserlaubnis|niederlassungserlaubnis|blaue\s+karte|reisepass|passport|fiktionsbescheinigung|einbürgerungsurkunde|einbuergerungsurkunde`), "residence"},
	{regexp.MustCompile(`(?i)geburtsurkunde|heiratsurkunde|eheurkunde|sterbeurkunde|personenstand|apostille|birth\s+certificate|marriage\s+certificate`), "civil_status"},
	{regexp.MustCompile(`(?i)zeugnis|diplom|abschlusszeugnis|studienbescheinigung|immatrikulation|renteninformation|versicherungsverlauf|sozialversicherungsausweis`), "pension"},
	{regexp.MustCompile(`(?i)mietvertrag|darlehensvertrag|kreditvertrag|bürgschaft|buergschaft|kaufvertrag|arbeitsvertrag|vollmacht`), "signed_contract"},
}

// KeepOriginal returns the reason the paper original of a document matters ("" = none known):
// testament (§2247 BGB: a handwritten will exists only as the signed handwritten original),
// will_notarial (§§2232, 2276 Abs. 1 BGB, §34 BeurkG: the Urschrift is in official custody; keep the
// Hinterlegungsschein and the copy), residence (§48 Abs. 1 AufenthG:
// pass and Aufenthaltstitel to be shown on demand), civil_status (Urkunden the Ausländerbehörde and
// the Einbürgerung ask for in the original, §82 Abs. 1 AufenthG / §10 StAG), pension (§149 Abs. 4
// SGB VI: evidence for the Kontenklärung), signed_contract (§416 ZPO: the signed original proves
// the declarations; a scan is only Augenschein).
func KeepOriginal(docType, title string) string {
	for _, r := range keepOriginalRules {
		if r.re.MatchString(title) {
			return r.reason
		}
	}
	if docType == "contract" {
		return "signed_contract"
	}
	return ""
}
