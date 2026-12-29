package subscriptions

import (
	"testing"

	"github.com/google/uuid"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestProductOf(t *testing.T) {
	item := func(desc ...string) []mailport.PayableItem {
		out := make([]mailport.PayableItem, len(desc))
		for i, d := range desc {
			out[i] = mailport.PayableItem{Desc: d}
		}
		return out
	}
	for _, tc := range []struct {
		name     string
		p        mailport.Payable
		merchant string
		want     string
	}{
		{"patreon item", mailport.Payable{Items: item("Lernkanal – Supporter")}, "Patreon", "Lernkanal"},
		{"plan word first", mailport.Payable{Items: item("Annual membership – Beispielpodcast")}, "Patreon", "Beispielpodcast"},
		{"membership to", mailport.Payable{Items: item("Membership to Philosophy Tube")}, "Patreon", "Philosophy Tube"},
		{"plan word only", mailport.Payable{Items: item("Membership", "VAT")}, "Patreon", ""},
		{"the platform itself", mailport.Payable{Items: item("Patreon")}, "Patreon, Inc.", ""},
		{"apple apps", mailport.Payable{Items: item("Disney+ – Monthly", "iCloud+ 50 GB", "Tax")}, "Apple", "Disney+ + iCloud+ 50 GB"},
		{"apple services", mailport.Payable{Items: item("Apple Services")}, "Apple", ""},
		{"google play", mailport.Payable{Items: item("YouTube Premium (YouTube)")}, "Google", "YouTube Premium"},
		{"private subject", mailport.Payable{Visibility: scope.Private, EmailSubject: "Your membership to Lernkanal's Patreon"},
			"Patreon", "Lernkanal"},
		{"german subject", mailport.Payable{Visibility: scope.Private, EmailSubject: "Du unterstützt jetzt Beispielpodcast auf Patreon!"},
			"Patreon", "Beispielpodcast"},
		{"a shared receipt's email subject stays private", mailport.Payable{Visibility: scope.Household,
			EmailSubject: "Your membership to Lernkanal"}, "Patreon", ""},
		{"subject without a product", mailport.Payable{Visibility: scope.Private, EmailSubject: "Your receipt from Apple"}, "Apple", ""},
		// Review regressions: tax, fees, totals and tiers are no creator.
		{"tax and fees beside the creator", mailport.Payable{Items: item("Lernkanal", "Sales Tax", "Processing fee",
			"Patreon Platform Fee", "Subtotal")}, "Patreon", "Lernkanal"},
		{"german totals", mailport.Payable{Items: item("Steuer", "Zwischensumme", "Gesamtbetrag")}, "Patreon", ""},
		{"tier lines", mailport.Payable{Items: item("Supporter", "€5 tier", "Monthly membership: Tier 2")}, "Patreon", ""},
		{"subject about the platform", mailport.Payable{Visibility: scope.Private,
			EmailSubject: "Your subscription to Patreon has renewed"}, "Patreon", ""},
		{"subject about nobody", mailport.Payable{Visibility: scope.Private, EmailSubject: "Supporting creators you love"},
			"Patreon", ""},
		{"subject: joined X's membership", mailport.Payable{Visibility: scope.Private,
			EmailSubject: "You've joined Lernkanal's membership"}, "Patreon", "Lernkanal"},
	} {
		if got := productOf(tc.p, tc.merchant); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLabelSubs(t *testing.T) {
	mk := func(name string, amount string, cad Cadence, next string) Subscription {
		return Subscription{ID: uuid.New(), Name: name, Merchant: name, Amount: amt(amount), Currency: "EUR", Cadence: cad,
			NextCharge: pd(next)}
	}
	small := mk("Patreon* Membership", "4.50", Monthly, "2026-12-06")
	large := mk("Patreon* Membership", "8.00", Monthly, "2026-12-09")
	yearly := mk("Patreon", "52.80", Yearly, "2027-06-28")
	yearly.Product = "Beispielpodcast"
	renamed := mk("Patreon* Membership", "3.00", Monthly, "2026-12-10")
	renamed.Name, renamed.NameManual = "Мой любимый подкаст", true
	netflix := mk("Netflix", "19.99", Monthly, "2026-12-05")
	paypal := mk("PayPal", "10.99", Monthly, "2026-12-22")
	paypal.ViaMerchant = "Audible GmbH"
	subs := []Subscription{small, large, yearly, renamed, netflix, paypal}
	labelSubs(subs, "ru", false)
	want := []string{"Patreon · 4,50 € в месяц", "Patreon · 8,00 € в месяц", "Patreon · Beispielpodcast", "Мой любимый подкаст",
		"Netflix", "Audible GmbH · PayPal"}
	for i, w := range want {
		if subs[i].Display != w {
			t.Errorf("%d: %q, want %q", i, subs[i].Display, w)
		}
	}
	labelSubs(subs, "en", true)
	want = []string{"Patreon · €4.50 a month", "Patreon · €8.00 a month", "Patreon · €52.80 a year", "Мой любимый подкаст",
		"Netflix", "PayPal"}
	for i, w := range want {
		if subs[i].Display != w {
			t.Errorf("neutral %d: %q, want %q", i, subs[i].Display, w)
		}
	}
	// Two creators at one price and cadence: the day of the month tells them apart.
	a, b := mk("Patreon* Membership", "5.00", Monthly, "2026-12-01"), mk("Patreon* Membership", "5.00", Monthly, "2026-12-15")
	twins := []Subscription{a, b}
	labelSubs(twins, "ru", false)
	if twins[0].Display != "Patreon · 5,00 € в месяц · 1-го числа" || twins[1].Display != "Patreon · 5,00 € в месяц · 15-го числа" {
		t.Errorf("twins %q / %q", twins[0].Display, twins[1].Display)
	}
	// Two creators at one price on one day: the month of the first charge, then a number.
	c, e := mk("Patreon* Membership", "4.50", Monthly, "2026-12-06"), mk("Patreon* Membership", "4.50", Monthly, "2026-12-06")
	c.FirstCharge, e.FirstCharge = pd("2026-03-06"), pd("2026-05-06")
	sameDay := []Subscription{e, c}
	labelSubs(sameDay, "ru", false)
	if sameDay[0].Display != "Patreon · 4,50 € в месяц · 6-го числа · с 05.2026" ||
		sameDay[1].Display != "Patreon · 4,50 € в месяц · 6-го числа · с 03.2026" {
		t.Errorf("same day %q / %q", sameDay[0].Display, sameDay[1].Display)
	}
	e.FirstCharge = c.FirstCharge
	sameDay = []Subscription{e, c}
	labelSubs(sameDay, "ru", true)
	if sameDay[0].Display == sameDay[1].Display {
		t.Errorf("same start: %q twice", sameDay[0].Display)
	}
	// Two rows of one product (a stopped monthly and a yearly Lernkanal) are told apart by price.
	m, y := mk("Patreon* Membership", "4.50", Monthly, "2026-06-06"), mk("Patreon", "52.80", Yearly, "2027-06-28")
	m.Product, y.Product = "Lernkanal", "Lernkanal"
	prod := []Subscription{m, y}
	labelSubs(prod, "ru", false)
	if prod[0].Display != "Patreon · Lernkanal · 4,50 € в месяц" || prod[1].Display != "Patreon · Lernkanal · 52,80 € в год" {
		t.Errorf("one product twice %q / %q", prod[0].Display, prod[1].Display)
	}
	// A person's own name is never changed, even when it is another row's name.
	r1 := mk("Patreon* Membership", "4.50", Monthly, "2026-12-06")
	r1.Name, r1.NameManual = "Patreon · 8,00 € в месяц", true
	r2 := mk("Patreon* Membership", "8.00", Monthly, "2026-12-09")
	both := []Subscription{r1, r2}
	labelSubs(both, "ru", false)
	if both[0].Display != "Patreon · 8,00 € в месяц" || both[1].Display == both[0].Display {
		t.Errorf("manual name %q / %q", both[0].Display, both[1].Display)
	}

	// One subscription of a platform keeps its bank name.
	one := []Subscription{mk("Patreon* Membership", "4.50", Monthly, "2026-12-03")}
	labelSubs(one, "ru", false)
	if one[0].Display != "Patreon* Membership" {
		t.Errorf("single %q", one[0].Display)
	}
}
