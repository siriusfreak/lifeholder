package shipments

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	decontracts "github.com/siriusfreak/lifeholder/packs/de/regimes/contracts"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dec(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

// deSale are the German terms after a purchase.
var deSale = decontracts.Law{}.Sale()

func TestWarrantyFrom(t *testing.T) {
	w := WarrantyFrom(deBE.Rules, deSale, day("2026-03-10"), 36)
	if w.WithdrawalUntil != day("2026-03-24") || w.PresumptionUntil != day("2027-03-10") || w.WarrantyUntil != day("2028-03-10") ||
		w.GarantieUntil == nil || *w.GarantieUntil != day("2029-03-10") {
		t.Fatalf("dates: %+v", w)
	}
	// 14 days after a Saturday is a Saturday: the Widerruf period ends on the Monday (§193 BGB).
	w = WarrantyFrom(deBE.Rules, deSale, day("2026-11-07"), 0)
	if w.WithdrawalUntil != day("2026-11-23") || w.GarantieUntil != nil {
		t.Fatalf("weekend: %+v", w)
	}
	// 29 February + 1 year → 28 February (§188 Abs. 3 BGB); +2 years 28.02.2030 is a Thursday.
	w = WarrantyFrom(deBE.Rules, deSale, day("2028-02-29"), 0)
	if w.PresumptionUntil != day("2029-02-28") || w.WarrantyUntil != day("2030-02-28") {
		t.Fatalf("leap: %+v", w)
	}
}

func TestPickRefund(t *testing.T) {
	r := Return{StartedOn: day("2026-10-01"), Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", ExpectedAmount: dec("24.90"),
		Currency: "EUR"}
	credit := func(id int, date, amount, name, purpose string) finport.Booking {
		return finport.Booking{ID: uuid.NewSHA1(uuid.Nil, []byte{byte(id)}), BookingDate: day(date), Amount: *dec(amount),
			Currency: "EUR", Name: name, Purpose: purpose}
	}
	tests := []struct {
		name    string
		credits []finport.Booking
		want    int // index in credits, -1 = none
	}{
		{"order number wins", []finport.Booking{credit(1, "2026-10-05", "24.90", "AMAZON PAYMENTS", "Erstattung"),
			credit(2, "2026-10-10", "24.90", "AMAZON PAYMENTS", "Gutschrift 302-1234567-7654321")}, 1},
		{"merchant and amount", []finport.Booking{credit(1, "2026-10-12", "24.90", "Amazon EU S.a.r.l.", "Rueckerstattung")}, 0},
		{"wrong amount", []finport.Booking{credit(1, "2026-10-12", "19.90", "Amazon EU S.a.r.l.", "Rueckerstattung")}, -1},
		{"another merchant", []finport.Booking{credit(1, "2026-10-12", "24.90", "Zalando SE", "Gutschrift")}, -1},
		{"too late", []finport.Booking{credit(1, "2026-11-15", "24.90", "Amazon", "Erstattung")}, -1},
		{"before the return", []finport.Booking{credit(1, "2026-09-20", "24.90", "Amazon", "Erstattung")}, -1},
		{"a debit", []finport.Booking{credit(1, "2026-10-12", "-24.90", "Amazon", "Kauf")}, -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, ok := pickRefund(r, nil, tc.credits, map[uuid.UUID]bool{})
			if tc.want < 0 {
				if ok {
					t.Fatalf("picked %+v", p.booking)
				}
				return
			}
			if !ok || p.booking.ID != tc.credits[tc.want].ID {
				t.Fatalf("got %+v %v", p.booking, ok)
			}
		})
	}
	// Announced later: the window runs 30 days from the refund mail.
	late := r
	late.RefundAnnouncedOn = ptr(day("2026-10-25"))
	if _, ok := pickRefund(late, nil, []finport.Booking{credit(1, "2026-11-15", "24.90", "Amazon", "Erstattung")}, map[uuid.UUID]bool{}); !ok {
		t.Fatal("announced window")
	}
	// No expected amount: the merchant's single credit up to the order's total.
	open := Return{StartedOn: day("2026-10-01"), Merchant: "Decathlon", Currency: "EUR"}
	o := &orderInfo{Merchant: "Decathlon", Shop: "decathlon", Total: dec("50.00")}
	if _, ok := pickRefund(open, o, []finport.Booking{credit(1, "2026-10-05", "39.99", "PayPal Europe", "Rückzahlung von Decathlon")},
		map[uuid.UUID]bool{}); !ok {
		t.Fatal("merchant-only single credit")
	}
	if _, ok := pickRefund(open, o, []finport.Booking{credit(1, "2026-10-05", "39.99", "Decathlon", ""),
		credit(2, "2026-10-06", "9.99", "Decathlon", "")}, map[uuid.UUID]bool{}); ok {
		t.Fatal("two merchant-only credits are a guess")
	}
}

func ptr[T any](v T) *T { return &v }

