package dunning

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
)

// Reading a letter (deterministic, no LLM): whether a German text is a payment reminder, a Mahnung,
// a debt-collection or lawyer's letter or a court order, and what it claims. The document's
// transcription or the mail's subject and body come in; the facts go into the owner's private row.
// The code moved here unchanged from internal/dunning/parse.go (K9b).

// The register's stages (dunninglaw).
const (
	StageReminder         = dunninglaw.StageReminder
	StageMahnung          = dunninglaw.StageMahnung
	StageInkasso          = dunninglaw.StageInkasso
	StageLawyer           = dunninglaw.StageLawyer
	StageCourtOrder       = dunninglaw.StageCourtOrder
	StageEnforcementOrder = dunninglaw.StageEnforcementOrder
)

// The law's types (dunninglaw).
type (
	ReadInput = dunninglaw.ReadInput
	Facts     = dunninglaw.Facts
)

// court reports whether the stage is a court's order (a hard two-week deadline).
func court(stage string) bool { return dunninglaw.Court(stage) }

// collecting reports whether a third party collects (Inkasso or lawyer): RVG fees may be claimed.
func collecting(stage string) bool { return dunninglaw.Collecting(stage) }

// headLen is how much of the text decides the classification: the subject line and letterhead.
const headLen = 1500

var (
	// Court orders: the official forms name the Antragsgegner and the court; an Inkasso letter that
	// only threatens a Mahnbescheid («beantragen», «einleiten») names neither.
	reEnforcement = regexp.MustCompile(`(?i)\bvollstreckungsbescheid\b`)
	reCourtOrder  = regexp.MustCompile(`(?i)\bmahnbescheid\b`)
	reCourtForm   = regexp.MustCompile(`(?i)\bantragsgegner(in)?\b`)
	reCourt       = regexp.MustCompile(`(?i)\b(amtsgericht|mahngericht|zentrales\s+mahngericht)\b`)
	reThreat      = regexp.MustCompile(`(?i)mahnbescheid[^.\n]{0,60}\b(beantragen|einleiten|erwirken|droht|beantragt\s+werden)`)

	reInkasso = regexp.MustCompile(`(?i)(inkasso|forderungsmanagement|forderungseinzug|debt\s+collection|collection\s+agency|` +
		`\b(eos\s+(kss|deutschland|investment)|riverty|arvato\s+infoscore|infoscore|intrum|pair\s+finance|creditreform|coeo|` +
		`lowell|b(ü|ue)rgel|debcon|seghorn|alektum|collectia|paigo|proceed\s+collection|real\s+solution)\b)`)
	reLawyer      = regexp.MustCompile(`(?i)\b(rechtsanw(a|ä|ae)lt(in|e)?|rechtsanw(ä|ae)lte|anwaltskanzlei|kanzlei)\b`)
	reLawyerClaim = regexp.MustCompile(`(?i)\b(mandant(in|schaft)?|vertreten|in\s+vollmacht|forderung)\b`)
	reMahnung     = regexp.MustCompile(`(?i)(\b([1-3])\.\s*mahnung\b|\b(erste|zweite|dritte|letzte)\s+mahnung\b|\bmahnung\b|\bmahnstufe\s*([1-3])\b|` +
		`\bzahlungsaufforderung\b|\bletzte\s+zahlungsaufforderung\b|\bfinal\s+(payment\s+)?(reminder|notice)\b|\bzahlungsverzug\b)`)
	reReminder = regexp.MustCompile(`(?i)(\bzahlungserinnerung\b|\bpayment\s+reminder\b|\berinnerung\b[^.\n]{0,40}\b(zahlung|rechnung|offen)|` +
		`\b(rechnung|betrag|zahlung)\b[^.\n]{0,40}\b(noch\s+offen|überfällig|ueberfaellig|ausstehend)\b|\boverdue\b[^.\n]{0,30}\b(invoice|payment|balance)\b)`)
	// Not a letter to the reader about their debt: newsletters, ads, own dunning runs as a business,
	// a bank's statement, the reader dunning someone else.
	reNoise = regexp.MustCompile(`(?i)(newsletter|abmelden|unsubscribe|webinar|rabatt|gutschein|angebot\s+der\s+woche|` +
		`warenkorb|ihr\s+paket|sendungsverfolgung|kontoauszug|stellenangebot|mahnwesen\s+(software|automatisieren))`)
	// Public creditors: AO (§ 228 AO: five years), Verwaltungsvollstreckung, Rundfunkbeitrag.
	rePublic = regexp.MustCompile(`(?i)\b(finanzamt|finanzkasse|beitragsservice|rundfunkbeitrag|bundeskasse|landeskasse|landeshauptkasse|` +
		`hauptzollamt|zollamt|bu(ß|ss)geldstelle|bu(ß|ss)geldbescheid|stadtkasse|amtskasse|bezirksamt|ordnungsamt|familienkasse|` +
		`jobcenter|agentur\s+f(ü|ue)r\s+arbeit|deutsche\s+rentenversicherung|kasse\.hamburg)\b`)
	reLevelWord = map[string]int{"erste": 1, "zweite": 2, "dritte": 3, "letzte": 3}
)

