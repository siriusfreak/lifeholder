package finance

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// Klarna's own rules (its bookings, its mails, the subset sum) are the klarna plugin's, whose tests
// pin them (plugins/klarna). finance's tests run its reading, planning, review and action against a
// stand-in intermediary, testSplitter.

func klarnaMail(kind, shop, amount, mailDay, ref, digits string, balance bool) mailport.KlarnaMail {
	id := uuid.New()
	return mailport.KlarnaMail{EmailID: uuid.New(), ExtractionID: &id, ExtractionKind: "receipt", Kind: kind, Shop: shop,
		Amount: decimal.RequireFromString(amount), OrderRef: ref, BankDigits: digits, Balance: balance, MailDay: day(mailDay)}
}

func full(shop, amount, mailDay, ref string) mailport.KlarnaMail {
	return klarnaMail(mailport.KlarnaFullPayment, shop, amount, mailDay, ref, "3000", false)
}

// testSplitter is a stand-in intermediary: a debit «Purchase at Klarna» is a lump debit, «Purchase
// at <shop>» names its shop; the orders are the bank-paid full payments; a debit is paid by the
// orders of its own day when they sum to it, else it has no exact sum and the orders of up to ten
// days around it are its candidates.
type testSplitter struct{}

func (testSplitter) Name() string                    { return "Klarna" }
func (testSplitter) CounterpartyLike() string        { return "%klarna%" }
func (testSplitter) MailWindow() (before, after int) { return 25, 10 }
func (testSplitter) OrderBooking(shop string) (string, string) {
	return "Klarna Bank AB", "Purchase at " + shop
}

func (testSplitter) Booking(cp, purpose string, amount decimal.Decimal) LumpBooking {
	switch {
	case !amount.IsNegative() || !strings.Contains(strings.ToLower(cp), "klarna"):
		return LumpNone
	case strings.EqualFold(purpose, "Purchase at Klarna"):
		return LumpDebitBooking
	case strings.HasPrefix(strings.ToLower(purpose), "purchase at "):
		return LumpShopBooking
	}
	return LumpNone
}

func (testSplitter) Orders(mails []mailport.KlarnaMail) []LumpOrder {
	var out []LumpOrder
	for _, m := range mails {
		if m.Kind != mailport.KlarnaFullPayment || m.Balance {
			continue
		}
		o := LumpOrder{Key: m.OrderRef, Shop: m.Shop, Amount: m.Amount, Day: m.MailDay, EmailID: m.EmailID, OrderRef: m.OrderRef}
		if m.ExtractionID != nil {
			o.ExtractionID = *m.ExtractionID
		}
		out = append(out, o)
	}
	return out
}

func (testSplitter) Match(debits []LumpDebit, orders []LumpOrder, shops []LumpShop, decided map[uuid.UUID]bool,
	maxParts int) []LumpMatch {
	var out []LumpMatch
	for _, d := range debits {
		res := LumpMatch{Debit: d}
		sum := decimal.Zero
		for _, o := range orders {
			if decided[o.ExtractionID] || slices.ContainsFunc(shops, func(s LumpShop) bool { return s.Amount.Equal(o.Amount) }) {
				continue
			}
			if dd := dayDiff(o.Day, d.Date); dd >= -10 && dd <= 10 {
				res.Candidates = append(res.Candidates, o)
			}
			if o.Day.Equal(d.Date) {
				res.Parts = append(res.Parts, o)
				sum = sum.Add(o.Amount)
			}
		}
		switch {
		case len(res.Candidates) == 0:
			res.Reason, res.Parts = LumpNoMails, nil
		case !sum.Equal(d.Amount.Neg()):
			res.Reason, res.Parts = LumpNoExactSum, nil
		case len(res.Parts) > maxParts:
			res.Reason = LumpTooManyParts
		}
		out = append(out, res)
	}
	return out
}

// One intermediary at most: finance reads one intermediary's mails.
func TestUseLumpDebitSplitters(t *testing.T) {
	m := &Module{klarna: NewKlarnaService(nil, &fakeKlarnaMails{}, nil, discard)}
	if m.LumpDebitSplitting() {
		t.Fatal("splitting without a splitter")
	}
	if err := m.UseLumpDebitSplitters(testSplitter{}, testSplitter{}); err == nil {
		t.Fatal("two splitters accepted")
	}
	if err := m.UseLumpDebitSplitters(testSplitter{}); err != nil || !m.LumpDebitSplitting() {
		t.Fatalf("one splitter: %v", err)
	}
	if err := m.UseLumpDebitSplitters(); err != nil || m.LumpDebitSplitting() {
		t.Fatalf("none: %v", err)
	}
}
