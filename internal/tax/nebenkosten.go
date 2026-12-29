package tax

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	extrasport "github.com/siriusfreak/lifeholder/internal/taxextras/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// §35a from the Nebenkostenabrechnung (roadmap #4 / T12, ARCHITECTURE.md §9.34). A tenant may claim
// §35a for the services the landlord ordered and passed on in the Betriebskosten (BFH 20.04.2023,
// VI R 24/20): Hausmeister, Treppenhausreinigung, Gartenpflege, Winterdienst (haushaltsnahe
// Dienstleistungen, §35a Abs. 2) and Schornsteinfeger, Wartung, Reparaturen (Handwerkerleistungen,
// §35a Abs. 3), labour only (§35a Abs. 5 Satz 1). The tenant's labour share must come from the
// statement or the landlord's Bescheinigung; estimating it is not allowed (BMF 09.11.2016 Rn. 40).
// This file is pure: parsing a statement's transcription, the allocation to a tax year (Rn. 47/48)
// and the §556 Abs. 3 BGB deadlines. Storage, refresh and rules live in the other nebenkosten*.go
// files and rules_nebenkosten.go.

// The stored statements are taxextras's (taxextras/port); the core keeps the parsing and the
// calculation, with its methods on NKStatement.
type (
	NKClass      = extrasport.NKClass
	NKLineSource = extrasport.NKLineSource
	NKLine       = extrasport.NKLine
	NKParsed     = extrasport.NKParsed
	NKAllocation = extrasport.NKAllocation
)

const (
	NKHaushaltsnah       = extrasport.NKHaushaltsnah
	NKHandwerker         = extrasport.NKHandwerker
	NKFromCertificate    = extrasport.NKFromCertificate
	NKFromEInvoice       = extrasport.NKFromEInvoice
	NKFromStatement      = extrasport.NKFromStatement
	NKAllocAbrechnung    = extrasport.NKAllocAbrechnung
	NKAllocVorauszahlung = extrasport.NKAllocVorauszahlung
)

// NKStatement is a stored, parsed statement (tax_nebenkosten; taxextras/port).
type NKStatement extrasport.NKStatement

// nkCategory is the tax item category of a statement line's class.
func nkCategory(c NKClass) Category {
	if c == NKHandwerker {
		return CatHandwerker
	}
	return CatHaushaltsnah
}

// --- parsing ---

var (
	// A German money amount: 1.234,56 or 1234,56, optionally signed; not followed by % or a unit.
	nkAmountRe = regexp.MustCompile(`(^|[^\d,.])(-|−)?\s?(\d{1,3}(?:\.\d{3})+|\d+),(\d{2})(\d?)(\s?(?:€|eur\b|euro\b))?(\s?(%|m²|m2\b|qm\b|/|tage\b|monate\b|kwh\b|m³|m3\b|anteile?\b))?`)
	nkDateRe   = `(\d{1,2})\.(\d{1,2})\.(\d{4}|\d{2})`
	nkRangeRe  = regexp.MustCompile(nkDateRe + `\s*(?:-|–|—|bis(?:\s+zum)?)\s*` + nkDateRe)
	nkYearRe   = regexp.MustCompile(`(?:abrechnungsjahr|abrechnungszeitraum|wirtschaftsjahr|kalenderjahr|fuer das jahr|ueber das jahr|abrechnung)\s*:?\s*(20\d{2})\b`)
)

// nkAmounts returns the money amounts of a folded line, in order.
func nkAmounts(line string) []decimal.Decimal {
	var out []decimal.Decimal
	for _, m := range nkAmountRe.FindAllStringSubmatch(line, -1) {
		if m[5] != "" || m[7] != "" { // more decimals, a percentage, an area, a key: not money
			continue
		}
		v, err := decimal.NewFromString(strings.ReplaceAll(m[3], ".", "") + "." + m[4])
		if err != nil {
			continue
		}
		if m[2] != "" {
			v = v.Neg()
		}
		out = append(out, v)
	}
	return out
}

