package invest

import (
	"context"
	"errors"

	"github.com/google/uuid"

	investv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The operations of InvestService, each the REST handler's use case with the request read by the
// same helpers (views.go).

// GetInvestSummary implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetInvestSummary(ctx context.Context, req *investv1.GetInvestSummaryRequest) (*investv1.GetInvestSummaryResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetInvestSummaryResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		year, err := yearOr(yearOpt(req.Year), s.srv.now())
		if err != nil {
			return nil, err
		}
		sum, err := s.srv.uc.Summary(ctx, sc, ls, year)
		if err != nil {
			return nil, err
		}
		out := &investv1.GetInvestSummaryResponse{Year: i32(sum.Year), ValueEur: eur(sum.ValueEUR), YearEnd: sum.YearEnd,
			Positions: i32(sum.Positions), ValuedAtCost: i32(sum.ValuedAtCost), DividendsEur: eur(sum.DividendsEUR),
			ForeignTaxPaid: eur(sum.ForeignTaxPaid), ForeignTaxCreditable: eur(sum.ForeignTaxCreditable), RealizedEur: eur(sum.RealizedEUR),
			ExemptionOrdered: eur(sum.ExemptionOrdered), ExemptionUsed: eur(sum.ExemptionUsed), ExemptionAllowance: eur(sum.ExemptionAllowance),
			ForeignFunds: i32(sum.ForeignFunds), Vorabpauschale: vpToProto(sum.VP), Warnings: sum.Warnings}
		for _, b := range sum.ByBroker {
			out.ByBroker = append(out.ByBroker, &investv1.BrokerValue{Broker: protoconv.Of[investv1.Broker](string(b.Broker)),
				ValueEur: eur(b.ValueEUR), BrokerKey: string(b.Broker)})
		}
		for _, a := range sum.ByAccount {
			out.ByAccount = append(out.ByAccount, &investv1.AccountValue{Account: accountToProto(a.Account, sc), ValueEur: eur(a.ValueEUR),
				Positions: i32(a.Positions)})
		}
		for _, l := range sum.StockLosses {
			out.StockLosses = append(out.StockLosses, &investv1.AccountLoss{AccountId: l.AccountID.String(), Label: l.Label,
				Broker: protoconv.Of[investv1.Broker](string(l.Broker)), Amount: eur(l.Amount), BrokerKey: string(l.Broker)})
		}
		return out, nil
	})
}

// GetInvestYears implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetInvestYears(ctx context.Context, req *investv1.GetInvestYearsRequest) (*investv1.GetInvestYearsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetInvestYearsResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		rep, err := s.srv.uc.Years(ctx, sc, ls)
		if err != nil {
			return nil, err
		}
		out := &investv1.GetInvestYearsResponse{Withholding: rep.Withholding}
		for _, r := range rep.Rows {
			out.Items = append(out.Items, &investv1.InvestYear{Year: i32(r.Year), Current: r.Current, Bought: eur(r.Bought), Sold: eur(r.Sold),
				TransfersIn: eur(r.Transfers.In), TransfersOut: eur(r.Transfers.Out), TransfersInCount: i32(r.Transfers.InCount),
				TransfersOutCount: i32(r.Transfers.OutCount), TransfersAtMarket: i32(r.Transfers.AtMarket),
				TransfersUnpriced: i32(r.Transfers.Unpriced), Dividends: eur(r.Dividends), ForeignTaxPaid: eur(r.ForeignTaxPaid),
				Realized: eur(r.Realized), Vorabpauschale: eur(r.Vorabpauschale), Withheld: eur(r.Withheld),
				ExemptionUsed: eur(r.ExemptionUsed), ExemptionAllowance: eur(r.ExemptionAllowance), ValueEur: eur(r.ValueEUR),
				CostEur: eur(r.CostEUR), Positions: i32(r.Positions), AtCost: i32(r.AtCost), Vested: eur(r.Vests.Value),
				VestedCount: i32(r.Vests.Count), VestSoldToCover: eur(r.Vests.SoldToCover), VestWithheld: eur(r.Vests.Withheld)})
		}
		return out, nil
	})
}

// ListBrokerAccounts implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ListBrokerAccounts(ctx context.Context, req *investv1.ListBrokerAccountsRequest) (*investv1.ListBrokerAccountsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ListBrokerAccountsResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		as, err := s.srv.uc.ListAccounts(ctx, sc, ls)
		if err != nil {
			return nil, err
		}
		out := &investv1.ListBrokerAccountsResponse{}
		for _, a := range as {
			out.Items = append(out.Items, accountToProto(a, sc))
		}
		return out, nil
	})
}

