package finance

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// Cross-account de-duplication (pure part). Money that moves between the household's own
// connected accounts shows up twice: as a debit on one account and as a credit (or, for a purchase
// paid through PayPal or Klarna, as the purchase itself) on the other. findPairs links such
// bookings so the spending counts once:
//
//   - transfer: a top-up from one bank account to another and back (opposite signs, same amount,
//     ±4 days);
//   - card_settlement: the monthly credit card settlement debit on the checking account ↔ the
//     card account's payment credit (±6 days: card issuers book the payment later);
//   - wallet_funding: a bank debit to PayPal/Klarna ↔ the wallet's funding or repayment credit;
//   - wallet_purchase: a bank debit «PayPal … Ihr Einkauf bei REWE» ↔ PayPal's own booking of that
//     purchase (same sign), when the wallet shows no funding credit. Klarna repayments may come
//     weeks after the purchase (pay in 30 days).
//
// Evidence is required besides amount and date: one side names the other account's institution
// (its IBAN, or words such as «paypal», «american express», «n26»). Ambiguity leaves both
// unpaired: a pair is taken only when it is the single best choice for both of its bookings.

// pairTx is a booking as the pairing sees it.
type pairTx struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	AccountID uuid.UUID
	Shared    bool
	Date      time.Time
	Amount    decimal.Decimal
	Currency  string
	// Text is the counterparty, display name and purpose, folded by matchKey.
	Text string
	// Party is the counterparty name alone, folded by matchKey.
	Party            string
	CounterpartyIBAN string
	Merchant         string // normalised merchant name
	Name             string // display name
	Override         PairOverride
	// CreditorID is the SEPA creditor id of a direct debit (names the collecting institution).
	CreditorID string
	// Refs are the booking's distinctive references (refTokens).
	Refs []string
	// What the review queue needs to spot a booking imported twice.
	Source   TxSource
	ImportID uuid.UUID // uuid.Nil: not from a statement file
	SourceID bool      // the provider gave its own transaction id
	E2E      string    // SEPA end-to-end id ("" or a placeholder: none)
	// Busy: the other member's booking their pairing flagged as one side of a pair or broker link
	// (it may be one the caller cannot see: private to them).
	Busy bool
}

// pairAccount is an account as the pairing sees it.
type pairAccount struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Shared  bool
	Kind    AccountKind
	IBAN    string
	// Words name the account's institution in other bookings' texts (institutionWords).
	Words []string
	// Inst is the known institution's key ("paypal", "amex", …), "" for any other bank.
	Inst string
	Name string
}

// pairEdge is a found pair: A leaves (or is the bank side), B is the other booking.
type pairEdge struct {
	A, B  uuid.UUID
	Kind  PairKind
	Score float64
}

// pairInput is one member's pairing run.
type pairInput struct {
	Me       uuid.UUID
	Accounts map[uuid.UUID]pairAccount
	Txs      []pairTx
	// Fixed are bookings in pairs this run may not change (the other member's shared pairs, pairs
	// confirmed by hand, bank ↔ broker links confirmed by hand).
	Fixed map[uuid.UUID]bool
	// Rejected are the pairs the member said are not one movement (finance_link_rejections).
	Rejected map[pairKey]bool
	// FX converts amounts of different currencies (ECB rates, §9.53): a transfer between accounts in
	// different currencies pairs within fxTolerance. Empty: such bookings never pair.
	FX fxport.Table
	// refs counts each reference over Txs (set by findPairs).
	refs map[string]int
}

// fxTolerance is how far the two sides of a movement between currencies may differ in euros
// (the bank's spread and conversion fee): 3 % of the larger side.
var fxTolerance = decimal.RequireFromString("0.03")

// crossPenalty ranks a pair across currencies below an exact-amount one with the same evidence.
const crossPenalty = 0.1

// sameCurrency compares currency codes ("" is EUR).
func sameCurrency(a, b string) bool {
	return fxport.Normalize(a) == fxport.Normalize(b) || (fxport.IsEUR(a) && fxport.IsEUR(b))
}

// fxClose reports whether |a| in ca and |b| in cb are the same money on day within fxTolerance;
// false when either has no rate.
func (in pairInput) fxClose(a decimal.Decimal, ca string, b decimal.Decimal, cb string, day time.Time) bool {
	ea, _, okA := in.FX.ToEUR(a.Abs(), ca, day)
	eb, _, okB := in.FX.ToEUR(b.Abs(), cb, day)
	if !okA || !okB || !ea.IsPositive() || !eb.IsPositive() {
		return false
	}
	return ea.Sub(eb).Abs().LessThanOrEqual(decimal.Max(ea, eb).Mul(fxTolerance))
}

