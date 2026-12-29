package klarna

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/ports/finance/lumpdebits"
	"github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

// Window of the payments' mail days around a debit: Klarna confirms the orders it collected from a
// few days before the debit is booked to eight days after it.
const (
	daysBefore = 5
	daysAfter  = 10
	// mailLookback: the mails are read from this many days before the window, for the «payment in
	// progress» and «payment information» mails that precede an order's full payment.
	mailLookback = 20
	// maxCands bounds the subset sum; maxCents the debit it is tried on (10 000 €).
	maxCands = 40
	maxCents = 1_000_000
	// shopDays: a payment of the amount of a Klarna booking that names its shop this close is that
	// booking's, not a lump debit's.
	shopDays = 10
)

// Splitter is Klarna's lumpdebits.LumpDebitSplitter.
type Splitter struct{}

var _ lumpdebits.LumpDebitSplitter = Splitter{}

// Name implements lumpdebits.LumpDebitSplitter.
func (Splitter) Name() string { return "Klarna" }

// CounterpartyLike implements lumpdebits.LumpDebitSplitter.
func (Splitter) CounterpartyLike() string { return "%klarna%" }

// MailWindow implements lumpdebits.LumpDebitSplitter.
func (Splitter) MailWindow() (before, after int) { return daysBefore + mailLookback, daysAfter }

// OrderBooking implements lumpdebits.LumpDebitSplitter: Klarna's booking of one order.
func (Splitter) OrderBooking(shop string) (counterparty, purpose string) {
	return "Klarna Bank AB", "Purchase at " + shop
}

// Booking implements lumpdebits.LumpDebitSplitter.
func (Splitter) Booking(counterparty, purpose string, amount decimal.Decimal) lumpdebits.LumpBooking {
	switch {
	case isLump(counterparty, purpose, amount):
		return lumpdebits.LumpDebitBooking
	case isShopBooking(counterparty, purpose, amount):
		return lumpdebits.LumpShopBooking
	}
	return lumpdebits.LumpNone
}

// Orders implements lumpdebits.LumpDebitSplitter (charges).
func (Splitter) Orders(mails []mail.KlarnaMail) []lumpdebits.LumpOrder { return charges(mails) }

// Match implements lumpdebits.LumpDebitSplitter (reconcile).
func (Splitter) Match(debits []lumpdebits.LumpDebit, orders []lumpdebits.LumpOrder, shops []lumpdebits.LumpShop,
	decided map[uuid.UUID]bool, maxParts int) []lumpdebits.LumpMatch {
	return reconcile(debits, orders, shops, decided, maxParts)
}

// shopOf: «Purchase at X», the shop Klarna's booking text names.
func shopOf(purpose string) string {
	p := strings.TrimSpace(strings.ToLower(purpose))
	for _, pre := range []string{"purchase at ", "einkauf bei ", "kauf bei "} {
		if rest, ok := strings.CutPrefix(p, pre); ok {
			return strings.TrimSpace(rest)
		}
	}
	return p
}

// isLump reports whether a booking is a Klarna debit that names no shop: the counterparty is
// Klarna and the purpose only Klarna's name (or «Purchase at Klarna»).
func isLump(counterparty, purpose string, amount decimal.Decimal) bool {
	if !amount.IsNegative() || !strings.Contains(strings.ToLower(counterparty), "klarna") {
		return false
	}
	shop := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' {
			return r
		}
		return -1
	}, shopOf(purpose))
	switch strings.Join(strings.Fields(shop), " ") {
	case "", "klarna", "klarna bank", "klarna bank ab", "klarna bank ab publ", "klarna ab":
		return true
	}
	return false
}

// isShopBooking reports a Klarna booking naming its shop (a payment of one order).
func isShopBooking(counterparty, purpose string, amount decimal.Decimal) bool {
	return amount.IsNegative() && strings.Contains(strings.ToLower(counterparty), "klarna") &&
		!isLump(counterparty, purpose, amount) && shopOf(purpose) != strings.TrimSpace(strings.ToLower(purpose))
}

func shopKey(shop string) string {
	return strings.Join(strings.Fields(strings.ToLower(shop)), " ")
}