// nkDesc is a line's description: the raw line without its amounts, the delimiters of a
// transcribed table («| Wartungen | 12,69 | |») and its empty cells.
func nkDesc(raw string) string {
	s := nkAmountRe.ReplaceAllString(raw, "$1")
	var cells []string
	for c := range strings.SplitSeq(s, "|") {
		c = strings.Trim(strings.Join(strings.Fields(c), " "), " *_:€-–—")
		if c != "" && !strings.EqualFold(c, "eur") {
			cells = append(cells, c)
		}
	}
	return strings.Join(cells, " · ")
}

// nkSumLabel names a class total printed without a description.
var nkSumLabel = map[NKClass]string{
	NKHaushaltsnah: "Summe haushaltsnahe Dienstleistungen",
	NKHandwerker:   "Summe Handwerkerleistungen",
}

// nkClassWords are the words of a §35a class heading or total; a description of nothing else
// names only its class.
var nkClassWords = regexp.MustCompile(`summe|insgesamt|gesamt|zwischensumme|davon|aufwendungen|haushaltsnahe?[nrs]?|` +
	`dienstleistung(en)?|handwerkerleistung(en)?|beschaeftigungsverhaeltniss?e?|gemaess|gem\b|nach|fuer|estg|absatz|abs\b|` +
	`§|35 ?a|\b[23]\b|[()\[\].,:;/·-]`)

// nkClassOnly reports a description that names only a §35a class (a heading or its total).
func nkClassOnly(desc string) bool {
	return strings.TrimSpace(nkClassWords.ReplaceAllString(normText(desc), " ")) == ""
}

// nkKind is one keyword group of BMF 09.11.2016 Anlage 1 as it appears in a statement.
type nkKind struct {
	kind      string
	class     NKClass
	recurring bool
	words     []string
}

// nkKinds in match order (the first that matches wins). Excluded lines (public fees, consumption,
// meter reading, insurance, administration) never match: their words are stripped first.
var nkKinds = []nkKind{
	{"schornsteinfeger", NKHandwerker, true, []string{"schornsteinfeger", "kaminkehrer", "feuerstaettenschau", "immissionsmessung", "abgasmessung", "emissionsmessung"}},
	{"rauchwarnmelder", NKHandwerker, true, []string{"rauchwarnmelder", "rauchmelder"}},
	{"wartung", NKHandwerker, true, []string{"wartung", "pruefung", "inspektion", "dichtheit", "legionellen", "aufzug", "fahrstuhl", "feuerloescher", "rueckstau"}},
	{"reparatur", NKHandwerker, false, []string{"reparatur", "instandsetzung", "instandhaltung", "rohrreinigung", "abflussreinigung", "kanalreinigung", "dachrinne", "handwerker", "malerarbeiten", "notdienst"}},
	{"hausmeister", NKHaushaltsnah, true, []string{"hausmeister", "hauswart", "objektbetreuung", "hausbetreuung"}},
	{"winterdienst", NKHaushaltsnah, true, []string{"winterdienst", "schneeraeum", "schneebeseitigung", "streudienst", "glaettebekaempfung"}},
	{"gartenpflege", NKHaushaltsnah, true, []string{"gartenpflege", "gaertner", "gruenanlage", "gruenflaeche", "gartenarbeit", "aussenanlage", "baumpflege", "rasen"}},
	{"reinigung", NKHaushaltsnah, true, []string{"treppenhaus", "treppenreinigung", "hausreinigung", "gebaeudereinigung", "glasreinigung", "fensterreinigung", "tonnenreinigung", "muelltonnenreinigung", "reinigung", "abfallmanagement", "muellmanagement"}},
}

// nkExcluded are Anlage 1's «nicht begünstigt» Betriebskosten (and words that would otherwise hit a
// keyword): stripped from a line before matching.
var nkExcluded = []string{
	"strassenreinigung", "strassenreinigungsgebuehr", "muellabfuhr", "muellbeseitigung", "sperrmuell",
	"ablesung", "ablesedienst", "messdienst", "verbrauchserfassung", "abrechnungsdienst", "abrechnungskosten",
	"abrechnungsgebuehr", "geraetemiete", "zaehlermiete", "miete rauchwarnmelder", "miete rauchmelder",
	"mietgebuehr", "eichaustausch", "eichung", "aufzugnotruf", "aufzugsstrom", "aufzug strom", "allgemeinstrom",
	"wasserversorgung", "entwaesserung", "grundsteuer", "versicherung", "verwaltung", "kabel", "antenne",
	"brennstoff", "heizoel", "fernwaerme",
}

