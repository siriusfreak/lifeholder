package server

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
)

// documentsPaper binds the ports of the documents paper work (§9.49-§9.51): the sealer for PDF
// passwords (none without SEAL_KEYS: passwords cannot be stored then), the owner's to-dos, the mail
// sender of an attachment for matching passwords, and the system path for the GiroCode backfill.
func documentsPaper(d wireDeps, tasks documents.Tasks) documents.PaperDeps {
	deps := documents.PaperDeps{Tasks: tasks, Senders: []documents.SenderSource{mailSender{}},
		System: d.Pools.ForModule(), Jobs: d.Jobs}
	if d.Sealer != nil {
		deps.Sealer = d.Sealer
	}
	return deps
}

// mailSender is documents.SenderSource for documents made from mail attachments: the sender
// address and name of the email, read in the document owner's scope. Mail rows are private to the
// mailbox owner (§9.11), and the lookup only ever runs for the owner's own documents, so the
// sender never leaves the owner's scope; it is matched against the owner's passwords and dropped.
type mailSender struct{}

var _ documents.SenderSource = mailSender{}

func (mailSender) Sender(ctx context.Context, tx pgx.Tx, doc documents.RelatedDoc) (string, error) {
	if doc.Source != documents.SourceGmail {
		return "", nil
	}
	att, err := uuid.Parse(doc.SourceRef)
	if err != nil {
		return "", nil
	}
	var addr, name string
	err = tx.QueryRow(ctx, `SELECT e.from_addr, e.from_name FROM email_attachments a JOIN emails e ON e.id = a.email_id
		WHERE a.id = $1 AND a.owner_id = lh_user_id()`, att).Scan(&addr, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return addr + " " + name, nil
}
