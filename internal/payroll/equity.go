package payroll

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Employer shares on payslips (roadmap T25): an RSU vest or ESPP purchase is a geldwerter Vorteil
// the employer taxes through payroll (DATEV prints it as a Bezüge line «GWV RSU …», usually as a
// net deduction too, so the month shows a huge gross and a small payout). The taxed value is the
// shares' cost basis; invest reads it through port.EquityCompensation.

var _ port.EquityCompensation = (*Service)(nil)

// equityBenefitRe marks a benefit line about employer shares (payslips read before the parser
// kept the geldwerter Vorteil of shares apart as Payslip.Equity; see parse.go's equityRe).
var equityBenefitRe = regexp.MustCompile(`(?i)\brsu\b|restricted\s+stock|\bespp\b|aktie|\bshares?\b|equity|stock\s*(award|option|unit|purchase)|\bvest`)

// equityPurchaseRe marks a line about shares the employee bought at a discount (ESPP,
// Mitarbeiteraktien): there the benefit is the discount only. equityRSURe marks granted units.
var (
	equityPurchaseRe = regexp.MustCompile(`(?i)\bespp\b|stock\s*purchase|mitarbeiteraktie|aktienkauf|share\s+purchase`)
	equityRSURe      = regexp.MustCompile(`(?i)\brsu\b|restricted\s+stock|stock\s*(award|unit)|\bvest`)
)

// equityKind classifies a benefit line (see port.EquityVest.Kind).
func equityKind(label string) string {
	switch {
	case equityRSURe.MatchString(label):
		return port.EquityRSU
	case equityPurchaseRe.MatchString(label):
		return port.EquityPurchase
	}
	return ""
}

// mergeEquityKind combines the kinds of a month's share lines: an RSU line decides (its value
// dwarfs an ESPP discount, and the Aktien-Freibetrag line of either kind says nothing).
func mergeEquityKind(have, line string) string {
	if have == port.EquityRSU || line == "" {
		return have
	}
	return line
}

// equitySoldOf is the sell-to-cover amount stored with a payslip: only next to a share value and
// below it (a misread line is dropped rather than shrinking the delivered value to nothing).
func equitySoldOf(p PayslipData) *decimal.Decimal {
	if p.Equity == nil || p.EquitySold == nil || !p.EquitySold.IsPositive() || !p.EquitySold.LessThan(*p.Equity) {
		return nil
	}
	v := p.EquitySold.Round(2)
	return &v
}

// equityFreeOf is the tax-free part stored with a payslip: only next to a share value and not above
// it.
func equityFreeOf(p PayslipData) *decimal.Decimal {
	if p.Equity == nil || p.EquityFree == nil || !p.EquityFree.IsPositive() || p.EquityFree.GreaterThan(*p.Equity) {
		return nil
	}
	v := p.EquityFree.Round(2)
	return &v
}

func validEquityKind(k string) bool { return k == port.EquityRSU || k == port.EquityPurchase }

// equityKindOf is the kind stored with a payslip: none without an Equity amount.
func equityKindOf(p PayslipData) string {
	if p.Equity == nil || !validEquityKind(p.EquityKind) {
		return ""
	}
	return p.EquityKind
}

// Inference thresholds for months without a share line: a gross wage at least equityGrossFactor
// times the person's median while less than equityPayoutShare of it was paid out.
var (
	equityGrossFactor = decimal.NewFromInt(3)
	equityPayoutShare = decimal.RequireFromString("0.35")
)

// maxEquityYears bounds the range one call reads.
const maxEquityYears = 10

