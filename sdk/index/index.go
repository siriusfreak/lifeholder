package index

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Chunk is one searchable piece of a record. It carries the source row's owner, household and
// visibility so the chunks table enforces the same RLS as the row it came from (§9.1).
type Chunk struct {
	SubjectKind string // e.g. "email", "document"
	SubjectID   uuid.UUID
	Ordinal     int // position within the subject, from 0

	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility

	Lang       string // a language code of the table ("de", "nl", see GuessLang) or "simple"; stored as ChunkLang(Lang)
	Header     string // contextual header prepended before embedding (From | Subject | Date …)
	Content    string // the text itself, quote-stripped
	OccurredAt time.Time
}

// EmbeddingText is what goes to the embedder: the header gives a passage its context (who, when,
// what) without being repeated in the stored content.
func (c Chunk) EmbeddingText() string {
	if c.Header == "" {
		return c.Content
	}
	return c.Header + "\n\n" + c.Content
}

// Chunker is implemented by every module whose records are searchable. The search module calls it
// inside the record owner's scope (tx has app.user_id set), so it reads the row under RLS and
// never imports feature modules.
type Chunker interface {
	SubjectKind() string
	Chunks(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]Chunk, error)
}
