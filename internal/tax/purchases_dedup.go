package tax

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Duplicates across purchases (ARCHITECTURE.md §9.83). One payment often reaches the register
// several times without anything linking the copies: the vendor's invoice and its web receipt
// (net items on one, gross on the other), a PDF and the mail it came with under another merchant
// spelling (a product domain vs the company name), the PayPal receipt of the same charge
// («PayPal *Vendor»), a USD invoice next to the EUR charge, an unlinked bank debit. The grouping
// keeps them apart (nothing joins them), so the copies count twice once accepted.
//
// The pass below marks such copies: same owner and vendor (brand key with PayPal and «www.»
// unwrapped and a few brand aliases), amount equal or net/gross at a German VAT rate (19 %, 7 %;
// a reverse-charge invoice shows no VAT and is equal) or, in another currency, within the card and
// PayPal FX spread of the ECB conversion, dates within dupWindowDays, and a different kind of
// evidence (invoice vs receipt, document vs mail, PayPal vs the vendor, a bank debit vs a
// receipt) — two receipts of the same kind are two purchases, and two debits are two payments.
// Distinct order numbers of one numbering scheme are never copies (dupRefsConflict); the
// vendor's receipt number next to Klarna's or PayPal's reference for the same charge is no
// conflict. A looser fallback (dupLoose) links a bank debit and an unlinked receipt, mail or
// document of another merchant spelling: equal amount in one currency, dated within
// dupLooseDays, and a vendor token in common (an alias, or the brand inside the other's text). The best-documented purchase stays (a document with
// VAT, then a document, then a payment, then an invoice; an ECB-converted foreign amount yields to
// the EUR amount actually charged); the others get FlagPossibleDuplicate: never in a bulk or
// automatic accept, never in a class cap. Nothing is decided for the person: an accepted line
// keeps its decision and its item; when more than one purchase of a group is accepted, R019
// «accepted_duplicate» lists them and plan_tax_purchases{lines:[{id, duplicate_of}]} rejects
// the copy.

// dupWindowDays is how far apart the copies of one payment may be dated: an invoice, its receipt
// and the card or direct debit (the unlinked-receipt guard uses the same window).
const dupWindowDays = 10

// dupLooseDays is the window of the looser fallback (dupLoose): a card or direct debit is booked
// within a few days of the receipt.
const dupLooseDays = 3

// dupFXSpread is how far a foreign amount's EUR conversion and the EUR amount charged for it may
// differ: card schemes and PayPal convert at their own rate (PayPal adds up to about 4 %).
var dupFXSpread = decimal.RequireFromString("0.06")

// dupVATRates are the German VAT rates a net amount and its gross may differ by (§12 UStG).
var dupVATRates = []decimal.Decimal{decimal.RequireFromString("0.19"), decimal.RequireFromString("0.07")}

// dupBrandAliases maps a product's brand key (a product domain) to its vendor's (the legal entity
// on the invoice: one vendor, two spellings on its papers). Generic public vendors only.
var dupBrandAliases = map[string]string{
	"claude":  "anthropic",
	"chatgpt": "openai",
	"aws":     "amazon",
}

// dupWrappers are prefixes of a merchant_norm that name the channel, not the vendor.
var dupWrappers = []string{"paypal-", "paypal.", "pp-", "www.", "klarna-", "sumup-"}

// dupNoBrand are brand keys that say nothing about the vendor.
var dupNoBrand = []string{"", unknownMerchantNorm, "paypal", "klarna", "pp", "www", "sumup", "stripe"}

// dupTokenStop are merchant_norm tokens that name a legal form, a place or a trade, never a vendor.
var dupTokenStop = []string{"gmbh", "corp", "sarl", "limited", "online", "shop", "store", "service", "services",
	"payment", "payments", "digital", "europe", "germany", "deutschland", "international", "intl", "holding",
	"group", "company", "systems", "technologies", "software", "media", "markt", "handel", "berlin", "munchen",
	"hamburg", "lastschrift", "sepa", "kartenzahlung", "visa", "mastercard", "debit", "card"}

// dupUnwrap is a merchant_norm without its channel prefixes; wrapped reports a PayPal one.
func dupUnwrap(merchantNorm string) (string, bool) {
	n, wrapped := merchantNorm, false
	for again := true; again; {
		again = false
		for _, w := range dupWrappers {
			if strings.HasPrefix(n, w) && len(n) > len(w) {
				n, again = n[len(w):], true
				wrapped = wrapped || strings.HasPrefix(w, "p")
			}
		}
	}
	return n, wrapped
}

