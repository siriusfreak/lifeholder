package pension

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// Future Entgeltpunkte sources.
const (
	FutureStatement = "statement"
	FuturePayroll   = "payroll"
	FutureManual    = "manual"
	FutureNone      = "none"
	FutureAuto      = "auto"
)

// ProjectionInput is what the projection needs; all money is EUR per month.
type ProjectionInput struct {
	Today   time.Time
	Profile Profile
	// Latest is the newest counting statement with an entitlement or Entgeltpunkte (nil: none).
	Latest *Statement
	// BirthHint from a statement's Versicherungsnummer when the profile has no birth date.
	BirthHint *time.Time
	// PayrollRV are the employee RV contributions of the last 12 months (one per month).
	PayrollRV []decimal.Decimal
	// NetPay are the Auszahlungsbeträge of the last 12 months (for a share target).
	NetPay   []decimal.Decimal
	Products []Product
}

// ProductProjection is one product's monthly pension.
type ProductProjection struct {
	Product   Product
	Monthly   *decimal.Decimal
	Estimated bool
}

// Projection is the Regelaltersrente in today's money and the Rentenlücke.
type Projection struct {
	RetirementOn   *time.Time
	RetirementFrom string // profile | statement | birth
	YearsLeft      decimal.Decimal
	EPNow          *decimal.Decimal
	EPNowFrom      string // statement | entitlement
	// EPNowUnknown: the points earned so far are not known while future points or products are;
	// Gross, Net, Total and Gap are then left out rather than computed as if there were none.
	EPNowUnknown   bool
	EPPerYear      decimal.Decimal
	EPPerYearFrom  string
	EPAtRetirement *decimal.Decimal
	Rentenwert     decimal.Decimal
	Gross          *decimal.Decimal
	Net            *decimal.Decimal
	Products       []ProductProjection
	ProductsTotal  decimal.Decimal
	Target         *decimal.Decimal
	TargetFrom     string // amount | share
	NetPayMedian   *decimal.Decimal
	Total          *decimal.Decimal
	Gap            *decimal.Decimal
	// StatementProjected is the DRV's own projection (statement figure, not in today's money).
	StatementProjected *decimal.Decimal
}

// Project computes the projection. Assumptions: the Rentenwert of today for every future
// Entgeltpunkt (pensions follow wages, so today's money); future Entgeltpunkte per year as stated;
// net = gross minus the pensioner's KV and PV (pensionerDeductions), before income tax; products in
// today's money with productRealReturn and productPayoutRate.
func Project(in ProjectionInput) Projection {
	today := civil(in.Today)
	rw := rentenwertOn(today).Value
	out := Projection{Rentenwert: rw}
	switch {
	case in.Profile.RetirementOn != nil:
		out.RetirementOn, out.RetirementFrom = in.Profile.RetirementOn, "profile"
	case in.Latest != nil && in.Latest.RetirementOn != nil:
		out.RetirementOn, out.RetirementFrom = in.Latest.RetirementOn, "statement"
	case in.Profile.BirthDate != nil:
		r := regularStart(*in.Profile.BirthDate)
		out.RetirementOn, out.RetirementFrom = &r, "birth"
	case in.BirthHint != nil:
		r := regularStart(*in.BirthHint)
		out.RetirementOn, out.RetirementFrom = &r, "birth"
	}
	if s := in.Latest; s != nil {
		out.StatementProjected = s.Projected
		issuedRW := rentenwertOn(s.IssuedOn).Value
		switch {
		case s.Entgeltpunkte != nil && s.Entgeltpunkte.IsPositive():
			ep := *s.Entgeltpunkte
			out.EPNow, out.EPNowFrom = &ep, "statement"
		case s.Entitlement != nil:
			ep := s.Entitlement.Div(issuedRW).Round(4)
			out.EPNow, out.EPNowFrom = &ep, "entitlement"
		}
	}
	// Months still to earn: from the month after the statement's last reported month (today without
	// a statement) to the retirement start.
	from := monthOf(today)
	if in.Latest != nil {
		from = reportedUntil(in.Latest.IssuedOn).AddDate(0, 1, 0)
	}
	if out.RetirementOn != nil && out.RetirementOn.After(from) {
		out.YearsLeft = decimal.NewFromInt(int64(monthsBetween(from, *out.RetirementOn) - 1)).Div(d("12")).Round(2)
	}
	out.EPPerYear, out.EPPerYearFrom = futureEP(in)
	if out.EPNow != nil {
		ep := out.EPPerYear.Mul(out.YearsLeft).Add(*out.EPNow).Round(4)
		g := ep.Mul(rw).Round(2)
		n := g.Mul(decimal.NewFromInt(1).Sub(pensionerDeductions)).Round(2)
		out.EPAtRetirement, out.Gross, out.Net = &ep, &g, &n
	}
	years := out.YearsLeft
	for _, p := range in.Products {
		if p.Status == StatusDismissed {
			continue
		}
		pp := productMonthly(p, years)
		out.Products = append(out.Products, pp)
		if pp.Monthly != nil {
			out.ProductsTotal = out.ProductsTotal.Add(*pp.Monthly)
		}
	}
	if med := median(in.NetPay); med != nil {
		out.NetPayMedian = med
	}
	switch {
	case in.Profile.TargetMode == "amount" && in.Profile.TargetAmount != nil:
		t := *in.Profile.TargetAmount
		out.Target, out.TargetFrom = &t, "amount"
	case in.Profile.TargetMode != "amount" && out.NetPayMedian != nil:
		t := out.NetPayMedian.Mul(in.Profile.TargetShare).Round(2)
		out.Target, out.TargetFrom = &t, "share"
	}
	// Nobody knows how many Entgeltpunkte there already are (no statement read with them or an
	// entitlement) while something else would be summed up (future points, products): counting
	// the statutory pension as 0 would understate the total and overstate the Rentenlücke, so the
	// statutory part, the total and the gap stay unknown.
	out.EPNowUnknown = out.EPNow == nil && (out.EPPerYear.IsPositive() || out.ProductsTotal.IsPositive())
	if !out.EPNowUnknown && (out.Net != nil || out.ProductsTotal.IsPositive()) {
		total := out.ProductsTotal
		if out.Net != nil {
			total = total.Add(*out.Net)
		}
		total = total.Round(2)
		out.Total = &total
		if out.Target != nil {
			g := out.Target.Sub(total).Round(2)
			out.Gap = &g
		}
	}
	return out
}

