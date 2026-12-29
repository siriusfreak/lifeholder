package documents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. Every statement relies on RLS for visibility; explicit owner
// predicates appear only where the intent is "mine", never as the security boundary.

// summaryColumns are the list columns; the extraction itself stays out of lists (it holds the full
// transcription). The extraction's facts come from the generated columns of migration
// documents_search.
const summaryColumns = `id, owner_id, household_id, visibility, blob_key, sha256, mime_type, size_bytes, filename,
	title, source, status, doc_type, merchant, doc_date, extracted->>'summary', extracted->>'title', total::text, currency,
	tax_category, dup_key, extraction_provider, extraction_model, extracted_at, created_at, updated_at, supersedes_id,
	original_location, original_blob_key, pdf_unlocked, page_count, pages_state, pages_proposal, epc`

func scanDocument(row pgx.Row, withExtraction bool, extra ...any) (Document, error) {
	var d Document
	var vis, source, status string
	var total *string
	dest := []any{&d.ID, &d.OwnerID, &d.HouseholdID, &vis, &d.BlobKey, &d.SHA256, &d.MIMEType, &d.SizeBytes, &d.Filename,
		&d.Title, &source, &status, &d.DocType, &d.Issuer, &d.DocumentDate, &d.Summary, &d.ExtractedTitle, &total, &d.Currency,
		&d.TaxCategory, &d.dupKey, &d.ExtractionProvider, &d.ExtractionModel, &d.ExtractedAt, &d.CreatedAt, &d.UpdatedAt,
		&d.SupersedesID, &d.OriginalLocation, &d.originalBlob, &d.PDFUnlocked, &d.PageCount, &d.PagesState,
		&d.PagesProposal, &d.EPC}
	if withExtraction {
		dest = append(dest, &d.Extracted)
	}
	dest = append(dest, extra...)
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Document{}, ErrNotFound
		}
		return Document{}, err
	}
	d.Visibility, d.Source, d.Status = scope.Visibility(vis), Source(source), Status(status)
	if total != nil {
		if v, err := decimal.NewFromString(*total); err == nil {
			d.Total = &v
		}
	}
	return d, nil
}

type newRow struct {
	scope      scope.Scope
	visibility scope.Visibility
	blobKey    uuid.UUID
	sha256     []byte
	mimeType   string
	size       int64
	filename   string
	title      string
	source     Source
	sourceRef  string
}

// insertDocument inserts a row unless the owner already has the same content; ok is false then.
func insertDocument(ctx context.Context, tx pgx.Tx, r newRow) (Document, bool, error) {
	var ref *string
	if r.sourceRef != "" {
		ref = &r.sourceRef
	}
	d, err := scanDocument(tx.QueryRow(ctx, `INSERT INTO documents
		(owner_id, household_id, visibility, blob_key, sha256, mime_type, size_bytes, filename, title, source, source_ref)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (owner_id, sha256) DO NOTHING
		RETURNING `+summaryColumns,
		r.scope.UserID, r.scope.HouseholdID, string(r.visibility), r.blobKey, r.sha256, r.mimeType, r.size, r.filename,
		r.title, string(r.source), ref), false)
	if errors.Is(err, ErrNotFound) {
		return Document{}, false, nil
	}
	return d, err == nil, err
}

func getBySHA(ctx context.Context, tx pgx.Tx, owner uuid.UUID, sum []byte) (Document, error) {
	// The original's hash counts too: a locked PDF delivered again is the document already unlocked.
	return scanDocument(tx.QueryRow(ctx, `SELECT `+summaryColumns+` FROM documents
		WHERE owner_id = $1 AND (sha256 = $2 OR original_sha256 = $2) ORDER BY sha256 = $2 DESC LIMIT 1`, owner, sum), false)
}

func getDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID, withExtraction, forUpdate bool) (Document, error) {
	cols := summaryColumns
	if withExtraction {
		cols += ", extracted"
	}
	q := `SELECT ` + cols + ` FROM documents WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	d, err := scanDocument(tx.QueryRow(ctx, q, id), withExtraction)
	if err != nil {
		return d, err
	}
	docs := []Document{d}
	if err := hideInvisibleOlder(ctx, tx, docs); err != nil {
		return Document{}, err
	}
	return docs[0], nil
}

// hideInvisibleOlder clears SupersedesID where the older version is not visible to the caller (RLS),
// e.g. the owner's private policy behind a shared newer one: the household member must not learn
// that a hidden document exists (§9.44).
func hideInvisibleOlder(ctx context.Context, tx pgx.Tx, docs []Document) error {
	var ids []uuid.UUID
	for _, d := range docs {
		if d.SupersedesID != nil {
			ids = append(ids, *d.SupersedesID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM documents WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	visible, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for i := range docs {
		if docs[i].SupersedesID != nil && !slices.Contains(visible, *docs[i].SupersedesID) {
			docs[i].SupersedesID = nil
		}
	}
	return nil
}

// listSQL folds each owner's copies of one purchase (dup_key) into one card: copies counts them
// over everything in the scope, the card shown is the earliest copy that matches the filters, and
// total counts cards. RLS decides what is visible; the scope predicates only narrow it. The query
// words are matched in the text search configurations $18 (ADR 0009 §5).
const listSQL = `WITH q AS (SELECT documents_query($12::text[], $18::text[]::regconfig[]) AS tsq),
base AS (
	-- A split or merged source (§9.50, §9.69) is no copy: its successor holds the same purchase.
	SELECT d.*, count(*) FILTER (WHERE d.status NOT IN ('split', 'merged'))
			OVER (PARTITION BY d.owner_id, COALESCE(d.dup_key, d.id::text)) AS copies,
		(SELECT n.id FROM documents n WHERE n.supersedes_id = d.id) AS superseded_by
	FROM documents d
	WHERE ($1 = 'all' OR ($1 = 'mine' AND d.owner_id = lh_user_id()) OR ($1 = 'household' AND d.visibility = 'household'))
),
f AS (
	SELECT base.*,
		row_number() OVER (PARTITION BY owner_id, COALESCE(dup_key, id::text) ORDER BY created_at, id) AS rn,
		CASE WHEN q.tsq IS NULL THEN 0
		     ELSE ts_rank_cd(search_tsv, q.tsq) + word_similarity($13, search_label) END AS rank,
		COALESCE(doc_date, (created_at AT TIME ZONE $17)::date) AS eff_date
	FROM base CROSS JOIN q
	WHERE ($2 = '' OR source = $2)
	  AND (($3 = '' AND status NOT IN ('split', 'merged')) OR status = $3)
	  AND ($4 = '' OR visibility = $4)
	  AND ($5 = '' OR ($5 = 'unknown' AND doc_type IS NULL) OR doc_type = $5)
	  AND ($6 = '' OR lower(merchant) = lower($6))
	  AND ($7::date IS NULL OR COALESCE(doc_date, (created_at AT TIME ZONE $17)::date) >= $7::date)
	  AND ($8::date IS NULL OR COALESCE(doc_date, (created_at AT TIME ZONE $17)::date) <= $8::date)
	  AND ($9::text IS NULL OR total >= $9::text::numeric)
	  AND ($10::text IS NULL OR total <= $10::text::numeric)
	  AND ($11 = '' OR ($11 = 'relevant' AND tax_category IS NOT NULL) OR tax_category = $11)
	  AND (NOT $16 OR superseded_by IS NULL)
	  AND (q.tsq IS NULL OR search_tsv @@ q.tsq OR word_similarity($13, search_label) >= 0.5)
),
page AS (
	SELECT f.*, count(*) OVER () AS total_cards FROM f WHERE rn = 1
	ORDER BY %s
	LIMIT $14 OFFSET $15
)
SELECT ` + summaryColumns + `, copies, total_cards, superseded_by,
	-- The passage around the hits of the transcription; parseSnippet drops it when nothing in it
	-- matched (the hit was in the title or sender).
	CASE WHEN q.tsq IS NULL OR extracted->>'full_text' IS NULL THEN NULL
	     ELSE ts_headline('simple'::regconfig,
	          translate(left(extracted->>'full_text', 20000), E'\uE000\uE001', ''), q.tsq,
	          'StartSel=' || E'\uE000' || ', StopSel=' || E'\uE001' || ', MaxWords=24, MinWords=8, ShortWord=2, MaxFragments=2, FragmentDelimiter=" … "')
	END
FROM page CROSS JOIN q
ORDER BY %s`

// knownConfigs keeps the configurations of index's language table (never nil: the parameter is a
// text array).
func knownConfigs(configs []string) []string {
	out := []string{}
	for _, c := range configs {
		if index.KnownConfig(c) {
			out = append(out, c)
		}
	}
	return out
}

// sortSQL are the ORDER BY clauses of each sort (inner page query, then outer re-sort over the
// page's columns). Ties end on id so pages never overlap.
var sortSQL = map[Sort]string{
	SortRelevance:  "rank DESC, eff_date DESC, created_at DESC, id DESC",
	SortDate:       "eff_date DESC, created_at DESC, id DESC",
	SortAmountDesc: "total DESC NULLS LAST, eff_date DESC, id DESC",
	SortAmountAsc:  "total ASC NULLS LAST, eff_date DESC, id DESC",
	SortAdded:      "created_at DESC, id DESC",
}

// zoneName is the Postgres name of the household zone: an upload at 00:30 in Berlin is on that day,
// not on the UTC day before as created_at::date in a UTC session would have it. nil = UTC.
func zoneName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	return loc.String()
}

func decimalArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.String()
}

// listDocuments reads one page of cards, its query words matched in the default content languages
// (German, Russian, English: what the list always searched in) until the service passes the
// household's own to listDocumentsIn. zone is the household zone a document without a date of its
// own is dated, filtered and sorted in by its import day (see zoneName).
func listDocuments(ctx context.Context, tx pgx.Tx, f ListFilter, offset int, zone string) ([]Document, int, error) {
	return listDocumentsIn(ctx, tx, f, offset, zone, index.Configs(index.DefaultLanguages))
}

// listDocumentsIn is listDocuments with the query words matched in configs, the text search
// configurations of the household's content languages (index.Configs).
func listDocumentsIn(ctx context.Context, tx pgx.Tx, f ListFilter, offset int, zone string, configs []string) ([]Document, int, error) {
	order := sortSQL[f.Sort]
	// The outer query sees the page's rows; it re-applies the same order over them (rank, eff_date,
	// total, created_at, id are all page columns, rank and eff_date via page.*).
	q := fmt.Sprintf(listSQL, order, "page."+strings.ReplaceAll(order, ", ", ", page."))
	var groups []string
	if f.Query != "" {
		groups = queryGroups(f.Query)
	}
	if groups == nil {
		groups = []string{}
	}
	rows, err := tx.Query(ctx, q, string(f.Scope), string(f.Source), string(f.Status), string(f.Visibility),
		f.DocType, f.Merchant, f.From, f.To, decimalArg(f.AmountMin), decimalArg(f.AmountMax),
		f.TaxCategory, groups, strings.ToLower(f.Query), f.Limit+1, offset, f.CurrentOnly, zone, knownConfigs(configs))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Document
	total := 0
	for rows.Next() {
		var copies int64
		var cards int64
		var snippet *string
		var newer *uuid.UUID
		d, err := scanDocument(rows, false, &copies, &cards, &newer, &snippet)
		if err != nil {
			return nil, 0, err
		}
		d.Copies, total, d.SupersededBy = int(copies), int(cards), newer
		if snippet != nil {
			d.Snippet = parseSnippet(*snippet)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()
	if err := hideInvisibleOlder(ctx, tx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// listCopies returns the other documents of d's owner with the same dup key, oldest first.
func listCopies(ctx context.Context, tx pgx.Tx, d Document) ([]Document, error) {
	if d.dupKey == nil {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+summaryColumns+` FROM documents
		WHERE owner_id = $1 AND dup_key = $2 AND id <> $3 AND status NOT IN ('split', 'merged')
		ORDER BY created_at, id`, d.OwnerID, *d.dupKey, d.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Document
	for rows.Next() {
		c, err := scanDocument(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, hideInvisibleOlder(ctx, tx, out)
}

// Facet is one value of a filter with how many visible documents carry it.
type Facet struct {
	Value string
	Count int
}

// Facets are the filter values present among the visible documents.
type Facets struct {
	Merchants     []Facet
	DocTypes      []Facet
	TaxCategories []Facet
}

// maxMerchantFacets bounds the sender list of the filter.
const maxMerchantFacets = 300

func listFacets(ctx context.Context, tx pgx.Tx, sc ListScope) (Facets, error) {
	var out Facets
	where := `WHERE ($1 = 'all' OR ($1 = 'mine' AND owner_id = lh_user_id()) OR ($1 = 'household' AND visibility = 'household'))`
	collect := func(q string, args ...any) ([]Facet, error) {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var fs []Facet
		for rows.Next() {
			var f Facet
			var n int64
			if err := rows.Scan(&f.Value, &n); err != nil {
				return nil, err
			}
			f.Count = int(n)
			fs = append(fs, f)
		}
		return fs, rows.Err()
	}
	var err error
	// The most frequent spelling stands for a sender written in several cases.
	if out.Merchants, err = collect(`SELECT (array_agg(merchant ORDER BY merchant))[1], count(*) FROM documents `+where+`
		AND merchant IS NOT NULL GROUP BY lower(merchant) ORDER BY count(*) DESC, lower(merchant) LIMIT $2`, string(sc), maxMerchantFacets); err != nil {
		return out, err
	}
	if out.DocTypes, err = collect(`SELECT COALESCE(doc_type, 'unknown'), count(*) FROM documents `+where+`
		GROUP BY 1 ORDER BY 2 DESC, 1`, string(sc)); err != nil {
		return out, err
	}
	out.TaxCategories, err = collect(`SELECT tax_category, count(*) FROM documents `+where+`
		AND tax_category IS NOT NULL GROUP BY 1 ORDER BY 2 DESC, 1`, string(sc))
	return out, err
}

// evidenceKeys are the records linked to a document through evidence_links (tax items,
// transactions, …), in either direction, as the caller may see them (RLS on evidence_links).
func evidenceKeys(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]RelatedKey, error) {
	rows, err := tx.Query(ctx, `SELECT from_kind, from_id, role FROM evidence_links WHERE to_kind = $1 AND to_id = $2
		UNION
		SELECT to_kind, to_id, role FROM evidence_links WHERE from_kind = $1 AND from_id = $2
		ORDER BY 1, 3, 2`, SubjectKind, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RelatedKey
	for rows.Next() {
		var k RelatedKey
		if err := rows.Scan(&k.Kind, &k.ID, &k.Role); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func setTitle(ctx context.Context, tx pgx.Tx, id uuid.UUID, title string) error {
	_, err := tx.Exec(ctx, `UPDATE documents SET title = $2 WHERE id = $1`, id, title)
	return err
}

func setVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE documents SET visibility = $2 WHERE id = $1`, id, string(v))
	return err
}

