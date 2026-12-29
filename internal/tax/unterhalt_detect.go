package tax

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Detection over the owner's own bookings (finance's Outflows with OwnOnly, never the spouse's):
// regular transfers to private persons abroad (a non-German IBAN in a person's name, or a payment
// service such as Wise — BMF Ausland Rn. 18) for the Unterhalt register, and donations (a known
// charity, «Spende» in the purpose, or an IBAN that already received a recognised donation) for
// R088/R089. Pure functions; the refresh stores what they find.

// unterhaltHit is one booking that may be Unterhalt.
type unterhaltHit struct {
	Outflow
	Key     string // recipient match key
	Label   string
	Country string // IBAN country ("" for a payment service)
	Tail    string
	Service string
	Channel string
}

// remittanceServices are payment services that pay into the recipient's account abroad (their
// own e-wallet transfers do not count, Rn. 19; the owner marks those).
var remittanceServices = []struct {
	key string
	re  *regexp.Regexp
}{
	{"wise", regexp.MustCompile(`\b(transfer ?wise|wise( europe| payments)?( s\.?a\.?| ltd)?)\b`)},
	{"western_union", regexp.MustCompile(`\bwestern ?union\b`)},
	{"moneygram", regexp.MustCompile(`\bmoney ?gram\b`)},
	{"remitly", regexp.MustCompile(`\bremitly\b`)},
	{"worldremit", regexp.MustCompile(`\bworld ?remit\b`)},
	{"ria", regexp.MustCompile(`\bria (money|financial)\b`)},
	{"paysend", regexp.MustCompile(`\bpaysend\b`)},
	{"azimo", regexp.MustCompile(`\bazimo\b`)},
	{"xoom", regexp.MustCompile(`\bxoom\b`)},
	{"taptap_send", regexp.MustCompile(`\btaptap ?send\b`)},
	{"profee", regexp.MustCompile(`\bprofee\b`)},
	{"korona", regexp.MustCompile(`korona ?pay|zolotaya korona|золотая корона`)},
	{"unistream", regexp.MustCompile(`unistream|юнистрим`)},
}

// companyTokens mark a counterparty that is not a private person (legal forms, business words).
var companyTokens = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`gmbh ag kg ohg ug ev e.v se ltd llc inc corp co company plc sa s.a sas sarl srl s.r.l spa bv nv ` +
		`oy ab as aps ooo ооо ао пао ип тов tov sp z.o.o zoo bank banka banca sparkasse kasse versicherung insurance stiftung ` +
		`foundation verein university universitaet hotel shop store service services payment payments pay holding group gruppe ` +
		`trust fund amazon paypal google apple booking airbnb klarna revolut n26 wise transferwise western union moneygram ` +
		`remitly broker brokers exchange crypto binance kraken interactive trade republic scalable degiro tax steuer finanzamt ` +
		`amt ministry embassy botschaft konsulat банк`) {
		m[w] = true
	}
	return m
}()

// isPersonName reports whether a booked counterparty name looks like a private person: two to four
// words of letters, none of them a legal form or business word.
func isPersonName(name string) bool {
	words := strings.FieldsFunc(fold(name), func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == '-' })
	if len(words) < 2 || len(words) > 4 {
		return false
	}
	long := 0
	for _, w := range words {
		if companyTokens[w] || companyTokens[strings.Trim(w, ".")] {
			return false
		}
		w = strings.Trim(w, ".")
		if len([]rune(w)) >= 2 {
			long++ // an initial ("I.") is allowed, but two words must be names
		}
		for _, r := range w {
			if !unicode.IsLetter(r) && r != '.' && r != '\'' {
				return false
			}
		}
	}
	return long >= 2
}

// normalizeIBAN uppercases and strips blanks; "" when it is not IBAN-shaped.
func normalizeIBAN(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if len(s) < 15 || len(s) > 34 {
		return ""
	}
	for i, r := range s {
		switch {
		case i < 2 && (r < 'A' || r > 'Z'):
			return ""
		case i >= 2 && i < 4 && (r < '0' || r > '9'):
			return ""
		case (r < 'A' || r > 'Z') && (r < '0' || r > '9'):
			return ""
		}
	}
	return s
}

// unterhaltIBANHash keys a recipient by the IBAN without storing it (§9.5: no account numbers in
// clear beyond the last four characters).
func unterhaltIBANHash(iban string) string {
	sum := sha256.Sum256([]byte("tax.unterhalt:" + iban))
	return hex.EncodeToString(sum[:])
}

// donationIBANHash keys a donation recipient's IBAN.
func donationIBANHash(iban string) string {
	if iban == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("tax.donation:" + iban))
	return hex.EncodeToString(sum[:])
}

// remittanceService names the payment service of a booking ("" = none).
func remittanceService(o Outflow) string {
	text := fold(strings.Join([]string{o.Name, o.MerchantName, o.MerchantKey}, " "))
	for _, s := range remittanceServices {
		if s.re.MatchString(text) {
			return s.key
		}
	}
	return ""
}

