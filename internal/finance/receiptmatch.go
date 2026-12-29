package finance

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The receipt matcher (pure): which bank transaction paid a receipt, invoice or order found in
// mail or in a document (a Drive scan, an upload, a mail attachment without a mail receipt).
// Deterministic, no LLM: amount first (exact, then ±0.5 % for card FX and rounding), then a date
// window per kind (booking or valuta date), then merchant similarity of normalised names, the
// alias table (receiptalias.go) and the references both sides carry (an order or invoice number
// in the remittance text, the IBAN an invoice asks to pay to). Payment intermediaries (PayPal,
// Klarna, Amazon Pay, Apple, Google) and delivery platforms (Wolt, Lieferando) book under their
// own name, so for them the merchant is looked for in the purpose text. Further passes: the same
// purchase mailed twice shares its booking, an order split into several charges or paid in Klarna
// instalments matches their sum, a charge that came late (a hotel paid at the stay) matches when
// it is the only one of that merchant and amount, and refunds (whole, one or two items, or any
// part with the order number) of a matched purchase are linked too. Anything unclear stays
// unmatched with its candidates and a probable reason, for a person to decide.

// Receipt statuses.
const (
	ReceiptMatched   = "matched"
	ReceiptUnmatched = "unmatched"
	ReceiptPaidOther = "paid_other"
	ReceiptAwaiting  = "awaiting"
)

// Link roles of evidence_links mail_extraction → transaction.
const (
	RolePayment = "payment"
	RoleRefund  = "refund"
)

// Probable reasons a receipt has no bank transaction.
const (
	ReasonAmbiguous       = "ambiguous"         // several transactions fit equally well
	ReasonPeriodNotLoaded = "period_not_loaded" // the bank data does not cover the date yet
	ReasonUnpaidInvoice   = "unpaid_invoice"    // an invoice past its due date without a payment
	ReasonPayPalBalance   = "paypal_balance"    // paid with PayPal, no PayPal booking: PayPal balance
	ReasonCash            = "cash"              // the mail says cash
	ReasonOtherAccount    = "not_connected"     // card or wallet: probably an account not connected
	ReasonOtherMethod     = "other_method"      // anything else
	ReasonForeignCurrency = "foreign_currency"  // the receipt is not in the account currency
	ReasonUnlinked        = "unlinked"          // a person removed the match
	ReasonAmountDiffers   = "amount_differs"    // the merchant charged a near but different amount
	// ReasonCardNotLoaded: paid by card, wallet or pay-later (or saying nothing) at a time no card
	// purchase of any connected account covers — the card's statement is not loaded (an Amex
	// paid off from checking, a PayPal funded by a card, Klarna before its account was connected).
	ReasonCardNotLoaded = "card_not_loaded"
	// ReasonDuplicate marks a receipt that is another mail or copy of a purchase: a MATCHED one
	// shares the booking its twin took (order confirmation and shipping mail, a scan of a mailed
	// receipt); an UNMATCHED one repeats a receipt that is unmatched too (shown once, §9.18).
	ReasonDuplicate = "duplicate"
)

// matchDoc is one payable as the matcher sees it.
type matchDoc struct {
	ID       uuid.UUID
	Kind     string // receipt, invoice, order
	Merchant string
	Total    decimal.Decimal // positive
	Currency string
	Date     time.Time
	Due      *time.Time
	Items    []decimal.Decimal // item amounts the mail lists (refunds of a single item)
	// Refs are the order and invoice numbers the doc names, folded (foldRef): they name ONE purchase.
	// AccountRefs are customer and contract numbers: they name the merchant's customer (every month's
	// bill carries the same one), so they identify the merchant, never the purchase. IBANs are the
	// accounts an invoice asks to pay to.
	Refs        []string
	AccountRefs []string
	IBANs       []string
	// CardLast4 are the last digits of the card the doc says was charged; PaidStated: it says the
	// amount is paid already.
	CardLast4  string
	PaidStated bool
	// Source is where the doc comes from (SourceMail, SourceDocument): a mail's order number and the
	// scanned invoice's number of one purchase differ, so different references across sources do
	// not mean different purchases.
	Source string
	// Shared: the doc is household-visible. A shared doc never shows that a private twin exists
	// (the duplicate pass, the «never matched» reason).
	Shared bool
}

// matchTx is one transaction as the matcher sees it.
type matchTx struct {
	ID       uuid.UUID
	Date     time.Time
	Value    *time.Time      // valuta date, when the bank gives one
	Amount   decimal.Decimal // signed: payments are negative
	Currency string
	Name     string // display name
	Merchant string // normalised merchant name
	Purpose  string
	IBAN     string // counterparty IBAN
	// RefText is the folded remittance text (purpose, end-to-end id, mandate reference) references
	// are looked up in; empty = derived from Purpose.
	RefText string
	// Cards are four-digit card numbers the booking names (masked card in the purpose, a card
	// account's last digits).
	Cards []string
	// Shared: the booking is household-visible (a link to it may be household only then).
	Shared bool
	// Cash: an entry on a cash wallet (§9.48).
	Cash bool
	// Card: a card purchase (a card account's booking, a card transaction code, a masked card in
	// the purpose): these bookings tell which period card payments are loaded for.
	Card bool
}

// matchLink is one transaction linked to a doc.
type matchLink struct {
	TxID       uuid.UUID
	Role       string
	Confidence float64
	// Visibility is set when the link is stored (linkVisibility), not by the matcher.
	Visibility scope.Visibility
}

// matchCandidate is a transaction that fits but not clearly enough.
type matchCandidate struct {
	TxID       uuid.UUID `json:"id"`
	Confidence float64   `json:"confidence"`
}

// matchResult is the matcher's verdict for one doc.
type matchResult struct {
	DocID      uuid.UUID
	Status     string
	Links      []matchLink
	Candidates []matchCandidate
	Reason     string
	Confidence float64
}

// coverage is the span the loaded bank data covers.
type coverage struct {
	From, To time.Time
	Empty    bool
}

// matchInput is everything one matcher run needs.
type matchInput struct {
	Docs  []matchDoc
	Txs   []matchTx
	Today time.Time
	// Claimed are transactions people linked by hand, per doc kind: auto matches avoid them.
	Claimed map[uuid.UUID]map[string]bool
	// Hints are payment methods read from the mail (port.Hint*), per doc, for the reasons.
	Hints map[uuid.UUID]string
	// Connected says which payment accounts the caller has (connectedPayment): "paypal" for a
	// PayPal wallet, "card" for a credit card account. A receipt paid that way without a booking is
	// then not blamed on a missing account.
	Connected map[string]bool
	// Aliases are the merchant names a person taught by matching by hand.
	Aliases learnedAliases
}

