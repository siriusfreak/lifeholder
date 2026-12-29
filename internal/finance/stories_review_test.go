package finance

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Colleagues taking turns to pay for concerts: the share sent for the next concert is no reversal
// of the colleague's earlier share, and nothing says the first concert was cancelled.
func TestStoriesTurnTakingIsNoCancellation(t *testing.T) {
	w := newStoryWorld()
	w.card("tickets", "2026-10-01", "-80.00", "EVENTIM", "leisure.culture")
	w.sepa("share", "2026-10-03", "40.00", "", colleagueIBAN, "Konzert", "")
	w.sepa("next", "2026-10-20", "-40.00", "", colleagueIBAN, "Konzert", "")
	auto, sugg := w.links()
	sameLinks(t, "auto", auto, map[string]string{"tickets→share": RoleReimbursedBy})
	sameLinks(t, "suggest", sugg, map[string]string{"next→share": RoleReturnedTo})
	st := w.story("tickets", storyLinksOf(w), nil, "2026-11-30")
	if st.Status != StoryClosed || len(st.Expectations) != 0 {
		t.Fatalf("story = %+v", st)
	}
	// A return the purpose names is still made at once, and then a cancellation is derived.
	w2 := newStoryWorld()
	w2.card("tickets", "2026-10-01", "-80.00", "EVENTIM", "leisure.culture")
	w2.sepa("share", "2026-10-03", "40.00", "", colleagueIBAN, "Konzert", "")
	w2.sepa("back", "2026-10-20", "-40.00", "", colleagueIBAN, "Konzert abgesagt, Geld zurück", "")
	auto, _ = w2.links()
	sameLinks(t, "auto with a word", auto, map[string]string{"tickets→share": RoleReimbursedBy, "back→share": RoleReturnedTo})
	// An automatic return below 0.8 (made before this rule) derives no cancellation.
	weak := []storyLink{{From: w.byName["tickets"], To: w.byName["share"], Role: RoleReimbursedBy, Confidence: 0.9},
		{From: w.byName["next"], To: w.byName["share"], Role: RoleReturnedTo, Confidence: 0.75}}
	if st := w.story("tickets", weak, nil, "2026-11-30"); len(st.Expectations) != 0 {
		t.Fatalf("weak return = %+v", st.Expectations)
	}
}

// A shared generic word (a payment provider, «Deutsche») makes no refund.
func TestStoriesGenericWordsMakeNoRefund(t *testing.T) {
	w := newStoryWorld()
	w.card("bahn", "2026-11-01", "-89.90", "DEUTSCHE BAHN", "mobility.rail")
	w.sepa("telekom", "2026-11-10", "19.99", "Deutsche Telekom AG", "DE12100100100123456789", "Gutschrift Rechnung", "")
	w.card("pp", "2026-11-02", "-60.00", "PayPal *Zalando", "shopping.clothes")
	w.sepa("payout", "2026-11-12", "15.00", "PayPal Europe S.a.r.l.", "DE88100700000123456789", "PayPal Auszahlung", "")
	auto, sugg := w.links()
	sameLinks(t, "auto", auto, nil)
	sameLinks(t, "suggest", sugg, nil)

	// «Gutschrift» says a refund (a stop word otherwise).
	w2 := newStoryWorld()
	w2.card("shoes", "2026-11-01", "-59.90", "Snipes", "shopping.clothes")
	w2.card("snipes", "2026-11-20", "59.90", "Snipes Gutschrift", "")
	auto, _ = w2.links()
	sameLinks(t, "gutschrift", auto, map[string]string{"snipes→shoes": RoleRefundOf})
}

// How each booking counts: refunds and reimbursements against their purchase, a loan nowhere,
// bookings grouped by hand as they are.
func TestStoryNets(t *testing.T) {
	w := newStoryWorld()
	ticketChain(w)
	w.card("hotel", "2026-11-01", "-200.00", "Hotel Adlon", "leisure.travel")
	w.card("train", "2026-11-01", "-80.00", "DB Fernverkehr", "mobility.rail")
	w.sepa("lend", "2026-11-02", "-100.00", "Max Mustermann", landlordIBAN, "Darlehen", "")
	w.sepa("repay", "2026-11-20", "100.00", "Max Mustermann", landlordIBAN, "zurück", "")
	links := append(storyLinksOf(w), storyLink{From: w.byName["hotel"], To: w.byName["train"], Role: RoleSameStory, Manual: true})
	txs := map[uuid.UUID]storyTx{}
	for _, x := range w.txs {
		txs[x.ID] = x
	}
	want := map[string]string{"tickets": netOwn, "resale": netPurchase, "back": netPurchase, "hotel": netOwn, "train": netOwn,
		"lend": netNone, "repay": netNone}
	for _, g := range storyComponents(links, nil, txs) {
		st := deriveStory(g, links, nil, txs, nil, w.me, day("2026-11-21"))
		for _, m := range st.Members {
			label := w.labels[m.ID]
			if m.net != want[label] {
				t.Fatalf("%s net = %s, want %s", label, m.net, want[label])
			}
			if m.net == netPurchase && m.netTo != w.byName["tickets"] {
				t.Fatalf("%s nets against %s", label, w.labels[m.netTo])
			}
		}
	}
}