// recipientInPurpose reads a recipient's name from a payment service's purpose ("to Ivan Petrov",
// "an Ivan Petrov", "für ..."); "" when the purpose names none.
var recipientWords = regexp.MustCompile(`(?i)\b(?:to|an|fuer|für|recipient|empfaenger|empfänger)[: ]+([\p{L}][\p{L}.'-]+(?: [\p{L}][\p{L}.'-]+){1,3})`)

// purposeStop are words that follow a name in a payment service's purpose.
var purposeStop = map[string]bool{"ref": true, "reference": true, "referenz": true, "id": true, "nr": true, "no": true,
	"transfer": true, "payment": true, "from": true, "via": true, "for": true, "und": true, "and": true, "von": true,
	"zahlung": true, "betrag": true, "eur": true}

func recipientInPurpose(purpose string) string {
	m := recipientWords.FindStringSubmatch(purpose)
	if m == nil {
		return ""
	}
	words := strings.Fields(m[1])
	for len(words) > 0 && purposeStop[strings.ToLower(strings.Trim(words[len(words)-1], ".:"))] {
		words = words[:len(words)-1]
	}
	name := strings.Join(words, " ")
	if !isPersonName(name) {
		return ""
	}
	return name
}

// excludedUnterhaltCategory: own transfers, savings, investments and duplicates never support anyone.
func excludedUnterhaltCategory(o Outflow) bool {
	return categoryIn(o.CategoryKey, []string{"transfers.internal", "transfers.duplicate", "savings", "investments", "income", "taxes"})
}

// sameAsSelf reports a counterparty named like one of the household members (an own account abroad).
func sameAsSelf(name string, selfNames []string) bool {
	n := normText(name)
	if n == "" {
		return false
	}
	for _, s := range selfNames {
		s = normText(s)
		if s == "" {
			continue
		}
		if n == s || tokenSet(n) == tokenSet(s) {
			return true
		}
	}
	return false
}

// mentionsSelf reports a purpose naming a household member in full (a transfer to the owner's own
// account through a payment service: "to Vera Example").
func mentionsSelf(purpose string, selfNames []string) bool {
	p := " " + normText(purpose) + " "
	for _, s := range selfNames {
		s = normText(s)
		if len(strings.Fields(s)) >= 2 && strings.Contains(p, " "+s+" ") {
			return true
		}
	}
	return false
}

func tokenSet(s string) string {
	f := strings.Fields(s)
	slices.Sort(f)
	return strings.Join(f, " ")
}

// remitOwnUse marks a payment-service booking that loads the owner's own balance or pays a
// merchant, not a person: top-ups, balance and card spending.
var remitOwnUse = regexp.MustCompile(`\b(top ?-?up|aufladung|aufladen|guthaben|balance|add money|einzahlung|card (payment|transaction)|kartenzahlung|jar)\b`)

// detectUnterhalt finds the bookings that may be Unterhalt; a recipient is a candidate when at
// least two transfers went to it in the window or one of at least minSingle. known are the match
// keys the owner already confirmed: every transfer to them counts, below the threshold too.
func detectUnterhalt(outflows []Outflow, selfNames []string, minSingle decimal.Decimal, known map[string]bool) []unterhaltHit {
	var hits []unterhaltHit
	for _, o := range outflows {
		if !o.Amount.IsNegative() || (o.Currency != "" && o.Currency != "EUR") || o.IsTransfer || excludedUnterhaltCategory(o) ||
			o.StoryNone {
			continue
		}
		if sameAsSelf(o.Name, selfNames) {
			continue
		}
		if iban := normalizeIBAN(o.CounterpartyIBAN); iban != "" && iban[:2] != "DE" && isPersonName(o.Name) {
			hits = append(hits, unterhaltHit{Outflow: o, Key: "iban:" + unterhaltIBANHash(iban), Label: clipRunes(o.Name, 120),
				Country: iban[:2], Tail: iban[len(iban)-4:], Channel: ChannelBank})
			continue
		}
		if svc := remittanceService(o); svc != "" {
			if remitOwnUse.MatchString(fold(o.Purpose)) {
				continue // the owner's own balance or a card payment, nobody supported
			}
			name := recipientInPurpose(o.Purpose)
			if sameAsSelf(name, selfNames) || mentionsSelf(o.Purpose, selfNames) {
				continue
			}
			key, label := "remit:"+svc, svc
			if name != "" {
				key, label = key+":"+normMerchant(name), clipRunes(name, 120)
			}
			hits = append(hits, unterhaltHit{Outflow: o, Key: key, Label: label, Service: svc, Channel: ChannelRemittance})
		}
	}
	count := map[string]int{}
	largest := map[string]decimal.Decimal{}
	for _, h := range hits {
		count[h.Key]++
		largest[h.Key] = decimal.Max(largest[h.Key], h.Amount.Abs())
	}
	out := hits[:0]
	for _, h := range hits {
		if known[h.Key] || count[h.Key] >= 2 || largest[h.Key].GreaterThanOrEqual(minSingle) {
			out = append(out, h)
		}
	}
	return out
}

