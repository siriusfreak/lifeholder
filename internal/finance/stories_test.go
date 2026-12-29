package finance

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// storyWorld builds stories inputs: bookings by label.
type storyWorld struct {
	me     uuid.UUID
	txs    []storyTx
	byName map[string]uuid.UUID
	labels map[uuid.UUID]string
}

func newStoryWorld() *storyWorld {
	return &storyWorld{me: uuid.New(), byName: map[string]uuid.UUID{}, labels: map[uuid.UUID]string{}}
}

const (
	colleagueIBAN = "DE11370400440011223344"
	landlordIBAN  = "DE89370400440532013000"
	friendIBAN    = "DE12500105170648489890"
	employerIBAN  = "DE44500105175407324931"
)

// card adds a card payment (or a merchant's credit) of merchant, categorised cat.
func (w *storyWorld) card(label, date, amount, merchant, cat string) {
	m, _ := normalizeMerchant(merchant, "")
	w.add(label, storyTx{Date: day(date), Amount: decimal.RequireFromString(amount), Counterparty: merchant,
		Display: merchant, Merchant: m.Name, MerchantKey: m.Key, Category: cat, BankCode: "CARD_TRANSACTION"})
}

// sepa adds a SEPA transfer with a counterparty name (maybe empty), IBAN and purpose.
func (w *storyWorld) sepa(label, date, amount, name, iban, purpose, cat string) {
	m, _ := normalizeMerchant(name, purpose)
	code := "INCOMING_TRANSACTION"
	if decimal.RequireFromString(amount).Sign() < 0 {
		code = "OUTGOING_TRANSACTION"
	}
	w.add(label, storyTx{Date: day(date), Amount: decimal.RequireFromString(amount), Counterparty: name, Purpose: purpose,
		IBAN: NormalizeIBAN(iban), Merchant: m.Name, MerchantKey: m.Key, Category: cat, BankCode: code})
}

func (w *storyWorld) add(label string, t storyTx) {
	t.ID, t.OwnerID, t.Currency, t.AccountName, t.Shared = uuid.New(), w.me, "EUR", "Sparkasse", true
	w.txs = append(w.txs, t)
	w.byName[label] = t.ID
	w.labels[t.ID] = label
}

func (w *storyWorld) links(fixed ...storyLink) (map[string]string, map[string]string) {
	auto, sugg := findStoryLinks(storyInput{Txs: w.txs, Fixed: fixed, Rejected: map[pairKey]bool{}})
	name := func(ls []storyLink) map[string]string {
		out := map[string]string{}
		for _, l := range ls {
			out[w.labels[l.From]+"→"+w.labels[l.To]] = l.Role
		}
		return out
	}
	return name(auto), name(sugg)
}

func (w *storyWorld) story(label string, links []storyLink, marks []storyMark, today string) Story {
	txs := map[uuid.UUID]storyTx{}
	for _, t := range w.txs {
		txs[t.ID] = t
	}
	var alone []uuid.UUID
	for _, m := range marks {
		alone = append(alone, m.TxID)
	}
	for _, g := range storyComponents(links, alone, txs) {
		if slices.Contains(g, w.byName[label]) {
			return deriveStory(g, links, marks, txs, map[string]string{}, w.me, day(today))
		}
	}
	return Story{}
}

