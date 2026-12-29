package klarna

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/ports/finance/lumpdebits"
	"github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

func klarnaMail(kind, shop, amount, mailDay, ref, digits string, balance bool) mail.KlarnaMail {
	id := uuid.New()
	return mail.KlarnaMail{EmailID: uuid.New(), ExtractionID: &id, ExtractionKind: "receipt", Kind: kind, Shop: shop,
		Amount: decimal.RequireFromString(amount), OrderRef: ref, BankDigits: digits, Balance: balance, MailDay: day(mailDay)}
}

func full(shop, amount, mailDay, ref string) mail.KlarnaMail {
	return klarnaMail(mail.KlarnaFullPayment, shop, amount, mailDay, ref, "3000", false)
}

func lump(date, amount string) lumpdebits.LumpDebit {
	return lumpdebits.LumpDebit{ID: uuid.New(), Date: day(date), Amount: decimal.RequireFromString(amount), IBAN: "DE89370400440532013000"}
}

func shopsOf(cs []lumpdebits.LumpOrder) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Shop)
	}
	slices.Sort(out)
	return out
}

func TestIsKlarnaLump(t *testing.T) {
	neg := decimal.RequireFromString("-10")
	for _, tc := range []struct {
		cp, purpose string
		lump, shop  bool
	}{
		{"Klarna Bank AB", "Purchase at Klarna", true, false},
		{"Klarna Bank AB", "Klarna", true, false},
		{"Klarna Bank AB", "", true, false},
		{"Klarna Bank AB (publ)", "Klarna Bank AB (publ)", true, false},
		{"Klarna Bank AB", "Purchase at Beispielsoft", false, true},
		{"Klarna Bank AB", "Purchase at Klarna Membership", false, true},
		{"Klarna Bank AB", "Klarna Bank 1234567890123", false, false},
		{"Klarna Bank AB", "PAYPAL .MUSTER AG", false, false},
		{"REWE Markt", "Purchase at Klarna", false, false},
	} {
		if got := isLump(tc.cp, tc.purpose, neg); got != tc.lump {
			t.Errorf("lump %q/%q = %v", tc.cp, tc.purpose, got)
		}
		if got := isShopBooking(tc.cp, tc.purpose, neg); got != tc.shop {
			t.Errorf("shop %q/%q = %v", tc.cp, tc.purpose, got)
		}
	}
	if isLump("Klarna Bank AB", "Klarna", decimal.RequireFromString("0.01")) {
		t.Error("a credit is no debit")
	}
}

func TestKlarnaCharges(t *testing.T) {
	ordered := day("2025-06-12")
	music := full("Muster Musik", "4.20", "2025-07-08", "")
	music.OrderedOn = &ordered
	progress := klarnaMail(mail.KlarnaInProgress, "Muster Musik", "4.20", "2025-06-26", "", "3000", false)
	progress.OrderedOn, progress.ExtractionID = &ordered, nil
	lonely := klarnaMail(mail.KlarnaInProgress, "Beispiel Radio", "8.50", "2025-06-26", "", "3000", false)
	lonely.ExtractionID = nil
	info := klarnaMail(mail.KlarnaPaymentInfo, "Muster Hosting", "7.00", "2025-06-01", "ABC123", "", false)
	hosting := full("Muster Hosting", "7.00", "2025-07-08", "ABC123")
	hosting.ExtractionID = nil
	twice := full("Demo Studio", "45.00", "2025-07-08", "R1")
	cs := charges([]mail.KlarnaMail{
		music, progress, lonely, info, hosting, twice, twice,
		full("Demo Studio", "45.00", "2025-07-08", "R2"), // another order of the same shop and amount
		klarnaMail(mail.KlarnaFullPayment, "Beispiel Software", "14.50", "2025-07-08", "", "", true),
	})
	byShop := map[string][]lumpdebits.LumpOrder{}
	for _, c := range cs {
		byShop[c.Shop] = append(byShop[c.Shop], c)
	}
	if len(byShop["Beispiel Software"]) != 0 {
		t.Fatal("a payment from the Klarna balance is no bank debit")
	}
	if it := byShop["Muster Musik"]; len(it) != 1 || !it[0].Day.Equal(day("2025-06-26")) || it[0].ExtractionID != *music.ExtractionID {
		t.Fatalf("in progress + full payment of one order: %+v", it)
	}
	if sp := byShop["Beispiel Radio"]; len(sp) != 1 || sp[0].ExtractionID != uuid.Nil {
		t.Fatalf("in progress alone: %+v", sp)
	}
	if h := byShop["Muster Hosting"]; len(h) != 1 || h[0].ExtractionID != *info.ExtractionID {
		t.Fatalf("no receipt of its own: the order's payment information: %+v", h)
	}
	if c := byShop["Demo Studio"]; len(c) != 2 {
		t.Fatalf("two orders, the same mail twice: %+v", c)
	}
}