// Classify says whether the text is a dunning letter, at which stage and level. The subject and
// the head decide (a Mahnung says so at the top); court orders and Inkasso may sit anywhere.
func Classify(subject, text string) (stage string, level int, ok bool) {
	head := subject + "\n" + cut(text, headLen)
	all := subject + "\n" + text
	if reNoise.MatchString(subject) {
		return "", 0, false
	}
	switch {
	case reEnforcement.MatchString(head) && reCourtForm.MatchString(all) && reCourt.MatchString(all):
		return StageEnforcementOrder, 0, true
	case reCourtOrder.MatchString(head) && reCourtForm.MatchString(all) && reCourt.MatchString(all) && !reThreat.MatchString(head):
		return StageCourtOrder, 0, true
	}
	dun := reMahnung.FindStringSubmatch(head)
	rem := reReminder.MatchString(head)
	if dun == nil && !rem && !reInkasso.MatchString(head) {
		return "", 0, false
	}
	if reNoise.MatchString(cut(text, 400)) && dun == nil {
		return "", 0, false
	}
	switch {
	case reInkasso.MatchString(head) && (dun != nil || rem || moneyRe.MatchString(all)):
		return StageInkasso, 0, true
	case reLawyer.MatchString(head) && reLawyerClaim.MatchString(all) && (dun != nil || rem):
		return StageLawyer, 0, true
	case dun != nil:
		return StageMahnung, mahnLevel(dun), true
	case rem:
		return StageReminder, 0, true
	}
	return "", 0, false
}

func mahnLevel(m []string) int {
	switch {
	case m[2] != "":
		n, _ := strconv.Atoi(m[2])
		return n
	case m[3] != "":
		return reLevelWord[strings.ToLower(m[3])]
	case m[4] != "":
		n, _ := strconv.Atoi(m[4])
		return n
	}
	low := strings.ToLower(m[0])
	if strings.Contains(low, "letzte") || strings.Contains(low, "final") {
		return 3
	}
	return 0
}

// ---- amounts ----

// moneyRe is a German («1.234,56 €», «EUR 12,50») or English («123.45 EUR») amount; group 1 is the
// number.
var moneyRe = regexp.MustCompile(`(?i)(?:€|eur)?\s*(\d{1,3}(?:[.\s]\d{3})+,\d{2}|\d{1,3}(?:,\d{3})+\.\d{2}|\d+,\d{2}|\d+\.\d{2})\s*(?:€|eur\b)?`)

// parseMoney reads «1.234,56», «12,50», «1,234.56» or «12.50».
func parseMoney(s string) (decimal.Decimal, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	switch {
	case strings.Contains(s, ","):
		if i := strings.LastIndex(s, ","); len(s)-i == 3 && !strings.Contains(s[i:], ".") {
			s = strings.ReplaceAll(s[:i], ".", "") + "." + s[i+1:]
		} else {
			s = strings.ReplaceAll(s, ",", "")
		}
	}
	d, err := decimal.NewFromString(s)
	if err != nil || d.IsNegative() || d.GreaterThan(decimal.NewFromInt(10_000_000)) {
		return decimal.Zero, false
	}
	return d, true
}