// nkClassify finds the kind of a folded line; ok is false for anything not §35a-eligible.
func nkClassify(line string) (nkKind, bool) {
	s := line
	// Renting the smoke detectors is not a service (Anlage 1: Gerätemiete); their check is.
	if strings.Contains(s, "miete") && !hasAny(s, []string{"wartung", "pruefung", "service", "inspektion"}) {
		s = strings.NewReplacer("rauchwarnmelder", " ", "rauchmelder", " ").Replace(s)
	}
	for _, w := range nkExcluded {
		s = strings.ReplaceAll(s, w, " ")
	}
	for _, k := range nkKinds {
		for _, w := range k.words {
			if strings.Contains(s, w) {
				return k, true
			}
		}
	}
	return nkKind{}, false
}

var (
	nkSumWords      = []string{"summe", "gesamt", "insgesamt", "zwischensumme", "total"}
	nkBalanceOwe    = []string{"nachzahlung", "nachforderung", "zu zahlender betrag", "zahlbetrag", "fehlbetrag", "restforderung", "zu ihren lasten"}
	nkBalanceCredit = []string{"guthaben", "erstattung", "rueckzahlung", "ueberzahlung", "zu ihren gunsten", "erstattungsbetrag"}
	// nkSectionEnd: lines that end the §35a part (the cost table, the result, the new advances).
	nkSectionEnd   = []string{"kostenart", "verteilerschluessel", "umlageschluessel", "heizkostenabrechnung", "nachzahlung", "guthaben", "vorauszahlung", "mit freundlichen"}
	nkAdvanceWords = []string{"vorauszahlung", "abschlagszahlung", "abschlaege", "geleistete zahlungen", "ihre zahlungen"}
)

func hasAny(s string, words []string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(s, w) })
}

// nkTableHeaderWords mark the cost table's header. A cost table may carry a §35a column («davon
// haushaltsnahe Dienstleistungen §35a»), but its rows are the tenant's cost shares, often with the
// column blank: such a table is not a Bescheinigung, and its rows stay «labour unknown» (BMF
// 09.11.2016 Rn. 40 forbids estimating the labour from the cost).
var nkTableHeaderWords = []string{"kostenart", "gesamtkosten", "verteilerschluessel", "umlageschluessel", "ihr anteil",
	"ihre kosten", "ihr kostenanteil"}

// nkPublicWalk are the Straßenreinigung / Winterdienst words of a certified section: since BMF
// 01.09.2021 (IV C 8 - S 2296-b/21/10002 :001, Anlage 1 after BFH 13.05.2020, VI R 4/18) the cleaning
// and winter service of the public Gehweg is haushaltsnah, the Fahrbahn not. In the cost table the
// public Straßenreinigung fee stays out (it does not state the Gehweg labour); when the landlord
// certifies it in the §35a section, it is taken.
var nkPublicWalk = []string{"strassenreinigung", "gehweg", "buergersteig"}

// nkSectionStart reports a heading of the §35a part: «Bescheinigung nach §35a EStG», «haushaltsnahe
// Dienstleistungen», «Handwerkerleistungen», «Aufwendungen nach § 35a». A heading carries no amounts
// (a cost row «Hausmeister (haushaltsnahe Dienstleistung) 6.000,00 362,50» is not one) and is not
// the cost table's header.
func nkSectionStart(s string, hasAmounts bool) bool {
	if hasAmounts || hasAny(s, nkTableHeaderWords) {
		return false
	}
	return strings.Contains(s, "35a") || strings.Contains(s, "35 a estg") || strings.Contains(s, "haushaltsnah") ||
		strings.Contains(s, "handwerkerleistung")
}

// nkGroup is the class a §35a heading line names (haushaltsnah or Handwerker), if any.
func nkGroup(s string) (NKClass, bool) {
	hh := strings.Contains(s, "haushaltsnah") || strings.Contains(s, "abs. 2") || strings.Contains(s, "abs.2")
	hw := strings.Contains(s, "handwerkerleistung") || strings.Contains(s, "abs. 3") || strings.Contains(s, "abs.3")
	switch {
	case hh && hw:
		return "", true // a heading naming both: the rows decide
	case hw:
		return NKHandwerker, true
	case hh:
		return NKHaushaltsnah, true
	}
	return "", false
}

