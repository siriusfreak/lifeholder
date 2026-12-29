package invest

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
)

// Foreign withholding tax above the treaty rate (roadmap T20). Germany credits at most the treaty
// rate of a foreign dividend (§32d (5) EStG, ForeignTaxCreditCap); whatever the source country
// withheld above it is lost unless reclaimed there, with that country's form. The table lists the
// usual source countries of a German private investor's dividends: statutory rate for
// non-residents, the rate of its double tax treaty with Germany for portfolio dividends, the
// refund form and authority and, where the law fixes one, the filing term in years after the end of
// the year of payment.

type whtRule struct {
	statutory decimal.Decimal
	treaty    decimal.Decimal
	form      string
	authority string
	// deadlineYears: the claim must be filed by 31 December of payment year + deadlineYears
	// (0: no fixed term known here).
	deadlineYears int
	// refundTo is the rate the refund brings the tax down to when it is below the treaty rate
	// (zero: the treaty rate).
	refundTo decimal.Decimal
}

// floor is the rate a refund leaves withheld.
func (r whtRule) floor() decimal.Decimal {
	if r.refundTo.IsPositive() {
		return r.refundTo
	}
	return r.treaty
}

func pct(s string) decimal.Decimal { return decimal.RequireFromString(s).Div(decimal.NewFromInt(100)) }

var whtRules = map[string]whtRule{
	// No W-8BEN at the broker: 30 % instead of 15 %; the refund goes through a US return.
	"US": {statutory: pct("30"), treaty: pct("15"), form: "IRS Form 1040-NR (künftig W-8BEN beim Broker)", authority: "Internal Revenue Service (IRS)"},
	// Verrechnungssteuer: refund within three years after the end of the calendar year of payment.
	"CH": {statutory: pct("35"), treaty: pct("15"), form: "Formular 86", authority: "Eidgenössische Steuerverwaltung (ESTV)", deadlineYears: 3},
	"DK": {statutory: pct("27"), treaty: pct("15"), form: "Formular 06.003 (Claim to Repayment of Danish Dividend Tax)", authority: "Skattestyrelsen"},
	// Refund until 31 December of the second year after payment. Since 2018 a non-resident individual
	// owes only 12.8 % (art. 187 CGI), below the treaty's 15 %: Form 5000/5001 refunds down to 12.8 %.
	"FR": {statutory: pct("25"), treaty: pct("15"), refundTo: pct("12.8"), form: "Formulaire 5000 + 5001",
		authority: "Service des impôts des entreprises étrangères (SIEE)", deadlineYears: 2},
	"NL": {statutory: pct("15"), treaty: pct("15"), form: "Formular IB 92 Universeel", authority: "Belastingdienst"},
	// Five years after the end of the year of withholding (§240 (3) BAO).
	"AT": {statutory: pct("27.5"), treaty: pct("15"), form: "Formular ZS-RD1", authority: "Finanzamt Österreich", deadlineYears: 5},
	"BE": {statutory: pct("30"), treaty: pct("15"), form: "Formular 276 Div-Aut.", authority: "SPF Finances"},
	"IT": {statutory: pct("26"), treaty: pct("15"), form: "Istanza di rimborso (Art. 10 DBA)", authority: "Agenzia delle Entrate"},
	"ES": {statutory: pct("19"), treaty: pct("15"), form: "Modelo 210", authority: "Agencia Tributaria"},
	"FI": {statutory: pct("35"), treaty: pct("15"), form: "Formular 6163e", authority: "Verohallinto"},
	"NO": {statutory: pct("25"), treaty: pct("15"), form: "Refund claim (Skatteetaten)", authority: "Skatteetaten"},
	"SE": {statutory: pct("30"), treaty: pct("15"), form: "Formular SKV 3740", authority: "Skatteverket"},
	"IE": {statutory: pct("25"), treaty: pct("15"), form: "Formular V2A / Refund claim", authority: "Revenue Commissioners"},
	"CA": {statutory: pct("25"), treaty: pct("15"), form: "Form NR7-R", authority: "Canada Revenue Agency"},
	"PT": {statutory: pct("25"), treaty: pct("15"), form: "Modelo 22-RFI", authority: "Autoridade Tributária"},
	"JP": {statutory: pct("15.315"), treaty: pct("15"), form: "Form 6 (Application for Relief)", authority: "National Tax Agency"},
	"GB": {statutory: decimal.Zero, treaty: pct("15")},
	"LU": {statutory: pct("15"), treaty: pct("15")},
}

// reclaimTolerance ignores rounding: an excess below one euro is not worth a form.
var reclaimTolerance = decimal.NewFromInt(1)

