package prices

import (
	"context"
	"slices"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tickets, fares, rides, stays, city taxes, fees and dated lines are no repeatable product: left
// out in every basket. Groceries that merely look alike stay.
func TestNotRepeatable(t *testing.T) {
	shop := shopOf("Beispiel Handels GmbH")
	for _, desc := range []string{
		"Super Sparpreis Musterstadt Hbf - Beispielburg, ICE 597, 04.05.2026",
		"Flexpreis Einzelfahrt 2. Klasse",
		"BahnCard 25, gültig 01.06.2026-31.05.2027",
		"Railcard 16-25",
		"Sitzplatzreservierung",
		"Deutschlandticket Mai",
		"Fahrkarte AB Tarif",
		"Pay as you go travel",
		"Bus ride Musterstadt",
		"Doppelzimmer Standard, 3 Nächte",
		"Accommodation 2 nights",
		"Übernachtung mit Frühstück",
		"City Tax 07-05-2026",
		"Kurtaxe Erwachsene",
		"Tourist tax",
		"Beherbergungssteuer",
		"Service fee",
		"Buchungsgebühr",
		"Airline Servicegebühr",
		"Concert ticket",
		"Ausstellung 12.06.–14.06.",
		"Parken Mai 2026",
		"Beispielburg - Musterstadt IC 2023",
		"Kurs Zeitraum 03.05 - 09.05",
	} {
		if !notRepeatable(shop, desc) {
			t.Errorf("notRepeatable(%q) = false", desc)
		}
	}
	for _, desc := range []string{"Vollmilch 3,5% 1l", "Ice Tea Pfirsich 1,5l", "Basmati Reis 1kg", "Champignons 250g",
		"Kaffee Crema 1kg", "Nachtcreme 50ml", "Geburtstagskarte", "Speicherkarte 64 GB", "Zahnbürste", "Coca-Cola 6x0,33l",
		"Bio Eier 10 St", "Room Spray Lavendel", "Liquid Pods Minze 2 St", "Kopfhörer Modell X200",
		// A drink is no train, a size range no date, a year after a word no month.
		"LIPTON ICE 1,5L", "Pfirsich Ice 2,0l", "EC 1,5L Wasser", "Kartoffeln 1.5-2.5kg", "Marmelade 2024",
		"Mais 2000g", "Brot 07.05"} {
		if notRepeatable(shop, desc) {
			t.Errorf("notRepeatable(%q) = true", desc)
		}
	}
	// Whatever the line says, a carrier, transit operator or hotel sells no shelf product.
	for _, m := range []string{"DB Fernverkehr AG", "Hotel Beispielhof GmbH", "Musterstadt Verkehrsbetriebe", "Beispiel Airlines",
		"Booking.com B.V.", "Uber B.V.", "OVpay"} {
		if !notRepeatable(shopOf(m), "Musterposten") {
			t.Errorf("merchant %q is not travel", m)
		}
	}
	if notRepeatable(shopOf("Uber Eats"), "Pizza Margherita") {
		t.Errorf("a delivered meal is no ride")
	}
	// A subscription's billing period is the same service every month: it stays, under services.
	if notRepeatable(shopOf("Telekom Deutschland GmbH"), "MagentaZuhause M 01.05.2026-31.05.2026") ||
		notRepeatable(shop, "Cloud Speicher Abo 01.05.2026 - 31.05.2026") {
		t.Errorf("a billing period left out")
	}
}

// The payment's finance category decides the basket when it says something, else the chain.
func TestBasketOf(t *testing.T) {
	for _, c := range []struct {
		cat, merchant, want string
	}{
		{"groceries.supermarket", "Hofladen Sonnenfeld", GroupEveryday},
		{"groceries.drugstore", "Beispiel Online GmbH", GroupEveryday},
		{"", "REWE Markt GmbH", GroupEveryday},
		{"", "dm-drogerie markt GmbH + Co. KG", GroupEveryday},
		{"", "Rossmann", GroupEveryday},
		{"other", "Lidl", GroupEveryday},                  // «other» says nothing: the chain decides
		{"transfers.internal", "ALDI SÜD", GroupEveryday}, // nor does a transfer
		{"shopping.electronics", "REWE", GroupOther},      // a decided category wins over the chain
		{"dining.delivery", "Wolt", GroupOther},
		{"shopping.online", "Flink SE", GroupEveryday}, // paid through a marketplace or PayPal: the chain decides
		{"shopping.online", "Beispiel Elektronik GmbH", GroupOther},
		{"", "Amazon EU S.à r.l.", GroupOther},
		{"", "Vape Shop Beispiel", GroupOther},
	} {
		if got := basketOf(c.cat, shopOf(c.merchant)); got != c.want {
			t.Errorf("basketOf(%q, %q) = %s, want %s", c.cat, c.merchant, got, c.want)
		}
	}
}

// One purchase seen in several sources counts once; two shopping trips stay two.
func TestDedupe(t *testing.T) {
	ob := func(d, merchant, desc, price, ref string, till bool) Observation {
		o, _ := observe(desc, nil, dec(price))
		o.Day, o.Merchant, o.Shop, o.SourceID, o.OrderRef, o.till = day(d), merchant, shopOf(merchant), uuid.New(), ref, till
		return o
	}
	count := func(obs ...Observation) int { return len(dedupe(obs)) }
	// The order confirmation, the shipping mail and the invoice of one order: once.
	if n := count(ob("2026-03-01", "Beispiel Elektronik GmbH", "Kopfhörer Modell X200", "89.00", "A-1001", false),
		ob("2026-03-03", "Beispiel Elektronik GmbH", "Kopfhörer Modell X200", "89.00", "A-1001", false),
		ob("2026-03-12", "Beispiel Elektronik GmbH", "Kopfhörer Modell X200", "89.00", "A-1001", false)); n != 1 {
		t.Errorf("one order = %d", n)
	}
	// Without an order number: the same price within a week is the same purchase.
	if n := count(ob("2026-03-01", "Beispiel Elektronik GmbH", "Kopfhörer Modell X200", "89.00", "", false),
		ob("2026-03-04", "Beispiel Elektronik", "Kopfhörer Modell X200", "89.00", "A-1001", false)); n != 1 {
		t.Errorf("order and invoice = %d", n)
	}
	// Two orders: two purchases, however close.
	if n := count(ob("2026-03-01", "Beispiel Shop", "Liquid Pods Minze", "9.90", "A-1", false),
		ob("2026-03-02", "Beispiel Shop", "Liquid Pods Minze", "9.90", "A-2", false)); n != 2 {
		t.Errorf("two orders = %d", n)
	}
	// Two till receipts of a supermarket in one week: two trips.
	if n := count(ob("2026-03-01", "REWE", "Vollmilch 1l", "1.09", "", true),
		ob("2026-03-04", "REWE", "Vollmilch 1l", "1.09", "", true)); n != 2 {
		t.Errorf("two trips = %d", n)
	}
	// A mail receipt and its scan the same day: once.
	if n := count(ob("2026-03-01", "REWE", "Vollmilch 1l", "1.09", "", true),
		ob("2026-03-01", "REWE Markt GmbH", "VOLLMILCH 1L", "1.09", "", true)); n != 1 {
		t.Errorf("receipt and scan = %d", n)
	}
	// A week and more apart, or at another price: another purchase.
	if n := count(ob("2026-03-01", "Beispiel Shop", "Liquid Pods Minze", "9.90", "", false),
		ob("2026-03-09", "Beispiel Shop", "Liquid Pods Minze", "9.90", "", false),
		ob("2026-03-10", "Beispiel Shop", "Liquid Pods Minze", "10.90", "", false)); n != 3 {
		t.Errorf("later purchases = %d", n)
	}
	// Two lines of one receipt: two purchases.
	a := ob("2026-03-01", "REWE", "Vollmilch 1l", "1.09", "", true)
	b := a
	if n := count(a, b); n != 2 {
		t.Errorf("one receipt, two lines = %d", n)
	}
}

type fakePay map[uuid.UUID]string

func (f fakePay) PaymentCategories(_ context.Context, _ scope.Scope, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if c, ok := f[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

// On a realistic mix the everyday basket holds the groceries and its top by budget impact is
// groceries; travel lines are gone, electronics seen in three mails count once and sit in
// «Прочее». The spouse sees neither the owner's private receipts nor what they paid.
func TestBasketsOnRealisticData(t *testing.T) {
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: owner.HouseholdID}
	var ps []mailport.Payable
	pay := fakePay{}
	add := func(who scope.Scope, vis scope.Visibility, kind, d, merchant, ref string, items ...mailport.PayableItem) uuid.UUID {
		id := uuid.New()
		ps = append(ps, mailport.Payable{ID: id, OwnerID: who.UserID, Visibility: vis, Kind: kind, Merchant: merchant,
			OccurredOn: ptr(day(d)), Currency: "EUR", OrderRef: ref, Items: items})
		return id
	}
	it := func(desc, amount string) mailport.PayableItem {
		return mailport.PayableItem{Desc: desc, Amount: dec(amount)}
	}
	// Groceries every month at REWE (shared), some dearer over the year.
	for m, d := range []string{"2025-12-06", "2026-01-10", "2026-02-07", "2026-03-07", "2026-04-04", "2026-05-02",
		"2026-06-06", "2026-07-04", "2026-08-01", "2026-09-05", "2026-10-03", "2026-11-07"} {
		up := decimal.NewFromInt(int64(m)).Div(decimal.NewFromInt(10))
		add(owner, scope.Household, "receipt", d, "REWE Markt GmbH", "",
			it("Kaffee Crema 1kg", decimal.RequireFromString("12.99").Add(up).String()),
			it("Weidemilch 1l", "1.19"),
			it("Butter 250g", decimal.RequireFromString("2.19").Add(up.Div(decimal.NewFromInt(2))).String()),
			it("Bananen", "1.49"))
	}
	// A drugstore with no chain match but a groceries payment.
	for _, d := range []string{"2025-12-15", "2026-11-14"} {
		id := add(owner, scope.Household, "receipt", d, "Drogerie Beispiel", "", it("Zahnpasta 75ml", "1.95"))
		pay[id] = "groceries.drugstore"
	}
	// Travel: trains, a railcard, a hotel with its city tax, rides.
	for _, d := range []string{"2026-05-04", "2026-07-04"} {
		add(owner, scope.Household, "invoice", d, "DB Fernverkehr AG", "", it("Super Sparpreis, ICE 597, "+d, "39.99"))
		add(owner, scope.Household, "invoice", d, "Beispiel Reisen GmbH", "", it("City Tax 07-05-2026", "5.00"),
			it("Doppelzimmer, 2 Nächte", "240.00"), it("Service fee", "3.50"))
		add(owner, scope.Household, "receipt", d, "OVpay", "", it("Pay as you go", "3.20"))
	}
	// Headphones: order confirmation, shipping and invoice of one order; and printer ink twice.
	for _, d := range []string{"2026-06-01", "2026-06-02", "2026-06-05"} {
		add(owner, scope.Household, "order", d, "Beispiel Elektronik GmbH", "E-77", it("Kopfhörer Modell X200", "89.00"))
	}
	add(owner, scope.Household, "order", "2026-02-01", "Büro Beispiel", "V-1", it("Druckerpatrone Schwarz XL", "24.90"))
	add(owner, scope.Household, "order", "2026-09-01", "Büro Beispiel", "V-2", it("Druckerpatrone Schwarz XL", "26.90"))
	// A bakery's mail receipts twice in a week at the same price: two trips, not one purchase seen twice.
	for _, d := range []string{"2026-11-02", "2026-11-05"} {
		id := add(owner, scope.Household, "receipt", d, "Bäckerei Beispiel", "", it("Laugenbrezel", "0.95"))
		pay[id] = "groceries.bakery"
	}
	// The owner's private mail receipts: never the spouse's.
	for _, d := range []string{"2026-01-20", "2026-10-20"} {
		add(owner, scope.Private, "receipt", d, "Lidl", "", it("Schokolade Zartbitter", "1.29"))
	}
	svc := &Service{mail: fakeMail{ps: ps}, pay: pay, clock: clock.NewFake(day("2026-11-21"))}
	ctx := context.Background()

	l, err := svc.Products(ctx, owner, Filter{Months: 12, MinPurchases: 1})
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string][]Product{}
	for _, p := range l.Items {
		groups[p.Group] = append(groups[p.Group], p)
	}
	names := func(ps []Product) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Key)
		}
		slices.Sort(out)
		return out
	}
	if got := names(groups[GroupEveryday]); !slices.Equal(got, []string{"bananen", "butter", "kaffee crema", "laugenbrezel",
		"schokolade zartbitter", "weidemilch", "zahnpasta"}) {
		t.Errorf("everyday = %v", got)
	}
	if got := names(groups[GroupOther]); !slices.Equal(got, []string{"druckerpatrone schwarz xl", "kopfhoerer modell x200"}) {
		t.Errorf("other = %v", got)
	}
	for _, p := range groups[GroupOther] {
		if p.Key == "kopfhoerer modell x200" && p.Purchases != 1 {
			t.Errorf("one order counted %d times", p.Purchases)
		}
	}
	for _, p := range groups[GroupEveryday] {
		if p.Key == "laugenbrezel" && p.Purchases != 2 {
			t.Errorf("two bakery visits counted %d times", p.Purchases)
		}
	}
	// The everyday top by budget impact is groceries that got dearer: coffee, then butter.
	ev := groups[GroupEveryday]
	sort.SliceStable(ev, func(i, j int) bool { return absImpact(ev[i]).GreaterThan(absImpact(ev[j])) })
	if ev[0].Key != "kaffee crema" || ev[1].Key != "butter" {
		t.Errorf("everyday top = %s, %s", ev[0].Key, ev[1].Key)
	}
	// The summaries follow the groups: «Прочее» counts the ink (repeated), the everyday basket six
	// over the year (the pretzel, bought within one week, is no basket item but unchanged).
	if o := l.Other; o.Up != 1 || o.Down+o.Same != 0 || o.Inflation != nil {
		t.Errorf("other summary = %+v", o)
	}
	if e := l.Everyday; e.Up != 2 || e.Same != 5 || e.Basket != 6 || e.Inflation != nil {
		t.Errorf("everyday summary = %+v", e)
	}

	// The spouse: no private chocolate, no owner-only money in the summary.
	sl, err := svc.Products(ctx, spouse, Filter{Months: 12, MinPurchases: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range sl.Items {
		if p.Key == "schokolade zartbitter" {
			t.Errorf("spouse sees the owner's private receipt: %+v", p)
		}
		for _, o := range p.Observations {
			if o.Visibility == scope.Private {
				t.Errorf("spouse sees a private purchase: %+v", o)
			}
		}
	}
	if e := sl.Everyday; e.Up+e.Down+e.Same != 6 || e.Basket != 5 {
		t.Errorf("spouse everyday summary = %+v", e)
	}
}

func absImpact(p Product) decimal.Decimal {
	if p.Impact == nil {
		return decimal.Zero
	}
	return p.Impact.Abs()
}
