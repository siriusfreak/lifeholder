package subscriptions

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func pd(s string) *time.Time {
	t := d(s)
	return &t
}

func facts(name string, origin Origin, amount, next string) MergeFacts {
	return MergeFacts{Name: name, Merchant: name, Origin: origin, Amount: amt(amount), Cadence: Monthly, Next: pd(next),
		Last: pd(d(next).AddDate(0, -1, 0).Format(time.DateOnly))}
}

func withFirst(f MergeFacts, first string) MergeFacts {
	f.First = pd(first)
	return f
}

// Duplicate pairs (same amount, cadence, next charge within five days) merge; the
// coincidence Odysso Prime ↔ Apple at 7.49 does not, and one brand's products stay apart.
func TestMergeRule(t *testing.T) {
	for _, tc := range []struct {
		name   string
		a, b   MergeFacts
		unique bool
		want   bool
	}{
		{"openai", facts("OPENAI *CHATGPT SUBSCR", OriginBank, "59.50", "2026-12-14"),
			facts("OpenAI, LLC", OriginMail, "59.50", "2026-12-14"), true, true},
		{"youtube 13.49", facts("GOOGLE YOUTUBE SU · PayPal", OriginBank, "13.49", "2026-12-07"),
			facts("Google", OriginMail, "13.49", "2026-12-08"), false, true},
		{"disney 6.49", facts("DISNEY PLUS · PayPal", OriginBank, "6.49", "2026-12-12"),
			facts("Disney", OriginMail, "6.49", "2026-12-12"), false, true},
		{"dazn 24.49", facts("DAZN Limited · PayPal", OriginBank, "24.49", "2026-12-19"),
			facts("DAZN", OriginMail, "24.49", "2026-12-17"), false, true},
		{"google products stay apart", facts("GOOGLE YOUTUBE SU · PayPal", OriginBank, "6.49", "2026-12-12"),
			facts("Google", OriginMail, "13.49", "2026-12-12"), false, false},
		{"apple", facts("ITUNESAPPST APPLE · PayPal", OriginBank, "7.49", "2026-12-16"),
			facts("Apple", OriginMail, "7.49", "2026-12-16"), false, true},
		{"aws", facts("AWS EMEA", OriginBank, "3.57", "2026-12-06"),
			facts("Amazon Web Services", OriginMail, "3.57", "2026-12-07"), true, true},
		{"audible behind paypal", facts("Audible GmbH · PayPal", OriginBank, "10.99", "2026-12-22"),
			facts("Audible GmbH", OriginMail, "10.99", "2026-12-22"), true, true},
		{"bare paypal is nobody", facts("PayPal", OriginBank, "10.99", "2026-12-22"),
			facts("Audible GmbH", OriginMail, "10.99", "2026-12-22"), false, false},
		{"odysso is not apple", facts("Odysso Prime M", OriginBank, "7.49", "2026-12-16"),
			facts("Apple", OriginMail, "7.49", "2026-12-16"), false, false},
		{"odysso is not itunes", facts("Odysso Prime M", OriginBank, "7.49", "2026-12-16"),
			facts("ITUNESAPPST APPLE · PayPal", OriginBank, "7.49", "2026-12-16"), false, false},
		{"paypal route vs direct", withFirst(facts("NETFLIX · PayPal", OriginBank, "19.99", "2026-05-05"), "2025-11-05"),
			withFirst(facts("Netflix", OriginBank, "19.99", "2026-12-05"), "2026-05-05"), true, true},
		{"paypal route long before direct", withFirst(facts("NETFLIX · PayPal", OriginBank, "19.99", "2026-02-05"), "2025-11-05"),
			withFirst(facts("Netflix", OriginBank, "19.99", "2026-12-05"), "2026-07-05"), true, false},
		{"shared token, same amount and day", facts("Stadtwerke Muenchen Strom", OriginBank, "61.00", "2026-12-05"),
			facts("SWM Muenchen", OriginMail, "61.00", "2026-12-06"), false, true},
		{"shared token, other day", facts("Stadtwerke Muenchen Strom", OriginBank, "61.00", "2026-12-05"),
			facts("SWM Muenchen", OriginMail, "61.00", "2026-12-24"), false, false},
		// Another price is another subscription, even for the only two of a brand: a person merges
		// a price step by hand.
		{"the only two after a price step", facts("OPENAI *CHATGPT SUBSCR", OriginBank, "59.50", "2026-12-14"),
			facts("OpenAI, LLC", OriginMail, "45.00", "2026-12-16"), true, false},
		{"fx jitter within 2 %", facts("PATREON* MEMBERSHIP", OriginBank, "4.50", "2026-12-07"),
			facts("Patreon", OriginMail, "4.58", "2026-12-07"), true, true},
		// A Patreon shape: two creators at the bank, a yearly membership in mail.
		{"two patreon creators", facts("Patreon* Membership", OriginBank, "4.50", "2026-12-07"),
			facts("Patreon* Membership", OriginBank, "8.00", "2026-12-05"), true, false},
		{"patreon creators 3 % apart", facts("Patreon* Membership", OriginBank, "4.50", "2026-12-07"),
			facts("Patreon", OriginMail, "4.65", "2026-12-07"), true, false},
		{"apple apps", facts("APPLE.COM/BILL", OriginBank, "2.99", "2026-12-16"),
			facts("Apple", OriginMail, "7.49", "2026-12-16"), true, false},
		{"a price step with more of the brand", facts("OPENAI *CHATGPT SUBSCR", OriginBank, "59.50", "2026-12-14"),
			facts("OpenAI, LLC", OriginMail, "45.00", "2026-12-16"), false, false},
		{"a price step on other days", facts("OPENAI *CHATGPT SUBSCR", OriginBank, "59.50", "2026-12-14"),
			facts("OpenAI, LLC", OriginMail, "45.00", "2026-12-29"), true, false},
		{"amount within 1 %, debit a week after the invoice", facts("Netflix", OriginBank, "19.99", "2026-12-09"),
			facts("Netflix International B.V.", OriginMail, "20.15", "2026-12-16"), false, true},
		{"bare claude", facts("CLAUDE", OriginBank, "21.42", "2026-12-09"),
			facts("Anthropic, PBC", OriginMail, "21.42", "2026-12-09"), false, true},
		// Review findings: false merges on plausible household data.
		{"one brand, same amount, three weeks apart", facts("GOOGLE *Tinder", OriginBank, "9.99", "2026-12-05"),
			facts("Google", OriginMail, "9.99", "2026-12-24"), false, false},
		{"telekom mobile and landline", facts("Telekom Deutschland GmbH", OriginBank, "39.95", "2026-12-05"),
			facts("Deutsche Telekom AG", OriginMail, "44.95", "2026-12-24"), true, false},
		{"google one and youtube", facts("Google One", OriginBank, "9.99", "2026-12-07"),
			facts("YouTube", OriginMail, "12.99", "2026-12-07"), true, false},
		{"vodafone kabel and mobile", facts("Vodafone Kabel", OriginBank, "29.99", "2026-12-05"),
			facts("Vodafone", OriginMail, "34.99", "2026-12-05"), true, false},
		{"amazon prime and music", facts("Amazon Prime", OriginBank, "8.99", "2026-12-08"),
			facts("Amazon Music", OriginMail, "10.99", "2026-12-08"), true, false},
		{"spotify is not youtube", facts("Spotify Premium Family", OriginBank, "17.99", "2026-12-05"),
			facts("YouTube Premium Family", OriginMail, "17.99", "2026-12-05"), false, false},
		{"odysso prime is not amazon prime", facts("Odysso Prime M", OriginBank, "8.99", "2026-12-16"),
			facts("Amazon Prime Video", OriginMail, "8.99", "2026-12-16"), false, false},
		{"google cloud is not adobe", facts("Google Cloud", OriginBank, "11.99", "2026-12-05"),
			facts("Adobe Creative Cloud", OriginMail, "11.99", "2026-12-05"), false, false},
		{"netflix is not sky", facts("Netflix Standard", OriginBank, "19.99", "2026-12-05"),
			facts("Sky Standard", OriginMail, "19.99", "2026-12-05"), false, false},
		{"two gyms", facts("Fitness First Germany GmbH", OriginBank, "29.90", "2026-12-05"),
			facts("John Reed Fitness", OriginMail, "29.90", "2026-12-06"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeScore(tc.a, tc.b) > 0
			if got != tc.want || (mergeScore(tc.b, tc.a) > 0) != got {
				t.Fatalf("merge = %v, want %v", got, tc.want)
			}
		})
	}
	// An anonymous PayPal series and the receipts that name it: same amount, same days.
	pp := facts("PayPal", OriginBank, "10.99", "2026-12-22")
	for _, tc := range []struct {
		name string
		x    MergeFacts
		want bool
	}{
		{"audible receipts", facts("Audible GmbH", OriginMail, "10.99", "2026-12-22"), true},
		{"other days", facts("Audible GmbH", OriginMail, "10.99", "2026-12-27"), false},
		{"other amount", facts("Audible GmbH", OriginMail, "17.99", "2026-12-22"), false},
		{"a named bank series", facts("Odysso Prime M", OriginBank, "10.99", "2026-12-22"), false},
		{"another anonymous series", facts("Klarna", OriginMail, "10.99", "2026-12-22"), false},
	} {
		if got := processorMatch(pp, tc.x); got != tc.want {
			t.Errorf("processorMatch %s = %v, want %v", tc.name, got, tc.want)
		}
	}
	if processorMatch(facts("Audible GmbH · PayPal", OriginBank, "10.99", "2026-12-22"), facts("Audible GmbH", OriginMail, "10.99", "2026-12-22")) {
		t.Error("a named PayPal series is matched by its name, not as an anonymous one")
	}

	yearly := facts("Netflix", OriginMail, "19.99", "2026-12-09")
	yearly.Cadence = Yearly
	if mergeScore(facts("Netflix", OriginBank, "19.99", "2026-12-09"), yearly) != 0 {
		t.Error("cadences differ")
	}
	// The yearly mail Patreon never absorbs a monthly bank series, whatever the dates.
	mailYear := facts("Patreon", OriginMail, "52.80", "2027-07-31")
	mailYear.Cadence, mailYear.Last = Yearly, pd("2026-07-31")
	for _, bank := range []MergeFacts{facts("Patreon* Membership", OriginBank, "4.50", "2026-12-07"),
		facts("Patreon* Membership", OriginBank, "8.00", "2026-12-05"), facts("Patreon* Membership", OriginBank, "52.80", "2026-08-01")} {
		if sameSubscription(bank, mailYear) {
			t.Errorf("yearly mail Patreon ↔ monthly bank %s", bank.Amount)
		}
	}
	if !facts("Patreon* Membership", OriginBank, "4.50", "2026-12-07").platform() || !facts("PayPal", OriginBank, "5", "2026-12-07").platform() ||
		facts("Netflix", OriginBank, "19.99", "2026-12-09").platform() {
		t.Error("platforms")
	}
}

