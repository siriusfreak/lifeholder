package payroll

import (
	"context"
	"slices"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// KVContributions implements port.KVContributions: the caller's own canonical payslips of the year
// that print a KV contribution. A supplement (Sonderabrechnung) and a payslip under review (not
// fixed by the owner) say nothing reliable about the month's rate and are left out.
func (s *Service) KVContributions(ctx context.Context, sc scope.Scope, year int) ([]port.KVContribution, error) {
	slips, err := s.Payslips(ctx, sc, year, ListMine)
	if err != nil {
		return nil, err
	}
	return kvContributions(slips, sc), nil
}

func kvContributions(slips []Payslip, sc scope.Scope) []port.KVContribution {
	var out []port.KVContribution
	for _, p := range slips {
		if p.OwnerID != sc.UserID || p.Status != SlipCanonical || p.Kind == PayslipSupplement ||
			p.Review != "" && p.Parser != ParserManual || p.KV == nil || !p.KV.IsPositive() {
			continue
		}
		out = append(out, port.KVContribution{PayslipID: p.ID, DocumentID: p.DocumentID, Employer: p.Employer,
			Period: p.Period, Gross: p.Gross, TaxableGross: orZero(p.TaxGross), OneOff: orZero(p.OneOff),
			Figures: slipOf(p.PayslipData).Figures, KV: *p.KV, TaxGross: orZero(p.TaxGross), BAV: orZero(p.BAV),
			RV: orZero(p.RV), AV: orZero(p.AV)})
	}
	slices.SortStableFunc(out, func(a, b port.KVContribution) int { return a.Period.Compare(b.Period) })
	return out
}

func orZero(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

var _ port.KVContributions = (*Service)(nil)
