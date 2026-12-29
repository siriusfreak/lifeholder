package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const reconIBAN = "DE02120300000000202051"

type camtRow struct {
	day    string
	amount string // signed
	name   string
	ref    string
}

// camtFile is a minimal CAMT.053 statement of reconIBAN with a closing balance.
func camtFile(closing, closingDay string, entries ...camtRow) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02"><BkToCstmrStmt><GrpHdr><MsgId>1</MsgId></GrpHdr><Stmt><Id>S</Id>
<Acct><Id><IBAN>` + reconIBAN + `</IBAN></Id><Ccy>EUR</Ccy></Acct>`)
	ind := "CRDT"
	if strings.HasPrefix(closing, "-") {
		ind, closing = "DBIT", closing[1:]
	}
	fmt.Fprintf(&b, `<Bal><Tp><CdOrPrtry><Cd>CLBD</Cd></CdOrPrtry></Tp><Amt Ccy="EUR">%s</Amt><CdtDbtInd>%s</CdtDbtInd><Dt><Dt>%s</Dt></Dt></Bal>`,
		closing, ind, closingDay)
	for _, e := range entries {
		amt, ind := e.amount, "CRDT"
		if strings.HasPrefix(amt, "-") {
			amt, ind = amt[1:], "DBIT"
		}
		fmt.Fprintf(&b, `<Ntry><Amt Ccy="EUR">%s</Amt><CdtDbtInd>%s</CdtDbtInd><Sts>BOOK</Sts><BookgDt><Dt>%s</Dt></BookgDt>
