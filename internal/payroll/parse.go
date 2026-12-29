package payroll

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Kind of payroll document.
type Kind string

const (
	KindNone        Kind = ""
	KindPayslip     Kind = "payslip"
	KindCertificate Kind = "certificate"
)

// ParserVersion is the version of the deterministic parsers. Rows read by an older version are read
// again by the payroll.reparse job (Service.Reparse); bump it whenever the parsers read differently.
const ParserVersion = 7

var (
	// The German "Ausdruck der elektronischen Lohnsteuerbescheinigung" and its English DATEV twin
	// "Electronic certificate of wage tax deduction".
	certificateRe = regexp.MustCompile(`(?i)lohnsteuerbescheinigung|certificate of wage tax deduction`)
	payslipRe     = regexp.MustCompile(`(?i)brutto\s*/\s*netto|netto-?verdienst|auszahlungsbetrag|pay advice|payroll report|\bnet pay\b|net income`)
	grossRe       = regexp.MustCompile(`(?i)gesamt-?\s?brutto|total gross income`)
	// notPayrollRe are documents from the payroll office that carry wage figures but are not a payslip
	// or certificate: the DEÜV Meldebescheinigung (SV-Brutto of the year) and the like. Checked on the
	// title lines only.
	notPayrollRe = regexp.MustCompile(`(?i)meldebescheinigung|de(ü|ue)v|sozialversicherungsausweis|social security notification|` +
		`reporting certificate`)
)

// Detect says which payroll document text is, using the extraction's doc_type as a hint. A
// Lohnsteuerbescheinigung names itself; a DATEV payslip has the Brutto/Netto title or both the
// gross total and a net/payout line (German or English layout). A Meldebescheinigung zur
// Sozialversicherung is none of them, whatever the extraction thought.
func Detect(text, docType string) Kind {
	ls := lines(text)
	for _, l := range ls[:min(3, len(ls))] {
		if notPayrollRe.MatchString(l) {
			return KindNone
		}
	}
	switch {
	case certificateRe.MatchString(text) && !payslipRe.MatchString(text):
		return KindCertificate
	case payslipRe.MatchString(text) && (grossRe.MatchString(text) || strings.Contains(strings.ToLower(text), "brutto/netto")):
		return KindPayslip
	case docType == "payslip" && strings.TrimSpace(text) != "":
		return KindPayslip
	}
	return KindNone
}

// amountRe matches a German amount (1.234,56 or 1234,56) with an optional sign before or a
// trailing minus after (DATEV prints deductions as "420,00-"); a percentage is not an amount.
// A comma, period or colon right after it ends the amount too ("1.234,56, wage tax"): transcriptions
// separate columns that way.
var amountRe = regexp.MustCompile(`(?:^|\s)(-?)((?:\d{1,3}(?:\.\d{3})+|\d+),\d{2})(-?)(?:[\s;]|[,.:](?:\s|$)|$)`)

// amountsOf returns every amount on a line, in order.
func amountsOf(line string) []decimal.Decimal {
	// Pad so adjacent amounts separated by one space both match (the regex consumes the space);
	// a ";" between columns is a separator too.
	padded := strings.ReplaceAll(" "+strings.ReplaceAll(line, ";", " ")+" ", " ", "  ")
	var out []decimal.Decimal
	for _, m := range amountRe.FindAllStringSubmatch(padded, -1) {
		d, err := decimal.NewFromString(strings.ReplaceAll(strings.ReplaceAll(m[2], ".", ""), ",", "."))
		if err != nil {
			continue
		}
		if m[1] == "-" || m[3] == "-" {
			d = d.Neg()
		}
		out = append(out, d)
	}
	return out
}

// lastAmount returns the last amount on a line.
func lastAmount(line string) (decimal.Decimal, bool) {
	as := amountsOf(line)
	if len(as) == 0 {
		return decimal.Decimal{}, false
	}
	return as[len(as)-1], true
}

// leadingAmountRe is an amount right at the start of a string (after an optional colon), followed
// by a separator: what a label on a multi-column line is followed by.
var leadingAmountRe = regexp.MustCompile(`^\s*:?\s*(-?)((?:\d{1,3}(?:\.\d{3})+|\d+),\d{2})(-?)(?:[\s;]|[,.:](?:\s|$)|$)`)

// valueAfter returns the amount printed right after the first match of label on a line ("RV-Beitrag
// 748,65 AV-Beitrag 104,65" → 748,65 for RV-Beitrag). A label followed by anything else ("PV-Beitrag
// Z 853,30") has no value.
func valueAfter(line string, label *regexp.Regexp) (decimal.Decimal, bool) {
	for _, loc := range label.FindAllStringIndex(line, -1) {
		m := leadingAmountRe.FindStringSubmatch(line[loc[1]:])
		if m == nil {
			continue
		}
		d, err := decimal.NewFromString(strings.ReplaceAll(strings.ReplaceAll(m[2], ".", ""), ",", "."))
		if err != nil {
			continue
		}
		if m[1] == "-" || m[3] == "-" {
			d = d.Neg()
		}
		return d, true
	}
	return decimal.Decimal{}, false
}

// lines splits text into trimmed, space-normalised lines; table rules from a transcription
// ("|") become spaces.
func lines(text string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		l = strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(l, "|", " "), "\t", " ")), " ")
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

var months = map[string]time.Month{"januar": 1, "jänner": 1, "februar": 2, "märz": 3, "maerz": 3, "april": 4, "mai": 5,
	"juni": 6, "juli": 7, "august": 8, "september": 9, "oktober": 10, "november": 11, "dezember": 12,
	"january": 1, "february": 2, "march": 3, "may": 5, "june": 6, "july": 7, "october": 10, "december": 12}

