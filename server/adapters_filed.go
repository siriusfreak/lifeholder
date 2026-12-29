package server

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// taxFiledEvidence adapts finance's booking states and documents' record states to the tax
// module's filed guard (tax.FiledEvidence, §9.56).
type taxFiledEvidence struct {
	bookings finport.BookingStates
	docs     *documents.Service
}

var _ tax.FiledEvidence = taxFiledEvidence{}

// FiledRecords implements tax.FiledEvidence.
func (a taxFiledEvidence) FiledRecords(ctx context.Context, sc scope.Scope, kind string, ids []uuid.UUID) ([]tax.FiledRecord, error) {
	var out []tax.FiledRecord
	switch kind {
	case "transaction":
		rs, err := a.bookings.BookingStates(ctx, sc, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			out = append(out, tax.FiledRecord{ID: r.ID, OwnerID: r.OwnerID, Shared: r.Shared, Label: r.Label, Fields: r.Fields})
		}
	case "document":
		rs, err := a.docs.RecordStates(ctx, sc, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			out = append(out, tax.FiledRecord{ID: r.ID, OwnerID: r.OwnerID, Shared: r.Shared, Label: r.Label, Fields: r.Fields})
		}
	default:
		return nil, fmt.Errorf("filed evidence: unknown kind %q", kind)
	}
	return out, nil
}