// Line labels, the most specific first: a total line («Gesamtforderung») must not count as the
// principal («Forderung»).
var (
	lblTotal = regexp.MustCompile(`(?i)(gesamtforderung|gesamtbetrag|gesamtsumme|forderungssumme|zu\s+zahlende[rn]?\s+betrag|` +
		`zahlbetrag|offene[rn]?\s+gesamtbetrag|insgesamt|summe|total\s+(amount\s+)?due|amount\s+due|total)`)
	lblPrincipal = regexp.MustCompile(`(?i)(hauptforderung|ursprungsforderung|urspr(ü|ue)ngliche\s+forderung|forderungsbetrag|rechnungsbetrag|` +
		`offene[rn]?\s+(rechnungs)?betrag|offene[rn]?\s+saldo|offener\s+posten|r(ü|ue)ckstand|outstanding\s+(amount|balance)|invoice\s+amount|` +
		`betrag\s+der\s+rechnung|forderung\s+aus)`)
	lblDunning = regexp.MustCompile(`(?i)(mahngeb(ü|ue)hr(en)?|mahnkosten|mahnspesen|mahnpauschale|reminder\s+fee|late\s+(payment\s+)?fee)`)
	// The 40 € of § 288 Abs. 5 BGB (only against businesses).
	lblFlat40      = regexp.MustCompile(`(?i)(verzugspauschale|pauschale\s+(nach|gem(\.|ä(ß|ss)|aess))\s*§\s*288|§\s*288\s*abs\.?\s*5)`)
	lblCollection  = regexp.MustCompile(`(?i)(inkassokosten|inkassogeb(ü|ue)hr(en)?|inkassoverg(ü|ue)tung|collection\s+(fee|costs?))`)
	lblCollectPart = regexp.MustCompile(`(?i)(gesch(ä|ae)ftsgeb(ü|ue)hr|rechtsanwaltskosten|anwaltskosten|rechtsanwaltsverg(ü|ue)tung|` +
		`auslagenpauschale|post-\s+und\s+telekommunikation|kostenpauschale|nr\.?\s*(2300|7002)\s*vv)`)
	lblVAT      = regexp.MustCompile(`(?i)(umsatzsteuer|mehrwertsteuer|mwst|ust\.?)\b`)
	lblInterest = regexp.MustCompile(`(?i)(verzugszinsen|zinsen|interest)`)
	lblOther    = regexp.MustCompile(`(?i)(r(ü|ue)cklastschrift|bankgeb(ü|ue)hr|bankkosten|adressermittlung|ermittlungskosten|auskunftskosten|` +
		`kontof(ü|ue)hrung|sonstige\s+kosten|nebenkosten\s+der\s+forderung|kontoabfrage)`)
	reRate     = regexp.MustCompile(`(\d{1,2}(?:[.,]\d{1,3})?)\s*%`)
	reIncluded = regexp.MustCompile(`(?i)\b(davon|darin|inkl\.?|inklusive|enthalten|incl\.?|including)\b`)
)

type amounts struct {
	total, principal, dunning, collection, collectPart, interest, other *decimal.Decimal
	rate                                                                *decimal.Decimal
	flat40                                                              bool
}

func addTo(p **decimal.Decimal, v decimal.Decimal) {
	if *p == nil {
		*p = &v
		return
	}
	s := (*p).Add(v)
	*p = &s
}

func setMax(p **decimal.Decimal, v decimal.Decimal) {
	if *p == nil || v.GreaterThan(**p) {
		*p = &v
	}
}

// reNotMoney masks what looks like an amount but is none: dates («01.02.2026»), rates («5,12 %»),
// paragraphs («§ 13,5»).
var reNotMoney = regexp.MustCompile(`\d{1,2}\.\d{1,2}\.\d{2,4}|\d+(?:[.,]\d+)?\s*%|§\s*\d+[a-z]?`)

// lineAmount is the last amount on the line (the column of a table), else the next line's first.
func lineAmount(lines []string, i int) (decimal.Decimal, bool) {
	ms := moneyRe.FindAllStringSubmatch(reNotMoney.ReplaceAllString(lines[i], " "), -1)
	if len(ms) > 0 {
		return parseMoney(ms[len(ms)-1][1])
	}
	if i+1 < len(lines) {
		next := reNotMoney.ReplaceAllString(lines[i+1], " ")
		if m := moneyRe.FindStringSubmatch(next); m != nil && !anyLabel(lines[i+1]) {
			return parseMoney(m[1])
		}
	}
	return decimal.Zero, false
}

func anyLabel(l string) bool {
	for _, re := range []*regexp.Regexp{lblTotal, lblPrincipal, lblDunning, lblCollection, lblCollectPart, lblInterest, lblOther} {
		if re.MatchString(l) {
			return true
		}
	}
	return false
}