func TestMatchOrderForSignal(t *testing.T) {
	ordered := day("2026-09-20")
	orders := []*orderInfo{
		{ID: uuid.New(), Merchant: "Amazon.de", Shop: "amazon", Ref: "302-1111111-2222222", OrderedOn: &ordered,
			Items: []mailport.PayableItem{{Desc: "Angseen Upgraded Plant Lamp 1000W"}}},
		{ID: uuid.New(), Merchant: "Amazon.de", Shop: "amazon", Ref: "302-3333333-4444444", OrderedOn: &ordered,
			Items: []mailport.PayableItem{{Desc: "Brandson CO2 Detector Meter"}}},
	}
	got := matchOrderForSignal(mailport.ReturnSignal{OrderRef: "3021111111 2222222"}, orders)
	if got != orders[0] {
		t.Fatalf("by number: %+v", got)
	}
	got = matchOrderForSignal(mailport.ReturnSignal{Merchant: "Amazon.de", Item: "Brandson - CO2 Detector Meter",
		ReceivedAt: day("2026-10-05")}, orders)
	if got != orders[1] {
		t.Fatalf("by item: %+v", got)
	}
	if got := matchOrderForSignal(mailport.ReturnSignal{Merchant: "Zalando", Item: "Brandson CO2 Detector",
		ReceivedAt: day("2026-10-05")}, orders); got != nil {
		t.Fatalf("other merchant: %+v", got)
	}
}

func TestExpectedRefund(t *testing.T) {
	o := &orderInfo{Total: dec("60.00"), Items: []mailport.PayableItem{{Desc: "Plant Lamp", Amount: dec("40.00")},
		{Desc: "Socket Adapter", Qty: ptr(2.0), Amount: dec("20.00")}}}
	if got := expectedRefund(nil, "Socket Adapter", o); got == nil || got.StringFixed(2) != "10.00" {
		t.Fatalf("one of two: %v", got)
	}
	if got := expectedRefund(nil, "", o); got != nil {
		t.Fatalf("several items without an article: %v", got)
	}
	if got := expectedRefund(dec("12.00"), "Plant Lamp", o); got.StringFixed(2) != "12.00" {
		t.Fatalf("stated: %v", got)
	}
	if got := expectedRefund(nil, "", &orderInfo{Total: dec("9.99")}); got == nil || got.StringFixed(2) != "9.99" {
		t.Fatalf("single: %v", got)
	}
}

// fakePurchaseMail serves scripted orders and return mail per user.
type fakePurchaseMail struct {
	mu      sync.Mutex
	orders  map[uuid.UUID][]mailport.MailOrder
	signals map[uuid.UUID][]mailport.ReturnSignal
}

func (f *fakePurchaseMail) Orders(_ context.Context, s scope.Scope, _ time.Time) ([]mailport.MailOrder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.orders[s.UserID]), nil
}

func (f *fakePurchaseMail) ReturnSignals(_ context.Context, s scope.Scope, _ mailport.ReturnFilter) ([]mailport.ReturnSignal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.signals[s.UserID]), nil
}

type fakeBookings struct {
	mu   sync.Mutex
	rows map[uuid.UUID][]finport.Booking
}

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, _ finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.rows[s.UserID]), nil
}

func (f *fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fakeTasks struct {
	mu      sync.Mutex
	created map[string]tasksport.NewTask
	closed  []string
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.created[t.DedupeKey]; ok {
		return uuid.New(), false, nil
	}
	f.created[t.DedupeKey] = t
	return uuid.New(), true, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, key)
	return true, nil
}

type purchaseFixture struct {
	*fixture
	mail  *fakePurchaseMail
	books *fakeBookings
	tasks *fakeTasks
}

func newPurchaseFixture(t *testing.T) *purchaseFixture {
	f := &purchaseFixture{fixture: newFixture(t), mail: &fakePurchaseMail{orders: map[uuid.UUID][]mailport.MailOrder{},
		signals: map[uuid.UUID][]mailport.ReturnSignal{}}, books: &fakeBookings{rows: map[uuid.UUID][]finport.Booking{}},
		tasks: &fakeTasks{created: map[string]tasksport.NewTask{}}}
	f.svc.BindPurchases(PurchaseSources{Mail: f.mail, Bookings: f.books, Tasks: f.tasks})
	return f
}

func (f *purchaseFixture) sync(t *testing.T, s scope.Scope) PurchaseRun {
	t.Helper()
	run, err := f.svc.SyncPurchases(context.Background(), s)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	return run
}