func sameLinks(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

// ticketChain is a typical chain: concert tickets bought, sold on to a colleague, the event
// cancelled, the money sent back to the colleague; the organiser's refund still to come.
func ticketChain(w *storyWorld) {
	w.card("tickets", "2026-09-14", "-58.40", "WWW.LINDENHOFBUEHNE-T", "leisure.culture")
	w.sepa("resale", "2026-09-15", "58.40", "", colleagueIBAN, "Konzert am Lindenhof", "income.refunds")
	w.sepa("back", "2026-09-17", "-58.40", "", colleagueIBAN, "", "")
}

func TestFindStoryLinks(t *testing.T) {
	tests := []struct {
		name    string
		build   func(w *storyWorld)
		auto    map[string]string
		suggest map[string]string
	}{
		{"ticket chain, refund pending", ticketChain,
			map[string]string{"tickets→resale": RoleReimbursedBy, "back→resale": RoleReturnedTo}, nil},
		{"ticket chain, the organiser refunds", func(w *storyWorld) {
			ticketChain(w)
			w.sepa("refund", "2026-09-26", "58.40", "Lindenhofbuehne Events GmbH", "DE75512108001245126199",
				"Erstattung Konzert abgesagt", "income.refunds")
		}, map[string]string{"tickets→resale": RoleReimbursedBy, "back→resale": RoleReturnedTo,
			"refund→tickets": RoleRefundOf}, nil},
		{"ticket chain, refund on the card", func(w *storyWorld) {
			ticketChain(w)
			w.card("refund", "2026-09-30", "58.40", "WWW.LINDENHOFBUEHNE-T", "income.refunds")
		}, map[string]string{"tickets→resale": RoleReimbursedBy, "back→resale": RoleReturnedTo,
			"refund→tickets": RoleRefundOf}, nil},
		{"split bill 1/2", func(w *storyWorld) {
			w.card("dinner", "2026-11-05", "-76.60", "Osteria Beispiel", "dining.restaurant")
			w.sepa("half", "2026-11-06", "38.30", "Anna Schmidt", colleagueIBAN, "Essen Osteria Beispiel", "")
		}, map[string]string{"dinner→half": RoleReimbursedBy}, nil},
		{"split bill 1/3", func(w *storyWorld) {
			w.card("pizza", "2026-11-05", "-90.00", "Pizzeria Da Mario", "dining.restaurant")
			w.sepa("p1", "2026-11-05", "30.00", "Anna Schmidt", colleagueIBAN, "Pizza Freitag", "")
			w.sepa("p2", "2026-11-08", "30.00", "Tom Becker", friendIBAN, "pizza", "")
		}, map[string]string{"pizza→p1": RoleReimbursedBy, "pizza→p2": RoleReimbursedBy}, nil},
		{"partial refunds add up to the purchase", func(w *storyWorld) {
			w.card("order", "2026-10-01", "-120.00", "Zalando SE", "shopping.clothing")
			w.sepa("r1", "2026-10-12", "45.00", "Zalando SE", "DE86210700200123456789", "Rueckerstattung 1", "")
			w.sepa("r2", "2026-10-20", "75.00", "Zalando SE", "DE86210700200123456789", "Rueckerstattung 2", "")
			w.sepa("r3", "2026-10-25", "10.00", "Zalando SE", "DE86210700200123456789", "Gutschrift", "")
		}, map[string]string{"r1→order": RoleRefundOf, "r2→order": RoleRefundOf}, nil},
		{"amazon return", func(w *storyWorld) {
			w.card("buy", "2026-09-03", "-49.99", "AMAZON PAYMENTS EUROPE S.C.A.", "shopping.online")
			w.card("other", "2026-09-10", "-12.49", "AMAZON PAYMENTS EUROPE S.C.A.", "shopping.online")
			w.card("return", "2026-09-21", "49.99", "AMAZON PAYMENTS EUROPE S.C.A.", "shopping.online")
		}, map[string]string{"return→buy": RoleRefundOf}, nil},
		{"loan and repayment", func(w *storyWorld) {
			w.sepa("lend", "2026-08-01", "-200.00", "Tom Becker", friendIBAN, "Leihe", "")
			w.sepa("repay", "2026-08-20", "200.00", "Tom Becker", friendIBAN, "zurueck, danke", "")
		}, map[string]string{"repay→lend": RoleReturnedTo}, nil},
		{"late repayment is only offered", func(w *storyWorld) {
			w.sepa("lend", "2026-06-01", "-200.00", "Tom Becker", friendIBAN, "", "")
			w.sepa("repay", "2026-08-10", "200.00", "Tom Becker", friendIBAN, "", "")
		}, nil, map[string]string{"repay→lend": RoleReturnedTo}},
		{"rent to the same IBAN monthly is no reversal", func(w *storyWorld) {
			for i, d := range []string{"2026-07-01", "2026-08-01", "2026-09-01", "2026-10-01"} {
				w.sepa("rent"+string(rune('0'+i)), d, "-850.00", "Hans Vermieter", landlordIBAN, "Miete", "housing.rent")
			}
			w.sepa("back", "2026-10-05", "850.00", "Hans Vermieter", landlordIBAN, "Miete zurueck", "")
		}, nil, nil},
		{"salary is never a reimbursement", func(w *storyWorld) {
			w.card("tv", "2026-11-25", "-2400.00", "MediaMarkt", "shopping.electronics")
			w.sepa("salary", "2026-11-27", "2400.00", "ACME Software GmbH", employerIBAN, "Gehalt November", "income.salary")
		}, nil, nil},
		{"equal amount without a word is only offered", func(w *storyWorld) {
			w.card("shoes", "2026-11-02", "-59.90", "Snipes", "shopping.clothing")
			w.sepa("in", "2026-11-04", "59.90", "Mila K", friendIBAN, "", "")
		}, nil, map[string]string{"shoes→in": RoleReimbursedBy}},
		{"two equal purchases tie", func(w *storyWorld) {
			w.card("k1", "2026-11-02", "-40.00", "Kino am Markt", "leisure.culture")
			w.card("k2", "2026-11-03", "-40.00", "Kino Beispiel", "leisure.culture")
			w.sepa("in", "2026-11-04", "40.00", "Mila K", friendIBAN, "Kino", "")
		}, nil, map[string]string{"k1→in": RoleReimbursedBy, "k2→in": RoleReimbursedBy}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newStoryWorld()
			tt.build(w)
			auto, sugg := w.links()
			sameLinks(t, "auto", auto, tt.auto)
			sameLinks(t, "suggest", sugg, tt.suggest)
		})
	}
}

