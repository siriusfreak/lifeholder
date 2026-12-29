package finance

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// kindAccount creates an account of a kind owned by s (no IBAN: a card or wallet).
func (f *fixture) kindAccount(t *testing.T, s scope.Scope, name, bank, iban string, kind AccountKind, v scope.Visibility) Account {
	t.Helper()
	var a Account
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		n := newAccount{source: AccountFile, visibility: v, iban: iban, name: name, bankName: bank, currency: "EUR", kind: kind}
		if iban == "" {
			n.providerUID = "test:" + uuid.NewString()
		}
		id, err := insertAccount(context.Background(), tx, s, n)
		if err != nil {
			return err
		}
		a, err = getAccount(context.Background(), tx, id, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) find(t *testing.T, s scope.Scope, account uuid.UUID, amount string) Transaction {
	t.Helper()
	for _, x := range f.txs(t, s, TxFilter{AccountID: &account, Limit: 500}) {
		if x.Amount.Equal(decimal.RequireFromString(amount)) {
			return x
		}
	}
	t.Fatalf("no booking of %s on %s", amount, account)
	return Transaction{}
}

func (f *fixture) pair(t *testing.T, s scope.Scope) PairResult {
	t.Helper()
	res, err := f.svc.Pair(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) summary(t *testing.T, s scope.Scope) Summary {
	t.Helper()
	sum, err := f.svc.Summary(context.Background(), s, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func money(t *testing.T, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(decimal.RequireFromString(want)) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestPairingRetroIdempotentAndSummary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	spar := f.kindAccount(t, a, "Sparkasse …6199", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	amex := f.kindAccount(t, a, "American Express …21004", "American Express", "", KindCard, scope.Private)
	pp := f.kindAccount(t, a, "PayPal", "PayPal", "", KindWallet, scope.Private)
	f.ingest(t, a, spar,
		raw("2026-11-05", "-1000.00", "AMERICAN EXPRESS EUROPE S.A.", "Lastschrift Abrechnung 10/2026"),
		raw("2026-11-12", "-59.90", "PayPal Europe S.a.r.l. et Cie S.C.A.", "Ihr Einkauf bei Zalando SE"),
		raw("2026-11-10", "-30.00", "REWE Markt", "Kartenzahlung"))
	f.ingest(t, a, amex,
		raw("2026-11-08", "1000.00", "ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK", ""),
		raw("2026-11-01", "-400.00", "LUFTHANSA", ""),
		raw("2026-11-02", "-600.00", "MEDIAMARKT", ""))
	f.ingest(t, a, pp,
		raw("2026-11-10", "59.90", "Bankkonto", "Lastschrift von Sparkasse"),
		raw("2026-11-10", "-59.90", "Zalando SE", ""))

	before := f.summary(t, a)
	money(t, before.Expenses, "-2149.80")
	money(t, before.Income, "1059.90")

	res := f.pair(t, a)
	if res.Created != 2 || res.Flagged != 4 {
		t.Fatalf("first run = %+v", res)
	}
	after := f.summary(t, a)
	money(t, after.Expenses, "-1089.90") // REWE, Lufthansa, MediaMarkt and Zalando on the PayPal side
	money(t, after.Income, "0")

	// Idempotent: a second run changes nothing.
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("second run = %+v", res)
	}

	sett := f.find(t, a, spar.ID, "-1000.00")
	if sett.Pair == nil || sett.Pair.Kind != PairCardSettlement || sett.Pair.Role != "a" ||
		sett.Pair.OtherAccountKind != KindCard || !sett.IsTransfer || sett.CategoryKey != "transfers.internal" ||
		sett.CategorySource != SourcePair {
		t.Fatalf("settlement = %+v pair %+v", sett, sett.Pair)
	}
	bank := f.find(t, a, spar.ID, "-59.90")
	if bank.Pair == nil || bank.Pair.Kind != PairWalletFunding || bank.Pair.OtherAccountName != "PayPal" {
		t.Fatalf("paypal bank debit pair = %+v", bank.Pair)
	}
	zalando := f.find(t, a, pp.ID, "-59.90")
	if zalando.Pair != nil || zalando.IsTransfer {
		t.Fatalf("the PayPal purchase is the spending: %+v", zalando)
	}
	accts, err := f.svc.ListAccounts(ctx, a, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, acc := range accts {
		want := map[uuid.UUID]int64{spar.ID: 2, amex.ID: 1, pp.ID: 1}[acc.ID]
		if acc.LinkedCount != want {
			t.Errorf("%s linked = %d, want %d", acc.Name, acc.LinkedCount, want)
		}
	}

	// «This is spending»: the pair goes, both sides get their categorisation back.
	got, err := f.svc.SetPairOverride(ctx, a, sett.ID, OverrideSpending)
	if err != nil || got.Pair != nil || got.IsTransfer || got.PairOverride != OverrideSpending {
		t.Fatalf("override spending = %+v %v", got, err)
	}
	if pay := f.find(t, a, amex.ID, "1000.00"); pay.IsTransfer || pay.Pair != nil {
		t.Fatalf("the card payment is not restored: %+v", pay)
	}
	money(t, f.summary(t, a).Expenses, "-2089.90")
	// Back to automatic: paired again.
	if got, err = f.svc.SetPairOverride(ctx, a, sett.ID, ""); err != nil || got.Pair == nil || !got.IsTransfer {
		t.Fatalf("override auto = %+v %v", got, err)
	}
	// «This is a transfer» on a booking without a counterpart.
	rewe := f.find(t, a, spar.ID, "-30.00")
	if got, err = f.svc.SetPairOverride(ctx, a, rewe.ID, OverrideInternal); err != nil || !got.IsTransfer ||
		got.CategoryKey != "transfers.internal" || got.CategorySource != SourceUser {
		t.Fatalf("override internal = %+v %v", got, err)
	}
	if got, err = f.svc.SetPairOverride(ctx, a, rewe.ID, ""); err != nil || got.IsTransfer || got.CategoryKey == "transfers.internal" {
		t.Fatalf("override internal undone = %+v %v", got, err)
	}

	// A category by hand on a paired booking makes it spending: the next run un-pairs it.
	pay := f.find(t, a, pp.ID, "59.90")
	if _, _, err := f.svc.Categorize(ctx, a, pay.ID, CategoryChange{Category: "income.other"}); err != nil {
		t.Fatal(err)
	}
	if len(jobsOf[PairArgs](f.jobs)) == 0 {
		t.Error("categorising a paired booking queues the pairing")
	}
	res = f.pair(t, a)
	if res.Removed != 1 || res.Created != 1 {
		t.Fatalf("after the correction = %+v", res)
	}
	// Without the funding row the bank debit pairs with PayPal's booking of the purchase itself.
	if bank := f.find(t, a, spar.ID, "-59.90"); bank.Pair == nil || bank.Pair.Kind != PairWalletPurchase ||
		bank.Pair.OtherName != "Zalando SE" || !bank.IsTransfer {
		t.Fatalf("former counterpart = %+v", bank.Pair)
	}
	if pay := f.find(t, a, pp.ID, "59.90"); pay.CategoryKey != "income.other" || pay.PairOverride != OverrideSpending {
		t.Fatalf("corrected booking = %+v", pay)
	}
}

func TestPairingPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, spouse := f.hh.A, f.hh.B
	joint := f.kindAccount(t, owner, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	rev := f.kindAccount(t, owner, "Revolut", "Revolut", revIBAN, KindChecking, scope.Private)
	f.ingest(t, owner, joint, RawTransaction{BookingDate: day("2026-11-03"), Amount: decimal.RequireFromString("-300.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: revIBAN})
	f.ingest(t, owner, rev, raw("2026-11-03", "300.00", "Top up", "Sparkasse"))

	if res := f.pair(t, owner); res.Created != 1 || res.Flagged != 2 {
		t.Fatalf("owner run = %+v", res)
	}
	var vis string
	if err := f.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT visibility FROM finance_tx_pairs`).Scan(&vis)
	}); err != nil || vis != "private" {
		t.Fatalf("pair visibility = %q %v", vis, err)
	}

	// The spouse sees the shared booking as a transfer, but neither the pair nor the private account.
	row := f.find(t, spouse, joint.ID, "-300.00")
	if row.Pair != nil || !row.IsTransfer {
		t.Fatalf("spouse view = %+v pair %+v", row, row.Pair)
	}
	detail, err := f.svc.GetTransaction(ctx, spouse, row.ID)
	if err != nil || detail.Pair != nil || detail.PairHint != "" {
		t.Fatalf("spouse detail = %+v %v", detail, err)
	}
	var n int
	if err := f.db.InScope(ctx, spouse, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_tx_pairs`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("spouse sees %d pairs (%v)", n, err)
	}
	accts, _ := f.svc.ListAccounts(ctx, spouse, ListAll)
	if len(accts) != 1 || accts[0].LinkedCount != 0 {
		t.Fatalf("spouse accounts = %+v", accts)
	}
	// Only the owner decides; the spouse's run leaves the owner's pair alone.
	if _, err := f.svc.SetPairOverride(ctx, spouse, row.ID, OverrideSpending); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse override: %v", err)
	}
	if res := f.pair(t, spouse); res.changed() {
		t.Fatalf("spouse run = %+v", res)
	}
	// The spouse may still categorise the shared booking (co-owned), without touching the pairing.
	if _, _, err := f.svc.Categorize(ctx, spouse, row.ID, CategoryChange{Category: "transfers.internal"}); err != nil {
		t.Fatal(err)
	}
	if res := f.pair(t, owner); res.Created+res.Removed != 0 {
		t.Fatalf("owner run after the spouse's category = %+v", res)
	}

	// Unsharing the joint account keeps the pair (both are the owner's); sharing both makes it household.
	shared := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, owner, rev.ID, AccountPatch{Visibility: &shared}); err != nil {
		t.Fatal(err)
	}
	f.pair(t, owner)
	if err := f.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT visibility FROM finance_tx_pairs`).Scan(&vis)
	}); err != nil || vis != "household" {
		t.Fatalf("pair visibility after sharing = %q %v", vis, err)
	}
	if row := f.find(t, spouse, joint.ID, "-300.00"); row.Pair == nil || row.Pair.OtherAccountName != "Revolut" {
		t.Fatalf("shared pair for the spouse = %+v", row.Pair)
	}
}

const amexCSV = "Datum,Beschreibung,Karteninhaber,Konto #,Betrag,Weitere Details,Erscheint auf Ihrer Abrechnung als,Adresse,Stadt,PLZ,Land,Betreff\n" +
	"08.11.2026,ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK,MAX MUSTERMANN,-21004,\"-500,00\",,ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK,,,,,'AT2331500350000101'\n" +
	"02.11.2026,LUFTHANSA FRANKFURT,MAX MUSTERMANN,-21004,\"320,50\",Flugticket FRA-LIS,LUFTHANSA,Venloer Str. 151,KOELN,50672,DEUTSCHLAND,'AT2330600330000102'\n" +
	"01.11.2026,REWE MARKT BERLIN,MAX MUSTERMANN,-21004,\"179,50\",,REWE,,BERLIN,10115,DEUTSCHLAND,'AT2330500320000103'\n"

// The next month's download overlaps the first one.
const amexCSV2 = "Datum,Beschreibung,Karteninhaber,Konto #,Betrag,Weitere Details,Erscheint auf Ihrer Abrechnung als,Adresse,Stadt,PLZ,Land,Betreff\n" +
	"10.11.2026,DM DROGERIE MARKT,MAX MUSTERMANN,-21004,\"12,35\",,DM,,BERLIN,10115,DEUTSCHLAND,'AT2331400310000104'\n" +
	"02.11.2026,LUFTHANSA FRANKFURT,MAX MUSTERMANN,-21004,\"320,50\",Flugticket FRA-LIS,LUFTHANSA,Venloer Str. 151,KOELN,50672,DEUTSCHLAND,'AT2330600330000102'\n" +
	"01.11.2026,REWE MARKT BERLIN,MAX MUSTERMANN,-21004,\"179,50\",,REWE,,BERLIN,10115,DEUTSCHLAND,'AT2330500320000103'\n"

func TestCardNotConnectedThenImported(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	spar := f.kindAccount(t, a, "Sparkasse", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	f.ingest(t, a, spar, raw("2026-11-05", "-500.00", "AMERICAN EXPRESS EUROPE S.A.", "Abrechnung"))
	if _, err := f.categorizer(nil, nil).Run(ctx, a); err != nil {
		t.Fatal(err)
	}
	sett := f.find(t, a, spar.ID, "-500.00")
	if sett.CategoryKey != "other.credit_card" || sett.IsTransfer {
		t.Fatalf("settlement without the card = %+v", sett)
	}
	if d, _ := f.svc.GetTransaction(ctx, a, sett.ID); d.PairHint != HintCardNotConnected {
		t.Fatalf("hint = %q", d.PairHint)
	}
	money(t, f.summary(t, a).Expenses, "-500")

	// The Amex download creates the card account; its payment pairs with the settlement.
	im, created, err := f.svc.Import(ctx, a, ImportInput{Filename: "activity.csv", Data: []byte(amexCSV)})
	if err != nil || !created || im.Imported != 3 || im.Format != "csv:amex" {
		t.Fatalf("import = %+v %v %v", im, created, err)
	}
	accts, _ := f.svc.ListAccounts(ctx, a, ListMine)
	var card Account
	for _, x := range accts {
		if x.ID == im.AccountID {
			card = x
		}
	}
	if card.Kind != KindCard || card.ProviderUID != "amex:21004" || card.Name != "American Express …21004" {
		t.Fatalf("card account = %+v", card)
	}
	if lh := f.find(t, a, card.ID, "-320.50"); lh.Counterparty != "LUFTHANSA FRANKFURT" {
		t.Fatalf("purchase = %+v", lh)
	}
	f.pair(t, a)
	sett = f.find(t, a, spar.ID, "-500.00")
	if sett.Pair == nil || sett.Pair.Kind != PairCardSettlement || !sett.IsTransfer {
		t.Fatalf("settlement after import = %+v", sett.Pair)
	}
	if d, _ := f.svc.GetTransaction(ctx, a, sett.ID); d.PairHint != "" {
		t.Fatalf("hint after import = %q", d.PairHint)
	}
	// Spending: the card's purchases, not the settlement.
	money(t, f.summary(t, a).Expenses, "-500")

	// The overlapping next download adds only what is new.
	im2, created, err := f.svc.Import(ctx, a, ImportInput{Filename: "activity2.csv", Data: []byte(amexCSV2)})
	if err != nil || !created || im2.Imported != 1 || im2.Duplicates != 2 || im2.AccountID != card.ID {
		t.Fatalf("second import = %+v %v %v", im2, created, err)
	}
	// Un-pairing restores what the settlement was named before.
	if _, err := f.svc.SetPairOverride(ctx, a, sett.ID, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	if s := f.find(t, a, spar.ID, "-500.00"); s.CategoryKey != "other.credit_card" || s.IsTransfer {
		t.Fatalf("restored settlement = %+v", s)
	}
}

func TestPairHandler(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := &PairHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	A, B := f.hh.A, f.hh.B
	scopes := func() []scope.Scope {
		var out []scope.Scope
		for _, j := range jobsOf[PairArgs](f.jobs) {
			out = append(out, j.Scope())
		}
		f.jobs.mu.Lock()
		f.jobs.args = nil
		f.jobs.mu.Unlock()
		return out
	}
	ev := func(kind string, owner scope.Scope, vis scope.Visibility) events.Event {
		return events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID, Visibility: vis, SubjectID: uuid.New()}
	}
	if err := h.HandleEvent(ctx, ev(KindTxImported, A, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 1 || got[0] != A {
		t.Fatalf("private booking: %v", got)
	}
	if err := h.HandleEvent(ctx, ev(KindAccountUpdated, A, scope.Household)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 2 {
		t.Fatalf("shared account: %v", got)
	}
	if err := h.HandleEvent(ctx, ev(KindTxCategorized, B, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 0 {
		t.Fatalf("categorised: %v", got)
	}
}

// A categoriser result that lands after the pairing must not turn a paired booking back into
// spending: the guarded write skips it, and a run repairs one written by anything else.
func TestPairingSurvivesLateCategorizerWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	spar := f.kindAccount(t, a, "Sparkasse", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Private)
	amex := f.kindAccount(t, a, "American Express …21004", "American Express", "", KindCard, scope.Private)
	f.ingest(t, a, spar, raw("2026-11-05", "-1000.00", "AMERICAN EXPRESS EUROPE S.A.", "Lastschrift"))
	f.ingest(t, a, amex, raw("2026-11-08", "1000.00", "ZAHLUNG ERHALTEN BESTEN DANK", ""))
	if res := f.pair(t, a); res.Created != 1 || res.Flagged != 2 {
		t.Fatalf("run = %+v", res)
	}
	sett := f.find(t, a, spar.ID, "-1000.00")
	late := decision{Category: "other.misc", Source: SourceLLM, Confidence: 0.9, Model: "test"}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		applied, err := applyPending(ctx, tx, sett.ID, late, f.clock.Now())
		if err != nil || applied {
			return fmt.Errorf("guarded write applied=%v err=%w", applied, err)
		}
		return markReview(ctx, tx, sett.ID, decision{Category: "other.misc"}, f.clock.Now())
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.find(t, a, spar.ID, "-1000.00"); got.CategoryKey != "transfers.internal" || !got.IsTransfer || got.NeedsReview {
		t.Fatalf("after the guarded write = %+v", got)
	}
	// An unguarded write (as the categoriser did before the guard).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return applyDecision(ctx, tx, sett.ID, late, f.clock.Now())
	}); err != nil {
		t.Fatal(err)
	}
	money(t, f.summary(t, a).Expenses, "-1000.00")
	if res := f.pair(t, a); res.Flagged != 1 {
		t.Fatalf("repair run = %+v", res)
	}
	got := f.find(t, a, spar.ID, "-1000.00")
	if got.CategoryKey != "transfers.internal" || !got.IsTransfer || got.CategorySource != SourcePair || got.Pair == nil {
		t.Fatalf("after the repair = %+v", got)
	}
	money(t, f.summary(t, a).Expenses, "0")
	if res := f.pair(t, a); res.changed() {
		t.Fatalf("second repair run = %+v", res)
	}
	// Un-pairing still restores what the booking had before the pairing (uncategorised).
	if got, err := f.svc.SetPairOverride(ctx, a, sett.ID, OverrideSpending); err != nil || got.IsTransfer ||
		got.CategoryKey == "transfers.internal" {
		t.Fatalf("override spending = %+v %v", got, err)
	}
}

// The other member may not make a paired shared booking spending (only the owner decides), and a
// household pair one member's run makes queues the other member's run.
func TestPairingSpouseCategoryAndFanOut(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, spouse := f.hh.A, f.hh.B
	joint := f.kindAccount(t, owner, "Gemeinschaftskonto", "Sparkasse Musterstadt", sparIBAN, KindChecking, scope.Household)
	rev := f.kindAccount(t, owner, "Revolut", "Revolut", revIBAN, KindChecking, scope.Private)
	f.ingest(t, owner, joint, RawTransaction{BookingDate: day("2026-11-03"), Amount: decimal.RequireFromString("-200.00"),
		Currency: "EUR", Counterparty: "Max Mustermann", Purpose: "Umbuchung", CounterpartyIBAN: revIBAN})
	f.ingest(t, owner, rev, raw("2026-11-03", "200.00", "Top up", "Sparkasse"))
	f.pair(t, owner)
	row := f.find(t, spouse, joint.ID, "-200.00")
	if _, _, err := f.svc.Categorize(ctx, spouse, row.ID, CategoryChange{Category: "groceries.supermarket"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse makes a paired booking spending: %v", err)
	}
	if got := f.find(t, owner, joint.ID, "-200.00"); got.CategoryKey != "transfers.internal" || !got.IsTransfer {
		t.Fatalf("owner view = %+v", got)
	}

	// Household pair: the owner's shared joint account and the spouse's shared N26.
	n26 := f.kindAccount(t, spouse, "N26", "N26", "DE02100100100006820101", KindChecking, scope.Household)
	f.ingest(t, owner, joint, RawTransaction{BookingDate: day("2026-11-05"), Amount: decimal.RequireFromString("-80.00"),
		Currency: "EUR", Counterparty: "Anna", Purpose: "Haushalt", CounterpartyIBAN: "DE02100100100006820101"})
	f.ingest(t, spouse, n26, RawTransaction{BookingDate: day("2026-11-05"), Amount: decimal.RequireFromString("80.00"),
		Currency: "EUR", Counterparty: "Max", Purpose: "Haushalt", CounterpartyIBAN: sparIBAN})
	before := len(jobsOf[PairArgs](f.jobs))
	if res := f.pair(t, owner); res.Created != 1 {
		t.Fatalf("owner run = %+v", res)
	}
	queued := false
	for _, j := range jobsOf[PairArgs](f.jobs)[before:] {
		queued = queued || j.Scope().UserID == spouse.UserID
	}
	if !queued {
		t.Fatal("a household pair queues the spouse's run")
	}
	if res := f.pair(t, spouse); res.Flagged != 1 {
		t.Fatalf("spouse run = %+v", res)
	}
	if got := f.find(t, spouse, n26.ID, "80.00"); !got.IsTransfer || got.Pair == nil {
		t.Fatalf("spouse's side = %+v", got)
	}
}
