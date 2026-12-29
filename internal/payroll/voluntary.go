package payroll

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	socialinsurance "github.com/siriusfreak/lifeholder/packs/de/data/social_insurance"
)

// Firmenzahler KV/PV beyond the layout parser (ParserVersion 7): a joint «Gesamtbeitrag KV/PV» line
// split into its KV and PV parts, and the scan of a document text an LLM read, whose kv/pv may be the
// Gesamtbeitrag (employee and employer share) instead of the employee's share.

var (
	kvGeneralRate = decimal.RequireFromString("0.146") // allgemeiner Beitragssatz, §241 SGB V
	pvRate        = decimal.RequireFromString("0.036") // §55 Abs. 1 SGB XI since 1 January 2025
)

// pvRateSince is the first year pvRate holds. An earlier payslip's split takes that year's
// Zusatzbeitrag too, as it always did: an earlier year's average next to the 2025 PV rate would
// mix two years' rates (2024: 1,7 % with PV 3,4 %, not 3,6 %) and move the split further from the
// real one than 2025's pair does.
const pvRateSince = 2025

// jointKVShare is the KV part of a joint KV/PV contribution: (14,6 % + Zusatzbeitrag) over that plus
// the PV rate 3,6 %. The Zusatzbeitrag is the year's durchschnittlicher Zusatzbeitragssatz (§242a
// SGB V) of the German pack's social insurance catalogue (packs/de/data/social_insurance, ADR 0007
// §3), from pvRateSince on; a year after the catalogue takes its latest one. A childless member's
// Beitragszuschlag (0,6 points, §55 Abs. 3 SGB XI, theirs alone) is not known here, so their PV
// part comes out a little low and their KV part as much higher: the Basis (§10 Abs. 1 Nr. 3 EStG)
// then loses 4 % of that difference to the Krankengeld reduction, which applies to KV only — it is
// never overstated.
func jointKVShare(year int) decimal.Decimal {
	z, _ := socialinsurance.ZusatzAverage(max(year, pvRateSince)) // the latest year's after the catalogue
	kv := kvGeneralRate.Add(z.Value)
	return kv.Div(kv.Add(pvRate))
}

// splitJointVol moves the joint KV/PV totals and subsidies voluntaryLine recorded (kvpv_total,
// kvpv_subsidy) into their KV and PV parts.
func splitJointVol(vol map[string]decimal.Decimal, year int) {
	share := jointKVShare(year)
	for _, kind := range []string{"_total", "_subsidy"} {
		v, ok := vol["kvpv"+kind]
		if !ok {
			continue
		}
		delete(vol, "kvpv"+kind)
		kv := v.Mul(share).Round(2)
		vol["kv"+kind] = vol["kv"+kind].Add(kv)
		vol["pv"+kind] = vol["pv"+kind].Add(v.Sub(kv))
	}
}

var (
	// sentenceEndRe ends a sentence of a prose transcription after an amount («… 942,64-. Net pay»):
	// the next sentence's amount must not be read as the line's.
	sentenceEndRe = regexp.MustCompile(`[\d-]\.\s+`)
	// inlineCodeRe is a wage-type code in the middle of a segment («… 98,40 9984 Gesamtbeitrag …»).
	inlineCodeRe = regexp.MustCompile(`\sN?\d{4}\s+\pL`)
)

// voluntarySegments cuts a document text into the pieces a Firmenzahler line can be: lines, the
// columns a transcription joined with «; », sentences, and the wage-type rows run together.
func voluntarySegments(text string) []string {
	var out []string
	cut := func(s string, re *regexp.Regexp, keep int) []string {
		var parts []string
		start := 0
		for _, loc := range re.FindAllStringIndex(s, -1) {
			if at := loc[0] + keep; at > start {
				parts = append(parts, s[start:at])
				start = at
			}
		}
		return append(parts, s[start:])
	}
	for _, l := range lines(text) {
		for _, col := range strings.Split(l, "; ") {
			for _, sen := range cut(col, sentenceEndRe, 2) {
				for _, seg := range cut(sen, inlineCodeRe, 1) {
					if seg = strings.TrimSpace(seg); seg != "" {
						out = append(out, seg)
					}
				}
			}
		}
	}
	return out
}

// voluntaryFromText reads the Firmenzahler lines of a document text (layout or prose): the first
// printed total and subsidy of each kind count (a later page may repeat an earlier month's rows),
// a joint KV/PV line split by the year's rates. kv and pv are the employee's shares
// (voluntaryShare), kvTotal and pvTotal the printed totals; nil where the text prints none.
func voluntaryFromText(text string, year int) (kv, pv, kvTotal, pvTotal *decimal.Decimal) {
	return voluntaryOf(voluntaryRows(text, year))
}

// voluntaryRows are the Firmenzahler totals and subsidies of a document text (kv_total, kv_subsidy,
// pv_total, pv_subsidy), the first printed of each kind, a joint KV/PV line split.
func voluntaryRows(text string, year int) map[string]decimal.Decimal {
	vol := map[string]decimal.Decimal{}
	for _, seg := range voluntarySegments(text) {
		voluntaryLine(codePrefixRe.ReplaceAllString(seg, ""), func(k string, v decimal.Decimal) {
			if _, seen := vol[k]; !seen {
				vol[k] = v.Abs()
			}
		})
	}
	splitJointVol(vol, year)
	return vol
}

// voluntaryOf is voluntaryFromText of the rows voluntaryRows read.
func voluntaryOf(vol map[string]decimal.Decimal) (kv, pv, kvTotal, pvTotal *decimal.Decimal) {
	read := func(k string) (share, total *decimal.Decimal) {
		t, ok := vol[k+"_total"]
		if !ok || t.IsZero() {
			return nil, nil
		}
		var sub *decimal.Decimal
		if v, ok := vol[k+"_subsidy"]; ok {
			sub = &v
		}
		return voluntaryShare(&t, sub), &t
	}
	kv, kvTotal = read("kv")
	pv, pvTotal = read("pv")
	return kv, pv, kvTotal, pvTotal
}

// correctVoluntary sets the KV/PV of an LLM reading from the Firmenzahler lines of its text where
// the reading has none or took the Gesamtbeitrag (employee and employer share, at least the printed
// total) for the employee's share. A share below the total (an SV block's own KV) stays, unless the
// text prints the employer's subsidy next to the total: then the member is a Firmenzahler, the SV
// block has no KV/PV of theirs, and a smaller reading is another field the model put there (a prose
// «PI 12,345», the RV, read as PV). It reports whether a value changed.
func correctVoluntary(p *PayslipData, text string) bool {
	vol := voluntaryRows(text, p.Period.Year())
	kv, pv, kvTotal, pvTotal := voluntaryOf(vol)
	firm := func(k string) bool { v, ok := vol[k+"_subsidy"]; return ok && v.IsPositive() }
	fix := func(cur **decimal.Decimal, share, total *decimal.Decimal, firm bool) bool {
		if share == nil {
			return false
		}
		c := *cur
		if !firm && c != nil && !c.IsZero() && c.Abs().LessThan(total.Sub(cent1)) {
			return false
		}
		if c != nil && c.Abs().Equal(*share) {
			return false
		}
		v := *share
		*cur = &v
		return true
	}
	a := fix(&p.KV, kv, kvTotal, firm("kv"))
	b := fix(&p.PV, pv, pvTotal, firm("pv"))
	return a || b
}

// sameAmount reports whether two amounts are both printed and equal up to the sign.
func sameAmount(a, b *decimal.Decimal) bool {
	return a != nil && b != nil && !b.IsZero() && a.Abs().Equal(b.Abs())
}