// crossEdges are the opposite-sign pairs between accounts in different currencies (a EUR account
// funding a USD or home-country account): amounts within fxTolerance at the debit's day's rate,
// with the same evidence an exact pair needs. Only bookings in a foreign currency start a
// search, so the cost stays with the few foreign bookings.
func (in pairInput) crossEdges(txs []pairTx) []pairEdge {
	if in.FX.Empty() {
		return nil
	}
	var out []pairEdge
	for _, f := range txs {
		if fxport.IsEUR(f.Currency) {
			continue
		}
		for _, g := range txs {
			if f.Amount.Sign() == g.Amount.Sign() || sameCurrency(f.Currency, g.Currency) ||
				absInt(daysBetween(f.Date, g.Date)) > settlementWindow {
				continue
			}
			x, y := f, g
			if x.Amount.Sign() > 0 {
				x, y = g, f
			}
			// Two foreign bookings meet twice: once from each; the debit's turn counts.
			if !fxport.IsEUR(g.Currency) && x.ID != f.ID {
				continue
			}
			if x.AccountID == y.AccountID || !((x.OwnerID == in.Me && y.OwnerID == in.Me) || (x.Shared && y.Shared)) ||
				!in.fxClose(x.Amount, x.Currency, y.Amount, y.Currency, x.Date) {
				continue
			}
			if e, ok := in.oppositeEdge(x, y); ok {
				e.Score -= crossPenalty
				out = append(out, e)
			}
		}
	}
	return out
}

// pairKey is an unordered pair of ids.
type pairKey struct{ lo, hi uuid.UUID }

func keyOf(a, b uuid.UUID) pairKey {
	if b.String() < a.String() {
		a, b = b, a
	}
	return pairKey{a, b}
}

func (in pairInput) rejected(a, b uuid.UUID) bool { return in.Rejected[keyOf(a, b)] }

const (
	transferWindow   = 4  // days between the two sides of a transfer or a wallet purchase
	settlementWindow = 6  // days between a card settlement debit and the card's payment credit
	bnplLag          = 40 // days a Klarna repayment may follow the purchase
)

// excluded reports whether a booking in a pair of kind k with role counts as a transfer between
// own accounts (not spending, not income). A wallet purchase is counted on the wallet side.
func excluded(k PairKind, role string) bool {
	return (k != PairWalletPurchase && k != PairDuplicate) || role == "a"
}

func isWalletKind(k AccountKind) bool { return k == KindWallet || k == KindBNPL }

// mentions is how strongly t names account acc: 2 by IBAN, 1 by the institution's words, 0 not.
func mentions(t pairTx, acc pairAccount) int {
	if acc.IBAN != "" && t.CounterpartyIBAN == acc.IBAN {
		return 2
	}
	if creditorNames(t.CreditorID, acc.Inst) {
		return 2
	}
	text := " " + t.Text + " "
	for _, w := range acc.Words {
		if k := matchKey(w); k != "" && strings.Contains(text, " "+k+" ") {
			return 1
		}
	}
	return 0
}