func deleteDocument(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func setStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, s Status) error {
	_, err := tx.Exec(ctx, `UPDATE documents SET status = $2 WHERE id = $1`, id, string(s))
	return err
}

type extractionResult struct {
	json     []byte
	docType  *string
	provider string
	model    string
	// epc is the GiroCode found on the document (JSON of girocode.Found), nil for none (§9.51).
	epc []byte
	// epcUnchecked: the GiroCode search could not run (no parse worker); the document stays
	// unchecked for the backfill instead of being marked as having none.
	epcUnchecked bool
}

func storeExtraction(ctx context.Context, tx pgx.Tx, id uuid.UUID, r extractionResult) error {
	tag, err := tx.Exec(ctx, `UPDATE documents SET status = 'extracted', extracted = $2, doc_type = $3,
		extraction_provider = $4, extraction_model = $5, extracted_at = now(), epc = $6,
		epc_checked_at = CASE WHEN $7 THEN NULL ELSE now() END WHERE id = $1`,
		id, r.json, r.docType, r.provider, r.model, r.epc, r.epcUnchecked)
	if err == nil && tag.RowsAffected() == 0 {
		return fmt.Errorf("documents: store extraction: %w", ErrNotFound)
	}
	return err
}

// ownerPrefs are the document owner's settings the extraction needs.
type ownerPrefs struct {
	locale string
	// llmFallback is the owner's §9.3 opt-in for the fallback provider on private content.
	llmFallback bool
}

// loadOwnerPrefs reads them in the job's (owner) scope; on any error it falls back to English and
// no fallback provider, the privacy-safe defaults.
func loadOwnerPrefs(ctx context.Context, tx pgx.Tx, owner uuid.UUID) ownerPrefs {
	var p ownerPrefs
	if err := tx.QueryRow(ctx, `SELECT locale, llm_fallback_private FROM users WHERE id = $1`, owner).Scan(&p.locale, &p.llmFallback); err != nil {
		return ownerPrefs{locale: "en"}
	}
	return p
}