// dupBrand is the vendor key two copies of one payment share.
func dupBrand(merchantNorm string) (string, bool) {
	n, wrapped := dupUnwrap(merchantNorm)
	b := brandKey(n)
	if a, ok := dupBrandAliases[b]; ok {
		b = a
	}
	if len(b) < 2 || slices.Contains(dupNoBrand, b) {
		return "", wrapped
	}
	return b, wrapped
}

// Evidence kinds of a purchase (bits).
const (
	dupEvDocument = 1 << iota
	dupEvInvoice
	dupEvReceipt
	dupEvOrder
	dupEvPayment
	dupEvPayPal
)

// dupCand is one purchase as the pass compares it.
type dupCand struct {
	idx      int
	owner    uuid.UUID
	brand    string
	day      time.Time
	orig     decimal.Decimal
	currency string
	eur      decimal.Decimal
	ecb      bool
	evidence int
	docVAT   bool
	lines    int
	tokens   []string // vendor tokens of the merchant_norm (dupTokens), for dupLoose
	refs     []string // order numbers (drafts only; stored purchases keep none)
	key      string   // a stable tie-breaker
}

// dupCandidate builds the comparison view of a purchase; ok is false for one that cannot be a copy
// or keep one (not paid, no EUR amount, nothing positive, no vendor).
func dupCandidate(idx int, p Purchase, members []PurchaseMember, lines []PurchaseLine, refs []string, key string) (dupCand, bool) {
	if p.Status != PurchasePaid || p.AmountEUR == nil || !p.AmountEUR.IsPositive() || !p.AmountOrig.IsPositive() {
		return dupCand{}, false
	}
	brand, wrapped := dupBrand(p.MerchantNorm)
	tokens := dupTokens(p.MerchantNorm)
	if brand == "" && len(tokens) == 0 {
		return dupCand{}, false
	}
	c := dupCand{idx: idx, owner: p.OwnerID, brand: brand, tokens: tokens, day: dayOnly(p.PaidOn), orig: p.AmountOrig,
		currency: fxport.Normalize(firstNonEmpty(p.Currency, "EUR")), eur: *p.AmountEUR, ecb: p.FXSource == fxSourceECB,
		refs: refs, key: key}
	if wrapped || p.PaymentChannel == channelPayPal {
		c.evidence |= dupEvPayPal
	}
	for _, m := range members {
		switch {
		case m.SubjectKind == memberDocument:
			c.evidence |= dupEvDocument
		case m.SubjectKind == memberTransaction && m.Role == rolePayment:
			c.evidence |= dupEvPayment
		case m.SubjectKind == memberExtraction && m.Role == roleInvoice:
			c.evidence |= dupEvInvoice
		case m.SubjectKind == memberExtraction && m.Role == roleReceipt:
			c.evidence |= dupEvReceipt
		case m.SubjectKind == memberExtraction && m.Role == roleOrder:
			c.evidence |= dupEvOrder
		}
	}
	for _, l := range lines {
		if l.LineNo != differenceLineNo {
			c.lines++
		}
		if l.VATRate != nil && c.evidence&dupEvDocument != 0 {
			c.docVAT = true
		}
	}
	return c, true
}

// dupAmounts reports amounts of one payment: equal, net and gross at a German rate, or in
// different currencies within the FX spread of their EUR amounts.
func dupAmounts(a, b dupCand) bool {
	cent := decimal.RequireFromString("0.01")
	if a.currency == b.currency {
		if a.orig.Sub(b.orig).Abs().LessThanOrEqual(cent) {
			return true
		}
		lo, hi := decimal.Min(a.orig, b.orig), decimal.Max(a.orig, b.orig)
		for _, r := range dupVATRates {
			if lo.Mul(decimal.NewFromInt(1).Add(r)).Round(2).Sub(hi).Abs().LessThanOrEqual(cent.Add(cent)) {
				return true
			}
		}
		return false
	}
	lo := decimal.Min(a.eur, b.eur)
	return a.eur.Sub(b.eur).Abs().LessThanOrEqual(lo.Mul(dupFXSpread).Add(cent))
}

