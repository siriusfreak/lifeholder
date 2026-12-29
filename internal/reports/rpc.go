package reports

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	reportsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/reports/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/reports/v1/reportsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.reports.v1.ReportService for the web app (ARCH-V2 §7.3, Этап 3): the
// same use cases as the REST Server, which stays until the web app has moved over.
type RPCServer struct{ uc UseCases }

var _ reportsv1connect.ReportServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds ReportService to s.
func (s *RPCServer) Register(server *connect.Server) {
	reportsv1connect.RegisterReportServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func optionalEUR(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func totalsToProto(t Totals) *reportsv1.Totals {
	out := &reportsv1.Totals{Income: eur(t.Income), Spending: eur(t.Spending), Invested: eur(t.Invested), Saved: eur(t.Saved),
		Covered: t.Covered}
	if t.Rate != nil {
		r := float32(*t.Rate)
		out.Rate = &r
	}
	return out
}

func subsToProto(items []SubItem, me uuid.UUID) []*reportsv1.SubItem {
	out := make([]*reportsv1.SubItem, len(items))
	for i, s := range items {
		out[i] = &reportsv1.SubItem{Id: s.ID.String(), Name: s.Name, Category: s.Category, Cadence: s.Cadence, Status: s.Status,
			Amount: eur(s.Amount), OldAmount: optionalEUR(s.OldAmount), On: optionalDay(s.On), IsMine: s.OwnerID == me, IsShared: s.Shared}
	}
	return out
}

// reviewToProto is reviewToAPI's twin.
func reviewToProto(r Review, me uuid.UUID) *reportsv1.GetReviewResponse {
	out := &reportsv1.GetReviewResponse{Period: r.Period.String(), Kind: protoconv.Of[reportsv1.ReviewKind](string(r.Period.Kind)),
		From: clock.FormatDate(r.Period.From), To: clock.FormatDate(r.Period.To), Partial: r.Partial,
		Scope: protoconv.Of[commonv1.ListScope](string(r.Scope)), Totals: totalsToProto(r.Totals), Previous: totalsToProto(r.Previous),
		Income: make([]*reportsv1.IncomeLine, len(r.Income)), Spending: make([]*reportsv1.CategoryLine, len(r.Spending)),
		Changes: make([]*reportsv1.Change, len(r.Changes)), Unusual: make([]*reportsv1.Unusual, len(r.Unusual)),
		Merchants: make([]*reportsv1.Merchant, len(r.Merchant)), Months: make([]*reportsv1.MonthTotals, len(r.Months)),
		Payroll: make([]*reportsv1.PayrollLine, len(r.Payroll)),
		Sankey:  &reportsv1.Sankey{Nodes: make([]*reportsv1.SankeyNode, len(r.Sankey.Nodes)), Links: make([]*reportsv1.SankeyLink, len(r.Sankey.Links))},
		Subscriptions: &reportsv1.Subscriptions{New: subsToProto(r.Subs.New, me), Changed: subsToProto(r.Subs.Changed, me),
			Cancelled: subsToProto(r.Subs.Cancelled, me), Monthly: eur(r.Subs.Monthly), Active: int32(r.Subs.Active)}}
	if r.LastYear != nil {
		out.LastYear = totalsToProto(*r.LastYear)
	}
	for i, l := range r.Income {
		out.Income[i] = &reportsv1.IncomeLine{Key: l.Key, Amount: eur(l.Amount), Count: int32(l.Count)}
	}
	for i, l := range r.Spending {
		out.Spending[i] = &reportsv1.CategoryLine{Key: l.Key, Amount: eur(l.Amount), Count: int32(l.Count), Previous: optionalEUR(l.Previous),
			LastYear: optionalEUR(l.LastYear)}
	}
	for i, c := range r.Changes {
		out.Changes[i] = &reportsv1.Change{Key: c.Key, Against: protoconv.Of[reportsv1.ChangeAgainst](c.Against), Amount: eur(c.Amount),
			Base: eur(c.Base), Delta: eur(c.Delta)}
	}
	for i, u := range r.Unusual {
		x := &reportsv1.Unusual{Kind: protoconv.Of[reportsv1.UnusualKind](u.Kind), Key: u.Key, Amount: eur(u.Amount), Baseline: eur(u.Baseline)}
		if u.Kind == UnusualBooking {
			id, name := u.TxID.String(), u.Name
			x.TransactionId, x.Name, x.Date = &id, &name, optionalDay(&u.Date)
		}
		out.Unusual[i] = x
	}
	for i, m := range r.Merchant {
		out.Merchants[i] = &reportsv1.Merchant{Name: m.Name, Amount: eur(m.Amount), Count: int32(m.Count)}
	}
	for i, m := range r.Months {
		out.Months[i] = &reportsv1.MonthTotals{Month: clock.FormatDate(m.Month), Income: eur(m.Income), Spending: eur(m.Spending),
			Invested: eur(m.Invested)}
	}
	for i, p := range r.Payroll {
		out.Payroll[i] = &reportsv1.PayrollLine{IsMine: p.PersonID == me, Gross: eur(p.Gross), Taxes: eur(p.Taxes), Social: eur(p.Social),
			Bav: eur(p.BAV), Net: eur(p.Net), Shares: eur(p.Shares), Plan: p.Plan}
	}
	for i, n := range r.Sankey.Nodes {
		node := &reportsv1.SankeyNode{Id: n.ID, Kind: protoconv.Of[reportsv1.SankeyNodeKind](n.Kind), Key: n.Key, Column: int32(n.Column),
			Value: eur(n.Value)}
		if n.PersonID != uuid.Nil {
			mine := n.PersonID == me
			node.IsMine = &mine
		}
		out.Sankey.Nodes[i] = node
	}
	for i, l := range r.Sankey.Links {
		out.Sankey.Links[i] = &reportsv1.SankeyLink{Source: l.Source, Target: l.Target, Value: eur(l.Value)}
	}
	return out
}

// GetReview implements reportsv1connect.ReportServiceHandler.
func (s *RPCServer) GetReview(ctx context.Context, req *reportsv1.GetReviewRequest) (*reportsv1.GetReviewResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ls, err := scope.ListScopeFromProto(req.GetScope())
	if err != nil {
		return nil, apperr.Under("scope", err)
	}
	if ls == "" {
		ls = string(ListAll)
	}
	p, err := ParsePeriod(req.GetPeriod())
	if err != nil {
		return nil, rpcError(err)
	}
	r, err := s.uc.Review(ctx, sc, ListScope(ls), p)
	if err != nil {
		return nil, rpcError(err)
	}
	return reviewToProto(r, sc.UserID), nil
}

// GetReportPrefs implements reportsv1connect.ReportServiceHandler.
func (s *RPCServer) GetReportPrefs(ctx context.Context, _ *reportsv1.GetReportPrefsRequest) (*reportsv1.GetReportPrefsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	p, err := s.uc.Prefs(ctx, sc)
	if err != nil {
		return nil, rpcError(err)
	}
	return &reportsv1.GetReportPrefsResponse{MonthlyTask: p.MonthlyTask}, nil
}

// SetReportPrefs implements reportsv1connect.ReportServiceHandler.
func (s *RPCServer) SetReportPrefs(ctx context.Context, req *reportsv1.SetReportPrefsRequest) (*reportsv1.SetReportPrefsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	p, err := s.uc.SetPrefs(ctx, sc, Prefs{MonthlyTask: req.GetMonthlyTask()})
	if err != nil {
		return nil, rpcError(err)
	}
	return &reportsv1.SetReportPrefsResponse{MonthlyTask: p.MonthlyTask}, nil
}
