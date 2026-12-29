package comments

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver turns thread ids (the source of a request's to-do) into links to the record's page. RLS
// decides, with the restrictive «the viewer sees the record» policy: a thread on a record the viewer
// can no longer see resolves to nothing. The title names the kind of record only.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectThread }

// resolverTitle is the link title in the viewer's locale.
var resolverTitle = map[string]map[string]string{
	"ru": {KindTransaction: "Обсуждение платежа", KindDocument: "Обсуждение документа", KindSubscription: "Обсуждение договора"},
	"en": {KindTransaction: "Discussion of a payment", KindDocument: "Discussion of a document",
		KindSubscription: "Discussion of a contract"},
}

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, subject_kind, subject_id, visibility FROM comment_threads WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	var kinds []string
	for rows.Next() {
		var r refs.Ref
		var kind, vis string
		var subject uuid.UUID
		if err := rows.Scan(&r.ID, &kind, &subject, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.URL = SubjectThread, scope.Visibility(vis), subjectURL(kind, subject)
		out, kinds = append(out, r), append(kinds, kind)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	rows.Close()
	locale, err := userLocale(ctx, tx) // "en" when the scope has no user row
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	for i := range out {
		out[i].Title = resolverTitle[locale][kinds[i]]
	}
	return out, nil
}
