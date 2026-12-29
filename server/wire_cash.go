package server

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/cash"
	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireCash builds quick cash entry (§9.48): the ledger is finance's (finance/port.CashBook); the
// receipt photo is a document the caller uploaded (documents.Service, checked here).
func wireCash(d wireDeps, book finport.CashBook, docs *documents.Service) (*cash.Module, error) {
	deps := cash.Deps{Book: book, Clock: clockFunc(d.Now), Logger: d.Logger}
	if docs != nil {
		deps.Documents = cashDocuments{docs: docs}
	}
	return cash.New(deps)
}

// cashDocuments is cash.Documents over documents.Service.Get (RLS: a document the caller cannot see
// is not found).
type cashDocuments struct{ docs *documents.Service }

func (a cashDocuments) OwnDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (bool, error) {
	doc, err := a.docs.Get(ctx, s, id)
	if errors.Is(err, documents.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return doc.OwnerID == s.UserID, nil
}

var _ cash.Documents = cashDocuments{}
