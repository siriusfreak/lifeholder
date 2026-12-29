package finance

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func cd(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// setCategory gives one of s's bookings a category the way the hard rules would.
func (f *fixture) setRuleCategory(t *testing.T, s scope.Scope, id uuid.UUID, cat string) {
	t.Helper()
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE transactions SET category_key = $2, category_source = 'rule',
			category_confidence = 0.95 WHERE id = $1`, id, cat)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

type txState struct {
	Category string
	Transfer bool
	Exists   bool
}

func (f *fixture) txState(t *testing.T, s scope.Scope, id uuid.UUID) txState {
	t.Helper()
	var st txState
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		err := tx.QueryRow(context.Background(), `SELECT COALESCE(category_key, ''), is_transfer FROM transactions WHERE id = $1`, id).
			Scan(&st.Category, &st.Transfer)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		st.Exists = err == nil
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func walletOf(t *testing.T, b CashBook, s scope.Scope, id uuid.UUID) port.CashWallet {
	t.Helper()
	w, err := b.wallet(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (f *fixture) storedBalance(t *testing.T, s scope.Scope, id uuid.UUID) string {
	t.Helper()
	var bal *string
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT balance::text FROM accounts WHERE id = $1`, id).Scan(&bal)
	}); err != nil {
		t.Fatal(err)
	}
	if bal == nil {
		return ""
	}
	return *bal
}

func idByName(t *testing.T, f *fixture, s scope.Scope, name string) uuid.UUID {
	t.Helper()
	tx, ok := byCounterparty(f.txs(t, s, TxFilter{}), name)
	if !ok {
		t.Fatalf("no booking %q", name)
	}
	return tx.ID
}