// CreateBrokerAccount implements investv1connect.InvestServiceHandler.
func (s *RPCServer) CreateBrokerAccount(ctx context.Context, req *investv1.CreateBrokerAccountRequest) (*investv1.CreateBrokerAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.CreateBrokerAccountResponse, error) {
		in := CreateAccountInput{Broker: Broker(protoconv.Short(req.GetBroker())), AccountRef: req.GetAccountRef(), Label: req.GetLabel(),
			Domestic: req.Domestic}
		if req.Visibility != nil {
			in.Visibility = scope.Visibility(protoconv.Short(req.GetVisibility()))
		}
		a, created, err := s.srv.uc.CreateAccount(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &investv1.CreateBrokerAccountResponse{Account: accountToProto(a, sc), Created: created}, nil
	})
}

// UpdateBrokerAccount implements investv1connect.InvestServiceHandler.
func (s *RPCServer) UpdateBrokerAccount(ctx context.Context, req *investv1.UpdateBrokerAccountRequest) (*investv1.UpdateBrokerAccountResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.UpdateBrokerAccountResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := AccountPatch{Label: req.Label}
		if req.Visibility != nil {
			v := scope.Visibility(protoconv.Short(req.GetVisibility()))
			p.Visibility = &v
		}
		a, err := s.srv.uc.UpdateAccount(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &investv1.UpdateBrokerAccountResponse{Account: accountToProto(a, sc)}, nil
	})
}

// SetExemptionOrder implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SetExemptionOrder(ctx context.Context, req *investv1.SetExemptionOrderRequest) (*investv1.SetExemptionOrderResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SetExemptionOrderResponse, error) {
		id, err := parseID("account_id", req.GetAccountId())
		if err != nil {
			return nil, err
		}
		amount, err := decimalOf("amount", req.GetAmount())
		if err != nil {
			return nil, err
		}
		return &investv1.SetExemptionOrderResponse{}, s.srv.uc.SetExemption(ctx, sc, id, int(req.GetYear()), amount, req.GetJoint())
	})
}

// ListPositions implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ListPositions(ctx context.Context, req *investv1.ListPositionsRequest) (*investv1.ListPositionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ListPositionsResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		account, err := parseOptionalID("account_id", req.AccountId)
		if err != nil {
			return nil, err
		}
		ps, err := s.srv.uc.Positions(ctx, sc, ls, account)
		if err != nil {
			return nil, err
		}
		out := &investv1.ListPositionsResponse{}
		now := s.srv.now()
		for _, p := range ps {
			out.Items = append(out.Items, positionToProto(p, sc, now))
		}
		return out, nil
	})
}

// ListBrokerEvents implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ListBrokerEvents(ctx context.Context, req *investv1.ListBrokerEventsRequest) (*investv1.ListBrokerEventsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ListBrokerEventsResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		account, err := parseOptionalID("account_id", req.AccountId)
		if err != nil {
			return nil, err
		}
		var kind string
		if req.Kind != nil {
			kind = protoconv.Short(req.GetKind())
		}
		f, err := eventFilter(ls, account, kind, yearOpt(req.Year), req.GetPageToken(), int(req.GetPageSize()), s.srv.now())
		if err != nil {
			return nil, err
		}
		pg, err := s.srv.uc.Events(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := &investv1.ListBrokerEventsResponse{Page: page.Info(pg.NextCursor, 0, false)}
		for _, e := range pg.Items {
			out.Items = append(out.Items, eventToProto(e, sc))
		}
		return out, nil
	})
}

// GetCapitalIncome implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetCapitalIncome(ctx context.Context, req *investv1.GetCapitalIncomeRequest) (*investv1.GetCapitalIncomeResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetCapitalIncomeResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		year, err := yearOr(yearOpt(req.Year), s.srv.now())
		if err != nil {
			return nil, err
		}
		rep, err := s.srv.uc.Income(ctx, sc, ls, year)
		if err != nil {
			return nil, err
		}
		out := &investv1.GetCapitalIncomeResponse{Year: i32(rep.Year), LossCertificates: lossCertificatesToProto(rep.LossCertificates, sc),
			Exemption: exemptionPlanToProto(rep.Exemption, sc)}
		for _, r := range rep.Accounts {
			out.Accounts = append(out.Accounts, incomeToProto(r, sc))
		}
		return out, nil
	})
}

