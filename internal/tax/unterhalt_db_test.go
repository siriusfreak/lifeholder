package tax

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taskport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeUHTasks records the to-dos the register opens and closes.
type fakeUHTasks struct {
	mu     sync.Mutex
	open   map[string]taskport.NewTask
	closed []string
}

func (f *fakeUHTasks) CreateTask(_ context.Context, _ scope.Scope, t taskport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open == nil {
		f.open = map[string]taskport.NewTask{}
	}
	_, had := f.open[t.DedupeKey]
	f.open[t.DedupeKey] = t
	return uuid.New(), !had, nil
}

func (f *fakeUHTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.open[key]; !ok {
		return false, nil
	}
	delete(f.open, key)
	f.closed = append(f.closed, key)
	return true, nil
}

func (f *fakeUHTasks) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.open {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// The whole flow over a real database: detection on A's own bookings only, classification, the
// checklist to-dos, private findings, moving the amount into the joint return (B sees the amount
// and nothing else), withdrawal, and donations with the Zuwendungsbestätigung to-do.
func TestUnterhaltServiceFlow(t *testing.T) {
	f := newRegisterFixture(t)
	tasks := &fakeUHTasks{}
	f.svc.WithUnterhaltTasks(tasks)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	rs := "RS35 2600 0560 1001 6113 79"
	for m := time.January; m <= time.December; m++ {
		f.src.out = append(f.src.out, Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, m, 5),
			Amount: dec("-400"), Currency: "EUR", Name: "Petar Muster", CounterpartyIBAN: rs, Purpose: "Unterhalt"})
	}
	// B's own transfer abroad and A's donations.
	f.src.out = append(f.src.out,
		Outflow{ID: uuid.New(), OwnerID: b.UserID, BookingDate: day(2025, 2, 1), Amount: dec("-900"), Currency: "EUR",
			Name: "Olena Kovalenko", CounterpartyIBAN: "UA22 3052 9900 0002 6001 2345 6789 0"},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 4, 2), Amount: dec("-50"), Currency: "EUR",
			Name: "UNICEF Deutschland", Shared: true},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 5, 2), Amount: dec("-500"), Currency: "EUR",
			Name: "Tierheim Berlin e.V.", Purpose: "Spende"})

	st, err := f.svc.RefreshUnterhalt(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if st.Payments != 12 || st.Donations != 2 {
		t.Fatalf("stats %+v", st)
	}
	v, err := f.svc.UnterhaltOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Recipients) != 1 || v.Recipients[0].Status != RecipientCandidate || v.Recipients[0].IBANCountry != "RS" ||
		v.Recipients[0].Country != "RS" || len(v.Payments) != 12 {
		t.Fatalf("A's register %+v / %d payments", v.Recipients, len(v.Payments))
	}
	rid := v.Recipients[0].ID
	// B sees nothing of A's register, and cannot touch it.
	vb, err := f.svc.UnterhaltOverview(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(vb.Recipients) != 0 || len(vb.Payments) != 0 {
		t.Fatalf("B sees A's register: %+v", vb.Recipients)
	}
	for _, d := range vb.Donations {
		if d.Payee == "Tierheim Berlin e.V." {
			t.Fatal("B sees A's private donation")
		}
	}
	if len(vb.Donations) != 1 {
		t.Fatalf("B sees the shared account's donation only: %d", len(vb.Donations))
	}
	if err := f.svc.UpdateUnterhaltRecipient(ctx, b, 2025, rid, RecipientPatch{Status: ptr(RecipientDismissed)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B updates A's recipient: %v", err)
	}
	if _, err := f.svc.AcceptUnterhalt(ctx, b, 2025, rid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B accepts A's Unterhalt: %v", err)
	}

	// A classifies: a parent abroad, retired, assets fine.
	rel := RelParent
	if err := f.svc.UpdateUnterhaltRecipient(ctx, a, 2025, rid, RecipientPatch{Status: ptr(RecipientConfirmed),
		Relation: &rel, BirthYear: ptr(1948), AssetsOK: ptr(ptr(true))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptUnterhalt(ctx, a, 2025, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown recipient: %v", err)
	}
	// No wage data in the fixture: without a net income the Opfergrenze cannot be applied and the
	// amount cannot be moved yet.
	if _, err := f.svc.AcceptUnterhalt(ctx, a, 2025, rid); !errors.Is(err, ErrUnterhaltNotReady) {
		t.Fatalf("accept without a net income: %v", err)
	}
	if err := f.svc.SetUnterhaltSettings(ctx, a, UnterhaltSettings{Year: 2025, NetIncomeEUR: ptr(dec("40000"))}); err != nil {
		t.Fatal(err)
	}
	v, _ = f.svc.UnterhaltOverview(ctx, a, 2025)
	g := v.Result.Groups[0]
	// RS: Ländergruppe 3 → 6,048 €; 4,800 € sent.
	if g.Laendergruppe != 3 || !g.Hoechst.Equal(dec("6048")) || !g.Final.Equal(dec("4800")) {
		t.Fatalf("group %+v", g)
	}
	keys := tasks.keys()
	if len(keys) != 4 { // erklaerung, proof, beduerftig + the Zuwendungsbestätigung
		t.Fatalf("tasks %v", keys)
	}
	for _, k := range keys {
		// Due is the filing deadline; 31.07.2026 has passed on the fixture's today, so none.
		if tk := tasks.open[k]; tk.Visibility != scope.Private || tk.Due != nil {
			t.Fatalf("task %+v", tk)
		}
	}
	if err := f.svc.SetUnterhaltYear(ctx, a, 2025, rid, UnterhaltYearPatch{Erklaerung: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tasks.closed, unterhaltTaskKey(2025, rid, "erklaerung")) {
		t.Fatalf("ticking the Unterhaltserklärung closes its to-do: %v", tasks.closed)
	}

	// Findings: A's are private; B's evaluation says nothing about A's transfers.
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	fa, _, err := f.svc.Findings(ctx, a, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range fa {
		if x.RuleID == "R086" || x.RuleID == "R087" {
			n++
			if x.Visibility != scope.Private || x.Form != FormUnterhalt {
				t.Fatalf("finding %+v", x)
			}
		}
	}
	if n != 2 {
		t.Fatalf("A's Unterhalt findings %d", n)
	}
	if _, err := f.svc.Evaluate(ctx, b, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	fb, _, _ := f.svc.Findings(ctx, b, 2025, true)
	for _, x := range fb {
		if x.RuleID >= "R085" && x.RuleID <= "R087" {
			t.Fatalf("B sees %s", x.RuleID)
		}
		if strings.Contains(x.Params["label"], "Petar") || strings.Contains(x.Params["payee"], "Tierheim") {
			t.Fatalf("B's finding leaks: %+v", x.Params)
		}
	}

	// A moves the amount into the joint return: B sees one household item with the amount only.
	it, err := f.svc.AcceptUnterhalt(ctx, a, 2025, rid)
	if err != nil {
		t.Fatal(err)
	}
	if it.Visibility != scope.Household || !it.Amount.Equal(dec("4800")) || it.Category != CatUnterhalt ||
		strings.Contains(it.Description, "Petar") {
		t.Fatalf("item %+v", it)
	}
	itemsB, err := f.svc.Items(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	var seen *Item
	for i := range itemsB {
		if itemsB[i].Category == CatUnterhalt {
			seen = &itemsB[i]
		}
	}
	if seen == nil || len(seen.Evidence) != 0 || !seen.Amount.Equal(dec("4800")) {
		t.Fatalf("B's view of the item %+v", seen)
	}
	// Accepting again keeps one item; the sheet shows it on Anlage Unterhalt for A.
	if _, err := f.svc.AcceptUnterhalt(ctx, a, 2025, rid); err != nil {
		t.Fatal(err)
	}
	sheet, _, err := f.svc.Sheet(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(sheet.Lines, func(l SheetLine) bool {
		return l.Form == FormUnterhalt && l.Value == "4800.00" && l.Person != nil && *l.Person == a.UserID
	}) {
		t.Fatal("Anlage Unterhalt line missing in B's sheet")
	}
	if err := f.svc.WithdrawUnterhalt(ctx, b, 2025, rid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B withdraws A's amount: %v", err)
	}
	if err := f.svc.WithdrawUnterhalt(ctx, a, 2025, rid); err != nil {
		t.Fatal(err)
	}
	itemsB, _ = f.svc.Items(ctx, b, 2025)
	if slices.ContainsFunc(itemsB, func(i Item) bool { return i.Category == CatUnterhalt }) {
		t.Fatal("withdrawn item still in the return")
	}

	// Cash typed by hand is kept but never counts; a re-refresh keeps A's decisions.
	if _, err := f.svc.AddUnterhaltPayment(ctx, a, 2025, UnterhaltPayment{RecipientID: rid, BookingDate: day(2025, 12, 20),
		AmountEUR: dec("1000"), Channel: ChannelCash}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RefreshUnterhalt(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	v, _ = f.svc.UnterhaltOverview(ctx, a, 2025)
	if v.Recipients[0].Status != RecipientConfirmed || v.Recipients[0].Relation != RelParent || len(v.Payments) != 13 {
		t.Fatalf("after re-refresh %+v, %d payments", v.Recipients[0], len(v.Payments))
	}
	if g := v.Result.Groups[0]; !g.Excluded.Equal(dec("1000")) || !g.Final.Equal(dec("4800")) {
		t.Fatalf("cash counted: %+v", g)
	}

	// Donations: the 500 € one without a receipt has a to-do; dismissing it closes the to-do.
	var big Donation
	for _, d := range v.Donations {
		if d.AmountEUR.Equal(dec("500")) {
			big = d
		}
	}
	if big.ID == uuid.Nil || big.Visibility != scope.Private {
		t.Fatalf("donations %+v", v.Donations)
	}
	key := unterhaltTaskKey(2025, big.TransactionID, "zuwendungsbestaetigung")
	if _, ok := tasks.open[key]; !ok {
		t.Fatalf("no Zuwendungsbestätigung to-do: %v", tasks.keys())
	}
	if _, err := f.svc.SetDonationStatus(ctx, b, big.ID, DonationDismissed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B dismisses A's donation: %v", err)
	}
	if _, err := f.svc.SetDonationStatus(ctx, a, big.ID, DonationDismissed); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.syncUnterhaltTasks(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	if _, ok := tasks.open[key]; ok {
		t.Fatal("dismissed donation keeps its to-do")
	}

	// A detected recipient is dismissed, not deleted; a manual one can be deleted.
	if err := f.svc.DeleteUnterhaltRecipient(ctx, a, 2025, rid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("delete detected: %v", err)
	}
	mid, err := f.svc.CreateUnterhaltRecipient(ctx, a, 2025, "Oma", RecipientPatch{Relation: ptr(RelGrandparent), Country: ptr("kz")})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteUnterhaltRecipient(ctx, a, 2025, mid); err != nil {
		t.Fatal(err)
	}

	// Regression: a person joining an accepted household updates the same item, never a second one;
	// dismissing or deleting a person takes the amount out of the return in the same step.
	countItems := func() []Item {
		items, err := f.svc.Items(ctx, b, 2025)
		if err != nil {
			t.Fatal(err)
		}
		var out []Item
		for _, i := range items {
			if i.Category == CatUnterhalt {
				out = append(out, i)
			}
		}
		return out
	}
	if err := f.svc.UpdateUnterhaltRecipient(ctx, a, 2025, rid, RecipientPatch{HouseholdGroup: ptr("eltern")}); err != nil {
		t.Fatal(err)
	}
	first, err := f.svc.AcceptUnterhalt(ctx, a, 2025, rid)
	if err != nil {
		t.Fatal(err)
	}
	for range 4 { // a new member's random id sorts below the first one about half the time
		vid, err := f.svc.CreateUnterhaltRecipient(ctx, a, 2025, "Vater", RecipientPatch{Relation: ptr(RelParent),
			Country: ptr("RS"), BirthYear: ptr(1946), AssetsOK: ptr(ptr(true)), HouseholdGroup: ptr("eltern")})
		if err != nil {
			t.Fatal(err)
		}
		it, err := f.svc.AcceptUnterhalt(ctx, a, 2025, vid)
		if err != nil {
			t.Fatal(err)
		}
		if got := countItems(); len(got) != 1 || it.ID != first.ID {
			t.Fatalf("items after a person joined: %d (item %s, first %s)", len(got), it.ID, first.ID)
		}
		if err := f.svc.DeleteUnterhaltRecipient(ctx, a, 2025, vid); err != nil {
			t.Fatal(err)
		}
		if got := countItems(); len(got) != 0 {
			t.Fatalf("deleting a person leaves %d items", len(got))
		}
		if first, err = f.svc.AcceptUnterhalt(ctx, a, 2025, rid); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.UpdateUnterhaltRecipient(ctx, a, 2025, rid, RecipientPatch{Status: ptr(RecipientDismissed)}); err != nil {
		t.Fatal(err)
	}
	if got := countItems(); len(got) != 0 {
		t.Fatalf("dismissing the person leaves %d items", len(got))
	}
}

// Review: a donation from a shared account whose account turns private takes its R088 suggestion
// out of the spouse's view: at once (DonationDerived, in finance's transaction) and on the next
// evaluation even without it (a private draft narrows the caller's suggested household item).
func TestDonationSuggestionFollowsAccount(t *testing.T) {
	for _, viaDerived := range []bool{true, false} {
		f := newRegisterFixture(t)
		ctx := context.Background()
		a, b := f.hh.A, f.hh.B
		o := Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 6, 3), Amount: dec("-600"), Currency: "EUR",
			Name: "Aerzte ohne Grenzen", Purpose: "Spende", Shared: true}
		f.src.out = append(f.src.out, o)
		refresh := func() {
			t.Helper()
			if _, err := f.svc.RefreshUnterhalt(ctx, a, 2025); err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
				t.Fatal(err)
			}
		}
		spende := func(s scope.Scope) *Item {
			t.Helper()
			items, err := f.svc.Items(ctx, s, 2025)
			if err != nil {
				t.Fatal(err)
			}
			for i := range items {
				if items[i].Origin == "rule:R088" {
					return &items[i]
				}
			}
			return nil
		}
		refresh()
		if it := spende(b); it == nil || it.Visibility != scope.Household {
			t.Fatalf("B before: %+v", it)
		}
		f.src.out[0].Shared = false
		if viaDerived {
			if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
				return (DonationDerived{Donations: taxunterhalt.Store{}}).SetSubjectsVisibility(ctx, tx, memberTransaction, []uuid.UUID{o.ID}, scope.Private)
			}); err != nil {
				t.Fatal(err)
			}
		} else {
			refresh()
		}
		if it := spende(b); it != nil {
			t.Errorf("derived=%v: B still sees %q", viaDerived, it.Description)
		}
		if it := spende(a); it == nil || it.Visibility != scope.Private {
			t.Errorf("derived=%v: A's suggestion %+v", viaDerived, it)
		}
		if viaDerived {
			if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
				return (DonationDerived{Donations: taxunterhalt.Store{}}).DeleteSubjects(ctx, tx, memberTransaction, []uuid.UUID{o.ID})
			}); err != nil {
				t.Fatal(err)
			}
			if it := spende(a); it != nil {
				t.Errorf("suggestion of a deleted booking: %+v", it)
			}
		}
	}
}
