package dunning

import (
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Linking a letter to what it is about (pure): the original invoice (a document or a mail
// extraction: finance's receipt-matching sources), the contract of the contracts register, and the
// payment — the booking the receipt matching already linked to that invoice, else a booking of the
// claimed amount to the creditor or the collector.

// genericWords never identify a company: legal forms, collection words, payment intermediaries.
var genericWords = map[string]bool{
	"gmbh": true, "mbh": true, "co": true, "kg": true, "ag": true, "se": true, "ug": true, "ohg": true, "gbr": true,
	"ev": true, "inc": true, "ltd": true, "llc": true, "bv": true, "sarl": true, "haftungsbeschrankt": true,
	"inkasso": true, "forderungsmanagement": true, "collection": true, "collections": true, "rechtsanwalte": true,
	"rechtsanwalt": true, "rechtsanwaltin": true, "kanzlei": true, "partner": true, "partnerschaft": true,
	"deutschland": true, "germany": true, "europe": true, "service": true, "services": true, "solutions": true,
	"group": true, "gruppe": true, "holding": true, "finance": true, "financial": true, "payment": true, "payments": true,
	"paypal": true, "klarna": true, "sepa": true, "lastschrift": true, "berlin": true, "hamburg": true, "munchen": true,
	"koln": true, "frankfurt": true, "online": true, "shop": true, "store": true, "der": true, "die": true, "das": true,
	"und": true, "fur": true, "mahnung": true, "rechnung": true, "kunden": true, "ihre": true, "ihr": true,
	"gesellschaft": true, "deutsche": true, "international": true, "management": true, "debt": true,
	// Mail senders: «donotreply@hoster.example» names the hoster, not «donotreply».
	"donotreply": true, "noreply": true, "reply": true, "support": true, "billing": true, "info": true, "kontakt": true,
	"team": true, "mail": true, "email": true, "invoice": true, "invoices": true,
}

// fold lowercases and folds umlauts and ß (ü → u, ß → ss), keeping letters and digits.
func fold(s string) string {
	r := strings.NewReplacer("ä", "a", "ö", "o", "ü", "u", "Ä", "a", "Ö", "o", "Ü", "u", "ß", "ss", "ae", "a", "oe", "o", "ue", "u")
	return r.Replace(strings.ToLower(s))
}

// nameWords are the distinctive words of a company name (≥ 4 letters, no generic word).
func nameWords(s string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) >= 4 && !genericWords[w] && !slices.Contains(out, w) && !allDigits(w) {
			out = append(out, w)
		}
	}
	return out
}

func allDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// namesMeet reports whether a distinctive word of one name is a word of the other text.
func namesMeet(name, text string) bool {
	words := nameWords(name)
	if len(words) == 0 {
		return false
	}
	other := nameWords(text)
	for _, w := range words {
		if slices.Contains(other, w) {
			return true
		}
	}
	return false
}

// parties are the names a letter's money goes to: the creditor and whoever collects.
func (l Letter) parties() []string {
	var out []string
	for _, n := range []string{l.Creditor, l.Collector} {
		if strings.TrimSpace(n) != "" {
			out = append(out, n)
		}
	}
	return out
}

func (l Letter) allRefs() []string {
	out := slices.Clone(l.InvoiceRefs)
	if l.Reference != "" {
		out = append(out, l.Reference)
	}
	return out
}

