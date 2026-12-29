package prices

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) *decimal.Decimal { d := decimal.RequireFromString(s); return &d }
func f64(v float64) *float64        { return &v }
func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Weihenstephan Butter 250g":     "weihenstephan butter",
		"2x WEIHENSTEPHAN BUTTER 250 G": "weihenstephan butter",
		"Hafermilch Oatly 1,0 l":        "hafermilch oatly",
		"Bio Äpfel lose 1,99 *":         "bio aepfel lose",
		"Coca-Cola 6x0,33l":             "coca cola",
		"A":                             "",
		"123 456":                       "",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	for desc, want := range map[string]bool{"Pfand 0,25": false, "Rabatt 10%": false, "Versandkosten": false,
		"Liefergebühr": false, "Milch": true, "Totalschaden-Kit": true} {
		if isProduct(desc) != want {
			t.Errorf("isProduct(%q) != %v", desc, want)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]string{"Butter 250g": "0.25 kg", "Cola 6x0,33l": "1.98 l", "Sahne 200 ml": "0.2 l",
		"Kaffee 1kg": "1 kg"} {
		s := parseSize(in)
		if s == nil || s.Amount.String()+" "+string(s.Unit) != want {
			t.Errorf("%q = %+v, want %s", in, s, want)
		}
	}
	if parseSize("Brot") != nil {
		t.Errorf("no size")
	}
}

type fakeMail struct{ ps []mailport.Payable }

func (f fakeMail) Payables(_ context.Context, s scope.Scope, _ mailport.PayableFilter) ([]mailport.Payable, error) {
	var out []mailport.Payable
	for _, p := range f.ps {
		if p.OwnerID == s.UserID || p.Visibility == scope.Household {
			if p.OwnerID != s.UserID {
				p.Documents = nil // owner only
			}
			out = append(out, p)
		}
	}
	return out, nil
}

type fakeDocs struct{ ds []SourceDocument }

func (f fakeDocs) ItemDocuments(_ context.Context, s scope.Scope, _ time.Time) ([]SourceDocument, error) {
	var out []SourceDocument
	for _, d := range f.ds {
		if d.OwnerID == s.UserID || d.Visibility == scope.Household {
			out = append(out, d)
		}
	}
	return out, nil
}

