package finance

import (
	"context"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ImportService and BankService of lifeholder.finance.v1. The statement file is an upload
// (uploads.go); PreviewImport and CommitImport hand it to the use cases the REST preview and
// import call with the form they read. The bank callback stays plain HTTP.

var (
	_ financev1connect.ImportServiceHandler = (*RPCServer)(nil)
	_ financev1connect.BankServiceHandler   = (*RPCServer)(nil)
)

func importToProto(im Import) *financev1.Import {
	accountID := im.AccountID.String()
	return &financev1.Import{Id: im.ID.String(), AccountId: &accountID, AccountName: optional(im.AccountName), Format: im.Format,
		Filename: im.Filename, Imported: int32(im.Imported), Duplicates: int32(im.Duplicates), SkippedOld: int32(im.SkippedOld),
		CreatedAt: timestamp(im.CreatedAt)}
}

func previewMatchToProto(m *PreviewMatch) *financev1.PreviewMatch {
	if m == nil {
		return nil
	}
	out := &financev1.PreviewMatch{Reason: enumOf[financev1.PreviewMatchReason](m.Reason)}
	if id := optionalUUIDOf(m.ID); id != nil {
		out.Id, out.BookingDate, out.Amount = id, optionalDay(&m.Date), moneyOf(m.Amount, m.Currency)
		out.Source = optionalEnum[financev1.TransactionSource](string(m.Source))
		out.SourceKey = optional(string(m.Source))
		out.Name, out.AccountName = optional(m.Name), optional(m.AccountName)
	}
	return out
}

func previewToProto(p ImportPreview) *financev1.PreviewImportResponse {
	kind := p.Account.Kind
	if kind == "" {
		kind = KindChecking
	}
	c := p.Counts
	out := &financev1.PreviewImportResponse{Format: p.Format, Bank: p.Bank, Filename: p.Filename, Total: int32(p.Total), Cards: p.Cards,
		Account: &financev1.PreviewAccount{Id: optionalUUID(p.Account.ID), Name: p.Account.Name, New: p.Account.New,
			Kind: enumOf[financev1.AccountKind](string(kind)), Source: enumOf[financev1.AccountSource](string(p.Account.Source)),
			SourceKey: string(p.Account.Source)},
		Counts: &financev1.PreviewCounts{New: int32(c.New), Excluded: int32(c.Excluded), Duplicate: int32(c.Duplicate),
			OtherSource: int32(c.OtherSource), TooOld: int32(c.TooOld), Possible: int32(c.Possible), Pairs: int32(c.Pairs)},
		From: optionalDay(p.From), To: optionalDay(p.To), Rows: make([]*financev1.PreviewRow, len(p.Rows)),
		Overlaps: make([]*financev1.ImportOverlap, len(p.Overlaps))}
	if p.Again != nil {
		out.Again = importToProto(*p.Again)
	}
	for i, r := range p.Rows {
		out.Rows[i] = &financev1.PreviewRow{Index: int32(r.Index), BookingDate: clock.FormatDate(r.Date),
			Amount: moneyOf(r.Amount, firstNonEmpty(r.Currency, "EUR")), Counterparty: r.Counterparty, Purpose: r.Purpose,
			Status: enumOf[financev1.PreviewRowStatus](string(r.Status)), Match: previewMatchToProto(r.Match),
			Possible: previewMatchToProto(r.Possible), Pair: previewMatchToProto(r.Pair)}
		if r.Excluded {
			out.Rows[i].Excluded = new(true)
		}
	}
	for i, o := range p.Overlaps {
		out.Overlaps[i] = &financev1.ImportOverlap{AccountId: o.AccountID.String(), AccountName: o.AccountName,
			Source: enumOf[financev1.AccountSource](string(o.Source)), Matches: int32(o.Matches), SourceKey: string(o.Source)}
	}
	return out
}

// uploadInput reads the caller's upload into the form the REST import reads.
func (s *RPCServer) uploadInput(ctx context.Context, sc scope.Scope, rawID string, rawAccount *string) (ImportInput, error) {
	if s.srv.uploads == nil {
		return ImportInput{}, ErrNotFound
	}
	id, err := parseID("upload_id", rawID)
	if err != nil {
		return ImportInput{}, err
	}
	up, data, err := s.srv.uploads.Get(ctx, sc, id)
	if err != nil {
		return ImportInput{}, err
	}
	in := ImportInput{Filename: up.Filename, Data: data}
	if in.AccountID, err = parseOptionalID("account_id", rawAccount); err != nil {
		return ImportInput{}, err
	}
	return in, nil
}

// ListImports implements financev1connect.ImportServiceHandler.
func (s *RPCServer) ListImports(ctx context.Context, _ *financev1.ListImportsRequest) (*financev1.ListImportsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListImportsResponse, error) {
		ims, err := s.srv.uc.ListImports(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListImportsResponse{Imports: make([]*financev1.Import, len(ims))}
		for i, im := range ims {
			out.Imports[i] = importToProto(im)
		}
		return out, nil
	})
}

// PreviewImport implements financev1connect.ImportServiceHandler.
func (s *RPCServer) PreviewImport(ctx context.Context, req *financev1.PreviewImportRequest) (*financev1.PreviewImportResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.PreviewImportResponse, error) {
		if s.srv.previews == nil {
			return nil, ErrNotFound
		}
		in, err := s.uploadInput(ctx, sc, req.GetUploadId(), req.AccountId)
		if err != nil {
			return nil, err
		}
		p, err := s.srv.previews.PreviewImport(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return previewToProto(p), nil
	})
}