func sharesRef(a, b []string) bool {
	for _, x := range a {
		if x != "" && slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// refIn reports whether a reference of refs is a whole token of text (case and spacing ignored).
func refIn(refs []string, text string) bool {
	if text == "" {
		return false
	}
	norm := strings.ToUpper(text)
	tokens := strings.FieldsFunc(norm, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '/' })
	compact := strings.ReplaceAll(norm, " ", "")
	for _, r := range refs {
		if len(r) < 5 {
			continue
		}
		if slices.Contains(tokens, r) || (len(r) >= 8 && strings.Contains(compact, r)) {
			return true
		}
	}
	return false
}

// claimAmounts are the amounts a payment of the claim may have: the principal and the invoice's
// total (before the letter), the letter's total (paying the letter), and the principal or the
// invoice with the Mahngebühren (and the interest and other costs) the letter adds — a payment of
// the original amount ± the fees.
func claimAmounts(l Letter, inv *Invoice) []decimal.Decimal {
	var out []decimal.Decimal
	add := func(d *decimal.Decimal) {
		if d != nil && d.IsPositive() && !slices.ContainsFunc(out, d.Equal) {
			out = append(out, *d)
		}
	}
	var bases []decimal.Decimal
	add(l.Principal)
	if l.Principal != nil {
		bases = append(bases, *l.Principal)
	}
	if inv != nil {
		t := inv.Total
		add(&t)
		bases = append(bases, t)
	}
	add(l.Total)
	sum := func(ps ...*decimal.Decimal) decimal.Decimal {
		var t decimal.Decimal
		for _, p := range ps {
			if p != nil {
				t = t.Add(*p)
			}
		}
		return t
	}
	for _, b := range bases {
		if l.DunningFees != nil {
			x := b.Add(*l.DunningFees)
			add(&x)
		}
		if extra := sum(l.DunningFees, l.Interest, l.OtherFees); extra.IsPositive() {
			x := b.Add(extra)
			add(&x)
		}
	}
	return out
}

// baseAmount reports whether amt is the claim's own amount (the principal or the invoice's total) —
// a regular bill of the creditor may have it too — rather than one with the letter's fees.
func baseAmount(l Letter, inv *Invoice, amt decimal.Decimal) bool {
	return l.Principal != nil && l.Principal.Equal(amt) || inv != nil && inv.Total.Equal(amt)
}

// ---- invoice ----

// matchInvoice picks the letter's original invoice: a shared invoice number decides; else the
// creditor's name with the principal's amount, or a customer number with the amount; a tie picks
// nothing. Only invoices dated before the letter (and within ten years) count.
func matchInvoice(l Letter, invs []Invoice) *Invoice {
	day := l.day()
	best, bestScore, tie := -1, 0, false
	for i, inv := range invs {
		if inv.Date != nil && (inv.Date.After(day) || inv.Date.Before(day.AddDate(-10, 0, 0))) {
			continue
		}
		score := 0
		if sharesRef(l.InvoiceRefs, inv.Refs) || (l.Reference != "" && slices.Contains(inv.Refs, l.Reference)) {
			score += 4
		}
		amount := l.Principal != nil && l.Principal.Equal(inv.Total)
		named := false
		for _, p := range l.parties() {
			named = named || namesMeet(p, inv.Issuer) || namesMeet(p, inv.Title)
		}
		if amount && named {
			score += 3
		} else if amount && sharesRef(l.CustomerRefs, inv.AccountRefs) {
			score += 3
		} else if named && sharesRef(l.CustomerRefs, inv.AccountRefs) && l.ClaimDate != nil && inv.Date != nil &&
			l.ClaimDate.Equal(*inv.Date) {
			score += 3
		}
		if score < 3 {
			continue
		}
		switch {
		case score > bestScore:
			best, bestScore, tie = i, score, false
		case score == bestScore:
			tie = true
		}
	}
	if best < 0 || tie {
		return nil
	}
	inv := invs[best]
	return &inv
}

// ---- contract ----

// matchContract picks the contract the claim comes from: a contract or customer number the letter
// names (as a reference or in its text) decides, else the creditor's distinctive name when only one
// contract carries it.
func matchContract(l Letter, cs []Contract, text string) *Contract {
	var byNumber, byName []int
	refs := append(slices.Clone(l.CustomerRefs), l.InvoiceRefs...)
	for i, c := range cs {
		nums := []string{normRef(c.ContractNumber), normRef(c.CustomerNumber)}
		if sharesRef(refs, nums) || refIn(slices.DeleteFunc(nums, func(s string) bool { return len(s) < 6 }), text) {
			byNumber = append(byNumber, i)
			continue
		}
		for _, p := range l.parties() {
			if namesMeet(p, c.Name) || namesMeet(p, c.Merchant) {
				byName = append(byName, i)
				break
			}
		}
	}
	switch {
	case len(byNumber) == 1:
		c := cs[byNumber[0]]
		return &c
	case len(byNumber) == 0 && len(byName) == 1:
		c := cs[byName[0]]
		return &c
	}
	return nil
}

// ---- payment ----

// Payment is the booking that paid the claim, as found.
type Payment struct {
	TxID   uuid.UUID
	Date   time.Time
	Amount decimal.Decimal
	Name   string
	// Account is the account's name.
	Account string
	// Score: 5 = the receipt matching's link of the invoice, 4 = the debit right after a payment
	// reminder or a finished instalment plan, 3 = a reference or the IBAN, 2 = the name.
	Score int
	// Basis is how it was found (Basis*); Count the instalments it adds up (0 or 1: one booking).
	Basis string
	Count int
}

// lookBack bounds how far before the letter a payment is looked for when the claim's day is not
// known; nameLookBack bounds a payment found by the name and amount alone (a yearly premium or a
// monthly bill of the same creditor would match too), nameAfter how long after the letter.
const (
	lookBack     = 400
	nameLookBack = 180
	nameAfter    = 60
)

// A payment reminder of a provider that debits by itself (hosting, telecoms) is
// mostly about a debit that failed or is still pending: the debit to the creditor from a few days
// before it to reminderAfter days after it is its payment, whatever the amount when it names none.
const (
	reminderBefore = 3
	reminderAfter  = 60
)

// payableFrom is the earliest day the claim can have been paid: the invoice's (or claim's) day,
// else 45 days before the due day (an invoice is paid before it falls due); nil: not known.
func payableFrom(l Letter, inv *Invoice) *time.Time {
	switch {
	case l.ClaimDate != nil:
		return l.ClaimDate
	case inv != nil && inv.Date != nil:
		return inv.Date
	case l.DueDate != nil:
		d := l.DueDate.AddDate(0, 0, -45)
		return &d
	}
	return nil
}

// debit reports whether b can be a payment of a claim in euros up to today.
func debit(b finport.Booking, from, today time.Time) bool {
	return b.Amount.IsNegative() && !b.IsTransfer && !b.BookingDate.Before(from) && !b.BookingDate.After(today) &&
		(b.Currency == "" || b.Currency == "EUR")
}

// paymentCandidates lists the caller's debits that may have paid the letter's claim, surest first.
// A booking before the claim arose never paid it. The payee may be the creditor or whoever collects
// (a factoring house such as a medical or trade billing service is the payee of the practice's invoice).
func paymentCandidates(l Letter, inv *Invoice, bs []finport.Booking, invoicePaid map[uuid.UUID]bool, today time.Time) []Payment {
	amounts := claimAmounts(l, inv)
	day := l.day()
	from := day.AddDate(0, 0, -lookBack)
	nameFrom := day.AddDate(0, 0, -nameLookBack)
	if d := payableFrom(l, inv); d != nil {
		from = d.AddDate(0, 0, -5)
		nameFrom = from
	}
	nameTo := day.AddDate(0, 0, nameAfter)
	remFrom, remTo := day.AddDate(0, 0, -reminderBefore), day.AddDate(0, 0, reminderAfter)
	refs := append(l.allRefs(), l.CustomerRefs...)
	if inv != nil {
		refs = append(refs, inv.Refs...)
	}
	var out []Payment
	for _, b := range bs {
		if !debit(b, from, today) {
			continue
		}
		amt := b.Amount.Abs()
		p := Payment{TxID: b.ID, Date: civil(b.BookingDate), Amount: amt, Name: b.Name, Account: b.AccountName}
		if invoicePaid[b.ID] {
			p.Score, p.Basis = 5, BasisReceipt
			out = append(out, p)
			continue
		}
		text := b.Purpose + " " + b.MandateRef
		byRef := refIn(refs, text)
		byIBAN := l.IBAN != "" && strings.EqualFold(l.IBAN, b.CounterpartyIBAN)
		named := false
		for _, party := range l.parties() {
			named = named || namesMeet(party, b.Name+" "+b.MerchantName+" "+b.Purpose)
		}
		amountOK := slices.ContainsFunc(amounts, amt.Equal)
		inReminder := !p.Date.Before(remFrom) && !p.Date.After(remTo)
		switch {
		case l.Stage == StageReminder && inReminder && (byRef || byIBAN || named) && (len(amounts) == 0 || amountOK):
			p.Score, p.Basis = 4, BasisReminderDebit
		case !amountOK:
		case byRef:
			p.Score, p.Basis = 3, BasisReference
		case byIBAN:
			p.Score, p.Basis = 3, BasisIBAN
		case named && !p.Date.Before(nameFrom) && !p.Date.After(nameTo):
			p.Score, p.Basis = 2, BasisName
		}
		if p.Score > 0 {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Date.Before(out[j].Date)
	})
	return out
}

// tieDays: candidates of the same score this close together are one payment made twice (or a
// debit and its retry): the earliest counts.
const tieDays = 7

// pickPayment is the single surest candidate: the receipt matching's link, the first debit after a
// payment reminder, else the best one — a tie at the top picks nothing (the owner decides) unless the
// tied bookings fall within a week of each other.
func pickPayment(cs []Payment) *Payment {
	if len(cs) == 0 {
		return nil
	}
	p := cs[0]
	if p.Score >= 4 {
		return &p
	}
	for _, c := range cs[1:] {
		if c.Score == p.Score && c.Date.Sub(p.Date) > tieDays*24*time.Hour {
			return nil
		}
	}
	return &p
}

// instalments finds a Ratenzahlung: debits whose purpose names the letter's (or its invoice's)
// reference, of any amount, since the claim arose. It is the claim's payment once the instalments
// add up to the claim, or once the plan ended (at least three, the last one smaller than the one
// before — the final rate — and 45 days without another). Customer numbers do not count: every
// monthly bill names them.
func instalments(l Letter, inv *Invoice, bs []finport.Booking, today time.Time) *Payment {
	refs := l.allRefs()
	if inv != nil {
		refs = append(refs, inv.Refs...)
	}
	if len(refs) == 0 {
		return nil
	}
	from := l.day().AddDate(0, 0, -lookBack)
	if d := payableFrom(l, inv); d != nil {
		from = d.AddDate(0, 0, -5)
	}
	var xs []finport.Booking
	for _, b := range bs {
		if debit(b, from, today) && refIn(refs, b.Purpose+" "+b.MandateRef) {
			xs = append(xs, b)
		}
	}
	if len(xs) < 2 {
		return nil
	}
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].BookingDate.Before(xs[j].BookingDate) })
	var sum decimal.Decimal
	for _, b := range xs {
		sum = sum.Add(b.Amount.Abs())
	}
	claim := l.Principal
	if claim == nil && inv != nil {
		claim = &inv.Total
	}
	if claim == nil {
		claim = l.Total
	}
	last, prev := xs[len(xs)-1], xs[len(xs)-2]
	known := claim != nil && claim.IsPositive()
	done := known && !sum.LessThan(*claim)
	// A plan that stopped short of a known claim is not its payment (the rest is still owed); the
	// final-rate rule only stands in when the claim's amount is unknown.
	ended := !known && len(xs) >= 3 && last.Amount.Abs().LessThan(prev.Amount.Abs()) &&
		!civil(last.BookingDate).After(today.AddDate(0, 0, -45))
	if !done && !ended {
		return nil
	}
	return &Payment{TxID: last.ID, Date: civil(last.BookingDate), Amount: sum, Name: last.Name, Account: last.AccountName,
		Score: 4, Basis: BasisInstalments, Count: len(xs)}
}