// A new overdue expectation of a story whose earlier to-do was closed gets a to-do of its own;
// the same one never twice.
func TestStoryTasksPlanAgain(t *testing.T) {
	w := newStoryWorld()
	w.card("cake", "2026-11-01", "-40.00", "Konditorei Buchwald", "groceries.bakery")
	id := w.byName["cake"]
	owed := storyMark{TxID: id, Kind: markOwed, Amount: decimal.RequireFromString("20"), Created: day("2026-11-02")}
	st := w.story("cake", nil, []storyMark{owed}, "2026-11-30")
	txs := map[uuid.UUID]storyTx{id: w.txs[0]}
	key := storyTaskDedupe(st.ID, st.Expectations[0])
	plan := func(task storyMark) storyTaskWork {
		return storyTasksPlan([]Story{st}, []storyMark{owed, task}, txs, day("2026-11-30"), "ru")
	}
	if work := plan(storyMark{TxID: id, Kind: markTask, Note: "finance.story:old", Resolved: true}); len(work.create) != 1 ||
		work.create[0].key != key {
		t.Fatalf("after an earlier closed to-do: %+v", work)
	}
	if work := plan(storyMark{TxID: id, Kind: markTask, Note: key, Resolved: true}); len(work.create) != 0 {
		t.Fatalf("the same expectation again: %+v", work)
	}
	if work := plan(storyMark{TxID: id, Kind: markTask, Note: "finance.story:old"}); len(work.create) != 0 {
		t.Fatalf("one open to-do per story: %+v", work)
	}
}

// The matcher over a few years of bookings stays fast (it runs on every drawer open).
func TestFindStoryLinksScale(t *testing.T) {
	w := newStoryWorld()
	start := day("2024-01-01")
	merchants := []string{"REWE Markt", "EDEKA", "Lidl", "Aral Station", "Amazon.de", "Zalando", "Dussmann", "Cinestar"}
	for i := range 4000 {
		d := start.AddDate(0, 0, i/4).Format(time.DateOnly)
		switch i % 10 {
		case 0:
			w.sepa(fmt.Sprint(i), d, fmt.Sprintf("%d.00", 10+i%37), "", fmt.Sprintf("DE0237040044001122%04d", i%50), "Essen", "")
		case 1:
			w.sepa(fmt.Sprint(i), d, fmt.Sprintf("-%d.00", 10+i%37), "", fmt.Sprintf("DE0237040044001122%04d", i%50), "", "")
		default:
			w.card(fmt.Sprint(i), d, fmt.Sprintf("-%d.%02d", 5+i%90, i%100), merchants[i%len(merchants)], "groceries.supermarket")
		}
	}
	t0 := time.Now()
	findStoryLinks(storyInput{Txs: w.txs, Rejected: map[pairKey]bool{}})
	if d := time.Since(t0); d > 3*time.Second {
		t.Fatalf("4000 bookings took %v", d)
	}
}

