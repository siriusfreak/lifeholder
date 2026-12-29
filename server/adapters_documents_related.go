package server

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/mail"
)

// mailSourceRecords is documents.RelatedSource for documents made from mail attachments: the
// email(s) the attachment came from and what was extracted from them (receipt, order, invoice).
// It reads mail's attachment link (email_attachments.document_id) inside the caller's scope, and
// those rows are private to the mailbox owner (§9.11): for the spouse — even with the document
// shared — the query returns nothing, so the source email is never revealed. The keys are then
// resolved by mail's own resolvers, which apply the same rule again.
type mailSourceRecords struct{}

var _ documents.RelatedSource = mailSourceRecords{}

// maxMailSources bounds the emails listed for one attachment (the same PDF mailed again).
const maxMailSources = 5

func (mailSourceRecords) RelatedTo(ctx context.Context, tx pgx.Tx, d documents.RelatedDoc) ([]documents.RelatedKey, error) {
	if d.Source != documents.SourceGmail {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `WITH src AS (
			SELECT DISTINCT email_id FROM email_attachments WHERE document_id = $1 LIMIT $2)
		SELECT $3::text, email_id FROM src
		UNION ALL
		SELECT $4::text, x.id FROM mail_extractions x JOIN src ON src.email_id = x.email_id`,
		d.ID, maxMailSources, mail.SubjectEmail, mail.SubjectExtraction)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []documents.RelatedKey
	for rows.Next() {
		var k documents.RelatedKey
		if err := rows.Scan(&k.Kind, &k.ID); err != nil {
			return nil, err
		}
		k.Role = "source"
		if k.Kind == mail.SubjectExtraction {
			k.Role = "extracted"
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
