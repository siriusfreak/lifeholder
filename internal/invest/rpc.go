package invest

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	investv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1/investv1connect"
	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/history"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.invest.v1.InvestService for the web app (ARCH-V2 §7.3, Этап 5) over the
// same use cases as the REST Server, which stays until the web app has moved over. It reads the
// broker files of PreviewImport, CommitImport and ImportUpcomingVests from the Server's uploads
// (uploads.go). Request shapes are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ srv *Server }

var _ investv1connect.InvestServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over srv's use cases and uploads.
func NewRPCServer(srv *Server) *RPCServer { return &RPCServer{srv: srv} }

// Register adds InvestService to server.
func (s *RPCServer) Register(server *connect.Server) {
	investv1connect.RegisterInvestServiceHandler(server, s)
}

// RPCHistoryKinds are the procedures whose writes the history reads as an import, as it reads
// POST /api/invest/imports/… (rpc.Config.HistoryKinds).
func RPCHistoryKinds() map[string]history.Kind {
	return map[string]history.Kind{investv1connect.InvestServiceCommitImportProcedure: history.Import}
}

// rpcError gives a use case's error the catalogue code REST's problem answers with; a vest booked
// from another file names that file in the param "file", as REST's errors[0].message does.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := errProblem(err)
	if !ok || pr.body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.body.Code)
	if !ok {
		return err
	}
	msg := ""
	if pr.body.Detail != nil {
		msg = *pr.body.Detail
	}
	out := apperr.New(spec.Code, msg).WithCause(err)
	if vb, ok := errors.AsType[*VestBookedError](err); ok {
		out = out.WithParams(map[string]string{"file": vb.Filename})
	}
	return out
}

// call runs fn in the caller's scope and maps its error.
func call[R any](ctx context.Context, fn func(sc scope.Scope) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err)
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func parseOptionalID(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func parseDay(field, s string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, apperr.Field(field, "lifeholder.iso_date", "must be a date YYYY-MM-DD")
	}
	return d, nil
}

func scopeOf(ls commonv1.ListScope) (ListScope, error) { return listScopeOf(protoconv.Short(ls)) }

func yearOpt(p *int32) *int {
	if p == nil {
		return nil
	}
	y := int(*p)
	return &y
}

// ---- answers ----

func moneyIn(d decimal.Decimal, currency string) *commonv1.Money {
	if currency == "" {
		currency = "EUR"
	}
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func eur(d decimal.Decimal) *commonv1.Money { return moneyIn(d, "") }

func eurOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

func isoDay(t time.Time) string { return clock.FormatDate(t) }

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := isoDay(*t)
	return &s
}

// dayOfString is a stored YYYY-MM-DD as REST writes it (the zero day for a bad one).
func dayOfString(s string) string {
	t, _ := time.Parse(time.DateOnly, s)
	return isoDay(t)
}

// dayOfStringOpt is a stored YYYY-MM-DD, nil when it is not one.
func dayOfStringOpt(s string) *string {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return nil
	}
	return dayOpt(&t)
}

