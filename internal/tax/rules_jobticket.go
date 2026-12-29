package tax

import (
	"strconv"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- R017: employer commuting payments reduce the Entfernungspauschale (roadmap T02) ---
//
// LStB line 17 (steuerfrei, §3 Nr. 15 EStG: Jobticket, Deutschlandticket) and line 18 (pauschal mit
// 15 % besteuert, §40 Abs. 2 S. 2 Nr. 1) are both subtracted from the Entfernungspauschale (§40
// Abs. 2 S. 3; §3 Nr. 15 S. 3). A Jobticket the employer taxed at 25 % instead (§40 Abs. 2 S. 2 Nr. 2)
// is not on the certificate and reduces nothing.

var (
	srcEStG3Nr15  = Source{"§3 Nr. 15 EStG (steuerfreie Fahrtkostenzuschüsse, Jobticket)", "https://www.gesetze-im-internet.de/estg/__3.html", true}
	srcEStG40Abs2 = Source{"§40 Abs. 2 S. 2, 3 EStG (Pauschalierung 15 % / 25 %)", "https://www.gesetze-im-internet.de/estg/__40.html", true}
)

// EmployerCommute is what the employer paid towards the commute that reduces the
// Entfernungspauschale: LStB lines 17 and 18.
func (pi PersonInput) EmployerCommute() decimal.Decimal {
	return pi.TaxFreeCommute.Add(pi.FlatTaxedCommute)
}

func ruleEmployerCommute(c *RuleContext) []Draft {
	var out []Draft
	for i, pi := range c.Input.Persons {
		paid := pi.EmployerCommute()
		if !paid.IsPositive() {
			continue
		}
		p := c.Persons[i]
		var vis []scope.Visibility
		for _, w := range c.Facts.Wages {
			if w.UserID == pi.UserID && (w.TaxFreeCommute.IsPositive() || w.FlatTaxedCommute.IsPositive()) {
				vis = append(vis, w.Visibility)
			}
		}
		params := map[string]string{"person": p.DisplayName, "amount_eur": money(paid),
			"tax_free_eur": money(pi.TaxFreeCommute), "flat_eur": money(pi.FlatTaxedCommute)}
		d := Draft{Key: pi.UserID.String(), Severity: SevInfo, Form: FormN, Person: uid(pi.UserID), Params: params,
			Cites: []Citation{lawCite(srcEStG3Nr15), lawCite(srcEStG40Abs2), lawCite(srcEStG9)}}
		if pi.OfficeDays == 0 || !pi.CommuteKm.IsPositive() {
			d.Variant = "no_days"
			d.Private = private(vis...)
			out = append(out, d)
			continue
		}
		// The year's Pauschale after the 4 500 € cap of its public-transport days, or the pass costs
		// where they replaced it (R010.transit, §9 Abs. 2 S. 2).
		full := c.Result.Persons[i].Pauschale
		if c.Result.Persons[i].Transit {
			full = pi.TransitCost.Round(2)
		}
		params["full_eur"], params["left_eur"] = money(full), money(c.Result.Persons[i].Entfernung)
		params["days"] = strconv.Itoa(pi.OfficeDays)
		d.Private = private(append(vis, workdayVis(c, pi.UserID)...)...)
		out = append(out, d)
	}
	return out
}

func init() {
	findingTexts["R017"] = texts{
		i18n.RU: text{"{person}: Fahrtkostenzuschuss −{amount_eur} из Entfernungspauschale",
			"Работодатель оплатил дорогу: LStB строка 17 (steuerfrei, §3 Nr. 15, Jobticket) {tax_free_eur} и строка 18 " +
				"(pauschal 15 %, §40 Abs. 2 S. 2 Nr. 1) {flat_eur}. Обе суммы вычитаются из Entfernungspauschale (или из проездных, если они выше): " +
				"{full_eur} за {days} дн. → {left_eur}. Jobticket с Pauschalsteuer 25 % в LStB не попадает и Pauschale не уменьшает."},
		i18n.EN: text{"{person}: employer commuting payments −{amount_eur} from the Entfernungspauschale",
			"The employer paid for the commute: LStB line 17 (tax-free, §3 Nr. 15, Jobticket) {tax_free_eur} and line 18 " +
				"(flat 15 %, §40 Abs. 2 S. 2 Nr. 1) {flat_eur}. Both are subtracted from the Entfernungspauschale (or from the transit passes where higher): " +
				"{full_eur} for {days} days → {left_eur}. A Jobticket taxed at a flat 25 % is not on the LStB and reduces nothing."},
	}
	findingTexts["R017.no_days"] = texts{
		i18n.RU: text{"{person}: Fahrtkostenzuschuss {amount_eur} в LStB",
			"LStB строка 17 {tax_free_eur}, строка 18 {flat_eur}. Они уменьшат Entfernungspauschale, когда будут известны " +
				"дни в офисе и расстояние; без поездок в офис вычитать не из чего."},
		i18n.EN: text{"{person}: employer commuting payments of {amount_eur} on the LStB",
			"LStB line 17 {tax_free_eur}, line 18 {flat_eur}. They will reduce the Entfernungspauschale once the office " +
				"days and the distance are known; without office trips there is nothing to reduce."},
	}
}