// Merges an earlier rule made that today's rule does not are undone; a merged pair one side of
// which stopped stays merged.
func TestStaleMerge(t *testing.T) {
	mk := func(origin Origin, amount string, cad Cadence, first, last string) Subscription {
		x := Subscription{ID: uuid.New(), Origin: origin, Amount: amt(amount), Cadence: cad, FirstCharge: pd(first), LastCharge: pd(last)}
		return x
	}
	for _, tc := range []struct {
		name      string
		surv, abs Subscription
		want      bool
	}{
		{"two creators charged side by side", mk(OriginBank, "8.00", Monthly, "2026-03-01", "2026-11-01"),
			mk(OriginBank, "8.00", Monthly, "2026-03-03", "2026-11-03"), true},
		{"monthly bank, yearly mail", mk(OriginBank, "4.50", Monthly, "2026-03-03", "2026-11-03"),
			mk(OriginMail, "52.80", Yearly, "2025-07-31", "2026-07-31"), true},
		{"two prices, both charged", mk(OriginBank, "8.00", Monthly, "2026-03-01", "2026-11-01"),
			mk(OriginMail, "4.50", Monthly, "2026-03-03", "2026-11-03"), true},
		{"same price", mk(OriginBank, "59.50", Monthly, "2026-01-10", "2026-11-10"),
			mk(OriginMail, "59.50", Monthly, "2026-01-10", "2026-11-10"), false},
		{"receipts stopped before a price rise", mk(OriginBank, "69.00", Monthly, "2026-01-10", "2026-11-10"),
			mk(OriginMail, "59.50", Monthly, "2026-01-10", "2026-06-10"), false},
		{"payment route changed", mk(OriginBank, "19.99", Monthly, "2026-05-05", "2026-11-05"),
			mk(OriginBank, "19.99", Monthly, "2025-11-05", "2026-04-05"), false},
		{"amount set by hand on the kept one (net)", manualAmount(mk(OriginBank, "50.00", Monthly, "2026-01-10", "2026-11-10")),
			mk(OriginMail, "59.50", Monthly, "2026-01-10", "2026-11-10"), false},
		{"cadence set by hand on the kept one", manualCadence(mk(OriginBank, "59.50", Yearly, "2026-01-10", "2026-11-10")),
			mk(OriginMail, "59.50", Monthly, "2026-01-10", "2026-11-10"), false},
		{"cadence by hand, but two bank series side by side", manualCadence(mk(OriginBank, "8.00", Yearly, "2026-03-01", "2026-11-01")),
			mk(OriginBank, "8.00", Monthly, "2026-03-03", "2026-11-03"), true},
	} {
		if got := staleMerge(tc.surv, tc.abs); got != tc.want {
			t.Errorf("%s: stale = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func manualAmount(x Subscription) Subscription  { x.AmountMan = true; return x }
func manualCadence(x Subscription) Subscription { x.CadenceMan = true; return x }

func sub(origin Origin, status Status, vis scope.Visibility, last string) Subscription {
	x := Subscription{ID: uuid.New(), OwnerID: uuid.New(), Origin: origin, Status: status, Visibility: vis,
		CreatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	if last != "" {
		x.LastCharge = pd(last)
		x.FirstCharge = pd(d(last).AddDate(0, -5, 0).Format(time.DateOnly))
	}
	return x
}

func TestMergeSemantics(t *testing.T) {
	bank := sub(OriginBank, StatusSuggested, scope.Household, "2026-11-10")
	mail := sub(OriginMail, StatusActive, scope.Private, "2026-11-10")
	if s, a := chooseSurvivor(mail, bank); s.ID != bank.ID || a.ID != mail.ID {
		t.Error("the bank subscription keeps the charges")
	}
	direct := sub(OriginBank, StatusSuggested, scope.Private, "2026-11-05")
	viaPP := sub(OriginBank, StatusActive, scope.Private, "2026-04-05")
	if s, _ := chooseSurvivor(viaPP, direct); s.ID != direct.ID {
		t.Error("between two bank routes the current one stays")
	}
	for _, tc := range []struct{ surv, abs, want Status }{
		{StatusSuggested, StatusActive, StatusActive},
		{StatusActive, StatusSuggested, StatusActive},
		{StatusSuggested, StatusSuggested, StatusSuggested},
		{StatusSuggested, StatusCancelled, StatusSuggested},
		{StatusSuggested, StatusIgnored, StatusSuggested},
		{StatusCancelled, StatusActive, StatusCancelled}, // never revived
		{StatusIgnored, StatusActive, StatusIgnored},
	} {
		if got := mergedStatus(tc.surv, tc.abs); got != tc.want {
			t.Errorf("mergedStatus(%s, %s) = %s, want %s", tc.surv, tc.abs, got, tc.want)
		}
	}

	// User edits move over unless that reveals a private subscription to the household.
	mail.NameManual, mail.Name, mail.AmountMan, mail.TaxKind, mail.Notes = true, "Claude", true, TaxWerbungskosten, "work"
	mail.Terms = Terms{NoticeValue: 1, NoticeUnit: NoticeMonths}
	mail.OwnerID = bank.OwnerID
	if c := mergeCopies(bank, mail); len(c) != 2 || c[0] != "amount" || c[1] != "tax" {
		t.Errorf("into a shared subscription only the amount and the tax mark, never name, terms or notes: %v", c)
	}
	// A private bank subscription follows its account and may become shared on the next run: the
	// private mail's name, terms and notes do not move into it either.
	privBank := bank
	privBank.Visibility = scope.Private
	if c := mergeCopies(privBank, mail); len(c) != 2 || c[0] != "amount" || c[1] != "tax" {
		t.Errorf("copies into a private bank one: %v", c)
	}
	privManual := sub(OriginManual, StatusSuggested, scope.Private, "")
	privManual.OwnerID = mail.OwnerID
	if c := mergeCopies(privManual, mail); len(c) != 5 {
		t.Errorf("copies into a private manual one: %v", c)
	}
	privManual.NameManual = true
	if c := mergeCopies(privManual, mail); len(c) != 4 || c[0] != "amount" {
		t.Errorf("the survivor's own edit wins: %v", c)
	}
	spouses := bank
	spouses.OwnerID = uuid.New()
	if c := mergeCopies(spouses, mail); len(c) != 1 || c[0] != "amount" {
		t.Errorf("the tax mark never moves to another member's subscription: %v", c)
	}

	me := uuid.New()
	mail.OwnerID, bank.OwnerID = me, uuid.New()
	if autoMergeBlocked(me, bank, mail) == "" {
		t.Error("my mail subscription hidden in the spouse's bank subscription (two accounts of one service)")
	}
	bank.OwnerID = me
	if autoMergeBlocked(uuid.New(), bank, mail) == "" {
		t.Error("only the owner's run absorbs a subscription")
	}
	shared := mail
	shared.Visibility = scope.Household
	if autoMergeBlocked(me, privBank, shared) == "" {
		t.Error("a shared subscription hidden inside a private one")
	}
	mail.KeptApart = []uuid.UUID{bank.ID}
	if autoMergeBlocked(me, bank, mail) == "" {
		t.Error("a split pair merged again")
	}
	mail.KeptApart = nil
	stopped := bank
	stopped.Status = StatusCancelled
	if autoMergeBlocked(me, stopped, mail) == "" {
		t.Error("a running subscription buried under a cancelled one")
	}
	a, b := sub(OriginBank, StatusSuggested, scope.Private, "2026-11-05"), sub(OriginBank, StatusSuggested, scope.Private, "2026-11-07")
	a.OwnerID, b.OwnerID = me, me
	if autoMergeBlocked(me, a, b) == "" {
		t.Error("two bank series charged side by side are two contracts")
	}
	direct.OwnerID, viaPP.OwnerID = me, me
	if why := autoMergeBlocked(me, direct, viaPP); why != "" {
		t.Errorf("a changed payment route: %s", why)
	}
}