func TestSyncPurchases(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	conf, ship, refundMail, startMail, lampMail := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	// A parcel announced in the order's shipping mail, delivered on 2026-10-02.
	at := day("2026-10-02").Add(14 * time.Hour)
	if _, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "TBA123456789012", Carrier: "amazon_logistics",
		Status: "delivered", At: &at, EmailID: ship}); err != nil {
		t.Fatal(err)
	}
	f.mail.orders[A.UserID] = []mailport.MailOrder{
		{ExtractionID: uuid.New(), EmailID: conf, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Total: dec("64.90"),
			Currency: "EUR", OrderedOn: day("2026-09-28"), GuaranteeMonths: 36,
			Items: []mailport.PayableItem{{Desc: "Kopfhörer Sony WH-1000", Amount: dec("40.00")}, {Desc: "Plant Lamp Angseen", Amount: dec("24.90")}}},
		{ExtractionID: uuid.New(), EmailID: ship, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", OrderedOn: day("2026-09-30")},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Zalando", OrderRef: "10203040506", Total: dec("89.00"),
			Currency: "EUR", OrderedOn: day("2026-10-10"), Items: []mailport.PayableItem{{Desc: "Sneaker Nike Air", Amount: dec("89.00")}}},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Deutsche Bahn", OrderRef: "ABC123456", Total: dec("49.00"),
			Currency: "EUR", OrderedOn: day("2026-10-12")},
	}
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{
		// The lamp went back to Amazon; the refund mail and the credit come.
		{EmailID: lampMail, Kind: mailport.ReturnStarted, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Item: "Plant Lamp Angseen",
			ReceivedAt: day("2026-10-05").Add(9 * time.Hour)},
		{EmailID: refundMail, Kind: mailport.RefundIssued, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Amount: dec("24.90"),
			ReceivedAt: day("2026-10-12").Add(9 * time.Hour)},
		// The sneakers went back to Zalando on 2026-10-20: nothing since.
		{EmailID: startMail, Kind: mailport.ReturnStarted, Merchant: "Zalando", OrderRef: "10203040506", ReceivedAt: day("2026-10-20").Add(9 * time.Hour)},
	}
	f.books.rows[A.UserID] = []finport.Booking{
		{ID: uuid.New(), BookingDate: day("2026-10-14"), Amount: *dec("24.90"), Currency: "EUR", Name: "AMAZON PAYMENTS EUROPE",
			Purpose: "Erstattung 302-1234567-7654321"},
	}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	run := f.sync(t, A)
	if run.Orders != 3 || run.Returns != 2 || run.Refunded != 1 || run.Overdue != 1 {
		t.Fatalf("run: %+v", run)
	}

	purchases, err := f.svc.ListPurchases(ctx, A, PurchasesActive)
	if err != nil || len(purchases) != 2 {
		t.Fatalf("active: %+v %v", purchases, err)
	}
	amazon := purchases[1]
	if purchases[0].Merchant != "Zalando" || amazon.Merchant != "Amazon.de" || amazon.Delivery != DeliveryShipment ||
		amazon.DeliveredOn == nil || *amazon.DeliveredOn != day("2026-10-02") || amazon.ShipmentCount != 1 ||
		amazon.GarantieMonths != 36 || amazon.GarantieSource != "mail" || amazon.Warranty.WarrantyUntil != day("2028-10-02") ||
		amazon.ExtractionID == nil || amazon.ReturnStatus != ReturnRefunded || len(amazon.Items) != 2 {
		t.Fatalf("amazon: %+v", amazon)
	}
	if z := purchases[0]; z.Delivery != DeliveryEstimated || *z.DeliveredOn != day("2026-10-10") || z.ReturnStatus != ReturnAwaiting {
		t.Fatalf("zalando: %+v", z)
	}
	hidden, err := f.svc.ListPurchases(ctx, A, PurchasesHidden)
	if err != nil || len(hidden) != 1 || hidden[0].Merchant != "Deutsche Bahn" {
		t.Fatalf("hidden: %+v %v", hidden, err)
	}

	returns, err := f.svc.ListReturns(ctx, A, ReturnsCurrent)
	if err != nil || len(returns) != 2 {
		t.Fatalf("returns: %+v %v", returns, err)
	}
	zr, ar := returns[0], returns[1]
	if zr.Status != ReturnAwaiting || zr.ExpectedAmount == nil || zr.ExpectedAmount.StringFixed(2) != "89.00" || !f.svc.IsOverdue(zr) ||
		!zr.TaskOpen || zr.StartedOn != day("2026-10-20") {
		t.Fatalf("zalando return: %+v", zr)
	}
	if ar.Status != ReturnRefunded || ar.RefundTxID == nil || ar.RefundAmount.StringFixed(2) != "24.90" || ar.Item != "Plant Lamp Angseen" ||
		*ar.RefundedOn != day("2026-10-14") || ar.StartedOn != day("2026-10-05") {
		t.Fatalf("amazon return: %+v", ar)
	}
	key := refundTaskKey(zr.ID, 1)
	task, ok := f.tasks.created[key]
	if !ok || len(f.tasks.created) != 1 || task.Visibility != scope.Private || task.SourceKind != SubjectReturn ||
		task.Title != "Возврат денег не пришёл: Zalando, заказ 10203040506" {
		t.Fatalf("tasks: %+v", f.tasks.created)
	}
	if got := kinds(f.eventsFor(t, A, zr.ID)); !slices.Contains(got, KindRefundOverdue) {
		t.Fatalf("events: %v", got)
	}
	if got := kinds(f.eventsFor(t, A, ar.ID)); !slices.Contains(got, KindRefundReceived) {
		t.Fatalf("events: %v", got)
	}
	links := f.refundLinks(t, A)
	if len(links) != 1 || links[0] != *ar.RefundTxID {
		t.Fatalf("links: %v", links)
	}

	// The spouse sees nothing of it: private orders, returns, links and events.
	if got, err := f.svc.ListPurchases(ctx, B, PurchasesAll); err != nil || len(got) != 0 {
		t.Fatalf("spouse purchases: %+v %v", got, err)
	}
	if got, err := f.svc.ListReturns(ctx, B, ReturnsAll); err != nil || len(got) != 0 {
		t.Fatalf("spouse returns: %+v %v", got, err)
	}
	if got := f.refundLinks(t, B); len(got) != 0 {
		t.Fatalf("spouse links: %v", got)
	}
	if got := f.eventsFor(t, B, zr.ID); len(got) != 0 {
		t.Fatalf("spouse events: %v", got)
	}
	if _, err := f.svc.UpdatePurchase(ctx, B, amazon.ID, PurchasePatch{Hidden: ptr(true)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse update: %v", err)
	}
	if _, err := f.svc.DecideReturn(ctx, B, zr.ID, ActionDismiss, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse decides: %v", err)
	}

	// Zalando's money arrives through PayPal: the next run finds it and closes the to-do.
	f.books.rows[A.UserID] = append(f.books.rows[A.UserID], finport.Booking{ID: uuid.New(), BookingDate: day("2026-11-18"),
		Amount: *dec("89.00"), Currency: "EUR", Name: "PayPal Europe", Purpose: "Rückzahlung von Zalando SE"})
	f.clock.Set(day("2026-11-22").Add(9 * time.Hour))
	run = f.sync(t, A)
	if run.Refunded != 1 || run.Overdue != 0 || !slices.Contains(f.tasks.closed, key) {
		t.Fatalf("second run: %+v closed %v", run, f.tasks.closed)
	}
	// Idempotent: nothing changes on a third run.
	before := len(f.eventsFor(t, A, zr.ID))
	if run = f.sync(t, A); run.Refunded != 0 || len(f.eventsFor(t, A, zr.ID)) != before {
		t.Fatalf("third run: %+v", run)
	}

	// The owner's decisions: Garantie by hand survives the next run, a dismissed return stays.
	p, err := f.svc.UpdatePurchase(ctx, A, amazon.ID, PurchasePatch{GarantieMonths: ptr(60), DeliveredOn: ptr(day("2026-10-03"))})
	if err != nil || p.GarantieMonths != 60 || p.GarantieSource != "manual" || p.Delivery != DeliveryManual ||
		p.Warranty.GarantieUntil == nil || *p.Warranty.GarantieUntil != day("2031-10-03") {
		t.Fatalf("patch: %+v %v", p, err)
	}
	r, err := f.svc.DecideReturn(ctx, A, zr.ID, ActionDismiss, nil)
	if err != nil || r.Status != ReturnDismissed || !r.Manual {
		t.Fatalf("dismiss: %+v %v", r, err)
	}
	f.sync(t, A)
	if got, _ := f.svc.ListPurchases(ctx, A, PurchasesAll); got[1].GarantieMonths != 60 || got[1].GarantieSource != "manual" {
		t.Fatalf("garantie overwritten: %+v", got[1])
	}
	all, _ := f.svc.ListReturns(ctx, A, ReturnsAll)
	for _, x := range all {
		if x.ID == zr.ID && x.Status != ReturnDismissed {
			t.Fatalf("dismissal undone: %+v", x)
		}
	}
	if links := f.refundLinks(t, A); len(links) != 1 {
		t.Fatalf("links after dismissal: %v", links)
	}
	sum, err := f.svc.Summary(ctx, A)
	if err != nil || sum.Awaiting != 0 || sum.Covered != 2 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
}

