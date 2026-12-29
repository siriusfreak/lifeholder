package finance

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
)

// «Истории» (ARCHITECTURE.md §9.17): bookings that belong together, such as a concert ticket, the
// colleague's transfer for it (a resale or a share of the bill), the money sent back to the
// colleague when the event was cancelled and the organiser's refund. The links are evidence_links
// rows transaction → transaction:
//
//   - refund_of: a merchant's credit → the purchase it refunds (same merchant, amount ≤ what is
//     left of the purchase, within 180 days; partial refunds add up to at most the purchase);
//   - reimbursed_by: the purchase → a private person's credit that pays it back, whole or a 1/n
//     share (within 60 days, the purpose naming the merchant or the kind of thing bought), or →
//     the employer's credit that pays back what the caller paid for work (the same amount, within
//     90 days; «Expenses …» wording or the single purchase of that amount make it automatic);
//   - returned_to: a transfer between the caller and a private person → the earlier one of the
//     same amount the other way with the same IBAN, within 90 days (the reversal of a resale, a
//     loan and its repayment); never between bookings of a recurring arrangement (rent, a monthly
//     transfer to the same person);
//   - same_story: grouped by hand.
//
// A story is a connected component of these links. Both ends of a link are always the caller's
// own bookings (the stories run of the owner makes them; a person links only their own bookings by
// hand), so a story never spans the household boundary; its links and members are household-visible
// only when every booking in it is shared (a story with a private end is private, §9.15), and the
// other member infers nothing from it. Pairs between own accounts are not stories: is_transfer
// bookings never take part.

// Story link roles (evidence_links.role).
const (
	RoleRefundOf     = "refund_of"
	RoleReimbursedBy = "reimbursed_by"
	RoleReturnedTo   = "returned_to"
	RoleSameStory    = "same_story"
)

// storyRoles are the evidence_links roles of story links.
var storyRoles = []string{RoleRefundOf, RoleReimbursedBy, RoleReturnedTo, RoleSameStory}

// validStoryRole reports whether r is a story role.
func validStoryRole(r string) bool { return slices.Contains(storyRoles, r) }

// Categories the stories run gives (income.reimbursement: a person paying back a purchase or a
// share, or the employer paying back expenses; transfers.people: money lent or sent back to a person and its return;
// taxes.equity_wage_tax: the payback of a payslip's negative payout, the wage tax on an RSU vest the cash
// pay did not cover). They are added here, next to their siblings, so the category tree keeps its order.
func init() {
	add := func(after string, cat Category) {
		i := slices.IndexFunc(Categories, func(c Category) bool { return c.Key == after })
		Categories = slices.Insert(Categories, i+1, cat)
		categoryByKey[cat.Key] = cat
	}
	add("income.refunds", c(catReimbursement, in, "Erstattungen von Auslagen", "Возмещения расходов",
		"Reimbursed expenses", ""))
	add("transfers.duplicate", c("transfers.people", KindTransfer, "Geld an Personen und zurück", "Переводы людям и обратно",
		"Money to people and back", ""))
	add("taxes.other", c(catEquityWageTax, ex, "Lohnsteuer auf Aktienvergütung", "Налог с вестинга акций",
		"Tax on vested shares", ""))
}

// SourceStory: the stories run categorised the booking (a reimbursement, a P2P reversal).
const SourceStory CategorySource = "story"

// Category keys the stories run sets.
const (
	catReimbursement = port.CategoryReimbursement
	catP2P           = "transfers.people"
	catEquityWageTax = port.CategoryEquityWageTax
)

// Matching thresholds: a link is made at autoStory, offered in the review queue from suggestStory.
const (
	autoStory    = 0.75
	suggestStory = 0.5
	// storyTieGap: a second candidate this close to the best makes the choice ambiguous.
	storyTieGap = 0.1
)

// Windows in days.
const (
	refundWindow    = 180
	reimburseWindow = 60
	reimburseBefore = 3 // a colleague may pay a few days ahead
	returnWindow    = 90
	// employerWindow: an employer pays expenses back with a later payroll or expense run.
	employerWindow = 90
	// employerSetWindow: the purchases one «Expenses …» credit may pay back together.
	employerSetWindow = 60
	employerSetMax    = 4
	// expectTaskAfter: an expected refund this many days overdue gets a to-do.
	expectTaskAfter = 14
)

// storyTx is a booking as the stories matcher sees it (the caller's own, not a transfer between
// own accounts).
type storyTx struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	AccountID    uuid.UUID
	AccountName  string
	Source       TxSource
	Shared       bool
	Date         time.Time
	Amount       decimal.Decimal
	Currency     string
	Counterparty string
	Display      string
	Purpose      string
	IBAN         string // normalised counterparty IBAN
	CreditorID   string
	BankCode     string
	MCC          string
	Merchant     string // merchant_name
	MerchantKey  string
	Category     string
	CatSource    string
	// Salary: a payslip is linked to it (payroll); Own: the counterparty is one of the
	// household's accounts; Employer: a credit (no salary itself) from the IBAN the owner's salary
	// comes from (storyTxColumns).
	Salary   bool
	Own      bool
	Employer bool
	// RepaysPayout: a debit that pays the employer back a payslip's negative payout (the vest's wage
	// tax the cash pay did not cover): payroll linked it to the payslip (role repays_payout) by a link
	// the caller may use for it, or it goes to the employer's IBAN and says so (scanStoryTx).
	RepaysPayout bool
}

// employerReimbursable reports whether t may be the employer paying back expenses: an employer's
// credit that is not the salary (payroll links that one) and does not say it is pay.
func (t storyTx) employerReimbursable() bool {
	return t.Employer && t.credit() && !t.Salary && !port.PayWorded(t.Purpose)
}

func (t storyTx) credit() bool { return t.Amount.Sign() > 0 }
func (t storyTx) debit() bool  { return t.Amount.Sign() < 0 }

// notPersonCategories are categories a private person's transfer never has.
var notPersonCategories = map[string]bool{"income.salary": true, "income.capital": true, "income.benefits": true}