func ts(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func tsOpt(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func strOpt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func idOpt(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func decOpt(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

func boolOpt(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func i32(n int) int32 { return int32(n) }

// enumOpt is the enum value of a short name, nil for "".
func enumOpt[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) *E {
	if s == "" {
		return nil
	}
	e := protoconv.Of[E](s)
	return &e
}

func visibilityOf(v scope.Visibility) commonv1.Visibility {
	return protoconv.Of[commonv1.Visibility](string(v))
}

func accountToProto(a Account, sc scope.Scope) *investv1.Account {
	return &investv1.Account{Id: a.ID.String(), OwnerId: a.OwnerID.String(), IsMine: a.OwnerID == sc.UserID,
		Visibility: visibilityOf(a.Visibility), Broker: protoconv.Of[investv1.Broker](string(a.Broker)), AccountRef: a.AccountRef,
		Label: a.Label, Domestic: a.Domestic, BaseCurrency: a.BaseCurrency, LastImportAt: tsOpt(a.LastImportAt), CreatedAt: ts(a.CreatedAt),
		BrokerKey: string(a.Broker)}
}

func instrumentToProto(in Instrument, sc scope.Scope) *investv1.Instrument {
	return &investv1.Instrument{Id: in.ID.String(), Isin: in.ISIN, Symbol: strOpt(in.Symbol), Name: in.Name,
		Kind: protoconv.Of[investv1.InstrumentKind](string(in.Kind)), FundCategory: enumOpt[investv1.FundCategory](string(in.FundCategory)),
		Teilfreistellung: in.Teilfreistellung().String(), Confirmed: in.Confirmed, IsMine: in.OwnerID == sc.UserID}
}

func lotsSummaryToProto(sm *lotsSummary) *investv1.LotsSummary {
	if sm == nil {
		return nil
	}
	return &investv1.LotsSummary{Count: i32(sm.Count), CostEur: eur(sm.CostEUR), UnknownQuantity: sm.UnknownQuantity.String(),
		FirstAcquiredOn: isoDay(sm.FirstAcquiredOn), LastAcquiredOn: isoDay(sm.LastAcquired)}
}

func eventToProto(e Event, sc scope.Scope) *investv1.BrokerEvent {
	out := &investv1.BrokerEvent{Id: e.ID.String(), AccountId: e.AccountID.String(), IsMine: e.OwnerID == sc.UserID,
		Visibility: visibilityOf(e.Visibility), Kind: protoconv.Of[investv1.EventKind](string(e.Kind)), TradeDate: isoDay(e.TradeDate),
		Currency: e.Currency, Amount: moneyIn(e.Amount, e.Currency), AmountEur: eur(e.AmountEUR), FeeEur: eur(e.FeeEUR),
		TaxEur: eur(e.TaxEUR), Source: protoconv.Of[investv1.Source](string(e.Source)), Description: e.Description,
		SourceKey: string(e.Source)}
	if e.Instrument != nil {
		out.Instrument = instrumentToProto(*e.Instrument, sc)
	}
	if !e.Quantity.IsZero() {
		q := e.Quantity.String()
		out.Quantity = &q
	}
	if !e.Price.IsZero() {
		p := e.Price.String()
		out.Price = &p
	}
	x := extrasOf(e)
	out.LotsSummary = lotsSummaryToProto(x.Lots)
	if x.Internal {
		out.InternalTransfer = &investv1.InternalTransfer{CounterpartEventId: e.Linked.String(),
			CounterpartAccountId: e.LinkedAccount.String(), CounterpartLabel: e.LinkedLabel}
	}
	out.InferredTransfer = boolOpt(x.Inferred)
	return out
}

func vpToProto(vs []VPDetail) []*investv1.VpDetail {
	out := make([]*investv1.VpDetail, len(vs))
	for i, v := range vs {
		out[i] = &investv1.VpDetail{Isin: v.ISIN, Name: v.Name, Category: protoconv.Of[investv1.FundCategory](string(v.Category)),
			ForYear: i32(v.ForYear), Basiszins: v.Basiszins.String(), PriceStart: v.PriceStart.String(), PriceEnd: v.PriceEnd.String(),
			Distribution: v.Distribution.Round(6).String(), PerUnit: v.PerUnit.Round(6).String(), Units: v.Units.String(), Amount: eur(v.Amount)}
	}
	return out
}

func positionToProto(p Position, sc scope.Scope, now time.Time) *investv1.Position {
	mine := p.OwnerID == sc.UserID
	out := &investv1.Position{Id: p.ID.String(), AccountId: p.AccountID.String(), Broker: protoconv.Of[investv1.Broker](string(p.Broker)),
		AccountLabel: p.AccountName, IsMine: mine, Visibility: visibilityOf(p.Visibility), Instrument: instrumentToProto(p.Instrument, sc),
		Quantity: p.Quantity.String(), CostEur: eur(p.CostEUR), UnknownCostQuantity: p.UnknownCostQty.String(), PriceEur: decOpt(p.PriceEUR),
		PriceAsOf: dayOpt(p.PriceAsOf), PriceSource: enumOpt[investv1.PriceSource](p.PriceSource), ValueEur: eur(p.ValueEUR()),
		BrokerKey: string(p.Broker), PriceSourceKey: strOpt(p.PriceSource)}
	for _, l := range viewOpenLots(p, now, mine) {
		out.Lots = append(out.Lots, &investv1.OpenLot{EventId: l.EventID.String(), Kind: protoconv.Of[investv1.OpenLotKind](string(l.Kind)),
			AcquiredOn: isoDay(l.Acquired), ReceivedOn: dayOpt(l.Received), Quantity: l.Quantity.String(), CostEur: eurOpt(l.Cost),
			CostSource: protoconv.Of[investv1.CostSource](string(l.CostSource)), Note: l.Note, HoldingDays: i32(l.HoldingDays),
			ValueEur: eurOpt(l.Value), UnrealizedEur: eurOpt(l.Unrealized), Internal: l.Internal, SourceEventId: idOpt(l.SourceEvent)})
	}
	for _, n := range p.LotNotices {
		out.LotNotices = append(out.LotNotices, &investv1.LotNotice{EventId: n.EventID.String(), Quantity: n.Quantity.String(),
			OwnCostEur: eur(n.OwnCost), VestCostEur: eur(n.VestCost), OwnFrom: isoDay(n.OwnFrom), OwnTo: isoDay(n.OwnTo),
			VestFrom: isoDay(n.VestFrom), VestTo: isoDay(n.VestTo)})
	}
	return out
}

func incomeToProto(r AccountReport, sc scope.Scope) *investv1.AccountIncome {
	in := r.Income
	l := in.Lines
	out := &investv1.AccountIncome{Account: accountToProto(r.Account, sc), Dividends: eur(l.Dividends), Interest: eur(l.Interest),
		StockGains: eur(l.StockGains), StockLosses: eur(l.StockLosses), OtherGains: eur(l.OtherGains), OtherLosses: eur(l.OtherLosses),
		ForeignTaxPaid: eur(l.ForeignTaxPaid), ForeignTaxCreditable: eur(l.ForeignTaxCreditable), WithheldTotal: eur(in.Withheld.Total),
		WithheldKapest: eur(in.Withheld.KapESt), WithheldSoli: eur(in.Withheld.Soli), WithheldKist: eur(in.Withheld.KiSt),
		WithheldSplit: in.Withheld.Split, ExemptionOrder: eur(in.ExemptionOrder), ExemptionJoint: in.ExemptionJoint,
		ExemptionUsed: eur(in.ExemptionUsed), ExemptionUsedEstimated: in.ExemptionUsedEstimated, Realized: eur(r.Realized),
		Fees: eur(r.Fees), Vorabpauschale: vpToProto(r.VP), Warnings: in.Warnings}
	for _, f := range l.Funds {
		out.Funds = append(out.Funds, &investv1.FundLines{Category: protoconv.Of[investv1.FundCategory](string(f.Category)),
			Distributions: eur(f.Distributions), Vorabpauschale: eur(f.Vorabpauschale), SaleResult: eur(f.SaleResult),
			Teilfreistellung: f.Teilfreistellung.String(), TaxableAfterExemption: eur(f.TaxableAfterExemption)})
	}
	if st := in.Statement; st != nil && r.StatementID != nil {
		out.Statement = &investv1.TaxStatement{Id: r.StatementID.String(), CapitalIncome: eur(st.CapitalIncome),
			StockGains: eur(st.StockGains), StockLosses: eur(st.StockLosses), OtherLosses: eur(st.OtherLosses),
			ExemptionUsed: eur(st.ExemptionUsed), Kapest: eur(st.KapESt), Soli: eur(st.Soli), Kist: eur(st.KiSt),
			ForeignTaxCredited: eur(st.ForeignTaxCredited), DocumentId: idOpt(st.DocumentID), Confirmed: st.Confirmed}
	}
	for _, w := range in.WithholdingReclaims {
		out.WithholdingReclaims = append(out.WithholdingReclaims, &investv1.WithholdingReclaim{Isin: w.ISIN, Name: w.Name,
			Country: w.Country, Payments: i32(w.Payments), Gross: eur(w.Gross), Withheld: eur(w.Withheld), Rate: w.Rate.String(),
			TreatyRate: w.TreatyRate.String(), Reclaimable: eur(w.Reclaimable), Form: w.Form, Authority: w.Authority,
			Deadline: dayOpt(w.Deadline)})
	}
	for _, c := range in.VorabpauschaleChecks {
		out.VpChecks = append(out.VpChecks, &investv1.VpCheck{Isin: c.ISIN, Name: c.Name,
			Category: protoconv.Of[investv1.FundCategory](string(c.Category)), ForYear: i32(c.ForYear),
			Status: protoconv.Of[investv1.VpCheckStatus](string(c.Status)), Basiszins: c.Basiszins.String(),
			BasiszinsVerified: c.BasiszinsVerified, Computed: eur(c.Computed), Reported: eurOpt(c.Reported),
			Teilfreistellung: c.Teilfreistellung.String(), Taxable: eur(c.Taxable), Tax: eur(c.Tax)})
	}
	return out
}

func lossCertificatesToProto(in []port.LossCertificateHint, sc scope.Scope) []*investv1.LossCertificateHint {
	out := make([]*investv1.LossCertificateHint, len(in))
	for i, h := range in {
		out[i] = &investv1.LossCertificateHint{AccountId: h.AccountID.String(), Label: h.Label,
			Pot: protoconv.Of[investv1.LossPot](string(h.Pot)), Loss: eur(h.Loss), Offsettable: eur(h.Offsettable),
			TaxEffect: eur(h.TaxEffect), Deadline: isoDay(h.Deadline), DeadlinePassed: h.DeadlinePassed, IsMine: h.OwnerID == sc.UserID}
	}
	return out
}

func exemptionPlanToProto(p *port.ExemptionPlan, sc scope.Scope) *investv1.ExemptionPlan {
	if p == nil {
		return nil
	}
	out := &investv1.ExemptionPlan{Year: i32(p.Year), Allowance: eur(p.Allowance), Joint: p.Joint, Ordered: eur(p.Ordered),
		Used: eur(p.Used), TaxOnUnused: eur(p.TaxOnUnused), NeedsChange: p.NeedsChange, OverAllowance: p.OverAllowance,
		Applicable: p.Applicable}
	for _, a := range p.Accounts {
		out.Accounts = append(out.Accounts, &investv1.ExemptionAllocation{AccountId: a.AccountID.String(), Label: a.Label,
			Current: eur(a.Current), Joint: a.Joint, Used: eur(a.Used), Withheld: eur(a.Withheld), Expected: eur(a.Expected),
			Suggested: eur(a.Suggested), IsMine: a.OwnerID == sc.UserID})
	}
	return out
}

func sectionToProto(c SectionCount) *investv1.SectionCount {
	return &investv1.SectionCount{Read: i32(c.Read), Skipped: i32(c.Skipped)}
}

func detailsToProto(d ImportDetails) *investv1.ImportDetails {
	out := &investv1.ImportDetails{Windows: i32(d.Windows), Unavailable: i32(d.Unavailable), Statements: i32(d.Statements),
		From: dayOfStringOpt(d.From), To: dayOfStringOpt(d.To), Trades: sectionToProto(d.Trades), Cash: sectionToProto(d.Cash),
		Corporate: sectionToProto(d.Corporate), Positions: i32(d.Positions), Prices: i32(d.Prices), Reconciled: i32(d.Reconciled),
		Notice: strOpt(d.Notice)}
	for _, a := range d.Accounts {
		out.Accounts = append(out.Accounts, &investv1.AccountRunDetails{AccountRef: a.Ref, Statements: i32(a.Statements),
			From: dayOfStringOpt(a.From), To: dayOfStringOpt(a.To), Trades: sectionToProto(a.Trades), Cash: sectionToProto(a.Cash),
			Corporate: sectionToProto(a.Corporate), Positions: i32(a.Positions), Prices: i32(a.Prices), Reconciled: i32(a.Reconciled)})
	}
	return out
}

func dateSourceToProto(s string) investv1.PlanDateSource {
	return protoconv.Of[investv1.PlanDateSource](planDateSource(s))
}

func planVestToProto(v VestDetails) *investv1.PlanVestDetails {
	out := &investv1.PlanVestDetails{Month: strOpt(v.Month), Date: dayOfString(v.Date), DateSource: dateSourceToProto(v.DateSource),
		Shares: v.Shares, SoldShares: v.SoldShares, TaxPaid: protoconv.Of[investv1.TaxPaid](v.TaxPaid),
		Basis: enumOpt[investv1.VestBasis](v.Basis), BasisEur: strOpt(v.BasisEUR), SaleEur: strOpt(v.SaleEUR), Reference: strOpt(v.Reference),
		Notes: v.Notes}
	if v.MovedFrom != "" {
		m := dayOfString(v.MovedFrom)
		out.MovedFrom = &m
	}
	return out
}

func planTransferToProto(t TransferDetails) *investv1.PlanTransferDetails {
	dup := t.Duplicate
	return &investv1.PlanTransferDetails{Date: dayOfString(t.Date), DateSource: dateSourceToProto(t.DateSource), Shares: t.Shares,
		Destination: strOpt(t.Destination), DestinationBroker: strOpt(t.DestinationBroker), Receiving: strOpt(t.Receiving),
		Reference: strOpt(t.Reference), Duplicate: &dup}
}

// planDetailsToProto is what an EquatePlus allocations or confirmation import booked (nil: none).
func planDetailsToProto(d ImportDetails) *investv1.PlanImportDetails {
	if d.Vest == nil && d.Transfer == nil {
		return nil
	}
	out := &investv1.PlanImportDetails{Linked: i32(d.Linked), Notes: d.Notes}
	if d.Vest != nil {
		out.Vest = planVestToProto(*d.Vest)
	}
	if d.Transfer != nil {
		out.Transfer = planTransferToProto(*d.Transfer)
	}
	for _, v := range d.Vests {
		out.Vests = append(out.Vests, planVestToProto(v))
	}
	for _, t := range d.Transfers {
		out.Transfers = append(out.Transfers, planTransferToProto(t))
	}
	return out
}

func importToProto(im Import, sc scope.Scope) *investv1.Import {
	out := &investv1.Import{Id: im.ID.String(), IsMine: im.OwnerID == sc.UserID, Visibility: visibilityOf(im.Visibility),
		AccountId: idOpt(im.AccountID), Source: protoconv.Of[investv1.Source](string(im.Source)),
		Status: protoconv.Of[investv1.ImportStatus](string(im.Status)), Filename: im.Filename, DocumentId: idOpt(im.DocumentID),
		Added: i32(im.Added), Duplicates: i32(im.Duplicates), Skipped: i32(im.Skipped), ErrorCode: strOpt(im.ErrorCode),
		Plan: planDetailsToProto(im.Details), FinishedAt: tsOpt(im.FinishedAt), CreatedAt: ts(im.CreatedAt),
		SourceKey: string(im.Source)}
	if im.Source == SourceIBKR {
		out.Details = detailsToProto(im.Details)
	}
	return out
}

func importsToProto(ims []Import, sc scope.Scope) []*investv1.Import {
	out := make([]*investv1.Import, len(ims))
	for i, im := range ims {
		out[i] = importToProto(im, sc)
	}
	return out
}

func upcomingToProto(u UpcomingVests) *investv1.UpcomingVests {
	out := &investv1.UpcomingVests{Shares: u.Shares.String(), ValueEur: eur(u.ValueEUR), Unvalued: i32(u.Unvalued), Past: i32(u.Past),
		Isin: strOpt(u.ISIN), Name: strOpt(u.Name), PriceEur: eurOpt(u.PriceEUR), PriceDate: dayOpt(u.PriceDate),
		Filename: strOpt(u.Filename), ImportedAt: tsOpt(u.ImportedAt)}
	for _, v := range u.Items {
		it := &investv1.UpcomingVest{Date: isoDay(v.Date), Shares: v.Shares.String(), Plan: v.Plan, InstrumentType: v.InstrumentType,
			ValueEur: eurOpt(v.ValueEUR), ValueSource: enumOpt[investv1.UpcomingValueSource](v.ValueSource),
			FileCurrency: strOpt(v.FileCurrency)}
		if v.FileValue != nil {
			it.FileValue = moneyIn(*v.FileValue, v.FileCurrency)
		}
		out.Items = append(out.Items, it)
	}
	return out
}

func connectionToProto(c IBKRConnection) *investv1.IbkrConnection {
	from, to := coveredRange(c)
	out := &investv1.IbkrConnection{Id: c.ID.String(), Label: c.Label, QueryId: c.QueryID,
		Status: protoconv.Of[investv1.IbkrStatus](string(c.Status)), LastSyncAt: tsOpt(c.LastSyncAt), CreatedAt: ts(c.CreatedAt),
		CoveredFrom: dayOpt(from), CoveredTo: dayOpt(to), ErrorCode: strOpt(c.ErrorCode)}
	for _, r := range connectionAccounts(c) {
		ref := &investv1.IbkrAccountRef{AccountRef: r.Ref}
		if a := r.Account; a != nil {
			ref.AccountId, ref.Label = idOpt(&a.ID), &a.Label
		}
		out.Accounts = append(out.Accounts, ref)
	}
	if c.LastRun != nil {
		out.LastRun = importToProto(*c.LastRun, scope.Scope{UserID: c.OwnerID})
	}
	return out
}

func transferToProto(e Event, sc scope.Scope) *investv1.Transfer {
	v := viewTransfer(e, sc)
	out := &investv1.Transfer{Event: eventToProto(e, sc), Editable: v.Editable, Manual: v.Manual, Currencies: v.Currencies,
		Internal: v.Internal, FromPlan: boolOpt(v.FromPlan)}
	for _, l := range v.Lots {
		tl := &investv1.TransferLot{Id: l.ID.String(), AcquiredOn: isoDay(l.AcquiredOn), Quantity: l.Quantity.String(), CostKnown: l.CostKnown,
			Currency: l.Currency, Price: decOpt(l.Price), Total: decOpt(l.Total), Fees: moneyIn(l.Fees, l.Currency),
			FxRate: l.FXRate.String(), Note: l.Note, Inherited: l.Inherited, OriginSource: enumOpt[investv1.CostSource](l.Origin),
			SourcePayslipId: idOpt(l.SourcePayslip)}
		if l.CostKnown {
			tl.CostEur = eur(l.CostEUR)
		}
		out.Lots = append(out.Lots, tl)
	}
	return out
}

func previewEventToProto(e PreviewEvent) *investv1.PreviewEvent {
	return &investv1.PreviewEvent{Index: i32(e.Index), Kind: protoconv.Of[investv1.EventKind](string(e.Kind)), TradeDate: isoDay(e.TradeDate),
		Isin: e.ISIN, Name: e.Name, Quantity: e.Quantity.String(), AmountEur: eur(e.AmountEUR),
		Status: protoconv.Of[investv1.PreviewEventStatus](string(e.Status)), MatchId: idOpt(e.MatchID),
		MatchSource: enumOpt[investv1.Source](string(e.MatchSource)), MatchSourceKey: strOpt(string(e.MatchSource))}
}

func vestMatchToProto(m VestMatch) *investv1.VestMatch {
	out := &investv1.VestMatch{PayslipId: m.Tranche.PayslipID.String(), Month: m.Tranche.Period.Format("2006-01"),
		ValueEur: eur(m.Tranche.Value), SoldToCoverEur: eurOpt(m.Tranche.SoldToCover), ValueOff: m.ValueOff.Round(4).String(),
		Score: m.Score.Round(4).String()}
	if m.TaxOff != nil {
		v := m.TaxOff.Round(4).String()
		out.TaxOff = &v
	}
	return out
}

func equatePlusPreviewToProto(res EquatePlusPreview) *investv1.EquatePlusPreview {
	out := &investv1.EquatePlusPreview{Layout: protoconv.Of[investv1.EquatePlusLayout](res.Layout), Bookable: equatePlusBookable(res)}
	for _, e := range res.Events {
		ev := previewEventToProto(e)
		ev.MatchSource = nil // REST's EquatePlus preview names no source
		out.Events = append(out.Events, ev)
	}
	if v := res.Vest; v != nil {
		pv := &investv1.VestAllocationPreview{Shares: v.Alloc.Shares.String(), Price: v.Alloc.Price.String(), Currency: v.Alloc.Currency,
			TaxWithheld: moneyIn(v.Alloc.Tax, v.Alloc.Currency), Grants: i32(v.Alloc.Grants), Isin: v.ISIN, Name: v.Name,
			Date: dayOpt(v.Date), DateSource: dateSourceToProto(v.DateSource), Ambiguous: v.Ambiguous, ValueEur: eurOpt(v.ValueEUR),
			TaxEur: eurOpt(v.TaxEUR), TaxPaid: enumOpt[investv1.TaxPaid](v.TaxPaid), SoldShares: v.SoldShares.String(),
			BasisEur: eurOpt(v.BasisEUR), SaleEur: eurOpt(v.SaleEUR), BasisSource: enumOpt[investv1.VestBasis](v.BasisSource), Notes: v.Notes}
		if v.Match != nil {
			pv.Match = vestMatchToProto(*v.Match)
		}
		for _, c := range v.Candidates {
			pv.Candidates = append(pv.Candidates, vestMatchToProto(c))
		}
		if c := v.Conflict; c != nil {
			pv.BookedFrom = &investv1.VestBookedFrom{Filename: c.Filename, Date: isoDay(c.Date), Shares: c.Shares.String()}
		}
		out.Vest = pv
	}
	if t := res.Transfer; t != nil {
		pt := &investv1.TransferAllocationPreview{Shares: t.Shares.String(), Isin: t.ISIN, Name: t.Name, Date: dayOpt(t.Date),
			DateSource: dateSourceToProto(t.DateSource), ReceivingDate: dayOpt(t.ReceivingDate), Duplicate: new(t.Duplicate != nil)}
		if t.Receiving != nil {
			pt.ReceivingLabel = &t.ReceivingLabel
		}
		out.Transfer = pt
	}
	return out
}