// daysBetween is b - a in whole days (booking dates are midnight UTC).
func daysBetween(a, b time.Time) int {
	return int(math.Round(b.Sub(a).Hours() / 24))
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// together reports whether one member's run may pair x and y: both are the member's own bookings,
// or both are shared. A private booking of the member never pairs with a booking of the other
// member, and the spouse's private bookings are not visible at all.
func (in pairInput) together(x, y pairTx) bool {
	if x.AccountID == y.AccountID || x.Currency != y.Currency {
		return false
	}
	return (x.OwnerID == in.Me && y.OwnerID == in.Me) || (x.Shared && y.Shared)
}

func (in pairInput) usable(t pairTx) bool {
	return !in.Fixed[t.ID] && t.Override != OverrideSpending && !t.Amount.IsZero()
}

// findPairs returns the pairs of one member's run.
func findPairs(in pairInput) []pairEdge {
	in.refs = refIndex(in.Txs)
	var txs []pairTx
	for _, t := range in.Txs {
		if _, ok := in.Accounts[t.AccountID]; ok && in.usable(t) {
			txs = append(txs, t)
		}
	}
	// Index by absolute amount: only equal amounts pair.
	byAmount := map[string][]int{}
	for i, t := range txs {
		k := t.Amount.Abs().StringFixed(2)
		byAmount[k] = append(byAmount[k], i)
	}
	// Phase 1: opposite signs (transfer, card settlement, wallet funding).
	var edges []pairEdge
	for _, group := range byAmount {
		for _, i := range group {
			x := txs[i]
			if x.Amount.Sign() >= 0 {
				continue
			}
			for _, j := range group {
				y := txs[j]
				if y.Amount.Sign() <= 0 || !in.together(x, y) {
					continue
				}
				if e, ok := in.oppositeEdge(x, y); ok {
					edges = append(edges, e)
				}
			}
		}
	}
	edges = append(edges, in.crossEdges(txs)...)
	phase1 := edges
	out := selectEdges(slices.Clone(phase1), nil)
	used := map[uuid.UUID]bool{}
	for _, e := range out {
		used[e.A], used[e.B] = true, true
	}
	// Phase 2a: Klarna instalments (one purchase repaid by several equal bank debits). Debits that
	// could also repay a single purchase of their own amount are ambiguous and left alone.
	inst, ambiguous := in.instalments(txs, used)
	out = append(out, inst...)
	// Phase 2b: the bank booking of a purchase (or refund) paid through a wallet ↔ the wallet's own
	// booking of it, when the wallet shows no funding of its own.
	var edges2 []pairEdge
	for _, group := range byAmount {
		for _, i := range group {
			x := txs[i]
			if used[x.ID] || ambiguous[x.ID] {
				continue
			}
			for _, j := range group {
				y := txs[j]
				if used[y.ID] || x.Amount.Sign() != y.Amount.Sign() || !in.together(x, y) {
					continue
				}
				if e, ok := in.walletEdge(x, y); ok {
					edges2 = append(edges2, e)
				}
			}
		}
	}
	for _, e := range selectEdges(edges2, used) {
		// The purchase names the bank debit; when the wallet also shows funding credits that only
		// tied for it (two equal purchases on one day), the debit takes one of them: the credits are
		// interchangeable, and left unpaired they would count as income.
		if f, ok := interchangeableFunding(e.A, phase1, txs, used); ok {
			e = f
		}
		used[e.A], used[e.B] = true, true
		out = append(out, e)
	}
	// Phase 2c: a Klarna monthly invoice (one bank debit for several purchases).
	out = append(out, in.invoices(txs, used, ambiguous)...)
	slices.SortFunc(out, func(a, b pairEdge) int {
		if c := cmp.Compare(a.A.String(), b.A.String()); c != 0 {
			return c
		}
		return cmp.Compare(a.B.String(), b.B.String())
	})
	return out
}

// oppositeEdge rates x (money out of account A) and y (money into account B) as one movement.
func (in pairInput) oppositeEdge(x, y pairTx) (pairEdge, bool) {
	e, ev, ok := in.rateOpposite(x, y)
	return e, ok && ev > 0
}

// oppositeKind is the pair kind of money leaving account a into account b.
func oppositeKind(a, b pairAccount) PairKind {
	switch {
	case b.Kind == KindCard:
		return PairCardSettlement
	case isWalletKind(b.Kind) && !isWalletKind(a.Kind):
		return PairWalletFunding
	}
	return PairTransfer
}

// rateOpposite rates x and y like oppositeEdge, but also without evidence (ev = 0): the review
// queue offers such a pair as a «possible transfer». ok is false when they cannot be one movement
// at all (too far apart, rejected, a side that reads as a purchase or names a third party).
func (in pairInput) rateOpposite(x, y pairTx) (pairEdge, int, bool) {
	a, b := in.Accounts[x.AccountID], in.Accounts[y.AccountID]
	window := transferWindow
	if a.Kind == KindCard || b.Kind == KindCard {
		window = settlementWindow
	}
	gap := absInt(daysBetween(x.Date, y.Date))
	if gap > window || in.rejected(x.ID, y.ID) {
		return pairEdge{}, 0, false
	}
	ev := max(mentions(x, b), mentions(y, a))
	if sharesRef(x, y, in.refs) {
		ev = refEvidence // the same reference on both: a side's wording no longer matters
	} else if !plausibleSide(x, a, b) || !plausibleSide(y, b, a) {
		return pairEdge{}, 0, false
	}
	kind := oppositeKind(a, b)
	score := float64(ev) + 0.5*(1-float64(gap)/float64(window+1))
	if window == transferWindow && !y.Date.Before(x.Date) {
		// Money arrives on or after the day it leaves: in a chain of equal transfers each debit
		// takes the credit that follows it. Smaller than one day's step, so it only breaks ties.
		score += directionBonus
	}
	return pairEdge{A: x.ID, B: y.ID, Kind: kind, Score: score}, ev, true
}

// walletEdge rates x (a booking on a bank account that names the wallet) and y (the wallet's own
// booking of the same amount and sign) as one purchase or refund.
func (in pairInput) walletEdge(x, y pairTx) (pairEdge, bool) {
	a, b := in.Accounts[x.AccountID], in.Accounts[y.AccountID]
	if isWalletKind(a.Kind) || !isWalletKind(b.Kind) || a.Kind == KindCard || in.rejected(x.ID, y.ID) {
		return pairEdge{}, false
	}
	ev := mentions(x, b)
	ref := sharesRef(x, y, in.refs)
	if ref {
		ev = refEvidence
	}
	if ev == 0 {
		return pairEdge{}, false
	}
	lag := daysBetween(y.Date, x.Date) // the bank books after the wallet
	switch {
	case b.Kind == KindBNPL && x.Amount.Sign() < 0:
		if lag < -transferWindow || lag > bnplLag {
			return pairEdge{}, false
		}
	case absInt(lag) > transferWindow:
		return pairEdge{}, false
	}
	score := float64(ev)
	// «Ihr Einkauf bei REWE»: the merchant named on the bank side must be the wallet booking's.
	if x.Merchant != "" && !isIntermediary(x.Merchant) && !ref {
		sim := max(merchantSim(x.Merchant, y.Name), merchantSim(x.Merchant, y.Merchant), merchantSim(x.Merchant, y.Text))
		if sim < strongMerch {
			return pairEdge{}, false
		}
		score += sim
	}
	span := transferWindow
	if b.Kind == KindBNPL {
		span = bnplLag
	}
	score += 0.5 * (1 - float64(absInt(lag))/float64(span+1))
	return pairEdge{A: x.ID, B: y.ID, Kind: PairWalletPurchase, Score: score}, true
}

const scoreEps = 1e-9

// selectEdges keeps the edges that are the single best choice for both of their bookings,
// repeatedly (a taken booking drops its other edges, which may settle a neighbour). Bookings in
// used are taken already.
func selectEdges(edges []pairEdge, used map[uuid.UUID]bool) []pairEdge {
	taken := map[uuid.UUID]bool{}
	for id := range used {
		taken[id] = true
	}
	slices.SortStableFunc(edges, func(a, b pairEdge) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.A.String(), b.A.String()); c != 0 {
			return c
		}
		return cmp.Compare(a.B.String(), b.B.String())
	})
	var out []pairEdge
	for {
		best := map[uuid.UUID]float64{}
		count := map[uuid.UUID]int{}
		note := func(n uuid.UUID, s float64) {
			switch b, ok := best[n]; {
			case !ok || s > b+scoreEps:
				best[n], count[n] = s, 1
			case s > b-scoreEps:
				count[n]++
			}
		}
		for _, e := range edges {
			if !taken[e.A] && !taken[e.B] {
				note(e.A, e.Score)
				note(e.B, e.Score)
			}
		}
		progress := false
		for _, e := range edges {
			if taken[e.A] || taken[e.B] {
				continue
			}
			if e.Score < best[e.A]-scoreEps || e.Score < best[e.B]-scoreEps || count[e.A] != 1 || count[e.B] != 1 {
				continue
			}
			taken[e.A], taken[e.B] = true, true
			out = append(out, e)
			progress = true
		}
		if !progress {
			return out
		}
	}
}

