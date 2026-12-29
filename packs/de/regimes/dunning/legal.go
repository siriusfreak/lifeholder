package dunning

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// The law the checks apply, checked on 2026-11-21 against the official texts (each finding cites
// its source; the UI links them):
//
//   - Verjährung: § 195 BGB three years, starting at the end of the year the claim arose and the
//     creditor knew of it (§ 199 Abs. 1 BGB), at most ten years (§ 199 Abs. 4); the debtor must raise
//     it (§ 214 Abs. 1: a right to refuse, nothing a court applies by itself) and what was paid on a
//     time-barred claim is not paid back (§ 214 Abs. 2); a part payment or any acknowledgement starts
//     the period anew (§ 212 Abs. 1 Nr. 1); a Mahnbescheid served in time stops it (§ 204 Abs. 1 Nr. 3);
//     a title (Vollstreckungsbescheid) runs 30 years (§ 197 Abs. 1 Nr. 3).
//   - Verzug: after a Mahnung following the due day (§ 286 Abs. 1), or without one 30 days after the
//     due day and the invoice — for a consumer only when the invoice said so (§ 286 Abs. 3); the
//     verzugsbegründende Mahnung itself is no damage of the delay, so it is free.
//   - Verzugszinsen: five percentage points above the Basiszinssatz (§ 288 Abs. 1 BGB); the flat 40 €
//     only when the debtor is no consumer (§ 288 Abs. 5 S. 1).
//   - Mahngebühren: no statutory amount; only the actual costs of a reminder after Verzug (postage,
//     paper) — a flat 10 € was too much (LG Erfurt 30.09.2021, 3 O 489/21, a vzbv case); consumer
//     centres put the usual figure at 1–3 € a letter.
//   - Inkassokosten (since 1.10.2021, Gesetz zur Verbesserung des Verbraucherschutzes im Inkassorecht):
//     at most what a lawyer may charge under the RVG (§ 13e Abs. 1 RDG); Geschäftsgebühr Nr. 2300 VV
//     RVG, for an undisputed claim more than 0.9 only when the case was unusually large or difficult,
//     0.5 in a simple case (paid on the first request, as a rule within two weeks), never above 1.3 for
//     Inkasso (Anm. Abs. 2); § 13 Abs. 2 RVG: 31.50 € (30 € before 1.6.2025) for an undisputed claim of
//     up to 50 €; Pauschale Nr. 7002 VV RVG 20 % of the fees, at most 20 €; VAT (Nr. 7008) only when the
//     creditor cannot deduct it (the letter must say so, § 13a Abs. 1 Nr. 6 RDG); a lawyer and an
//     Inkasso for the same claim cost no more than a lawyer alone (§ 13f RDG); the first letter must
//     name the creditor, the claim's ground and contract date, the interest calculation and the costs
//     (§ 13a Abs. 1 RDG).
//   - Court: a Mahnbescheid is answered by Widerspruch within two weeks of service (§ 692 Abs. 1 Nr. 3
//     ZPO; later only until the Vollstreckungsbescheid, § 694 Abs. 1); a Vollstreckungsbescheid stands
//     like a default judgment (§ 700 Abs. 1) — Einspruch within two weeks, a Notfrist (§ 339 Abs. 1 ZPO).

// Source is a citation the UI links (dunninglaw).
type Source = dunninglaw.Source

