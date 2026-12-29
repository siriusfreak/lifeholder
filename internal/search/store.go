package search

import (
	"context"
	"crypto/sha256"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. RLS is the security boundary for every statement; the explicit
// scope predicates only narrow (Мои / Общие).

var subjectKindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// storedChunk is what the index keeps per passage, for change detection.
type storedChunk struct {
	Ordinal    int
	Hash       []byte
	Visibility scope.Visibility
}

func chunkHash(c index.Chunk) []byte {
	h := sha256.New()
	h.Write([]byte(c.Header))
	h.Write([]byte{0})
	h.Write([]byte(c.Content))
	return h.Sum(nil)
}

// subjectChunks returns the stored chunks of one record visible in tx, by ordinal.
func subjectChunks(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) (map[int]storedChunk, error) {
	rows, err := tx.Query(ctx, `SELECT ordinal, content_hash, visibility FROM chunks
		WHERE subject_kind = $1 AND subject_id = $2`, kind, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]storedChunk{}
	for rows.Next() {
		var c storedChunk
		var vis string
		if err := rows.Scan(&c.Ordinal, &c.Hash, &vis); err != nil {
			return nil, err
		}
		c.Visibility = scope.Visibility(vis)
		out[c.Ordinal] = c
	}
	return out, rows.Err()
}

// upsertChunk writes one passage. A changed text drops its embedding (it is embedded again by
// the sweep); an unchanged one keeps it and only takes the new metadata.
func upsertChunk(ctx context.Context, tx pgx.Tx, c index.Chunk, hash []byte) error {
	var occurred *time.Time
	if !c.OccurredAt.IsZero() {
		occurred = &c.OccurredAt
	}
	_, err := tx.Exec(ctx, `INSERT INTO chunks
			(owner_id, household_id, visibility, subject_kind, subject_id, ordinal, lang, header, content, content_hash, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (subject_kind, subject_id, ordinal) DO UPDATE SET
			visibility = EXCLUDED.visibility, lang = EXCLUDED.lang, header = EXCLUDED.header,
			content = EXCLUDED.content, occurred_at = EXCLUDED.occurred_at,
			embedding = CASE WHEN chunks.content_hash = EXCLUDED.content_hash THEN chunks.embedding END,
			embed_model = CASE WHEN chunks.content_hash = EXCLUDED.content_hash THEN chunks.embed_model END,
			embed_attempts = CASE WHEN chunks.content_hash = EXCLUDED.content_hash THEN chunks.embed_attempts ELSE 0 END,
			embed_retry_at = CASE WHEN chunks.content_hash = EXCLUDED.content_hash THEN chunks.embed_retry_at END,
			content_hash = EXCLUDED.content_hash`,
		c.OwnerID, c.HouseholdID, string(c.Visibility), c.SubjectKind, c.SubjectID, c.Ordinal, lang(c.Lang),
		c.Header, c.Content, hash, occurred)
	return err
}

// lang is what chunks.lang stores for a chunk's language: a code with a text search
// configuration, else simple (index.ChunkLang).
func lang(l string) string { return index.ChunkLang(l) }

// deleteChunks removes a record's chunks from ordinal from on (from 0 = all of them).
func deleteChunks(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, from int) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM chunks WHERE subject_kind = $1 AND subject_id = $2 AND ordinal >= $3`, kind, id, from)
	return tag.RowsAffected(), err
}

// setChunksVisibility re-shares a record's chunks with the record.
func setChunksVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) error {
	_, err := tx.Exec(ctx, `UPDATE chunks SET visibility = $3 WHERE subject_kind = $1 AND subject_id = $2 AND visibility <> $3`,
		kind, id, string(v))
	return err
}

// pendingEmbedding is a passage without a vector in the current model's space.
type pendingEmbedding struct {
	ID   uuid.UUID
	Hash []byte
	Text string
}

// pendingChunks returns up to limit of the caller's own passages still to embed for model,
// newest first, leaving out the ones set aside after a failure until their retry time.
func pendingChunks(ctx context.Context, tx pgx.Tx, model string, limit int) ([]pendingEmbedding, error) {
	rows, err := tx.Query(ctx, `SELECT id, content_hash, header, content FROM chunks
		WHERE owner_id = lh_user_id() AND (embed_model IS NULL OR embed_model <> $1)
		  AND (embed_retry_at IS NULL OR embed_retry_at <= now())
		ORDER BY occurred_at DESC NULLS LAST, id LIMIT $2`, model, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pendingEmbedding
	for rows.Next() {
		var p pendingEmbedding
		var header, content string
		if err := rows.Scan(&p.ID, &p.Hash, &header, &content); err != nil {
			return nil, err
		}
		p.Text = index.Chunk{Header: header, Content: content}.EmbeddingText()
		out = append(out, p)
	}
	return out, rows.Err()
}

// setEmbedding stores a vector unless the passage changed since it was read (its hash differs
// then, and the vector would describe text that is no longer there).
func setEmbedding(ctx context.Context, tx pgx.Tx, p pendingEmbedding, vec []float32, model string) error {
	_, err := tx.Exec(ctx, `UPDATE chunks SET embedding = $2::halfvec, embed_model = $3, embed_attempts = 0, embed_retry_at = NULL
		WHERE id = $1 AND content_hash = $4`,
		p.ID, pgvector.NewHalfVector(vec), model, p.Hash)
	return err
}

// deferEmbedding sets a passage aside after the embedder failed on it alone: the delay doubles
// per failure from embedRetryBase up to embedRetryMax, so a passage that never fits is tried about
// once a day and never blocks the passages behind it.
func deferEmbedding(ctx context.Context, tx pgx.Tx, p pendingEmbedding) error {
	_, err := tx.Exec(ctx, `UPDATE chunks SET embed_attempts = embed_attempts + 1,
			embed_retry_at = now() + least($3::interval, $2::interval * power(2, least(embed_attempts, 16)))
		WHERE id = $1 AND content_hash = $4`,
		p.ID, embedRetryBase, embedRetryMax, p.Hash)
	return err
}

// coverage counts the passages in the caller's view per subject kind and how many of them have a
// vector in model's space. RLS decides which passages count, exactly as for a query: the spouse's
// private passages (and every mail passage of the other member) are never counted. Passages the
// embedder failed on (set aside, see deferEmbedding) are left out of the total: they are not
// backlog, and one of them would otherwise keep the palette's "indexing" note up for good.
//
// Like a query's raw candidates, the count follows the chunks' stored visibility: a record whose
// visibility changed by event (finance, invest) counts with its old visibility until search.index
// re-chunks it, normally seconds later. Search hides such a record through its resolver; coverage
// is a count per kind only and does not resolve records.
func coverage(ctx context.Context, tx pgx.Tx, ls ListScope, model string) ([]KindCoverage, error) {
	rows, err := tx.Query(ctx, `SELECT subject_kind, count(*), count(*) FILTER (WHERE embed_model = $1)
		FROM chunks
		WHERE ($2 = 'all' OR ($2 = 'mine' AND owner_id = lh_user_id()) OR ($2 = 'household' AND visibility = 'household'))
		  AND (embed_model = $1 OR embed_attempts = 0)
		GROUP BY subject_kind ORDER BY subject_kind`, model, string(ls))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (KindCoverage, error) {
		var k KindCoverage
		err := r.Scan(&k.Kind, &k.Total, &k.Embedded)
		return k, err
	})
}

// scopeFilter narrows a retrieval to Мои / Общие / Все ($2) and to subject kinds ($3, empty =
// all). Positional parameters: $1 belongs to the retriever.
const scopeFilter = `($2 = 'all' OR ($2 = 'mine' AND owner_id = lh_user_id()) OR ($2 = 'household' AND visibility = 'household'))
	AND (cardinality($3::text[]) = 0 OR subject_kind = ANY($3::text[]))`

const candidateColumns = `id, subject_kind, subject_id, owner_id, visibility, content, occurred_at`

// ftsQuery is the typed query as a tsquery: unstemmed ('simple') plus stemmed in each of configs
// (index.Configs of the household's content languages), so "Rechnungen" finds "Rechnung" and
// "квитанции" finds "квитанция". Each chunk is indexed unstemmed and in its own language. The
// configuration names come from index's language table and are part of the SQL text; for German,
// Russian and English it is the query search always ran.
func ftsQuery(configs []string) string {
	var b strings.Builder
	b.WriteString(`(SELECT websearch_to_tsquery('simple', $1)`)
	for _, c := range configs {
		if index.KnownConfig(c) {
			b.WriteString(` || websearch_to_tsquery('` + c + `', $1)`)
		}
	}
	b.WriteString(` AS q) AS fq`)
	return b.String()
}

// fullTextCandidates ranks passages by full-text relevance to the typed query in configs.
func fullTextCandidates(ctx context.Context, tx pgx.Tx, q Query, configs []string) ([]candidate, error) {
	return queryCandidates(ctx, tx, `SELECT `+candidateColumns+` FROM chunks, `+ftsQuery(configs)+`
		WHERE tsv @@ q AND `+scopeFilter+`
		ORDER BY ts_rank_cd(tsv, q) DESC, id LIMIT `+strconv.Itoa(candidates), q.Text, string(q.Scope), kinds(q))
}

// expandedCandidates ranks passages by full-text relevance to the expansion's keywords: any keyword
// matches (OR), each in its language's stemmer and unstemmed, single words also as a prefix
// ("mietvertrag" finds "Mietvertrags"). Keywords are sanitised to letters, digits and spaces (see
// Expansion.terms) and always bound as parameters; only the configuration names, from index's
// language table, are part of the SQL text.
func expandedCandidates(ctx context.Context, tx pgx.Tx, q Query, terms []expandedTerm) ([]candidate, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	// $1 is the first keyword, $2 and $3 belong to scopeFilter, the rest follow from $4.
	args := []any{terms[0].Text, string(q.Scope), kinds(q)}
	parts := make([]string, 0, len(terms)*3)
	for i, t := range terms {
		p := "$1"
		if i > 0 {
			args = append(args, t.Text)
			p = "$" + strconv.Itoa(len(args))
		}
		// Each alternative costs per row (under RLS the GIN index is not used, so every visible
		// passage is checked): the unstemmed form only as the prefix that subsumes it, or as the
		// plain words when there is no prefix.
		if index.KnownConfig(t.Config) {
			parts = append(parts, "plainto_tsquery('"+t.Config+"', "+p+")")
		}
		if t.Prefix {
			parts = append(parts, "to_tsquery('simple', "+p+" || ':*')")
		} else {
			parts = append(parts, "plainto_tsquery('simple', "+p+")")
		}
	}
	return queryCandidates(ctx, tx, `SELECT `+candidateColumns+` FROM chunks, (SELECT `+strings.Join(parts, " || ")+` AS q) AS fq
		WHERE tsv @@ q AND `+scopeFilter+`
		ORDER BY ts_rank_cd(tsv, q) DESC, id LIMIT `+strconv.Itoa(candidates), args...)
}

// vectorCandidates ranks passages by cosine distance to the query vector in model's space.
// Iterative index scans keep returning rows when RLS and the scope filter drop the nearest ones.
func vectorCandidates(ctx context.Context, tx pgx.Tx, q Query, vec []float32, model string) ([]candidate, error) {
	if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL hnsw.ef_search = 100`); err != nil {
		return nil, err
	}
	return queryCandidates(ctx, tx, `SELECT `+candidateColumns+` FROM chunks
		WHERE embed_model = $4 AND `+scopeFilter+`
		ORDER BY embedding <=> $1::halfvec LIMIT `+strconv.Itoa(candidates),
		pgvector.NewHalfVector(vec), string(q.Scope), kinds(q), model)
}

func kinds(q Query) []string {
	if q.Kinds == nil {
		return []string{}
	}
	return q.Kinds
}

func queryCandidates(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]candidate, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var c candidate
		var vis string
		if err := rows.Scan(&c.ID, &c.SubjectKind, &c.SubjectID, &c.OwnerID, &vis, &c.Content, &c.OccurredAt); err != nil {
			return nil, err
		}
		c.Visibility = scope.Visibility(vis)
		out = append(out, c)
	}
	return out, rows.Err()
}