// A mark on a booking with no story is the owner's alone and changes no totals: the spouse sees no
// story and the same income; the owner's income stays.
func TestStoriesMarkAloneIsPrivateAndCountsAsIs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, spouse := f.hh.A, f.hh.B
	joint := f.kindAccount(t, owner, "Gemeinschaftskonto", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	f.ingest(t, owner, joint, p2p("2026-11-10", "50.00", "Mila K", friendIBAN, "Danke"),
		p2p("2026-11-12", "-30.00", "Max Mustermann", landlordIBAN, "Miete Garage"))
	in := f.find(t, owner, joint.ID, "50.00")
	out := f.find(t, owner, joint.ID, "-30.00")
	f.stories(t, owner)
	before := f.periodSummary(t, spouse, "2026-11-01", "2026-11-30")
	if _, err := f.svc.SetStoryExpectation(ctx, owner, in.ID, StoryExpectationInput{Kind: ExpectOwed,
		Amount: decimal.RequireFromString("100")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetStoryExpectation(ctx, owner, out.ID, StoryExpectationInput{Kind: ExpectRefund}); err != nil {
		t.Fatal(err)
	}
	if n := f.countRows(t, spouse, `SELECT count(*) FROM finance_story_members`); n != 0 {
		t.Fatalf("spouse sees %d members", n)
	}
	if list, err := f.svc.ListStories(ctx, spouse, ""); err != nil || len(list) != 0 {
		t.Fatalf("spouse stories = %+v %v", list, err)
	}
	if list, _ := f.svc.ListStories(ctx, owner, StoryOpen); len(list) != 2 {
		t.Fatalf("owner open = %+v", list)
	}
	for _, s := range []scope.Scope{owner, spouse} {
		sum := f.periodSummary(t, s, "2026-11-01", "2026-11-30")
		money(t, sum.Income, "50")
		money(t, sum.Expenses, "-30")
	}
	money(t, before.Income, "50")
}

// Grouped by hand, two purchases keep their own categories; a salary grouped with rent stays income.
func TestStoriesSameStoryKeepsCategories(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.hh.A
	spar := f.kindAccount(t, owner, "Sparkasse", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	f.ingest(t, owner, spar, cardTx("2026-11-03", "-200.00", "Hotel Adlon"), cardTx("2026-11-03", "-80.00", "DB Fernverkehr"),
		p2p("2026-11-01", "3000.00", "ACME Software GmbH", employerIBAN, "Gehalt November"),
		p2p("2026-11-02", "-1500.00", "Max Mustermann", landlordIBAN, "Miete November"))
	hotel := f.find(t, owner, spar.ID, "-200.00")
	train := f.find(t, owner, spar.ID, "-80.00")
	salary := f.find(t, owner, spar.ID, "3000.00")
	rent := f.find(t, owner, spar.ID, "-1500.00")
	f.setCategory(t, owner, hotel.ID, "travel.accommodation")
	f.setCategory(t, owner, train.ID, "mobility.rail")
	f.setCategory(t, owner, salary.ID, "income.salary")
	f.setCategory(t, owner, rent.ID, "housing.rent")
	for _, p := range [][2]uuid.UUID{{hotel.ID, train.ID}, {salary.ID, rent.ID}} {
		if _, err := f.svc.LinkStoryTxs(ctx, owner, p[0], p[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	sum := f.periodSummary(t, owner, "2026-11-01", "2026-11-30")
	money(t, categorySum(sum, "travel"), "-200")
	money(t, categorySum(sum, "mobility"), "-80")
	money(t, categorySum(sum, "housing"), "-1500")
	money(t, sum.Income, "3000")
}

// A shared booking takes no story category from a link with a private end.
func TestStoriesCategoryNeedsSharedLink(t *testing.T) {
	f := newFixture(t)
	owner := f.hh.A
	joint := f.kindAccount(t, owner, "Gemeinschaftskonto", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	priv := f.kindAccount(t, owner, "Revolut", "Revolut", "DE89370400440532013000", KindChecking, scope.Private)
	f.ingest(t, owner, priv, cardTx("2026-11-10", "-40.00", "Kino am Markt"))
	f.ingest(t, owner, joint, p2p("2026-11-11", "40.00", "Mila K", friendIBAN, "Kino"))
	f.setCategory(t, owner, f.find(t, owner, priv.ID, "-40.00").ID, "leisure.culture")
	f.stories(t, owner)
	if n := f.countRows(t, owner, `SELECT count(*) FROM evidence_links WHERE role = 'reimbursed_by'`); n != 1 {
		t.Fatalf("links = %d", n)
	}
	if got := f.find(t, owner, joint.ID, "40.00"); got.CategorySource == SourceStory {
		t.Fatalf("shared credit categorised %s by a private story", got.CategoryKey)
	}
}

// A story's to-do reads in the member's locale: Russian for ru, English for anything else.
func TestStoryTaskTextLocale(t *testing.T) {
	st := Story{Title: "Musterladen"}
	since := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	refund := StoryExpectation{Kind: ExpectRefund, Amount: decimal.RequireFromString("12.50"), Counterparty: "Musterladen", Since: since}
	owed := StoryExpectation{Kind: ExpectOwed, Amount: decimal.RequireFromString("7.00"), Counterparty: "Erika"}
	for _, tc := range []struct {
		locale string
		e      StoryExpectation
		title  string
	}{
		{"ru", refund, "Проверить возврат 12,50 € от Musterladen"},
		{"ru", owed, "Напомнить: Erika — долг 7,00 €"},
		{"en", refund, "Check the refund of €12.50 from Musterladen"},
		{"en", owed, "Remind Erika: owes €7.00"},
		{"de", owed, "Remind Erika: owes €7.00"},
	} {
		title, notes := storyTaskText(tc.e, st, tc.locale)
		if title != tc.title || notes == "" {
			t.Errorf("%s %s: %q / %q, want title %q", tc.locale, tc.e.Kind, title, notes, tc.title)
		}
	}
}
