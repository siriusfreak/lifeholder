package settle

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/settle/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	UpdateSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error)
	SetAccountMode(ctx context.Context, sc scope.Scope, id uuid.UUID, mode string) error
	AddEntry(ctx context.Context, sc scope.Scope, in EntryInput) (Entry, error)
	DeleteEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Bookings(ctx context.Context, sc scope.Scope, month time.Time) ([]OwnBooking, error)
	SetOverride(ctx context.Context, sc scope.Scope, txID uuid.UUID, mode string) error
	RequestRun(ctx context.Context, sc scope.Scope) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(8 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrNeedsTwoAdults):
		return p(http.StatusConflict, "settle_needs_two_adults", ErrNeedsTwoAdults.Message)
	}
	return problemResponse{}, false
}

func amount(d decimal.Decimal) string { return d.StringFixed(2) }

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func ptrID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func settingsToAPI(st Settings) api.Settings {
	return api.Settings{Mode: api.Mode(st.Mode), FixedUserId: ptrID(st.FixedUserID), FixedPct: amount(st.FixedPct),
		Categories: append([]string{}, st.Categories...), CountedCategories: append([]string{}, st.CountedCategories...),
		StartMonth: date(st.StartMonth), EffectiveStartMonth: date(st.EffectiveStart), Threshold: amount(st.Threshold),
		Configured: st.Configured}
}

func entryToAPI(e Entry, me uuid.UUID) api.Entry {
	return api.Entry{Id: e.ID, Kind: api.EntryKind(e.Kind), Source: api.EntrySource(e.Source), PayerId: e.PayerID,
		PayeeId: e.PayeeID, Amount: amount(e.Amount), Day: date(e.Day), Note: e.Note, Mine: e.OwnerID == me, Counted: e.Counted,
		Voided: e.Voided}
}

func overviewToAPI(o Overview, me uuid.UUID) api.Overview {
	out := api.Overview{Settings: settingsToAPI(o.Settings), ShareReason: api.OverviewShareReason(o.ShareReason),
		Members: make([]api.Member, 0, len(o.Members)), Months: make([]api.Month, 0, len(o.Months)),
		Entries: make([]api.Entry, 0, len(o.Entries)), Accounts: make([]api.SharedAccount, 0, len(o.Accounts)),
		Balance: api.Balance{Amount: amount(o.Balance.Amount), Settled: o.Balance.Settled(),
			DebtorId: ptrID(o.Balance.DebtorID), CreditorId: ptrID(o.Balance.CreditorID)}}
	for _, m := range o.Members {
		out.Members = append(out.Members, api.Member{Id: m.ID, Name: m.Name, Me: m.ID == me, SharePct: amount(m.SharePct),
			IncomeKnown: m.IncomeKnown, CheckedAt: m.CheckedAt})
	}
	if p := o.Proposal; p != nil {
		ap := &api.Proposal{Amount: amount(p.Amount), DebtorId: p.DebtorID, CreditorId: p.CreditorID}
		if p.JointAccountID != uuid.Nil {
			id, name, ja := p.JointAccountID, p.JointAccountName, amount(p.JointAmount)
			ap.JointAccountId, ap.JointAccountName, ap.JointAmount = &id, &name, &ja
		}
		out.Proposal = ap
	}
	for _, m := range o.Months {
		am := api.Month{Month: date(m.Month), Total: amount(m.Total), Members: make([]api.MemberMonth, 0, len(m.Members)),
			Categories: make([]api.CategoryRow, 0, len(m.Categories))}
		for _, x := range m.Members {
			am.Members = append(am.Members, api.MemberMonth{MemberId: x.MemberID, Costs: amount(x.Costs),
				Deposits: amount(x.Deposits), Paid: amount(x.Paid), Share: amount(x.Share), Delta: amount(x.Delta)})
		}
		for _, c := range m.Categories {
			am.Categories = append(am.Categories, api.CategoryRow{MemberId: c.OwnerID, CategoryKey: c.Category,
				Amount: amount(c.Amount), Count: c.Count})
		}
		out.Months = append(out.Months, am)
	}
	for _, e := range o.Entries {
		out.Entries = append(out.Entries, entryToAPI(e, me))
	}
	for _, a := range o.Accounts {
		out.Accounts = append(out.Accounts, api.SharedAccount{Id: a.ID, Name: a.Name, OwnerId: a.OwnerID, Mine: a.OwnerID == me,
			Mode: api.AccountMode(a.Mode)})
	}
	return out
}

