package tax

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// TestGroupCashEntry: a receipt paid by a cash wallet's entry (§9.48) is a cash payment, so a §35a
// line of it is flagged (cash never counts, §35a Abs. 5 Satz 3 EStG).
func TestGroupCashEntry(t *testing.T) {
	r := mailP("receipt", "Malermeister Kurz", "", "180.00", day(2025, 6, 2))
	o := outflow("Malermeister Kurz", "-180.00", day(2025, 6, 2))
	o.AccountKind = AccountCash
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}}))
	if d.Purchase.PaymentChannel != channelCash {
		t.Fatalf("channel %s, want cash", d.Purchase.PaymentChannel)
	}
	// The same payment from the bank stays a bank payment.
	b := outflow("Malermeister Kurz", "-180.00", day(2025, 6, 2))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{b},
		Links: []paymentLink{link(r, b)}}))
	if d.Purchase.PaymentChannel != channelBank {
		t.Fatalf("bank channel %s", d.Purchase.PaymentChannel)
	}
}

// TestGroupCashSplit (integration §9.47 × §9.48): a split cash entry is one cash purchase whose
// lines are its parts (bank-only) or its receipt's lines carrying the split's tags (with the
// receipt photo); the lines always sum to the one payment, so nothing counts twice, and the
// channel stays cash.
func TestGroupCashSplit(t *testing.T) {
	o := outflow("Flohmarkt", "-50.00", day(2025, 3, 4))
	o.AccountKind = AccountCash
	o.Parts = []OutflowPart{{CategoryKey: "work.equipment", Amount: dec("-30.00"), TaxTag: "werbungskosten", Label: "Toner", ItemIndex: -1},
		{CategoryKey: "groceries", Amount: dec("-20.00"), ItemIndex: -1}}
	sumLines := func(d purchaseDraft) decimal.Decimal {
		s := decimal.Zero
		for _, l := range d.Lines {
			s = s.Add(*l.Line.AmountEUR)
		}
		return s
	}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}}))
	if d.Purchase.PaymentChannel != channelCash || d.Purchase.LineSource != lineSourceTransaction || len(d.Lines) != 2 ||
		!sumLines(d).Equal(dec("50")) || !slices.Equal(d.Lines[0].Rule.TaxTags, []string{"werbungskosten"}) ||
		len(d.Lines[1].Rule.TaxTags) != 0 {
		t.Fatalf("bank-only cash split: %+v %+v", d.Purchase, d.Lines)
	}

	r := mailP("receipt", "Flohmarkt", "", "50.00", day(2025, 3, 4), item("Toner", "30.00"), item("Kaffee", "20.00"))
	o.Parts[0].SourceID, o.Parts[0].ItemIndex = r.ID, 0
	o.Parts[1].SourceID, o.Parts[1].ItemIndex = r.ID, 1
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}, Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: MatchMatched}}}))
	if d.Purchase.PaymentChannel != channelCash || len(d.Lines) != 2 || !sumLines(d).Equal(dec("50")) ||
		!slices.Equal(d.Lines[0].Rule.TaxTags, []string{"werbungskosten"}) || len(d.Lines[1].Rule.TaxTags) != 0 {
		t.Fatalf("cash split with receipt: %+v %+v", d.Purchase, d.Lines)
	}
}