// TestCashWalletFeedAndEntries: an ATM withdrawal since the feed day feeds the wallet as a transfer
// pair the pairing run keeps; entries are idempotent by client id and are spending of their
// category on a cash account; a count books the difference; unlinking (or «this is spending»)
// takes the withdrawal out of the wallet for good.
func TestCashWalletFeedAndEntries(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-10", "-200.00", "Sparkasse GA 1234", "Bargeldauszahlung"),
		raw("2026-10-01", "-50.00", "Sparkasse GA 9999", "Bargeldauszahlung"))
	atm, old := idByName(t, f, A, "Sparkasse GA 1234"), idByName(t, f, A, "Sparkasse GA 9999")
	f.setRuleCategory(t, A, atm, "cash.withdrawal")
	f.setRuleCategory(t, A, old, "cash.withdrawal")
	book := NewCashBook(f.svc, nil)

	since := day("2026-11-01")
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Мои наличные", Feed: true, FeedSince: &since})
	if err != nil {
		t.Fatal(err)
	}
	if !w.Balance.Equal(cd("200")) || !w.Feeds || w.Shared {
		t.Fatalf("wallet after the feed: %+v", w)
	}
	if st := f.txState(t, A, atm); st.Category != catInternal || !st.Transfer {
		t.Fatalf("the fed withdrawal is not a transfer: %+v", st)
	}
	if st := f.txState(t, A, old); st.Category != "cash.withdrawal" || st.Transfer {
		t.Fatalf("a withdrawal before the feed day was fed: %+v", st)
	}

	in := port.CashEntryInput{WalletID: w.ID, ClientID: "offline-0001", Date: day("2026-11-12"), Amount: cd("12.50"),
		CategoryKey: "groceries.bakery", Note: "Bäckerei Schmidt"}
	e, created, err := book.AddCashEntry(ctx, A, in)
	if err != nil || !created || !e.Amount.Equal(cd("-12.50")) || e.Kind != port.CashKindSpend || e.Note != "Bäckerei Schmidt" {
		t.Fatalf("entry: %+v %v %v", e, created, err)
	}
	again, created, err := book.AddCashEntry(ctx, A, in)
	if err != nil || created || again.ID != e.ID {
		t.Fatalf("retry of the same client id: %+v %v %v", again, created, err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("187.50")) || got.Entries != 2 {
		t.Fatalf("balance after one entry: %+v", got)
	}
	if bal := f.storedBalance(t, A, w.ID); bal != "187.50" {
		t.Fatalf("account balance %q", bal)
	}
	if _, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Amount: cd("5"), CategoryKey: "transfers.internal",
		Date: day("2026-11-12")}); !errors.Is(err, port.ErrCashInvalid) {
		t.Fatalf("a transfer category was accepted: %v", err)
	}
	if _, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Amount: cd("5"), CategoryKey: "groceries",
		Date: day("2027-01-01")}); !errors.Is(err, port.ErrCashInvalid) {
		t.Fatalf("a future date was accepted: %v", err)
	}

	// The pairing run keeps the manual pair and flags; it never pairs a cash entry by evidence.
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if st := f.txState(t, A, atm); !st.Transfer {
		t.Fatalf("pairing undid the withdrawal: %+v", st)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("187.50")) {
		t.Fatalf("pairing changed the balance: %+v", got)
	}

	// Readers see the entry as a cash payment of its category, the withdrawal as a transfer.
	outs, err := NewTaxReader(f.db).Outflows(ctx, A, port.OutflowFilter{From: day("2026-11-01"), To: day("2026-11-30")})
	if err != nil {
		t.Fatal(err)
	}
	var sawEntry, sawATM bool
	for _, o := range outs {
		switch o.ID {
		case e.ID:
			sawEntry = o.AccountKind == port.AccountCash && o.CategoryKey == "groceries.bakery" && !o.IsTransfer
		case atm:
			sawATM = o.IsTransfer
		}
	}
	if !sawEntry || !sawATM {
		t.Fatalf("outflows: entry %v, withdrawal %v (%+v)", sawEntry, sawATM, outs)
	}
	if cats, err := book.RecentCashCategories(ctx, A, 6); err != nil || !slices.Equal(cats, []string{"groceries.bakery"}) {
		t.Fatalf("recent categories %v %v", cats, err)
	}

	// Count: 180 € in the wallet, 187.50 expected → −7.50 booked as cash spending.
	c, err := book.CountCash(ctx, A, w.ID, cd("180"))
	if err != nil || !c.Difference.Equal(cd("-7.50")) || c.Adjustment == nil {
		t.Fatalf("count: %+v %v", c, err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("180")) || got.LastCount == nil || got.LastCount.ID != c.ID {
		t.Fatalf("after the count: %+v", got)
	}
	if st := f.txState(t, A, *c.Adjustment); st.Category != cashCategory || st.Transfer {
		t.Fatalf("adjustment: %+v", st)
	}
	if c2, err := book.CountCash(ctx, A, w.ID, cd("180")); err != nil || c2.Adjustment != nil || !c2.Difference.IsZero() {
		t.Fatalf("a matching count booked something: %+v %v", c2, err)
	}

	// Unlink: the withdrawal is a withdrawal again and the pairing run does not feed it back.
	if err := book.UnlinkCashWithdrawal(ctx, A, atm); err != nil {
		t.Fatal(err)
	}
	if st := f.txState(t, A, atm); st.Category != "cash.withdrawal" || st.Transfer {
		t.Fatalf("after unlinking: %+v", st)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("-20")) {
		t.Fatalf("an unlinked withdrawal came back: %+v", got)
	}
	ws, err := book.CashWithdrawals(ctx, A, day("2026-09-01"))
	if err != nil || len(ws) != 2 || !ws[0].Skipped || ws[0].WalletID != nil || !ws[0].Linkable {
		t.Fatalf("withdrawals: %+v %v", ws, err)
	}

	// Link it again by hand, then say it is spending: the pair goes and the credit with it.
	if err := book.LinkCashWithdrawal(ctx, A, atm, w.ID); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("180")) {
		t.Fatalf("after linking again: %+v", got)
	}
	if _, err := f.svc.SetPairOverride(ctx, A, atm, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("-20")) {
		t.Fatalf("«this is spending» left the credit: %+v", got)
	}
	if st := f.txState(t, A, atm); st.Transfer {
		t.Fatalf("the withdrawal stayed a transfer: %+v", st)
	}

	// Deleting an own entry.
	if err := book.DeleteCashEntry(ctx, A, e.ID); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("-7.50")) {
		t.Fatalf("after deleting the entry: %+v", got)
	}
	// The kind of a cash wallet stays.
	k := KindChecking
	if _, err := f.svc.UpdateAccount(ctx, A, w.ID, AccountPatch{Kind: &k}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a cash wallet's kind changed: %v", err)
	}
}