// pairConfidence turns an edge score into the stored confidence.
func pairConfidence(score float64) float64 {
	return round3(min(0.99, 0.55+0.15*score))
}

// pairText folds the texts of a booking for mentions.
func pairText(parts ...string) string {
	return matchKey(strings.Join(parts, " "))
}

// directionBonus prefers, among equally distant credits, the one on or after the debit's day.
const directionBonus = 0.05

// paymentWords read as a payment, settlement or top-up between accounts (folded by matchKey), not
// as a purchase, a merchant's refund or a friend's payment.
var paymentWords = []string{"bankkonto", "bank account", "lastschrift", "abbuchung", "zahlung erhalten",
	"zahlung eingegangen", "payment", "besten dank", "thank you", "aufladung", "top up", "topup", "einzahlung",
	"deposit", "funding", "uberweisung", "ueberweisung", "umbuchung", "kreditkart", "credit card", "tilgung",
	"ausgleich", "bankgutschrift"}

func paymentText(folded string) bool {
	for _, w := range paymentWords {
		if strings.Contains(folded, w) {
			return true
		}
	}
	return false
}

// plausibleSide reports whether t, on account own, may be one side of a movement with account
// other. A booking that names the other account always may. One that names a third party's IBAN
// may not. On a card or wallet, a credit or debit of the same amount may also be a merchant's
// refund, a purchase or a friend's payment, so only a booking that reads as a payment or top-up
// (and names no other party) is the own-account side.
func plausibleSide(t pairTx, own, other pairAccount) bool {
	if mentions(t, other) > 0 {
		return true
	}
	if t.CounterpartyIBAN != "" && t.CounterpartyIBAN != other.IBAN {
		return false
	}
	if own.Kind != KindCard && !isWalletKind(own.Kind) {
		return true
	}
	return paymentText(t.Text) && (t.Party == "" || paymentText(t.Party))
}

