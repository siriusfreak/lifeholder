package pension

import (
	"time"

	"github.com/shopspring/decimal"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/pension and lifeholder.pension.v1 serve
// the same use cases, so this lives here once).

// parseAmount reads an optional decimal; ok false on a malformed one. nil and "" are not set.
func parseAmount(s *string) (*decimal.Decimal, bool) {
	if s == nil || *s == "" {
		return nil, true
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, false
	}
	return &v, true
}

// parseAmounts reads several optional decimals in order; ErrInvalid on a malformed one.
func parseAmounts(ss ...*string) ([]*decimal.Decimal, error) {
	out := make([]*decimal.Decimal, len(ss))
	for i, s := range ss {
		v, ok := parseAmount(s)
		if !ok {
			return nil, ErrInvalid
		}
		out[i] = v
	}
	return out, nil
}

// ProfileInput is a profile as a person sends it.
type ProfileInput struct {
	BirthDate, RetirementOn  *time.Time
	TargetMode, FutureMode   string
	TargetShare              string
	TargetAmount, FutureEP   *string
	ForeignCountries         []string
	ForeignReported, Reminds bool
}

func (in ProfileInput) profile() (Profile, error) {
	v, err := parseAmounts(&in.TargetShare, in.TargetAmount, in.FutureEP)
	if err != nil || v[0] == nil {
		return Profile{}, ErrInvalid
	}
	return Profile{BirthDate: in.BirthDate, RetirementOn: in.RetirementOn, TargetMode: in.TargetMode, TargetShare: *v[0],
		TargetAmount: v[1], FutureMode: in.FutureMode, FutureEP: v[2], ForeignCountries: in.ForeignCountries,
		ForeignReported: in.ForeignReported, InfoReminder: in.Reminds}, nil
}

// statementValues is a statement entered by hand.
func statementValues(kind string, issued time.Time, retirement *time.Time, ent, proj, dis, ep *string) (StatementValues, error) {
	v, err := parseAmounts(ent, proj, dis, ep)
	if err != nil {
		return StatementValues{}, err
	}
	return StatementValues{Kind: kind, IssuedOn: issued, Entitlement: v[0], Projected: v[1], Disability: v[2],
		Entgeltpunkte: v[3], RetirementOn: retirement}, nil
}

// statementPatch is a correction: an amount sent sets it ("" clears it), one left out stays.
func statementPatch(issued, retirement *time.Time, dismissed *bool, ent, proj, dis, ep *string) (StatementPatch, error) {
	v, err := parseAmounts(ent, proj, dis, ep)
	if err != nil {
		return StatementPatch{}, err
	}
	return StatementPatch{IssuedOn: issued, RetirementOn: retirement, Dismissed: dismissed, Entitlement: v[0], Projected: v[1],
		Disability: v[2], Entgeltpunkte: v[3], SetEntitlement: ent != nil, SetProjected: proj != nil, SetDisability: dis != nil,
		SetPoints: ep != nil}, nil
}

// productValues is a product entered by hand.
func productValues(kind, name string, provider *string, asOf *time.Time, contribution, expected, capital *string) (ProductValues, error) {
	v, err := parseAmounts(contribution, expected, capital)
	if err != nil {
		return ProductValues{}, err
	}
	out := ProductValues{Kind: kind, Name: name, MonthlyContribution: v[0], ExpectedMonthly: v[1], Capital: v[2], AsOf: asOf}
	if provider != nil {
		out.Provider = *provider
	}
	return out, nil
}

// productPatch is an edit: an amount sent sets it ("" clears it), one left out stays.
func productPatch(kind, name, provider *string, asOf *time.Time, dismissed *bool, contribution, expected, capital *string) (ProductPatch, error) {
	v, err := parseAmounts(contribution, expected, capital)
	if err != nil {
		return ProductPatch{}, err
	}
	return ProductPatch{Kind: kind, Name: name, Provider: provider, AsOf: asOf, Dismissed: dismissed, MonthlyContribution: v[0],
		ExpectedMonthly: v[1], Cap: v[2], SetContribution: contribution != nil, SetExpected: expected != nil,
		SetCapital: capital != nil}, nil
}

// statementView is a statement with the Entgeltpunkte gained since the previous one.
type statementView struct {
	Statement
	Delta *decimal.Decimal
}

// statementsNewestFirst is the page's order of the statements.
func statementsNewestFirst(o Overview) []statementView {
	out := make([]statementView, 0, len(o.Statements))
	for i := len(o.Statements) - 1; i >= 0; i-- {
		s := o.Statements[i]
		v := statementView{Statement: s}
		if d, ok := o.EPDelta[s.ID]; ok {
			v.Delta = &d
		}
		out = append(out, v)
	}
	return out
}

// pageParams are the legal values the page quotes on a day.
type pageParams struct {
	Rentenwert               rentenwertRow
	Year                     YearParams
	EmployeeRate, Deductions decimal.Decimal
	RealReturn, PayoutRate   decimal.Decimal
}

func paramsOn(today time.Time) pageParams {
	yp, _ := paramsFor(today.Year())
	return pageParams{Rentenwert: rentenwertOn(today), Year: yp, EmployeeRate: employeeRVRate, Deductions: pensionerDeductions,
		RealReturn: productRealReturn, PayoutRate: productPayoutRate}
}