func TestStartReturnAndManualRefund(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Otto",
		OrderRef: "OT-998877", Total: dec("120.00"), Currency: "EUR", OrderedOn: day("2026-11-01"),
		Items: []mailport.PayableItem{{Desc: "Staubsauger", Amount: dec("120.00")}}}}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	f.sync(t, A)
	list, err := f.svc.ListPurchases(ctx, A, PurchasesActive)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := f.svc.StartReturn(ctx, B, list[0].ID, "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse starts a return: %v", err)
	}
	r, err := f.svc.StartReturn(ctx, A, list[0].ID, "Staubsauger", nil)
	if err != nil || r.Status != ReturnAwaiting || r.ExpectedAmount == nil || r.ExpectedAmount.StringFixed(2) != "120.00" ||
		r.Source != "manual" || r.Merchant != "Otto" {
		t.Fatalf("start: %+v %v", r, err)
	}
	credit := finport.Booking{ID: uuid.New(), BookingDate: day("2026-11-25"), Amount: *dec("119.00"), Currency: "EUR",
		Name: "Kundengutschrift", AccountName: "Girokonto"}
	f.books.rows[A.UserID] = []finport.Booking{credit}
	cands, err := f.svc.RefundCandidates(ctx, A, r.ID)
	if err != nil || len(cands) != 1 || cands[0].ID != credit.ID {
		t.Fatalf("candidates: %+v %v", cands, err)
	}
	if _, err := f.svc.DecideReturn(ctx, A, r.ID, ActionRefunded, ptr(uuid.New())); !errors.Is(err, ErrNotCredit) {
		t.Fatalf("unknown credit: %v", err)
	}
	r, err = f.svc.DecideReturn(ctx, A, r.ID, ActionRefunded, &credit.ID)
	if err != nil || r.Status != ReturnRefunded || !r.Manual || *r.RefundTxID != credit.ID {
		t.Fatalf("manual refund: %+v %v", r, err)
	}
	f.sync(t, A)
	if links := f.refundLinks(t, A); len(links) != 1 || links[0] != credit.ID {
		t.Fatalf("manual link: %v", links)
	}
	r, err = f.svc.DecideReturn(ctx, A, r.ID, ActionReopen, nil)
	if err != nil || r.Manual || r.Status != ReturnAwaiting {
		t.Fatalf("reopen: %+v %v", r, err)
	}
}