// interchangeable reports whether two bookings are the same in all but their id.
func interchangeable(x, y pairTx) bool {
	return x.AccountID == y.AccountID && x.Date.Equal(y.Date) && x.Amount.Equal(y.Amount) && x.Text == y.Text &&
		x.Party == y.Party && x.Currency == y.Currency
}

// interchangeableFunding returns a funding edge for bank debit a when phase 1 left it unpaired only
// because its best funding credits tied and those credits are interchangeable.
func interchangeableFunding(a uuid.UUID, phase1 []pairEdge, txs []pairTx, used map[uuid.UUID]bool) (pairEdge, bool) {
	byID := map[uuid.UUID]pairTx{}
	for _, t := range txs {
		byID[t.ID] = t
	}
	var cands []pairEdge
	top := math.Inf(-1)
	for _, e := range phase1 {
		if e.A != a || e.Kind != PairWalletFunding || used[e.B] {
			continue
		}
		cands = append(cands, e)
		top = max(top, e.Score)
	}
	var best []pairEdge
	for _, e := range cands {
		if e.Score > top-scoreEps {
			best = append(best, e)
		}
	}
	if len(best) == 0 {
		return pairEdge{}, false
	}
	for _, e := range best[1:] {
		if !interchangeable(byID[e.B], byID[best[0].B]) {
			return pairEdge{}, false
		}
	}
	slices.SortFunc(best, func(x, y pairEdge) int { return cmp.Compare(x.B.String(), y.B.String()) })
	return best[0], true
}

const (
	maxInstalments = 12 // Klarna «in 3/4/6/12 Raten»
	instalmentGap  = 35 // days between instalments, at most
	invoiceLag     = 45 // days a monthly invoice may follow its purchases
	maxInvoiceRows = 16 // purchases tried for one invoice (2^16 subsets)
)

func cents(d decimal.Decimal) int64 { return d.Abs().Shift(2).IntPart() }

// bnplSides splits the unused debits into the bank debits that name a BNPL account and the BNPL
// purchases.
func (in pairInput) bnplSides(txs []pairTx, used map[uuid.UUID]bool) (debits, purchases []pairTx) {
	for _, t := range txs {
		if used[t.ID] || t.Amount.Sign() >= 0 {
			continue
		}
		switch acc := in.Accounts[t.AccountID]; {
		case acc.Kind == KindBNPL:
			purchases = append(purchases, t)
		case !isWalletKind(acc.Kind) && acc.Kind != KindCard:
			debits = append(debits, t)
		}
	}
	return debits, purchases
}

// repays reports whether bank debit r may repay BNPL purchase p in full, as phase 2b would pair it.
func (in pairInput) repays(r, p pairTx) bool {
	if !in.together(r, p) || !r.Amount.Equal(p.Amount) || mentions(r, in.Accounts[p.AccountID]) == 0 {
		return false
	}
	lag := daysBetween(p.Date, r.Date)
	return lag >= -transferWindow && lag <= bnplLag
}

