package taxunterhalt

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
)

// Resolver resolves tax_unterhalt_recipient ids (RecordKind TAX_*, ?open= on the tax pages): the record's
// title and page for citations, plan diffs and links. Ids the caller does not see are absent.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectRecipient }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	return resolveRefs(ctx, tx, ids)
}

// Resolvers implements module.Module.
func (*Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }
