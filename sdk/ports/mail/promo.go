package mail

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// SignalPromoEnd: a mail of the reader's own contract states an introductory or promotional price
// that runs out («die ersten 6 Monate 19,99 €, danach 39,99 €», «Aktionspreis bis 31.03.2027», «ab
// dem 13. Monat 44,99 €») or a Neukundenbonus paid later. The facts are in SubscriptionSignal.Promo.
const SignalPromoEnd = "promo_end"

// Promo is what a text says about an introductory price and a new-customer bonus. Zero values mean
// "not stated". A promo needs an end (Until) or a length (Months); a bonus alone is a promo too.
type Promo struct {
	// PromoPrice is the price while the promo runs (0 for «die ersten 3 Monate kostenlos»).
	PromoPrice *decimal.Decimal
	// RegularPrice is the price afterwards («danach», «ab dem 13. Monat», «statt»).
	RegularPrice *decimal.Decimal
	// Until is the last day of the promo the text names; Months its length from the start.
	Until  *time.Time
	Months int
	// StartOn is the contract or delivery start the text names («Vertragsbeginn: 01.02.2027»).
	StartOn *time.Time
	// BonusAmount is a Neukundenbonus / Wechselbonus paid out later; it is due on BonusOn, or
	// BonusMonths / BonusDays after the start.
	BonusAmount *decimal.Decimal
	BonusMonths int
	BonusDays   int
	BonusOn     *time.Time
}

// HasPrice reports whether the text gives the promo's end or length.
func (p Promo) HasPrice() bool { return p.Until != nil || p.Months > 0 }

// Found reports whether the text says anything usable.
func (p Promo) Found() bool { return p.HasPrice() || p.BonusAmount != nil }

const numWords = `(\d{1,2}|eine[nm]?|eins|zwei|drei|vier|fünf|fuenf|sechs|sieben|acht|neun|zehn|elf|zwölf|zwoelf|achtzehn|` +
	`vierundzwanzig|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|eighteen|twenty-four)`

var wordNum = map[string]int{"ein": 1, "eine": 1, "einen": 1, "einem": 1, "eins": 1, "zwei": 2, "drei": 3, "vier": 4, "fünf": 5,
	"fuenf": 5, "sechs": 6, "sieben": 7, "acht": 8, "neun": 9, "zehn": 10, "elf": 11, "zwölf": 12, "zwoelf": 12, "achtzehn": 18,
	"vierundzwanzig": 24, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9,
	"ten": 10, "eleven": 11, "twelve": 12, "eighteen": 18, "twenty-four": 24}

func toNum(s string) int {
	s = strings.ToLower(strings.TrimSpace(s))
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return wordNum[s]
}

var (
	// «die ersten 6 Monate», «in den ersten zwölf Monaten», «for the first 6 months», «im ersten Jahr».
	promoFirstMonths = regexp.MustCompile(`(?i)\b(?:ersten|first)\s+` + numWords + `\s+(?:vertrags|abrechnungs|liefer)?(monate?n?|months?|jahre?n?|years?)\b`)
	promoFirstOne    = regexp.MustCompile(`(?i)\b(?:im|in\s+the|für\s+den|for\s+the)\s+(?:ersten|first)\s+(?:vertrags)?(monat|month|jahr|year)\b`)
	// «ab dem 13. Monat», «ab Monat 13», «from the 13th month», «from month 13», «ab dem 2. Jahr».
	promoFromMonth = regexp.MustCompile(`(?i)\b(?:ab\s+(?:dem\s+)?(\d{1,2})\.\s*(?:vertrags|leistungs|abrechnungs)?monat|ab\s+monat\s+(\d{1,2})|` +
		`from\s+(?:the\s+)?(\d{1,2})(?:st|nd|rd|th)\s+month|from\s+month\s+(\d{1,2}))`)
	promoFromYear = regexp.MustCompile(`(?i)\b(?:ab\s+(?:dem\s+)?(?:2\.|zweiten)\s*(?:vertrags)?jahr|from\s+the\s+second\s+year|from\s+year\s+2)\b`)
	// «6 Monate für 9,99 €», «12 Monate nur 19,99 €», «6 months for €9.99».
	promoMonthsFor = regexp.MustCompile(`(?i)\b` + numWords + `\s+(?:monate?|months)\s+(?:lang\s+)?(?:(?:für|fuer|nur|je|for|at|only)\s+)+` +
		`(?:€\s?\d|\d{1,5}(?:[.,]\d{2})?\s?(?:€|eur\b|euro\b)|kostenlos|gratis|free)`)
	// «Aktionspreis für 6 Monate», «Rabatt für die ersten 12 Monate» (the length after a promo word).
	promoWordFor = regexp.MustCompile(`(?i)(?:aktion|rabatt|promo|introductory|discount|vergünstig|reduziert|neukundenpreis)\w*[^.\n]{0,40}?` +
		`\b(?:für|fuer|for)\s+(?:die\s+|the\s+)?` + numWords + `\s+(?:monate?|months)\b`)

	// The promo words a dated end follows.
	promoWord = regexp.MustCompile(`(?i)(aktionspreis|aktionsrabatt|aktionszeitraum|aktionsangebot|aktionstarif|aktionskonditionen|` +
		`neukundenrabatt|neukundenpreis|neukundenvorteil|neukundenkonditionen|einführungspreis|einfuehrungspreis|angebotspreis|` +
		`sonderpreis|sonderkonditionen|preisvorteil|vergünstigung|(?:ihr|ihre|dein|deine)\s+(?:rabatt|ermäßigung|vergünstigung)|` +
		`promotional\s+(?:price|rate|period|offer)|introductory\s+(?:price|rate|offer|period)|intro\s+(?:price|offer)|` +
		`(?:your)\s+(?:discount|promotion|promo))`)
	promoEndLead = regexp.MustCompile(`(?i)(?:\bbis\s+(?:zum\s+|einschließlich\s+|einschl\.\s+|inkl\.\s+)?|\bendet\s+(?:am\s+)?|` +
		`\bläuft\s+(?:am\s+)?|\blaeuft\s+(?:am\s+)?|\bgültig\s+bis\s+|\buntil\s+|\bends\s+(?:on\s+)?|\bexpires\s+(?:on\s+)?|` +
		`\bvalid\s+(?:until|through)\s+|\bthrough\s+)`)
	// «regulärer Preis ab dem 01.04.2027», «ab 01.04.2027 gilt der Standardpreis» (the day after the promo).
	// Only price nouns: «verlängert sich regulär ab …» (a renewal) and «Grundpreis ab …» (a tariff's
	// base fee) are no promo's end.
	regularWord = regexp.MustCompile(`(?i)(regulär(?:e[rnms]?)?\s+(?:monats|grund|tarif)?preis|regulaer(?:e[rnms]?)?\s+(?:monats|grund|tarif)?preis|` +
		`regulärpreis|regulaerpreis|standardpreis|normalpreis|listenpreis|regular\s+(?:monthly\s+)?price|standard\s+price|full\s+price)`)
	// «regulärer Preis ab DATE» means a promo ends only in a text about a promo; a price adjustment
	// («Preisanpassung», «neuer Standardpreis … statt bisher») names the same words for a price rise.
	promoContext = regexp.MustCompile(`(?i)(aktion\w*|rabatt\w*|promo\w*|einführungs\w*|einfuehrungs\w*|introductory|discount\w*|` +
		`vergünstig\w*|ermäßig\w*|neukundenpreis|neukundenrabatt)`)
	priceRaise = regexp.MustCompile(`(?i)(preisanpassung|preisänderung|preisaenderung|preiserhöhung|preiserhoehung|erhöh\w*|erhoeh\w*|` +
		`\bbisher\w*|\bneue[rn]?\s+(?:\S+\s+)?preis|price\s+(?:increase|change|adjustment)|\bnew\s+price|\bincrease)`)
	regularFromDate = regexp.MustCompile(`(?i)\b(?:ab|from)\s+(?:dem\s+|the\s+)?`)

	// The words before a regular price («danach 39,99 €», «statt 39,99 €», «ab dem 13. Monat 44,99 €»).
	regularLead = regexp.MustCompile(`(?i)(danach|anschließend|anschliessend|im\s+anschluss|statt|anstatt|regulär\w*|regulaer\w*|` +
		`standardpreis|normalpreis|listenpreis|ab\s+(?:dem\s+)?\d{1,2}\.\s*(?:vertrags|leistungs|abrechnungs)?monat|ab\s+monat\s+\d{1,2}|` +
		`ab\s+(?:dem\s+)?(?:2\.|zweiten)\s*(?:vertrags)?jahr|\bthen\b|thereafter|afterwards|after\s+that|instead\s+of|regular|standard\s+price|` +
		`from\s+(?:the\s+)?\d{1,2}(?:st|nd|rd|th)\s+month|from\s+month\s+\d{1,2}|normally|usually)`)
	// Amounts that are no monthly price (one-offs, bonuses, savings).
	notPriceLead = regexp.MustCompile(`(?i)(bonus|prämie|praemie|einmalig|anschluss|bereitstellung|versand|gutschrift|gutschein|` +
		`ersparnis|sparen|sparst|sparen\s+sie|you\s+save|save|one-?off|setup|activation|aktivierung|rabatt\s+von|discount\s+of)`)

	// An amount, with a German thousands separator («1.199,00 €») or without.
	promoAmount = regexp.MustCompile(`(?i)(?:€|\beur\b)\s?(\d{1,3}(?:\.\d{3})+(?:,\d{2})?|\d{1,5}(?:[.,]\d{2})?)|` +
		`(\d{1,3}(?:\.\d{3})+(?:,\d{2})?|\d{1,5}(?:[.,]\d{2})?)\s?(?:€|\beur\b|\beuro\b)`)
	thousandsOnly = regexp.MustCompile(`^\d{1,3}(?:\.\d{3})+$`)
	promoFree     = regexp.MustCompile(`(?i)\b(kostenlos|gratis|free|0,00\s?€)`)

	bonusWord = regexp.MustCompile(`(?i)((?:neukunden|wechsel|sofort|willkommens|treue)(?:bonus|prämie|praemie)|` +
		`(?:new\s+customer|welcome|switching|sign-?up)\s+bonus)`)
	bonusAfterMonths = regexp.MustCompile(`(?i)\b(?:nach|after)\s+(?:einer\s+(?:belieferungsdauer|vertragslaufzeit|laufzeit|belieferung)\s+von\s+)?` +
		numWords + `\s+(?:(?:vollen|ununterbrochenen|full)\s+)?(?:belieferungs|vertrags|liefer)?(monate?n?|months?|jahre?n?|years?)\b`)
	bonusAfterFirstYear = regexp.MustCompile(`(?i)\b(?:nach|after)\s+(?:dem\s+|the\s+)?(?:ersten|first|1\.)\s+(?:belieferungs|vertrags|liefer)?(?:jahr|year)\b`)
	bonusAfterDays      = regexp.MustCompile(`(?i)\b(?:nach|after|within|innerhalb\s+von)\s+(\d{1,3})\s+(?:tagen|days)\b`)
	bonusPaidLead       = regexp.MustCompile(`(?i)(ausgezahlt|ausbezahlt|gutgeschrieben|verrechnet|überwiesen|ueberwiesen|paid|credited)`)

	startLead = regexp.MustCompile(`(?i)(vertragsbeginn|vertragsstart|lieferbeginn|belieferungsbeginn|laufzeitbeginn|leistungsbeginn|` +
		`beginn\s+der\s+(?:belieferung|laufzeit|vertragslaufzeit)|aktivierungsdatum|start\s+date|contract\s+start|service\s+start)\s*:?\s*` +
		`(?:am\s+|ab\s+(?:dem\s+)?|zum\s+|on\s+)?`)

	promoDMY     = regexp.MustCompile(`\b(\d{1,2})\.\s?(\d{1,2})\.\s?(\d{4}|\d{2})\b`)
	promoISO     = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	promoDEMonth = regexp.MustCompile(`(?i)\b(\d{1,2})\.?\s+(januar|jänner|februar|märz|maerz|april|mai|juni|juli|august|september|oktober|november|dezember)\s+(\d{4})\b`)
	promoENMonth = regexp.MustCompile(`(?i)\b(january|february|march|april|may|june|july|august|september|october|november|december)\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(\d{4})\b`)
	promoMonths  = map[string]int{"januar": 1, "jänner": 1, "january": 1, "februar": 2, "february": 2, "märz": 3, "maerz": 3, "march": 3,
		"april": 4, "mai": 5, "may": 5, "juni": 6, "june": 6, "juli": 7, "july": 7, "august": 8, "september": 9, "oktober": 10,
		"october": 10, "november": 11, "dezember": 12, "december": 12}
)

// ReadPromo reads an introductory price and a new-customer bonus from a text (an email of the
// reader's own contract, or a contract document). It is deterministic and shared by the mail scan and
// the subscriptions module's document scan so both read the same facts the same way. Dates before
// notBefore (when set) are ignored as the past of the text.
func ReadPromo(text string, notBefore time.Time) (Promo, bool) {
	var p Promo
	// Length and the markers prices are read around.
	type marker struct{ start, end int }
	var marks []marker
	strong := false // the length came with promo wording, not only «die ersten N Monate»
	setMonths := func(n int) {
		if n > 0 && n <= 36 && (p.Months == 0 || n < p.Months) {
			p.Months = n
		}
	}
	for _, m := range promoFirstMonths.FindAllStringSubmatchIndex(text, 5) {
		n := toNum(text[m[2]:m[3]])
		if unit := strings.ToLower(text[m[4]:m[5]]); strings.HasPrefix(unit, "j") || strings.HasPrefix(unit, "y") {
			n *= 12
		}
		setMonths(n)
		marks = append(marks, marker{m[0], m[1]})
	}
	for _, m := range promoFirstOne.FindAllStringSubmatchIndex(text, 5) {
		n := 1
		if unit := strings.ToLower(text[m[2]:m[3]]); unit == "jahr" || unit == "year" {
			n = 12
		}
		setMonths(n)
		marks = append(marks, marker{m[0], m[1]})
	}
	for _, m := range promoFromMonth.FindAllStringSubmatchIndex(text, 5) {
		for g := 2; g < len(m); g += 2 {
			if m[g] >= 0 {
				setMonths(toNum(text[m[g]:m[g+1]]) - 1)
			}
		}
		marks = append(marks, marker{m[0], m[1]})
	}
	for _, m := range promoFromYear.FindAllStringIndex(text, 5) {
		setMonths(12)
		marks = append(marks, marker{m[0], m[1]})
	}
	for _, m := range promoMonthsFor.FindAllStringSubmatchIndex(text, 5) {
		setMonths(toNum(text[m[2]:m[3]]))
		strong = true
		marks = append(marks, marker{m[0], m[3]})
	}
	for _, m := range promoWordFor.FindAllStringSubmatchIndex(text, 5) {
		setMonths(toNum(text[m[2]:m[3]]))
		strong = true
		marks = append(marks, marker{m[0], m[1]})
	}
	// A dated end after a promo word.
	for _, m := range promoWord.FindAllStringIndex(text, 10) {
		marks = append(marks, marker{m[0], m[1]})
		if p.Until != nil {
			continue
		}
		win := text[m[1]:min(len(text), m[1]+160)]
		if l := promoEndLead.FindStringIndex(win); l != nil {
			if d, pos, ok := firstPromoDate(win[l[1]:], notBefore); ok && pos <= 12 {
				p.Until = &d
			}
		}
	}
	// «regulärer Preis ab 01.04.2027»: the promo runs to the day before, in a text about a promo only.
	if p.Until == nil && (HasPromoWording(text) || strong && !priceRaise.MatchString(text)) {
		for _, m := range regularWord.FindAllStringIndex(text, 10) {
			lo, hi := max(0, m[0]-80), min(len(text), m[1]+80)
			win := text[lo:hi]
			for _, f := range regularFromDate.FindAllStringIndex(win, 5) {
				if d, pos, ok := firstPromoDate(win[f[1]:], notBefore); ok && pos <= 2 {
					until := d.AddDate(0, 0, -1)
					p.Until = &until
					break
				}
			}
			if p.Until != nil {
				break
			}
		}
	}
	// Prices around the markers.
	for _, mk := range marks {
		lo, hi := max(0, mk.start-90), min(len(text), mk.end+140)
		for _, a := range promoAmount.FindAllStringSubmatchIndex(text[lo:hi], -1) {
			at := lo + a[0]
			v := parsePromoAmount(text[lo+a[0] : lo+a[1]])
			if v == nil {
				continue
			}
			lead := text[max(0, at-28):at]
			if notPriceLead.MatchString(lead) {
				continue
			}
			if regularLead.MatchString(lead) {
				if p.RegularPrice == nil {
					p.RegularPrice = v
				}
				continue
			}
			// A promo price is next to its marker (before it, or right after it).
			if p.PromoPrice == nil && (at >= mk.start-60 && at <= mk.end+60) {
				p.PromoPrice = v
			}
		}
		if p.PromoPrice == nil {
			near := text[max(0, mk.start-30):min(len(text), mk.end+40)]
			if f := promoFree.FindStringIndex(near); f != nil && !regularLead.MatchString(near[:f[0]]) {
				zero := decimal.Zero
				p.PromoPrice = &zero
			}
		}
	}
	if p.PromoPrice != nil && p.RegularPrice != nil && !p.RegularPrice.GreaterThan(*p.PromoPrice) {
		// «statt» or «danach» named the lower price: not a promo of these amounts.
		p.PromoPrice, p.RegularPrice = nil, nil
	}
	// A Neukundenbonus.
	if m := bonusWord.FindStringIndex(text); m != nil {
		win := text[max(0, m[0]-40):min(len(text), m[1]+60)]
		for _, a := range promoAmount.FindAllStringSubmatchIndex(win, -1) {
			if v := parsePromoAmount(win[a[0]:a[1]]); v != nil && v.IsPositive() {
				p.BonusAmount = v
				break
			}
		}
		if p.BonusAmount != nil {
			after := text[m[0]:min(len(text), m[1]+260)]
			if b := bonusAfterMonths.FindStringSubmatch(after); b != nil {
				n := toNum(b[1])
				if u := strings.ToLower(b[2]); strings.HasPrefix(u, "j") || strings.HasPrefix(u, "y") {
					n *= 12
				}
				if n > 0 && n <= 36 {
					p.BonusMonths = n
				}
			} else if bonusAfterFirstYear.MatchString(after) {
				p.BonusMonths = 12
			} else if b := bonusAfterDays.FindStringSubmatch(after); b != nil {
				if n, _ := strconv.Atoi(b[1]); n > 0 && n <= 400 {
					p.BonusDays = n
				}
			}
			if l := bonusPaidLead.FindStringIndex(after); l != nil {
				if d, pos, ok := firstPromoDate(after[l[1]:], notBefore); ok && pos <= 25 {
					p.BonusOn = &d
				}
			}
		}
	}
	if m := startLead.FindStringIndex(text); m != nil {
		if d, pos, ok := firstPromoDate(text[m[1]:], time.Time{}); ok && pos <= 2 {
			p.StartOn = &d
		}
	}
	// «In den ersten 24 Monaten 39,99 €» is a minimum term's price, not a promo: a length alone needs
	// a price after it, a free start or promo wording.
	if p.Until == nil && p.Months > 0 && !strong && p.RegularPrice == nil && (p.PromoPrice == nil || !p.PromoPrice.IsZero()) &&
		promoWord.FindStringIndex(text) == nil {
		p.Months = 0
	}
	if p.Months == 0 && p.Until == nil {
		// Prices without an end or a length are no promo (a plain price list).
		p.PromoPrice, p.RegularPrice = nil, nil
	}
	return p, p.Found()
}

// HasPromoWording reports whether a text speaks of a promo at all: promo wording, and no price
// adjustment unless a promo word proper («Aktionspreis», «Ihr Rabatt») is there too.
func HasPromoWording(text string) bool {
	if promoWord.MatchString(text) {
		return true
	}
	return promoContext.MatchString(text) && !priceRaise.MatchString(text)
}

func parsePromoAmount(s string) *decimal.Decimal {
	m := promoAmount.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	num := m[1] + m[2]
	if strings.Contains(num, ",") && strings.Contains(num, ".") || thousandsOnly.MatchString(num) {
		num = strings.ReplaceAll(num, ".", "") // «1.199,00», «1.199»
	}
	d, err := decimal.NewFromString(strings.ReplaceAll(num, ",", "."))
	if err != nil || d.IsNegative() {
		return nil
	}
	return &d
}

// firstPromoDate returns the earliest date in text (and its byte position) not before notBefore.
func firstPromoDate(text string, notBefore time.Time) (time.Time, int, bool) {
	text = text[:min(len(text), 200)]
	best, bestPos := time.Time{}, -1
	consider := func(pos, y, m, d int) {
		if y < 100 {
			y += 2000
		}
		if m < 1 || m > 12 || d < 1 || d > 31 || y < 2000 || y > 2100 {
			return
		}
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d || (!notBefore.IsZero() && t.Before(notBefore)) {
			return
		}
		if bestPos < 0 || pos < bestPos {
			best, bestPos = t, pos
		}
	}
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	for _, m := range promoDMY.FindAllStringSubmatchIndex(text, 5) {
		consider(m[0], atoi(text[m[6]:m[7]]), atoi(text[m[4]:m[5]]), atoi(text[m[2]:m[3]]))
	}
	for _, m := range promoISO.FindAllStringSubmatchIndex(text, 5) {
		consider(m[0], atoi(text[m[2]:m[3]]), atoi(text[m[4]:m[5]]), atoi(text[m[6]:m[7]]))
	}
	for _, m := range promoDEMonth.FindAllStringSubmatchIndex(text, 5) {
		consider(m[0], atoi(text[m[6]:m[7]]), promoMonths[strings.ToLower(text[m[4]:m[5]])], atoi(text[m[2]:m[3]]))
	}
	for _, m := range promoENMonth.FindAllStringSubmatchIndex(text, 5) {
		consider(m[0], atoi(text[m[6]:m[7]]), promoMonths[strings.ToLower(text[m[2]:m[3]])], atoi(text[m[4]:m[5]]))
	}
	return best, bestPos, bestPos >= 0
}