// nkOther is the other §35a class.
func nkOther(c NKClass) NKClass {
	if c == NKHaushaltsnah {
		return NKHandwerker
	}
	return NKHaushaltsnah
}

// nkCertRow is a row of the §35a section with the class of the heading it was printed under.
type nkCertRow struct {
	printed NKClass
	line    NKLine
}

// nkCertSum is a class total of the §35a section; named: the line itself names the class (not only
// its heading).
type nkCertSum struct {
	line  NKLine
	named bool
}

// ParseStatement reads a Neben-/Betriebskostenabrechnung. text is the transcription; items are the
// extraction's line items (an e-invoice's carry the work-time flag). The §35a section wins: its
// last amount per line is the tenant's labour share (the BMF Anlage 2 layout: Gesamtbetrag, nicht
// zu berücksichtigende Aufwendungen, Arbeitskosten, Anteil des Mieters). Every certified row counts
// (a known service by its own class, BMF Anlage 1; another row by its heading's class), and a class
// total the section prints is reconciled with the rows. Without the section, an e-invoice's labour
// lines; without those, the cost table's eligible lines with the labour unknown.
func ParseStatement(text string, items []NKItem) NKParsed {
	var p NKParsed
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	folded := make([]string, len(lines))
	for i, l := range lines {
		folded[i] = strings.Join(strings.Fields(fold(l)), " ")
	}
	p.PeriodFrom, p.PeriodTo = nkPeriod(folded)
	p.Balance, p.Advances = nkBalance(folded)

	var rows []nkCertRow
	sums := map[NKClass][]nkCertSum{}
	var table []NKLine
	inSection := false
	var group NKClass
	for i, s := range folded {
		if s == "" {
			continue
		}
		amounts := nkAmounts(s)
		if nkSectionStart(s, len(amounts) > 0) {
			inSection, group = true, ""
			if g, ok := nkGroup(s); ok {
				group = g
			}
			continue
		}
		if inSection && (hasAny(s, nkSectionEnd) || hasAny(s, nkTableHeaderWords)) {
			inSection, group = false, ""
		}
		if len(amounts) == 0 {
			continue
		}
		last := amounts[len(amounts)-1]
		k, ok := nkClassify(s)
		desc := nkDesc(lines[i])
		if inSection {
			if !last.IsPositive() {
				continue
			}
			printed, named := group, false
			if g, gok := nkGroup(s); gok && g != "" {
				printed, named = g, true
			}
			lab := last
			cert := func(kind string, class NKClass, recurring bool) {
				rows = append(rows, nkCertRow{printed: printed, line: NKLine{Desc: truncate(desc, 120), Kind: kind, Class: class,
					Amount: lab, Labour: &lab, Recurring: recurring, Source: NKFromCertificate}})
			}
			// A row naming nothing but its class («Haushaltsnahe Dienstleistungen 577,58», a table's
			// «| | 577,58 |») is the class's subtotal: it is reconciled with the rows, never counted as
			// one of them.
			classOnly := !ok && (desc == "" || nkClassOnly(desc))
			switch {
			case hasAny(s, nkSumWords) || classOnly:
				if printed == "" {
					break
				}
				// A total under a heading that does not name its class is the class total only
				// while no other class has been read (else it is the section's grand total).
				if !named && (slices.ContainsFunc(rows, func(r nkCertRow) bool { return r.printed != printed }) ||
					len(sums[nkOther(printed)]) > 0) {
					break
				}
				sumDesc := desc
				if sumDesc == "" { // a table's bare subtotal row: name it by its class
					sumDesc = nkSumLabel[printed]
				}
				sums[printed] = append(sums[printed], nkCertSum{named: named, line: NKLine{Desc: truncate(sumDesc, 120),
					Kind: "sum", Class: printed, Amount: lab, Labour: &lab, Recurring: printed == NKHaushaltsnah,
					Source: NKFromCertificate}})
			case ok:
				cert(k.kind, k.class, k.recurring) // BMF Anlage 1 decides the class, not the heading
			case hasAny(s, nkPublicWalk):
				cert("strassenreinigung", NKHaushaltsnah, true)
			case printed != "" && !hasAny(s, nkExcluded) && !hasAny(s, nkAdvanceWords):
				cert("other", printed, printed == NKHaushaltsnah)
			}
			continue
		}
		if !ok || hasAny(s, nkSumWords) || !last.IsPositive() {
			continue
		}
		ln := NKLine{Desc: truncate(desc, 120), Kind: k.kind, Class: k.class, Amount: last, Recurring: k.recurring,
			Source: NKFromStatement}
		if hasAny(s, []string{"arbeitskosten", "lohnkosten", "lohnanteil", "arbeitsanteil", "davon lohn"}) && len(amounts) >= 2 {
			// «Hausmeister 600,00 davon Lohnanteil 480,00»: the cost first, the labour last.
			ln.Amount = amounts[0]
			lab := last
			ln.Labour = &lab
		}
		table = append(table, ln)
	}
	p.Lines = nkReconcile(rows, sums)
	if len(p.Lines) > 0 {
		p.HasCertificate = true
		return p
	}
	if el := nkFromItems(items); len(el) > 0 {
		p.Lines = el
		return p
	}
	if len(table) == 0 {
		table = nkItemsTable(items)
	}
	p.Lines = table
	return p
}