// EquityVests implements port.EquityCompensation.
func (s *Service) EquityVests(ctx context.Context, sc scope.Scope, from, to time.Time) ([]port.EquityVest, error) {
	if from.IsZero() || to.IsZero() || to.Before(from) || to.Year()-from.Year() > maxEquityYears || from.Year() < 2000 {
		return nil, fmt.Errorf("%w: range", ErrInvalid)
	}
	var slips []Payslip
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for y := from.Year(); y <= to.Year(); y++ {
			ps, err := listPayslips(ctx, tx, y, ListAll)
			if err != nil {
				return err
			}
			slips = append(slips, resolvePayslips(ps)...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	lo := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC)
	var out []port.EquityVest
	for _, v := range equityVests(slips) {
		if !v.Period.Before(lo) && !v.Period.After(to) {
			out = append(out, v)
		}
	}
	return out, nil
}

// equityVests finds the vests in slips (pure; see port.EquityVest), resolved (resolvePayslips).
// Payslips of one person and month are read together: a month is often stored twice (DATEV parse
// and LLM extraction), and the share line may be on only one of them. A payslip a correction or a
// later one replaced, and one under review (it feeds no tax until the owner fixes or confirms it),
// feed neither a vest nor the usual gross.
func equityVests(all []Payslip) []port.EquityVest {
	slips := slices.DeleteFunc(slices.Clone(all), func(p Payslip) bool { return p.Status == SlipReplaced || p.Review != "" })
	type key struct {
		person uuid.UUID
		period time.Time
	}
	groups := map[key][]Payslip{}
	var keys []key
	gross := map[uuid.UUID][]decimal.Decimal{}
	for _, p := range slips {
		k := key{p.OwnerID, p.Period}
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], p)
		gross[p.OwnerID] = append(gross[p.OwnerID], p.Gross)
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := a.period.Compare(b.period); c != 0 {
			return c
		}
		return strings.Compare(a.person.String(), b.person.String())
	})
	var out []port.EquityVest
	for _, k := range keys {
		g := groups[k]
		employer := groupEmployer(g)
		ids := make([]uuid.UUID, 0, len(g))
		for _, p := range g {
			ids = append(ids, p.ID)
		}
		explicit := map[string]bool{}
		var found []port.EquityVest
		for _, p := range g {
			for _, b := range p.Benefits {
				if !equityBenefitRe.MatchString(b.Label) || !b.Amount.IsPositive() {
					continue
				}
				id := b.Amount.StringFixed(2)
				if explicit[id] {
					continue
				}
				explicit[id] = true
				v := vestOf(p, employer, cleanLabel(b.Label), b.Amount, false)
				v.Kind = equityKind(b.Label)
				found = append(found, v)
			}
		}
		if len(found) == 0 {
			// The parser's own total of the month's share lines (Payslip.Equity, classified by
			// EquityKind); the same amount on two copies of the month is one vest.
			for _, p := range g {
				if p.Equity == nil || !p.Equity.IsPositive() || explicit[p.Equity.StringFixed(2)] {
					continue
				}
				explicit[p.Equity.StringFixed(2)] = true
				v := vestOf(p, employer, "", *p.Equity, false)
				v.Kind = p.EquityKind
				found = append(found, v)
			}
		}
		if len(found) == 0 {
			median := medianOf(gross[k.person])
			seen := map[string]bool{}
			for _, p := range g {
				amount, ok := inferredVest(p, median)
				if !ok || seen[amount.StringFixed(2)] {
					continue
				}
				seen[amount.StringFixed(2)] = true
				found = append(found, vestOf(p, employer, "", amount, true))
			}
		}
		for i := range found {
			found[i].PayslipIDs = slices.Clone(ids)
		}
		if len(found) == 1 && !found[0].Inferred {
			// The month's sell-to-cover and tax-free part (on any copy: the LLM reading has neither)
			// belong to its one vest; with several vests in a month they cannot be split.
			for _, p := range g {
				if s := equitySoldOf(p.PayslipData); s != nil && s.LessThan(found[0].Amount) {
					found[0].SoldToCover = s
					break
				}
			}
			for _, p := range g {
				if f := equityFreeOf(p.PayslipData); f != nil && f.LessThan(found[0].Amount) {
					found[0].TaxFree = f
					break
				}
			}
		}
		out = append(out, found...)
	}
	return out
}

func vestOf(p Payslip, employer, label string, amount decimal.Decimal, inferred bool) port.EquityVest {
	v := port.EquityVest{PersonID: p.OwnerID, PayslipID: p.ID, DocumentID: p.DocumentID, Employer: employer,
		Period: p.Period, Label: label, Amount: amount.Round(2), Inferred: inferred, Visibility: p.Visibility,
		Net: p.Net.Round(2), Payout: p.Payout, Gross: p.Gross.Round(2)}
	for _, t := range []*decimal.Decimal{p.Lohnsteuer, p.Soli, p.Kirchensteuer} {
		if t != nil {
			v.Withheld = v.Withheld.Add(t.Abs())
		}
	}
	v.Withheld = v.Withheld.Round(2)
	return v
}

// inferredVest reads a vest from a month without a share line: gross far above the usual while
// little was paid out (the shares' value was taxed and deducted from the net again). The vest is
// the gross above the usual month. A "payslip" without a positive net is not a wage month at all
// (a Lohnsteuerbescheinigung or annual summary misread as a December payslip carries the year's
// gross with net 0): it never yields a vest.
func inferredVest(p Payslip, median decimal.Decimal) (decimal.Decimal, bool) {
	if !median.IsPositive() || !p.Net.IsPositive() || p.Gross.LessThan(median.Mul(equityGrossFactor)) {
		return decimal.Zero, false
	}
	paid := p.Net
	if p.Payout != nil {
		paid = *p.Payout
	}
	if paid.GreaterThanOrEqual(p.Gross.Mul(equityPayoutShare)) {
		return decimal.Zero, false
	}
	return p.Gross.Sub(median), true
}

// groupEmployer picks the most name-like employer of a month's payslips (a DATEV parse may have
// taken the title line «Abrechnung der Brutto/Netto-Bezüge» for it).
func groupEmployer(g []Payslip) string {
	best := ""
	for _, p := range g {
		e := strings.TrimSpace(p.Employer)
		low := strings.ToLower(e)
		if e == "" || strings.Contains(low, "abrechnung") || strings.Contains(low, "brutto") {
			if best == "" {
				best = e
			}
			continue
		}
		return e
	}
	return best
}

// trailingMarkersRe strips DATEV's column markers after a wage-type label («… S E J»).
var trailingMarkersRe = regexp.MustCompile(`(\s+[A-Z])+$`)

func cleanLabel(l string) string {
	return truncate(strings.TrimSpace(trailingMarkersRe.ReplaceAllString(strings.TrimSpace(l), "")), 100)
}

func medianOf(vs []decimal.Decimal) decimal.Decimal {
	if len(vs) == 0 {
		return decimal.Zero
	}
	s := slices.Clone(vs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1].Add(s[n/2]).Div(decimal.NewFromInt(2))
}