func TestPriceHistory(t *testing.T) {
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: owner.HouseholdID}
	attachment := uuid.New()
	mail := fakeMail{ps: []mailport.Payable{
		// The owner's private REWE receipt by mail, with its PDF also among the documents.
		{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "REWE",
			OccurredOn: ptr(day("2026-01-10")), Currency: "EUR", Documents: []mailport.PayableDocument{{ID: attachment}},
			Items: []mailport.PayableItem{{Desc: "Weihenstephan Butter 250g", Qty: f64(2), Amount: dec("3.98")},
				{Desc: "Pfand", Amount: dec("0.25")}}},
		// A shared one later: dearer.
		{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Household, Kind: "receipt", Merchant: "REWE Markt GmbH",
			OccurredOn: ptr(day("2026-03-10")), Currency: "EUR",
			Items: []mailport.PayableItem{{Desc: "WEIHENSTEPHAN BUTTER 250 G", Amount: dec("2.29")}}},
		// Foreign currency is left out.
		{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Coop",
			OccurredOn: ptr(day("2026-02-01")), Currency: "CHF", Items: []mailport.PayableItem{{Desc: "Butter 250g", Amount: dec("4.00")}}},
	}}
	docs := fakeDocs{ds: []SourceDocument{
		// The mail's attachment: the same purchase, not counted twice.
		{ID: attachment, OwnerID: owner.UserID, Visibility: scope.Private, Issuer: "REWE", Day: day("2026-01-10"), Currency: "EUR",
			Lines: []SourceLine{{Desc: "Weihenstephan Butter 250g", Qty: f64(2), Amount: dec("3.98")}}},
		// The spouse's scan at Lidl (an e-invoice-like net line with 7 % VAT).
		{ID: uuid.New(), OwnerID: spouse.UserID, Visibility: scope.Household, Issuer: "Lidl", Day: day("2026-02-15"),
			Lines: []SourceLine{{Desc: "Weihenstephan Butter 250g", Amount: dec("2.00"), Net: true, VATRate: dec("7")}}},
	}}
	svc := &Service{mail: mail, docs: docs, clock: clock.NewFake(day("2026-11-21"))}
	ctx := context.Background()

	l, err := svc.Products(ctx, owner, Filter{})
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("owner products = %+v %v", l, err)
	}
	p := l.Items[0]
	// «REWE» and «REWE Markt GmbH» are one shop: two shops, REWE and Lidl.
	if p.Key != "weihenstephan butter" || p.Purchases != 3 || len(p.Shops) != 2 || p.Shops[0] != "REWE" || p.Private ||
		p.Group != GroupEveryday || p.Name != "Weihenstephan butter 250 g" {
		t.Errorf("product = %+v", p)
	}
	// Last (REWE 2.29) against the previous purchase at REWE (1.99 a piece): +15.1 %; per kg the same.
	if p.Previous == nil || !p.Previous.UnitPrice.Equal(decimal.RequireFromString("1.99")) || p.ChangePct == nil ||
		p.ChangePct.String() != "15.1" {
		t.Errorf("change = %v prev %+v", p.ChangePct, p.Previous)
	}
	if p.Last.BasePrice == nil || p.Last.BasePrice.String() != "9.16" || p.Last.BaseUnit != UnitKg {
		t.Errorf("base price = %v %s", p.Last.BasePrice, p.Last.BaseUnit)
	}
	// The spouse never sees the owner's private mail receipt (§9.11): two purchases only.
	sp, err := svc.Product(ctx, spouse, "weihenstephan butter", 0)
	if err != nil || sp.Purchases != 2 {
		t.Fatalf("spouse product = %+v %v", sp, err)
	}
	for _, o := range sp.Observations {
		if o.Visibility == scope.Private {
			t.Errorf("spouse sees a private purchase: %+v", o)
		}
	}
	// The Lidl line counts gross: 2.00 net + 7 % = 2.14.
	if !sp.Observations[0].UnitPrice.Equal(decimal.RequireFromString("2.14")) {
		t.Errorf("gross = %v", sp.Observations[0].UnitPrice)
	}
	// Nor its money: the spouse's spend and summary count the two visible purchases only.
	sl, err := svc.Products(ctx, spouse, Filter{})
	if err != nil || len(sl.Items) != 1 || sl.Items[0].Spend.String() != "4.43" || sl.Items[0].Purchases != 2 {
		t.Fatalf("spouse list = %+v %v", sl, err)
	}
	if sm := sl.Everyday; sm.Up+sm.Down+sm.Same != 1 || sm.BasketSpend.GreaterThan(decimal.RequireFromString("4.43")) ||
		sl.Other.Up+sl.Other.Down+sl.Other.Same != 0 {
		t.Errorf("spouse summary = %+v", sm)
	}
	if _, err := svc.Product(ctx, spouse, "nothing", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	// The period change is measured from the first purchase at the last shop (REWE, 1.99), not
	// Lidl's: +15.1 %. Spent 3.98 + 2.14 + 2.29 in the 24-month window, per year 4.21.
	if p.PeriodChange == nil || p.PeriodChange.String() != "15.1" || !p.FirstPrice.Equal(decimal.RequireFromString("1.99")) ||
		p.Spend.String() != "8.41" || p.YearlySpend.String() != "4.21" || p.Impact == nil || p.Impact.String() != "0.64" {
		t.Errorf("period = %v from %v spend %v/%v impact %v", p.PeriodChange, p.FirstPrice, p.Spend, p.YearlySpend, p.Impact)
	}
	if l.Everyday.Up != 1 || l.Everyday.Down != 0 || l.Everyday.Same != 0 {
		t.Errorf("summary = %+v", l.Everyday)
	}
	// The search narrows the list, not the summary.
	if l, _ := svc.Products(ctx, owner, Filter{Query: "milch"}); len(l.Items) != 0 || l.Everyday.Up != 1 {
		t.Errorf("query = %+v", l)
	}
	if l, _ := svc.Products(ctx, owner, Filter{MinPurchases: 4}); len(l.Items) != 0 {
		t.Errorf("min purchases = %+v", l)
	}
	if _, err := svc.Products(ctx, owner, Filter{Months: 500}); !errors.Is(err, ErrInvalid) {
		t.Errorf("months: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestShopOf(t *testing.T) {
	for in, want := range map[string]string{
		"REWE Markt GmbH":                   "REWE",
		"Rewe Markt Muster oHG":             "REWE",
		"dm-drogerie markt GmbH + Co. KG":   "dm",
		"Lidl Vertriebs GmbH & Co. KG":      "Lidl",
		"Bäckerei Beispiel GmbH Filiale 12": "Bäckerei Beispiel",
		"Hofladen Sonnenfeld":               "Hofladen Sonnenfeld",
		"Google Payment Ireland Ltd":        "Google",
	} {
		if got := shopOf(in).Name; got != want {
			t.Errorf("shopOf(%q) = %q, want %q", in, got, want)
		}
	}
	if a, b := shopOf("Bäckerei Beispiel GmbH"), shopOf("Bäckerei Anders"); a.Key == b.Key {
		t.Errorf("two bakeries merged: %q", a.Key)
	}
	if !shopOf("Spotify AB").Service || shopOf("Netto Marken-Discount").Service {
		t.Errorf("service flag")
	}
}

func TestIsService(t *testing.T) {
	grocer := shopOf("REWE")
	for desc, want := range map[string]bool{
		"YouTube Premium":            true,
		"Jahresabo Zeitschrift":      true,
		"Premium-Mitgliedschaft":     true,
		"Monthly subscription":       true,
		"Bruschetta Schin":           false,
		"Premium Hähnchenbrust 400g": false,
		"Kabeljau Filet":             false,
	} {
		if got := isService(grocer, desc); got != want {
			t.Errorf("isService(%q) = %v", desc, got)
		}
	}
	if !isService(shopOf("Apple Distribution International"), "Speicherplan 200 GB") {
		t.Errorf("an app store line is a service")
	}
}

func TestDisplayName(t *testing.T) {
	for in, want := range map[string]string{
		"BRUSCHETTA SCHIN":     "Bruschetta schin",
		"HAND.HINTERSCHIN":     "Hand.hinterschin",
		"  ÄPFEL  ROT 1KG":     "Äpfel rot 1kg",
		"Weihenstephan Butter": "Weihenstephan Butter",
		"Bio-Milch 3,8% 1l":    "Bio-Milch 3,8% 1l",
		"2X JOGHURT":           "2x Joghurt",
		"123":                  "123",
	} {
		if got := displayName(in); got != want {
			t.Errorf("displayName(%q) = %q, want %q", in, got, want)
		}
	}
}

// The summary counts what moved and takes the spend-weighted median of the everyday basket: goods
// bought in the first and in the last third of the period; with fewer than MinBasket of them it
// gives no figure, only the count.
func TestSummary(t *testing.T) {
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	rcpt := func(d, merchant, desc, amount string) mailport.Payable {
		return mailport.Payable{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Household, Kind: "receipt",
			Merchant: merchant, OccurredOn: ptr(day(d)), Currency: "EUR",
			Items: []mailport.PayableItem{{Desc: desc, Amount: dec(amount)}}}
	}
	base := []mailport.Payable{
		// Basket: bought early and late in the 12-month window (2025-11-01 … 2026-11-21).
		rcpt("2025-11-10", "REWE Markt GmbH", "KAFFEE CREMA", "10.00"),
		rcpt("2026-11-01", "Rewe Markt Muster oHG", "KAFFEE CREMA", "12.00"), // +20 %, spend 22
		rcpt("2025-11-12", "Lidl", "HAFERFLOCKEN", "1.00"),
		rcpt("2026-10-20", "Lidl", "HAFERFLOCKEN", "1.00"), // 0 %, spend 2
		rcpt("2025-12-01", "dm-drogerie markt", "ZAHNPASTA", "2.00"),
		rcpt("2026-11-02", "dm-drogerie markt", "ZAHNPASTA", "1.80"), // −10 %, spend 3.8
		// Not in the basket: bought only in the middle of the period.
		rcpt("2026-04-01", "REWE", "ERDBEEREN", "3.00"),
		rcpt("2026-05-01", "REWE", "ERDBEEREN", "6.00"), // +100 %
		// «Прочее»: a bookshop, counted in its own summary, never in the inflation.
		rcpt("2025-11-20", "Buchhandlung Beispiel", "Notizbuch A5", "5.00"),
		rcpt("2026-11-03", "Buchhandlung Beispiel", "Notizbuch A5", "9.00"),
		// A subscription: its own group, never in a summary.
		rcpt("2025-11-15", "Google Payment Ireland Ltd", "YouTube Premium", "11.99"),
		rcpt("2026-11-15", "Google Payment Ireland Ltd", "YouTube Premium", "12.99"),
	}
	ctx := context.Background()
	svc := &Service{mail: fakeMail{ps: base}, clock: clock.NewFake(day("2026-11-21"))}
	l, err := svc.Products(ctx, owner, Filter{Months: 12})
	if err != nil {
		t.Fatal(err)
	}
	// Three basket products: too few for a figure, the count says so.
	sm := l.Everyday
	if sm.Up != 2 || sm.Down != 1 || sm.Same != 1 || sm.Basket != 3 || sm.BasketSpend.String() != "27.8" || sm.Inflation != nil {
		t.Errorf("everyday summary = %+v", sm)
	}
	if o := l.Other; o.Up != 1 || o.Down+o.Same != 0 || o.Basket != 0 || o.Inflation != nil {
		t.Errorf("other summary = %+v", o)
	}
	var services int
	for _, p := range l.Items {
		if p.Group == GroupServices {
			services++
			if p.Name != "YouTube Premium" {
				t.Errorf("service = %q", p.Name)
			}
		}
	}
	if services != 1 {
		t.Errorf("services = %d", services)
	}

	// Seven more unchanged everyday products (spend 1 each) make ten: the figure appears. Sorted by
	// change: −10 (3.8), 0 (2 + 7), +20 (22); half of 34.8 is reached at +20 %.
	more := append([]mailport.Payable{}, base...)
	for _, name := range []string{"Milch", "Butter", "Mehl", "Zucker", "Salz", "Reis", "Nudeln"} {
		more = append(more, rcpt("2025-11-05", "EDEKA", name, "0.50"), rcpt("2026-11-05", "EDEKA", name, "0.50"))
	}
	svc.mail = fakeMail{ps: more}
	l, err = svc.Products(ctx, owner, Filter{Months: 12})
	if err != nil {
		t.Fatal(err)
	}
	if sm := l.Everyday; sm.Basket != MinBasket || sm.Inflation == nil || sm.Inflation.String() != "20" {
		t.Errorf("inflation = %+v", sm)
	}

	// Two years chosen, but the receipts only cover the last year: the thirds follow the receipts,
	// so the same basket still gives the figure, and From says where the receipts start.
	l, err = svc.Products(ctx, owner, Filter{Months: 24})
	if err != nil {
		t.Fatal(err)
	}
	if sm := l.Everyday; sm.Basket != MinBasket || sm.Inflation == nil || sm.Inflation.String() != "20" || !sm.From.Equal(day("2025-11-05")) {
		t.Errorf("inflation over 24 months = %+v", sm)
	}
}