func readAmounts(text string) amounts {
	var a amounts
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if len(l) > 240 { // running prose, not a table row
			continue
		}
		v, ok := lineAmount(lines, i)
		if lblFlat40.MatchString(l) {
			a.flat40 = true
			if ok {
				addTo(&a.other, v)
			}
			continue
		}
		if !ok || v.IsZero() {
			continue
		}
		switch {
		case lblTotal.MatchString(l) && !lblDunning.MatchString(l) && !lblCollection.MatchString(l):
			setMax(&a.total, v)
		case lblDunning.MatchString(l):
			addTo(&a.dunning, v)
		case lblCollection.MatchString(l):
			setMax(&a.collection, v)
		case lblCollectPart.MatchString(l) || (lblVAT.MatchString(l) && !lblPrincipal.MatchString(l)):
			if !reIncluded.MatchString(l) { // «davon Auslagenpauschale»: already in the line above
				addTo(&a.collectPart, v)
			}
		case lblInterest.MatchString(l):
			addTo(&a.interest, v)
			if m := reRate.FindStringSubmatch(l); m != nil {
				if r, err := decimal.NewFromString(strings.ReplaceAll(m[1], ",", ".")); err == nil && r.IsPositive() {
					a.rate = &r
				}
			}
		case lblOther.MatchString(l):
			addTo(&a.other, v)
		case lblPrincipal.MatchString(l):
			if a.principal == nil {
				a.principal = &v
			}
		}
	}
	switch {
	case a.collection == nil:
		a.collection = a.collectPart
	case a.collectPart != nil && !a.collectPart.Sub(*a.collection).Abs().LessThan(decimal.RequireFromString("0.02")):
		// «Inkassokosten (Geschäftsgebühr)» and «Auslagenpauschale» on lines of their own add up; a
		// breakdown that sums to the «Inkassokosten» line is that line.
		s := a.collection.Add(*a.collectPart)
		a.collection = &s
	}
	return a
}

// ---- references, names, dates ----

var (
	reInvoiceRef = regexp.MustCompile(`(?i)\b(?:rechnungs?[-\s]?(?:nr|nummer|no)|rechnung\s+nr|bestell[-\s]?(?:nr|nummer)|` +
		`auftrags?[-\s]?(?:nr|nummer)|beleg[-\s]?(?:nr|nummer)|order\s+(?:no|number|id)|invoice\s+(?:no|number)|rechnung|invoice)\b\.?\s*[:#]?\s*` +
		`([A-Z0-9][A-Z0-9/\-]{3,30})`)
	reCustomerRef = regexp.MustCompile(`(?i)\b(?:kunden[-\s]?(?:nr|nummer|konto)|vertrags?[-\s]?(?:nr|nummer|konto)|` +
		`mitglieds?[-\s]?(?:nr|nummer)|beitragsnummer|customer\s+(?:no|number|id)|account\s+(?:no|number))\b\.?\s*[:#]?\s*` +
		`([A-Z0-9][A-Z0-9/\-]{3,30})`)
	reFileRef = regexp.MustCompile(`(?i)\b(?:aktenzeichen|az\.|unser\s+zeichen|unser\s+az|vorgangs[-\s]?(?:nr|nummer)|forderungs[-\s]?(?:nr|nummer)|` +
		`referenz[-\s]?(?:nr|nummer)?|gesch(?:ä|ae)ftszeichen|gesch(?:ä|ae)ftsnummer|file\s+(?:no|number)|reference)\b\.?\s*[:#]?\s*` +
		`([A-Z0-9][A-Z0-9/\-.]{3,30})`)
	reIBAN = regexp.MustCompile(`\b([A-Z]{2}\d{2}(?:\s?[A-Z0-9]{4}){3,7}(?:\s?[A-Z0-9]{1,4})?)\b`)

	reCreditor = regexp.MustCompile(`(?i)(?:gl(?:ä|ae)ubiger(?:in)?|auftraggeber(?:in)?|urspr(?:ü|ue)nglicher\s+gl(?:ä|ae)ubiger|` +
		`im\s+auftrag\s+(?:unserer\s+mandantin|unseres\s+mandanten|unserer\s+auftraggeberin|von|der|des)|` +
		`(?:unsere|unserer)\s+mandant(?:in|schaft)?|forderung\s+(?:der|des|von)|creditor|on\s+behalf\s+of)\s*[:,]?\s*` +
		`((?:der|die|das)\s+)?([A-ZÄÖÜ0-9][^\n,;:()]{2,` + strconv.Itoa(nameMax) + `})`)

	germanDateRe = `(\d{1,2})\.\s?(\d{1,2})\.\s?(\d{4}|\d{2})\b`
	// The claim's day is the invoice's (or delivery's) — never the contract's: § 13a RDG makes every
	// Inkasso letter name the contract date, but the claim arises when the invoice falls due
	// (§ 199 Abs. 1 BGB), often years later.
	reClaimDate = regexp.MustCompile(`(?i)(?:rechnung(?:sdatum)?|bestellung|bestelldatum|leistungsdatum|` +
		`leistungszeitraum|kauf|lieferung|invoice\s+date|order\s+date)[^\n]{0,40}?(?:vom|am|datum|date|:)\s*` + germanDateRe)
	reDueDate = regexp.MustCompile(`(?i)(?:f(?:ä|ae)llig(?:keit|keitsdatum)?\s*(?:seit|am|zum|ab|:)?|zahlbar\s+(?:bis|am|zum)(?:\s+zum)?|` +
		`zahlungsziel\s*(?:bis|zum|:)?|due\s+(?:date|on)\s*:?)\s*` + germanDateRe)
	rePayBy    = regexp.MustCompile(`(?i)(?:bis\s+(?:zum|sp(?:ä|ae)testens)?|sp(?:ä|ae)testens\s+(?:am|bis|zum)?|zahlungseingang\s+bis|by)\s*` + germanDateRe)
	rePayIn    = regexp.MustCompile(`(?i)innerhalb\s+(?:von\s+)?(\d{1,2}|einer|zwei|drei)\s+(tag(?:e|en)?|woche(?:n)?)`)
	reDateLine = regexp.MustCompile(`(?i)(?:^|\n)\s*(?:[A-ZÄÖÜ][a-zäöüß\-]+(?:\s+[a-zäöüß]+)?,\s*(?:den\s+)?|datum\s*:?\s*|date\s*:?\s*)` + germanDateRe)
)