// TestCashHouseholdWallet: a shared wallet takes both members' entries (each the owner of their
// own); its owner may not unshare or delete it while the spouse has entries there; a private wallet
// is invisible to the spouse.
func TestCashHouseholdWallet(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	book := NewCashBook(f.svc, nil)
	joint, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Общие наличные", Shared: true, Opening: cd("100")})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Мои"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := book.CashWallets(ctx, B)
	if err != nil || len(ws) != 1 || ws[0].ID != joint.ID || !ws[0].Balance.Equal(cd("100")) {
		t.Fatalf("spouse's wallets: %+v %v", ws, err)
	}
	if _, _, err := book.AddCashEntry(ctx, B, port.CashEntryInput{WalletID: mine.ID, Amount: cd("1"),
		CategoryKey: "groceries", Date: day("2026-11-19")}); !errors.Is(err, port.ErrCashNotFound) {
		t.Fatalf("spouse booked into a private wallet: %v", err)
	}
	f.jobs.args = nil
	e, _, err := book.AddCashEntry(ctx, B, port.CashEntryInput{WalletID: joint.ID, Amount: cd("30"),
		CategoryKey: "groceries.supermarket", Note: "Markt", Date: day("2026-11-19")})
	if err != nil || e.OwnerID != B.UserID || !e.Shared {
		t.Fatalf("spouse's entry: %+v %v", e, err)
	}
	// Only the owner writes the account row: the spouse's entry queues the owner's run.
	if !slices.ContainsFunc(jobsOf[PairArgs](f.jobs), func(a PairArgs) bool { return a.UserID == A.UserID }) {
		t.Fatalf("no run queued for the wallet's owner: %+v", f.jobs.args)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if bal := f.storedBalance(t, A, joint.ID); bal != "70.00" {
		t.Fatalf("owner's balance after the spouse's entry: %q", bal)
	}
	got := walletOf(t, book, A, joint.ID)
	if !got.Balance.Equal(cd("70")) || !got.OtherEntries {
		t.Fatalf("owner's view: %+v", got)
	}
	es, err := book.CashEntries(ctx, A, port.CashEntryFilter{WalletID: joint.ID})
	if err != nil || len(es) != 2 {
		t.Fatalf("owner's entries: %+v %v", es, err)
	}
	// Nobody changes the other's entries.
	if err := book.DeleteCashEntry(ctx, A, e.ID); !errors.Is(err, port.ErrCashForbidden) {
		t.Fatalf("owner deleted the spouse's entry: %v", err)
	}
	cat := "leisure.hobbies"
	if _, err := book.UpdateCashEntry(ctx, A, e.ID, port.CashEntryPatch{CategoryKey: &cat}); !errors.Is(err, port.ErrCashForbidden) {
		t.Fatalf("owner changed the spouse's entry: %v", err)
	}
	if upd, err := book.UpdateCashEntry(ctx, B, e.ID, port.CashEntryPatch{CategoryKey: &cat}); err != nil || upd.CategoryKey != cat {
		t.Fatalf("spouse's own change: %+v %v", upd, err)
	}
	no := false
	if _, err := book.UpdateCashWallet(ctx, A, joint.ID, port.CashWalletPatch{Shared: &no}); !errors.Is(err, port.ErrCashSpouseEntries) {
		t.Fatalf("unshared over the spouse's entries: %v", err)
	}
	if err := book.DeleteCashWallet(ctx, A, joint.ID); !errors.Is(err, port.ErrCashSpouseEntries) {
		t.Fatalf("deleted over the spouse's entries: %v", err)
	}
	name := "x"
	if _, err := book.UpdateCashWallet(ctx, B, joint.ID, port.CashWalletPatch{Name: &name}); !errors.Is(err, port.ErrCashForbidden) {
		t.Fatalf("spouse renamed the owner's wallet: %v", err)
	}
	// The spouse may make it their feed wallet (their own preference).
	yes := true
	if w, err := book.UpdateCashWallet(ctx, B, joint.ID, port.CashWalletPatch{Feed: &yes}); err != nil || !w.Feeds {
		t.Fatalf("spouse's feed: %+v %v", w, err)
	}
	if w := walletOf(t, book, A, joint.ID); w.Feeds {
		t.Fatalf("the spouse's feed shows as the owner's")
	}
	// Once the spouse's entry is gone the wallet can be unshared.
	if err := book.DeleteCashEntry(ctx, B, e.ID); err != nil {
		t.Fatal(err)
	}
	if w, err := book.UpdateCashWallet(ctx, A, joint.ID, port.CashWalletPatch{Shared: &no}); err != nil || w.Shared {
		t.Fatalf("unsharing: %+v %v", w, err)
	}
	if ws, err := book.CashWallets(ctx, B); err != nil || len(ws) != 0 {
		t.Fatalf("spouse still sees %+v %v", ws, err)
	}
}

// TestCashReceipts: the photo taken with an entry becomes a manual match once extracted; a
// receipt saying cash matches the one cash entry of its amount; one without an entry is listed as
// unrecorded.
func TestCashReceipts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-01", "-9.99", "Netflix", ""), raw("2026-11-19", "-20.00", "Miete", ""))
	src := &fakePayables{hints: map[uuid.UUID]string{}}
	docs := &fakeDocuments{}
	rcpt := f.receipts(src, &fakeTasks{}).WithDocuments(docs)
	book := NewCashBook(f.svc, rcpt)
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Кошелёк", Opening: cd("100")})
	if err != nil {
		t.Fatal(err)
	}
	var docID uuid.UUID
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, title, source)
			VALUES ($1, $2, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), 'image/jpeg', 10, 'Kassenbon', 'upload')
			RETURNING id`, A.UserID, A.HouseholdID).Scan(&docID)
	}); err != nil {
		t.Fatal(err)
	}
	photo, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Amount: cd("14.20"),
		CategoryKey: "groceries.bakery", Date: day("2026-11-10"), ReceiptDocID: &docID})
	if err != nil || !photo.ReceiptPending || !slices.Contains(photo.ReceiptDocs, docID) {
		t.Fatalf("entry with a photo: %+v %v", photo, err)
	}
	mustMatch(t, rcpt, A) // not extracted yet: nothing happens
	// The extraction reads it (a different total: the person's link stands).
	d := payDoc(A, "receipt", "Bäckerei Schmidt", "14.30", "2026-11-10")
	d.ID = docID
	docs.add(d)
	mustMatch(t, rcpt, A)
	got, err := rcpt.Get(ctx, A, docID)
	if err != nil || got.Status != ReceiptMatched || !got.Manual || len(got.Links) != 1 || got.Links[0].ID != photo.ID {
		t.Fatalf("photo receipt: %+v %v", got, err)
	}
	es, err := book.CashEntries(ctx, A, port.CashEntryFilter{WalletID: w.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.ID == photo.ID && e.ReceiptPending {
			t.Fatalf("still pending after the match: %+v", e)
		}
	}

	// A mail receipt that says cash matches the one cash entry of its amount (Pass 6).
	cashMail := src.add(payable(A, "receipt", "Späti am Eck", "7.80", "2026-11-15"))
	src.hints[cashMail.ID] = "cash"
	entry, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Amount: cd("7.80"),
		CategoryKey: "groceries", Note: "Getränke", Date: day("2026-11-15")})
	if err != nil {
		t.Fatal(err)
	}
	// One more saying cash, without an entry: unrecorded.
	missing := src.add(payable(A, "receipt", "Flohmarkt", "25.00", "2026-11-16"))
	src.hints[missing.ID] = "cash"
	mustMatch(t, rcpt, A)
	if got, err := rcpt.Get(ctx, A, cashMail.ID); err != nil || got.Status != ReceiptMatched || got.Links[0].ID != entry.ID {
		t.Fatalf("cash receipt: %+v %v", got, err)
	}
	un, err := book.UnrecordedCashReceipts(ctx, A)
	if err != nil || len(un) != 1 || un[0].ID != missing.ID || !un[0].Total.Equal(cd("25")) {
		t.Fatalf("unrecorded: %+v %v", un, err)
	}
	// Booking it from the list matches it by hand.
	rec, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, Amount: cd("25"), CategoryKey: "shopping.other",
		Note: "Flohmarkt", Date: day("2026-11-16"), ReceiptMailID: &missing.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := rcpt.Get(ctx, A, missing.ID); err != nil || got.Status != ReceiptMatched || got.Links[0].ID != rec.ID {
		t.Fatalf("booked from the list: %+v %v", got, err)
	}
}

// TestCashMatchPure covers Pass 6 alone.
func TestCashMatchPure(t *testing.T) {
	doc := matchDoc{ID: uuid.New(), Kind: "receipt", Total: cd("12.50"), Date: day("2026-11-10"), Source: SourceDocument}
	entry := matchTx{ID: uuid.New(), Date: day("2026-11-11"), Amount: cd("-12.50"), Currency: "EUR", Cash: true}
	free := func(uuid.UUID) bool { return false }
	if id, ok := cashMatch(doc, "", []matchTx{entry}, free); !ok || id != entry.ID {
		t.Fatal("a paper receipt without a hint did not match its cash entry")
	}
	mail := doc
	mail.Source = SourceMail
	if _, ok := cashMatch(mail, "", []matchTx{entry}, free); ok {
		t.Fatal("a mail receipt without a cash hint matched a cash entry")
	}
	if _, ok := cashMatch(mail, "cash", []matchTx{entry}, free); !ok {
		t.Fatal("a mail receipt saying cash did not match")
	}
	twin := entry
	twin.ID = uuid.New()
	if _, ok := cashMatch(doc, "cash", []matchTx{entry, twin}, free); ok {
		t.Fatal("two equal entries matched")
	}
	bank := entry
	bank.Cash = false
	if _, ok := cashMatch(doc, "cash", []matchTx{bank}, free); ok {
		t.Fatal("a bank booking matched in the cash pass")
	}
	late := entry
	late.Date = day("2026-11-20")
	if _, ok := cashMatch(doc, "cash", []matchTx{late}, free); ok {
		t.Fatal("an entry ten days later matched")
	}
	if _, ok := cashMatch(doc, "card", []matchTx{entry}, free); ok {
		t.Fatal("a card receipt matched a cash entry")
	}
	_ = time.UTC
}

// TestCashSharedWalletHidesPrivateAccount: a withdrawal from a private account fed into a wallet
// that is (or becomes) shared does not name that account to the spouse.
func TestCashSharedWalletHidesPrivateAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-10", "-100.00", "GA 1", "Bargeldauszahlung"))
	atm := idByName(t, f, A, "GA 1")
	f.setRuleCategory(t, A, atm, "cash.withdrawal")
	book := NewCashBook(f.svc, nil)
	since := day("2026-11-01")
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Мои", Feed: true, FeedSince: &since})
	if err != nil {
		t.Fatal(err)
	}
	es, err := book.CashEntries(ctx, A, port.CashEntryFilter{WalletID: w.ID})
	if err != nil || len(es) != 1 || es[0].Note != giro.Name || es[0].BankAccount != giro.Name {
		t.Fatalf("owner's withdrawal entry: %+v %v", es, err)
	}
	yes := true
	if _, err := book.UpdateCashWallet(ctx, A, w.ID, port.CashWalletPatch{Shared: &yes}); err != nil {
		t.Fatal(err)
	}
	es, err = book.CashEntries(ctx, B, port.CashEntryFilter{WalletID: w.ID})
	if err != nil || len(es) != 1 || es[0].Note != "" || es[0].BankTxID != nil || !es[0].Amount.Equal(cd("100")) {
		t.Fatalf("spouse's view of the withdrawal: %+v %v", es, err)
	}
	if got := walletOf(t, book, B, w.ID); !got.Balance.Equal(cd("100")) {
		t.Fatalf("spouse's balance: %+v", got)
	}
}

// TestCashLinkOverridesSpendingMark: a withdrawal once marked «this is spending» and later linked
// to the wallet by hand stays in the wallet through the pairing run (the hand link wins; before,
// the run took the new pair apart and the money counted twice).
func TestCashLinkOverridesSpendingMark(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-10", "-200.00", "Sparkasse GA 1234", "Bargeldauszahlung"))
	atm := idByName(t, f, A, "Sparkasse GA 1234")
	f.setRuleCategory(t, A, atm, "cash.withdrawal")
	if _, err := f.svc.SetPairOverride(ctx, A, atm, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	book := NewCashBook(f.svc, nil)
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Мои"})
	if err != nil {
		t.Fatal(err)
	}
	if err := book.LinkCashWithdrawal(ctx, A, atm, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("200")) {
		t.Fatalf("the pairing run undid the hand link: %+v", got)
	}
	if st := f.txState(t, A, atm); st.Category != catInternal || !st.Transfer {
		t.Fatalf("the linked withdrawal counts as spending: %+v", st)
	}
	ws, err := book.CashWithdrawals(ctx, A, day("2026-11-01"))
	if err != nil || len(ws) != 1 || ws[0].Skipped || ws[0].WalletID == nil || *ws[0].WalletID != w.ID {
		t.Fatalf("withdrawals: %+v %v", ws, err)
	}
}

// TestCashSpouseFeedQueuesOwnerRun: the spouse's withdrawal fed (or taken back) by the spouse's
// run into the owner's household wallet queues the owner's run, which writes the stored balance
// net worth and the forecast read.
func TestCashSpouseFeedQueuesOwnerRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	book := NewCashBook(f.svc, nil)
	joint, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Общие", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := book.UpdateCashWallet(ctx, B, joint.ID, port.CashWalletPatch{Feed: &yes}); err != nil {
		t.Fatal(err)
	}
	giro := f.account(t, B, "DE02120300000000202051", scope.Private)
	f.ingest(t, B, giro, raw(f.clock.Now().Format(time.DateOnly), "-80.00", "GA 7", "Bargeldauszahlung"))
	atm := idByName(t, f, B, "GA 7")
	f.setRuleCategory(t, B, atm, "cash.withdrawal")
	ownerRun := func() bool {
		return slices.ContainsFunc(jobsOf[PairArgs](f.jobs), func(a PairArgs) bool { return a.UserID == A.UserID })
	}
	f.jobs.args = nil
	if _, err := f.svc.Pair(ctx, B); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, joint.ID); !got.Balance.Equal(cd("80")) {
		t.Fatalf("the spouse's withdrawal was not fed: %+v", got)
	}
	if !ownerRun() {
		t.Fatalf("no run queued for the wallet's owner after the feed: %+v", f.jobs.args)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if bal := f.storedBalance(t, A, joint.ID); bal != "80.00" {
		t.Fatalf("owner's stored balance after the spouse's feed: %q", bal)
	}

	// «This is spending» on the spouse's side takes the credit back out: the owner's run again.
	f.jobs.args = nil
	if _, err := f.svc.SetPairOverride(ctx, B, atm, OverrideSpending); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Pair(ctx, B); err != nil {
		t.Fatal(err)
	}
	if got := walletOf(t, book, A, joint.ID); !got.Balance.IsZero() {
		t.Fatalf("the credit stayed: %+v", got)
	}
	if !ownerRun() {
		t.Fatalf("no run queued for the wallet's owner after the credit went: %+v", f.jobs.args)
	}
	if _, err := f.svc.Pair(ctx, A); err != nil {
		t.Fatal(err)
	}
	if bal := f.storedBalance(t, A, joint.ID); bal != "0.00" {
		t.Fatalf("owner's stored balance after the credit went: %q", bal)
	}
}

// TestCashEntrySplit (integration §9.47 × §9.48): a cash entry is a payment like any other, so it
// can be split; the parts replace it in the totals and the outflow port (no double counting); a new
// note or date keeps the parts, a new amount or category replaces them.
func TestCashEntrySplit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	book := NewCashBook(f.svc, nil)
	splits := NewSplitService(f.svc, nil)
	since := day("2026-11-01")
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Кошелёк", FeedSince: &since})
	if err != nil {
		t.Fatal(err)
	}
	e, _, err := book.AddCashEntry(ctx, A, port.CashEntryInput{WalletID: w.ID, ClientID: "offline-split-0001", Date: day("2026-11-12"),
		Amount: cd("30.00"), CategoryKey: "groceries.supermarket", Note: "Flohmarkt"})
	if err != nil {
		t.Fatal(err)
	}
	before := f.periodSummary(t, A, "2026-11-01", "2026-11-30")
	split := func() {
		t.Helper()
		if _, err := splits.SetTransactionSplit(ctx, A, e.ID, SplitInput{Source: SplitManual, Parts: []SplitPart{
			{Category: "groceries.supermarket", Amount: cd("-10.05"), ItemIndex: -1},
			{Category: "work.equipment", Amount: cd("-19.95"), TaxTag: TagWerbungskosten, Label: "Druckerpapier", ItemIndex: -1},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	split()
	sum := f.periodSummary(t, A, "2026-11-01", "2026-11-30")
	if !sum.Expenses.Equal(before.Expenses) || sum.Transactions != before.Transactions {
		t.Fatalf("totals changed: %s/%d → %s/%d", before.Expenses, before.Transactions, sum.Expenses, sum.Transactions)
	}
	if got := categorySum(sum, "work"); !got.Equal(cd("-19.95")) {
		t.Fatalf("work = %s", got)
	}
	outs, err := NewTaxReader(f.db).Outflows(ctx, A, port.OutflowFilter{From: day("2026-11-01"), To: day("2026-11-30")})
	if err != nil {
		t.Fatal(err)
	}
	var parts int
	for _, o := range outs {
		if o.ID == e.ID {
			if o.AccountKind != port.AccountCash {
				t.Fatalf("the split entry is not a cash outflow: %+v", o)
			}
			parts = len(o.Parts)
		}
	}
	if parts != 2 {
		t.Fatalf("outflow parts = %d", parts)
	}

	// A new note keeps the parts and the split category.
	note := "Flohmarkt am Rathaus"
	if _, err := book.UpdateCashEntry(ctx, A, e.ID, port.CashEntryPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	ts, err := splits.TransactionSplit(ctx, A, e.ID)
	if err != nil || len(ts.Parts) != 2 {
		t.Fatalf("note change dropped the split: %+v %v", ts.Parts, err)
	}
	if got := f.txs(t, A, TxFilter{Category: "work.equipment"}); len(got) != 1 || got[0].CategorySource != SourceSplit {
		t.Fatalf("after a note change: %+v", got)
	}
	if got := walletOf(t, book, A, w.ID); !got.Balance.Equal(cd("-30")) {
		t.Fatalf("balance %s", got.Balance)
	}

	// A new amount replaces the parts: the entry is one payment of its category again.
	amt := cd("32.00")
	if _, err := book.UpdateCashEntry(ctx, A, e.ID, port.CashEntryPatch{Amount: &amt}); err != nil {
		t.Fatal(err)
	}
	if ts, err := splits.TransactionSplit(ctx, A, e.ID); err != nil || len(ts.Parts) != 0 {
		t.Fatalf("amount change kept the split: %+v %v", ts.Parts, err)
	}
	if got := categorySum(f.periodSummary(t, A, "2026-11-01", "2026-11-30"), "work"); !got.IsZero() {
		t.Fatalf("work after the amount change = %s", got)
	}

	// Split again, then a new category replaces the parts too.
	amt = cd("30.00")
	if _, err := book.UpdateCashEntry(ctx, A, e.ID, port.CashEntryPatch{Amount: &amt}); err != nil {
		t.Fatal(err)
	}
	split()
	cat := "leisure.hobbies"
	if _, err := book.UpdateCashEntry(ctx, A, e.ID, port.CashEntryPatch{CategoryKey: &cat}); err != nil {
		t.Fatal(err)
	}
	if ts, err := splits.TransactionSplit(ctx, A, e.ID); err != nil || len(ts.Parts) != 0 {
		t.Fatalf("category change kept the split: %+v %v", ts.Parts, err)
	}
	if st := f.txState(t, A, e.ID); st.Category != cat {
		t.Fatalf("category %q", st.Category)
	}
	// Deleting the entry takes its parts along (FK cascade).
	split2 := func() {
		if _, err := splits.SetTransactionSplit(ctx, A, e.ID, SplitInput{Source: SplitManual, Parts: []SplitPart{
			{Category: "leisure.hobbies", Amount: cd("-10.00"), ItemIndex: -1},
			{Category: "groceries.supermarket", Amount: cd("-20.00"), ItemIndex: -1},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	split2()
	if err := book.DeleteCashEntry(ctx, A, e.ID); err != nil {
		t.Fatal(err)
	}
	if got := categorySum(f.periodSummary(t, A, "2026-11-01", "2026-11-30"), "groceries"); !got.IsZero() {
		t.Fatalf("groceries after delete = %s", got)
	}
}

// TestCashFeedSkipsSplit: a purchase with cash back split into its parts takes the largest part's
// category; when that is cash.withdrawal, neither the feed nor a link puts the whole booking into the
// wallet (it would become a transfer, its groceries counted nowhere and the wallet too full).
func TestCashFeedSkipsSplit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-10", "-70.00", "REWE Markt", "Kartenzahlung inkl. Bargeld"))
	rewe := idByName(t, f, A, "REWE Markt")
	f.setRuleCategory(t, A, rewe, "groceries.supermarket")
	if _, err := NewSplitService(f.svc, nil).SetTransactionSplit(ctx, A, rewe, SplitInput{Source: SplitManual, Parts: []SplitPart{
		{Category: "cash.withdrawal", Amount: cd("-50.00"), ItemIndex: -1},
		{Category: "groceries.supermarket", Amount: cd("-20.00"), ItemIndex: -1},
	}}); err != nil {
		t.Fatal(err)
	}
	if st := f.txState(t, A, rewe); st.Category != "cash.withdrawal" {
		t.Fatalf("split category: %+v", st)
	}
	book := NewCashBook(f.svc, nil)
	since := day("2026-11-01")
	w, err := book.CreateCashWallet(ctx, A, port.CashWalletInput{Name: "Кошелёк", Feed: true, FeedSince: &since})
	if err != nil {
		t.Fatal(err)
	}
	if st := f.txState(t, A, rewe); st.Transfer || !w.Balance.IsZero() {
		t.Fatalf("the split booking was fed: %+v, wallet %s", st, w.Balance)
	}
	if err := book.LinkCashWithdrawal(ctx, A, rewe, w.ID); !errors.Is(err, port.ErrCashInvalid) {
		t.Fatalf("link of a split booking: %v", err)
	}
	ws, err := book.CashWithdrawals(ctx, A, since)
	if err != nil || len(ws) != 1 || ws[0].Linkable {
		t.Fatalf("withdrawals: %+v %v", ws, err)
	}
	if got := categorySum(f.periodSummary(t, A, "2026-11-01", "2026-11-30"), "groceries"); !got.Equal(cd("-20.00")) {
		t.Fatalf("groceries = %s", got)
	}
}
