package finance

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"strconv"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PreviewUseCases is what the HTTP adapter needs for the import preview (§9.66).
type PreviewUseCases interface {
	PreviewImport(ctx context.Context, sc scope.Scope, in ImportInput) (ImportPreview, error)
}

var _ PreviewUseCases = (*Service)(nil)

// maxSkipRows bounds the rows one import may leave out.
const maxSkipRows = 20000

// readSkipRows reads «1,5,7» (row indices of the preview).
func readSkipRows(p *multipart.Part) ([]int, error) {
	b, err := io.ReadAll(io.LimitReader(p, 256<<10+1))
	if err != nil {
		return nil, err
	}
	if len(b) > 256<<10 {
		return nil, fmt.Errorf("%w: skip_rows too long", ErrInvalid)
	}
	var out []int
	for f := range strings.SplitSeq(string(b), ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%w: skip_rows", ErrInvalid)
		}
		out = append(out, n)
		if len(out) > maxSkipRows {
			return nil, fmt.Errorf("%w: skip_rows", ErrInvalid)
		}
	}
	return out, nil
}

func previewMatchToAPI(m *PreviewMatch) *api.PreviewMatch {
	if m == nil {
		return nil
	}
	out := api.PreviewMatch{Reason: api.PreviewMatchReason(m.Reason)}
	if m.ID.String() != "00000000-0000-0000-0000-000000000000" {
		id, d, money := m.ID, openapi_types.Date{Time: m.Date}, apicommon.NewMoney(m.Amount, m.Currency)
		src := api.PreviewMatchSource(m.Source)
		out.Id, out.BookingDate, out.Amount, out.Source = &id, &d, &money, &src
		out.Name, out.AccountName = optional(m.Name), optional(m.AccountName)
	}
	return &out
}

// PreviewImport implements api.StrictServerInterface.
func (s *Server) PreviewImport(ctx context.Context, req api.PreviewImportRequestObject) (api.PreviewImportResponseObject, error) {
	return viewCall(ctx, func(pr problemResponse) api.PreviewImportResponseObject {
		return api.PreviewImportdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope) (api.PreviewImportResponseObject, error) {
		if s.previews == nil {
			return nil, ErrNotFound
		}
		in, err := s.readForm(req.Body)
		if err != nil {
			return nil, err
		}
		p, err := s.previews.PreviewImport(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		out := api.PreviewImport200JSONResponse{Format: p.Format, Bank: p.Bank, Filename: p.Filename, Total: p.Total,
			Cards: p.Cards, Rows: make([]api.PreviewRow, len(p.Rows))}
		if out.Cards == nil {
			out.Cards = []string{}
		}
		out.Account.Id, out.Account.Name, out.Account.New = p.Account.ID, p.Account.Name, p.Account.New
		out.Account.Kind, out.Account.Source = api.AccountKind(p.Account.Kind), api.AccountSource(p.Account.Source)
		if out.Account.Kind == "" {
			out.Account.Kind = api.AccountKind(KindChecking)
		}
		c := p.Counts
		out.Counts.New, out.Counts.Duplicate, out.Counts.OtherSource = c.New, c.Duplicate, c.OtherSource
		out.Counts.TooOld, out.Counts.Possible, out.Counts.Pairs = c.TooOld, c.Possible, c.Pairs
		out.Counts.Excluded = c.Excluded
		if p.From != nil {
			out.From = &openapi_types.Date{Time: *p.From}
		}
		if p.To != nil {
			out.To = &openapi_types.Date{Time: *p.To}
		}
		if p.Again != nil {
			im := importToAPI(*p.Again)
			out.Again = &im
		}
		for i, r := range p.Rows {
			out.Rows[i] = api.PreviewRow{Index: r.Index, BookingDate: openapi_types.Date{Time: r.Date},
				Amount: apicommon.NewMoney(r.Amount, firstNonEmpty(r.Currency, "EUR")), Counterparty: r.Counterparty,
				Purpose: r.Purpose, Status: api.PreviewRowStatus(r.Status), Match: previewMatchToAPI(r.Match),
				Possible: previewMatchToAPI(r.Possible), Pair: previewMatchToAPI(r.Pair)}
			if r.Excluded {
				out.Rows[i].Excluded = new(true)
			}
		}
		out.Overlaps = make([]api.ImportOverlap, len(p.Overlaps))
		for i, o := range p.Overlaps {
			out.Overlaps[i] = api.ImportOverlap{AccountId: o.AccountID, AccountName: o.AccountName, Matches: o.Matches,
				Source: api.AccountSource(o.Source)}
		}
		return out, nil
	})
}