func TestFindStoryLinksKeepsFixedAndRejections(t *testing.T) {
	w := newStoryWorld()
	ticketChain(w)
	// The owner said the resale is not about the tickets.
	rej := map[pairKey]bool{keyOf(w.byName["tickets"], w.byName["resale"]): true}
	auto, _ := findStoryLinks(storyInput{Txs: w.txs, Rejected: rej})
	if len(auto) != 1 || auto[0].Role != RoleReturnedTo {
		t.Fatalf("auto = %+v, want only the return", auto)
	}
	// A manual same_story link stays and the matcher adds nothing twice.
	fixed := storyLink{From: w.byName["tickets"], To: w.byName["resale"], Role: RoleReimbursedBy, Manual: true}
	got, _ := w.links(fixed)
	sameLinks(t, "auto", got, map[string]string{"back→resale": RoleReturnedTo})
}

func storyLinksOf(w *storyWorld) []storyLink {
	auto, _ := findStoryLinks(storyInput{Txs: w.txs, Rejected: map[pairKey]bool{}})
	return auto
}

func TestDeriveStory(t *testing.T) {
	w := newStoryWorld()
	ticketChain(w)
	links := storyLinksOf(w)
	st := w.story("back", links, nil, "2026-09-18")
	if st.Status != StoryOpen || st.Anchor != w.byName["tickets"] || st.ID != st.Anchor {
		t.Fatalf("story = %+v", st)
	}
	money(t, st.Net, "-58.40")
	if len(st.Members) != 3 || st.Members[0].Role != MemberPurchase || st.Members[1].Role != MemberReimbursement ||
		st.Members[2].Role != MemberReturn {
		t.Fatalf("members = %+v", st.Members)
	}
	if st.Members[1].Name != "…3344" || st.Members[1].Person != "…3344" {
		t.Fatalf("person = %+v", st.Members[1])
	}
	if len(st.Expectations) != 1 || st.Expectations[0].Kind != ExpectRefund || st.Expectations[0].Overdue ||
		st.Expectations[0].Counterparty != "WWW.LINDENHOFBUEHNE-T" {
		t.Fatalf("expectations = %+v", st.Expectations)
	}
	money(t, st.Expectations[0].Amount, "58.40")
	// Two weeks later the refund is overdue: a to-do is due.
	if st := w.story("back", links, nil, "2026-10-02"); !st.Expectations[0].Overdue {
		t.Fatalf("not overdue: %+v", st.Expectations)
	}
	// The refund arrives: closed, net zero.
	w.sepa("refund", "2026-10-03", "58.40", "Lindenhofbuehne Events GmbH", "DE75512108001245126199", "Erstattung", "")
	links = storyLinksOf(w)
	st = w.story("refund", links, nil, "2026-10-03")
	if st.Status != StoryClosed || len(st.Expectations) != 0 || len(st.Members) != 4 {
		t.Fatalf("after refund: %+v", st)
	}
	money(t, st.Net, "0")

	// Named colleague.
	txs := map[uuid.UUID]storyTx{}
	for _, x := range w.txs {
		txs[x.ID] = x
	}
	g := storyComponents(links, nil, txs)[0]
	named := deriveStory(g, links, nil, txs, map[string]string{NormalizeIBAN(colleagueIBAN): "коллега Аня"}, w.me, day("2026-10-03"))
	for _, m := range named.Members {
		if m.Person != "" && (m.Name != "коллега Аня" || !m.PersonNamed) {
			t.Fatalf("named = %+v", m)
		}
	}
}