var notPersonTops = map[string]bool{"taxes": true, "insurance": true, "savings": true, "fees": true, "cash": true}

// companyWords name an organisation rather than a person.
var companyWords = map[string]bool{"bank": true, "sparkasse": true, "volksbank": true, "versicherung": true, "kasse": true,
	"krankenkasse": true, "finanzamt": true, "amt": true, "stadt": true, "bezirksamt": true, "jobcenter": true,
	"verlag": true, "service": true, "services": true, "holding": true, "group": true, "gruppe": true, "verein": true,
	"stiftung": true, "agentur": true, "shop": true, "store": true, "markt": true, "hausverwaltung": true,
	"verwaltung": true, "wohnungsbau": true, "genossenschaft": true, "university": true, "universitaet": true,
	"gesellschaft": true, "events": true, "tickets": true, "payments": true, "europe": true}

// isP2P reports whether t is a transfer to or from a private person: an IBAN that is not the
// household's, no direct debit, no card payment, no organisation's name, no salary.
func (t storyTx) isP2P() bool {
	if t.IBAN == "" || t.Own || t.Salary || t.Employer || t.RepaysPayout || t.CreditorID != "" || t.MCC != "" {
		return false
	}
	if strings.Contains(strings.ToUpper(t.BankCode), "CARD") {
		return false
	}
	if notPersonCategories[t.Category] || notPersonTops[Top(t.Category)] {
		return false
	}
	if legalForm.MatchString(t.Counterparty) {
		return false
	}
	for _, w := range storyWords(t.Counterparty) {
		if companyWords[w] {
			return false
		}
	}
	if _, ok := institutionOf(t.Counterparty + " " + t.Purpose); ok {
		return false
	}
	return true
}

// isPurchase reports whether t is spending a refund or a reimbursement can net against (a payout
// paid back to the employer is wage tax, nothing anyone refunds).
func (t storyTx) isPurchase() bool { return t.purchase(t.isP2P()) }

// purchase is isPurchase with isP2P already known.
func (t storyTx) purchase(p2p bool) bool {
	if !t.debit() || p2p || t.Salary || t.RepaysPayout {
		return false
	}
	cat, ok := LookupCategory(t.Category)
	return !ok || cat.Kind == KindExpense
}

// merchantText is what names the merchant of a purchase or refund.
func (t storyTx) merchantText() string {
	return t.Merchant + " " + t.Counterparty + " " + t.Display
}

// label is the booking as a story shows it: the person's name the owner gave, the bank's name of
// the counterparty, else «…3344»; the merchant for anything else.
func (t storyTx) label(people map[string]string) string {
	if t.isP2P() {
		if n := people[t.IBAN]; n != "" {
			return n
		}
		if n := strings.TrimSpace(t.Counterparty); n != "" {
			return n
		}
		if m := maskedIBAN(t.IBAN); m != "" {
			return m
		}
	}
	return firstNonEmpty(t.Merchant, t.Display, t.Counterparty, t.Purpose)
}

// storyStop are words that never tie two texts together.
var storyStop = map[string]bool{"www": true, "http": true, "https": true, "gmbh": true, "und": true, "der": true,
	"die": true, "das": true, "den": true, "dem": true, "des": true, "fuer": true, "von": true, "the": true, "and": true,
	"for": true, "online": true, "berlin": true, "berliner": true, "germany": true, "deutschland": true, "eref": true,
	"svwz": true, "kref": true, "mref": true, "sepa": true, "ueberweisung": true, "gutschrift": true, "lastschrift": true,
	"kartenzahlung": true, "datum": true, "zahlung": true, "payment": true, "danke": true, "bitte": true, "euro": true,
	"vielen": true, "dank": true, "hier": true, "noch": true, "auch": true, "mein": true, "dein": true, "deine": true,
	"meine": true, "mit": true, "nicht": true}

// genericMerchantWords name a payment provider, a country or a generic part of a company's name:
// two merchants sharing one of them are not the same merchant («Deutsche Telekom» is no refund of
// «DEUTSCHE BAHN», a PayPal payout no refund of a PayPal purchase).
var genericMerchantWords = map[string]bool{"deutsche": true, "deutscher": true, "paypal": true, "klarna": true,
	"sofort": true, "stripe": true, "adyen": true, "sumup": true, "zettle": true, "mollie": true, "unzer": true,
	"computop": true, "wirecard": true, "visa": true, "mastercard": true, "maestro": true, "girocard": true,
	"apple": true, "google": true, "card": true, "karte": true, "auszahlung": true, "zahlungen": true, "europe": true,
	"international": true, "intl": true, "holding": true, "group": true, "services": true, "service": true,
	"store": true, "shop": true, "online": true, "markt": true, "handel": true, "vertrieb": true, "company": true,
	"limited": true, "ltd": true, "inc": true, "aktiengesellschaft": true, "kartenzahlung": true, "lastschrift": true,
	"pos": true, "ecom": true, "berlin": true, "hamburg": true, "muenchen": true, "koeln": true, "frankfurt": true}

// merchantWords are the words of s that can tell one merchant from another.
func merchantWords(s string) []string {
	var out []string
	for _, w := range storyWords(s) {
		if !genericMerchantWords[w] {
			out = append(out, w)
		}
	}
	return out
}

// foldedWords are all folded words of s (stop words included: «Gutschrift» says a refund).
func foldedWords(s string) []string { return strings.Fields(matchKey(s)) }