<AcctSvcrRef>%s</AcctSvcrRef><NtryDtls><TxDtls><RltdPties><Cdtr><Nm>%s</Nm></Cdtr></RltdPties><RmtInf><Ustrd>%s</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>`,
			amt, ind, e.day, e.ref, e.name, e.name)
	}
	b.WriteString(`</Stmt></BkToCstmrStmt></Document>`)
	return []byte(b.String())
}

func (f *fixture) importCAMT(t *testing.T, s scope.Scope, name string, data []byte, vis scope.Visibility) Import {
	t.Helper()
	im, _, err := f.svc.Import(context.Background(), s, ImportInput{Filename: name, Data: data, Visibility: vis})
	if err != nil {
		t.Fatal(err)
	}
	return im
}

func rday(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func mustReconcile(t *testing.T, rs *ReconcileService, s scope.Scope, in ReconcileInput) Reconciliation {
	t.Helper()
	r, err := rs.Reconcile(context.Background(), s, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func problemStatus(err error) int {
	pr, ok := errProblem(err)
	if !ok {
		return 0
	}
	return pr.status
}

// Acceptance (§9.56): a CAMT import offers a one-click reconciliation; editing a locked booking
// answers 409 until it is unlocked with a reason.
func TestReconcileCAMTLocksBookings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	tasks := &fakeTasks{}
	rs := NewReconcileService(f.svc, tasks)

	im := f.importCAMT(t, A, "nov1.xml", camtFile("955.00", "2026-11-10",
		camtRow{"2026-11-02", "1000.00", "Arbeitgeber GmbH", "R1"},
		camtRow{"2026-11-05", "-45.00", "REWE Markt", "R2"}), scope.Private)

	sg, err := rs.Suggest(ctx, A, im.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if sg.Source != "camt" || sg.ImportID == nil || *sg.ImportID != im.ID || sg.Statement == nil ||
		!sg.Statement.Equal(dd("955.00")) || !sg.AsOf.Equal(rday("2026-11-10")) || sg.LockedThrough != nil {
		t.Fatalf("suggestion %+v", sg)
	}
	// One click: the suggestion as is.
	r := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: sg.AsOf, Statement: *sg.Statement, ImportID: sg.ImportID})
	if r.Status != ReconcileMatched || r.Source != "camt" || r.Bookings != 2 || !r.Total.Equal(dd("955.00")) || !r.ByMe {
		t.Fatalf("reconciliation %+v", r)
	}

	rewe := f.find(t, A, im.AccountID, "-45.00")
	_, _, err = f.svc.Categorize(ctx, A, rewe.ID, CategoryChange{Category: "groceries.supermarket"})
	if !errors.Is(err, ErrLocked) || problemStatus(err) != http.StatusConflict {
		t.Fatalf("categorize locked: %v", err)
	}
	// The trigger keeps amount and day, and the booking cannot be deleted.
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET amount = -46 WHERE id = $1`, rewe.ID)
		return err
	})
	if !isLockViolation(err) || problemStatus(err) != http.StatusConflict {
		t.Fatalf("amount change: %v", err)
	}
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, rewe.ID)
		return err
	})
	if !isLockViolation(err) {
		t.Fatalf("delete: %v", err)
	}
	// A split is refused too.
	if _, err := NewSplitService(f.svc, nil).SetTransactionSplit(ctx, A, rewe.ID, SplitInput{Parts: []SplitPart{
		{Category: "groceries.supermarket", Amount: dd("-20.00"), ItemIndex: -1}, {Category: "groceries.drugstore", Amount: dd("-25.00"), ItemIndex: -1}}}); !errors.Is(err, ErrLocked) {
		t.Fatalf("split locked: %v", err)
	}

	lock, err := rs.TransactionLock(ctx, A, rewe.ID)
	if err != nil || !lock.Locked || lock.AsOf == nil || !lock.AsOf.Equal(rday("2026-11-10")) || !lock.CanEdit {
		t.Fatalf("lock %+v %v", lock, err)
	}
	if _, err := rs.UnlockTransaction(ctx, A, rewe.ID, "  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unlock without reason: %v", err)
	}
	lock, err = rs.UnlockTransaction(ctx, A, rewe.ID, "Kategorie korrigieren")
	if err != nil || lock.Locked || lock.Unlocked == nil || lock.Unlocked.Reason != "Kategorie korrigieren" || !lock.Unlocked.ByMe {
		t.Fatalf("unlocked %+v %v", lock, err)
	}
	if _, _, err := f.svc.Categorize(ctx, A, rewe.ID, CategoryChange{Category: "groceries.supermarket"}); err != nil {
		t.Fatalf("categorize unlocked: %v", err)
	}
	if lock, err = rs.RelockTransaction(ctx, A, rewe.ID); err != nil || !lock.Locked {
		t.Fatalf("relock %+v %v", lock, err)
	}
	if _, _, err := f.svc.Categorize(ctx, A, rewe.ID, CategoryChange{Category: "groceries.drugstore"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("categorize relocked: %v", err)
	}
	kinds := f.eventKinds(t, A, rewe.ID)
	if strings.Count(strings.Join(kinds, ","), KindTxLockChanged) != 2 {
		t.Fatalf("events %v", kinds)
	}

	// The next statement checks against the checkpoint: 955 + 12.50 − 20 = 947.50.
	im2 := f.importCAMT(t, A, "nov2.xml", camtFile("947.50", "2026-11-20",
		camtRow{"2026-11-12", "12.50", "Anna Beispiel", "R3"},
		camtRow{"2026-11-18", "-20.00", "DB Vertrieb", "R4"}), scope.Private)
	if im2.AccountID != im.AccountID {
		t.Fatal("second statement made a new account")
	}
	// A wrong figure is a mismatch with a to-do, and locks nothing.
	bad := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: rday("2026-11-20"), Statement: dd("950.00")})
	if bad.Status != ReconcileMismatch || bad.Basis != BasisCheckpoint || !bad.Difference().Equal(dd("2.50")) {
		t.Fatalf("mismatch %+v", bad)
	}
	if len(tasks.tasks) != 1 || !strings.Contains(tasks.tasks[reconcileTaskKey(bad.ID)].Title, "не сходится") {
		t.Fatalf("to-dos %+v", tasks.tasks)
	}
	db := f.find(t, A, im.AccountID, "-20.00")
	if _, _, err := f.svc.Categorize(ctx, A, db.ID, CategoryChange{Category: "mobility.public_transport"}); err != nil {
		t.Fatalf("a mismatch locked: %v", err)
	}
	good := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: rday("2026-11-20"), Statement: dd("947.50")})
	if good.Status != ReconcileMatched || good.Basis != BasisCheckpoint || good.Bookings != 4 {
		t.Fatalf("matched %+v", good)
	}
	if !tasks.closed[reconcileTaskKey(bad.ID)] {
		t.Fatal("the mismatch to-do was not closed")
	}
	if _, _, err := f.svc.Categorize(ctx, A, db.ID, CategoryChange{Category: "mobility.rail"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("second checkpoint does not lock: %v", err)
	}

	// A booking stored late inside the locked period shows as drift.
	acct := Account{ID: im.AccountID, OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private, Currency: "EUR"}
	f.ingest(t, A, acct, raw("2026-11-15", "-3.00", "Bäckerei", "Brötchen"))
	list, err := rs.List(ctx, A, &im.AccountID, 0)
	if err != nil || len(list) != 3 {
		t.Fatalf("list %d %v", len(list), err)
	}
	if !list[0].Drift.Equal(dd("-3.00")) || list[0].DriftCount != 1 || !list[2].Drift.IsZero() {
		t.Fatalf("drift %+v / %+v", list[0], list[2])
	}

	// Taking the checkpoints back unlocks.
	if _, err := rs.Unlock(ctx, A, good.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unlock without reason: %v", err)
	}
	for _, id := range []uuid.UUID{good.ID, r.ID} {
		u, err := rs.Unlock(ctx, A, id, "Kontoauszug falsch gelesen")
		if err != nil || u.Status != ReconcileUnlocked || u.UnlockReason == "" || u.UnlockedAt == nil {
			t.Fatalf("unlock %+v %v", u, err)
		}
	}
	if _, _, err := f.svc.Categorize(ctx, A, db.ID, CategoryChange{Category: "mobility.rail"}); err != nil {
		t.Fatalf("after unlocking the checkpoints: %v", err)
	}

	// Locked bookings do not keep the account from being deleted.
	mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: rday("2026-11-20"), Statement: dd("944.50")})
	if err := f.svc.DeleteAccount(ctx, A, im.AccountID); err != nil {
		t.Fatalf("delete account: %v", err)
	}
}