// nkReconcile turns the certified rows and class totals into lines. Per printed class: rows only →
// the rows; a total only → the total; both → the rows, plus the rest of a total the line names
// when the rows add up to less (a certified service the parser does not know), or the total alone
// when the rows add up to more (the landlord's total stands). Rows under a heading naming both
// classes are taken as they are.
func nkReconcile(rows []nkCertRow, sums map[NKClass][]nkCertSum) []NKLine {
	var out []NKLine
	for _, c := range []NKClass{NKHaushaltsnah, NKHandwerker} {
		var mine []NKLine
		got := decimal.Zero
		for _, r := range rows {
			if r.printed == c {
				mine = append(mine, r.line)
				got = got.Add(*r.line.Labour)
			}
		}
		ss := sums[c]
		switch {
		case len(ss) == 0:
			out = append(out, mine...)
		case len(mine) == 0:
			out = append(out, ss[0].line)
		default:
			total := *ss[0].line.Labour
			switch {
			case !ss[0].named || got.Equal(total):
				out = append(out, mine...)
			case got.LessThan(total):
				rest := total.Sub(got)
				out = append(out, mine...)
				out = append(out, NKLine{Desc: "übrige bescheinigte Leistungen (Summe " + strings.Replace(total.StringFixed(2), ".", ",", 1) + " €)", Kind: "other",
					Class: c, Amount: rest, Labour: &rest, Recurring: c == NKHaushaltsnah, Source: NKFromCertificate})
			default:
				out = append(out, ss[0].line)
			}
		}
	}
	for _, r := range rows {
		if r.printed == "" {
			out = append(out, r.line)
		}
	}
	return out
}

// NKItem is an extraction line item of a statement.
type NKItem struct {
	Desc    string
	Amount  *decimal.Decimal
	Labour  *bool
	Net     bool
	VATRate *decimal.Decimal
}

// nkFromItems reads an e-invoice's work-time lines: their (gross) amount is the labour.
func nkFromItems(items []NKItem) []NKLine {
	var out []NKLine
	for _, it := range items {
		if it.Labour == nil || !*it.Labour || it.Amount == nil || !it.Amount.IsPositive() {
			continue
		}
		k, ok := nkClassify(strings.Join(strings.Fields(fold(it.Desc)), " "))
		if !ok {
			k = nkKind{kind: "other", class: NKHandwerker}
		}
		amt := *it.Amount
		if it.Net && it.VATRate != nil {
			amt = amt.Mul(decimal.NewFromInt(100).Add(*it.VATRate)).Div(decimal.NewFromInt(100)).Round(2)
		}
		lab := amt
		out = append(out, NKLine{Desc: truncate(it.Desc, 120), Kind: k.kind, Class: k.class, Amount: amt, Labour: &lab,
			Recurring: k.recurring, Source: NKFromEInvoice})
	}
	return out
}