func parseGermanDate(d, m, y string) *time.Time {
	dd, err1 := strconv.Atoi(d)
	mm, err2 := strconv.Atoi(m)
	yy, err3 := strconv.Atoi(y)
	if err1 != nil || err2 != nil || err3 != nil || mm < 1 || mm > 12 || dd < 1 || dd > 31 {
		return nil
	}
	if yy < 100 {
		yy += 2000
	}
	if yy < 2000 || yy > 2100 {
		return nil
	}
	t := time.Date(yy, time.Month(mm), dd, 0, 0, 0, 0, time.UTC)
	if t.Day() != dd {
		return nil
	}
	return &t
}

func firstDate(re *regexp.Regexp, text string) *time.Time {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	n := len(m)
	return parseGermanDate(m[n-3], m[n-2], m[n-1])
}

// lastDateBy is the latest date re finds in text that is not after by (nil: any): of several
// invoices the newest, which keeps the Verjährung on the safe side.
func lastDateBy(re *regexp.Regexp, text string, by *time.Time) *time.Time {
	var best *time.Time
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		n := len(m)
		d := parseGermanDate(m[n-3], m[n-2], m[n-1])
		if d == nil || (by != nil && d.After(*by)) {
			continue
		}
		if best == nil || d.After(*best) {
			best = d
		}
	}
	return best
}