// GetSettle implements api.StrictServerInterface.
func (s *Server) GetSettle(ctx context.Context, _ api.GetSettleRequestObject) (api.GetSettleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetSettle200JSONResponse(overviewToAPI(o, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetSettledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// PutSettleSettings implements api.StrictServerInterface.
func (s *Server) PutSettleSettings(ctx context.Context, req api.PutSettleSettingsRequestObject) (api.PutSettleSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var in SettingsInput
	if err == nil {
		b := req.Body
		var start *time.Time
		if b.StartMonth != nil {
			start = &b.StartMonth.Time
		}
		var cats []string
		if b.Categories != nil {
			cats = append([]string{}, *b.Categories...)
		}
		in, err = settingsInput(string(b.Mode), b.FixedUserId, b.FixedPct, b.Threshold, cats, start)
	}
	if err == nil {
		var st Settings
		if st, err = s.uc.UpdateSettings(ctx, sc, in); err == nil {
			return api.PutSettleSettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.PutSettleSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckSettle implements api.StrictServerInterface.
func (s *Server) CheckSettle(ctx context.Context, _ api.CheckSettleRequestObject) (api.CheckSettleResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestRun(ctx, sc); err == nil {
			return api.CheckSettle202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckSettledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// PutSettleAccount implements api.StrictServerInterface.
func (s *Server) PutSettleAccount(ctx context.Context, req api.PutSettleAccountRequestObject) (api.PutSettleAccountResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		if err = s.uc.SetAccountMode(ctx, sc, req.Id, string(req.Body.Mode)); err == nil {
			return api.PutSettleAccount204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.PutSettleAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateSettleEntry implements api.StrictServerInterface.
func (s *Server) CreateSettleEntry(ctx context.Context, req api.CreateSettleEntryRequestObject) (api.CreateSettleEntryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		b := req.Body
		var in EntryInput
		if in, err = entryInput(string(b.Kind), b.PayerId, b.PayeeId, b.Amount, b.Day.Time, b.Note); err == nil {
			var e Entry
			if e, err = s.uc.AddEntry(ctx, sc, in); err == nil {
				return api.CreateSettleEntry201JSONResponse(entryToAPI(e, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateSettleEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteSettleEntry implements api.StrictServerInterface.
func (s *Server) DeleteSettleEntry(ctx context.Context, req api.DeleteSettleEntryRequestObject) (api.DeleteSettleEntryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteEntry(ctx, sc, req.Id); err == nil {
			return api.DeleteSettleEntry204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteSettleEntrydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListSettleBookings implements api.StrictServerInterface.
func (s *Server) ListSettleBookings(ctx context.Context, req api.ListSettleBookingsRequestObject) (api.ListSettleBookingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var bs []OwnBooking
		if bs, err = s.uc.Bookings(ctx, sc, req.Params.Month.Time); err == nil {
			out := api.BookingList{Items: make([]api.Booking, 0, len(bs))}
			for _, b := range bs {
				ab := api.Booking{Id: b.ID, Day: date(b.Day), Name: b.Name, AccountName: b.AccountName, Amount: amount(b.Amount),
					CategoryKey: b.Category, Role: api.BookingRole(b.Role), Override: api.BookingOverride(b.Override)}
				if !b.Counted.IsZero() {
					c := amount(b.Counted)
					ab.Counted = &c
				}
				out.Items = append(out.Items, ab)
			}
			return api.ListSettleBookings200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSettleBookingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// PutSettleOverride implements api.StrictServerInterface.
func (s *Server) PutSettleOverride(ctx context.Context, req api.PutSettleOverrideRequestObject) (api.PutSettleOverrideResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		if err = s.uc.SetOverride(ctx, sc, req.Id, string(req.Body.Mode)); err == nil {
			return api.PutSettleOverride204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.PutSettleOverridedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