func TestDeriveStoryMarksAndShares(t *testing.T) {
	w := newStoryWorld()
	w.card("pizza", "2026-11-05", "-90.00", "Pizzeria Da Mario", "dining.restaurant")
	w.sepa("p1", "2026-11-05", "30.00", "Anna Schmidt", colleagueIBAN, "Pizza Freitag", "")
	links := storyLinksOf(w)
	st := w.story("pizza", links, nil, "2026-11-10")
	if st.Status != StoryOpen || len(st.Expectations) != 1 || st.Expectations[0].Kind != ExpectShare {
		t.Fatalf("share: %+v", st)
	}
	money(t, st.Expectations[0].Amount, "30")
	// Closed by hand: nothing is expected any more.
	closed := w.story("pizza", links, []storyMark{{TxID: w.byName["pizza"], Kind: markClosed, Created: day("2026-11-10")}}, "2026-11-10")
	if closed.Status != StoryClosed || !closed.ClosedByHand {
		t.Fatalf("closed: %+v", closed)
	}

	// Half a bill reimbursed: closed (own share).
	w2 := newStoryWorld()
	w2.card("dinner", "2026-11-05", "-76.60", "Osteria Beispiel", "dining.restaurant")
	w2.sepa("half", "2026-11-06", "38.30", "Anna Schmidt", colleagueIBAN, "Essen Osteria Beispiel", "")
	if st := w2.story("dinner", storyLinksOf(w2), nil, "2026-11-10"); st.Status != StoryClosed {
		t.Fatalf("half: %+v", st)
	}

	// A purchase alone, marked «коллега должен мне 20» then paid.
	w3 := newStoryWorld()
	w3.card("cake", "2026-11-01", "-40.00", "Konditorei Buchwald", "groceries.bakery")
	marks := []storyMark{{TxID: w3.byName["cake"], Kind: markOwed, Amount: decimal.RequireFromString("20"), Counterparty: "Аня",
		Created: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}}
	st = w3.story("cake", nil, marks, "2026-11-02")
	if st.Status != StoryOpen || len(st.Expectations) != 1 || st.Expectations[0].Kind != ExpectOwed {
		t.Fatalf("owed: %+v", st)
	}
	w3.sepa("pay", "2026-11-03", "20.00", "Anna Schmidt", colleagueIBAN, "Kuchen", "")
	link := storyLink{From: w3.byName["cake"], To: w3.byName["pay"], Role: RoleReimbursedBy, Manual: true}
	if st := w3.story("cake", []storyLink{link}, marks, "2026-11-04"); st.Status != StoryClosed {
		t.Fatalf("owed paid: %+v", st)
	}

	// A manual «wait for a refund» on a purchase alone.
	marks = []storyMark{{TxID: w3.byName["cake"], Kind: markExpectRefund, Created: day("2026-11-02")}}
	st = w3.story("cake", nil, marks, "2026-11-30")
	if st.Status != StoryOpen || st.Expectations[0].Kind != ExpectRefund || !st.Expectations[0].Overdue || !st.Expectations[0].Manual {
		t.Fatalf("expect refund: %+v", st)
	}
	money(t, st.Expectations[0].Amount, "40")
}

func TestStoryWords(t *testing.T) {
	if !wordsMeet(storyWords("Konzert am Lindenhof"), storyWords("WWW.LINDENHOFBUEHNE-T")) {
		t.Fatal("lindenhof ↔ lindenhofbuehne")
	}
	if wordsMeet(storyWords("Konzertabend"), storyWords("Konzerthaus")) {
		t.Fatal("konzertabend ↔ konzerthaus")
	}
	p2p := storyTx{IBAN: NormalizeIBAN(colleagueIBAN), Amount: decimal.NewFromInt(5)}
	if !p2p.isP2P() {
		t.Fatal("nameless transfer with an IBAN is a person")
	}
	for _, n := range []string{"Hausverwaltung Müller GmbH", "Techniker Krankenkasse", "PayPal Europe S.a.r.l."} {
		if x := (storyTx{IBAN: p2p.IBAN, Counterparty: n}); x.isP2P() {
			t.Fatalf("%s is no person", n)
		}
	}
}