func refs(re *regexp.Regexp, text string, seen map[string]bool, limit int) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		r := normRef(m[1])
		if len(r) >= 4 && strings.ContainsAny(r, "0123456789") && !seen[r] && len(out) < limit {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

func normRef(s string) string {
	return strings.ToUpper(strings.Trim(strings.TrimSpace(s), "-/."))
}

// cleanName trims a captured name to its first sensible part («Telekom Deutschland GmbH»).
func cleanName(s string) string {
	s = strings.TrimSpace(s)
	// The pattern takes at most nameMax characters: a name that long ran on into the sentence and
	// was cut mid-word, so the partial last word goes.
	if utf8.RuneCountInString(s) > nameMax {
		if i := strings.LastIndexByte(s, ' '); i > 0 {
			s = s[:i]
		}
	}
	for _, stop := range []string{" vom ", " wegen ", " aus ", " gegen ", " bei ", " über ", " in Höhe", " mit "} {
		if i := strings.Index(s, stop); i > 2 {
			s = s[:i]
		}
	}
	// A name is capitalised words, abbreviations and a few joining words ("Müller und Partner",
	// "Gesellschaft für …"); the first other lowercase word ("führten wir …", "derzeit") or a full
	// stop after a word ("… GmbH. Die Behandlung …") is the letter's sentence going on.
	// A brand may be written in lowercase ("eins energie in sachsen GmbH", "E wie einfach GmbH"):
	// up to a legal form that follows before the sentence ends, every word is the name's.
	words := strings.Fields(s)
	brand := 0
	for i, w := range words {
		if i > 0 && (sentenceEnd(words[i-1]) || sentenceStart[w]) {
			break
		}
		if legalForm(w) {
			brand = i
			break
		}
	}
	for i, w := range words {
		if i > 0 && (sentenceEnd(words[i-1]) || sentenceStart[w] || (i > brand && !nameWord(w))) {
			words = words[:i]
			break
		}
	}
	// A joining word cannot end a name.
	for len(words) > 1 && nameJoin[strings.ToLower(words[len(words)-1])] {
		words = words[:len(words)-1]
	}
	s = strings.TrimRight(strings.Join(words, " "), " .-")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

// legalForm reports whether w is a company's legal form (GmbH, AG, e.V., …).
func legalForm(w string) bool {
	switch strings.ToLower(strings.TrimRight(w, ".,")) {
	case "gmbh", "mbh", "ggmbh", "ag", "kg", "ohg", "se", "ug", "kgaa", "partg", "partgmbb", "e.v", "ev", "eg", "e.g",
		"gbr", "ltd", "inc", "llc", "plc", "b.v", "bv", "s.a", "sa", "sarl", "s.à r.l":
		return true
	}
	return false
}

// reAddressee finds the person a letter is addressed to: the address block's "Herrn …" / "Frau
// …" (the title may stand on a line of its own) or the salutation's "Sehr geehrter Herr …".
var reAddressee = regexp.MustCompile(`\b(?:Herrn?|Frau)(?:[ \t]+|[ \t]*\n[ \t]*)(?:(?:Dr|Prof)\.[ \t]*)*` +
	`(\p{Lu}[\p{L}'-]+(?:[ \t]+\p{Lu}[\p{L}'-]+){0,2})`)

// addressees are the names of the people the letter is addressed to.
func addressees(text string) []string {
	var out []string
	for _, m := range reAddressee.FindAllStringSubmatch(cut(text, headLen), 8) {
		out = append(out, m[1])
	}
	return out
}

// dropPeople cuts a trailing "und <Name> <Name>" off a creditor: a practice's header that names
// the patients it bills ("Praxis Beispiel und <member>") is not the creditor's name. The tail goes
// when one of its words is a word of a known person's name (the letter's addressee, a household
// member), or when the capture ran to the pattern's limit (it ran on into the letter). A tail with
// a title or a legal form ("und Dr. Beispiel", "und Partner mbH") is the name's own and stays.
func dropPeople(name string, people []string, full bool) string {
	known := map[string]bool{}
	for _, p := range people {
		for _, w := range strings.FieldsFunc(p, func(r rune) bool { return unicode.IsSpace(r) || r == '-' }) {
			if w = strings.ToLower(strings.Trim(w, ".,")); utf8.RuneCountInString(w) >= 2 && !nameJoin[w] {
				known[w] = true
			}
		}
	}
	words := strings.Fields(name)
	for {
		j := -1
		for i := len(words) - 1; i > 0; i-- {
			if w := strings.ToLower(words[i]); w == "und" || w == "&" || w == "u." || w == "and" {
				j = i
				break
			}
		}
		tail := words[j+1:]
		if j < 1 || len(tail) == 0 || len(tail) > 3 {
			return strings.Join(words, " ")
		}
		person, hit := true, false
		for _, w := range tail {
			r, _ := utf8.DecodeRuneInString(w)
			if !unicode.IsUpper(r) || strings.ContainsAny(w, ".&+0123456789") || legalForm(w) {
				person = false
				break
			}
			hit = hit || known[strings.ToLower(w)]
		}
		if !person || (!hit && !full) {
			return strings.Join(words, " ")
		}
		words, full = words[:j], false
	}
}

// nameMax bounds the name reCreditor captures (after its first character).
const nameMax = 70

// nameJoin are the lowercase words a company or practice name may contain.
var nameJoin = map[string]bool{"und": true, "u.": true, "&": true, "für": true, "fuer": true, "der": true, "die": true,
	"des": true, "dem": true, "den": true, "von": true, "van": true, "de": true, "zu": true, "zur": true, "zum": true,
	"am": true, "an": true, "im": true, "auf": true, "of": true, "and": true, "the": true, "+": true}

// sentenceStart are capitalised words that begin the letter's next sentence, not a name's part
// (German capitalises nouns, so a capital letter alone does not end a name).
var sentenceStart = map[string]bool{"Die": true, "Der": true, "Das": true, "Wir": true, "Sie": true, "Ihr": true,
	"Ihre": true, "Ihren": true, "Ihrem": true, "Ihrer": true, "Bitte": true, "Hiermit": true, "Leider": true,
	"Diese": true, "Dieser": true, "Dieses": true, "Es": true, "Laut": true, "Gemäß": true, "Trotz": true,
	"Wegen": true, "Nach": true, "Seit": true, "Da": true, "Dafür": true, "Hierfür": true}

// nameWord reports whether w can be part of a name: it starts with a capital letter or a digit, is
// a joining word, or is a lowercase legal form or abbreviation ("mbH", "e.V.", "gGmbH", "med.").
func nameWord(w string) bool {
	r, _ := utf8.DecodeRuneInString(w)
	switch {
	case unicode.IsUpper(r) || unicode.IsDigit(r) || !unicode.IsLetter(r):
		return true
	case nameJoin[strings.ToLower(w)]:
		return true
	case strings.ContainsFunc(w, unicode.IsUpper) || strings.Contains(w, "."):
		return true // mbH, gGmbH, e.V., med., dent.
	}
	return false
}

// sentenceEnd reports whether a word closes a sentence: a full stop after a legal form or a word
// longer than an abbreviation or initial (Dr., Prof., med., St., Co., "A.").
func sentenceEnd(w string) bool {
	base, ok := strings.CutSuffix(w, ".")
	if !ok || strings.Contains(base, ".") {
		return false
	}
	switch strings.ToLower(base) {
	case "gmbh", "mbh", "ggmbh", "ag", "kg", "ohg", "se", "ug", "kgaa", "partg", "ev":
		return true
	}
	return utf8.RuneCountInString(base) > 4
}

// issuerName is a readable sender for a letter that came by mail: the display name of
// "Name <address>", else the address's domain ("donotreply@mail.example.de" → "example.de") —
// a no-reply mailbox says nothing about who wrote.
func issuerName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "<"); i >= 0 && strings.HasSuffix(s, ">") {
		name := strings.Trim(strings.TrimSpace(s[:i]), `"'`)
		if name != "" && !strings.Contains(name, "@") {
			return name
		}
		s = strings.TrimSuffix(s[i+1:], ">")
	}
	at := strings.LastIndexByte(s, '@')
	if at < 0 || strings.ContainsAny(s, " \t") {
		return s
	}
	labels := strings.Split(strings.ToLower(strings.Trim(s[at+1:], ". ")), ".")
	if len(labels) < 2 {
		return s
	}
	return labels[len(labels)-2] + "." + labels[len(labels)-1]
}

