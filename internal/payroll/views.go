package payroll

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/payroll and lifeholder.payroll.v1 serve
// the same use cases, so this lives here once).

// listScopeOr is the payslip list's scope; "" is all.
func listScopeOr(s string) ListScope {
	if s == "" {
		return ListAll
	}
	return ListScope(s)
}

// FixInput is a payslip fix as a person sends it: decimal strings, the employer and the month
// (YYYY-MM) nil when unchanged.
type FixInput struct {
	Employer, Period                                  *string
	Gross, Net                                        string
	TaxGross, Lohnsteuer, Soli, Kirchensteuer, Payout *string
}

func (in FixInput) fix() (PayslipFix, error) {
	var f PayslipFix
	var err error
	if f.Gross, err = decimal.NewFromString(in.Gross); err != nil {
		return f, fmt.Errorf("%w: gross", ErrInvalid)
	}
	if f.Net, err = decimal.NewFromString(in.Net); err != nil {
		return f, fmt.Errorf("%w: net", ErrInvalid)
	}
	opt := func(s *string, name string) (*decimal.Decimal, error) {
		if s == nil {
			return nil, nil
		}
		d, err := decimal.NewFromString(*s)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrInvalid, name)
		}
		d = d.Round(2)
		return &d, nil
	}
	for _, o := range []struct {
		src  *string
		name string
		dst  **decimal.Decimal
	}{{in.TaxGross, "tax_gross", &f.TaxGross}, {in.Lohnsteuer, "lohnsteuer", &f.Lohnsteuer}, {in.Soli, "soli", &f.Soli},
		{in.Kirchensteuer, "kirchensteuer", &f.Kirchensteuer}, {in.Payout, "payout", &f.Payout}} {
		if *o.dst, err = opt(o.src, o.name); err != nil {
			return f, err
		}
	}
	if in.Employer != nil {
		e := strings.TrimSpace(*in.Employer)
		if e == "" {
			return f, fmt.Errorf("%w: employer", ErrInvalid)
		}
		f.Employer = &e
	}
	if in.Period != nil {
		m, err := time.Parse("2006-01", *in.Period)
		if err != nil {
			return f, fmt.Errorf("%w: period", ErrInvalid)
		}
		f.Period = &m
	}
	f.Gross, f.Net = f.Gross.Round(2), f.Net.Round(2)
	return f, nil
}

// shown is a payslip as the lists show it: a payslip the resolution left alone is a regular one
// that counts for its month.
func shown(p Payslip) (Payslip, []string) {
	if p.Kind == "" {
		p.Kind = PayslipRegular
	}
	if p.Status == "" {
		p.Status, p.CanonicalID = SlipCanonical, p.ID
	}
	review := []string{}
	if p.Review != "" {
		review = strings.Split(p.Review, ",")
	}
	return p, review
}

// wageExtras are the summary's figures shown only when they say something.
type wageExtras struct {
	Mismatch, Restated, Uncovered *decimal.Decimal
	UncoveredBefore               *int
}

func extrasOf(w port.WageSummary) wageExtras {
	var x wageExtras
	if w.MismatchChecked {
		x.Mismatch, x.Restated = nonZeroDec(w.Mismatch), nonZeroDec(w.Restated)
	}
	if w.Uncovered.IsPositive() {
		before := w.UncoveredBefore
		x.Uncovered, x.UncoveredBefore = nonZeroDec(w.Uncovered), &before
	}
	return x
}

// nonZeroDec is d, or nil when it is zero (a line not printed).
func nonZeroDec(d decimal.Decimal) *decimal.Decimal {
	if d.IsZero() {
		return nil
	}
	return &d
}

// difference is what arrived less what the payslip says, when both are known.
func difference(m port.SalaryMatch) *decimal.Decimal {
	if m.Expected == nil || m.Received == nil {
		return nil
	}
	d := m.Received.Sub(*m.Expected)
	return &d
}