// whtRuleFor returns the country's rule; an unknown country gets the common 15 % treaty rate and
// no form (the owner checks the treaty).
func whtRuleFor(country string) whtRule {
	if r, ok := whtRules[country]; ok {
		return r
	}
	return whtRule{treaty: ForeignTaxCreditCap}
}

// WithholdingReclaims lists the securities whose foreign tax in tax year year exceeded the treaty
// rate, and marks each with warning wht_reclaim:<ISIN>.
func (l *Ledger) WithholdingReclaims(year int) []port.WithholdingReclaim {
	y := l.Year(year)
	var out []port.WithholdingReclaim
	for id, paid := range y.whtByInst {
		gross := y.divByInst[id]
		h := l.holdings[id]
		if h == nil || !paid.IsPositive() || !gross.IsPositive() {
			continue
		}
		country := ""
		if len(h.inst.ISIN) >= 2 {
			country = strings.ToUpper(h.inst.ISIN[:2])
		}
		if country == "DE" || depositaryReceipt(h.inst.Name) {
			// A depositary receipt's ISIN names the depositary's country, not where the tax was
			// withheld (a US-ISIN ADR of TSMC is taxed in Taiwan): no form can be named.
			continue
		}
		rule := whtRuleFor(country)
		excess := paid.Sub(gross.Mul(rule.floor())).Round(2)
		if excess.LessThan(reclaimTolerance) {
			continue
		}
		r := port.WithholdingReclaim{ISIN: h.inst.ISIN, Name: h.inst.Name, Country: country, Payments: y.divCount[id],
			Gross: gross.Round(2), Withheld: paid.Round(2), Rate: paid.Div(gross).Round(4), TreatyRate: rule.treaty, RefundTo: rule.floor(),
			Reclaimable: excess, Form: rule.form, Authority: rule.authority}
		if rule.deadlineYears > 0 {
			d := time.Date(year+rule.deadlineYears, 12, 31, 0, 0, 0, 0, time.UTC)
			r.Deadline = &d
		}
		y.warnings["wht_reclaim:"+h.inst.ISIN] = true
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b port.WithholdingReclaim) int { return strings.Compare(a.ISIN, b.ISIN) })
	return out
}

// depositaryReceiptRe marks an ADR / GDR by its name.
var depositaryReceiptRe = regexp.MustCompile(`(?i)\b(adr|ads|gdr)s?\b|depositary|depository`)

func depositaryReceipt(name string) bool { return depositaryReceiptRe.MatchString(name) }

// mergeReclaims adds b's reclaims to a's (one person's accounts at one foreign broker): one entry
// per security, the excess recomputed over the sum.
func mergeReclaims(a, b []port.WithholdingReclaim) []port.WithholdingReclaim {
	out := slices.Clone(a)
	for _, r := range b {
		i := slices.IndexFunc(out, func(x port.WithholdingReclaim) bool { return x.ISIN == r.ISIN })
		if i < 0 {
			out = append(out, r)
			continue
		}
		m := out[i]
		m.Payments += r.Payments
		m.Gross, m.Withheld = m.Gross.Add(r.Gross), m.Withheld.Add(r.Withheld)
		if m.Gross.IsPositive() {
			m.Rate = m.Withheld.Div(m.Gross).Round(4)
		}
		m.Reclaimable = m.Withheld.Sub(m.Gross.Mul(m.RefundTo)).Round(2)
		out[i] = m
	}
	slices.SortFunc(out, func(x, y port.WithholdingReclaim) int { return strings.Compare(x.ISIN, y.ISIN) })
	return out
}

// mergeVPChecks adds b's Vorabpauschale checks to a's: one entry per fund, year and status.
func mergeVPChecks(a, b []port.VorabpauschaleCheck) []port.VorabpauschaleCheck {
	out := slices.Clone(a)
	for _, c := range b {
		i := slices.IndexFunc(out, func(x port.VorabpauschaleCheck) bool {
			return x.ISIN == c.ISIN && x.ForYear == c.ForYear && x.Status == c.Status
		})
		if i < 0 {
			out = append(out, c)
			continue
		}
		m := out[i]
		m.Computed, m.Taxable, m.Tax = m.Computed.Add(c.Computed), m.Taxable.Add(c.Taxable), m.Tax.Add(c.Tax)
		if c.Reported != nil {
			r := c.Reported.Add(decimal.Zero)
			if m.Reported != nil {
				r = r.Add(*m.Reported)
			}
			m.Reported = &r
		}
		out[i] = m
	}
	return out
}