func (f *purchaseFixture) refundLinks(t *testing.T, s scope.Scope) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT to_id FROM evidence_links WHERE from_kind = $1 AND role = 'refund'
			AND visibility = 'private' ORDER BY to_id`, SubjectReturn)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPurchaseHTTP(t *testing.T) {
	// Without the purchases use cases (a fake) the routes answer purchases_off.
	off := newHTTP(&fakeUseCases{}, me)
	if rec := do(t, off, "GET", "/api/shipments/purchases", ""); rec.Code != 503 || !strings.Contains(rec.Body.String(), "purchases_off") {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}

	f := newPurchaseFixture(t)
	A := f.hh.A
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Otto",
		OrderRef: "OT-998877", Total: dec("120.00"), Currency: "EUR", OrderedOn: day("2026-11-01"),
		Items: []mailport.PayableItem{{Desc: "Staubsauger", Amount: dec("120.00")}}}}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	f.sync(t, A)
	h := newHTTP(f.svc, A)
	rec := do(t, h, "GET", "/api/shipments/purchases?filter=active", "")
	var list struct {
		Items []struct {
			ID           string `json:"id"`
			IsMine       bool   `json:"is_mine"`
			Delivery     string `json:"delivery"`
			ExtractionID string `json:"extraction_id"`
			Warranty     struct {
				WarrantyUntil string `json:"warranty_until"`
			} `json:"warranty"`
		} `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	p := list.Items[0]
	if !p.IsMine || p.Delivery != "estimated" || p.Warranty.WarrantyUntil != "2028-11-01" || p.ExtractionID == "" {
		t.Fatalf("purchase: %+v", p)
	}
	if rec := do(t, h, "GET", "/api/shipments/purchases?filter=everything", ""); rec.Code != 400 {
		t.Fatalf("bad filter: %d", rec.Code)
	}
	rec = do(t, h, "PATCH", "/api/shipments/purchases/"+p.ID, `{"garantie_months":24,"delivered_on":"2026-11-04"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"garantie_until":"2028-11-04"`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "POST", "/api/shipments/returns", `{"order_id":"`+p.ID+`","expected_amount":"120.00"}`)
	var ret struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &ret) != nil || ret.Status != "awaiting" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/api/shipments/returns", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), ret.ID) {
		t.Fatalf("returns: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/api/shipments/returns/"+ret.ID+"/candidates", ""); rec.Code != 200 || rec.Body.String() != "[]\n" {
		t.Fatalf("candidates: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "POST", "/api/shipments/returns/"+ret.ID+"/decide", `{"action":"dismiss"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"status":"dismissed"`) {
		t.Fatalf("decide: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/api/shipments/purchases/summary", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"covered":1`) {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "POST", "/api/shipments/purchases/check", ""); rec.Code != 202 {
		t.Fatalf("check: %d %s", rec.Code, rec.Body)
	}
	// The spouse cannot touch the owner's order.
	hb := newHTTP(f.svc, f.hh.B)
	if rec := do(t, hb, "PATCH", "/api/shipments/purchases/"+p.ID, `{"hidden":true}`); rec.Code != 404 {
		t.Fatalf("spouse patch: %d", rec.Code)
	}
}

func TestModuleWiringWithPurchases(t *testing.T) {
	m, err := NewModule(Config{RefundAlertDays: 30}, Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	m.BindPurchases(PurchaseSources{Mail: &fakePurchaseMail{}})
	if m.svc.purchases.RefundAlertDays != 30 || m.EventHandler().Name() != "shipments.purchases" {
		t.Fatalf("bind: %+v", m.svc.purchases)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 3 { // poll, expire, purchases
		t.Errorf("periodic jobs = %d", len(c.Periodic()))
	}
	if _, err := set.RefRegistry(); err != nil {
		t.Fatal(err)
	}
}

func TestRefundsPort(t *testing.T) {
	f := newPurchaseFixture(t)
	A, B := f.hh.A, f.hh.B
	xid := uuid.New()
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: xid, EmailID: uuid.New(), Merchant: "Otto",
		OrderRef: "OT-998877", Total: dec("120.00"), Currency: "EUR", OrderedOn: day("2026-11-01")}}
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{{EmailID: uuid.New(), Kind: mailport.RefundIssued, Merchant: "Otto",
		OrderRef: "OT-998877", Amount: dec("120.00"), ReceivedAt: day("2026-11-10")}}
	credit := uuid.New()
	f.books.rows[A.UserID] = []finport.Booking{{ID: credit, BookingDate: day("2026-11-12"), Amount: *dec("120.00"),
		Currency: "EUR", Name: "OTTO GmbH & Co KG", Purpose: "Gutschrift OT-998877"}}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	f.sync(t, A)
	got, err := f.svc.Refunds(context.Background(), A, day("2026-01-01"))
	if err != nil || len(got) != 1 || got[0].OrderExtractionID == nil || *got[0].OrderExtractionID != xid ||
		got[0].TransactionID == nil || *got[0].TransactionID != credit || got[0].Amount != "120.00" {
		t.Fatalf("refunds: %+v %v", got, err)
	}
	if got, err := f.svc.Refunds(context.Background(), B, day("2026-01-01")); err != nil || len(got) != 0 {
		t.Fatalf("spouse refunds: %+v %v", got, err)
	}
}

func TestRefundWithoutReturnOrOrder(t *testing.T) {
	f := newPurchaseFixture(t)
	A := f.hh.A
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{{EmailID: uuid.New(), Kind: mailport.RefundIssued, Merchant: "Booking.com",
		Amount: dec("120.00"), ReceivedAt: day("2026-11-10")}}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	if run := f.sync(t, A); run.Returns != 0 {
		t.Fatalf("a bare refund became a return: %+v", run)
	}
}

func (f *purchaseFixture) returnsOf(t *testing.T, s scope.Scope) []Return {
	t.Helper()
	all, err := f.svc.ListReturns(context.Background(), s, ReturnsAll)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// A refunded return stays refunded, with its link, once its credit is older than the bookings a
// run reads (review: it went back to «awaiting» and lost the link after 400 days).
func TestRefundSurvivesCreditWindow(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A := f.hh.A
	f.mail.orders[A.UserID] = []mailport.MailOrder{
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Otto", OrderRef: "OT-998877", Total: dec("119.00"),
			Currency: "EUR", OrderedOn: day("2026-01-02"), Items: []mailport.PayableItem{{Desc: "Staubsauger", Amount: dec("119.00")}}},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Zalando", OrderRef: "10203040506", Total: dec("89.00"),
			Currency: "EUR", OrderedOn: day("2026-01-02"), Items: []mailport.PayableItem{{Desc: "Sneaker", Amount: dec("89.00")}}},
	}
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Otto", OrderRef: "OT-998877", ReceivedAt: day("2026-01-10")},
	}
	auto := finport.Booking{ID: uuid.New(), BookingDate: day("2026-01-14"), Amount: *dec("119.00"), Currency: "EUR",
		Name: "OTTO GmbH & Co KG", Purpose: "Gutschrift OT-998877"}
	manual := finport.Booking{ID: uuid.New(), BookingDate: day("2026-01-20"), Amount: *dec("85.00"), Currency: "EUR",
		Name: "Kundengutschrift"}
	f.books.rows[A.UserID] = []finport.Booking{auto, manual}
	f.clock.Set(day("2026-01-25").Add(9 * time.Hour))
	f.sync(t, A)
	list, err := f.svc.ListPurchases(ctx, A, PurchasesAll)
	if err != nil || len(list) != 2 {
		t.Fatalf("purchases: %+v %v", list, err)
	}
	var zalando uuid.UUID
	for _, p := range list {
		if p.Merchant == "Zalando" {
			zalando = p.ID
		}
	}
	zr, err := f.svc.StartReturn(ctx, A, zalando, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.DecideReturn(ctx, A, zr.ID, ActionRefunded, &manual.ID); err != nil {
		t.Fatal(err)
	}
	f.sync(t, A)
	if links := f.refundLinks(t, A); len(links) != 2 {
		t.Fatalf("links: %v", links)
	}
	// 420 days later the bookings read no longer reach back to either credit.
	f.books.rows[A.UserID] = nil
	f.clock.Set(day("2027-03-20").Add(9 * time.Hour))
	f.sync(t, A)
	for _, r := range f.returnsOf(t, A) {
		if r.Status != ReturnRefunded || r.RefundTxID == nil {
			t.Fatalf("return reverted: %+v", r)
		}
	}
	if links := f.refundLinks(t, A); len(links) != 2 {
		t.Fatalf("links lost: %v", links)
	}
	if sum, err := f.svc.Summary(ctx, A); err != nil || sum.Awaiting+sum.Announced != 0 || !sum.Expected.IsZero() {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	if got, err := f.svc.Refunds(ctx, A, day("2026-01-01")); err != nil || len(got) != 2 {
		t.Fatalf("refunds: %+v %v", got, err)
	}
}

// The «Возврат денег не пришёл» to-do stays open past the 120-day horizon while the money has not
// come (review: it closed by itself), and an old return found by the backfill opens none.
func TestRefundTaskStaysOpen(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A := f.hh.A
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Zalando",
		OrderRef: "10203040506", Total: dec("89.00"), Currency: "EUR", OrderedOn: day("2026-06-01")}}
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Zalando",
		OrderRef: "10203040506", ReceivedAt: day("2026-06-10")}}
	f.clock.Set(day("2026-07-01").Add(9 * time.Hour))
	if run := f.sync(t, A); run.Overdue != 1 || len(f.tasks.created) != 1 {
		t.Fatalf("day 21: %+v %v", run, f.tasks.created)
	}
	f.clock.Set(day("2026-10-11").Add(9 * time.Hour)) // started + 123 days
	run := f.sync(t, A)
	r := f.returnsOf(t, A)[0]
	if run.Overdue != 1 || len(f.tasks.closed) != 0 || !r.TaskOpen || !f.svc.IsOverdue(r) {
		t.Fatalf("day 123: %+v closed %v return %+v", run, f.tasks.closed, r)
	}
	if cur, err := f.svc.ListReturns(ctx, A, ReturnsCurrent); err != nil || len(cur) != 1 {
		t.Fatalf("current: %+v %v", cur, err)
	}
	if sum, err := f.svc.Summary(ctx, A); err != nil || sum.Awaiting != 1 || sum.Overdue != 1 {
		t.Fatalf("summary: %+v %v", sum, err)
	}

	// A return the first backfill finds 200 days old: no to-do, out of the current list and the
	// overview, still in the full list.
	g := newPurchaseFixture(t)
	B := g.hh.A
	g.mail.signals[B.UserID] = []mailport.ReturnSignal{{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Otto",
		OrderRef: "OT-112233", ReceivedAt: day("2026-03-01")}}
	g.clock.Set(day("2026-09-17").Add(9 * time.Hour))
	if run := g.sync(t, B); run.Returns != 1 || run.Overdue != 0 || len(g.tasks.created) != 0 {
		t.Fatalf("backfill: %+v %v", run, g.tasks.created)
	}
	if cur, err := g.svc.ListReturns(ctx, B, ReturnsCurrent); err != nil || len(cur) != 0 {
		t.Fatalf("stale in current: %+v %v", cur, err)
	}
	if sum, err := g.svc.Summary(ctx, B); err != nil || sum.Awaiting != 0 {
		t.Fatalf("stale in summary: %+v %v", sum, err)
	}
	if len(g.returnsOf(t, B)) != 1 {
		t.Fatal("stale return missing from the full list")
	}
}

// A refund the shop announced by mail whose credit never shows (a card that is not connected)
// counts as refunded once no credit can match any more (review: «announced» forever).
func TestAnnouncedRefundSettles(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A := f.hh.A
	xid := uuid.New()
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: xid, EmailID: uuid.New(), Merchant: "Amazon.de",
		OrderRef: "302-1234567-7654321", Total: dec("24.90"), Currency: "EUR", OrderedOn: day("2026-09-01")}}
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321",
			ReceivedAt: day("2026-09-10")},
		{EmailID: uuid.New(), Kind: mailport.RefundIssued, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321",
			Amount: dec("24.90"), ReceivedAt: day("2026-09-15")},
	}
	f.clock.Set(day("2026-10-10").Add(9 * time.Hour))
	f.sync(t, A)
	if r := f.returnsOf(t, A)[0]; r.Status != ReturnAnnounced {
		t.Fatalf("within the window: %+v", r)
	}
	f.clock.Set(day("2026-10-16").Add(9 * time.Hour)) // announced + 31 days
	f.sync(t, A)
	r := f.returnsOf(t, A)[0]
	if r.Status != ReturnRefunded || r.RefundTxID != nil || r.RefundedOn == nil || *r.RefundedOn != day("2026-09-15") || r.Manual {
		t.Fatalf("settled by mail: %+v", r)
	}
	if got := kinds(f.eventsFor(t, A, r.ID)); slices.Contains(got, KindRefundReceived) {
		t.Fatalf("no credit arrived, yet: %v", got)
	}
	if sum, err := f.svc.Summary(ctx, A); err != nil || sum.Awaiting+sum.Announced != 0 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	got, err := f.svc.Refunds(ctx, A, day("2026-01-01"))
	if err != nil || len(got) != 1 || got[0].TransactionID != nil || got[0].Amount != "24.90" || *got[0].OrderExtractionID != xid {
		t.Fatalf("refunds: %+v %v", got, err)
	}
	// Stable: a further run changes nothing.
	before := len(f.eventsFor(t, A, r.ID))
	f.sync(t, A)
	if len(f.eventsFor(t, A, r.ID)) != before {
		t.Fatal("not idempotent")
	}
}

// Return mails naming neither an order nor an article: the label and drop-off mails of one return
// are one return, and a carrier's mail naming no shop starts none (review: one return per mail).
func TestReturnMailsWithoutOrder(t *testing.T) {
	f := newPurchaseFixture(t)
	A := f.hh.A
	f.mail.signals[A.UserID] = []mailport.ReturnSignal{
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Otto", ReceivedAt: day("2026-11-01")},
		{EmailID: uuid.New(), Kind: mailport.ReturnReceived, Merchant: "OTTO GmbH", ReceivedAt: day("2026-11-04")},
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "", SenderDomain: "dhl.de", ReceivedAt: day("2026-11-02")},
	}
	f.clock.Set(day("2026-11-10").Add(9 * time.Hour))
	if run := f.sync(t, A); run.Returns != 1 {
		t.Fatalf("returns: %+v %+v", run, f.returnsOf(t, A))
	}
}

// Mail content does not flow into an order the owner already shared (review: the spouse saw new
// mail-derived items and Garantie after a sync).
func TestSharedOrderNotEnrichedFromMail(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	var id uuid.UUID
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO orders (owner_id, household_id, visibility, shop, order_ref, source)
			VALUES ($1, $2, 'household', 'amazon', '302-1234567-7654321', 'manual') RETURNING id`, A.UserID, A.HouseholdID).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	xid := uuid.New()
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: xid, EmailID: uuid.New(), Merchant: "Amazon.de",
		OrderRef: "302-1234567-7654321", Total: dec("64.90"), Currency: "EUR", OrderedOn: day("2026-09-28"), GuaranteeMonths: 36,
		Items: []mailport.PayableItem{{Desc: "Kopfhörer Sony", Amount: dec("64.90")}}}}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	f.sync(t, A)
	list, err := f.svc.ListPurchases(ctx, B, PurchasesAll)
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("spouse list: %+v %v", list, err)
	}
	if p := list[0]; len(p.Items) != 0 || p.Total != nil || p.Merchant != "" || p.GarantieMonths != 0 || p.GarantieSource != "" ||
		p.ExtractionID != nil {
		t.Fatalf("mail content reached the spouse: %+v", p)
	}
	own, err := f.svc.ListPurchases(ctx, A, PurchasesAll)
	if err != nil || len(own) != 1 || own[0].ExtractionID == nil || *own[0].ExtractionID != xid {
		t.Fatalf("owner keeps the mail reference: %+v %v", own, err)
	}
}

