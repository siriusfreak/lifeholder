package tax

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// R133 — RSU cost basis (Anlage KAP). Shares an employer grants (RSU) are taxed as wage at vest;
// the value taxed, the tax-free §3 Nr. 39 part included, is their Anschaffungskosten for a later
// sale (§20 Abs. 4 S. 1 EStG; BMF-Schreiben Vermögensbeteiligungen). Per vesting tranche of the
// year (a payslip's share benefit, matched by invest to the person's depot records) it flags:
//
//	basis_mismatch  a lot's cost per share differs from the value per share at vest by more than 2 %
//	                (an EquatePlus vest imported against its payslip carries the payslip's value and
//	                never does; one booked at the plan's price without a payslip may)
//	taxable_only    a lot's cost is only the taxed part: the §3 Nr. 39 part is missing from the basis
//	sell_to_cover   shares were evidently sold at vest to pay the tax (the payslip's sell-to-cover
//	                credit, fewer shares in the depots than vested, or a wage tax above the month's
//	                cash wage next to a positive payout) but no sale is in the data: a sale abroad
//	                without German withholding must be declared (§32d Abs. 3 EStG, Anlage KAP).
//	                The shares expected are the value over the market value per share at vest (the
//	                plan's confirmation, a price mark, the delivered shares' lots, else the payslip's
//	                delivered value over the shares held); an unknown count says so instead of «0».
//	                Shares the plan withheld instead of selling (net settlement) are no sale: the
//	                employee never acquired them, only the delivered shares carry a cost basis.
//	transfer_value  a depot transfer of the employer's shares carries the market value at transfer
//	                as cost instead of the value at vest
//
// Pure over Facts.RSU (invest/port.EquityBasis, loaded by Evaluate); private facts stay private.

func rsuRules() []Rule { return []Rule{{"R133", ruleRSUBasis}} }

// rsuRuleVariants lists every variant R133 produces (TestTextsComplete).
var rsuRuleVariants = map[string][]string{
	"R133": {"basis_mismatch", "taxable_only", "sell_to_cover", "transfer_value"},
}

// EquityBasisSource reads the RSU tranches of a year (invest/port.EquityBasisReader).
type EquityBasisSource interface {
	EquityBasis(ctx context.Context, s scope.Scope, year int) (investport.EquityBasis, error)
}

// WithEquityBasis wires invest's RSU tranches for R133 (late: invest is built before payroll is
// wired into it).
func (s *Service) WithEquityBasis(src EquityBasisSource) *Service {
	s.equityBasis = src
	return s
}

// rsuFacts reads the RSU tranches of year; a failing source is logged and left out (R133 then
// says nothing rather than claim all is well).
func (s *Service) rsuFacts(ctx context.Context, sc scope.Scope, year int) *investport.EquityBasis {
	if s.equityBasis == nil {
		return nil
	}
	b, err := s.equityBasis.EquityBasis(ctx, sc, year)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "tax: equity basis failed", "error", err)
		}
		return nil
	}
	return &b
}

// rsuShares renders a share count (up to 4 decimals, no trailing zeros).
func rsuShares(d decimal.Decimal) string { return d.Round(4).String() }

// relDiff is |a/b − 1|.
func relDiff(a, b decimal.Decimal) decimal.Decimal {
	if !b.IsPositive() {
		return decimal.Zero
	}
	return a.Div(b).Sub(decimal.NewFromInt(1)).Abs()
}

func ruleRSUBasis(c *RuleContext) []Draft {
	f := c.Facts.RSU
	rp, ok := RSUParamsFor(c.Year.Year)
	if f == nil || !f.Available || !ok {
		return nil
	}
	var out []Draft
	for _, t := range f.Tranches {
		if t.Period.Year() != c.Year.Year {
			continue
		}
		p, ok := c.Person(t.PersonID)
		if !ok {
			continue
		}
		out = append(out, rsuTranche(t, p, rp)...)
	}
	for _, tr := range f.Transfers {
		if tr.Date.Year() != c.Year.Year {
			continue
		}
		p, ok := c.Person(tr.PersonID)
		if !ok {
			continue
		}
		if d, ok := rsuTransfer(tr, p, rp); ok {
			out = append(out, d)
		}
	}
	return out
}

func rsuCites(rp RSUParams, extra ...Citation) []Citation {
	return append([]Citation{lawCite(srcEStG20A4), lawCite(srcEStG3Nr39), lawCite(srcBMFMAKB),
		paramCite("§3 Nr. 39 Freibetrag", rp.TaxFreeMax), paramCite("Toleranz", rp.BasisTolerance)}, extra...)
}

