package server

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/mail"
	shipport "github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireMail builds the mail module (owner of the Google connection). Cross-module ports:
//   - docs: PDF attachments become private documents (mailDocumentSink over documents.Service);
//   - parcels: tracking numbers go to shipments, and orders are dated by their delivery for the
//     payables reader (shipments.Service implements shipport.Recorder and shipport.Deliveries);
//   - proposer: the inbox's Gmail actions (lateProposer, bound to actions.Proposals once built);
//   - derived: rows derived from emails (search chunks) purged on disconnect; may be empty;
//   - d.HistoryStart: the household's "load data since" date (identity/port), the lower bound of
//     every Gmail read. The module's EventHandler catches mail up when it moves earlier.
//
// The module's Tokens() is the port.GoogleTokens the drive and calendar modules consume. The Google
// sign-in and the Gmail API are plugins (plugins/google, plugins/gmail: mail.AccountLink and
// mail.MailboxLink, handed over in the component's Bind); the household's pack contributes the mail
// signals (port.Signals, d.Packs).
//   - extDerived: rows that follow an extraction's visibility (finance.ReceiptDerived: payment
//     verdicts and receipt ↔ transaction links), changed in the share use case's transaction.
//
// Provider-specific workday mail readers come from plugins (mail.WorkdayRule contributions, read in
// the component's Bind).
func wireMail(d wireDeps, docs mail.DocumentSink, parcels mailParcels, proposer mail.Proposer, derived []mail.Derived,
	extDerived []mail.ExtractionDerived) (*mail.Module, error) {
	cfg, generatedKey, err := mail.LoadConfig(d.Getenv, d.Cfg.PublicOrigin)
	if err != nil {
		return nil, err
	}
	for _, k := range cfg.IgnoredEnv {
		d.Logger.Warn("mail: deprecated setting ignored; how far back mail is read is the household's "+
			"\"load data since\" date in Settings", "env", k)
	}
	// The google plugin checks an id without its secret; a secret without its id would leave the
	// plugin not configured silently, so the start stops here, as mail's configuration did before.
	if d.Getenv != nil && strings.TrimSpace(d.Getenv("GOOGLE_CLIENT_SECRET")) != "" &&
		strings.TrimSpace(d.Getenv("GOOGLE_CLIENT_ID")) == "" {
		return nil, errors.New("mail: set both GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET, or neither")
	}
	if generatedKey && d.Getenv != nil && d.Getenv("GOOGLE_CLIENT_ID") != "" {
		d.Logger.Warn("mail: GOOGLE_OAUTH_STATE_KEY not set; using a per-process key (links in progress fail after a restart)")
	}
	return mail.New(cfg, mail.Deps{
		DB: d.Pools.ForModule(), Sealer: d.Sealer, Blobs: d.Blobs, Publisher: d.Publisher, Jobs: d.Jobs,
		Extractor: d.Extractor, Shipments: parcels, Deliveries: parcels, Documents: docs, Proposer: proposer, Derived: derived,
		ExtractionDerived: extDerived,
		Packs:             d.Packs, HistoryStart: d.HistoryStart, Location: d.Loc, Now: d.Now, Logger: d.Logger,
	})
}

// mailParcels is what mail uses from shipments.
type mailParcels interface {
	shipport.Recorder
	shipport.Deliveries
}

// mailDocumentSink adapts documents.Service to mail.DocumentSink: a PDF attachment becomes a
// private document of the mailbox owner, deduplicated by content.
type mailDocumentSink struct{ docs *documents.Service }

func (a mailDocumentSink) UploadFromMail(ctx context.Context, s scope.Scope, m mail.MailDocument) (uuid.UUID, error) {
	doc, _, err := a.docs.Upload(ctx, s, documents.UploadInput{Filename: m.Filename, Data: m.Data,
		Source: documents.SourceGmail, SourceRef: m.AttachmentID.String(), Visibility: scope.Private})
	return doc.ID, err
}

// lateProposer lets the mail module be built before actions.Proposals, which needs the action
// registry collected from all modules (mail's own gmail.* actions included): proposals is a Lazy of
// the port newApp publishes once the engine exists (composeUnits).
type lateProposer struct {
	proposals func() (*actions.Proposals, bool)
}

var errProposalsNotBound = errors.New("actions: proposals used before they were built")

func (l *lateProposer) get() (*actions.Proposals, error) {
	if p, ok := l.proposals(); ok {
		return p, nil
	}
	return nil, errProposalsNotBound
}

func (l *lateProposer) Propose(ctx context.Context, s scope.Scope, in actions.NewProposal) (actions.Proposal, error) {
	p, err := l.get()
	if err != nil {
		return actions.Proposal{}, err
	}
	return p.Propose(ctx, s, in)
}

func (l *lateProposer) Approve(ctx context.Context, s scope.Scope, id uuid.UUID) (actions.Proposal, error) {
	p, err := l.get()
	if err != nil {
		return actions.Proposal{}, err
	}
	return p.Approve(ctx, s, id)
}

func (l *lateProposer) RequestRevert(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	p, err := l.get()
	if err != nil {
		return err
	}
	return p.RequestRevert(ctx, s, id)
}

var (
	_ mail.Proposer     = (*lateProposer)(nil)
	_ mail.DocumentSink = mailDocumentSink{}
)
