package mail

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ElsterNoticeItem is one email of the caller's own mailbox in which ELSTER says that a Bescheid was
// made available for retrieval in the ELSTER postbox («Zum elektronischen Abruf bereitgestellter
// Bescheid …», §122a AO; ARCHITECTURE.md §9.64). Mail is strictly private (§9.11): only the mailbox
// owner's own run reads it, and the tax module keeps nothing of it but the owner's private to-do.
type ElsterNoticeItem struct {
	EmailID    uuid.UUID
	ReceivedAt time.Time
	// Subject names the Bescheid («… EStB 2025 vom 12.11.2026»); the tax module reads the year and
	// the date from it and stores neither.
	Subject string
}

// ElsterNotices is a deterministic preselection (no LLM) over the caller's own mailbox since a day:
// mail from a verified (DMARC pass) elster.de sender whose subject or body says a Bescheid was provided for retrieval.
type ElsterNotices interface {
	ElsterNotices(ctx context.Context, s scope.Scope, since time.Time) ([]ElsterNoticeItem, error)
}