// nkItemsTable reads eligible cost lines from the extraction's items when the transcription gave none.
func nkItemsTable(items []NKItem) []NKLine {
	var out []NKLine
	for _, it := range items {
		if it.Amount == nil || !it.Amount.IsPositive() {
			continue
		}
		s := strings.Join(strings.Fields(fold(it.Desc)), " ")
		k, ok := nkClassify(s)
		if !ok || hasAny(s, nkSumWords) {
			continue
		}
		out = append(out, NKLine{Desc: truncate(it.Desc, 120), Kind: k.kind, Class: k.class, Amount: *it.Amount,
			Recurring: k.recurring, Source: NKFromStatement})
	}
	return out
}

func nkDate(d, m, y string) (time.Time, bool) {
	di, err1 := strconv.Atoi(d)
	mi, err2 := strconv.Atoi(m)
	yi, err3 := strconv.Atoi(y)
	if err1 != nil || err2 != nil || err3 != nil || mi < 1 || mi > 12 || di < 1 || di > 31 {
		return time.Time{}, false
	}
	if yi < 100 {
		yi += 2000
	}
	t := time.Date(yi, time.Month(mi), di, 0, 0, 0, 0, time.UTC)
	if t.Day() != di {
		return time.Time{}, false
	}
	return t, true
}

// nkPeriod finds the Abrechnungszeitraum: a date range on a line naming the period (else the first
// range of at least ~10 months), else «Abrechnungsjahr 2025» as the calendar year.
func nkPeriod(folded []string) (*time.Time, *time.Time) {
	var fallback [2]*time.Time
	for _, s := range folded {
		for _, m := range nkRangeRe.FindAllStringSubmatch(s, -1) {
			from, ok1 := nkDate(m[1], m[2], m[3])
			to, ok2 := nkDate(m[4], m[5], m[6])
			if !ok1 || !ok2 || !to.After(from) || to.Sub(from) > 400*24*time.Hour {
				continue
			}
			named := hasAny(s, []string{"zeitraum", "abrechnungsjahr", "abrechnungsperiode", "wirtschaftsjahr", "abrechnung fuer", "abrechnung vom", "abrechnung ueber", "nutzungszeitraum"})
			if named {
				return &from, &to
			}
			if fallback[0] == nil && to.Sub(from) >= 300*24*time.Hour {
				fallback = [2]*time.Time{&from, &to}
			}
		}
	}
	if fallback[0] != nil {
		return fallback[0], fallback[1]
	}
	for _, s := range folded {
		if m := nkYearRe.FindStringSubmatch(s); m != nil {
			y, _ := strconv.Atoi(m[1])
			from := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
			to := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
			return &from, &to
		}
	}
	return nil, nil
}

// nkBalance finds the result (Nachzahlung positive, Guthaben negative) and the advances paid.
func nkBalance(folded []string) (balance, advances *decimal.Decimal) {
	for _, s := range folded {
		amounts := nkAmounts(s)
		if len(amounts) == 0 {
			continue
		}
		signed := amounts[len(amounts)-1]
		last := signed.Abs()
		owe, credit := hasAny(s, nkBalanceOwe), hasAny(s, nkBalanceCredit)
		switch {
		case balance == nil && owe && !strings.Contains(s, "vorauszahlung") && (credit || signed.IsNegative()):
			// «Ergebnis Nachzahlung (+) / Guthaben (-): -85,40 €», «Nachzahlung: -85,40»: the sign
			// decides.
			v := signed
			balance = &v
		case balance == nil && owe && !strings.Contains(s, "vorauszahlung"):
			balance = &last
		case balance == nil && credit:
			v := last.Neg()
			balance = &v
		case advances == nil && hasAny(s, nkAdvanceWords) && !hasAny(s, []string{"neue", "kuenftig", "ab dem", "ab "}):
			advances = &last
		}
	}
	return balance, advances
}

// --- allocation (BMF 09.11.2016 Rn. 47/48) ---