func sameDay(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

// charges turns the owner's Klarna mails into the orders' bank payments: one per order (its
// reference, else shop, order day and amount), from the «full payment» mail, or the «payment in
// progress» one when no full payment mail of the same order and amount followed. Payments from the
// Klarna balance are no bank debit and left out. A payment without a receipt of its own takes the
// one extracted from the order's payment information (same reference).
func charges(mails []mail.KlarnaMail) []lumpdebits.LumpOrder {
	ms := slices.Clone(mails)
	slices.SortStableFunc(ms, func(a, b mail.KlarnaMail) int { return a.MailDay.Compare(b.MailDay) })
	var out []lumpdebits.LumpOrder
	at := map[string]int{}
	infoByRef := map[string]uuid.UUID{}
	for _, m := range ms {
		if m.Kind == mail.KlarnaPaymentInfo && m.OrderRef != "" && m.ExtractionID != nil {
			infoByRef[m.OrderRef] = *m.ExtractionID
		}
	}
	key := func(m mail.KlarnaMail) string {
		if m.OrderRef != "" {
			return "ref:" + m.OrderRef
		}
		d := ""
		if m.OrderedOn != nil {
			d = m.OrderedOn.Format(time.DateOnly)
		}
		return "shop:" + shopKey(m.Shop) + "|" + d + "|" + m.Amount.StringFixed(2)
	}
	charge := func(m mail.KlarnaMail) lumpdebits.LumpOrder {
		c := lumpdebits.LumpOrder{Key: key(m), Shop: m.Shop, Amount: m.Amount, Day: m.MailDay, EmailID: m.EmailID,
			OrderRef: m.OrderRef, OrderedOn: m.OrderedOn, Method: m.PaymentMethod, Digits: m.BankDigits}
		if m.ExtractionID != nil {
			c.ExtractionID = *m.ExtractionID
		} else if id, ok := infoByRef[m.OrderRef]; ok && m.OrderRef != "" {
			c.ExtractionID = id
		}
		return c
	}
	for _, m := range ms {
		if m.Kind != mail.KlarnaFullPayment || m.Balance {
			continue
		}
		k := key(m)
		if _, dup := at[k]; dup {
			continue // the same order's mail twice
		}
		at[k] = len(out)
		out = append(out, charge(m))
	}
	// «Payment in progress» mails: the day the debit was started, for the order's full payment
	// that confirms it later; on their own when none does.
	claimed := map[int]bool{}
	for _, m := range ms {
		if m.Kind != mail.KlarnaInProgress || m.Balance {
			continue
		}
		found := false
		for i := range out {
			c := &out[i]
			if claimed[i] || shopKey(c.Shop) != shopKey(m.Shop) || !sameDay(c.OrderedOn, m.OrderedOn) ||
				!c.Amount.Equal(m.Amount) || c.Day.Before(m.MailDay) || c.Day.After(m.MailDay.AddDate(0, 0, 20)) {
				continue
			}
			claimed[i], found = true, true
			c.Day = m.MailDay
			if c.Digits == "" {
				c.Digits = m.BankDigits
			}
			break
		}
		if !found {
			c := charge(m)
			c.Key = "progress:" + c.Key
			if _, dup := at[c.Key]; dup {
				continue
			}
			at[c.Key] = len(out)
			out = append(out, c)
		}
	}
	return out
}

// digitsFit reports whether the account digits a mail names fit the debit's IBAN (any when either
// is unknown).
func digitsFit(iban, digits string) bool {
	iban = strings.ReplaceAll(iban, " ", "")
	return digits == "" || iban == "" || strings.HasSuffix(iban, digits)
}

// dayDiff is a - b in whole days (both are dates at midnight UTC).
func dayDiff(a, b time.Time) int { return int(a.Sub(b).Hours() / 24) }

// cents is an amount's absolute value in cents.
func cents(d decimal.Decimal) int64 { return d.Abs().Shift(2).IntPart() }

func iabs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// reconcile matches each lump debit (oldest first) to the bank-paid orders whose mail days lie in
// its window and whose amounts sum to it exactly. Nearer days win: the window grows from the
// debit's day outwards and the first radius with a solution decides; at each radius whole days of
// payments are tried before any subset, and two solutions are ambiguous. A payment counts once,
// and a payment equal to a Klarna booking naming its shop nearby is that booking's. done names
// receipts already decided (matched or paid otherwise): their payments are out. A debit more than
// maxParts orders paid stays whole.
func reconcile(debits []lumpdebits.LumpDebit, charges []lumpdebits.LumpOrder, shops []lumpdebits.LumpShop,
	done map[uuid.UUID]bool, maxParts int) []lumpdebits.LumpMatch {
	ds := slices.Clone(debits)
	slices.SortStableFunc(ds, func(a, b lumpdebits.LumpDebit) int { return a.Date.Compare(b.Date) })
	used := make([]bool, len(charges))
	for i, c := range charges {
		if c.ExtractionID != uuid.Nil && done[c.ExtractionID] {
			used[i] = true
			continue
		}
		for _, s := range shops {
			if s.Amount.Equal(c.Amount) && iabs(dayDiff(c.Day, s.Date)) <= shopDays {
				used[i] = true
				break
			}
		}
	}
	var out []lumpdebits.LumpMatch
	for _, d := range ds {
		res := lumpdebits.LumpMatch{Debit: d}
		var idx []int
		for i, c := range charges {
			dd := dayDiff(c.Day, d.Date)
			if used[i] || dd < -daysBefore || dd > daysAfter || !digitsFit(d.IBAN, c.Digits) {
				continue
			}
			idx = append(idx, i)
		}
		slices.SortStableFunc(idx, func(a, b int) int {
			if c := charges[a].Day.Compare(charges[b].Day); c != 0 {
				return c
			}
			return strings.Compare(charges[a].Shop, charges[b].Shop)
		})
		for _, i := range idx {
			res.Candidates = append(res.Candidates, charges[i])
		}
		target := cents(d.Amount.Neg())
		switch {
		case len(idx) == 0:
			res.Reason = lumpdebits.LumpNoMails
		default:
			picked, reason := solve(d, charges, idx, target)
			res.Reason = reason
			if reason == "" {
				for _, i := range picked {
					res.Parts = append(res.Parts, charges[i])
				}
				switch {
				case len(picked) == 1:
					res.Reason = lumpdebits.LumpSingleOrder
				case len(picked) > maxParts:
					res.Reason = lumpdebits.LumpTooManyParts
				default:
					for _, i := range picked {
						used[i] = true
					}
				}
			}
		}
		out = append(out, res)
	}
	return out
}

// radii are the day distances the window grows by.
var radii = []int{0, 1, 2, 3, 5, 7, 8, 10}

// solve finds the one set of idx summing to target cents, nearest days first.
func solve(d lumpdebits.LumpDebit, charges []lumpdebits.LumpOrder, idx []int, target int64) ([]int, string) {
	prev := -1
	tooMany := false
	for _, r := range radii {
		var sub []int
		for _, i := range idx {
			if iabs(dayDiff(charges[i].Day, d.Date)) <= r {
				sub = append(sub, i)
			}
		}
		if len(sub) == prev || len(sub) == 0 {
			continue
		}
		prev = len(sub)
		// Whole days first: Klarna confirms one debit's orders on one day.
		byDay := map[time.Time][]int{}
		for _, i := range sub {
			byDay[charges[i].Day] = append(byDay[charges[i].Day], i)
		}
		var whole [][]int
		for _, g := range byDay {
			var sum int64
			for _, i := range g {
				sum += cents(charges[i].Amount)
			}
			if sum == target {
				whole = append(whole, g)
			}
		}
		if len(whole) == 1 {
			return whole[0], ""
		}
		if len(whole) > 1 {
			return nil, lumpdebits.LumpAmbiguous
		}
		if len(sub) > maxCands || target > maxCents {
			tooMany = true
			continue
		}
		amounts := make([]int64, len(sub))
		for j, i := range sub {
			amounts[j] = cents(charges[i].Amount)
		}
		n, pick := subsetSum(amounts, target)
		switch {
		case n == 1:
			out := make([]int, len(pick))
			for j, k := range pick {
				out[j] = sub[k]
			}
			return out, ""
		case n > 1:
			return nil, lumpdebits.LumpAmbiguous
		}
	}
	if tooMany {
		return nil, lumpdebits.LumpTooMany
	}
	return nil, lumpdebits.LumpNoExactSum
}

// subsetSum counts the subsets of amounts (positive cents) summing to target, up to 2, and returns
// the indexes of the only one when there is exactly one.
func subsetSum(amounts []int64, target int64) (int, []int) {
	if target <= 0 {
		return 0, nil
	}
	n := len(amounts)
	t := int(target)
	// ways[i][s]: subsets of the first i amounts summing to s, capped at 2.
	ways := make([][]uint8, n+1)
	ways[0] = make([]uint8, t+1)
	ways[0][0] = 1
	for i := 1; i <= n; i++ {
		prev, cur := ways[i-1], make([]uint8, t+1)
		a := int(amounts[i-1])
		for s := 0; s <= t; s++ {
			w := int(prev[s])
			if a > 0 && s >= a {
				w += int(prev[s-a])
			}
			cur[s] = uint8(min(w, 2))
		}
		ways[i] = cur
	}
	count := int(ways[n][t])
	if count != 1 {
		return count, nil
	}
	var pick []int
	s := t
	for i := n; i >= 1; i-- {
		if ways[i-1][s] == 1 {
			continue // the one subset leaves amount i out
		}
		pick = append(pick, i-1)
		s -= int(amounts[i-1])
	}
	slices.Reverse(pick)
	return 1, pick
}