var (
	monthNameRe = regexp.MustCompile(`(?i)\b(januar|jänner|februar|märz|maerz|april|mai|juni|juli|august|september|oktober|november|dezember|` +
		`january|february|march|may|june|july|october|december)\s+(20\d\d)\b`)
	monthNumRe = regexp.MustCompile(`(?i)(?:abrechnungs(?:monat|zeitraum)|monat|zeitraum|period)\D{0,12}?\b(0?[1-9]|1[0-2])\s*[./]\s*(20\d\d)\b`)
	// Leading wage-type or deduction codes ("2000", "/550") before a label.
	codePrefixRe = regexp.MustCompile(`^/?\d{2,4}\s+`)
	// ytdStartRe opens the cumulative block: DATEV's "Verdienstbescheinigung" (English "Statement of
	// earnings") or a "Jahreswerte" block. Its labels repeat the monthly ones with year-to-date values.
	ytdStartRe = regexp.MustCompile(`(?i)^(jahreswerte|jahressummen|kumulierte|kumuliert|summen des jahres|lfd\.? jahr|` +
		`verdienstbescheinigung|statement of earnings|year[- ]to[- ]date)\b`)
	// ytdEndRe closes it: the net deductions and the payout follow, monthly again.
	ytdEndRe   = regexp.MustCompile(`(?i)^(netto-?\s?bez(ü|ue)ge\s*/|non-taxable|bank\b|auszahlungsbetrag|net pay\b)`)
	taxClassRe = regexp.MustCompile(`(?i)\b(?:st\.?\s?-?kl(?:asse)?|steuerklasse|tax (?:factor/)?class)\.?\s*:?\s*(vi|iv|v|i{1,3}|[1-6])\b`)
	faktorRe   = regexp.MustCompile(`(?i)\bfaktor\s*:?\s*(0[,.]\d{1,3})\b`)
	employerRe = regexp.MustCompile(`(?i)^(?:arbeitgeber|firma|employer)\s*:\s*(.+)$`)
	// starAddressRe is DATEV's return-address line: "Muster GmbH*Hauptstraße 1*10115 Berlin".
	starAddressRe = regexp.MustCompile(`^([^*]{2,}?)\s*\*[^*]+\*\s*\d{4,5}\s`)
	wageLineRe    = regexp.MustCompile(`^(\d{3,4})\s+(.+?)\s+-?[\d.]+,\d{2}-?(?:\s|$)`)
	benefitRe     = regexp.MustCompile(`(?i)firmenwagen|dienstwagen|geldw|sachbezug|jobticket|deutschlandticket|\bgwv\b|pkw|1\s?%|0,25\s?%`)
	bavRe         = regexp.MustCompile(`(?i)entgeltumwandlung|\bbav\b|direktversicherung|pensionskasse|betriebliche altersvorsorge`)
	// bavEmployerRe marks a bAV line the employer pays on top (AG-Zuschuss, AG-Anteil, arbeitgeberfinanziert)
	// rather than the employee's Entgeltumwandlung (ParserVersion 5).
	bavEmployerRe = regexp.MustCompile(`(?i)\bag[- .]?(zusch|anteil|beitrag|finanz)|zuschuss|zuschuß|arbeitgeber|employer`)
	// equityRe marks the geldwerter Vorteil of equity compensation: RSU vesting, ESPP discount and the
	// tax-free Aktien-Freibetrag (§3 Nr. 39) that comes with it.
	equityRe = regexp.MustCompile(`(?i)\brsus?\b|\bespp\b|aktie|restricted stock|stock (unit|option|purchase)|share (plan|purchase)|vesting|mitarbeiterbeteiligung`)
	// equityFreeRe marks the tax-free part of a share benefit (§3 Nr. 39 EStG, «Aktienfreibetrag»,
	// «Freibetrag Vermögensbeteiligung»); it is a share line too (ParserVersion 6 keeps it apart).
	equityFreeRe = regexp.MustCompile(`(?i)aktien\s*-?\s*freibetrag|freibetrag\s+(?:verm(?:ö|oe)gensbeteiligung|mitarbeiter|aktie)|§\s*3\s*nr\.?\s*39|steuerfrei\w*\s+(?:aktie|rsu|vermögensbet)`)
	// sellToCoverRe is the Netto-Bezüge row of the shares the plan sold at vest to pay the tax
	// (a wage type such as «8841 Sell to Cover»): its proceeds are credited to the net, so the shares
	// that reached the broker are worth the vest value minus it (fees of the share plan aside).
	// Some prints drop the Netto-Bezüge heading, so the row can follow the Verdienstbescheinigung
	// directly; there only the wage-type-coded form counts, and it ends the YTD block.
	sellToCoverRe = regexp.MustCompile(`(?i)^(?:\d{3,4}\s+)?(?:sell[- ]?to[- ]?cover|verkauf zur steuerdeckung)\b`)
	// nettoCodeRe is a wage-type-coded row («9996 Gesamtbeitrag zur KV 942,64-», «N8842 RSU Gebühren»,
	// «8841 Sell to Cover»). The cumulative block never prints one, so in it such a row means the
	// Netto-Bezüge/-Abzüge block began without its heading (ParserVersion 7: before, the Firmenzahler
	// rows that follow were taken for year-to-date values and dropped). A year («2026 …») is no code.
	nettoCodeRe = regexp.MustCompile(`^N?\d{3,4}\s+\pL`)
	yearLeadRe  = regexp.MustCompile(`^(?:19|20)\d\d\s`)
	// oneOffRe marks Einmalbezüge: sonstige Bezüge paid once rather than every month.
	oneOffRe = regexp.MustCompile(`(?i)urlaubsgeld|weihnachtsgeld|\bbonus|pr(ä|ae)mie|tantieme|sonderzahlung|einmalzahlung|` +
		`einmalbezug|gratifikation|13\.\s?(monats)?gehalt|inflationsausgleich|erfolgsbeteiligung|jubil(ä|ae)um|abfindung`)
	// correctionRe on a title line: a payslip that replaces an earlier one of the same month.
	correctionRe = regexp.MustCompile(`(?i)korrektur|r(ü|ue)ckrechnung|korrigiert|nachberechnung|\bcorrect(ion|ed)\b`)
	// supplementRe on a title line: a separate Abrechnung of sonstige Bezüge that adds to the month.
	supplementRe = regexp.MustCompile(`(?i)sonderabrechnung|abrechnung sonstiger bez(ü|ue)ge|supplementary payroll`)
	// issuedRe is the print date: "25.07.2025 Blatt: 1", "Datum: 18.12.2025" or "Date: 18.12.2025".
	issuedRes = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(\d{2})\.(\d{2})\.(20\d{2})\s+(?:blatt|seite|page)\b`),
		regexp.MustCompile(`(?i)\b(?:datum|date)\s*:?\s*(\d{2})\.(\d{2})\.(20\d{2})\b`),
		regexp.MustCompile(`^(\d{2})\.(\d{2})\.(20\d{2})$`),
	}
	issuedUSRe = regexp.MustCompile(`^(\d{2})/(\d{2})/(20\d{2})$`) // English layout: 07/25/2025
	dateLineRe = regexp.MustCompile(`(?i)^(datum|date)\b`)
	// A row of the Steuer block: "L Steuer-Brutto 9.500,00 Lohnsteuer 1.700,00", "St S Steuer-Brutto
	// 7.000,00 Lohnsteuer 2.800,00" (L = laufender Bezug, S = sonstiger Bezug), English "Tx L Taxable
	// gross income 9.500,00 Wage tax 1.700,00", also after a heading on the same segment, and the
	// unlabeled "S 7.000,00 2.800,00" at a segment's start.
	taxRowLabeledRe    = regexp.MustCompile(`(?:^|[\s:])(?:(?:St|Tx)\.?:?\s+)?([LS])\s+((?i:steuer-?\s?brutto|tax(?:able)?\.?\s+gross).*\d,\d{2}.*)$`)
	taxRowPositionalRe = regexp.MustCompile(`^(?:(?:St|Tx)\.?:?\s+)?([LS])\s+(\d.*\d,\d{2}.*)$`)
	// "Taxable gross income L 9.500,00 Wage tax 1.700,00": the label before the L/S marker.
	taxRowLabelFirstRe = regexp.MustCompile(`^(?i:steuer-?\s?brutto|tax(?:able)?\.?\s+gross(?:\s+income)?)\s+([LS])\s+(\d.*\d,\d{2}.*)$`)
)

// Field labels, matched anywhere on a line; the value is the amount right after the label.
var (
	lblGross    = regexp.MustCompile(`(?i)gesamt-?\s?brutto\b|total gross income`)
	lblTaxGross = regexp.MustCompile(`(?i)steuer-?\s?brutto\b|tax(able)?\.? gross( income)?\b`)
	lblLSt      = regexp.MustCompile(`(?i)\blohnsteuer\b|\bwage tax\b`)
	lblSoli     = regexp.MustCompile(`(?i)solidarit\S*zuschlag|\bsoli\b|\bsolz\b|solidarity surcharge`)
	lblKiSt     = regexp.MustCompile(`(?i)kirchensteuer|\bkist\b|church tax`)
	lblKV       = regexp.MustCompile(`(?i)kv[- ]?beitrag|krankenversicherung|kranken-?vers\b\.?|\bhi contribution`)
	lblPV       = regexp.MustCompile(`(?i)pv[- ]?beitrag|pflegeversicherung|pflege-?vers\b\.?|\b(nci|ltci|lci) contribution`)
	lblRV       = regexp.MustCompile(`(?i)rv[- ]?beitrag|rentenversicherung|renten-?vers\b\.?|\bpi contribution`)
	lblAV       = regexp.MustCompile(`(?i)av[- ]?beitrag|arbeitslosenversicherung|arbeitslosen-?vers\b\.?|\bui contribution`)
	lblNet      = regexp.MustCompile(`(?i)netto-?\s?verdienst|netto-?bez(ü|ue)ge\b|nettolohn|\bnet income\b`)
	lblPayout   = regexp.MustCompile(`(?i)auszahlungs?betrag|\bauszahlung\b|(ü|ue)berweisung(sbetrag)?|\bnet pay\b|payment amount`)
	// A separately printed KV Zusatzbeitrag and the PV Beitragszuschlag für Kinderlose (§55 Abs. 3
	// SGB XI) add to the KV and PV shares (ParserVersion 6); a rate in the header («KV-Zus. 2,90 %»)
	// is no amount.
	lblKVZusatz   = regexp.MustCompile(`(?i)kv[- ]?zusatz(beitrag|beitr\.?)?|zusatzbeitrag\s*(zur\s*)?(kv\b|kranken\S*)|\bhi additional contribution`)
	lblPVZuschlag = regexp.MustCompile(`(?i)(pv[- ]?(zuschlag|kinderlos\S*)|beitragszuschlag|kinderlosen-?zuschlag)(\s*(f(ü|ue)r\s*)?kinderlose\S*)?|\bzuschlag\s*(f(ü|ue)r\s*)?kinderlose\S*`)
	// svRowRe is a row of the SV block marked L (laufend) or S (sonstige Bezüge): «SV L RV-Beitrag
	// 748,65 …», English «So L PI Contribution …». An Einmalbezug month (bonus, RSU vest) prints both;
	// the month's contributions are their sum.
	svRowRe = regexp.MustCompile(`^(?:SV|So)\.?\s+[LS]\s+`)
)

// A voluntary GKV member above the Jahresarbeitsentgeltgrenze whose employer pays the Kasse
// (Firmenzahler): the full KV/PV contribution is a Netto-Abzug («Gesamtbeitrag zur KV», «freiw. KV»)
// and the employer's tax-free subsidy (§257 SGB V, §61 SGB XI; §3 Nr. 62 EStG) a Bezug («Zuschuss
// KV», «AG-Zuschuss PV»). The employee's share is the difference (ParserVersion 6).
var (
	kvTotalRe   = regexp.MustCompile(`(?i)gesamt-?\s?beitrag\s*(zur\s*|z\.\s*)?(kv\b|kranken\S*)|freiw(illige|\.)?\s*(kv\b|kranken\S*)|\bkv[- ]?beitrag\s*freiw\S*`)
	pvTotalRe   = regexp.MustCompile(`(?i)gesamt-?\s?beitrag\s*(zur\s*|z\.\s*)?(pv\b|pflege\S*)|freiw(illige|\.)?\s*(pv\b|pflege\S*)|\bpv[- ]?beitrag\s*freiw\S*`)
	kvSubsidyRe = regexp.MustCompile(`(?i)zusch(u|ü)(ss|ß)\S*\s*(zur\s*|z\.\s*)?(freiw\S*\s*)?(kv\b|kranken\S*)|\b(kv|kranken\S*)[- ]?zusch(u|ü)(ss|ß)`)
	pvSubsidyRe = regexp.MustCompile(`(?i)zusch(u|ü)(ss|ß)\S*\s*(zur\s*|z\.\s*)?(freiw\S*\s*)?(pv\b|pflege\S*)|\b(pv|pflege\S*)[- ]?zusch(u|ü)(ss|ß)`)
	// kvpvJointRe: one line for both («Gesamtbeitrag KV/PV», «Zuschuss KV/PV»); it is split into
	// its KV and PV parts by the year's rates (splitJointVol, ParserVersion 7).
	kvpvJointRe = regexp.MustCompile(`(?i)(kv|kranken\S*)\s*/\s*(pv|pflege\S*)`)
	// krankengeldRe: a Krankengeldzuschuss («Zuschuss zum Krankengeld») is a Bezug the patterns above
	// would take for a KV subsidy.
	krankengeldRe = regexp.MustCompile(`(?i)krankengeld`)
)

// voluntaryShare is the employee's share of a Firmenzahler contribution: the total minus the
// subsidy printed with it; without a printed subsidy half the total, which is the legal subsidy for
// KV (half of the contribution at the general rate plus Zusatzbeitrag, §257 Abs. 1 SGB V) and a
// lower bound of the employee's PV share (the Kinderlosenzuschlag is the employee's alone), so the
// Basis is never overstated. Nil without a total.
func voluntaryShare(total, subsidy *decimal.Decimal) *decimal.Decimal {
	if total == nil || total.IsZero() {
		return nil
	}
	t := total.Abs()
	var share decimal.Decimal
	if subsidy != nil && subsidy.IsPositive() && subsidy.Abs().LessThan(t) {
		share = t.Sub(subsidy.Abs())
	} else {
		share = t.Div(decimal.NewFromInt(2)).Round(2)
	}
	return &share
}

// amountAfterNotRate is valueAfter for a label whose line may carry a rate: an amount followed by
// «%» is the rate, not a contribution.
func amountAfterNotRate(line string, label *regexp.Regexp) (decimal.Decimal, bool) {
	for _, loc := range label.FindAllStringIndex(line, -1) {
		rest := line[loc[1]:]
		m := leadingAmountRe.FindStringSubmatchIndex(rest)
		if m == nil {
			continue
		}
		if after := strings.TrimSpace(rest[m[5]:]); strings.HasPrefix(after, "%") {
			continue
		}
		if v, ok := valueAfter(line[loc[0]:], label); ok {
			return v, true
		}
	}
	return decimal.Decimal{}, false
}

// minLayoutLines is the fewest lines a payslip transcription with its layout kept has (a DATEV
// payslip prints some 30).
const minLayoutLines = 10

// section of a DATEV payslip while it is read top to bottom.
type section int

const (
	secMonth section = iota // header, Brutto-Bezüge, Steuer/SV block: the month's values
	secYTD                  // Verdienstbescheinigung / Jahreswerte: year-to-date values
	secAfter                // Netto-Bezüge/-Abzüge, bank, Auszahlungsbetrag
)

// ParsePayslip reads a DATEV Brutto/Netto-Abrechnung (German or English layout) from its text. It
// needs the period, the gross total and the net pay; anything else missing stays nil. The month's
// column is read; the cumulative block (Verdienstbescheinigung / Jahreswerte) only fills the YTD
// fields. Steuer-Brutto and the taxes are the sum of the laufende (L) and sonstige (S) rows.
func ParsePayslip(text string) (PayslipData, error) {
	ls := lines(text)
	if len(ls) < minLayoutLines {
		// A transcription that ran the payslip together into prose (or several payslips into one
		// paragraph) has no layout to read; the LLM reads it.
		return PayslipData{}, fmt.Errorf("%w: no line layout", ErrUnparsed)
	}
	out := PayslipData{Currency: "EUR", Employer: employer(ls), Kind: PayslipRegular}
	for _, l := range ls[:min(4, len(ls))] {
		switch {
		case supplementRe.MatchString(l):
			out.Kind = PayslipSupplement
		case correctionRe.MatchString(l) && out.Kind == PayslipRegular:
			out.Kind = PayslipCorrection
		}
	}
	values := map[string]decimal.Decimal{}
	set := func(k string, v decimal.Decimal) {
		if _, done := values[k]; !done {
			values[k] = v
		}
	}
	var taxRows struct {
		any                            bool
		gross, lst, soli, kist, others decimal.Decimal
		hasSoli, hasKiSt, hasOther     bool
	}
	// sv sums the SV fields over the L and S rows of the SV block, extra the separately printed
	// Zusatzbeitrag / Kinderlosenzuschlag lines, vol the Firmenzahler totals and subsidies: the first
	// of each kind counts, as a print with a Nachberechnung of an earlier month on its next page
	// repeats them there (ParserVersion 7).
	sv := map[string]decimal.Decimal{}
	extra := map[string]decimal.Decimal{}
	vol := map[string]decimal.Decimal{}
	addVol := func(k string, v decimal.Decimal) {
		if _, seen := vol[k]; !seen {
			vol[k] = v.Abs()
		}
	}
	sec := secMonth
	inWages := true
	var segs []string
	for _, l := range ls {
		// "; " separates columns a transcription put on one line.
		for _, seg := range strings.Split(l, "; ") {
			if seg = strings.TrimSpace(seg); seg != "" {
				segs = append(segs, seg)
			}
		}
	}
	out.VacationTaken = vacationTaken(segs) // ParserVersion 6
	for _, l := range segs {
		switch {
		case sec != secYTD && ytdStartRe.MatchString(l):
			sec = secYTD
		case sec == secYTD && ytdEndRe.MatchString(l):
			sec = secAfter
		}
		if out.Period.IsZero() {
			out.Period = period(l)
		}
		if out.IssuedOn == nil {
			out.IssuedOn = issued(l)
		}
		if out.TaxClass == 0 {
			if m := taxClassRe.FindStringSubmatch(l); m != nil {
				out.TaxClass = taxClass(m[1])
			}
		}
		if out.Faktor == nil {
			if m := faktorRe.FindStringSubmatch(l); m != nil {
				if f, err := decimal.NewFromString(strings.Replace(m[1], ",", ".", 1)); err == nil && f.IsPositive() {
					out.Faktor = &f
				}
			}
		}
		label := codePrefixRe.ReplaceAllString(l, "")
		if v, ok := valueAfter(label, lblPayout); ok {
			set("payout", v)
		}
		if sec == secYTD && nettoCodeRe.MatchString(l) && !yearLeadRe.MatchString(l) {
			sec = secAfter // the Netto-Bezüge block began without its heading
		}
		if sec != secYTD && sellToCoverRe.MatchString(l) {
			if v, ok := lastAmount(l); ok && !v.IsZero() {
				set("equity_sold", v.Abs())
			}
			continue
		}
		if sec == secYTD {
			if v, ok := valueAfter(l, lblTaxGross); ok {
				set("ytd_tax_gross", v.Abs())
			}
			if v, ok := valueAfter(l, lblLSt); ok {
				set("ytd_lohnsteuer", v.Abs())
			}
			continue
		}
		if sec != secYTD && voluntaryLine(label, addVol) {
			continue
		}
		if sec == secMonth {
			// An SV row first: a Zusatzbeitrag column on it must not swallow the row's RV and AV.
			if svRowRe.MatchString(l) {
				for _, f := range []struct {
					key string
					re  *regexp.Regexp
				}{{"kv", lblKV}, {"pv", lblPV}, {"rv", lblRV}, {"av", lblAV}} {
					if v, ok := valueAfter(l, f.re); ok {
						sv[f.key] = sv[f.key].Add(v)
					}
				}
				if v, ok := amountAfterNotRate(label, lblKVZusatz); ok {
					extra["kv"] = extra["kv"].Add(v)
				}
				if v, ok := amountAfterNotRate(label, lblPVZuschlag); ok {
					extra["pv"] = extra["pv"].Add(v)
				}
				continue
			}
			if v, ok := amountAfterNotRate(label, lblKVZusatz); ok {
				extra["kv"] = extra["kv"].Add(v)
				continue
			}
			if v, ok := amountAfterNotRate(label, lblPVZuschlag); ok {
				extra["pv"] = extra["pv"].Add(v)
				continue
			}
			if inWages {
				if m := wageLineRe.FindStringSubmatch(l); m != nil {
					addWageLine(&out, m[1], m[2], l)
				}
			}
			m := taxRowLabeledRe.FindStringSubmatch(l)
			if m == nil {
				m = taxRowPositionalRe.FindStringSubmatch(l)
			}
			if m == nil {
				m = taxRowLabelFirstRe.FindStringSubmatch(l)
			}
			if m != nil {
				tg, lst, soli, kist, ok := taxRow(m[2])
				if ok {
					taxRows.any = true
					taxRows.gross, taxRows.lst = taxRows.gross.Add(tg), taxRows.lst.Add(lst)
					if soli != nil {
						taxRows.soli, taxRows.hasSoli = taxRows.soli.Add(*soli), true
					}
					if kist != nil {
						taxRows.kist, taxRows.hasKiSt = taxRows.kist.Add(*kist), true
					}
					if m[1] == "S" {
						taxRows.others, taxRows.hasOther = taxRows.others.Add(tg), true
					}
					continue
				}
			}
			for _, f := range []struct {
				key string
				re  *regexp.Regexp
			}{{"gross", lblGross}, {"tax_gross", lblTaxGross}, {"lohnsteuer", lblLSt}, {"soli", lblSoli},
				{"kirchensteuer", lblKiSt}, {"kv", lblKV}, {"pv", lblPV}, {"rv", lblRV}, {"av", lblAV}} {
				if v, ok := valueAfter(label, f.re); ok {
					set(f.key, v)
					if f.key == "gross" {
						inWages = false
					}
				}
			}
		}
		if v, ok := valueAfter(label, lblNet); ok {
			set("net", v)
		}
	}
	gross, okG := values["gross"]
	net, okN := values["net"]
	if out.Period.IsZero() || !okG || !okN {
		return PayslipData{}, fmt.Errorf("%w: period, Gesamt-Brutto and Netto-Verdienst are required", ErrUnparsed)
	}
	out.Gross, out.Net = gross, net
	opt := func(k string) *decimal.Decimal {
		if v, ok := values[k]; ok {
			return &v
		}
		return nil
	}
	out.TaxGross, out.Lohnsteuer, out.Soli, out.Kirchensteuer = opt("tax_gross"), opt("lohnsteuer"), opt("soli"), opt("kirchensteuer")
	if taxRows.any {
		out.TaxGross, out.Lohnsteuer = &taxRows.gross, &taxRows.lst
		if taxRows.hasSoli {
			out.Soli = &taxRows.soli
		}
		if taxRows.hasKiSt {
			out.Kirchensteuer = &taxRows.kist
		}
		if taxRows.hasOther && taxRows.others.IsPositive() {
			// The S row is the month's sonstige Bezüge (bonus, RSU vesting); it supersedes the sum of
			// the one-off wage lines, which misses what a label does not name.
			out.OneOff = &taxRows.others
		}
	}
	// The SV rows win over a field printed elsewhere (their sum is the month's), then the separate
	// Zusatzbeitrag / Kinderlosenzuschlag lines add, and a Firmenzahler's share fills a field the SV
	// block does not print.
	for k, v := range sv {
		values[k] = v
	}
	for k, v := range extra {
		if !v.IsZero() {
			values[k] = values[k].Add(v)
		}
	}
	splitJointVol(vol, out.Period.Year())
	for _, k := range []string{"kv", "pv"} {
		if _, done := values[k]; done {
			continue
		}
		t, okT := vol[k+"_total"]
		if !okT {
			continue
		}
		var sub *decimal.Decimal
		if v, ok := vol[k+"_subsidy"]; ok {
			sub = &v
		}
		if share := voluntaryShare(&t, sub); share != nil {
			values[k] = *share
		}
	}
	out.KV, out.PV, out.RV, out.AV, out.Payout = abs(opt("kv")), abs(opt("pv")), abs(opt("rv")), abs(opt("av")), opt("payout")
	out.Lohnsteuer, out.Soli, out.Kirchensteuer = abs(out.Lohnsteuer), abs(out.Soli), abs(out.Kirchensteuer)
	out.YTDTaxGross, out.YTDLohnsteuer = opt("ytd_tax_gross"), opt("ytd_lohnsteuer")
	if out.Equity != nil {
		out.EquitySold = opt("equity_sold") // without a share line in the Bezüge it is not a vest's
	}
	return out, nil
}

// voluntaryLine records a Firmenzahler line (the KV/PV total deducted from the net, or the
// employer's subsidy) under kv_total, pv_total, kv_subsidy or pv_subsidy, a joint KV/PV line under
// kvpv_total or kvpv_subsidy (splitJointVol), and reports whether the line was one.
func voluntaryLine(label string, add func(string, decimal.Decimal)) bool {
	if krankengeldRe.MatchString(label) {
		return false // the employer's Krankengeldzuschuss is wage, not a KV subsidy
	}
	kind := ""
	switch {
	case kvSubsidyRe.MatchString(label) || pvSubsidyRe.MatchString(label):
		kind = "_subsidy"
	case kvTotalRe.MatchString(label) || pvTotalRe.MatchString(label):
		kind = "_total"
	default:
		return false
	}
	v, ok := lastAmount(label)
	if !ok {
		return true
	}
	field := "kv"
	switch {
	case kvpvJointRe.MatchString(label):
		field = "kvpv"
	case (kind == "_subsidy" && !kvSubsidyRe.MatchString(label)) || (kind == "_total" && !kvTotalRe.MatchString(label)):
		field = "pv"
	}
	add(field+kind, v)
	return true
}

// taxRow reads one L/S row of the Steuer block: labeled ("Steuer-Brutto X Lohnsteuer Y
// Solidaritätszuschlag Z") or positional ("7.000,00 2.800,00" = Steuer-Brutto, Lohnsteuer[, Soli[,
// KiSt]]).
func taxRow(rest string) (tg, lst decimal.Decimal, soli, kist *decimal.Decimal, ok bool) {
	if v, found := valueAfter(rest, lblTaxGross); found {
		tg = v.Abs()
		if v, found := valueAfter(rest, lblLSt); found {
			lst = v.Abs()
		}
		if v, found := valueAfter(rest, lblSoli); found {
			a := v.Abs()
			soli = &a
		}
		if v, found := valueAfter(rest, lblKiSt); found {
			a := v.Abs()
			kist = &a
		}
		return tg, lst, soli, kist, true
	}
	as := amountsOf(rest)
	if len(as) < 2 || leadingAmountRe.FindStringIndex(rest) == nil {
		return tg, lst, nil, nil, false
	}
	if lblLSt.MatchString(rest) {
		// "S 7.000,00 wage tax 2.800,00": the leading amount is the Steuer-Brutto, the rest is labeled.
		v, found := valueAfter(rest, lblLSt)
		if !found {
			return tg, lst, nil, nil, false
		}
		tg, lst = as[0].Abs(), v.Abs()
		if v, found := valueAfter(rest, lblSoli); found {
			a := v.Abs()
			soli = &a
		}
		return tg, lst, soli, nil, true
	}
	tg, lst = as[0].Abs(), as[1].Abs()
	if len(as) > 2 {
		a := as[2].Abs()
		soli = &a
	}
	if len(as) > 3 {
		a := as[3].Abs()
		kist = &a
	}
	return tg, lst, soli, kist, true
}

func abs(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	a := d.Abs()
	return &a
}

func addTo(p **decimal.Decimal, v decimal.Decimal) {
	if *p != nil {
		v = v.Add(**p)
	}
	*p = &v
}

// addWageLine records a Bezüge row that is equity compensation, a bAV conversion, a non-cash
// benefit or an Einmalbezug.
func addWageLine(out *PayslipData, code, label, line string) {
	amount, ok := lastAmount(line)
	if !ok {
		return
	}
	switch {
	case equityFreeRe.MatchString(label):
		// The tax-free part: in the full value when printed positive (taxed line + this one), a note
		// on the taxed line when printed negative; either way the free part is its amount.
		if !amount.IsZero() {
			addTo(&out.EquityFree, amount.Abs())
		}
		if amount.IsPositive() {
			addTo(&out.Equity, amount)
		}
	case equityRe.MatchString(label):
		if amount.IsPositive() {
			addTo(&out.Equity, amount)
			out.EquityKind = mergeEquityKind(out.EquityKind, equityKind(label))
		}
	case bavRe.MatchString(label) && bavEmployerRe.MatchString(label):
		addTo(&out.BAVEmployer, amount.Abs())
	case bavRe.MatchString(label):
		addTo(&out.BAV, amount.Abs())
	case benefitRe.MatchString(label):
		out.Benefits = append(out.Benefits, Benefit{Code: code, Label: truncate(strings.TrimSpace(label), 100), Amount: amount})
	case oneOffRe.MatchString(label) && amount.IsPositive():
		addTo(&out.OneOff, amount)
	}
}

func period(l string) time.Time {
	if m := monthNameRe.FindStringSubmatch(l); m != nil && periodLine(l) {
		y, _ := strconv.Atoi(m[2])
		return time.Date(y, months[strings.ToLower(m[1])], 1, 0, 0, 0, 0, time.UTC)
	}
	if m := monthNumRe.FindStringSubmatch(l); m != nil {
		mo, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		return time.Date(y, time.Month(mo), 1, 0, 0, 0, 0, time.UTC)
	}
	return time.Time{}
}

// periodLine reports whether a line with a month name is the period line (title or header), not a
// date somewhere else ("Eintritt 1. April 2021").
func periodLine(l string) bool {
	low := strings.ToLower(l)
	for _, w := range []string{"abrechnung", "brutto/netto", "monat", "zeitraum", "bezüge für", "für ", "for ", "pay advice"} {
		if strings.Contains(low, w) {
			return !strings.Contains(low, "eintritt") && !strings.Contains(low, "start date")
		}
	}
	return false
}

// issued reads the print date of a payslip or certificate from a line, nil when the line has none.
func issued(l string) *time.Time {
	for _, re := range issuedRes {
		if m := re.FindStringSubmatch(l); m != nil {
			if t := civil(m[3], m[2], m[1]); !t.IsZero() {
				return &t
			}
		}
	}
	if m := issuedUSRe.FindStringSubmatch(l); m != nil {
		if t := civil(m[3], m[1], m[2]); !t.IsZero() {
			return &t
		}
	}
	return nil
}

func taxClass(s string) int {
	switch strings.ToLower(s) {
	case "i", "1":
		return 1
	case "ii", "2":
		return 2
	case "iii", "3":
		return 3
	case "iv", "4":
		return 4
	case "v", "5":
		return 5
	case "vi", "6":
		return 6
	}
	return 0
}

// titleRe are title and boilerplate lines that never name the employer.
var titleRe = regexp.MustCompile(`(?i)abrechnung|brutto\s*/\s*netto|lohnsteuerbescheinigung|certificate|pay advice|payroll|` +
	`^ausdruck|nachstehende daten|following data|maschinell|automatically transmitted|^form\.?-?nr|^blatt|^page|^seite|` +
	`^herrn?\b|^frau\b|^mr\.?\b|^ms\.?\b|^\*`)

// codeLineRe are DATEV routing lines ("ABC/DEF 1234567/12345/101", "XYZ/ABC …").
var codeLineRe = regexp.MustCompile(`^\S+/\S+\s+\d+/\d+`)

// employer is the "Arbeitgeber:" value, else DATEV's return-address line ("Muster GmbH*Straße
// 1*10115 Berlin"), else the first line that reads like a sender ("Muster GmbH · Straße 1 · 10115
// Berlin"), skipping titles, boilerplate and routing codes.
func employer(ls []string) string {
	for _, l := range ls {
		if m := employerRe.FindStringSubmatch(l); m != nil {
			return truncate(strings.TrimSpace(m[1]), 200)
		}
	}
	for _, l := range ls {
		if m := starAddressRe.FindStringSubmatch(l); m != nil {
			return truncate(strings.TrimSpace(m[1]), 200)
		}
	}
	for _, l := range ls[:min(12, len(ls))] {
		if titleRe.MatchString(l) || codeLineRe.MatchString(l) || certLineRe.MatchString(l) || !hasLetters(l, 3) {
			continue
		}
		for _, sep := range []string{" · ", " - ", ", "} {
			if i := strings.Index(l, sep); i > 0 {
				l = l[:i]
			}
		}
		return truncate(strings.TrimSpace(l), 200)
	}
	return ""
}

func hasLetters(s string, n int) bool {
	c := 0
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127 {
			c++
		}
	}
	return c >= n
}

var (
	certLineRe  = regexp.MustCompile(`^(\d{1,2})\.?\s*([a-c])?\)?\s+(.*)$`)
	certSubRe   = regexp.MustCompile(`^([a-c])\)\s+(.*)$`)
	subLetterRe = regexp.MustCompile(`\b([a-c])\)`)
	certYearRe  = regexp.MustCompile(`(?i)(?:lohnsteuerbescheinigung|wage tax deduction)\D{0,20}(20\d\d)\b`)
	// certPeriodRe is line 1: "01.01.-31.12.2025", "01.03.2025 - 31.12.2025" or, on the DATEV print,
	// "01.02.-31.12." without a year (the certificate's year).
	certPeriodRe = regexp.MustCompile(`(\d{1,2})\.(\d{1,2})\.(20\d{2})?\s*(?:-|–|bis|until)\s*(\d{1,2})\.(\d{1,2})\.(20\d{2})?`)
	// certEmployerRe is the employer block: "Anschrift und Steuernummer des Arbeitgebers: Muster
	// GmbH, Straße 1, 10115 Berlin, 1127012345678" or the English "Employer address and tax-number:".
	certEmployerRe = regexp.MustCompile(`(?i)^(?:anschrift(?: und steuernummer)? des arbeitgebers|employer address(?: and tax-?number)?)\s*:?\s*(.*)$`)
	taxNoRe        = regexp.MustCompile(`\b(\d{10,13}|\d{2,3}/\d{3,4}/\d{4,5})\b`)
	certCorrectRe  = regexp.MustCompile(`(?i)korrigiert|korrektur|berichtigt|\bcorrected\b`)
)

// lettered are the certificate lines split into a) b) c): 16 (DBA / ATE), 22 and 23 (RV: gesetzlich /
// berufsständisch), 24 (steuerfreie AG-Zuschüsse: gesetzliche KV / private KV / gesetzliche PV).
var lettered = map[string]bool{"16": true, "22": true, "23": true, "24": true}

// ParseCertificate reads an "Ausdruck der elektronischen Lohnsteuerbescheinigung" (or its English
// DATEV print): numbered lines with the amount at the end; a sub-line "b) ..." without a number
// belongs to the line above. Line 1 is the period (Dauer des Dienstverhältnisses), line 2 the
// periods without wage claim. Year, line 3 and line 4 are required.
func ParseCertificate(text string) (CertificateData, error) {
	ls := lines(text)
	out := CertificateData{Employer: employer(ls)}
	name, taxNo := certEmployer(ls)
	if name != "" {
		out.Employer = name
	}
	out.EmployerTaxNo = taxNo
	out.Corrected = certCorrectRe.MatchString(text)
	values := map[string]decimal.Decimal{}
	var period []string
	last := "" // the last numbered line, for its a) b) c) continuation lines
	for _, l := range ls {
		if out.Year == 0 {
			if m := certYearRe.FindStringSubmatch(l); m != nil {
				out.Year, _ = strconv.Atoi(m[1])
			}
		}
		if out.IssuedOn == nil && dateLineRe.MatchString(l) {
			out.IssuedOn = issued(l)
		}
		var key, letter, rest string
		if m := certLineRe.FindStringSubmatch(l); m != nil {
			key, letter, rest = m[1], m[2], m[3]
			last = key
		} else if m := certSubRe.FindStringSubmatch(l); m != nil && lettered[last] {
			// "b) zur privaten Krankenversicherung 0,00" continues the numbered line above.
			key, letter, rest = last, m[1], m[2]
		} else {
			if period == nil && strings.Contains(strings.ToLower(l), "dauer des dienstverh") {
				period = certPeriodRe.FindStringSubmatch(l)
			}
			continue
		}
		switch key {
		case "1":
			if period == nil {
				period = certPeriodRe.FindStringSubmatch(rest)
			}
			continue
		case "2":
			if i := strings.Index(rest, ":"); i >= 0 {
				rest = rest[i+1:]
			}
			if certPeriodRe.MatchString(rest) {
				out.UnpaidPeriods = truncate(strings.TrimSpace(rest), 200)
			}
			continue
		}
		if lettered[key] {
			if letter == "" {
				if sm := subLetterRe.FindStringSubmatch(rest); sm != nil {
					letter = sm[1]
				}
			}
			key += letter
		}
		if _, done := values[key]; done {
			continue
		}
		if v, ok := lastAmount(rest); ok {
			values[key] = v.Abs()
		}
	}
	if out.Year == 0 && period != nil {
		out.Year, _ = strconv.Atoi(period[6])
	}
	if period != nil && out.Year != 0 {
		y := strconv.Itoa(out.Year)
		fromYear, toYear := period[3], period[6]
		if toYear == "" {
			toYear = y
		}
		if fromYear == "" {
			fromYear = toYear
		}
		from, to := civil(fromYear, pad2(period[2]), pad2(period[1])), civil(toYear, pad2(period[5]), pad2(period[4]))
		if !from.IsZero() && !to.IsZero() && !to.Before(from) {
			out.PeriodFrom, out.PeriodTo = &from, &to
		}
	}
	gross, okG := values["3"]
	lst, okL := values["4"]
	if out.Year == 0 || !okG || !okL {
		return CertificateData{}, fmt.Errorf("%w: year and lines 3 and 4 are required", ErrUnparsed)
	}
	out.Gross, out.Lohnsteuer = gross, lst
	opt := func(k string) *decimal.Decimal {
		if v, ok := values[k]; ok {
			return &v
		}
		return nil
	}
	out.Soli, out.Kirchensteuer, out.KirchensteuerSpouse = opt("5"), opt("6"), opt("7")
	out.KirchensteuerOneOff, out.KirchensteuerOneOffSpouse = opt("13"), opt("14")
	out.WageReplacement, out.CommuteTaxFree, out.CommuteFlatTaxed = opt("15"), opt("17"), opt("18")
	out.RVEmployer, out.RVEmployerProf, out.RVEmployee, out.RVEmployeeProf = opt("22a"), opt("22b"), opt("23a"), opt("23b")
	out.KVEmployerFree, out.PKVEmployerFree, out.PVEmployerFree = opt("24a"), opt("24b"), opt("24c")
	out.KVEmployee, out.PVEmployee, out.AVEmployee, out.PKVReported = opt("25"), opt("26"), opt("27"), opt("28")
	return out, nil
}

// certEmployer reads the "Anschrift und Steuernummer des Arbeitgebers" block: the name is the first
// part (on the same line before a comma, or the next line), the Steuernummer the long number in it.
func certEmployer(ls []string) (name, taxNo string) {
	for i, l := range ls {
		m := certEmployerRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		block := []string{}
		if strings.TrimSpace(m[1]) != "" {
			block = append(block, strings.Split(m[1], ",")...)
		}
		for _, next := range ls[i+1 : min(i+5, len(ls))] {
			if strings.HasSuffix(next, ":") || certLineRe.MatchString(next) {
				break
			}
			block = append(block, next)
		}
		for _, b := range block {
			b = strings.TrimSpace(b)
			if taxNo == "" {
				if tm := taxNoRe.FindStringSubmatch(b); tm != nil && !hasLetters(b, 3) {
					taxNo = tm[1]
					continue
				}
			}
			if name == "" && hasLetters(b, 3) {
				name = truncate(b, 200)
			}
		}
		return name, taxNo
	}
	return "", ""
}

func pad2(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

func civil(y, m, d string) time.Time {
	t, err := time.Parse("2006-01-02", y+"-"+m+"-"+d)
	if err != nil {
		return time.Time{}
	}
	return t
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