// The spouse meets the lock on a shared account, may unlock it with a reason (both see why), and
// never sees the owner's private account's checkpoints.
func TestReconcileSharedAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	rs := NewReconcileService(f.svc, nil)
	joint := f.account(t, A, "DE89370400440532013000", scope.Household)
	private := f.account(t, A, "DE75512108001245126199", scope.Private)
	f.ingest(t, A, joint, raw("2026-11-03", "-80.00", "IKEA", "Regal"), raw("2026-11-04", "2000.00", "Gehalt", "Gehalt"))
	f.ingest(t, A, private, raw("2026-11-03", "-5.00", "Kiosk", "Zeitung"))

	// No balance known: the sum of all bookings is the basis.
	sg, err := rs.Suggest(ctx, B, joint.ID)
	if err != nil || sg.Basis != BasisZero || !sg.Computed.Equal(dd("1920.00")) || sg.Statement != nil {
		t.Fatalf("suggest %+v %v", sg, err)
	}
	r := mustReconcile(t, rs, B, ReconcileInput{AccountID: joint.ID, AsOf: rday("2026-11-05"), Statement: dd("1920")})
	if r.Status != ReconcileMatched || !r.Shared {
		t.Fatalf("spouse reconciled %+v", r)
	}
	ikea := f.find(t, A, joint.ID, "-80.00")
	if _, _, err := f.svc.Categorize(ctx, A, ikea.ID, CategoryChange{Category: "housing.furnishing"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("owner on the spouse's checkpoint: %v", err)
	}
	if _, err := rs.UnlockTransaction(ctx, B, ikea.ID, "Möbel für das Arbeitszimmer"); err != nil {
		t.Fatal(err)
	}
	lock, err := rs.TransactionLock(ctx, A, ikea.ID)
	if err != nil || lock.Locked || lock.Unlocked == nil || lock.Unlocked.ByMe || lock.Unlocked.Reason != "Möbel für das Arbeitszimmer" {
		t.Fatalf("owner sees %+v %v", lock, err)
	}
	if _, _, err := f.svc.Categorize(ctx, A, ikea.ID, CategoryChange{Category: "housing.furnishing"}); err != nil {
		t.Fatal(err)
	}

	// The owner's private account: the spouse cannot reconcile or see it.
	if _, err := rs.Reconcile(ctx, B, ReconcileInput{AccountID: private.ID, AsOf: rday("2026-11-05"), Statement: dd("-5")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse on a private account: %v", err)
	}
	mustReconcile(t, rs, A, ReconcileInput{AccountID: private.ID, AsOf: rday("2026-11-05"), Statement: dd("-5")})
	list, err := rs.List(ctx, B, nil, 0)
	if err != nil || len(list) != 1 || list[0].AccountID != joint.ID {
		t.Fatalf("spouse lists %+v %v", list, err)
	}
	// Sharing the private account carries its checkpoint along: the spouse meets the lock.
	if _, err := f.svc.UpdateAccount(ctx, A, private.ID, AccountPatch{Visibility: ptr(scope.Household)}); err != nil {
		t.Fatal(err)
	}
	kiosk := f.find(t, B, private.ID, "-5.00")
	if _, _, err := f.svc.Categorize(ctx, B, kiosk.ID, CategoryChange{Category: "leisure.hobbies"}); !errors.Is(err, ErrLocked) {
		t.Fatalf("spouse on a newly shared locked booking: %v", err)
	}
	if list, _ := rs.List(ctx, B, nil, 0); len(list) != 2 {
		t.Fatalf("spouse lists %d after sharing", len(list))
	}
}

func TestReconcileValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	rs := NewReconcileService(f.svc, nil)
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	for _, in := range []ReconcileInput{
		{AccountID: a.ID},
		{AccountID: a.ID, AsOf: t0.AddDate(0, 0, 5), Statement: dd("1")},
		{AccountID: a.ID, AsOf: rday("2026-11-01"), Statement: dd("1.005")},
		{AccountID: a.ID, AsOf: rday("2026-11-01"), Statement: dd("1"), ImportID: ptr(uuid.New())},
	} {
		if _, err := rs.Reconcile(ctx, A, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := rs.Reconcile(ctx, A, ReconcileInput{AccountID: uuid.New(), AsOf: rday("2026-11-01")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown account: %v", err)
	}
}

// The booking states the tax module's filed guard compares.
func TestBookingStates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE89370400440532013000", scope.Household)
	private := f.account(t, A, "DE75512108001245126199", scope.Private)
	f.ingest(t, A, joint, raw("2026-11-03", "-80.00", "IKEA", "Regal"))
	f.ingest(t, A, private, raw("2026-11-03", "-5.00", "Kiosk", "Zeitung"))
	ikea, kiosk := f.find(t, A, joint.ID, "-80.00"), f.find(t, A, private.ID, "-5.00")
	f.setCategory(t, A, ikea.ID, "housing.furnishing")
	r := bookingStateReader{db: f.db}
	var _ port.BookingStates = r
	got, err := r.BookingStates(ctx, B, []uuid.UUID{ikea.ID, kiosk.ID})
	if err != nil || len(got) != 1 || got[0].ID != ikea.ID || !got[0].Shared || got[0].Fields["category"] != "housing.furnishing" ||
		got[0].Fields["amount"] != "-80.00" || got[0].Fields["date"] != "2026-11-03" || !strings.Contains(got[0].Label, "IKEA") {
		t.Fatalf("spouse states %+v %v", got, err)
	}
	if got, _ := r.BookingStates(ctx, A, []uuid.UUID{ikea.ID, kiosk.ID}); len(got) != 2 {
		t.Fatalf("owner states %d", len(got))
	}
}

func ptr[T any](v T) *T { return &v }

var _ = decimal.Zero

// withOpening adds an opening balance (OPBD or PRCD) to a camtFile statement.
func withOpening(file []byte, typ, amount, day string) []byte {
	bal := fmt.Sprintf(`<Bal><Tp><CdOrPrtry><Cd>%s</Cd></CdOrPrtry></Tp><Amt Ccy="EUR">%s</Amt><CdtDbtInd>CRDT</CdtDbtInd><Dt><Dt>%s</Dt></Dt></Bal>`,
		typ, amount, day)
	return []byte(strings.Replace(string(file), "</Acct>", "</Acct>"+bal, 1))
}

// Regression (review of §9.56): the first reconciliation never starts from the closing balance it
// is checked against. A file whose entries do not add up to its closing balance is a mismatch; the
// file's own opening balance is the basis when there is one.
func TestReconcileFirstCheckpointNotCircular(t *testing.T) {
	ctx := context.Background()
	entries := []camtRow{{"2026-11-02", "1000.00", "Arbeitgeber GmbH", "R1"}, {"2026-11-05", "-45.00", "REWE Markt", "R2"}}
	cases := []struct {
		name   string
		file   []byte
		basis  string
		status ReconcileStatus
	}{
		{"no opening", camtFile("5000.00", "2026-11-10", entries...), BasisZero, ReconcileMismatch},
		{"opening adds up", withOpening(camtFile("5000.00", "2026-11-10", entries...), "OPBD", "4045.00", "2026-11-01"), BasisOpening, ReconcileMatched},
		{"previous close adds up", withOpening(camtFile("5000.00", "2026-11-10", entries...), "PRCD", "4045.00", "2026-10-31"), BasisOpening, ReconcileMatched},
		{"entry missing", withOpening(camtFile("5000.00", "2026-11-10", entries...), "OPBD", "4000.00", "2026-11-01"), BasisOpening, ReconcileMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			A := f.hh.A
			rs := NewReconcileService(f.svc, &fakeTasks{})
			im := f.importCAMT(t, A, "s.xml", c.file, scope.Private)
			sg, err := rs.Suggest(ctx, A, im.AccountID)
			if err != nil || sg.Statement == nil {
				t.Fatalf("suggest %+v %v", sg, err)
			}
			r := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: sg.AsOf, Statement: *sg.Statement, ImportID: sg.ImportID})
			if r.Status != c.status || r.Basis != c.basis {
				t.Fatalf("got %s/%s computed %s, want %s/%s", r.Status, r.Basis, r.Computed, c.status, c.basis)
			}
			if c.status == ReconcileMismatch {
				rewe := f.find(t, A, im.AccountID, "-45.00")
				if _, _, err := f.svc.Categorize(ctx, A, rewe.ID, CategoryChange{Category: "groceries.supermarket"}); err != nil {
					t.Fatalf("a mismatch locked: %v", err)
				}
			}
		})
	}
}