// ListImports implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ListImports(ctx context.Context, req *investv1.ListImportsRequest) (*investv1.ListImportsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ListImportsResponse, error) {
		ls, err := scopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		ims, err := s.srv.uc.Imports(ctx, sc, ls)
		if err != nil {
			return nil, err
		}
		return &investv1.ListImportsResponse{Items: importsToProto(ims, sc)}, nil
	})
}

// ---- uploads ----

// uploadFile reads the caller's upload with the options REST reads from its form fields.
func (s *RPCServer) uploadFile(ctx context.Context, sc scope.Scope, rawID string, o *investv1.ImportOptions) (ImportFile, uuid.UUID, error) {
	if s.srv.uploads == nil {
		return ImportFile{}, uuid.Nil, ErrNoSealer
	}
	id, err := parseID("upload_id", rawID)
	if err != nil {
		return ImportFile{}, uuid.Nil, err
	}
	up, data, err := s.srv.uploads.Get(ctx, sc, id)
	if err != nil {
		return ImportFile{}, uuid.Nil, err
	}
	f := ImportFile{Filename: up.Filename, Data: data}
	if o == nil {
		return f, id, nil
	}
	if f.AccountID, err = parseOptionalID("options.account_id", o.AccountId); err != nil {
		return ImportFile{}, uuid.Nil, err
	}
	for _, r := range o.GetSkipRows() {
		if f.SkipRows, err = addSkipRow(f.SkipRows, int(r)); err != nil {
			return ImportFile{}, uuid.Nil, err
		}
	}
	options := map[string]*string{"isin": o.Isin, "name": o.Name, "currency": o.Currency, "date": o.Date}
	if o.Broker != nil {
		options["broker"] = new(protoconv.Short(o.GetBroker()))
	}
	if o.DateOrder != nil {
		options["date_order"] = new(protoconv.Short(o.GetDateOrder()))
	}
	if o.TaxPaid != nil {
		options["tax_paid"] = new(protoconv.Short(o.GetTaxPaid()))
	}
	for _, name := range uploadOptions {
		if v := options[name]; v != nil {
			if err := f.setOption(name, *v); err != nil {
				return ImportFile{}, uuid.Nil, err
			}
		}
	}
	return f, id, nil
}

// PreviewImport implements investv1connect.InvestServiceHandler.
func (s *RPCServer) PreviewImport(ctx context.Context, req *investv1.PreviewImportRequest) (*investv1.PreviewImportResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.PreviewImportResponse, error) {
		f, _, err := s.uploadFile(ctx, sc, req.GetUploadId(), req.GetOptions())
		if err != nil {
			return nil, err
		}
		switch req.GetFormat() {
		case investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV:
			p, ok := s.srv.uc.(previewer)
			if !ok {
				return nil, ErrNotFound
			}
			res, err := p.PreviewTRCSV(ctx, sc, f)
			if err != nil {
				return nil, err
			}
			out := &investv1.TradeRepublicPreview{AccountId: idOpt(res.AccountID), AccountLabel: res.AccountLabel, New: i32(res.New),
				Duplicate: i32(res.Duplicate), Possible: i32(res.Possible), Skipped: i32(res.Skipped)}
			for _, e := range res.Events {
				out.Events = append(out.Events, previewEventToProto(e))
			}
			return &investv1.PreviewImportResponse{Preview: &investv1.PreviewImportResponse_TradeRepublic{TradeRepublic: out}}, nil
		case investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV:
			p, ok := s.srv.uc.(equatePlusPreviewer)
			if !ok {
				return nil, ErrNotFound
			}
			res, err := p.PreviewEquatePlusCSV(ctx, sc, f)
			if err != nil {
				return nil, err
			}
			return &investv1.PreviewImportResponse{Preview: &investv1.PreviewImportResponse_Equateplus{Equateplus: equatePlusPreviewToProto(res)}}, nil
		}
		return nil, apperr.Field("format", "enum.in", "must be a Trade Republic CSV or an EquatePlus download")
	})
}