// rsuTranche checks one vesting tranche.
func rsuTranche(t investport.VestTranche, p Person, rp RSUParams) []Draft {
	value := t.Value
	free := decimal.Zero
	if t.TaxFree != nil {
		free = decimal.Min(*t.TaxFree, value)
	}
	var perShare *decimal.Decimal // the taxed value per vested share
	var shares *decimal.Decimal
	// exact: perShare is the payslip's value over the plan's confirmed shares; otherwise it is only
	// a price mark near the vest and gets the wider MarkTolerance (and no taxed-part test per share).
	exact := false
	tol := rp.BasisTolerance.Value
	switch {
	case t.Record != nil && t.Record.Shares.IsPositive():
		ps := value.Div(t.Record.Shares)
		perShare, shares, exact = &ps, &t.Record.Shares, true
	case t.MarketPrice != nil && t.MarketPrice.IsPositive():
		perShare, tol = t.MarketPrice, rp.MarkTolerance.Value
	}
	base := map[string]string{"person": p.DisplayName, "employer": employerName(t.Employer), "month": t.Period.Format("01/2006"),
		"isin": t.ISIN, "name": firstText(t.Name, t.ISIN, "—"), "value_eur": eurs(value), "free_eur": eurs(free)}
	params := func(kv ...string) map[string]string {
		m := make(map[string]string, len(base)+len(kv)/2)
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	evid := []Citation{evidenceCite("payslip", t.PayslipID, "Gehaltsabrechnung "+t.Period.Format("01/2006"))}
	key := t.PayslipID.String()
	draft := func(variant string, ps map[string]string, cites ...Citation) Draft {
		return Draft{Key: key + "|" + variant, Variant: variant, Severity: SevWarn, Form: FormKAP, Person: uid(t.PersonID),
			Private: private(t.Visibility), Params: ps, Cites: rsuCites(rp, append(evid, cites...)...)}
	}
	var out []Draft

	// (a) and (b): every lot of known cost against the value per share at vest.
	var worst *investport.BasisLot
	worstDiff := decimal.Zero
	var taxable *investport.BasisLot
	sumCost, sumQty := decimal.Zero, decimal.Zero
	for i, l := range t.Lots {
		if l.CostEUR == nil || !l.Quantity.IsPositive() || l.Kind == investport.LotBuy {
			continue
		}
		if l.Kind != investport.LotVest {
			sumCost, sumQty = sumCost.Add(*l.CostEUR), sumQty.Add(l.Quantity)
		}
		if perShare == nil {
			continue
		}
		lps := l.CostEUR.Div(l.Quantity)
		if exact && free.IsPositive() && value.IsPositive() {
			// The cost of the taxed part only: value per share × (value − free) / value. Any cost
			// within a quarter of the free part's share of it is that, not a rounding of the full value.
			taxedPS := perShare.Mul(value.Sub(free)).Div(value)
			if lps.Sub(taxedPS).Abs().LessThanOrEqual(perShare.Mul(free).Div(value).Div(decimal.NewFromInt(4))) {
				if taxable == nil {
					taxable = &t.Lots[i]
				}
				continue
			}
		}
		if d := relDiff(lps, *perShare); d.GreaterThan(tol) && d.GreaterThan(worstDiff) {
			worst, worstDiff = &t.Lots[i], d
		}
	}
	// Without the plan's share count, the lots' total against the value (the delivered value after a
	// sell-to-cover): a total that is the taxed part only.
	if taxable == nil && !exact && free.IsPositive() && sumCost.IsPositive() {
		tol := decimal.Max(decimal.NewFromInt(1), value.Mul(decimal.RequireFromString("0.001")))
		for _, want := range []decimal.Decimal{value.Sub(free), value.Sub(free).Sub(ptrOr(t.SoldToCover))} {
			if sumCost.Sub(want).Abs().LessThanOrEqual(tol) {
				taxable = &investport.BasisLot{Kind: investport.LotTransfer, Quantity: sumQty, CostEUR: &sumCost}
				break
			}
		}
	}
	if taxable != nil {
		missing := free
		if shares != nil && shares.IsPositive() {
			missing = free.Mul(taxable.Quantity).Div(*shares)
		}
		ps := params("lot_eur", eurs(*taxable.CostEUR), "shares", rsuShares(taxable.Quantity), "missing_eur", eurs(missing),
			"taxable_eur", eurs(value.Sub(free)), "account", firstText(taxable.Account, taxable.Broker, "—"))
		var cites []Citation
		if taxable.EventID != uuid.Nil {
			cites = append(cites, evidenceCite("broker_event", taxable.EventID, firstText(taxable.Account, taxable.Broker)))
		}
		out = append(out, draft("taxable_only", ps, cites...))
	}
	if worst != nil {
		lps := worst.CostEUR.Div(worst.Quantity)
		ps := params("lot_ps", eurs(lps), "ref_ps", eurs(*perShare), "diff", pct(worstDiff), "shares", rsuShares(worst.Quantity),
			"acquired", worst.Acquired.Format("02.01.2006"), "account", firstText(worst.Account, worst.Broker, "—"),
			"tolerance", pct(tol))
		out = append(out, draft("basis_mismatch", ps, evidenceCite("broker_event", worst.EventID, firstText(worst.Account, worst.Broker))))
	}

	// (c) sell-to-cover without a sale in the data. Shares the plan withheld instead of selling
	// them (net settlement) need no sale: only the delivered shares were acquired.
	if len(t.Sales) == 0 && value.IsPositive() && !t.NetSettled.IsPositive() {
		if d, ok := rsuSellToCover(t, rp, params); ok {
			out = append(out, draft("sell_to_cover", d, lawCite(srcEStG32dA3), lawCite(srcEStG20A2)))
		}
	}
	return out
}

// Sources of the market value per share at vest R133's sell-to-cover check divides the value by.
const (
	fmvPlan    = "plan"    // the plan's vest confirmation
	fmvMark    = "mark"    // a price mark near the vest
	fmvLots    = "lots"    // the cost per share of the delivered shares' lots (vest or transfer lots)
	fmvPayslip = "payslip" // the payslip's delivered value (value − sell to cover) over the shares held
)

// trancheFMV is the market value per share at vest and where it comes from (nil: unknown). held
// is the shares the depots hold of the tranche.
func trancheFMV(t investport.VestTranche, held decimal.Decimal) (*decimal.Decimal, string) {
	if t.Record != nil && t.Record.PriceEUR.IsPositive() {
		return &t.Record.PriceEUR, fmvPlan
	}
	if t.MarketPrice != nil && t.MarketPrice.IsPositive() {
		return t.MarketPrice, fmvMark
	}
	// The delivered shares' acquisition lots carry the value at vest per share (the owner's entry
	// from the release confirmation or the payslip); a transfer booked at the broker's cost does
	// not (it may be the market value at transfer, R133 (d)), nor does a purchase.
	cost, qty := decimal.Zero, decimal.Zero
	for _, l := range t.Lots {
		if (l.Kind == investport.LotVest || l.Kind == investport.LotTransfer) && l.CostEUR != nil && l.CostEUR.IsPositive() &&
			l.Quantity.IsPositive() {
			cost, qty = cost.Add(*l.CostEUR), qty.Add(l.Quantity)
		}
	}
	if qty.IsPositive() {
		ps := cost.Div(qty).Round(6)
		return &ps, fmvLots
	}
	if sold := ptrOr(t.SoldToCover); sold.IsPositive() && held.IsPositive() && t.Value.GreaterThan(sold) {
		ps := t.Value.Sub(sold).Div(held).Round(6)
		return &ps, fmvPayslip
	}
	return nil, ""
}

// rsuSellToCover is the sell-to-cover finding's params when the tranche shows shares sold at vest.
func rsuSellToCover(t investport.VestTranche, rp RSUParams, params func(kv ...string) map[string]string) (map[string]string, bool) {
	value := t.Value
	held := decimal.Zero
	heldKnown := false // a depot record of the delivered shares exists
	if t.Record != nil {
		held, heldKnown = t.Record.Shares, true
	} else {
		for _, l := range t.Lots {
			if l.Kind == investport.LotTransfer || l.Kind == investport.LotBroker {
				held, heldKnown = held.Add(l.Quantity), true
			}
		}
	}
	fmv, fmvSrc := trancheFMV(t, held)
	expected := decimal.Zero
	if fmv != nil {
		expected = value.Div(*fmv).Round(0)
	}
	gap := expected.Sub(held)
	// The month's wage tax above its cash wage (gross less the share benefit) with money still
	// paid out: the tax cannot have come from the cash wage, a sale credited it. Withheld covers
	// the whole month's wage, so a plain share of the benefit would fire on every vest.
	cash := t.Gross.Sub(value)
	if cash.IsNegative() {
		cash = t.Gross // a print whose gross leaves the share benefit out
	}
	gapTol := rp.BasisTolerance.Value
	if fmvSrc != fmvPlan {
		gapTol = rp.MarkTolerance.Value // expected comes from a price mark or lot near the vest
	}
	reason := ""
	switch {
	case t.SoldToCover != nil && t.SoldToCover.IsPositive():
		reason = "payslip"
	case held.IsPositive() && expected.IsPositive() && fmvSrc != fmvPayslip &&
		gap.GreaterThanOrEqual(decimal.Max(decimal.NewFromInt(1), expected.Mul(gapTol))):
		reason = "shares"
	case t.Payout != nil && t.Payout.IsPositive() && t.Gross.IsPositive() && t.Withheld.GreaterThan(cash):
		reason = "tax"
	}
	if reason == "" {
		return nil, false
	}
	sold := ptrOr(t.SoldToCover)
	if !sold.IsPositive() && gap.IsPositive() && fmv != nil {
		sold = gap.Mul(*fmv)
	}
	if !sold.IsPositive() {
		sold = t.Withheld
	}
	// What the data tells about the shares, for the text: both counts, one of them, or neither.
	shares := "none"
	switch {
	case expected.IsPositive() && heldKnown:
		shares = "both"
	case expected.IsPositive():
		shares = "expected"
	case heldKnown:
		shares = "held"
	}
	exp, fmvEUR := "—", "—"
	if expected.IsPositive() {
		exp = rsuShares(expected)
	}
	if fmv != nil {
		fmvEUR = eurs(*fmv)
	}
	security := "unknown"
	if t.ISIN != "" {
		security = "known"
	}
	return params("reason", reason, "sold_eur", eurs(sold), "withheld_eur", eurs(t.Withheld),
		"shares_expected", exp, "shares_held", rsuShares(held), "stc_shares", shares, "stc_why", reason,
		"fmv_ps", fmvEUR, "fmv_source", fmvSrc, "stc_security", security), true
}

// rsuTransfer checks one depot transfer booked at the receiving broker's value.
func rsuTransfer(tr investport.EquityTransfer, p Person, rp RSUParams) (Draft, bool) {
	if !tr.Quantity.IsPositive() || !tr.CostEUR.IsPositive() {
		return Draft{}, false
	}
	cps := tr.CostEUR.Div(tr.Quantity)
	var known []decimal.Decimal
	for _, v := range tr.Vests {
		if v.PriceEUR != nil && v.PriceEUR.IsPositive() {
			known = append(known, *v.PriceEUR)
		}
	}
	tol := rp.BasisTolerance.Value
	if slices.ContainsFunc(known, func(vp decimal.Decimal) bool { return relDiff(cps, vp).LessThanOrEqual(tol) }) {
		return Draft{}, false // the broker's cost is a vest's value: fine
	}
	one := decimal.NewFromInt(1)
	if len(known) > 1 {
		// Shares of several vests at their average cost lie between the lowest and highest value.
		lo, hi := slices.MinFunc(known, decimal.Decimal.Cmp), slices.MaxFunc(known, decimal.Decimal.Cmp)
		if !cps.LessThan(lo.Mul(one.Sub(tol))) && !cps.GreaterThan(hi.Mul(one.Add(tol))) {
			return Draft{}, false
		}
	}
	// The finding says «booked at market value»: with a price mark it must be that; without one,
	// only a cost no vest value explains.
	if tr.MarketPrice != nil {
		if relDiff(cps, *tr.MarketPrice).GreaterThan(tol) {
			return Draft{}, false
		}
	} else if len(known) == 0 {
		return Draft{}, false
	}
	var vps []string
	for _, vp := range known {
		vps = append(vps, eurs(vp))
	}
	market := "—"
	if tr.MarketPrice != nil {
		market = eurs(*tr.MarketPrice)
	}
	months := make([]string, 0, len(tr.Vests))
	for _, v := range tr.Vests {
		months = append(months, v.Period.Format("01/2006"))
	}
	ps := map[string]string{"person": p.DisplayName, "isin": tr.ISIN, "name": firstText(tr.Name, tr.ISIN, "—"),
		"account": firstText(tr.Account, tr.Broker, "—"), "date": tr.Date.Format("02.01.2006"), "shares": rsuShares(tr.Quantity),
		"cost_eur": eurs(tr.CostEUR), "cost_ps": eurs(cps), "market_ps": market, "vest_ps": firstText(strings.Join(vps, ", "), "—"),
		"vests": strings.Join(months, ", ")}
	return Draft{Key: tr.EventID.String() + "|transfer_value", Variant: "transfer_value", Severity: SevWarn, Form: FormKAP,
		Person: uid(tr.PersonID), Private: private(tr.Visibility), Params: ps,
		Cites: rsuCites(rp, evidenceCite("broker_event", tr.EventID, firstText(tr.Account, tr.Broker)))}, true
}

func ptrOr(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

func firstText(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