// storyWords are the folded words of s worth comparing (four letters or more).
func storyWords(s string) []string {
	var out []string
	for _, w := range strings.Fields(matchKey(s)) {
		w = strings.Trim(w, "&+")
		if len(w) < 4 || storyStop[w] || isDigits(w) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// wordsMeet reports whether a word of x equals one of y, or one is the start (five letters or
// more) of the other: «Linden» and «LINDENHOFBUEHNE».
func wordsMeet(x, y []string) bool {
	for _, a := range x {
		for _, b := range y {
			if a == b {
				return true
			}
			short, long := a, b
			if len(short) > len(long) {
				short, long = long, short
			}
			if len(short) >= 5 && strings.HasPrefix(long, short) {
				return true
			}
		}
	}
	return false
}

// eventWords map what a purpose says was bought to the top-level category of such a purchase.
var eventWords = map[string]string{
	"ticket": "leisure", "tickets": "leisure", "karte": "leisure", "karten": "leisure", "konzert": "leisure",
	"kino": "leisure", "theater": "leisure", "weihnachtsmarkt": "leisure", "festival": "leisure", "event": "leisure",
	"veranstaltung": "leisure", "museum": "leisure", "oper": "leisure", "party": "leisure", "eintritt": "leisure",
	"show": "leisure", "spiel": "leisure", "stadion": "leisure",
	"essen": "dining", "dinner": "dining", "abendessen": "dining", "mittagessen": "dining", "pizza": "dining",
	"restaurant": "dining", "brunch": "dining", "sushi": "dining", "burger": "dining", "drinks": "dining",
	"kaffee": "dining", "cafe": "dining", "lunch": "dining", "bier": "dining", "doener": "dining",
	"urlaub": "travel", "reise": "travel", "hotel": "travel", "flug": "travel", "fluege": "travel", "airbnb": "travel",
	"ferienwohnung": "travel", "unterkunft": "travel",
	"bahn": "mobility", "zugticket": "mobility", "taxi": "mobility", "uber": "mobility", "fahrt": "mobility",
	"tanken": "mobility", "mietwagen": "mobility",
	"geschenk": "shopping", "einkauf": "groceries", "lebensmittel": "groceries", "supermarkt": "groceries",
}

// shareWords say a transfer pays back a part of something.
var shareWords = map[string]bool{"anteil": true, "auslage": true, "auslagen": true, "haelfte": true, "split": true,
	"share": true, "schulden": true, "erstattung": true, "zurueck": true, "rueckzahlung": true}

// returnWords say a transfer sends money back.
var returnWords = map[string]bool{"zurueck": true, "retour": true, "storno": true, "return": true, "back": true,
	"rueckzahlung": true, "rueckerstattung": true, "darlehen": true, "leihe": true, "geliehen": true,
	"erstattet": true, "abgesagt": true, "storniert": true, "refund": true}

// refundWords say a merchant's credit refunds a purchase.
var refundWords = map[string]bool{"erstattung": true, "rueckerstattung": true, "gutschrift": true, "refund": true,
	"retoure": true, "storno": true, "rueckbuchung": true, "return": true, "erstattet": true, "storniert": true}

func anyWord(words []string, set map[string]bool) bool {
	for _, w := range words {
		if set[w] {
			return true
		}
	}
	return false
}

// eventMatch reports whether the purpose names the kind of thing p was (a ticket for a concert, a
// dinner for a restaurant).
func eventMatch(purpose []string, p storyTx, merchant []string) bool {
	top := Top(p.Category)
	for _, w := range purpose {
		for ew, cat := range eventWords {
			if w != ew && !(len(ew) >= 5 && strings.HasPrefix(w, ew)) {
				continue
			}
			if cat == top || wordsMeet([]string{ew}, merchant) {
				return true
			}
		}
	}
	return false
}

// storyLink is one link of a story.
type storyLink struct {
	From, To   uuid.UUID
	Role       string
	Confidence float64
	Manual     bool
	Shared     bool
}

func (l storyLink) key() pairKey { return keyOf(l.From, l.To) }

// storyInput is what the matcher works on.
type storyInput struct {
	Txs []storyTx
	// Fixed are the links kept as they are (made or confirmed by hand).
	Fixed []storyLink
	// Rejected are the «not one story» decisions.
	Rejected map[pairKey]bool
}

// storyEdge is a candidate link with its score.
type storyEdge struct {
	link  storyLink
	score float64
	days  int
	tie   bool
	amt   decimal.Decimal
	// sub is the side that takes part in one link only (the credit, or the later booking).
	sub uuid.UUID
}

var cent = decimal.RequireFromString("0.01")

func sameAmount(a, b decimal.Decimal) bool { return a.Abs().Sub(b.Abs()).Abs().LessThanOrEqual(cent) }

// shareOf returns n when x is the whole (1) or a 1/n share (n = 2…6) of total.
func shareOf(x, total decimal.Decimal) int {
	x, total = x.Abs(), total.Abs()
	for n := int64(1); n <= 6; n++ {
		if x.Mul(decimal.NewFromInt(n)).Sub(total).Abs().LessThanOrEqual(cent.Mul(decimal.NewFromInt(n))) {
			return int(n)
		}
	}
	return 0
}

// findStoryLinks computes the links the matcher makes (auto) and the ones it only offers in the
// review queue (suggest). Returns come first (they depend on P2P bookings alone), then a person's
// reimbursements, then the merchants' refunds, which may fill what a reversed resale left open.
func findStoryLinks(in storyInput) (auto, suggest []storyLink) {
	byID := make(map[uuid.UUID]storyTx, len(in.Txs))
	for _, t := range in.Txs {
		byID[t.ID] = t
	}
	used := map[uuid.UUID]map[string]bool{} // booking → roles it takes part in as the single side
	mark := func(id uuid.UUID, role string) {
		if used[id] == nil {
			used[id] = map[string]bool{}
		}
		used[id][role] = true
	}
	all := slices.Clone(in.Fixed)
	for _, l := range in.Fixed {
		switch l.Role {
		case RoleRefundOf:
			mark(l.From, l.Role)
		case RoleReimbursedBy:
			mark(l.To, l.Role)
		case RoleReturnedTo:
			mark(l.From, l.Role)
			mark(l.To, l.Role)
		}
	}
	linked := func(a, b uuid.UUID) bool {
		for _, l := range all {
			if l.key() == keyOf(a, b) {
				return true
			}
		}
		return false
	}
	take := func(edges []storyEdge, fits func(e storyEdge) bool, after func(e storyEdge)) {
		slices.SortStableFunc(edges, func(x, y storyEdge) int {
			if c := cmp.Compare(y.score, x.score); c != 0 {
				return c
			}
			return cmp.Compare(x.days, y.days)
		})
		// The best candidate of each single side; a close second makes it a suggestion.
		best := map[uuid.UUID][]storyEdge{}
		for _, e := range edges {
			best[e.sub] = append(best[e.sub], e)
		}
		for _, list := range best {
			if len(list) > 1 && list[0].score-list[1].score < storyTieGap {
				for i := range edges {
					if edges[i].sub == list[0].sub {
						edges[i].tie = true
					}
				}
			}
		}
		for _, e := range edges {
			if used[e.sub][e.link.Role] || linked(e.link.From, e.link.To) || in.Rejected[e.link.key()] || !fits(e) {
				continue
			}
			l := e.link
			l.Confidence = round3(min(e.score, 0.97))
			if e.tie || e.score < autoStory {
				// Offered only when a person can decide between at most two candidates (a credit
				// that fits many equal purchases of a regular merchant is noise in the queue).
				plausible := 0
				for _, c := range best[e.sub] {
					if c.score >= suggestStory {
						plausible++
					}
				}
				if e.score >= suggestStory && plausible <= 2 &&
					!slices.ContainsFunc(suggest, func(s storyLink) bool { return s.key() == l.key() }) {
					l.Confidence = round3(min(l.Confidence, 0.7))
					suggest = append(suggest, l)
				}
				continue
			}
			auto = append(auto, l)
			all = append(all, l)
			mark(e.sub, l.Role)
			if l.Role == RoleReturnedTo {
				mark(l.To, l.Role)
			}
			if after != nil {
				after(e)
			}
		}
	}

	// What each booking is, computed once (isP2P runs a regex and the institutions' list; the
	// matcher reads it for every pair).
	facts := make(map[uuid.UUID]storyFacts, len(in.Txs))
	var p2ps, purchases []storyTx
	byIBAN := map[string][]storyTx{}
	for _, t := range in.Txs {
		p2p := t.isP2P()
		f := storyFacts{p2p: p2p, purchase: t.purchase(p2p), merchant: storyWords(t.merchantText()),
			distinct: merchantWords(t.merchantText()), keyWords: merchantWords(t.MerchantKey)}
		facts[t.ID] = f
		if p2p {
			p2ps = append(p2ps, t)
			byIBAN[t.IBAN] = append(byIBAN[t.IBAN], t)
		}
		if f.purchase {
			purchases = append(purchases, t)
		}
	}
	slices.SortStableFunc(purchases, func(a, b storyTx) int { return a.Date.Compare(b.Date) })
	// purchasesBetween are the purchases booked from..to (calendar days).
	purchasesBetween := func(from, to time.Time) []storyTx {
		i, _ := slices.BinarySearchFunc(purchases, from, func(t storyTx, d time.Time) int {
			if daysBetween(d, t.Date) < 0 {
				return -1
			}
			return 1
		})
		j := i
		for j < len(purchases) && daysBetween(purchases[j].Date, to) >= 0 {
			j++
		}
		return purchases[i:j]
	}

	// Returns: the later of two P2P bookings with the same IBAN, equal amounts the other way.
	// Equal amount and IBAN alone are weak (colleagues taking turns to pay, a loan paid back): a
	// return is made automatically within a week or when the purpose says so; later ones are only
	// offered.
	series := recurringParties(in.Txs)
	var edges []storyEdge
	for _, later := range p2ps {
		for _, earlier := range byIBAN[later.IBAN] {
			if earlier.ID == later.ID || earlier.Currency != later.Currency ||
				earlier.Amount.Sign() == later.Amount.Sign() || !sameAmount(earlier.Amount, later.Amount) {
				continue
			}
			d := daysBetween(earlier.Date, later.Date)
			if d < 0 || d > returnWindow || (d == 0 && earlier.ID.String() > later.ID.String()) {
				continue
			}
			if series[seriesKey{later.IBAN, later.Amount.Abs().String()}] {
				continue
			}
			score := 0.6
			switch {
			case d <= 7:
				score += 0.2
			case d <= 30:
				score += 0.15
			}
			if anyWord(foldedWords(later.Purpose), returnWords) {
				score += 0.2
			} else if d > 7 {
				score = min(score, autoStory-0.05)
			}
			edges = append(edges, storyEdge{link: storyLink{From: later.ID, To: earlier.ID, Role: RoleReturnedTo},
				score: score, days: d, sub: later.ID, amt: later.Amount.Abs()})
		}
	}
	// One return per earlier booking: drop the weaker of two returns of the same transfer.
	takenEarlier := map[uuid.UUID]bool{}
	for _, l := range in.Fixed {
		if l.Role == RoleReturnedTo {
			takenEarlier[l.To] = true
		}
	}
	take(edges, func(e storyEdge) bool { return !takenEarlier[e.link.To] && !used[e.link.To][RoleReturnedTo] },
		func(e storyEdge) { takenEarlier[e.link.To] = true })

	// reversed: credits a return sent back (a resale undone); they do not use up the purchase.
	reversed := func(id uuid.UUID) bool {
		for _, l := range all {
			if l.Role == RoleReturnedTo && l.To == id && byID[id].credit() {
				return true
			}
		}
		return false
	}
	// What is paid back of each purchase so far (reimbursements still standing, refunds).
	paidBack := func(pid uuid.UUID) (reimbursed, refunded decimal.Decimal) {
		for _, l := range all {
			switch {
			case l.Role == RoleReimbursedBy && l.From == pid && !reversed(l.To):
				reimbursed = reimbursed.Add(byID[l.To].Amount.Abs())
			case l.Role == RoleRefundOf && l.To == pid:
				refunded = refunded.Add(byID[l.From].Amount.Abs())
			}
		}
		return reimbursed, refunded
	}

	// Reimbursements: a person's credit for a purchase, whole or a 1/n share.
	edges = nil
	for _, cr := range p2ps {
		if !cr.credit() {
			continue
		}
		pw := storyWords(cr.Purpose + " " + cr.Counterparty)
		for _, p := range purchasesBetween(cr.Date.AddDate(0, 0, -reimburseWindow), cr.Date.AddDate(0, 0, reimburseBefore)) {
			if p.Currency != cr.Currency || cr.Amount.Abs().GreaterThan(p.Amount.Abs()) {
				continue
			}
			d := daysBetween(p.Date, cr.Date)
			n := shareOf(cr.Amount, p.Amount)
			if n == 0 {
				continue
			}
			score := 0.5
			if n > 1 {
				score = 0.45
			}
			ad := max(d, -d)
			switch {
			case ad <= 7:
				score += 0.15
			case ad <= 21:
				score += 0.05
			}
			if wordsMeet(pw, facts[p.ID].distinct) {
				score += 0.25
			}
			if eventMatch(pw, p, facts[p.ID].merchant) {
				score += 0.15
			}
			if anyWord(pw, shareWords) {
				score += 0.1
			}
			edges = append(edges, storyEdge{link: storyLink{From: p.ID, To: cr.ID, Role: RoleReimbursedBy}, score: score,
				days: ad, sub: cr.ID, amt: cr.Amount.Abs()})
		}
	}
	take(edges, func(e storyEdge) bool {
		reimbursed, refunded := paidBack(e.link.From)
		left := byID[e.link.From].Amount.Abs().Sub(reimbursed).Sub(refunded)
		return e.amt.LessThanOrEqual(left.Add(cent))
	}, nil)

	// Refunds: the same merchant's credit, at most what is left of the purchase. «The same
	// merchant» is the same merchant key, or a word of the names that is not generic (a payment
	// provider, «Deutsche»); a word in the purpose alone only offers the link.
	edges = nil
	for _, cr := range in.Txs {
		if !cr.credit() || facts[cr.ID].p2p || cr.Salary || cr.Employer || notPersonCategories[cr.Category] {
			continue
		}
		cw := facts[cr.ID].distinct
		pw := merchantWords(cr.Purpose)
		refundSaid := anyWord(foldedWords(cr.Purpose+" "+cr.merchantText()), refundWords)
		for _, p := range purchasesBetween(cr.Date.AddDate(0, 0, -refundWindow), cr.Date) {
			if p.Currency != cr.Currency || cr.Amount.Abs().GreaterThan(p.Amount.Abs().Add(cent)) {
				continue
			}
			d := daysBetween(p.Date, cr.Date)
			var score float64
			switch {
			case p.MerchantKey != "" && p.MerchantKey == cr.MerchantKey && len(facts[p.ID].keyWords) > 0:
				score = 0.6
			case wordsMeet(cw, facts[p.ID].distinct):
				score = 0.5
			case wordsMeet(pw, facts[p.ID].distinct):
				score = 0.4
			default:
				continue
			}
			if sameAmount(cr.Amount, p.Amount) {
				score += 0.25
			} else {
				score += 0.05
			}
			if d <= 30 {
				score += 0.05
			}
			if refundSaid {
				score += 0.1
			}
			edges = append(edges, storyEdge{link: storyLink{From: cr.ID, To: p.ID, Role: RoleRefundOf}, score: score,
				days: d, sub: cr.ID, amt: cr.Amount.Abs()})
		}
	}
	// A partial refund goes to the purchase it fits best; it is made automatically only when one
	// purchase of the merchant can take it.
	partialCandidates := map[uuid.UUID]int{}
	for _, e := range edges {
		partialCandidates[e.sub]++
	}
	for i := range edges {
		e := &edges[i]
		if !sameAmount(e.amt, byID[e.link.To].Amount) && partialCandidates[e.sub] == 1 {
			e.score += 0.15
		}
	}
	take(edges, func(e storyEdge) bool {
		reimbursed, refunded := paidBack(e.link.To)
		left := byID[e.link.To].Amount.Abs().Sub(reimbursed).Sub(refunded)
		return e.amt.LessThanOrEqual(left.Add(cent))
	}, nil)

	// The employer's reimbursements, last: what a merchant refunded is no expense left to pay back.
	left := func(pid uuid.UUID) decimal.Decimal {
		reimbursed, refunded := paidBack(pid)
		return byID[pid].Amount.Abs().Sub(reimbursed).Sub(refunded)
	}
	edges = nil
	var unmatched []storyTx
	for _, cr := range in.Txs {
		if !cr.employerReimbursable() || series[seriesKey{cr.IBAN, cr.Amount.Abs().String()}] {
			continue
		}
		worded := port.EmployerExpenseWorded(cr.Purpose)
		pw := merchantWords(cr.Purpose)
		var fit []storyTx
		for _, p := range purchasesBetween(cr.Date.AddDate(0, 0, -employerWindow), cr.Date.AddDate(0, 0, reimburseBefore)) {
			if p.Currency == cr.Currency && (sameAmount(cr.Amount, p.Amount) || sameAmount(cr.Amount, left(p.ID))) {
				fit = append(fit, p)
			}
		}
		if len(fit) == 0 && worded {
			unmatched = append(unmatched, cr)
		}
		// Without wording the amount alone must point at one purchase, and one worth paying back
		// (a coffee-sized sum the employer pays for something else is a coincidence).
		single := len(fit) == 1 && cr.Amount.Abs().GreaterThanOrEqual(decimal.NewFromInt(20))
		for _, p := range fit {
			d := daysBetween(p.Date, cr.Date)
			ad := max(d, -d)
			score := 0.6
			if worded {
				score += 0.2
			}
			if ad <= 45 {
				score += 0.1
			}
			if wordsMeet(pw, facts[p.ID].distinct) {
				score += 0.15
			}
			if single {
				score += 0.1
			}
			if !worded && !single {
				score = min(score, autoStory-0.05)
			}
			edges = append(edges, storyEdge{link: storyLink{From: p.ID, To: cr.ID, Role: RoleReimbursedBy}, score: score,
				days: ad, sub: cr.ID, amt: cr.Amount.Abs()})
		}
	}
	take(edges, func(e storyEdge) bool { return e.amt.LessThanOrEqual(left(e.link.From).Add(cent)) }, nil)

	// One «Expenses …» credit for several purchases: offered (never made) when exactly one set of
	// at most employerSetMax purchases within employerSetWindow days adds up to it.
	for _, cr := range unmatched {
		target := cr.Amount.Abs()
		var have []uuid.UUID
		for _, l := range all {
			if l.Role == RoleReimbursedBy && l.To == cr.ID {
				target = target.Sub(byID[l.From].Amount.Abs())
				have = append(have, l.From)
			}
		}
		if target.LessThanOrEqual(cent) || len(have) >= employerSetMax {
			continue
		}
		var pool []storyTx
		for _, p := range purchasesBetween(cr.Date.AddDate(0, 0, -employerSetWindow), cr.Date.AddDate(0, 0, reimburseBefore)) {
			a := p.Amount.Abs()
			if p.Currency == cr.Currency && !slices.Contains(have, p.ID) && !in.Rejected[keyOf(p.ID, cr.ID)] &&
				a.LessThanOrEqual(target.Add(cent)) && sameAmount(left(p.ID), a) {
				pool = append(pool, p)
			}
		}
		set, ok := uniqueSubset(pool, target, max(0, 2-len(have)), employerSetMax-len(have))
		if !ok {
			continue
		}
		for _, p := range set {
			if linked(p.ID, cr.ID) {
				continue
			}
			suggest = append(suggest, storyLink{From: p.ID, To: cr.ID, Role: RoleReimbursedBy, Confidence: 0.6})
		}
	}
	return auto, suggest
}

// subsetSteps bounds the search for a set of purchases: a busy month has too many sets to look at
// all of them, and a set found among so many is no evidence anyway.
const subsetSteps = 200_000

// uniqueSubset returns the one set of lo…k bookings of pool whose amounts add up to target (to the
// cent); ok is false when there is none, more than one, or the search ran too long.
func uniqueSubset(pool []storyTx, target decimal.Decimal, lo, k int) ([]storyTx, bool) {
	cents := func(d decimal.Decimal) int64 { return d.Abs().Shift(2).Round(0).IntPart() }
	items := slices.Clone(pool)
	slices.SortFunc(items, func(a, b storyTx) int { return cmp.Compare(cents(b.Amount), cents(a.Amount)) })
	want := cents(target)
	var found []storyTx
	count, steps := 0, 0
	var cur []storyTx
	var walk func(i int, sum int64) bool
	walk = func(i int, sum int64) bool {
		if steps++; steps > subsetSteps {
			return false
		}
		if sum == want {
			if len(cur) < lo || len(cur) == 0 {
				return true
			}
			count++
			found = slices.Clone(cur)
			return count < 2
		}
		if len(cur) == k {
			return true
		}
		for j := i; j < len(items); j++ {
			c := cents(items[j].Amount)
			if sum+c > want {
				continue
			}
			cur = append(cur, items[j])
			ok := walk(j+1, sum+c)
			cur = cur[:len(cur)-1]
			if !ok {
				return false
			}
		}
		return true
	}
	if !walk(0, 0) || count != 1 {
		return nil, false
	}
	return found, true
}

// storyFacts is what the matcher knows of a booking, computed once.
type storyFacts struct {
	p2p, purchase bool
	merchant      []string // the words of its merchant's names
	distinct      []string // of those, the ones that tell a merchant apart (no payment provider)
	keyWords      []string // the words of its merchant key that tell a merchant apart («paypal»: none)
}

type seriesKey struct{ iban, amount string }

// recurringParties are the IBAN and amount pairs of a recurring arrangement: three or more
// bookings of the same amount with the same person within a year (rent to a private landlord, a
// monthly transfer); equal amounts there are not a reversal.
func recurringParties(txs []storyTx) map[seriesKey]bool {
	count := map[seriesKey][]time.Time{}
	for _, t := range txs {
		if t.IBAN == "" {
			continue
		}
		k := seriesKey{t.IBAN, t.Amount.Abs().String()}
		count[k] = append(count[k], t.Date)
	}
	out := map[seriesKey]bool{}
	for k, dates := range count {
		if len(dates) < 3 {
			continue
		}
		slices.SortFunc(dates, func(a, b time.Time) int { return a.Compare(b) })
		for i := 0; i+2 < len(dates); i++ {
			if daysBetween(dates[i], dates[i+2]) <= 366 {
				out[k] = true
				break
			}
		}
	}
	return out
}

// Story is one chain of bookings as the caller sees it.
type Story struct {
	ID uuid.UUID
	// Anchor is the purchase the others net against (uuid.Nil: a story of transfers between
	// people).
	Anchor       uuid.UUID
	Title        string
	Status       StoryStatus
	Net          decimal.Decimal
	Currency     string
	Shared       bool
	ClosedByHand bool
	Members      []StoryMember
	Links        []StoryLinkView
	Expectations []StoryExpectation
}

// StoryStatus is whether anything is still expected.
type StoryStatus string

// Story statuses.
const (
	StoryOpen   StoryStatus = "open"
	StoryClosed StoryStatus = "closed"
)

// Member roles in a story.
const (
	MemberPurchase      = "purchase"
	MemberRefund        = "refund"
	MemberReimbursement = "reimbursement"
	MemberReturn        = "returned"
	MemberP2P           = "p2p"
	MemberOther         = "other"
)

// StoryMember is one booking of a story.
type StoryMember struct {
	ID          uuid.UUID
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	AccountName string
	Name        string
	Role        string
	// Person is «…3344» for a transfer with a private person; PersonNamed: the caller named them.
	Person      string
	PersonNamed bool
	Mine        bool
	Shared      bool
	// net is how the booking counts in the totals (netOwn, netPurchase against netTo, netNone).
	net   string
	netTo uuid.UUID
}

// How a story's booking counts in the totals (finance_story_members.net, stories_summary.go).
const (
	netOwn      = "own"      // as any booking: the purchase, an ordinary purchase grouped by hand
	netPurchase = "purchase" // as spending of the purchase it pays back (a refund, a reimbursement, its return)
	netNone     = "none"     // nowhere: money lent to a person and paid back
)

// confidentReturn: a return the story may derive «the event was cancelled» from.
func confidentReturn(l storyLink) bool {
	return l.Role == RoleReturnedTo && (l.Manual || l.Confidence >= 0.8)
}

// storyNets decides how each booking of a story counts: a refund and a reimbursement net against
// the purchase they point to, a return of a reimbursement against that purchase too; both ends of
// a return between people that pays back no purchase (a loan) count nowhere; everything else
// (the purchase, bookings grouped by hand) counts as it is.
func storyNets(ids []uuid.UUID, links []storyLink, txs map[uuid.UUID]storyTx) map[uuid.UUID]StoryMember {
	out := make(map[uuid.UUID]StoryMember, len(ids))
	for _, id := range ids {
		out[id] = StoryMember{net: netOwn}
	}
	set := func(id uuid.UUID, net string, to uuid.UUID) {
		if _, ok := out[id]; ok {
			out[id] = StoryMember{net: net, netTo: to}
		}
	}
	reimbOf := map[uuid.UUID]uuid.UUID{}
	for _, l := range links {
		switch l.Role {
		case RoleRefundOf:
			if txs[l.To].isPurchase() {
				set(l.From, netPurchase, l.To)
			}
		case RoleReimbursedBy:
			if txs[l.From].isPurchase() {
				set(l.To, netPurchase, l.From)
				reimbOf[l.To] = l.From
			}
		}
	}
	for _, l := range links {
		if l.Role != RoleReturnedTo {
			continue
		}
		if p, ok := reimbOf[l.To]; ok {
			set(l.From, netPurchase, p)
			continue
		}
		if out[l.From].net == netOwn {
			set(l.From, netNone, uuid.Nil)
		}
		if out[l.To].net == netOwn {
			set(l.To, netNone, uuid.Nil)
		}
	}
	return out
}

// StoryLinkView is a link of a story.
type StoryLinkView struct {
	From, To   uuid.UUID
	Role       string
	Manual     bool
	Confidence float64
}

// Expectation kinds.
const (
	ExpectRefund = "refund" // the purchase was cancelled: the merchant owes the money back
	ExpectOwed   = "owed"   // a person owes the caller money
	ExpectShare  = "share"  // a split bill: the other shares have not come yet
)

// StoryExpectation is money the story still waits for.
type StoryExpectation struct {
	Kind         string
	Amount       decimal.Decimal
	Counterparty string
	Since        time.Time
	Manual       bool
	// Overdue: waiting longer than expectTaskAfter days (a to-do is due).
	Overdue bool
}

// Story mark kinds (finance_story_marks.kind).
const (
	markExpectRefund = "expect_refund"
	markOwed         = "owed"
	markClosed       = "closed"
	markTask         = "task"
)

// storyMark is one of the owner's decisions about a story.
type storyMark struct {
	TxID         uuid.UUID
	Kind         string
	Amount       decimal.Decimal // zero: not given
	Counterparty string
	Note         string
	Created      time.Time
	Resolved     bool
}

// storyComponents groups bookings by links (and marks, which make a booking a story of its own).
// Each component lists its bookings in date order.
func storyComponents(links []storyLink, alone []uuid.UUID, txs map[uuid.UUID]storyTx) [][]uuid.UUID {
	parent := map[uuid.UUID]uuid.UUID{}
	var find func(uuid.UUID) uuid.UUID
	find = func(x uuid.UUID) uuid.UUID {
		p, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if p == x {
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	for _, l := range links {
		if _, ok := txs[l.From]; !ok {
			continue
		}
		if _, ok := txs[l.To]; !ok {
			continue
		}
		a, b := find(l.From), find(l.To)
		if a != b {
			parent[a] = b
		}
	}
	for _, id := range alone {
		if _, ok := txs[id]; ok {
			find(id)
		}
	}
	groups := map[uuid.UUID][]uuid.UUID{}
	for id := range parent {
		r := find(id)
		groups[r] = append(groups[r], id)
	}
	out := make([][]uuid.UUID, 0, len(groups))
	for _, g := range groups {
		slices.SortFunc(g, func(a, b uuid.UUID) int {
			if c := txs[a].Date.Compare(txs[b].Date); c != 0 {
				return c
			}
			return cmp.Compare(a.String(), b.String())
		})
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b []uuid.UUID) int { return cmp.Compare(a[0].String(), b[0].String()) })
	return out
}

// storyAnchor is the purchase of a story: the purchase refunds and reimbursements point to (the
// earliest), else for a story grouped by hand its earliest purchase; uuid.Nil when there is none.
func storyAnchor(ids []uuid.UUID, links []storyLink, txs map[uuid.UUID]storyTx) uuid.UUID {
	in := map[uuid.UUID]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var anchors []uuid.UUID
	for _, l := range links {
		switch {
		case l.Role == RoleRefundOf && in[l.To]:
			anchors = append(anchors, l.To)
		case l.Role == RoleReimbursedBy && in[l.From]:
			anchors = append(anchors, l.From)
		}
	}
	if len(anchors) == 0 {
		for _, id := range ids {
			if txs[id].isPurchase() {
				anchors = append(anchors, id)
			}
		}
	}
	if len(anchors) == 0 {
		return uuid.Nil
	}
	return slices.MinFunc(anchors, func(a, b uuid.UUID) int {
		if c := txs[a].Date.Compare(txs[b].Date); c != 0 {
			return c
		}
		return cmp.Compare(a.String(), b.String())
	})
}

// deriveStory builds the story of the bookings ids (date order) from its links and the owner's
// marks; today is the household's calendar day.
func deriveStory(ids []uuid.UUID, links []storyLink, marks []storyMark, txs map[uuid.UUID]storyTx,
	people map[string]string, me uuid.UUID, today time.Time) Story {
	in := map[uuid.UUID]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var own []storyLink
	for _, l := range links {
		if in[l.From] && in[l.To] {
			own = append(own, l)
		}
	}
	anchor := storyAnchor(ids, own, txs)
	// A story of one booking exists only by the owner's private mark: it is private.
	st := Story{Anchor: anchor, Shared: len(ids) > 1, Status: StoryClosed}
	st.ID = anchor
	if st.ID == uuid.Nil {
		st.ID = ids[0]
	}
	role := map[uuid.UUID]string{}
	reimbursements := map[uuid.UUID]bool{}
	for _, l := range own {
		switch l.Role {
		case RoleRefundOf:
			role[l.From] = MemberRefund
		case RoleReimbursedBy:
			role[l.To] = MemberReimbursement
			reimbursements[l.To] = true
		}
	}
	reversedReimb := decimal.Zero
	var lastReturn time.Time
	for _, l := range own {
		if l.Role != RoleReturnedTo {
			continue
		}
		if role[l.From] == "" {
			role[l.From] = MemberReturn
		}
		if role[l.To] == "" {
			role[l.To] = MemberP2P
		}
		if reimbursements[l.To] && confidentReturn(l) {
			reversedReimb = reversedReimb.Add(txs[l.To].Amount.Abs())
			if d := txs[l.From].Date; d.After(lastReturn) {
				lastReturn = d
			}
		}
	}
	nets := storyNets(ids, own, txs)
	purchaseAbs, refunds := decimal.Zero, decimal.Zero
	for _, id := range ids {
		t := txs[id]
		st.Net = st.Net.Add(t.Amount)
		st.Currency = t.Currency
		st.Shared = st.Shared && t.Shared
		r := role[id]
		switch {
		case id == anchor:
			r = MemberPurchase
		case r == "" && t.isP2P():
			r = MemberP2P
		case r == "":
			r = MemberOther
		}
		switch r {
		case MemberPurchase:
			purchaseAbs = purchaseAbs.Add(t.Amount.Abs())
		case MemberRefund:
			refunds = refunds.Add(t.Amount.Abs())
		}
		m := StoryMember{ID: id, Date: t.Date, Amount: t.Amount, Currency: t.Currency, AccountName: t.AccountName,
			Name: t.label(people), Role: r, Mine: t.OwnerID == me, Shared: t.Shared, net: nets[id].net, netTo: nets[id].netTo}
		if t.isP2P() {
			m.Person = maskedIBAN(t.IBAN)
			m.PersonNamed = people[t.IBAN] != ""
		}
		st.Members = append(st.Members, m)
	}
	for _, l := range own {
		st.Links = append(st.Links, StoryLinkView{From: l.From, To: l.To, Role: l.Role, Manual: l.Manual, Confidence: l.Confidence})
	}
	merchant := ""
	if anchor != uuid.Nil {
		merchant = txs[anchor].label(people)
		st.Title = merchant
	} else if len(st.Members) > 0 {
		st.Title = st.Members[0].Name
	}

	byKind := map[string]storyMark{}
	for _, m := range marks {
		if in[m.TxID] && !m.Resolved {
			if prev, ok := byKind[m.Kind]; !ok || m.Created.After(prev.Created) {
				byKind[m.Kind] = m
			}
		}
	}
	// The purchase was cancelled: a resale was sent back (derived), or the owner said so.
	if m, ok := byKind[markExpectRefund]; ok || reversedReimb.Sign() > 0 {
		want := purchaseAbs
		since := lastReturn
		cp := merchant
		manual := false
		if ok {
			manual = true
			if m.Amount.Sign() > 0 {
				want = m.Amount
			} else if want.IsZero() && txs[m.TxID].debit() {
				want = txs[m.TxID].Amount.Abs() // «отменено» on a booking that is no purchase
			}
			if m.Counterparty != "" {
				cp = m.Counterparty
			}
			if since.IsZero() || calDay(m.Created).Before(since) {
				since = calDay(m.Created)
			}
		}
		// The organiser refunds the whole ticket whatever the colleague paid; a resale still
		// standing is the colleague's to settle with the caller (an owed mark).
		if due := want.Sub(refunds); due.GreaterThan(cent) {
			st.Expectations = append(st.Expectations, StoryExpectation{Kind: ExpectRefund, Amount: due, Counterparty: cp,
				Since: since, Manual: manual, Overdue: daysBetween(since, today) >= expectTaskAfter})
		}
	}
	if m, ok := byKind[markOwed]; ok && m.Amount.Sign() > 0 {
		got := decimal.Zero
		for _, id := range ids {
			t := txs[id]
			if t.credit() && t.isP2P() && !t.Date.Before(calDay(m.Created)) && !(t.IBAN != "" && reversedBy(own, id)) {
				got = got.Add(t.Amount)
			}
		}
		if due := m.Amount.Sub(got); due.GreaterThan(cent) {
			cp := m.Counterparty
			st.Expectations = append(st.Expectations, StoryExpectation{Kind: ExpectOwed, Amount: due, Counterparty: cp,
				Since: calDay(m.Created), Manual: true, Overdue: daysBetween(calDay(m.Created), today) >= expectTaskAfter})
		}
	}
	// A split bill: every reimbursement is the same 1/n share (n ≥ 3) and fewer than n−1 came.
	if anchor != uuid.Nil && reversedReimb.IsZero() && refunds.IsZero() {
		n, k := 0, 0
		var share decimal.Decimal
		var last time.Time
		uniform := true
		for _, l := range own {
			if l.Role != RoleReimbursedBy || l.From != anchor {
				continue
			}
			x := shareOf(txs[l.To].Amount, txs[anchor].Amount)
			if n != 0 && x != n {
				uniform = false
			}
			n, share, k = x, txs[l.To].Amount.Abs(), k+1
			if d := txs[l.To].Date; d.After(last) {
				last = d
			}
		}
		if uniform && n >= 3 && k < n-1 {
			st.Expectations = append(st.Expectations, StoryExpectation{Kind: ExpectShare,
				Amount: share.Mul(decimal.NewFromInt(int64(n - 1 - k))), Since: last})
		}
	}
	if _, ok := byKind[markClosed]; ok {
		st.ClosedByHand = true
		return st
	}
	if len(st.Expectations) > 0 {
		st.Status = StoryOpen
	}
	return st
}

func reversedBy(links []storyLink, id uuid.UUID) bool {
	for _, l := range links {
		if l.Role == RoleReturnedTo && l.To == id {
			return true
		}
	}
	return false
}

func calDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