// Citations used by the findings and the reply letters.
var (
	srcBGB195  = Source{Label: "§ 195 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__195.html"}
	srcBGB199  = Source{Label: "§ 199 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__199.html"}
	srcBGB204  = Source{Label: "§ 204 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__204.html"}
	srcBGB212  = Source{Label: "§ 212 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__212.html"}
	srcBGB214  = Source{Label: "§ 214 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__214.html"}
	srcBGB197  = Source{Label: "§ 197 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__197.html"}
	srcBGB286  = Source{Label: "§ 286 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__286.html"}
	srcBGB288  = Source{Label: "§ 288 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__288.html"}
	srcBGB362  = Source{Label: "§ 362 BGB", URL: "https://www.gesetze-im-internet.de/bgb/__362.html"}
	srcRDG13a  = Source{Label: "§ 13a RDG", URL: "https://www.gesetze-im-internet.de/rdg/__13a.html"}
	srcRDG13e  = Source{Label: "§ 13e RDG", URL: "https://www.gesetze-im-internet.de/rdg/__13e.html"}
	srcRDG13f  = Source{Label: "§ 13f RDG", URL: "https://www.gesetze-im-internet.de/rdg/__13f.html"}
	srcRVG13   = Source{Label: "§ 13 RVG", URL: "https://www.gesetze-im-internet.de/rvg/__13.html"}
	srcRVGVV   = Source{Label: "Nr. 2300, 7002 VV RVG", URL: "https://www.gesetze-im-internet.de/rvg/anlage_1.html"}
	srcZPO692  = Source{Label: "§ 692 ZPO", URL: "https://www.gesetze-im-internet.de/zpo/__692.html"}
	srcZPO694  = Source{Label: "§ 694 ZPO", URL: "https://www.gesetze-im-internet.de/zpo/__694.html"}
	srcZPO700  = Source{Label: "§ 700 ZPO", URL: "https://www.gesetze-im-internet.de/zpo/__700.html"}
	srcZPO339  = Source{Label: "§ 339 ZPO", URL: "https://www.gesetze-im-internet.de/zpo/__339.html"}
	srcBasis   = Source{Label: "Deutsche Bundesbank: Basiszinssatz", URL: "https://www.bundesbank.de/de/bundesbank/organisation/agb-und-regelungen/basiszinssatz-607820"}
	srcErfurt  = Source{Label: "vzbv: LG Erfurt 3 O 489/21 (10 € Mahngebühr unzulässig)", URL: "https://www.vzbv.de/urteile/ticketportal-darf-pauschal-keine-10-euro-mahngebuehr-fordern"}
	srcVzbv    = Source{Label: "vzbv: Beschwerden über Inkasso nehmen deutlich zu (01.10.2026)", URL: "https://www.vzbv.de/meldungen/beschwerden-ueber-inkasso-nehmen-deutlich-zu"}
	srcVzCheck = Source{Label: "Verbraucherzentrale: Inkasso-Check", URL: "https://www.verbraucherzentrale.de/inkasso-check-start"}
	srcVzMahn  = Source{Label: "Verbraucherzentrale: Gerichtliches Mahnverfahren", URL: "https://www.verbraucherzentrale.de/mahnverfahren"}
	srcAO228   = Source{Label: "§ 228 AO", URL: "https://www.gesetze-im-internet.de/ao_1977/__228.html"}
)

// ---- Verjährung ----

// limitationEnd is the last day of the regular period for a claim that arose on day: 31.12. of the
// third year after its year (§§ 195, 199 Abs. 1 BGB; the creditor knew the debtor from the start).
func limitationEnd(claim time.Time) time.Time {
	return time.Date(claim.Year()+3, 12, 31, 0, 0, 0, 0, time.UTC)
}

// ---- Basiszinssatz (§ 247 BGB, published by the Bundesbank) ----

type rateFrom struct {
	from time.Time
	rate decimal.Decimal
}

func d(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }

// basisRates since 2023 (Bundesbank, checked 2026-11-21); each January and July gets a row.
var basisRates = []rateFrom{
	{d(2023, 1, 1), decimal.RequireFromString("1.62")},
	{d(2023, 7, 1), decimal.RequireFromString("3.12")},
	{d(2024, 1, 1), decimal.RequireFromString("3.62")},
	{d(2024, 7, 1), decimal.RequireFromString("3.37")},
	{d(2025, 1, 1), decimal.RequireFromString("2.27")},
	{d(2025, 7, 1), decimal.RequireFromString("1.27")},
	{d(2026, 1, 1), decimal.RequireFromString("1.27")},
	{d(2026, 7, 1), decimal.RequireFromString("1.52")},
}

// basisRate is the Basiszinssatz on day (false before the table starts).
func basisRate(day time.Time) (decimal.Decimal, bool) {
	var out decimal.Decimal
	ok := false
	for _, r := range basisRates {
		if !day.Before(r.from) {
			out, ok = r.rate, true
		}
	}
	return out, ok
}

// maxConsumerRate is the Verzugszins a consumer owes on day: Basiszinssatz + 5 points.
func maxConsumerRate(day time.Time) (decimal.Decimal, bool) {
	b, ok := basisRate(day)
	return b.Add(decimal.NewFromInt(5)), ok
}

// ---- RVG (§ 13 and Anlage 2) ----

type band struct {
	upTo, step, add decimal.Decimal // up to this value, per started step, add
}

type rvgTable struct {
	from  time.Time
	base  decimal.Decimal // value up to 500 €
	small decimal.Decimal // § 13 Abs. 2: undisputed Inkasso claim up to 50 € (zero: no such rule yet)
	bands []band
	label string
}

func b(upTo, step int64, add string) band {
	return band{decimal.NewFromInt(upTo), decimal.NewFromInt(step), decimal.RequireFromString(add)}
}