// CommitImport implements investv1connect.InvestServiceHandler. The upload goes once the import is
// stored.
func (s *RPCServer) CommitImport(ctx context.Context, req *investv1.CommitImportRequest) (*investv1.CommitImportResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.CommitImportResponse, error) {
		f, id, err := s.uploadFile(ctx, sc, req.GetUploadId(), req.GetOptions())
		if err != nil {
			return nil, err
		}
		// The upload is claimed (deleted) before the import: two commits of one upload sent at once
		// would both import it. A failed import puts it back.
		restore, err := s.srv.uploads.Claim(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		var im Import
		switch req.GetFormat() {
		case investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV:
			im, err = s.srv.uc.ImportTRCSV(ctx, sc, f)
		case investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV:
			im, err = s.srv.uc.ImportEquatePlusCSV(ctx, sc, f)
		case investv1.ImportFormat_IMPORT_FORMAT_BROKER_PDF:
			im, err = s.srv.uc.ImportPDF(ctx, sc, f)
		default:
			err = apperr.Field("format", "enum.defined_only", "must be a broker file format")
		}
		if err != nil {
			return nil, restoreAfter(ctx, err, restore)
		}
		return &investv1.CommitImportResponse{Import: importToProto(im, sc)}, nil
	})
}

// GetUpcomingVests implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetUpcomingVests(ctx context.Context, _ *investv1.GetUpcomingVestsRequest) (*investv1.GetUpcomingVestsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetUpcomingVestsResponse, error) {
		u, ok := s.srv.uc.(upcomingVester)
		if !ok {
			return &investv1.GetUpcomingVestsResponse{Schedule: upcomingToProto(UpcomingVests{})}, nil
		}
		res, err := u.UpcomingVests(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &investv1.GetUpcomingVestsResponse{Schedule: upcomingToProto(res)}, nil
	})
}

// ImportUpcomingVests implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ImportUpcomingVests(ctx context.Context, req *investv1.ImportUpcomingVestsRequest) (*investv1.ImportUpcomingVestsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ImportUpcomingVestsResponse, error) {
		u, ok := s.srv.uc.(upcomingVester)
		if !ok {
			return nil, ErrNotFound
		}
		f, id, err := s.uploadFile(ctx, sc, req.GetUploadId(), nil)
		if err != nil {
			return nil, err
		}
		restore, err := s.srv.uploads.Claim(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		res, err := u.ImportUpcomingVests(ctx, sc, f)
		if err != nil {
			return nil, restoreAfter(ctx, err, restore)
		}
		return &investv1.ImportUpcomingVestsResponse{Schedule: upcomingToProto(res)}, nil
	})
}

// ---- IBKR ----

// GetIbkrConnections implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetIbkrConnections(ctx context.Context, _ *investv1.GetIbkrConnectionsRequest) (*investv1.GetIbkrConnectionsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetIbkrConnectionsResponse, error) {
		cs, err := s.srv.uc.IBKRConnections(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &investv1.GetIbkrConnectionsResponse{Connected: len(cs) > 0, Schedule: s.srv.schedule}
		ov := overviewOf(cs)
		if ov.Lead == nil {
			return out, nil
		}
		for _, c := range cs {
			out.Connections = append(out.Connections, connectionToProto(c))
		}
		lead := connectionToProto(*ov.Lead)
		st := lead.GetStatus()
		out.QueryId, out.Status, out.ErrorCode, out.LastSyncAt, out.LastRun = &lead.QueryId, &st, lead.ErrorCode, lead.LastSyncAt, lead.LastRun
		out.CoveredFrom, out.CoveredTo = dayOpt(ov.From), dayOpt(ov.To)
		return out, nil
	})
}

// SyncIbkr implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SyncIbkr(ctx context.Context, _ *investv1.SyncIbkrRequest) (*investv1.SyncIbkrResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SyncIbkrResponse, error) {
		ims, err := s.srv.uc.SyncAllIBKR(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &investv1.SyncIbkrResponse{Items: importsToProto(ims, sc)}, nil
	})
}

// BackfillIbkr implements investv1connect.InvestServiceHandler.
func (s *RPCServer) BackfillIbkr(ctx context.Context, _ *investv1.BackfillIbkrRequest) (*investv1.BackfillIbkrResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.BackfillIbkrResponse, error) {
		ims, err := s.srv.uc.BackfillAllIBKR(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &investv1.BackfillIbkrResponse{Items: importsToProto(ims, sc)}, nil
	})
}

