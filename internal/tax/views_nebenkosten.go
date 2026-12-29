package tax

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the Nebenkosten track (§9.34). The use cases are an optional
// extension of UseCases (the real Service has them; a test fake without them answers 501).

type nebenkostenUseCases interface {
	ListNebenkosten(ctx context.Context, sc scope.Scope) ([]NKView, error)
	RefreshNebenkosten(ctx context.Context, sc scope.Scope) (bool, error)
	UpdateNebenkosten(ctx context.Context, sc scope.Scope, id uuid.UUID, p NKPatch) (NKView, error)
	NebenkostenLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) (NKLetter, error)
}

var _ nebenkostenUseCases = (*Service)(nil)

var errNKUnavailable = errors.New("tax: nebenkosten not wired")

func (o views) nk() (nebenkostenUseCases, error) {
	uc, ok := o.uc.(nebenkostenUseCases)
	if !ok {
		return nil, errNKUnavailable
	}
	return uc, nil
}

func apiDate(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func apiDec(d *decimal.Decimal) *api.Decimal {
	if d == nil {
		return nil
	}
	v := api.Decimal(money(*d))
	return &v
}

func nkToAPI(v NKView) api.NebenkostenStatement {
	out := api.NebenkostenStatement{Id: v.ID, DocumentId: v.DocumentID, Title: v.Title, Landlord: v.Landlord,
		Visibility: apicommon.Visibility(v.Visibility), IsMine: v.Mine, PeriodLabel: v.PeriodLabel(),
		PeriodFrom: apiDate(v.PeriodFrom), PeriodTo: apiDate(v.PeriodTo), IssuedOn: apiDate(v.IssuedOn),
		ReceivedOn: apiDate(v.ReceivedOn), ReceivedManual: apiDate(v.ReceivedManual), BalanceEur: apiDec(v.Balance),
		AdvancesEur: apiDec(v.Advances), HasCertificate: v.HasCertificate, NeedsCertificate: v.NeedsCertificate(),
		Allocation: api.NebenkostenStatementAllocation(v.Allocation), AbrechnungDue: apiDate(v.AbrechnungDue),
		ObjectionDue: apiDate(v.ObjectionDue), Lateness: api.OnTime,
		Lines: []api.NebenkostenLine{}, Years: []api.NebenkostenYear{}}
	if v.Lateness != NKOnTime {
		out.Lateness = api.NebenkostenStatementLateness(v.Lateness)
	}
	for _, l := range v.Lines {
		out.Lines = append(out.Lines, api.NebenkostenLine{Desc: l.Desc, Kind: l.Kind, Class: api.NebenkostenClass(l.Class),
			AmountEur: api.Decimal(money(l.Amount)), LabourEur: apiDec(l.Labour), Recurring: l.Recurring,
			Source: api.NebenkostenLineSource(l.Source)})
	}
	for _, y := range v.Years {
		out.Years = append(out.Years, api.NebenkostenYear{Year: int32(y.Year),
			HaushaltsnahEur: api.Decimal(money(y.Labour[NKHaushaltsnah])), HandwerkerEur: api.Decimal(money(y.Labour[NKHandwerker])),
			UnknownEur: api.Decimal(money(y.Unknown[NKHaushaltsnah].Add(y.Unknown[NKHandwerker]))),
			CreditEur:  api.Decimal(money(y.Credit))})
	}
	return out
}

func nkListToAPI(vs []NKView) api.NebenkostenList {
	out := api.NebenkostenList{Statements: make([]api.NebenkostenStatement, 0, len(vs))}
	for _, v := range vs {
		out.Statements = append(out.Statements, nkToAPI(v))
	}
	return out
}

// ListTaxNebenkosten serves the RPC NebenkostenService.ListTaxNebenkosten
// (lifeholder.taxextras.v1).
func (o views) ListTaxNebenkosten(ctx context.Context, _ api.ListTaxNebenkostenRequestObject) (api.NebenkostenList, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.NebenkostenList{}, err
	}
	uc, err := o.nk()
	if err != nil {
		return api.NebenkostenList{}, err
	}
	vs, err := uc.ListNebenkosten(ctx, sc)
	if err != nil {
		return api.NebenkostenList{}, err
	}
	return nkListToAPI(vs), nil
}

// RefreshTaxNebenkosten serves the RPC NebenkostenService.RefreshTaxNebenkosten
// (lifeholder.taxextras.v1).
func (o views) RefreshTaxNebenkosten(ctx context.Context, _ api.RefreshTaxNebenkostenRequestObject) (api.NebenkostenList, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.NebenkostenList{}, err
	}
	uc, err := o.nk()
	if err != nil {
		return api.NebenkostenList{}, err
	}
	if _, err := uc.RefreshNebenkosten(ctx, sc); err != nil {
		return api.NebenkostenList{}, err
	}
	vs, err := uc.ListNebenkosten(ctx, sc)
	if err != nil {
		return api.NebenkostenList{}, err
	}
	return nkListToAPI(vs), nil
}

// UpdateTaxNebenkosten serves the RPC NebenkostenService.UpdateTaxNebenkosten
// (lifeholder.taxextras.v1).
func (o views) UpdateTaxNebenkosten(ctx context.Context, req api.UpdateTaxNebenkostenRequestObject) (api.NebenkostenStatement, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.NebenkostenStatement{}, err
	}
	uc, err := o.nk()
	if err != nil {
		return api.NebenkostenStatement{}, err
	}
	b := req.Body
	if b == nil {
		return api.NebenkostenStatement{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	p := NKPatch{ReceivedManual: dateOf(b.ReceivedOn), ClearReceived: b.ClearReceived != nil && *b.ClearReceived}
	if b.Allocation != nil {
		p.Allocation = ptr(NKAllocation(*b.Allocation))
	}
	v, err := uc.UpdateNebenkosten(ctx, sc, req.Id, p)
	if errors.Is(err, ErrNKConfirmed) {
		return api.NebenkostenStatement{}, problemErr(problem{http.StatusConflict, apicommon.NewProblem(http.StatusConflict, "nk_items_confirmed",
			"reject the statement's confirmed items before changing its years")})
	}
	if err != nil {
		return api.NebenkostenStatement{}, err
	}
	return nkToAPI(v), nil
}

// GetTaxNebenkostenLetter serves the RPC NebenkostenService.GetTaxNebenkostenLetter
// (lifeholder.taxextras.v1).
func (o views) GetTaxNebenkostenLetter(ctx context.Context, req api.GetTaxNebenkostenLetterRequestObject) (api.NebenkostenLetter, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.NebenkostenLetter{}, err
	}
	uc, err := o.nk()
	if err != nil {
		return api.NebenkostenLetter{}, err
	}
	l, err := uc.NebenkostenLetter(ctx, sc, req.Id)
	if err != nil {
		return api.NebenkostenLetter{}, err
	}
	return api.NebenkostenLetter{Subject: l.Subject, Body: l.Body,
		Explanation: l.Explanation}, nil
}