// Regression (review of §9.56): applying a rule and undoing an action are a person's changes, so
// they leave locked bookings alone until the checkpoint is taken back.
func TestReconcileLockStopsRuleApplyAndRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	rs := NewReconcileService(f.svc, &fakeTasks{})
	im := f.importCAMT(t, A, "nov1.xml", camtFile("955.00", "2026-11-10",
		camtRow{"2026-11-02", "1000.00", "Arbeitgeber GmbH", "R1"},
		camtRow{"2026-11-05", "-45.00", "REWE Markt", "R2"}), scope.Private)
	salary := f.find(t, A, im.AccountID, "1000.00")

	// An action sets the salary's category before the lock.
	act := SetCategoryAction{svc: f.svc}
	proposal := uuid.New()
	params, _ := json.Marshal(SetCategoryParams{TransactionID: salary.ID, Category: "income.salary"})
	var result json.RawMessage
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		result, err = act.Execute(ctx, actions.Run{ProposalID: proposal, Scope: A, Params: params, Tx: tx})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	r := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: rday("2026-11-10"), Statement: dd("955.00")})
	if r.Status != ReconcileMatched {
		t.Fatalf("reconciliation %+v", r)
	}
	rule, err := f.svc.CreateRule(ctx, A, Rule{Field: FieldPurpose, Op: OpRegex, Value: `rewe`, Direction: DirDebit,
		CategoryKey: "groceries.drugstore"})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.ApplyRule(ctx, A, rule.ID); err != nil || n != 0 {
		t.Fatalf("apply on a locked booking = %d %v", n, err)
	}
	if got := f.find(t, A, im.AccountID, "-45.00"); got.CategoryKey == "groceries.drugstore" {
		t.Fatalf("rule changed a locked booking: %+v", got)
	}
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return act.Revert(ctx, actions.Run{ProposalID: proposal, Scope: A, Tx: tx}, result)
	})
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("revert on a locked booking: %v", err)
	}
	if got := f.find(t, A, im.AccountID, "1000.00"); got.CategoryKey != "income.salary" {
		t.Fatalf("revert changed a locked booking: %+v", got)
	}

	// Taken back, both work again.
	if _, err := rs.Unlock(ctx, A, r.ID, "Regel anwenden"); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.ApplyRule(ctx, A, rule.ID); err != nil || n != 1 {
		t.Fatalf("apply after unlock = %d %v", n, err)
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return act.Revert(ctx, actions.Run{ProposalID: proposal, Scope: A, Tx: tx}, result)
	}); err != nil {
		t.Fatalf("revert after unlock: %v", err)
	}
}