// dupTokens are the vendor tokens of a merchant_norm: its brand and every further token of at
// least four letters (aliases applied), without legal forms, places and channel names.
func dupTokens(merchantNorm string) []string {
	n, _ := dupUnwrap(merchantNorm)
	var out []string
	addTok := func(t string) {
		if a, ok := dupBrandAliases[t]; ok {
			t = a
		}
		if len(t) < 2 || slices.Contains(dupNoBrand, t) || slices.Contains(dupTokenStop, t) || slices.Contains(out, t) {
			return
		}
		out = append(out, t)
	}
	if b, _ := dupBrand(merchantNorm); b != "" {
		addTok(b)
	}
	for _, t := range strings.FieldsFunc(n, func(r rune) bool { return r == '.' || r == '-' || r == '_' }) {
		if len(t) >= 4 || dupBrandAliases[t] != "" {
			addTok(t)
		}
	}
	return out
}

// dupRefShape is an order number's numbering scheme: digits as 9, letters as A, the rest kept
// ("302-1234567-1234567" → "999-9999999-9999999").
func dupRefShape(ref string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9':
			return '9'
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
			return 'A'
		}
		return r
	}, ref)
}

// dupRefsConflict reports order numbers that tell two purchases apart: none in common, and two of
// one numbering scheme. The vendor's receipt number and the payment service's reference of the
// same charge (Klarna, PayPal) are of different schemes and no conflict.
func dupRefsConflict(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 || slices.ContainsFunc(a, func(r string) bool { return slices.Contains(b, r) }) {
		return false
	}
	for _, ra := range a {
		for _, rb := range b {
			if dupRefShape(ra) == dupRefShape(rb) {
				return true
			}
		}
	}
	return false
}

// dupRelated reports two purchases that look like copies of one payment.
func dupRelated(a, b dupCand) bool {
	if a.owner != b.owner || a.brand == "" || a.brand != b.brand || absDays(a.day, b.day) > dupWindowDays {
		return dupLoose(a, b)
	}
	if a.evidence == b.evidence || a.evidence&b.evidence&dupEvPayment != 0 {
		return false // the same kind of paper twice, or two debits: two purchases
	}
	if dupRefsConflict(a.refs, b.refs) {
		return false
	}
	return dupAmounts(a, b)
}

// dupLoose is the fallback for two merchant spellings the brand key keeps apart: a bank debit
// and a receipt, mail or document without one, the same amount in one currency within
// dupLooseDays, and a vendor token in common (an alias, or the brand inside the other's name).
// Two unrelated merchants share no token, so equal prices of theirs stay apart.
func dupLoose(a, b dupCand) bool {
	if a.owner != b.owner || absDays(a.day, b.day) > dupLooseDays {
		return false
	}
	if (a.evidence&dupEvPayment != 0) == (b.evidence&dupEvPayment != 0) {
		return false // a debit and its paper, not two papers or two debits
	}
	if a.currency != b.currency || a.orig.Sub(b.orig).Abs().GreaterThan(decimal.RequireFromString("0.01")) {
		return false
	}
	if dupRefsConflict(a.refs, b.refs) {
		return false
	}
	return slices.ContainsFunc(a.tokens, func(t string) bool { return slices.Contains(b.tokens, t) })
}