const (
	tolerancePct  = 0.005 // ±0.5 %
	strongMerch   = 0.5   // similarity that counts as "the same merchant"
	ambiguityGap  = 0.08  // a runner-up closer than this makes the best one ambiguous
	maxCandidates = 5
)

// window is the booking window of a doc kind (inclusive).
func window(d matchDoc) (time.Time, time.Time) {
	switch d.Kind {
	case "invoice":
		end := d.Date.AddDate(0, 0, 30)
		if d.Due != nil && d.Due.After(d.Date) {
			end = *d.Due
		}
		// Direct debits book a few days after the due date; transfers start on the issue day.
		return d.Date.AddDate(0, 0, -2), end.AddDate(0, 0, 5)
	case "order":
		// Shops charge on dispatch, up to two weeks later; a pay-later booking is dated at checkout,
		// which the confirmation mail may follow by a day or two.
		return d.Date.AddDate(0, 0, -3), d.Date.AddDate(0, 0, 14)
	default:
		// Card bookings land a few days after the purchase; a receipt mailed a day later.
		return d.Date.AddDate(0, 0, -2), d.Date.AddDate(0, 0, 5)
	}
}

func inWindow(t, from, to time.Time) bool { return !t.Before(from) && !t.After(to) }

// txInWindow: the booking or the valuta date is in the window.
func txInWindow(t *matchTx, from, to time.Time) bool {
	return inWindow(t.Date, from, to) || (t.Value != nil && inWindow(*t.Value, from, to))
}

// txDays is how many days the booking (or its valuta date, whichever is closer) is from day.
func txDays(t *matchTx, day time.Time) float64 {
	d := abs(float64(dayDiff(t.Date, day)))
	if t.Value != nil {
		d = min(d, abs(float64(dayDiff(*t.Value, day))))
	}
	return d
}

// amountFit is 1 for an exact amount, 0.8 within the tolerance, 0 otherwise.
func amountFit(total, paid decimal.Decimal) float64 {
	if paid.Equal(total) {
		return 1
	}
	tol := total.Mul(decimal.NewFromFloat(tolerancePct))
	if tol.LessThan(decimal.New(1, -2)) {
		tol = decimal.New(1, -2)
	}
	if paid.Sub(total).Abs().LessThanOrEqual(tol) {
		return 0.8
	}
	return 0
}

// intermediaries book payments under their own name; the merchant is in the purpose.
var intermediaries = []string{"paypal", "klarna", "amazon pay", "amazon payments", "apple", "google", "sumup", "stripe",
	"adyen", "mollie", "unzer", "computop", "wirecard", "payone"}

// platforms sell for others: a delivery or marketplace booking names the platform while the
// receipt names the restaurant or shop. Matched as whole words.
var platforms = []string{"wolt", "lieferando", "uber eats", "ubereats", "deliveroo", "foodora", "too good to go",
	"takeaway com", "just eat"}

func isIntermediary(s string) bool {
	k := matchKey(s)
	for _, i := range intermediaries {
		if strings.Contains(k, i) {
			return true
		}
	}
	for _, p := range platforms {
		if hasWords(k, p) {
			return true
		}
	}
	return false
}

// noiseWords are left out of merchant names before comparing.
var noiseWords = map[string]bool{"gmbh": true, "ag": true, "se": true, "kg": true, "co": true, "ohg": true, "ug": true,
	"mbh": true, "inc": true, "ltd": true, "llc": true, "sarl": true,
	"bv": true, "eu": true, "de": true, "com": true, "www": true, "the": true, "und": true, "europe": true, "deutschland": true, "germany": true, "online": true,
	"shop": true, "store": true, "markt": true, "filiale": true, "services": true, "service": true, "payments": true,
	"payment": true, "ihr": true, "einkauf": true, "bei": true, "et": true, "cie": true, "sca": true}

// accentFolder folds German umlauts the way banks spell them and other accents to their letter.
var accentFolder = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"á", "a", "à", "a", "â", "a", "å", "a", "ç", "c", "ñ", "n", "ó", "o", "ò", "o", "ô", "o", "ø", "o", "í", "i", "ì", "i",
	"î", "i", "ï", "i", "ú", "u", "ù", "u", "û", "u", "ł", "l", "š", "s", "č", "c", "ž", "z")