// paidBefore reports whether the payment came before the letter (it crossed: «bereits bezahlt»):
// on or before the letter's day.
func paidBefore(l Letter, p Payment) bool { return !p.Date.After(l.day()) }

// ---- cases ----

// cases groups letters about the same claim: a shared invoice or file reference, the same linked
// invoice, or the same creditor with the same principal within 18 months. It returns each letter's
// case id (the id of the case's earliest letter).
func cases(ls []Letter) map[uuid.UUID]uuid.UUID {
	idx := make([]int, len(ls))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return earlier(ls[idx[a]], ls[idx[b]]) })
	parent := make([]int, len(ls))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	// Strong ties (a shared reference or invoice, the same principal) join letters outright; a
	// letter of the same creditor close in time joins a case only when it conflicts with none of the
	// case's letters — else an amountless letter would chain two claims of different amounts.
	strong := func(a, b Letter) bool {
		if sharesRef(a.allRefs(), b.allRefs()) || sharesRef(a.InvoiceRefs, b.InvoiceRefs) {
			return true
		}
		if ia, ok := a.link(RoleInvoice); ok {
			if ib, ok := b.link(RoleInvoice); ok && ia.ToID == ib.ToID {
				return true
			}
		}
		if a.Principal != nil && b.Principal != nil && a.Principal.Equal(*b.Principal) && a.Principal.IsPositive() {
			gap := a.day().Sub(b.day())
			if gap < 0 {
				gap = -gap
			}
			if gap <= 548*24*time.Hour {
				for _, p := range a.parties() {
					for _, q := range b.parties() {
						if namesMeet(p, q) {
							return true
						}
					}
				}
			}
		}
		return false
	}
	for i := range ls {
		for j := i + 1; j < len(ls); j++ {
			if strong(ls[i], ls[j]) {
				ri, rj := find(i), find(j)
				if ri != rj {
					parent[rj] = ri
				}
			}
		}
	}
	compatible := func(ri, rj int) bool {
		for x := range ls {
			if find(x) != ri {
				continue
			}
			for y := range ls {
				if find(y) == rj && conflict(ls[x], ls[y]) {
					return false
				}
			}
		}
		return true
	}
	for _, i := range idx {
		for _, j := range idx {
			if i == j || !nearSameCreditor(ls[i], ls[j]) {
				continue
			}
			ri, rj := find(i), find(j)
			if ri != rj && compatible(ri, rj) {
				parent[rj] = ri
			}
		}
	}
	// The case id is its earliest letter's id.
	first := map[int]uuid.UUID{}
	for _, i := range idx {
		r := find(i)
		if _, ok := first[r]; !ok {
			first[r] = ls[i].ID
		}
	}
	out := make(map[uuid.UUID]uuid.UUID, len(ls))
	for i, l := range ls {
		out[l.ID] = first[find(i)]
	}
	return out
}