// donationHit is a booking that looks like a donation.
type donationHit struct {
	Outflow
	Reason   string // name | purpose | iban
	IBANHash string
}

// charityNames are well-known German donation recipients that sell no services to households
// (folded, word-bounded). A booking to one of them is a donation candidate; the owner confirms it as
// a tax item. Welfare organisations that also bill for care, Kita, Hausnotruf or memberships
// (Caritas, Diakonie, DRK, Johanniter, Malteser, ASB, DLRG, Bethel, ...) are left out: a payment for
// a service is no Zuwendung (§10b EStG), so they count only with «Spende» in the purpose.
var charityNames = regexp.MustCompile(`\b(unicef|aerzte ohne grenzen|medecins sans frontieres|` +
	`sos[ -]kinderdorf|misereor|brot fuer die welt|greenpeace|wwf|nabu|amnesty|` +
	`save the children|welthungerhilfe|aktion deutschland hilft|plan international|kindernothilfe|` +
	`terre des hommes|aerzte der welt|sea[ -]watch|sea[ -]eye|sos mediterranee|foodwatch|wikimedia|dkms|` +
	`deutsche krebshilfe|oxfam|care deutschland|medico international|uno[ -]fluechtlingshilfe|unhcr|ein herz fuer kinder|` +
	`betterplace|mission lifeline|spendenkonto)\b`)

// donationNotService marks a booking that pays for something (an invoice, care, a Kita, energy, a
// membership, a ticket) rather than giving: no Zuwendung, whatever the payee's name.
var donationNotService = regexp.MustCompile(`\b(rechnung|invoice|abschlag|strom|gas|energy|energie|pflege|pflegedienst|` +
	`sozialstation|kita|kindergarten|hort|betreuung|essensgeld|hausnotruf|notruf|monatsbeitrag|mitgliedsbeitrag|beitrag|` +
	`gebuehr|entgelt|miete|kurs|ticket|eintritt|shop|abo|rezept|behandlung|fahrdienst|kaufpreis|bestellung)\b`)

// donationServiceCategory: finance categories of goods and services (a name match there is a
// purchase, not a donation).
var donationServiceCategories = []string{"housing", "children", "health", "insurance", "mobility", "education", "work",
	"subscriptions", "shopping", "dining", "groceries", "leisure", "travel", "fees", "taxes", "income", "savings", "cash"}

var donationPurpose = regexp.MustCompile(`\b(spende|spenden|spendenbeitrag|donation|zuwendung|foerderbeitrag)\b`)

// detectDonations finds donation bookings among the owner's outflows. An IBAN that received a
// donation recognised by name or purpose makes every other booking to it a donation too.
func detectDonations(outflows []Outflow) []donationHit {
	var hits []donationHit
	known := map[string]bool{}
	seen := map[uuid.UUID]bool{}
	for _, o := range outflows {
		if !o.Amount.IsNegative() || (o.Currency != "" && o.Currency != "EUR") || o.IsTransfer ||
			categoryIn(o.CategoryKey, []string{"transfers.internal", "transfers.duplicate"}) {
			continue
		}
		h := donationIBANHash(normalizeIBAN(o.CounterpartyIBAN))
		who := fold(strings.Join([]string{o.Name, o.MerchantName}, " "))
		reason := ""
		switch {
		case donationPurpose.MatchString(fold(o.Purpose)) || o.TaxTag == "spende" || categoryIn(o.CategoryKey, []string{"donations"}):
			reason = "purpose"
		case charityNames.MatchString(who) && !donationService(o):
			reason = "name"
		}
		if reason == "" {
			continue
		}
		if h != "" {
			known[h] = true
		}
		seen[o.ID] = true
		hits = append(hits, donationHit{Outflow: o, Reason: reason, IBANHash: h})
	}
	for _, o := range outflows {
		if seen[o.ID] || !o.Amount.IsNegative() || o.IsTransfer || (o.Currency != "" && o.Currency != "EUR") {
			continue
		}
		if donationService(o) || categoryIn(o.CategoryKey, []string{"transfers.internal", "transfers.duplicate"}) {
			continue
		}
		if h := donationIBANHash(normalizeIBAN(o.CounterpartyIBAN)); h != "" && known[h] {
			hits = append(hits, donationHit{Outflow: o, Reason: "iban", IBANHash: h})
		}
	}
	return hits
}

// donationService reports a booking that pays for a service or goods (purpose words, the payee's
// name such as "Greenpeace Energy", or a goods/services category).
func donationService(o Outflow) bool {
	text := fold(strings.Join([]string{o.Name, o.MerchantName, o.Purpose}, " "))
	return donationNotService.MatchString(text) || categoryIn(o.CategoryKey, donationServiceCategories)
}