// CommitImport implements financev1connect.ImportServiceHandler. The upload goes once the import
// is stored: a second commit of the same file is a new upload (which the import answers as the
// earlier one).
func (s *RPCServer) CommitImport(ctx context.Context, req *financev1.CommitImportRequest) (*financev1.CommitImportResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.CommitImportResponse, error) {
		in, err := s.uploadInput(ctx, sc, req.GetUploadId(), req.AccountId)
		if err != nil {
			return nil, err
		}
		vis, err := visibilityOf("visibility", req.Visibility)
		if err != nil {
			return nil, err
		}
		in.Visibility = derefVisibility(vis)
		if req.GetSkipRowsSet() || len(req.GetSkipRows()) > 0 {
			in.SkipRowsSet = true
			in.SkipRows = make([]int, len(req.GetSkipRows()))
			for i, r := range req.GetSkipRows() {
				in.SkipRows[i] = int(r)
			}
		}
		im, created, err := s.srv.uc.Import(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		id, _ := parseID("upload_id", req.GetUploadId())
		if err := s.srv.uploads.Delete(ctx, sc, id); err != nil {
			return nil, err
		}
		return &financev1.CommitImportResponse{Import: importToProto(im), Created: created}, nil
	})
}

// ---- BankService ----

// GetBankStatus implements financev1connect.BankServiceHandler.
func (s *RPCServer) GetBankStatus(ctx context.Context, _ *financev1.GetBankStatusRequest) (*financev1.GetBankStatusResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.GetBankStatusResponse, error) {
		st, err := s.srv.bank.Status(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.GetBankStatusResponse{Configured: st.Configured,
			Connections: make([]*financev1.BankConnection, len(st.Connections)), Links: make([]*financev1.LinkAttempt, len(st.Attempts))}
		for i, c := range st.Connections {
			out.Connections[i] = &financev1.BankConnection{Id: c.ID.String(), BankName: c.BankName, Country: c.Country,
				Status: enumOf[financev1.ConnectionStatus](string(c.Status)), ValidUntil: timestamp(c.ValidUntil),
				Accounts: c.Accounts, LastSyncedAt: optionalTimestamp(c.LastSyncedAt), CreatedAt: timestamp(c.CreatedAt)}
		}
		for i, a := range st.Attempts {
			tries := int32(a.Tries)
			out.Links[i] = &financev1.LinkAttempt{Id: a.ID.String(), BankName: a.BankName, Country: a.Country,
				Status: enumOf[financev1.LinkAttemptStatus](string(a.Status)), Error: optional(a.Error), Tries: &tries,
				CreatedAt: timestamp(a.CreatedAt)}
		}
		return out, nil
	})
}

// ListBanks implements financev1connect.BankServiceHandler.
func (s *RPCServer) ListBanks(ctx context.Context, req *financev1.ListBanksRequest) (*financev1.ListBanksResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListBanksResponse, error) {
		// Without a country: the household's (ADR 0004 §4).
		banks, err := s.srv.bank.Banks(ctx, sc, req.GetCountry())
		if err != nil {
			return nil, err
		}
		out := &financev1.ListBanksResponse{Banks: make([]*financev1.Bank, len(banks))}
		for i, b := range banks {
			beta := b.Beta
			bank := &financev1.Bank{Name: b.Name, Country: b.Country, Beta: &beta, Logo: optional(b.Logo),
				Credentials: make([]*financev1.BankCredential, len(b.Credentials))}
			for j, c := range b.Credentials {
				bank.Credentials[j] = &financev1.BankCredential{Name: c.Name, Title: c.Title, Required: c.Required,
					Description: optional(c.Description), Template: optional(c.Template)}
			}
			if b.MaxConsent > 0 {
				days := int32(b.MaxConsent.Hours() / 24)
				bank.MaxConsentDays = &days
			}
			out.Banks[i] = bank
		}
		return out, nil
	})
}

// StartBankLink implements financev1connect.BankServiceHandler.
func (s *RPCServer) StartBankLink(ctx context.Context, req *financev1.StartBankLinkRequest) (*financev1.StartBankLinkResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.StartBankLinkResponse, error) {
		retryOf, err := parseOptionalID("retry_of", req.RetryOf)
		if err != nil {
			return nil, err
		}
		var creds map[string]string
		if len(req.GetCredentials()) > 0 {
			creds = req.GetCredentials()
		}
		start, err := s.srv.bank.StartLink(ctx, sc, req.GetBankName(), req.GetCountry(), retryOf, creds)
		if err != nil {
			return nil, err
		}
		return &financev1.StartBankLinkResponse{AttemptId: start.AttemptID.String(), Url: start.URL}, nil
	})
}

// DeleteBankConnection implements financev1connect.BankServiceHandler.
func (s *RPCServer) DeleteBankConnection(ctx context.Context, req *financev1.DeleteBankConnectionRequest) (*financev1.DeleteBankConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.DeleteBankConnectionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteBankConnectionResponse{}, s.srv.bank.Revoke(ctx, sc, id)
	})
}

// RPCHistoryKinds are the procedures whose writes the history reads as an import, as it reads
// POST /api/finance/imports (rpc.Config.HistoryKinds).
func RPCHistoryKinds() map[string]history.Kind {
	return map[string]history.Kind{financev1connect.ImportServiceCommitImportProcedure: history.Import}
}