// dupBetter orders the purchase kept first: the EUR amount actually charged before an ECB
// conversion, a document with VAT, a document, a payment, an invoice, more lines, the vendor's own
// paper before the PayPal copy, then the earlier day and the key.
func dupBetter(a, b dupCand) int {
	flag := func(ok bool) int {
		if ok {
			return 0
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(flag(!a.ecb), flag(!b.ecb)),
		cmp.Compare(flag(a.docVAT), flag(b.docVAT)),
		cmp.Compare(flag(a.evidence&dupEvDocument != 0), flag(b.evidence&dupEvDocument != 0)),
		cmp.Compare(flag(a.evidence&dupEvPayment != 0), flag(b.evidence&dupEvPayment != 0)),
		cmp.Compare(flag(a.evidence&dupEvInvoice != 0), flag(b.evidence&dupEvInvoice != 0)),
		cmp.Compare(b.lines, a.lines),
		cmp.Compare(flag(a.evidence&dupEvPayPal == 0), flag(b.evidence&dupEvPayPal == 0)),
		a.day.Compare(b.day),
		strings.Compare(a.key, b.key))
}

// assignDuplicates maps each copy (by idx) to the purchase kept (idx). Per owner the best
// purchase is kept first; each later one is a copy of the first kept purchase it relates to, else
// kept itself.
func assignDuplicates(cands []dupCand) map[int]int {
	out := map[int]int{}
	byOwner := map[uuid.UUID][]dupCand{}
	for _, c := range cands {
		byOwner[c.owner] = append(byOwner[c.owner], c)
	}
	for _, cs := range byOwner {
		if len(cs) < 2 {
			continue
		}
		slices.SortFunc(cs, dupBetter)
		var kept []dupCand
		for _, c := range cs {
			k := slices.IndexFunc(kept, func(k dupCand) bool { return dupRelated(k, c) })
			if k >= 0 {
				out[c.idx] = kept[k].idx
				continue
			}
			kept = append(kept, c)
		}
	}
	return out
}

// markCrossDuplicates flags the drafts that copy another draft's payment (FlagPossibleDuplicate)
// and refreshes their fingerprints.
func markCrossDuplicates(ds []purchaseDraft) {
	cands := make([]dupCand, 0, len(ds))
	for i, d := range ds {
		lines := make([]PurchaseLine, len(d.Lines))
		for k, l := range d.Lines {
			lines[k] = l.Line
		}
		key := ""
		if len(d.Keys) > 0 {
			key = d.Keys[0].Kind + ":" + d.Keys[0].ID.String()
		}
		if c, ok := dupCandidate(i, d.Purchase, d.Members, lines, d.refs, key); ok {
			cands = append(cands, c)
		}
	}
	for i := range assignDuplicates(cands) {
		p := &ds[i].Purchase
		p.Flags = append(p.Flags, FlagPossibleDuplicate)
		slices.Sort(p.Flags)
		p.Flags = slices.Compact(p.Flags)
		p.Fingerprint = fingerprint(ds[i])
	}
}

// crossDuplicate reports a stored purchase the pass marked as a copy of another (a bank-only
// candidate next to an unlinked receipt has the status possible_duplicate instead).
func crossDuplicate(p Purchase) bool {
	return p.Status == PurchasePaid && slices.Contains(p.Flags, FlagPossibleDuplicate)
}

// duplicateKeepers maps every stored copy (crossDuplicate) to the purchase kept for it: the best
// unmarked purchase of the same owner it relates to. A copy whose kept purchase is gone (or not
// visible) maps to nothing.
func duplicateKeepers(ps []Purchase) map[uuid.UUID]uuid.UUID {
	var dups, kept []dupCand
	for i, p := range ps {
		c, ok := dupCandidate(i, p, p.Members, p.Lines, nil, p.ID.String())
		if !ok {
			continue
		}
		if crossDuplicate(p) {
			dups = append(dups, c)
		} else {
			kept = append(kept, c)
		}
	}
	out := map[uuid.UUID]uuid.UUID{}
	if len(dups) == 0 {
		return out
	}
	slices.SortFunc(kept, dupBetter)
	for _, d := range dups {
		if k := slices.IndexFunc(kept, func(k dupCand) bool { return dupRelated(k, d) }); k >= 0 {
			out[ps[d.idx].ID] = ps[kept[k].idx].ID
		}
	}
	return out
}

// dupGroup is a kept purchase with its copies.
type dupGroup struct {
	Kept   *Purchase
	Copies []*Purchase
}

// Accepted returns the purchases of the group with an accepted line, kept one first.
func (g dupGroup) Accepted() []*Purchase {
	var out []*Purchase
	for _, p := range append([]*Purchase{g.Kept}, g.Copies...) {
		if hasDecided(*p, DecisionAccepted) {
			out = append(out, p)
		}
	}
	return out
}

// duplicateGroups groups the stored purchases by the purchase kept (keys: every member's id).
func duplicateGroups(ps []Purchase) map[uuid.UUID]*dupGroup {
	keepers := duplicateKeepers(ps)
	byID := map[uuid.UUID]*Purchase{}
	for i := range ps {
		byID[ps[i].ID] = &ps[i]
	}
	out := map[uuid.UUID]*dupGroup{}
	ids := make([]uuid.UUID, 0, len(keepers))
	for d := range keepers {
		ids = append(ids, d)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	for _, d := range ids {
		k := keepers[d]
		g := out[k]
		if g == nil {
			g = &dupGroup{Kept: byID[k]}
			out[k] = g
		}
		g.Copies = append(g.Copies, byID[d])
		out[d] = g
	}
	return out
}

// acceptedDuplicates is R019 «accepted_duplicate»: a payment accepted in more than one copy counts
// twice (§9.83). The finding names the copies; nothing is rejected for the person.
func acceptedDuplicates(c *RuleContext) []Draft {
	var out []Draft
	seen := map[uuid.UUID]bool{}
	for _, g := range c.dupGroups {
		if g.Kept == nil || seen[g.Kept.ID] || g.Kept.Year != c.Year.Year {
			continue
		}
		seen[g.Kept.ID] = true
		acc := g.Accepted()
		if len(acc) < 2 {
			continue
		}
		p := g.Kept
		params := map[string]string{"merchant": truncate(p.Merchant, 80), "date": date(p.PaidOn),
			"count": strconv.Itoa(len(acc))}
		if p.AmountEUR != nil {
			params["amount_eur"] = money(*p.AmountEUR)
		}
		var names []string
		var cites []Citation
		priv := false
		for _, a := range acc {
			names = append(names, truncate(a.Merchant, 40)+" "+date(a.PaidOn))
			cites = append(cites, purchaseCite(a)...)
			priv = priv || a.Visibility != scope.Household
		}
		params["copies"] = strings.Join(names, "; ")
		out = append(out, Draft{Key: "accepted_duplicate:" + p.ID.String(), Variant: "accepted_duplicate", Severity: SevWarn,
			Form: FormN, Private: priv, Params: params, Cites: cites})
	}
	return out
}

// mainLine is the line that stands for a purchase (the largest item line, else the whole line).
func mainLine(p *Purchase) *PurchaseLine {
	var best *PurchaseLine
	for i := range p.Lines {
		l := &p.Lines[i]
		if l.LineNo == differenceLineNo {
			continue
		}
		if best == nil || l.AmountEUR != nil && (best.AmountEUR == nil || l.AmountEUR.GreaterThan(*best.AmountEUR)) {
			best = l
		}
	}
	if best == nil && len(p.Lines) > 0 {
		best = &p.Lines[0]
	}
	return best
}

// LineDup is how a register line relates to the copies of its payment.
type LineDup struct {
	// Of is the main line of the purchase kept, on a copy's line.
	Of *uuid.UUID
	// Copies are the copies' main lines, on the kept purchase's lines.
	Copies []uuid.UUID
	// Blocked: a bulk or automatic accept leaves the line alone (a copy, or the kept purchase of a
	// payment already accepted in a copy).
	Blocked bool
}

// lineDupOf is the duplicate view of a purchase's lines.
func lineDupOf(groups map[uuid.UUID]*dupGroup, p *Purchase) LineDup {
	var d LineDup
	g := groups[p.ID]
	if g == nil {
		return d
	}
	d.Blocked = dupBulkBlocked(groups, *p)
	if g.Kept != nil && g.Kept.ID != p.ID {
		if l := mainLine(g.Kept); l != nil {
			d.Of = &l.ID
		}
		return d
	}
	for _, c := range g.Copies {
		if l := mainLine(c); l != nil {
			d.Copies = append(d.Copies, l.ID)
		}
	}
	return d
}

// dupBulkBlocked reports a purchase a bulk or automatic accept must leave alone: a copy, or the
// kept purchase of a group whose copy is already accepted (accepting it would count the payment
// twice).
func dupBulkBlocked(groups map[uuid.UUID]*dupGroup, p Purchase) bool {
	if crossDuplicate(p) {
		return true
	}
	g := groups[p.ID]
	if g == nil {
		return false
	}
	for _, c := range g.Copies {
		if c.ID != p.ID && hasDecided(*c, DecisionAccepted) {
			return true
		}
	}
	return false
}

// Items in another currency than the total (§9.83): a vendor's receipt lists its prices in USD and
// states the EUR amount charged (PayPal, a card); the mail extraction keeps one currency, so the
// items were taken as euros and a negative difference line made up the rest. itemCurrencies are
// the currencies such item lists come in.
var itemCurrencies = []string{"USD", "GBP", "CHF"}

// itemsCurrencyBand is how the total charged may relate to the items' ECB value: the charge's own
// rate is a little worse (a card or PayPal spread), never much better.
var (
	itemsBandLow  = decimal.RequireFromString("0.99")
	itemsBandHigh = decimal.RequireFromString("1.05")
)

// itemsCurrency reports the currency the items (adding up to sum) are in when they do not add up
// to total in its own currency ccy but do in one of itemCurrencies at the day's ECB rate. Only items
// adding up to more than the total qualify, so a rescale only ever lowers them: items adding up to
// less (net prices with the VAT below, unlisted shipping, a partial item list) would match a currency
// worth more than the euro (GBP ≈ 1.19 × net) and push the difference, never deductible, into a
// deductible item on a guess.
func itemsCurrency(t fxport.Table, sum, total decimal.Decimal, ccy string, day time.Time) (string, bool) {
	if !sum.IsPositive() || !total.IsPositive() || sum.Sub(total).LessThanOrEqual(decimal.NewFromInt(1)) || t.Empty() {
		return "", false
	}
	totalEUR := total
	if !fxport.IsEUR(ccy) {
		v, _, ok := convertECB(t, total, ccy, day)
		if !ok {
			return "", false
		}
		totalEUR = v
	}
	for _, x := range itemCurrencies {
		if x == fxport.Normalize(ccy) {
			continue
		}
		v, _, ok := convertECB(t, sum, x, day)
		if !ok || !v.IsPositive() {
			continue
		}
		r := totalEUR.Div(v)
		if r.GreaterThanOrEqual(itemsBandLow) && r.LessThanOrEqual(itemsBandHigh) {
			return x, true
		}
	}
	return "", false
}

// rescaleItems spreads total over items in proportion to their amounts (the last item takes the
// rounding), on a copy.
func rescaleItems(items []PurchaseItem, sum, total decimal.Decimal) []PurchaseItem {
	out := slices.Clone(items)
	left := total
	for i := range out {
		v := total
		if i < len(out)-1 {
			v = out[i].Amount.Mul(total).Div(sum).Round(2)
		} else {
			v = left
		}
		left = left.Sub(v)
		out[i].Amount = &v
	}
	return out
}

// foreignItemsFixed rescales a unit's items stated in another currency than its total to the total
// (itemsCurrency); ok reports a change.
func foreignItemsFixed(t fxport.Table, u *unit, day time.Time) bool {
	if u.total == nil || len(u.items) == 0 {
		return false
	}
	sum := decimal.Zero
	for _, it := range u.items {
		if it.Amount == nil || it.Amount.IsNegative() {
			return false
		}
		sum = sum.Add(*it.Amount)
	}
	if _, ok := itemsCurrency(t, sum, u.total.Abs(), firstNonEmpty(u.currency, "EUR"), day); !ok {
		return false
	}
	u.items = rescaleItems(u.items, sum, u.total.Abs())
	return true
}

// distinctDocs is a unit's documents with copies of one payment left out: a vendor mails the
// invoice and the receipt of a charge as two PDFs with the same total. They are copies when every
// document has the same total and currency, they are dated within dupWindowDays and the unit's
// mail states that one total (not their sum), or — without a mail total — an invoice and a
// receipt are among them. One invoice per seller of a marketplace order adds up to the order total
// and stays. The document kept is the one with the most detail (VAT, items, an invoice).
func distinctDocs(u *unit) []*DocumentPurchase {
	docs := u.docs
	if len(docs) < 2 || docs[0].Total == nil {
		return docs
	}
	first := docs[0]
	cent := decimal.RequireFromString("0.01")
	kinds := map[string]bool{}
	for _, d := range docs {
		if d.Total == nil || d.Total.Abs().Sub(first.Total.Abs()).Abs().GreaterThan(cent) ||
			fxport.Normalize(firstNonEmpty(d.Currency, "EUR")) != fxport.Normalize(firstNonEmpty(first.Currency, "EUR")) {
			return docs
		}
		if d.IssuedOn != nil && first.IssuedOn != nil && absDays(*d.IssuedOn, *first.IssuedOn) > dupWindowDays {
			return docs
		}
		kinds[d.DocType] = true
	}
	var mailTotal *decimal.Decimal
	for _, kind := range []string{"invoice", "receipt", "order"} {
		for _, m := range u.mails {
			if m.Kind == kind && m.Total != nil && mailTotal == nil {
				mailTotal = m.Total
			}
		}
	}
	switch {
	case mailTotal != nil && mailTotal.Abs().Sub(first.Total.Abs()).Abs().LessThanOrEqual(cent):
	case mailTotal == nil && kinds["invoice"] && kinds["receipt"]:
	default:
		return docs
	}
	flag := func(ok bool) int {
		if ok {
			return 0
		}
		return 1
	}
	best := slices.MinFunc(docs, func(a, b *DocumentPurchase) int {
		return cmp.Or(cmp.Compare(flag(len(a.VAT) > 0), flag(len(b.VAT) > 0)), cmp.Compare(len(b.Items), len(a.Items)),
			cmp.Compare(flag(a.DocType == "invoice"), flag(b.DocType == "invoice")), strings.Compare(a.ID.String(), b.ID.String()))
	})
	return []*DocumentPurchase{best}
}