// NKYearShare is what a statement adds to one tax year.
type NKYearShare struct {
	// Labour known (certificate or e-invoice), per class.
	Labour map[NKClass]decimal.Decimal
	// Cost of eligible lines whose labour is not stated, per class (needs the Bescheinigung).
	Unknown map[NKClass]decimal.Decimal
	Lines   int
}

// Empty reports a year the statement adds nothing to.
func (y NKYearShare) Empty() bool { return y.Lines == 0 }

// IssueYear is the year of the statement (Rn. 47: one-off work, and everything under the
// «abrechnung» choice): the issue date, else when it arrived, else the year after the period.
func (st NKStatement) IssueYear() int {
	switch {
	case st.IssuedOn != nil:
		return st.IssuedOn.Year()
	case st.ReceivedManual != nil:
		return st.ReceivedManual.Year()
	case st.ReceivedOn != nil:
		return st.ReceivedOn.Year()
	case st.PeriodTo != nil:
		return st.PeriodTo.Year() + 1
	}
	return 0
}

// Years lists the tax years the statement adds to, ascending.
func (st NKStatement) Years() []int {
	var out []int
	for _, l := range st.Lines {
		for y := range st.lineYears(l) {
			if !slices.Contains(out, y) {
				out = append(out, y)
			}
		}
	}
	slices.Sort(out)
	return out
}

// lineYears splits a line's amount over years: recurring lines under «vorauszahlung» by the months
// of the period in each year (cents, the remainder to the last year), anything else in the issue
// year. The value is the share of the line (sums to 1).
func (st NKStatement) lineYears(l NKLine) map[int]decimal.Decimal {
	one := map[int]decimal.Decimal{st.IssueYear(): decimal.NewFromInt(1)}
	if st.Allocation != NKAllocVorauszahlung || !l.Recurring || st.PeriodFrom == nil || st.PeriodTo == nil {
		return one
	}
	months := map[int]int{}
	total := 0
	for m := time.Date(st.PeriodFrom.Year(), st.PeriodFrom.Month(), 1, 0, 0, 0, 0, time.UTC); !m.After(*st.PeriodTo); m = m.AddDate(0, 1, 0) {
		months[m.Year()]++
		total++
	}
	if total == 0 {
		return one
	}
	out := map[int]decimal.Decimal{}
	for y, n := range months {
		out[y] = decimal.NewFromInt(int64(n)).Div(decimal.NewFromInt(int64(total)))
	}
	return out
}

// splitAmount gives year its part of v by the line's year shares, in cents; the last year of the
// split takes the rounding remainder so the parts add up to v.
func (st NKStatement) splitAmount(l NKLine, v decimal.Decimal, year int) (decimal.Decimal, bool) {
	shares := st.lineYears(l)
	if _, ok := shares[year]; !ok {
		return decimal.Zero, false
	}
	years := make([]int, 0, len(shares))
	for y := range shares {
		years = append(years, y)
	}
	slices.Sort(years)
	rest := v
	for _, y := range years {
		part := v.Mul(shares[y]).Round(2)
		if y == years[len(years)-1] {
			part = rest
		}
		if y == year {
			return part, true
		}
		rest = rest.Sub(part)
	}
	return decimal.Zero, false
}

// Share returns what the statement adds to year.
func (st NKStatement) Share(year int) NKYearShare {
	out := NKYearShare{Labour: map[NKClass]decimal.Decimal{}, Unknown: map[NKClass]decimal.Decimal{}}
	for _, l := range st.Lines {
		if l.Labour != nil {
			part, ok := st.splitAmount(l, *l.Labour, year)
			if !ok {
				continue
			}
			out.Labour[l.Class] = out.Labour[l.Class].Add(part)
			out.Lines++
			continue
		}
		part, ok := st.splitAmount(l, l.Amount, year)
		if !ok {
			continue
		}
		out.Unknown[l.Class] = out.Unknown[l.Class].Add(part)
		out.Lines++
	}
	return out
}

// NeedsCertificate reports eligible lines whose labour share the statement does not state.
func (st NKStatement) NeedsCertificate() bool {
	return slices.ContainsFunc(st.Lines, func(l NKLine) bool { return l.Labour == nil })
}

// --- §556 Abs. 3 BGB ---