// instalments pairs a BNPL purchase with the k equal bank debits that repay it («in 3 Raten»): the
// debits name the BNPL account, follow the purchase, differ by at most a cent and sum to it exactly.
// A debit that fits two purchases, or that could repay a purchase of its own amount, makes the
// group ambiguous: its debits are returned in ambiguous and stay unpaired.
func (in pairInput) instalments(txs []pairTx, used map[uuid.UUID]bool) ([]pairEdge, map[uuid.UUID]bool) {
	ambiguous := map[uuid.UUID]bool{}
	debits, purchases := in.bnplSides(txs, used)
	type group struct {
		p  pairTx
		rs []pairTx
	}
	var groups []group
	member := map[uuid.UUID]int{}
	for _, p := range purchases {
		acc := in.Accounts[p.AccountID]
		total := cents(p.Amount)
		var found []group
		for k := int64(2); k <= maxInstalments; k++ {
			var rs []pairTx
			var sum int64
			for _, r := range debits {
				c := cents(r.Amount)
				lag := daysBetween(p.Date, r.Date)
				if !in.together(r, p) || mentions(r, acc) == 0 || in.rejected(r.ID, p.ID) || lag < -transferWindow || lag > int(k)*instalmentGap ||
					absInt(int(c*k-total)) >= int(k) {
					continue
				}
				rs = append(rs, r)
				sum += c
			}
			if int64(len(rs)) == k && sum == total {
				found = append(found, group{p, rs})
			}
		}
		if len(found) == 1 {
			groups = append(groups, found[0])
			for _, r := range found[0].rs {
				member[r.ID]++
			}
		}
	}
	var out []pairEdge
	for _, g := range groups {
		ok := true
		for _, r := range g.rs {
			if member[r.ID] > 1 {
				ok = false
			}
			for _, q := range purchases {
				if q.ID != g.p.ID && in.repays(r, q) {
					ok = false
				}
			}
		}
		for _, r := range debits {
			if in.repays(r, g.p) {
				ok = false // repaid in full by one debit: phase 2b decides
			}
		}
		if !ok {
			for _, r := range g.rs {
				ambiguous[r.ID] = true
			}
			continue
		}
		used[g.p.ID] = true
		for _, r := range g.rs {
			used[r.ID] = true
			out = append(out, pairEdge{A: r.ID, B: g.p.ID, Kind: PairWalletPurchase, Score: 1})
		}
	}
	return out, ambiguous
}

// invoices pairs a bank debit that pays a BNPL monthly invoice with the purchases it covers: the
// single set of at least two unused purchases on the named BNPL account, in the weeks before, that
// sums to the debit exactly. The debit is linked to the largest of them (the pair excludes the
// debit; the purchases stay the spending).
func (in pairInput) invoices(txs []pairTx, used, ambiguous map[uuid.UUID]bool) []pairEdge {
	debits, purchases := in.bnplSides(txs, used)
	var bnpl []pairAccount
	for _, acc := range in.Accounts {
		if acc.Kind == KindBNPL {
			bnpl = append(bnpl, acc)
		}
	}
	slices.SortFunc(bnpl, func(x, y pairAccount) int { return cmp.Compare(x.ID.String(), y.ID.String()) })
	var out []pairEdge
	for _, d := range debits {
		if ambiguous[d.ID] {
			continue
		}
		for _, acc := range bnpl {
			if mentions(d, acc) == 0 {
				continue
			}
			var qs []pairTx
			single := false
			for _, q := range purchases {
				lag := daysBetween(q.Date, d.Date)
				if used[q.ID] || q.AccountID != acc.ID || !in.together(d, q) || in.rejected(d.ID, q.ID) || lag < -transferWindow ||
					lag > invoiceLag {
					continue
				}
				single = single || q.Amount.Equal(d.Amount)
				qs = append(qs, q)
			}
			if single || len(qs) < 2 || len(qs) > maxInvoiceRows {
				continue
			}
			want, match, n := cents(d.Amount), 0, 0
			for mask := 1; mask < 1<<len(qs); mask++ {
				if mask&(mask-1) == 0 {
					continue // one purchase: not an invoice
				}
				var sum int64
				for i, q := range qs {
					if mask&(1<<i) != 0 {
						sum += cents(q.Amount)
					}
				}
				if sum == want {
					match, n = mask, n+1
				}
			}
			if n != 1 {
				continue
			}
			var largest pairTx
			for i, q := range qs {
				if match&(1<<i) == 0 {
					continue
				}
				used[q.ID] = true
				if largest.ID == uuid.Nil || cents(q.Amount) > cents(largest.Amount) ||
					(cents(q.Amount) == cents(largest.Amount) && q.ID.String() < largest.ID.String()) {
					largest = q
				}
			}
			used[d.ID] = true
			out = append(out, pairEdge{A: d.ID, B: largest.ID, Kind: PairWalletPurchase, Score: 1})
			break
		}
	}
	return out
}
