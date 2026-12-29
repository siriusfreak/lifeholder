package tax

import (
	"github.com/shopspring/decimal"
)

var (
	tenThousand = decimal.NewFromInt(10000)
	hundred     = decimal.NewFromInt(100)
	d1400       = decimal.NewFromInt(1400)
	d2397       = decimal.NewFromInt(2397)
	rate42      = dec("0.42")
	rate45      = dec("0.45")
	soliRate    = dec("0.055")
	soliMilder  = dec("0.119")
	two         = decimal.NewFromInt(2)
)

// Income tax per §32a Abs. 1 EStG (Grundtarif): zvE is rounded down to whole euros first, the
// result is rounded down to whole euros. Negative zvE is taxed as 0.
func (t Tariff) Tax(zvE decimal.Decimal) decimal.Decimal {
	x := zvE.Floor()
	if !x.IsPositive() {
		return decimal.Zero
	}
	xi := x.IntPart()
	var r decimal.Decimal
	switch {
	case xi <= t.Grundfreibetrag:
		return decimal.Zero
	case xi <= t.Zone2End:
		y := x.Sub(decimal.NewFromInt(t.Grundfreibetrag)).Div(tenThousand)
		r = t.A2.Mul(y).Add(d1400).Mul(y)
	case xi <= t.Zone3End:
		z := x.Sub(decimal.NewFromInt(t.Zone2End)).Div(tenThousand)
		r = t.A3.Mul(z).Add(d2397).Mul(z).Add(t.C3)
	case xi <= t.Zone4End:
		r = rate42.Mul(x).Sub(t.S4)
	default:
		r = rate45.Mul(x).Sub(t.S5)
	}
	return r.Floor()
}

// Splitting per §32a Abs. 5 EStG: twice the tax on half the (whole-euro) zvE.
func (t Tariff) Splitting(zvE decimal.Decimal) decimal.Decimal {
	half := zvE.Floor().Div(two).Floor()
	return t.Tax(half).Mul(two)
}

// Soli is the solidarity surcharge on an income tax amount (§3, §4 SolZG): nothing up to the
// Freigrenze (doubled for splitting), then at most 11.9 % of the excess and at most 5.5 % of the
// tax, cents truncated. Children's allowances (§3 Abs. 2a) are not modelled: the household has none
// on file.
func Soli(est, freigrenze decimal.Decimal) decimal.Decimal {
	if est.LessThanOrEqual(freigrenze) {
		return decimal.Zero
	}
	full := est.Mul(soliRate)
	milder := est.Sub(freigrenze).Mul(soliMilder)
	return decimal.Min(full, milder).Truncate(2)
}

// ChurchRate is the Kirchensteuer rate of a Bundesland: 8 % in Bavaria and Baden-Württemberg, 9 %
// elsewhere. An unknown state counts as 9 %, the more common (and higher) rate.
func ChurchRate(state string) decimal.Decimal {
	if state == "BY" || state == "BW" {
		return dec("0.08")
	}
	return dec("0.09")
}

// MarginalRate is the tax on the next 100 euros of zvE divided by 100, for the tariff or splitting
// (joint) — what one more euro of deduction is worth before Soli and church tax.
func (t Tariff) MarginalRate(zvE decimal.Decimal, joint bool) decimal.Decimal {
	f := t.Tax
	if joint {
		f = t.Splitting
	}
	return f(zvE.Add(hundred)).Sub(f(zvE)).Div(hundred).Round(4)
}
