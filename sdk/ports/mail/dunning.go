package mail

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DunningMailItem is one email of the caller's own mailbox that names a payment reminder, a
// Mahnung, Inkasso or a court order (ARCHITECTURE.md §9.42). Mail is strictly private (§9.11): the
// subject and the head of the body are handed over only to the mailbox owner's own run, which keeps
// what it reads in rows that are always private to that owner (CHECK visibility = 'private'); the
// spouse never sees them.
type DunningMailItem struct {
	EmailID    uuid.UUID
	ReceivedAt time.Time
	Subject    string
	// FromName is the sender's display name, else its domain.
	FromName string
	// Text is the head of the plain-text body.
	Text string
	// DocumentIDs are the documents made from the email's PDF attachments.
	DocumentIDs []uuid.UUID
}

// DunningMail is a deterministic keyword preselection (no LLM) over the caller's own mailbox since a
// day; the dunning module classifies.
type DunningMail interface {
	DunningMails(ctx context.Context, s scope.Scope, since time.Time) ([]DunningMailItem, error)
}