// AddIbkrConnection implements investv1connect.InvestServiceHandler.
func (s *RPCServer) AddIbkrConnection(ctx context.Context, req *investv1.AddIbkrConnectionRequest) (*investv1.AddIbkrConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.AddIbkrConnectionResponse, error) {
		c, err := s.srv.uc.AddIBKR(ctx, sc, req.GetLabel(), req.GetToken(), req.GetQueryId())
		if err != nil {
			return nil, err
		}
		return &investv1.AddIbkrConnectionResponse{Connection: connectionToProto(c)}, nil
	})
}

// UpdateIbkrConnection implements investv1connect.InvestServiceHandler.
func (s *RPCServer) UpdateIbkrConnection(ctx context.Context, req *investv1.UpdateIbkrConnectionRequest) (*investv1.UpdateIbkrConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.UpdateIbkrConnectionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		c, err := s.srv.uc.UpdateIBKR(ctx, sc, id, IBKRPatch{Label: req.Label, Token: req.Token, QueryID: req.QueryId})
		if err != nil {
			return nil, err
		}
		return &investv1.UpdateIbkrConnectionResponse{Connection: connectionToProto(c)}, nil
	})
}

// DeleteIbkrConnection implements investv1connect.InvestServiceHandler.
func (s *RPCServer) DeleteIbkrConnection(ctx context.Context, req *investv1.DeleteIbkrConnectionRequest) (*investv1.DeleteIbkrConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.DeleteIbkrConnectionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &investv1.DeleteIbkrConnectionResponse{}, s.srv.uc.DeleteIBKR(ctx, sc, id)
	})
}

// SyncIbkrConnection implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SyncIbkrConnection(ctx context.Context, req *investv1.SyncIbkrConnectionRequest) (*investv1.SyncIbkrConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SyncIbkrConnectionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		im, err := s.srv.uc.SyncIBKR(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &investv1.SyncIbkrConnectionResponse{Import: importToProto(im, sc)}, nil
	})
}

// BackfillIbkrConnection implements investv1connect.InvestServiceHandler.
func (s *RPCServer) BackfillIbkrConnection(ctx context.Context, req *investv1.BackfillIbkrConnectionRequest) (*investv1.BackfillIbkrConnectionResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.BackfillIbkrConnectionResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		im, err := s.srv.uc.BackfillIBKR(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &investv1.BackfillIbkrConnectionResponse{Import: importToProto(im, sc)}, nil
	})
}

// ---- instruments, transfers, tax statements ----

// ClassifyInstrument implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ClassifyInstrument(ctx context.Context, req *investv1.ClassifyInstrumentRequest) (*investv1.ClassifyInstrumentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ClassifyInstrumentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		var cat FundCategory
		if req.FundCategory != nil {
			cat = FundCategory(protoconv.Short(req.GetFundCategory()))
		}
		in, err := s.srv.uc.ClassifyInstrument(ctx, sc, id, InstrumentKind(protoconv.Short(req.GetKind())), cat)
		if err != nil {
			return nil, err
		}
		return &investv1.ClassifyInstrumentResponse{Instrument: instrumentToProto(in, sc)}, nil
	})
}

// SetInstrumentPrice implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SetInstrumentPrice(ctx context.Context, req *investv1.SetInstrumentPriceRequest) (*investv1.SetInstrumentPriceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SetInstrumentPriceResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		on, err := parseDay("date", req.GetDate())
		if err != nil {
			return nil, err
		}
		price, err := decimalOf("price", req.GetPriceEur())
		if err != nil {
			return nil, err
		}
		return &investv1.SetInstrumentPriceResponse{}, s.srv.uc.SetPrice(ctx, sc, id, on, price)
	})
}

// lotInputsRPC reads the lots of a request.
func lotInputsRPC(in []*investv1.LotInput) ([]LotInput, error) {
	fs := make([]lotFields, len(in))
	for i, l := range in {
		on, err := parseDay("lots.acquired_on", l.GetAcquiredOn())
		if err != nil {
			return nil, err
		}
		payslip, err := parseOptionalID("lots.payslip_id", l.PayslipId)
		if err != nil {
			return nil, err
		}
		fs[i] = lotFields{AcquiredOn: on, Quantity: l.GetQuantity(), Price: l.Price, Total: l.Total, Fees: l.Fees, FXRate: l.FxRate,
			CostEUR: l.CostEur, Currency: l.Currency, Note: l.Note, PayslipID: payslip, UnknownCost: l.GetUnknownCost()}
	}
	return lotInputs(fs)
}