// futureEP is the Entgeltpunkte per future year and where it came from.
func futureEP(in ProjectionInput) (decimal.Decimal, string) {
	mode := in.Profile.FutureMode
	payroll := payrollEP(in.PayrollRV, civil(in.Today).Year())
	statement := statementEP(in.Latest)
	switch mode {
	case FutureNone:
		return decimal.Zero, FutureNone
	case FutureManual:
		if in.Profile.FutureEP != nil {
			return *in.Profile.FutureEP, FutureManual
		}
	case FuturePayroll:
		if payroll != nil {
			return *payroll, FuturePayroll
		}
	case FutureStatement:
		if statement != nil {
			return *statement, FutureStatement
		}
	}
	if payroll != nil {
		return *payroll, FuturePayroll
	}
	if statement != nil {
		return *statement, FutureStatement
	}
	return decimal.Zero, FutureNone
}

// payrollEP: the yearly RV base the last months' employee contributions imply (9.3 %), capped at the
// year's Beitragsbemessungsgrenze, divided by the year's Durchschnittsentgelt. Needs six months.
func payrollEP(rv []decimal.Decimal, year int) *decimal.Decimal {
	var sum decimal.Decimal
	n := 0
	for _, v := range rv {
		if v.IsPositive() {
			sum, n = sum.Add(v), n+1
		}
	}
	if n < 6 {
		return nil
	}
	p, _ := paramsFor(year)
	base := sum.Div(employeeRVRate).Div(decimal.NewFromInt(int64(n))).Mul(d("12"))
	base = decimal.Min(base, p.RVBBGYear)
	ep := base.Div(p.AverageWage).Round(4)
	return &ep
}

// statementEP: the DRV's own assumption (contributions as in the average of the last five years),
// read back from its two figures: (projected − entitlement) / Rentenwert / years to retirement.
func statementEP(s *Statement) *decimal.Decimal {
	if s == nil || s.Projected == nil || s.Entitlement == nil || s.RetirementOn == nil {
		return nil
	}
	from := reportedUntil(s.IssuedOn).AddDate(0, 1, 0)
	months := monthsBetween(from, *s.RetirementOn) - 1
	if months < 12 {
		return nil
	}
	diff := s.Projected.Sub(*s.Entitlement)
	if diff.IsNegative() {
		return nil
	}
	ep := diff.Div(rentenwertOn(s.IssuedOn).Value).Div(decimal.NewFromInt(int64(months)).Div(d("12"))).Round(4)
	return &ep
}

// productMonthly: the Standmitteilung's expected pension when given; else the capital (plus the
// contributions until retirement) grown at productRealReturn and paid out at productPayoutRate.
func productMonthly(p Product, years decimal.Decimal) ProductProjection {
	out := ProductProjection{Product: p}
	if p.ExpectedMonthly != nil {
		v := *p.ExpectedMonthly
		out.Monthly = &v
		return out
	}
	if p.Capital == nil && p.MonthlyContribution == nil {
		return out
	}
	n := int(years.IntPart())
	one := decimal.NewFromInt(1)
	growth := one.Add(productRealReturn).Pow(decimal.NewFromInt(int64(n)))
	capital := decimal.Zero
	if p.Capital != nil {
		capital = p.Capital.Mul(growth)
	}
	if p.MonthlyContribution != nil && n > 0 {
		yearly := p.MonthlyContribution.Mul(d("12"))
		capital = capital.Add(yearly.Mul(growth.Sub(one)).Div(productRealReturn))
	}
	v := capital.Mul(productPayoutRate).Div(d("12")).Round(2)
	out.Monthly, out.Estimated = &v, true
	return out
}

func median(vs []decimal.Decimal) *decimal.Decimal {
	var xs []decimal.Decimal
	for _, v := range vs {
		if v.IsPositive() {
			xs = append(xs, v)
		}
	}
	if len(xs) == 0 {
		return nil
	}
	slices.SortFunc(xs, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	m := xs[len(xs)/2]
	if len(xs)%2 == 0 {
		m = xs[len(xs)/2-1].Add(xs[len(xs)/2]).Div(d("2"))
	}
	m = m.Round(2)
	return &m
}