// An order without an order day takes the household day it was recorded on: 00:30 in Berlin on
// 16 January is the 16th, not the UTC 15th, so the estimated delivery and the warranty do not end
// a day early.
func TestOrderWithoutDayUsesHouseholdDay(t *testing.T) {
	f := newPurchaseFixture(t)
	f.svc.BindPurchases(PurchaseSources{Mail: f.mail, Bookings: f.books, Tasks: f.tasks, Location: berlin})
	ctx := context.Background()
	A := f.hh.A
	recorded := time.Date(2027, 1, 15, 23, 30, 0, 0, time.UTC) // 00:30 on the 16th in Berlin
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO orders (owner_id, household_id, shop, order_ref, source, created_at)
			VALUES ($1, $2, 'amazon', '302-7654321-1234567', 'manual', $3)`, A.UserID, A.HouseholdID, recorded)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.ListPurchases(ctx, A, PurchasesAll)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	p := list[0]
	if p.OrderedOn == nil || *p.OrderedOn != day("2027-01-16") || p.Delivery != DeliveryEstimated ||
		p.DeliveredOn == nil || *p.DeliveredOn != day("2027-01-16") || p.Warranty == nil ||
		p.Warranty.WarrantyUntil != day("2029-01-16") {
		t.Fatalf("purchase: %+v", p)
	}
}

// A short order number repeated by two shops makes two orders (review: they merged).
func TestShortOrderNumbersStayApart(t *testing.T) {
	f := newPurchaseFixture(t)
	A := f.hh.A
	f.mail.orders[A.UserID] = []mailport.MailOrder{
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Aladin Online GmbH", OrderRef: "584123", OrderedOn: day("2026-10-01")},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Aladin Shisha Shop", OrderRef: "584123", OrderedOn: day("2026-10-02")},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Thomann", OrderRef: "584123", OrderedOn: day("2026-10-05")},
	}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	if run := f.sync(t, A); run.Orders != 2 {
		t.Fatalf("orders: %+v", run)
	}
	if run := f.sync(t, A); run.Orders != 2 || run.OrdersChanged != 0 {
		t.Fatalf("second run: %+v", run)
	}
}

func TestGoodsLikely(t *testing.T) {
	for _, m := range []string{"Burger King", "Eventbrite", "lastminute.com", "Kino Muster GmbH", "CHECK24 Energie", "BILD", "FAZ",
		"Ticket Muster", "Muster Apotheke"} {
		if GoodsLikely(m, "") {
			t.Errorf("%q counted as goods", m)
		}
	}
	for _, m := range []string{"Amazon.de", "Bildschirm-Shop", "Fazit Buchversand", "Thomann", "CHECK24 Shopping"} {
		if !GoodsLikely(m, "") {
			t.Errorf("%q not counted as goods", m)
		}
	}
}

// «Проверить сейчас» enqueues a run unique apart from the debounced one (review: a run scheduled
// two minutes ahead swallowed the click).
func TestCheckNowIsItsOwnJob(t *testing.T) {
	f := newPurchaseFixture(t)
	if err := f.svc.QueuePurchaseSync(context.Background(), f.hh.A); err != nil {
		t.Fatal(err)
	}
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	last, ok := f.jobs.args[len(f.jobs.args)-1].(PurchaseSyncArgs)
	if !ok || !last.Now || last.UserID != f.hh.A.UserID {
		t.Fatalf("job: %+v", f.jobs.args[len(f.jobs.args)-1])
	}
	raw, _ := json.Marshal(PurchaseSyncArgs{ScopedArgs: jobs.Scoped(f.hh.A)})
	if strings.Contains(string(raw), "now") {
		t.Fatalf("debounced args carry now: %s", raw)
	}
}

// TestStalePickupsClosed: the daily purchases sync closes the «Забрать посылку» to-do of a parcel
// whose pickup status is weeks old (re-ingested mail, audit 2026-11) and leaves a fresh one open.
func TestStalePickupsClosed(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	A := f.hh.A
	// 20 days: older than the pickup to-do lives, younger than MailStaleAfter (an older mail would
	// create the parcel expired, with no to-do at all).
	old, fresh := t0.AddDate(0, 0, -20), t0.AddDate(0, 0, -2)
	oldID, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000001", Carrier: "dhl",
		Status: "ready_for_pickup", At: &old, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	freshID, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000002", Carrier: "dhl",
		Status: "ready_for_pickup", At: &fresh, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	f.sync(t, A)
	if !slices.Contains(f.tasks.closed, "pickup:"+oldID.String()) || slices.Contains(f.tasks.closed, "pickup:"+freshID.String()) {
		t.Errorf("closed %v (old %s, fresh %s)", f.tasks.closed, oldID, freshID)
	}
}

// TestCarrierOnlyReturnNoTask: a parcel the carrier sent back to the sender (no order, shop, article
// or amount) opens no «Возврат денег не пришёл: ?» to-do; a return with its shop does (audit 2026-11).
func TestCarrierOnlyReturnNoTask(t *testing.T) {
	s := &Service{purchases: PurchaseSources{RefundAlertDays: 14}}
	today := t0
	ship := uuid.New()
	carrier := Return{Status: ReturnAwaiting, ShipmentID: &ship, StartedOn: today.AddDate(0, 0, -20)}
	if s.overdue(carrier, today) {
		t.Error("carrier-only return is overdue")
	}
	shop := carrier
	shop.Merchant = "Versandhaus Nord"
	if !s.overdue(shop, today) {
		t.Error("shop return not overdue")
	}
}

// TestSaleTermsWithoutContractLaw: without a consumer-contract law a purchase gets the EU minimum,
// which the German terms equal (ADR 0004 §2: the EU default in the core, warranty as pack data).
func TestSaleTermsWithoutContractLaw(t *testing.T) {
	s := &Service{}
	eu := s.saleTerms(context.Background(), scope.Scope{})
	if eu.Withdrawal != deSale.Withdrawal || eu.Warranty != deSale.Warranty || eu.PresumptionMonths != deSale.PresumptionMonths {
		t.Errorf("EU %+v, German %+v", eu, deSale)
	}
	s.contracts = regimes.Fixed[contractlaw.Law](decontracts.Law{})
	if got := s.saleTerms(context.Background(), scope.Scope{}); got.Sources[0] != deSale.Sources[0] {
		t.Errorf("German law: %+v", got)
	}
	a, b := WarrantyFrom(deBE.Rules, eu, day("2026-03-10"), 0), WarrantyFrom(deBE.Rules, deSale, day("2026-03-10"), 0)
	if a != b {
		t.Errorf("EU %+v, German %+v", a, b)
	}
}