// Parse reads the facts of a dunning letter (Classify said it is one).
func Parse(in ReadInput) Facts {
	stage, level, _ := Classify(in.Subject, in.Text)
	if stage == "" {
		stage = StageMahnung
	}
	text := in.Subject + "\n" + in.Text
	f := Facts{Stage: stage, Level: level, Title: strings.TrimSpace(firstLine(in.Subject))}
	if f.Title == "" {
		f.Title = strings.TrimSpace(firstLine(in.Text))
	}
	if r := []rune(f.Title); len(r) > 200 {
		f.Title = string(r[:200])
	}

	issuer := issuerName(in.Issuer)
	if m := reCreditor.FindStringSubmatch(text); m != nil {
		full := utf8.RuneCountInString(strings.TrimSpace(m[2])) > nameMax
		f.Creditor = dropPeople(cleanName(m[2]), append(addressees(text), in.People...), full)
	}
	switch {
	case collecting(stage) || court(stage):
		f.Collector = issuer
	default:
		if f.Creditor == "" {
			f.Creditor = issuer
		}
	}
	if strings.EqualFold(f.Creditor, f.Collector) {
		f.Creditor = ""
		if !collecting(stage) && !court(stage) {
			f.Creditor, f.Collector = issuer, ""
		}
	}
	f.PublicLaw = rePublic.MatchString(issuer) || rePublic.MatchString(f.Creditor) || rePublic.MatchString(cut(text, headLen))

	seen := map[string]bool{}
	if m := reFileRef.FindStringSubmatch(text); m != nil {
		if r := normRef(m[1]); len(r) >= 4 && strings.ContainsAny(r, "0123456789") {
			f.Reference, seen[r] = r, true
		}
	}
	f.InvoiceRefs = refs(reInvoiceRef, text, seen, 8)
	f.CustomerRefs = refs(reCustomerRef, text, seen, 8)
	if m := reIBAN.FindStringSubmatch(text); m != nil {
		if iban := strings.ReplaceAll(m[1], " ", ""); len(iban) >= 15 && len(iban) <= 34 {
			f.IBAN = iban
		}
	}

	f.LetterDate = in.Date
	if f.LetterDate == nil {
		f.LetterDate = firstDate(reDateLine, cut(text, headLen*2))
	}
	if f.LetterDate == nil {
		f.LetterDate = in.Received
	}
	f.ClaimDate = lastDateBy(reClaimDate, text, f.LetterDate)
	f.DueDate = firstDate(reDueDate, text)
	if f.DueDate != nil && f.LetterDate != nil && f.DueDate.After(*f.LetterDate) {
		f.DueDate = nil // «zahlbar bis» of the letter itself: a pay-by day, not the claim's due day
	}
	f.PayBy = firstDate(rePayBy, text)
	if f.PayBy != nil && f.LetterDate != nil && f.PayBy.Before(*f.LetterDate) {
		f.PayBy = nil // «bis zum» of something past (the original due day)
	}
	if f.PayBy == nil && in.Deadline != nil {
		f.PayBy = in.Deadline
	}
	if f.PayBy == nil && f.LetterDate != nil {
		if m := rePayIn.FindStringSubmatch(text); m != nil {
			n := map[string]int{"einer": 1, "zwei": 2, "drei": 3}[strings.ToLower(m[1])]
			if n == 0 {
				n, _ = strconv.Atoi(m[1])
			}
			if strings.HasPrefix(strings.ToLower(m[2]), "woche") {
				n *= 7
			}
			if n > 0 && n <= 60 {
				d := f.LetterDate.AddDate(0, 0, n)
				f.PayBy = &d
			}
		}
	}
	if f.ClaimDate != nil && f.LetterDate != nil && f.ClaimDate.After(*f.LetterDate) {
		f.ClaimDate = nil
	}

	a := readAmounts(text)
	f.Principal, f.DunningFees, f.CollectionFees, f.Interest, f.OtherFees, f.Total = a.principal, a.dunning, a.collection,
		a.interest, a.other, a.total
	f.InterestRate, f.FlatFee40 = a.rate, a.flat40
	if !collecting(stage) && !court(stage) && f.CollectionFees != nil && a.collection == a.collectPart {
		// A creditor's own letter: «Kostenpauschale» or VAT lines are no RVG fees.
		addTo(&f.OtherFees, *f.CollectionFees)
		f.CollectionFees = nil
	}
	if f.Total == nil && in.Total != nil && in.Total.IsPositive() {
		t := *in.Total
		f.Total = &t
	}
	fees := decimal.Zero
	for _, p := range []*decimal.Decimal{f.DunningFees, f.CollectionFees, f.Interest, f.OtherFees} {
		if p != nil {
			fees = fees.Add(*p)
		}
	}
	switch {
	case f.Principal == nil && f.Total != nil && fees.IsPositive() && f.Total.GreaterThan(fees):
		p := f.Total.Sub(fees)
		f.Principal = &p
	case f.Principal == nil && f.Total != nil && fees.IsZero():
		p := *f.Total
		f.Principal = &p
	case f.Total == nil && f.Principal != nil:
		t := f.Principal.Add(fees)
		f.Total = &t
	}
	return f
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// cut returns at most n bytes of s, on a rune boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