// matchKey folds a name for comparison: lower case, umlauts folded, punctuation as spaces.
func matchKey(s string) string {
	s = accentFolder.Replace(strings.ToLower(s))
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '&' || r == '+' {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func nameTokens(s string) []string {
	var out []string
	for _, w := range strings.Fields(matchKey(s)) {
		if !noiseWords[w] && (len(w) >= 2 || w == "o2") {
			out = append(out, w)
		}
	}
	return out
}

// merchantSim is how sure we are that text names merchant: 1 for the same canonical merchant or the
// merchant's name inside the text, else the share of the merchant's words found in the text.
func merchantSim(merchant, text string) float64 {
	if strings.TrimSpace(merchant) == "" || strings.TrimSpace(text) == "" {
		return 0
	}
	if a, ok := lookupDirectory(merchant); ok {
		if b, ok := lookupDirectory(text); ok && a.name == b.name {
			return 1
		}
	}
	mt := nameTokens(merchant)
	if len(mt) == 0 {
		return 0
	}
	tt := nameTokens(text)
	textJoined := " " + strings.Join(tt, " ") + " "
	compactM := strings.Join(mt, "")
	compactT := strings.Join(tt, "")
	if len(compactM) >= 4 && strings.Contains(compactT, compactM) {
		return 1
	}
	if strings.Contains(textJoined, " "+strings.Join(mt, " ")+" ") {
		return 1
	}
	have := map[string]bool{}
	for _, w := range tt {
		have[w] = true
	}
	hit := 0
	for _, w := range mt {
		if have[w] {
			hit++
			continue
		}
		// «zalando» in «zalandose», a shop's word glued to a store number.
		if len(w) >= 5 && strings.Contains(compactT, w) {
			hit++
		}
	}
	sim := float64(hit) / float64(len(mt))
	// The leading distinctive word names the shop on its own («Kranich Buch & Papier» is
	// «MOL*KRANICH ONLINE»): enough for a match, not for certainty.
	if lead := mt[0]; sim < 0.6 && len(lead) >= 5 && !genericWords[lead] && have[lead] {
		sim = 0.6
	}
	return max(sim, aliasSim(merchant, text))
}

// genericWords are leading words that name a kind of business or a place, not one business.
var genericWords = map[string]bool{"deutsche": true, "berliner": true, "berlin": true, "hamburger": true,
	"muenchner": true, "apotheke": true, "restaurant": true, "hotel": true, "praxis": true, "autohaus": true,
	"stadtwerke": true, "verlag": true, "gesellschaft": true, "zahnarzt": true, "bahnhof": true, "baeckerei": true,
	"backerei": true, "kiosk": true, "pizzeria": true, "friseur": true, "salon": true, "studio": true,
	"internationale": true, "international": true, "allgemeine": true, "kaufhaus": true, "getraenke": true,
	"versicherung": true, "sparkasse": true, "volksbank": true, "stiftung": true, "verein": true, "landes": true,
	"bundes": true, "stadt": true, "gemeinde": true, "klinik": true, "physio": true, "fitness": true, "store": true,
	"online": true, "amazon": true, "google": true, "apple": true}

// txSim is the merchant similarity of a doc and a transaction; intermediary is true when the
// transaction is booked by a payment intermediary (its own name says nothing about the merchant).
func txSim(d matchDoc, t matchTx) (sim float64, intermediary bool) { return txSimWith(d, t, nil) }

// txSimWith is txSim with the aliases a person taught.
func txSimWith(d matchDoc, t matchTx, learned learnedAliases) (sim float64, intermediary bool) {
	sim = max(merchantSim(d.Merchant, t.Name), merchantSim(d.Merchant, t.Merchant),
		learned.sim(d.Merchant, t.Name), learned.sim(d.Merchant, t.Merchant))
	intermediary = isIntermediary(t.Name) || isIntermediary(t.Merchant) || (t.Name == "" && t.Merchant == "")
	if intermediary || sim < strongMerch {
		// The purpose of a PayPal/Klarna booking (and of many card bookings) names the shop.
		sim = max(sim, merchantSim(d.Merchant, t.Purpose), learned.sim(d.Merchant, t.Purpose))
	}
	return sim, intermediary
}

// foldRef folds a reference for lookup: lower-case letters and digits only.
func foldRef(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// usableRef: long enough and with a digit, so «Rechnung» or a year is never a reference.
func usableRef(r string) bool {
	letters := strings.Trim(r, "0123456789") != ""
	return len(r) >= 5 && letters && strings.ContainsAny(r, "0123456789") || len(r) >= 8 && !letters
}

// refHit reports whether the transaction carries one of the doc's purchase references (an order
// or invoice number in the remittance text) or pays the IBAN an invoice names.
func refHit(d matchDoc, t *matchTx) bool {
	for _, r := range d.Refs {
		if usableRef(r) && strings.Contains(t.RefText, r) {
			return true
		}
	}
	return ibanHit(d, t)
}

// accountHit reports whether the transaction names the doc's customer or contract number: the
// booking is the merchant's (a direct debit carries the customer number every month), which says
// nothing about which bill it pays.
func accountHit(d matchDoc, t *matchTx) bool {
	for _, r := range d.AccountRefs {
		if usableRef(r) && strings.Contains(t.RefText, r) {
			return true
		}
	}
	return false
}

// ibanHit: the transaction pays the IBAN an invoice names (the merchant's account).
func ibanHit(d matchDoc, t *matchTx) bool {
	if t.IBAN != "" {
		for _, iban := range d.IBANs {
			if strings.EqualFold(strings.ReplaceAll(iban, " ", ""), t.IBAN) {
				return true
			}
		}
	}
	return false
}

// cardFit is +1 when the booking names the card the doc says was charged, -1 when it names
// another card, 0 when either side is silent.
func cardFit(d matchDoc, t *matchTx) float64 {
	if d.CardLast4 == "" || len(t.Cards) == 0 {
		return 0
	}
	if slices.Contains(t.Cards, d.CardLast4) {
		return 1
	}
	return -1
}

type scored struct {
	tx           *matchTx
	conf         float64
	sim          float64
	exact        bool
	intermediary bool
	ref          bool
	card         float64 // cardFit
}

// beats: a reference only s carries, or the right card against another one, decides between two
// payments that score alike.
func (s scored) beats(o scored) bool {
	return s.ref && !o.ref || s.ref == o.ref && s.card > 0 && o.card < 0
}

func dayDiff(a, b time.Time) int { return int(a.Sub(b).Hours() / 24) }

// score rates one payment candidate of a doc; ok is false when it does not fit at all.
func score(d matchDoc, t *matchTx, learned learnedAliases) (scored, bool) {
	if t.Amount.Sign() >= 0 || (d.Currency != "" && t.Currency != "" && d.Currency != t.Currency) {
		return scored{}, false
	}
	from, to := window(d)
	if !txInWindow(t, from, to) {
		return scored{}, false
	}
	af := amountFit(d.Total, t.Amount.Abs())
	if af == 0 {
		return scored{}, false
	}
	return rate(d, t, learned, af, from, to), true
}

// rate is the confidence of a payment that fits amount and window.
func rate(d matchDoc, t *matchTx, learned learnedAliases, af float64, from, to time.Time) scored {
	sim, inter := txSimWith(d, *t, learned)
	ref := refHit(d, t)
	if ref || accountHit(d, t) {
		sim = 1
	}
	span := max(1.0, float64(dayDiff(to, from)))
	closeness := 1 - min(1, txDays(t, d.Date)/span)
	base := 0.45
	if af < 1 {
		base = 0.35
	}
	conf := base + 0.4*sim + 0.15*closeness
	if ref {
		conf += 0.1 // a reference both carry settles ties
	}
	card := cardFit(d, t)
	conf += 0.08 * card
	conf = max(0.05, min(0.99, conf))
	return scored{tx: t, conf: conf, sim: sim, exact: af == 1, intermediary: inter, ref: ref, card: card}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// accept decides between the candidates of one doc (best first). A match needs the merchant to
// agree, or — for a nameless or intermediary booking — to be the only exact fit. A runner-up
// almost as good makes it ambiguous.
func accept(cands []scored) (scored, bool) {
	if len(cands) == 0 {
		return scored{}, false
	}
	best := cands[0]
	if len(cands) > 1 && best.conf-cands[1].conf < ambiguityGap && !best.beats(cands[1]) {
		return scored{}, false
	}
	if best.sim >= strongMerch {
		return best, true
	}
	if len(cands) == 1 && best.exact && best.intermediary {
		best.conf = min(best.conf, 0.6)
		return best, true
	}
	return scored{}, false
}

// docState is one doc during a run.
type docState struct {
	doc   matchDoc
	cands []scored
}

// claims tracks which doc took a transaction, per doc kind (a booking may pay the order and the
// receipt of one purchase, never two receipts).
type claims struct {
	by map[uuid.UUID]map[string]uuid.UUID // tx → kind → doc (uuid.Nil: a person's link)
}

func (c claims) taken(tx uuid.UUID, kind string) bool {
	_, ok := c.by[tx][kind]
	return ok
}

func (c claims) owner(tx uuid.UUID, kind string) (uuid.UUID, bool) {
	id, ok := c.by[tx][kind]
	return id, ok && id != uuid.Nil
}

func (c claims) claim(tx uuid.UUID, kind string, doc uuid.UUID) {
	if c.by[tx] == nil {
		c.by[tx] = map[string]uuid.UUID{}
	}
	c.by[tx][kind] = doc
}

// matchPayables runs the matcher over all docs at once: the surest matches claim their
// transaction first, so two receipts of the same amount do not both take one booking. A
// transaction may still pay docs of different kinds (the order and the receipt of one purchase).
func matchPayables(in matchInput) []matchResult {
	txs := slices.Clone(in.Txs)
	for i := range txs {
		if txs[i].RefText == "" {
			txs[i].RefText = foldRef(txs[i].Purpose)
		}
	}
	states := make([]*docState, len(in.Docs))
	byDoc := make(map[uuid.UUID]*docState, len(in.Docs))
	for i, d := range in.Docs {
		st := &docState{doc: d}
		for j := range txs {
			if s, ok := score(d, &txs[j], in.Aliases); ok {
				st.cands = append(st.cands, s)
			}
		}
		slices.SortStableFunc(st.cands, func(a, b scored) int {
			if c := cmp.Compare(b.conf, a.conf); c != 0 {
				return c
			}
			return cmp.Compare(txDays(a.tx, d.Date), txDays(b.tx, d.Date))
		})
		states[i] = st
		byDoc[d.ID] = st
	}
	cov := coverOf(txs)
	cardCov := coverOf(slices.DeleteFunc(slices.Clone(txs), func(t matchTx) bool { return !t.Card || t.Amount.Sign() >= 0 }))
	cl := claims{by: map[uuid.UUID]map[string]uuid.UUID{}}
	for id, kinds := range in.Claimed {
		for k := range kinds {
			cl.claim(id, k, uuid.Nil)
		}
	}
	free := func(st *docState) []scored {
		var out []scored
		for _, c := range st.cands {
			if !cl.taken(c.tx.ID, st.doc.Kind) {
				out = append(out, c)
			}
		}
		return out
	}
	taken := func(kind string) func(uuid.UUID) bool {
		return func(id uuid.UUID) bool { return cl.taken(id, kind) }
	}
	results := make(map[uuid.UUID]*matchResult, len(states))
	settle := func(st *docState, links []matchLink, conf float64, reason string) {
		for _, l := range links {
			cl.claim(l.TxID, st.doc.Kind, st.doc.ID)
		}
		results[st.doc.ID] = &matchResult{DocID: st.doc.ID, Status: ReceiptMatched, Links: links,
			Confidence: round3(conf), Reason: reason}
	}
	// Pass 1: single payments, surest first.
	order := slices.Clone(states)
	slices.SortStableFunc(order, func(a, b *docState) int {
		var ca, cb float64
		if len(a.cands) > 0 {
			ca = a.cands[0].conf
		}
		if len(b.cands) > 0 {
			cb = b.cands[0].conf
		}
		return cmp.Compare(cb, ca)
	})
	for _, st := range order {
		if best, ok := accept(free(st)); ok {
			settle(st, []matchLink{{TxID: best.tx.ID, Role: RolePayment, Confidence: round3(best.conf)}}, best.conf, "")
		}
	}
	// Pass 2: the same purchase in a second mail or a copy (order confirmation and shipping
	// notice, a scan of a mailed receipt) shares the booking its twin took.
	for _, st := range order {
		if results[st.doc.ID] != nil {
			continue
		}
		for _, c := range st.cands {
			twin, ok := cl.owner(c.tx.ID, st.doc.Kind)
			// Both reaching the booking with its merchant (or a reference) vouches for the merchant
			// even when the two mails name it differently (a PayPal payee and the shop's name).
			viaBooking := c.sim >= strongMerch || c.ref
			if !ok || results[twin] == nil || results[twin].Reason == ReasonDuplicate || !sameDocVia(st.doc, byDoc[twin].doc, viaBooking) {
				continue
			}
			var links []matchLink
			for _, l := range results[twin].Links {
				if l.Role == RolePayment {
					links = append(links, matchLink{TxID: l.TxID, Role: RolePayment, Confidence: round3(l.Confidence * 0.95)})
				}
			}
			dup := &matchResult{DocID: st.doc.ID, Status: ReceiptMatched, Links: links,
				Confidence: round3(results[twin].Confidence * 0.95), Reason: ReasonDuplicate}
			if st.doc.Shared && !byDoc[twin].doc.Shared {
				// A shared doc must not say a private copy exists (§9.1): it becomes the match, and the
				// private twin — only its owner sees it — the duplicate.
				dup.DocID, dup.Reason = twin, ReasonDuplicate
				results[st.doc.ID] = &matchResult{DocID: st.doc.ID, Status: ReceiptMatched, Links: results[twin].Links,
					Confidence: results[twin].Confidence}
				results[twin] = dup
				for _, l := range links {
					cl.claim(l.TxID, st.doc.Kind, st.doc.ID)
				}
				break
			}
			results[st.doc.ID] = dup
			break
		}
	}
	// Pass 3: orders split into several charges of the same merchant; purchases paid in equal
	// instalments (Klarna «Pay in 3», a monthly payment plan).
	for _, st := range order {
		if results[st.doc.ID] != nil {
			continue
		}
		if st.doc.Kind == "order" {
			if links, ok := splitMatch(st.doc, txs, taken(st.doc.Kind), in.Aliases); ok {
				settle(st, links, links[0].Confidence, "")
				continue
			}
		}
		if links, ok := instalmentMatch(st.doc, txs, taken(st.doc.Kind), in.Aliases, cov); ok {
			settle(st, links, links[0].Confidence, "")
		}
	}
	// Pass 4: a charge outside the usual window (a hotel charged at the stay, a pre-order on
	// dispatch, a booking dated before the mail) when it is the only one of that merchant and amount.
	for _, st := range order {
		if results[st.doc.ID] != nil {
			continue
		}
		if best, ok := lateMatch(st.doc, txs, taken(st.doc.Kind), in.Aliases); ok {
			settle(st, []matchLink{{TxID: best.tx.ID, Role: RolePayment, Confidence: round3(best.conf)}}, best.conf, "")
		}
	}
	// Pass 5: refunds of matched purchases.
	refunded := map[uuid.UUID]bool{}
	for _, st := range order {
		r := results[st.doc.ID]
		if r == nil || st.doc.Kind == "invoice" || r.Reason == ReasonDuplicate {
			continue
		}
		for _, l := range refundMatch(st.doc, txs, refunded, in.Aliases) {
			refunded[l.TxID] = true
			r.Links = append(r.Links, l)
		}
	}
	// Pass 6: paid in cash (the receipt says so, or a shop receipt that names no method): the one
	// free cash entry of exactly its total from the day before to three days after (§9.48).
	for _, st := range order {
		if results[st.doc.ID] != nil {
			continue
		}
		if best, ok := cashMatch(st.doc, in.Hints[st.doc.ID], txs, taken(st.doc.Kind)); ok {
			settle(st, []matchLink{{TxID: best, Role: RolePayment, Confidence: cashConfidence}}, cashConfidence, "")
		}
	}
	// The rest: unmatched with candidates and a probable reason, or awaiting payment.
	elsewhere, elsewhereShared := paidElsewhere(states, results, false), paidElsewhere(states, results, true)
	// Copies of one purchase none of which matched (an order confirmation and its shipping mails)
	// are listed once: the others are duplicates of the main one, without links.
	dupOf := unmatchedTwins(states, results)
	out := make([]matchResult, 0, len(states))
	for _, st := range states {
		if r := results[st.doc.ID]; r != nil {
			out = append(out, *r)
			continue
		}
		if dupOf[st.doc.ID] {
			out = append(out, matchResult{DocID: st.doc.ID, Status: ReceiptUnmatched, Reason: ReasonDuplicate})
			continue
		}
		r := matchResult{DocID: st.doc.ID, Status: ReceiptUnmatched}
		plausible := false
		for _, c := range st.cands {
			if len(r.Candidates) == maxCandidates {
				break
			}
			r.Candidates = append(r.Candidates, matchCandidate{TxID: c.tx.ID, Confidence: round3(c.conf)})
			// Only a payment that could be this merchant's makes the receipt ambiguous: a booking of
			// the right amount from an unrelated merchant stays a suggestion.
			plausible = plausible || c.sim >= strongMerch || c.ref || c.intermediary
		}
		var near []matchCandidate
		if !plausible {
			near = nearMisses(st.doc, txs, taken(st.doc.Kind), in.Aliases)
		}
		// A shared doc's reason counts shared docs only: the owner's private receipts of that
		// merchant must not show through it.
		never := elsewhere[merchantGroupKey(st.doc.Merchant)]
		if st.doc.Shared {
			never = elsewhereShared[merchantGroupKey(st.doc.Merchant)]
		}
		r.Status, r.Reason = unmatchedReason(reasonInput{doc: st.doc, candidates: plausible, near: len(near) > 0,
			cov: cov, cardCov: cardCov, today: in.Today, hint: in.Hints[st.doc.ID], connected: in.Connected, elsewhere: never})
		if r.Reason == ReasonAmountDiffers {
			r.Candidates = near
		}
		out = append(out, r)
	}
	return out
}

func round3(x float64) float64 { return float64(int(x*1000+0.5)) / 1000 }

// sameDoc reports whether two docs of one kind are the same purchase: same total and currency,
// and a shared purchase reference within two weeks (an order confirmation and its shipping mail;
// a subscription's mails repeat its id every month; one reference inside the other, like a shop's
// invoice number and the PayPal receipt's «<number>a1»), or (when the references say nothing) the
// same merchant within three days. Different references of one format (sameRefFormat) from one
// source mean different purchases; references of different formats (a payment provider's receipt
// number and the shop's order id) or from different sources (a mail's order number, the scanned
// invoice's number) say nothing.
func sameDoc(a, b matchDoc) bool { return sameDocVia(a, b, false) }

// sameDocVia is sameDoc; viaBooking: both docs reach the same booking with its merchant or a
// reference, which stands in for the merchant names agreeing.
func sameDocVia(a, b matchDoc, viaBooking bool) bool {
	if a.ID == b.ID || a.Kind != b.Kind || !a.Total.Equal(b.Total) || a.Currency != b.Currency {
		return false
	}
	apart := abs(float64(dayDiff(a.Date, b.Date)))
	shared, conflict := refRelation(a.Refs, b.Refs)
	if shared {
		return apart <= 14
	}
	if conflict && a.Source == b.Source {
		return false
	}
	if !viaBooking && max(merchantSim(a.Merchant, b.Merchant), merchantSim(b.Merchant, a.Merchant)) < strongMerch {
		return false
	}
	return apart <= 3
}

// refRelation compares two docs' purchase references: shared when one is the other or one holds
// the other (at least 8 characters); conflict when two references of one format differ.
func refRelation(a, b []string) (shared, conflict bool) {
	for _, x := range a {
		if !usableRef(x) {
			continue
		}
		for _, y := range b {
			if !usableRef(y) {
				continue
			}
			short, long := x, y
			if len(short) > len(long) {
				short, long = long, short
			}
			if x == y || len(short) >= 8 && strings.Contains(long, short) {
				return true, false
			}
			if sameRefFormat(x, y) {
				conflict = true
			}
		}
	}
	return false, conflict
}

// sameRefFormat: two references could be numbers of one series — the same mix of digits,
// letters and separators and about the same length. Random ids («MSD7K2L9QX», «M8DKQ2L7XZ») are
// one format; a payment provider's 17-digit receipt number and a shop's «AB-1234» are not.
func sameRefFormat(x, y string) bool {
	class := func(r string) (letters, digits, punct bool) {
		for _, c := range r {
			switch {
			case c >= '0' && c <= '9':
				digits = true
			case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
				letters = true
			default:
				punct = true
			}
		}
		return
	}
	l1, d1, p1 := class(x)
	l2, d2, p2 := class(y)
	return l1 == l2 && d1 == d2 && p1 == p2 && abs(float64(len(x)-len(y))) <= 2
}

// unmatchedTwins groups the docs left unmatched that are copies of one purchase (sameDoc with every
// doc of the group, so equal receipts days apart do not chain into one) and
// returns the ones that are not the group's main doc: the earliest, or the earliest shared one
// when the group has one — a shared doc never shows that a private copy exists (§9.1).
func unmatchedTwins(states []*docState, results map[uuid.UUID]*matchResult) map[uuid.UUID]bool {
	type bucketKey struct{ kind, total, currency string }
	buckets := map[bucketKey][]*docState{}
	for _, st := range states {
		if results[st.doc.ID] != nil {
			continue
		}
		k := bucketKey{st.doc.Kind, st.doc.Total.String(), st.doc.Currency}
		buckets[k] = append(buckets[k], st)
	}
	out := map[uuid.UUID]bool{}
	for _, list := range buckets {
		if len(list) < 2 {
			continue
		}
		slices.SortStableFunc(list, func(a, b *docState) int {
			if c := a.doc.Date.Compare(b.doc.Date); c != 0 {
				return c
			}
			return cmp.Compare(a.doc.ID.String(), b.doc.ID.String())
		})
		var groups [][]matchDoc
		for _, st := range list {
			placed := false
			for gi, g := range groups {
				if !slices.ContainsFunc(g, func(o matchDoc) bool { return !sameDoc(st.doc, o) }) {
					groups[gi] = append(g, st.doc)
					placed = true
					break
				}
			}
			if !placed {
				groups = append(groups, []matchDoc{st.doc})
			}
		}
		for _, g := range groups {
			main := 0
			if i := slices.IndexFunc(g, func(d matchDoc) bool { return d.Shared }); i >= 0 {
				main = i
			}
			for i, d := range g {
				if i != main {
					out[d.ID] = true
				}
			}
		}
	}
	return out
}

// splitMatch finds 2–3 charges of the order's merchant in its window that add up to the total. More
// than one such combination is ambiguous.
func splitMatch(d matchDoc, txs []matchTx, taken func(uuid.UUID) bool, learned learnedAliases) ([]matchLink, bool) {
	from, to := window(d)
	var pool []*matchTx
	for i := range txs {
		t := &txs[i]
		if t.Amount.Sign() >= 0 || taken(t.ID) || !txInWindow(t, from, to) || t.Amount.Abs().GreaterThan(d.Total) {
			continue
		}
		if d.Currency != "" && t.Currency != "" && d.Currency != t.Currency {
			continue
		}
		if sim, _ := txSimWith(d, *t, learned); sim < strongMerch && !refHit(d, t) {
			continue
		}
		pool = append(pool, t)
		if len(pool) == 12 {
			break
		}
	}
	var found [][]*matchTx
	n := len(pool)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			sum := pool[i].Amount.Abs().Add(pool[j].Amount.Abs())
			if amountFit(d.Total, sum) > 0 {
				found = append(found, []*matchTx{pool[i], pool[j]})
			}
			for k := j + 1; k < n; k++ {
				if amountFit(d.Total, sum.Add(pool[k].Amount.Abs())) > 0 {
					found = append(found, []*matchTx{pool[i], pool[j], pool[k]})
				}
			}
		}
	}
	if len(found) != 1 {
		return nil, false
	}
	links := make([]matchLink, len(found[0]))
	for i, t := range found[0] {
		links[i] = matchLink{TxID: t.ID, Role: RolePayment, Confidence: 0.7}
	}
	return links, true
}

// instalmentMatch finds a purchase paid in k equal instalments (2–6) of its merchant: the first in
// the doc's window, the others at least ten days apart within six months, k × the instalment = the
// total (to the cent per instalment; uneven cents like 33.34 + 33.33 + 33.33 when they add up
// exactly). The merchant must show exactly k such debits in that span, so a monthly subscription
// of that price never passes for a payment plan — which only holds when the bank data goes on long
// enough after the last instalment to show no further one (45 days, or the end of the span), unless
// the bookings say they are instalments.
func instalmentMatch(d matchDoc, txs []matchTx, taken func(uuid.UUID) bool, learned learnedAliases, cov coverage) ([]matchLink, bool) {
	from, to := window(d)
	end := d.Date.AddDate(0, 6, 10)
	byAmount := map[string][]*matchTx{}
	for i := range txs {
		t := &txs[i]
		if t.Amount.Sign() >= 0 || taken(t.ID) || t.Date.Before(from) || t.Date.After(end) ||
			!t.Amount.Abs().LessThan(d.Total) || (d.Currency != "" && t.Currency != "" && d.Currency != t.Currency) {
			continue
		}
		if sim, _ := txSimWith(d, *t, learned); sim < strongMerch && !refHit(d, t) {
			continue
		}
		k := t.Amount.Abs().StringFixed(2)
		byAmount[k] = append(byAmount[k], t)
	}
	// Plans: each amount on its own, and two amounts a cent apart together (uneven cents).
	type plan struct {
		list  []*matchTx
		exact bool // the sum must be the total to the cent
	}
	var plans []plan
	keys := slices.Sorted(maps.Keys(byAmount))
	for i, k := range keys {
		plans = append(plans, plan{list: byAmount[k]})
		if i+1 < len(keys) {
			a, b := decimal.RequireFromString(k), decimal.RequireFromString(keys[i+1])
			if b.Sub(a).Equal(decimal.New(1, -2)) {
				plans = append(plans, plan{list: append(slices.Clone(byAmount[k]), byAmount[keys[i+1]]...), exact: true})
			}
		}
	}
	var found []*matchTx
	for _, p := range plans {
		list := p.list
		k := int64(len(list))
		if k < 2 || k > 6 {
			continue
		}
		if p.exact {
			sum := decimal.Zero
			for _, t := range list {
				sum = sum.Add(t.Amount.Abs())
			}
			if !sum.Equal(d.Total) {
				continue
			}
		} else if list[0].Amount.Abs().Mul(decimal.NewFromInt(k)).Sub(d.Total).Abs().GreaterThan(decimal.New(k, -2)) {
			continue
		}
		slices.SortFunc(list, func(a, b *matchTx) int { return a.Date.Compare(b.Date) })
		if !txInWindow(list[0], from, to) {
			continue
		}
		spaced := true
		for i := 1; i < len(list); i++ {
			if dayDiff(list[i].Date, list[i-1].Date) < 10 {
				spaced = false
			}
		}
		if !spaced {
			continue
		}
		// Seen long enough: a monthly charge of that amount would have shown again.
		last := list[len(list)-1].Date
		seen := !cov.Empty && !cov.To.Before(minTime(end, last.AddDate(0, 0, 45)))
		if !seen && !slices.ContainsFunc(list, func(t *matchTx) bool { return !instalmentText(t) }) {
			seen = true
		}
		if !seen {
			continue
		}
		if found != nil {
			return nil, false // two plans fit: ambiguous
		}
		found = list
	}
	if found == nil {
		return nil, false
	}
	links := make([]matchLink, len(found))
	for i, t := range found {
		links[i] = matchLink{TxID: t.ID, Role: RolePayment, Confidence: 0.65}
	}
	return links, true
}

// instalmentWords are what a booking of an instalment says («Rate 2/3», «Ratenkauf», «Teilzahlung»).
var instalmentWords = []string{"rate", "raten", "ratenkauf", "ratenzahlung", "teilzahlung", "instalment", "installment",
	"pay in 3", "pay in 4", "in 3 raten", "in 4 raten"}

func instalmentText(t *matchTx) bool {
	k := matchKey(t.Name + " " + t.Purpose)
	for _, w := range instalmentWords {
		if hasWords(k, w) {
			return true
		}
	}
	return false
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// lateMatch finds the one exact charge of the doc's merchant (or with its reference) in a wider
// window: five days before to forty days after the usual one. Orders and invoices only (a shop
// card payment books within days), unless the booking carries the receipt's reference.
func lateMatch(d matchDoc, txs []matchTx, taken func(uuid.UUID) bool, learned learnedAliases) (scored, bool) {
	from, to := window(d)
	refOnly := d.Kind != "order" && d.Kind != "invoice"
	from, to = from.AddDate(0, 0, -5), to.AddDate(0, 0, 40)
	var found []scored
	for i := range txs {
		t := &txs[i]
		if t.Amount.Sign() >= 0 || taken(t.ID) || !txInWindow(t, from, to) || !t.Amount.Abs().Equal(d.Total) ||
			(d.Currency != "" && t.Currency != "" && d.Currency != t.Currency) {
			continue
		}
		s := rate(d, t, learned, 1, from, to)
		if s.sim < strongMerch || (refOnly && !s.ref) {
			continue
		}
		found = append(found, s)
	}
	if len(found) != 1 {
		return scored{}, false
	}
	best := found[0]
	best.conf = 0.6
	if best.ref {
		best.conf = 0.75
	}
	return best, true
}

// refundMatch finds credits from the doc's merchant within 60 days that return the whole total,
// one item or two items, or — when the credit names the order — any part of it.
func refundMatch(d matchDoc, txs []matchTx, used map[uuid.UUID]bool, learned learnedAliases) []matchLink {
	var out []matchLink
	for i := range txs {
		t := &txs[i]
		if t.Amount.Sign() <= 0 || used[t.ID] || t.Date.Before(d.Date) || t.Date.After(d.Date.AddDate(0, 0, 60)) {
			continue
		}
		ref := refHit(d, t)
		if sim, _ := txSimWith(d, *t, learned); sim < strongMerch && !ref {
			continue
		}
		amt := t.Amount
		fits := amt.Equal(d.Total) || (ref && amt.LessThan(d.Total))
		for i, it := range d.Items {
			if amt.Equal(it.Abs()) {
				fits = true
			}
			for _, other := range d.Items[i+1:] {
				if amt.Equal(it.Abs().Add(other.Abs())) {
					fits = true
				}
			}
		}
		if fits {
			conf := 0.6
			if ref {
				conf = 0.75
			}
			out = append(out, matchLink{TxID: t.ID, Role: RoleRefund, Confidence: conf})
		}
	}
	return out
}

// nearMisses are debits of the doc's merchant in its window, not taken by another doc, whose amount is near but not within
// the tolerance (up to 10 %, at least 2 €): a partial shipment, a tip, a currency conversion, a
// changed order. They become the candidates of an «amount differs» verdict.
func nearMisses(d matchDoc, txs []matchTx, taken func(uuid.UUID) bool, learned learnedAliases) []matchCandidate {
	from, to := window(d)
	limit := decimal.Max(decimal.NewFromInt(2), d.Total.Mul(decimal.NewFromFloat(0.1)))
	var out []matchCandidate
	for i := range txs {
		t := &txs[i]
		if t.Amount.Sign() >= 0 || taken(t.ID) || !txInWindow(t, from, to) || t.Amount.Abs().Sub(d.Total).Abs().GreaterThan(limit) {
			continue
		}
		sim, _ := txSimWith(d, *t, learned)
		if sim < strongMerch && !refHit(d, t) {
			continue
		}
		out = append(out, matchCandidate{TxID: t.ID, Confidence: round3(0.2 + 0.3*sim)})
		if len(out) == 3 {
			break
		}
	}
	return out
}

// paidElsewhere marks merchants (merchantGroupKey) whose docs were never matched although there
// are at least three: they are evidently paid through an account that is not connected.
// sharedOnly counts shared docs only (the reason of a shared doc).
func paidElsewhere(states []*docState, results map[uuid.UUID]*matchResult, sharedOnly bool) map[string]bool {
	type tally struct{ docs, matched int }
	by := map[string]*tally{}
	for _, st := range states {
		k := merchantGroupKey(st.doc.Merchant)
		if k == "" || (sharedOnly && !st.doc.Shared) {
			continue
		}
		if by[k] == nil {
			by[k] = &tally{}
		}
		by[k].docs++
		if results[st.doc.ID] != nil {
			by[k].matched++
		}
	}
	out := map[string]bool{}
	for k, t := range by {
		if t.docs >= 3 && t.matched == 0 {
			out[k] = true
		}
	}
	return out
}

func coverOf(all []matchTx) coverage {
	// Cash entries say nothing about which period the bank data covers.
	txs := slices.DeleteFunc(slices.Clone(all), func(t matchTx) bool { return t.Cash })
	if len(txs) == 0 {
		return coverage{Empty: true}
	}
	c := coverage{From: txs[0].Date, To: txs[0].Date}
	for _, t := range txs[1:] {
		if t.Date.Before(c.From) {
			c.From = t.Date
		}
		if t.Date.After(c.To) {
			c.To = t.Date
		}
	}
	return c
}

// reasonInput is what the reason of an unmatched doc depends on.
type reasonInput struct {
	doc        matchDoc
	candidates bool // payments that fit but not clearly enough
	near       bool // the merchant charged a near amount
	cov        coverage
	cardCov    coverage // the span card purchases are loaded for
	today      time.Time
	hint       string
	connected  map[string]bool
	elsewhere  bool // the merchant's docs are never matched
}

// paidHints are payment methods that settle a purchase at once: an invoice that names one is
// paid, not awaiting payment.
var paidHints = map[string]bool{"paypal": true, "klarna": true, "card": true, "apple_pay": true, "google_pay": true,
	"amazon_pay": true, "cash": true}

// unmatchedReason is the status and probable reason of a doc without a match.
func unmatchedReason(in reasonInput) (string, string) {
	d := in.doc
	// Payments that fit but not clearly enough come first: an invoice with candidates is probably
	// paid already, so it is not shown as awaiting (nor gets a «pay by» to-do).
	if in.candidates {
		return ReceiptUnmatched, ReasonAmbiguous
	}
	settled := paidHints[in.hint] || d.PaidStated
	if d.Kind == "invoice" && !settled {
		due := d.Date.AddDate(0, 0, 30)
		if d.Due != nil {
			due = *d.Due
		}
		if !due.Before(in.today) {
			return ReceiptAwaiting, ""
		}
	}
	// Paid in cash: no bank booking will ever come, whatever period the bank data covers (§9.48:
	// a cash entry is missing).
	if in.hint == "cash" && (d.Currency == "" || d.Currency == "EUR") {
		return ReceiptUnmatched, ReasonCash
	}
	from, to := window(d)
	switch {
	case in.cov.Empty || from.Before(in.cov.From) || to.After(in.cov.To):
		return ReceiptUnmatched, ReasonPeriodNotLoaded
	case d.Currency != "" && d.Currency != "EUR":
		return ReceiptUnmatched, ReasonForeignCurrency
	case in.near:
		return ReceiptUnmatched, ReasonAmountDiffers
	}
	// An invoice to pay by transfer or debit (a stated due date says so too) that no booking paid
	// is unpaid; one the text says is paid, or settled by card or wallet, is a purchase like any.
	if d.Kind == "invoice" && !settled && (d.Due != nil || in.hint == "transfer" || in.hint == "direct_debit") {
		return ReceiptUnmatched, ReasonUnpaidInvoice
	}
	// Paid by card, wallet or pay-later (or the mail does not say, and the merchant is never in the
	// bank data, so no debit either) at a time no connected account shows a single card purchase:
	// the card the purchase went on is not loaded (§9.18). The bank data as a whole may well cover
	// the date (a checking account paying the card off monthly). Card data that ends only days
	// before the rest is not «not loaded»: the newest card purchases are still pending.
	if cardPaid(in) && (in.hint != "" || in.elsewhere) && (d.Kind != "invoice" || settled) && cardNotLoaded(in, from, to) {
		return ReceiptUnmatched, ReasonCardNotLoaded
	}
	switch in.hint {
	case "paypal":
		if in.connected["paypal"] {
			// PayPal is connected: its bookings would carry the merchant.
			return ReceiptUnmatched, ReasonOtherMethod
		}
		return ReceiptUnmatched, ReasonPayPalBalance
	case "cash":
		return ReceiptUnmatched, ReasonCash
	case "card", "apple_pay", "google_pay", "amazon_pay":
		if in.hint == "card" && in.connected["card"] {
			return ReceiptUnmatched, ReasonOtherMethod
		}
		return ReceiptUnmatched, ReasonOtherAccount
	case "klarna":
		// Klarna is a connected account here: a Klarna purchase without a booking is not «account
		// not connected» (pay later / instalments book differently) — unless the merchant is never
		// found in the bank data (a mail footer advertising Klarna is no payment).
		if in.elsewhere {
			return ReceiptUnmatched, ReasonOtherAccount
		}
		return ReceiptUnmatched, ReasonOtherMethod
	}
	// Never one booking for this merchant although its bank data is loaded: it is paid through an
	// account that is not connected (a card, a PayPal balance).
	if in.elsewhere {
		return ReceiptUnmatched, ReasonOtherAccount
	}
	if d.Kind == "invoice" && !settled {
		return ReceiptUnmatched, ReasonUnpaidInvoice
	}
	return ReceiptUnmatched, ReasonOtherMethod
}

// cardStale: card purchases may lag the rest of the bank data by this many days (pending,
// booked days later) before the card data counts as ending.
const cardStale = 14

// cardNotLoaded: no card purchase is loaded for the doc's window — none at all, none that early,
// or the card data stopped well before the rest of the bank data.
func cardNotLoaded(in reasonInput, from, to time.Time) bool {
	if in.cardCov.Empty || from.Before(in.cardCov.From) {
		return true
	}
	return to.After(in.cardCov.To) && in.cardCov.To.Before(in.cov.To.AddDate(0, 0, -cardStale))
}

// cardPaid: the doc was paid (or may have been) by card, a wallet or pay-later — a connected
// PayPal wallet carries its own purchases, so a PayPal payment is a card one only without it.
func cardPaid(in reasonInput) bool {
	switch in.hint {
	case "", "card", "apple_pay", "google_pay", "amazon_pay", "klarna":
		return true
	case "paypal":
		return !in.connected["paypal"]
	}
	return false
}

// connectedPayment lists the payment accounts among the visible ones for the reasons: "paypal"
// when a PayPal wallet is there, "card" for a credit card account.
func connectedPayment(accounts map[uuid.UUID]pairAccount) map[string]bool {
	out := map[string]bool{}
	for _, a := range accounts {
		if a.Kind == KindCard {
			out["card"] = true
		}
		if in, ok := institutionOf(joinWords(a.Words)); ok && in.key == "paypal" {
			out["paypal"] = true
		}
	}
	return out
}

// cashConfidence is the confidence of a cash match by amount and day alone.
const cashConfidence = 0.8

// cashMatch finds the single free cash entry that pays d: d says cash (or is a paper receipt that
// names no method), the entry is a payment of exactly d's total in EUR, booked from the day before d's
// date to three days after.
func cashMatch(d matchDoc, hint string, txs []matchTx, taken func(uuid.UUID) bool) (uuid.UUID, bool) {
	// Without a hint only a paper shop receipt (a document without a card number): an online
	// shop's mail receipt is not paid in cash.
	if hint != "cash" && (hint != "" || d.Kind != "receipt" || d.Source != SourceDocument || d.CardLast4 != "") {
		return uuid.Nil, false
	}
	if (d.Currency != "" && d.Currency != "EUR") || !d.Total.IsPositive() {
		return uuid.Nil, false
	}
	var hit uuid.UUID
	n := 0
	for i := range txs {
		t := &txs[i]
		if !t.Cash || t.Currency != "EUR" || t.Amount.Sign() >= 0 || !t.Amount.Abs().Equal(d.Total) || taken(t.ID) {
			continue
		}
		if dd := dayDiff(t.Date, d.Date); dd < -1 || dd > 3 {
			continue
		}
		hit = t.ID
		n++
	}
	return hit, n == 1
}