func TestReconcileKlarna(t *testing.T) {
	day19 := []mail.KlarnaMail{full("Musterreisen", "389.90", "2026-01-19", "P1"), full("Beispiel Software", "48.00", "2026-01-19", "P2"),
		full("Example Market", "13.25", "2026-01-19", "P3"), full("Demo Studio", "45.00", "2026-01-19", "P4"),
		full("Demo Studio", "45.00", "2026-01-19", "P5"),
		klarnaMail(mail.KlarnaFullPayment, "Muster Kurs", "19.50", "2026-01-19", "P6", "", true)}

	t.Run("a whole day sums to the debit", func(t *testing.T) {
		d := lump("2026-01-19", "-541.15")
		res := reconcileKlarna([]lumpdebits.LumpDebit{d}, charges(day19), nil, nil)
		if len(res) != 1 || res[0].Reason != "" || len(res[0].Parts) != 5 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("days after the debit, the nearest first", func(t *testing.T) {
		mails := []mail.KlarnaMail{full("A", "10.00", "2025-08-02", "A"), full("B", "20.00", "2025-08-02", "B"),
			full("C", "30.00", "2025-07-27", "C")}
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-07-25", "-30.00")}, charges(mails), nil, nil)
		// C alone, two days after: a single order, which the review names; nothing to split.
		if res[0].Reason != lumpdebits.LumpSingleOrder || !slices.Equal(shopsOf(res[0].Parts), []string{"C"}) {
			t.Fatalf("%+v", res[0])
		}
		res = reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-07-25", "-60.00")}, charges(mails), nil, nil)
		if res[0].Reason != "" || !slices.Equal(shopsOf(res[0].Parts), []string{"A", "B", "C"}) {
			t.Fatalf("%+v", res[0])
		}
	})
	t.Run("a subset of the window", func(t *testing.T) {
		mails := []mail.KlarnaMail{full("A", "12.34", "2025-11-04", "A"), full("B", "40.00", "2025-11-04", "B"),
			full("C", "7.77", "2025-11-05", "C"), full("D", "99.99", "2025-11-06", "D")}
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-11-04", "-60.11")}, charges(mails), nil, nil)
		if res[0].Reason != "" || !slices.Equal(shopsOf(res[0].Parts), []string{"A", "B", "C"}) {
			t.Fatalf("%+v", res[0])
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		mails := []mail.KlarnaMail{full("A", "10.00", "2025-11-04", "A"), full("B", "10.00", "2025-11-04", "B"),
			full("C", "5.00", "2025-11-04", "C")}
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-11-04", "-15.00")}, charges(mails), nil, nil)
		if res[0].Reason != lumpdebits.LumpAmbiguous || len(res[0].Parts) != 0 || len(res[0].Candidates) != 3 {
			t.Fatalf("%+v", res[0])
		}
	})
	t.Run("balance payments are not counted", func(t *testing.T) {
		// Musterreisen + Muster Kurs (balance) would be 409.40: no bank debit of that.
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2026-01-19", "-409.40")}, charges(day19), nil, nil)
		if res[0].Reason != lumpdebits.LumpNoExactSum {
			t.Fatalf("%+v", res[0])
		}
		for _, c := range res[0].Candidates {
			if c.Shop == "Muster Kurs" {
				t.Fatal("a balance payment among the candidates")
			}
		}
	})
	t.Run("no match", func(t *testing.T) {
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2026-01-19", "-1.00"), lump("2025-03-01", "-50.00")}, charges(day19), nil, nil)
		if res[0].Reason != lumpdebits.LumpNoMails || res[1].Reason != lumpdebits.LumpNoExactSum || len(res[1].Candidates) != 5 {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("another account's digits, a booking naming the shop, a decided receipt", func(t *testing.T) {
		other := klarnaMail(mail.KlarnaFullPayment, "X", "10.00", "2025-11-04", "X", "1234", false)
		shop := full("Beispielsoft", "23.80", "2025-11-04", "BS")
		decided := full("Y", "5.00", "2025-11-04", "Y")
		mails := []mail.KlarnaMail{other, shop, decided, full("Z", "3.00", "2025-11-04", "Z"), full("W", "2.00", "2025-11-04", "W")}
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-11-04", "-5.00")}, charges(mails),
			[]lumpdebits.LumpShop{{Date: day("2025-11-03"), Amount: decimal.RequireFromString("23.80")}},
			map[uuid.UUID]bool{*decided.ExtractionID: true})
		if res[0].Reason != "" || !slices.Equal(shopsOf(res[0].Parts), []string{"W", "Z"}) || len(res[0].Candidates) != 2 {
			t.Fatalf("%+v", res[0])
		}
	})
	t.Run("a payment counts once", func(t *testing.T) {
		mails := []mail.KlarnaMail{full("A", "10.00", "2025-11-04", "A"), full("B", "20.00", "2025-11-04", "B")}
		res := reconcileKlarna([]lumpdebits.LumpDebit{lump("2025-11-04", "-30.00"), lump("2025-11-06", "-30.00")}, charges(mails), nil, nil)
		if res[0].Reason != "" || res[1].Reason != lumpdebits.LumpNoMails {
			t.Fatalf("%+v", res)
		}
	})
}

func TestSubsetSum(t *testing.T) {
	for _, tc := range []struct {
		amounts []int64
		target  int64
		n       int
		pick    []int
	}{
		{[]int64{38990, 4800, 1325, 4500}, 38990 + 1325, 1, []int{0, 2}},
		{[]int64{100, 200, 300}, 300, 2, nil},
		{[]int64{100, 200}, 50, 0, nil},
		{[]int64{100, 200}, 0, 0, nil},
		{[]int64{100, 100}, 200, 1, []int{0, 1}},
	} {
		n, pick := subsetSum(tc.amounts, tc.target)
		if n != tc.n || !slices.Equal(pick, tc.pick) {
			t.Errorf("%v → %d: %d %v", tc.amounts, tc.target, n, pick)
		}
	}
}

// testMaxParts is finance's split limit (a split holds 2 to 60 parts).
const testMaxParts = 60

// reconcileKlarna is reconcile with finance's split limit, as the tests before the move called it.
func reconcileKlarna(debits []lumpdebits.LumpDebit, orders []lumpdebits.LumpOrder, shops []lumpdebits.LumpShop,
	done map[uuid.UUID]bool) []lumpdebits.LumpMatch {
	return reconcile(debits, orders, shops, done, testMaxParts)
}

func day(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}