// rvgTables: KostRÄG 2021 (from 1.1.2021; § 13 Abs. 2 from 1.10.2021) and KostBRÄG 2025 (from
// 1.6.2025, BGBl. 2025 I Nr. 109), newest last. Values above 500 000 € are not needed here.
var rvgTables = []rvgTable{
	{from: d(2021, 1, 1), base: decimal.RequireFromString("49"), small: decimal.Zero, label: "RVG 2021",
		bands: []band{b(2000, 500, "39"), b(10000, 1000, "56"), b(25000, 3000, "52"), b(50000, 5000, "81"),
			b(200000, 15000, "94"), b(500000, 30000, "132")}},
	{from: d(2021, 10, 1), base: decimal.RequireFromString("49"), small: decimal.RequireFromString("30"), label: "RVG 2021",
		bands: []band{b(2000, 500, "39"), b(10000, 1000, "56"), b(25000, 3000, "52"), b(50000, 5000, "81"),
			b(200000, 15000, "94"), b(500000, 30000, "132")}},
	{from: d(2025, 6, 1), base: decimal.RequireFromString("51.5"), small: decimal.RequireFromString("31.5"), label: "RVG 2025",
		bands: []band{b(2000, 500, "41.5"), b(10000, 1000, "59.5"), b(25000, 3000, "55"), b(50000, 5000, "86"),
			b(200000, 15000, "99.5"), b(500000, 30000, "140")}},
}

func tableOn(day time.Time) (rvgTable, bool) {
	var out rvgTable
	ok := false
	for _, t := range rvgTables {
		if !day.Before(t.from) {
			out, ok = t, true
		}
	}
	return out, ok
}

// rvgFee is the 1.0 fee for value under t (§ 13 Abs. 1 RVG); inkasso applies Abs. 2.
func (t rvgTable) fee(value decimal.Decimal, inkasso bool) decimal.Decimal {
	if inkasso && t.small.IsPositive() && value.LessThanOrEqual(decimal.NewFromInt(50)) {
		return t.small
	}
	fee := t.base
	lower := decimal.NewFromInt(500)
	for _, bd := range t.bands {
		if !value.GreaterThan(lower) {
			break
		}
		top := decimal.Min(value, bd.upTo)
		steps := top.Sub(lower).Div(bd.step).Ceil()
		fee = fee.Add(steps.Mul(bd.add))
		lower = bd.upTo
	}
	return fee
}

// A FeeCheck (dunninglaw) is what an Inkasso or lawyer may charge for the claim: the
// Geschäftsgebühr at 0.5 (paid on the first request), 0.9 (undisputed, the usual cap) and 1.3 (the
// maximum), each with the Nr. 7002 Pauschale; the gross figures add 19 % VAT, which is owed only
// when the creditor cannot deduct it.

var (
	vat19   = decimal.RequireFromString("1.19")
	cap7002 = decimal.NewFromInt(20)
	pct20   = decimal.RequireFromString("0.2")
)

// withPauschale adds the Nr. 7002 Pauschale to a fee.
func withPauschale(fee decimal.Decimal) decimal.Decimal {
	return fee.Add(decimal.Min(fee.Mul(pct20), cap7002)).Round(2)
}

// collectionCaps computes the caps for value (the principal: interest and costs are Nebenforderungen
// and do not count, § 43 Abs. 1 GKG / § 23 Abs. 1 RVG) on the letter's day.
func collectionCaps(value decimal.Decimal, on time.Time) (FeeCheck, bool) {
	t, ok := tableOn(on)
	if !ok || !value.IsPositive() {
		return FeeCheck{}, false
	}
	base := t.fee(value, true)
	rate := func(r string) decimal.Decimal {
		return withPauschale(base.Mul(decimal.RequireFromString(r)).Round(2))
	}
	f := FeeCheck{Value: value, BaseFee: base, Simple: rate("0.5"), Usual: rate("0.9"), Max: rate("1.3"), Table: t.label}
	f.SimpleGross, f.UsualGross, f.MaxGross = f.Simple.Mul(vat19).Round(2), f.Usual.Mul(vat19).Round(2), f.Max.Mul(vat19).Round(2)
	return f, true
}

// ---- Mahngebühren ----

// maxDunningFee is what a reminder's actual costs (postage, paper) plausibly come to; above it the
// creditor has to show its costs (LG Erfurt 3 O 489/21).
var maxDunningFee = decimal.RequireFromString("3")

// ---- court deadlines ----

// courtTerm is the Notfrist against a Mahnbescheid or a Vollstreckungsbescheid: two weeks from
// service (§ 692 Abs. 1 Nr. 3, § 339 Abs. 1 ZPO).
var courtTerm = region.Term{Kind: region.Procedural, Length: region.Duration{Weeks: 2}}

// courtDeadline is the end of the two weeks from service, moved off weekends and the holidays of
// the household's region by its rules (§ 222 Abs. 2 ZPO). served is the day of service (the yellow
// envelope's date) or, unknown, the day the letter arrived.
func courtDeadline(rules region.DeadlineRules, served time.Time) time.Time {
	return rules.Roll(served, region.AddDuration(served, courtTerm.Length, rules.AddMonths), courtTerm)
}

// paidBefore reports whether the payment p was made on or before the letter's day (it crossed the
// letter).
func paidBefore(l Letter, p Payment) bool { return !p.Date.After(l.Day) }