// CreateTransfer implements investv1connect.InvestServiceHandler.
func (s *RPCServer) CreateTransfer(ctx context.Context, req *investv1.CreateTransferRequest) (*investv1.CreateTransferResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.CreateTransferResponse, error) {
		account, err := parseID("account_id", req.GetAccountId())
		if err != nil {
			return nil, err
		}
		received, err := parseDay("received_on", req.GetReceivedOn())
		if err != nil {
			return nil, err
		}
		lots, err := lotInputsRPC(req.GetLots())
		if err != nil {
			return nil, err
		}
		e, err := s.srv.uc.CreateTransfer(ctx, sc, TransferInput{AccountID: account, ISIN: req.GetIsin(), Name: req.GetName(),
			ReceivedOn: received, From: req.GetFrom(), Lots: lots})
		if err != nil {
			return nil, err
		}
		return &investv1.CreateTransferResponse{Transfer: transferToProto(e, sc)}, nil
	})
}

// GetTransfer implements investv1connect.InvestServiceHandler.
func (s *RPCServer) GetTransfer(ctx context.Context, req *investv1.GetTransferRequest) (*investv1.GetTransferResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.GetTransferResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		e, err := s.srv.uc.Transfer(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &investv1.GetTransferResponse{Transfer: transferToProto(e, sc)}, nil
	})
}

// SetTransferLots implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SetTransferLots(ctx context.Context, req *investv1.SetTransferLotsRequest) (*investv1.SetTransferLotsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SetTransferLotsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		lots, err := lotInputsRPC(req.GetLots())
		if err != nil {
			return nil, err
		}
		e, err := s.srv.uc.SetTransferLots(ctx, sc, id, lots)
		if err != nil {
			return nil, err
		}
		return &investv1.SetTransferLotsResponse{Transfer: transferToProto(e, sc)}, nil
	})
}

// DeleteTransferLots implements investv1connect.InvestServiceHandler.
func (s *RPCServer) DeleteTransferLots(ctx context.Context, req *investv1.DeleteTransferLotsRequest) (*investv1.DeleteTransferLotsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.DeleteTransferLotsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		deleted, err := s.srv.uc.DeleteTransferLots(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &investv1.DeleteTransferLotsResponse{TransferDeleted: deleted}, nil
	})
}

// SuggestTransferLots implements investv1connect.InvestServiceHandler.
func (s *RPCServer) SuggestTransferLots(ctx context.Context, req *investv1.SuggestTransferLotsRequest) (*investv1.SuggestTransferLotsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.SuggestTransferLotsResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		sg, err := s.srv.uc.SuggestTransferLots(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &investv1.SuggestTransferLotsResponse{Available: sg.Available, Transferred: sg.Transferred.String(),
			Estimated: sg.Estimated.String(), Unestimated: i32(sg.Unestimated)}
		for _, l := range sg.Lots {
			out.Lots = append(out.Lots, &investv1.LotSuggestion{PayslipId: l.PayslipID.String(), DocumentId: l.DocumentID.String(),
				Period: isoDay(l.Period), AcquiredOn: isoDay(l.AcquiredOn), Employer: l.Employer, Label: l.Label, CostEur: eur(l.CostEUR),
				Quantity: decOpt(l.Quantity), PriceEur: decOpt(l.PriceEUR), Inferred: l.Inferred, Purchase: l.Purchase,
				EmployerMatch: l.EmployerMatch, Note: l.Note, SoldToCover: eurOpt(l.SoldToCover), DeliveredEur: eurOpt(l.DeliveredEUR),
				TakenElsewhere: decOpt(l.TakenElsewhere)})
		}
		return out, nil
	})
}

// ConfirmTaxStatement implements investv1connect.InvestServiceHandler.
func (s *RPCServer) ConfirmTaxStatement(ctx context.Context, req *investv1.ConfirmTaxStatementRequest) (*investv1.ConfirmTaxStatementResponse, error) {
	return call(ctx, func(sc scope.Scope) (*investv1.ConfirmTaxStatementResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &investv1.ConfirmTaxStatementResponse{}, s.srv.uc.ConfirmTaxStatement(ctx, sc, id)
	})
}

// restoreAfter puts a claimed upload back after its import failed and answers the import's error.
func restoreAfter(ctx context.Context, err error, restore func(context.Context) error) error {
	if rerr := restore(context.WithoutCancel(ctx)); rerr != nil {
		return errors.Join(err, rerr)
	}
	return err
}