// AbrechnungDue is the last day the statement may reach the tenant: the end of the twelfth month
// after the period (§556 Abs. 3 Satz 2 BGB). The later reading (end of that month) is taken, so a
// statement is only called late when it is late under any reading.
func (st NKStatement) AbrechnungDue(p NebenkostenParams) *time.Time {
	if st.PeriodTo == nil {
		return nil
	}
	m := region.AddMonthsClamped(*st.PeriodTo, int(p.AbrechnungsfristMonths.Value.IntPart()))
	end := time.Date(m.Year(), m.Month()+1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	return &end
}

// Zugang is the earliest day the statement can have reached the tenant: the day the person entered,
// else the issue date (it cannot arrive before), else when lifeholder got it.
func (st NKStatement) Zugang() *time.Time {
	switch {
	case st.ReceivedManual != nil:
		return st.ReceivedManual
	case st.IssuedOn != nil:
		return st.IssuedOn
	}
	return st.ReceivedOn
}

// ObjectionDue is the last day for the tenant's Einwendungen (§556 Abs. 3 Satz 5 BGB): twelve
// months after Zugang to the day (§188 Abs. 2 BGB). The earlier reading is taken (some courts end
// it with the month), so the tenant never relies on a day that might be too late.
func (st NKStatement) ObjectionDue(p NebenkostenParams) *time.Time {
	z := st.Zugang()
	if z == nil {
		return nil
	}
	d := region.AddMonthsClamped(*z, int(p.EinwendungsfristMonths.Value.IntPart()))
	return &d
}

// NKLateness is how sure a statement came after the §556 deadline.
type NKLateness string

const (
	NKOnTime    NKLateness = ""
	NKLate      NKLateness = "late"       // issued (or received, as entered) after the deadline
	NKMaybeLate NKLateness = "late_check" // it reached lifeholder after the deadline; the Zugang decides
)

// nkPostMargin: a statement issued at least this long before the deadline is taken to have arrived
// in time (post takes days, not weeks); only one issued closer to the deadline and reaching
// lifeholder after it is «late_check». Not law: a plausibility margin (§9.34).
const nkPostMargin = 14 * 24 * time.Hour

// nkArchiveAfter: without an issue date, a statement that reached lifeholder more than this long
// after the deadline is an archive upload (onboarding), not a hint of a late Zugang; the person can
// still enter the actual Zugang.
const nkArchiveAfter = 92 * 24 * time.Hour

// Lateness compares the statement's arrival with AbrechnungDue. «late» only when certain (issued, or
// received as entered, after the deadline); «late_check» when the issue date is unknown or close to
// the deadline and the statement reached lifeholder after it.
func (st NKStatement) Lateness(p NebenkostenParams) NKLateness {
	due := st.AbrechnungDue(p)
	if due == nil {
		return NKOnTime
	}
	switch {
	case st.ReceivedManual != nil:
		if st.ReceivedManual.After(*due) {
			return NKLate
		}
		return NKOnTime
	case st.IssuedOn != nil && st.IssuedOn.After(*due):
		return NKLate
	case st.ReceivedOn == nil || !st.ReceivedOn.After(*due):
		return NKOnTime
	case st.IssuedOn != nil && due.Sub(*st.IssuedOn) >= nkPostMargin:
		return NKOnTime // issued well before the deadline: only the upload was late
	case st.IssuedOn == nil && st.ReceivedOn.Sub(*due) > nkArchiveAfter:
		return NKOnTime
	}
	return NKMaybeLate
}

// Nachzahlung is the amount the tenant owes by the statement (zero for a Guthaben or unknown).
func (st NKStatement) Nachzahlung() decimal.Decimal {
	if st.Balance == nil || !st.Balance.IsPositive() {
		return decimal.Zero
	}
	return *st.Balance
}

// PeriodLabel is «01.01.2025–31.12.2025» (or the issue year when the period is unknown).
func (st NKStatement) PeriodLabel() string {
	if st.PeriodFrom != nil && st.PeriodTo != nil {
		return st.PeriodFrom.Format("02.01.2006") + "–" + st.PeriodTo.Format("02.01.2006")
	}
	if y := st.IssueYear(); y > 0 {
		return strconv.Itoa(y)
	}
	return "?"
}
