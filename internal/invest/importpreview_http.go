package invest

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// previewer is the optional use case of the broker file preview (§9.66); a UseCases without it
// answers 404.
type previewer interface {
	PreviewTRCSV(ctx context.Context, sc scope.Scope, f ImportFile) (BrokerPreview, error)
}

var _ previewer = (*Service)(nil)

const maxSkipRows = 20000

// readSkipRows reads «1,5,7» (event indices of the preview).
func readSkipRows(p *multipart.Part) ([]int, error) {
	b, err := io.ReadAll(io.LimitReader(p, 256<<10+1))
	if err != nil {
		return nil, err
	}
	if len(b) > 256<<10 {
		return nil, fmt.Errorf("%w: skip_rows too long", ErrInvalid)
	}
	return parseSkipRows(string(b))
}

// PreviewTradeRepublicCSV implements api.StrictServerInterface.
func (s *Server) PreviewTradeRepublicCSV(ctx context.Context, req api.PreviewTradeRepublicCSVRequestObject) (api.PreviewTradeRepublicCSVResponseObject, error) {
	fail := func(err error) (api.PreviewTradeRepublicCSVResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.PreviewTradeRepublicCSVdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	p, ok := s.uc.(previewer)
	if !ok {
		return fail(ErrNotFound)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	res, err := p.PreviewTRCSV(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.PreviewTradeRepublicCSV200JSONResponse{AccountId: res.AccountID, AccountLabel: res.AccountLabel, New: res.New,
		Duplicate: res.Duplicate, Possible: res.Possible, Skipped: res.Skipped, Events: make([]api.BrokerPreviewEvent, len(res.Events))}
	for i, e := range res.Events {
		ev := api.BrokerPreviewEvent{Index: e.Index, Kind: api.EventKind(e.Kind), TradeDate: openapi_types.Date{Time: e.TradeDate},
			Isin: e.ISIN, Name: e.Name, Quantity: e.Quantity.String(), AmountEur: money(e.AmountEUR),
			Status: api.BrokerPreviewEventStatus(e.Status), MatchId: e.MatchID}
		if e.MatchSource != "" {
			src := api.Source(e.MatchSource)
			ev.MatchSource = &src
		}
		out.Events[i] = ev
	}
	return out, nil
}