// sameParty reports whether a name of one letter's creditor or collector meets one of the other's.
func sameParty(a, b Letter) bool {
	for _, p := range a.parties() {
		for _, q := range b.parties() {
			if namesMeet(p, q) {
				return true
			}
		}
	}
	return false
}

// caseGapDays: a reminder and the Mahnung a few days later often differ in what they name (a mail
// without the amount, the letter with it); letters of one creditor this close together are one
// claim unless their amounts or invoice numbers differ.
const caseGapDays = 90

func nearSameCreditor(a, b Letter) bool {
	gap := a.day().Sub(b.day())
	if gap < 0 {
		gap = -gap
	}
	return gap <= caseGapDays*24*time.Hour && sameParty(a, b) && !conflict(a, b)
}

// conflict reports whether two letters name different claims: different principals, invoice
// numbers or file numbers.
func conflict(a, b Letter) bool {
	if a.Principal != nil && b.Principal != nil && !a.Principal.Equal(*b.Principal) {
		return true
	}
	if len(a.InvoiceRefs) > 0 && len(b.InvoiceRefs) > 0 && !sharesRef(a.InvoiceRefs, b.InvoiceRefs) {
		return true
	}
	return a.Reference != "" && b.Reference != "" && a.Reference != b.Reference
}

// earlier orders two letters of a claim: by day, then by stage (on one day an Inkasso letter follows
// the creditor's Mahnung), then by level, then by when they were recorded.
func earlier(a, b Letter) bool {
	if !a.day().Equal(b.day()) {
		return a.day().Before(b.day())
	}
	if ra, rb := slices.Index(Stages, a.Stage), slices.Index(Stages, b.Stage); ra != rb {
		return ra < rb
	}
	if a.Level != b.Level {
		return a.Level < b.Level
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID.String() < b.ID.String()
}
