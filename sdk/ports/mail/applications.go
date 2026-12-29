package mail

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Application signal kinds (tax trips register, ARCHITECTURE.md §9.38).
const (
	// ApplicationSent: a portal or an employer confirms an application was sent or received
	// («Deine Bewerbung wurde versendet», «Eingangsbestätigung Ihrer Bewerbung», «Thank you for
	// applying», «Your application was sent to …»).
	ApplicationSent = "sent"
	// ApplicationInterview: an invitation to an interview («Einladung zum Vorstellungsgespräch»,
	// «Interview invitation»).
	ApplicationInterview = "interview"
)

// ApplicationSignal is one mail of the caller's own mailbox about a job application. Mail is
// strictly private (§9.11): only the id, the day, the kind and the sender's domain cross the
// boundary, never the subject, the employer or the text.
type ApplicationSignal struct {
	EmailID    uuid.UUID
	ReceivedAt time.Time
	Kind       string
	Domain     string
}

// ApplicationMail is a deterministic scan (no LLM) of the caller's own mailbox for application
// confirmations and interview invitations in [from, to).
type ApplicationMail interface {
	ApplicationSignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]ApplicationSignal, error)
}
