package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeRegister plays mail, documents and finance for the purchase register: records are owned by
// a user; a scope sees its own and (by id) shared bookings.
type fakeRegister struct {
	mu      sync.Mutex
	mail    []MailPurchase
	docs    []DocumentPurchase
	out     []Outflow
	matches map[uuid.UUID]ReceiptMatch
	calls   int
}

func (f *fakeRegister) MailPurchases(_ context.Context, s scope.Scope, q MailPurchaseFilter) ([]MailPurchase, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	var out []MailPurchase
	for _, m := range f.mail {
		if m.OwnerID != s.UserID || (q.IDs != nil && !slices.Contains(q.IDs, m.ID)) {
			continue
		}
		if q.IDs == nil && !q.From.IsZero() && m.Date != nil && (m.Date.Before(q.From) || m.Date.After(q.To)) {
			continue // the year window, as mail filters it
		}
		out = append(out, m)
	}
	return out, nil
}

func (f *fakeRegister) DocumentPurchases(_ context.Context, s scope.Scope, _, _ time.Time, ids []uuid.UUID) ([]DocumentPurchase, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []DocumentPurchase
	for _, d := range f.docs {
		if d.OwnerID == s.UserID && (ids == nil || slices.Contains(ids, d.ID)) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeRegister) InsuranceText(context.Context, scope.Scope, uuid.UUID) (string, error) {
	return "", ErrNotFound
}

func (f *fakeRegister) Outflows(_ context.Context, s scope.Scope, q OutflowFilter) ([]Outflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Outflow
	for _, o := range f.out {
		visible := o.OwnerID == s.UserID || o.Shared
		switch {
		case q.IDs != nil && slices.Contains(q.IDs, o.ID) && visible:
			out = append(out, o)
		case q.IDs == nil && o.OwnerID == s.UserID &&
			(q.From.IsZero() || (!o.BookingDate.Before(q.From) && !o.BookingDate.After(q.To))):
			out = append(out, o)
		}
	}
	return out, nil
}

func (f *fakeRegister) ReceiptMatches(_ context.Context, _ scope.Scope, ids []uuid.UUID) (map[uuid.UUID]ReceiptMatch, error) {
	out := map[uuid.UUID]ReceiptMatch{}
	for _, id := range ids {
		if m, ok := f.matches[id]; ok {
			out[id] = m
		}
	}
	return out, nil
}

// fakeClassifier answers by keyword and records every request.
type fakeClassifier struct {
	mu   sync.Mutex
	reqs []llm.ExtractRequest
	err  error
}

var refLine = regexp.MustCompile(`(?m)^(L\d+) \| [^|]* \| [^|]* \| ([^|]*) \|`)

func (f *fakeClassifier) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return nil, f.err
	}
	var lines []map[string]any
	for _, m := range refLine.FindAllStringSubmatch(req.Text, -1) {
		cat, sub, reason := "none", "none", "consumer_goods"
		if strings.Contains(m[2], "Monitor") {
			cat, sub, reason = "wk.arbeitsmittel", "peripheral", "it_equipment"
		}
		lines = append(lines, map[string]any{"ref": m[1], "category": cat, "subcategory": sub, "confidence": 0.9,
			"work_share": nil, "labour_share": nil, "reason": reason})
	}
	b, _ := json.Marshal(map[string]any{"lines": lines})
	return &llm.Extraction{JSON: b, Provider: "fake", Model: "claude-haiku-5-5", Attempts: 1}, nil
}

func (f *fakeClassifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

type registerFixture struct {
	db   *dbtest.DB
	hh   dbtest.Household
	src  *fakeRegister
	llm  *fakeClassifier
	jobs *recordingInserter
	svc  *Service
}

func newRegisterFixture(t *testing.T) *registerFixture {
	t.Helper()
	d := dbtest.New(t)
	f := &registerFixture{db: d, hh: seedCouple(t, d), src: &fakeRegister{matches: map[uuid.UUID]ReceiptMatch{}},
		llm: &fakeClassifier{}, jobs: &recordingInserter{}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	pub := events.NewOutbox(catalog, f.jobs, clk)
	f.svc = withModules(NewService(d, pub, Sources{MailPurchases: f.src, DocPurchases: f.src, Outflows: f.src, ReceiptMatches: f.src},
		clk, discard)).WithPurchases(PurchaseOptions{Jobs: f.jobs, Extractor: f.llm, Classify: ClassifyConfig{Enabled: true}})
	return f
}

func (f *registerFixture) link(t *testing.T, s scope.Scope, m MailPurchase, o Outflow, v scope.Visibility) {
	t.Helper()
	f.db.MustExec(t, s, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
		VALUES (lh_user_id(), lh_household_id(), $1, 'mail_extraction', $2, 'transaction', $3, 'payment')`, string(v), m.ID, o.ID)
}

func (f *registerFixture) unlink(t *testing.T, s scope.Scope, m MailPurchase) {
	t.Helper()
	f.db.MustExec(t, s, `DELETE FROM evidence_links WHERE from_kind = 'mail_extraction' AND from_id = $1`, m.ID)
}

func (f *registerFixture) purchases(t *testing.T, s scope.Scope, year int) []Purchase {
	t.Helper()
	var out []Purchase
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		out, err = purStore.ListPurchases(context.Background(), tx, PurchaseQuery{Year: year, WithDetail: true})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *registerFixture) refresh(t *testing.T, s scope.Scope, year int) RefreshStats {
	t.Helper()
	st, err := f.svc.RefreshPurchases(context.Background(), s, year, false)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func lineByDesc(p Purchase, prefix string) (PurchaseLine, bool) {
	for _, l := range p.Lines {
		if strings.HasPrefix(l.Description, prefix) {
			return l, true
		}
	}
	return PurchaseLine{}, false
}

func (f *registerFixture) jobsOf(kind string) int {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	n := 0
	for _, a := range f.jobs.args {
		if a.Kind() == kind {
			n++
		}
	}
	return n
}

// TestRefreshPurchases covers A1 and the stable identity: a receipt and a bare booking become one
// purchase when the link appears, keep the decision, split again when it goes, and an accepted
// purchase whose sources vanish is kept as orphaned. The spouse never sees A's private purchase.
func TestRefreshPurchases(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Amazon.de",
		Currency: "EUR", Total: ptr(dec("368.00")), Date: dp(day(2025, 3, 2)),
		Items: []PurchaseItem{item("Dell U2723QE Monitor", "349.00"), item("Bio Kaffee 1kg", "19.00")}}
	o := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountID: uuid.New(), AccountKind: AccountBank, BookingDate: day(2025, 3, 3),
		Amount: dec("-368.00"), Currency: "EUR", Name: "Amazon", MerchantName: "Amazon", MerchantKey: "amazon",
		CategoryKey: "shopping.online"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{o}
	f.src.matches[r.ID] = ReceiptMatch{Status: MatchUnmatched}

	st := f.refresh(t, A, 2025)
	ps := f.purchases(t, A, 2025)
	if st.Created != 2 || len(ps) != 2 {
		t.Fatalf("unlinked: %+v, %d purchases", st, len(ps))
	}
	var receiptP Purchase
	for _, p := range ps {
		switch p.LineSource {
		case lineSourceTransaction:
			if p.Status != PurchasePossibleDuplicate {
				t.Errorf("bare booking status %s", p.Status)
			}
		default:
			receiptP = p
		}
	}
	coffee, _ := lineByDesc(receiptP, "Bio Kaffee")
	monitor, _ := lineByDesc(receiptP, "Dell")
	if coffee.Class.Category != LineNone || coffee.Class.Classifier != ruleKeyword || monitor.Class.Category != LineUnclassified {
		t.Errorf("deterministic layer: coffee %+v monitor %+v", coffee.Class, monitor.Class)
	}
	if f.jobsOf("tax.purchases_classify") == 0 || f.jobsOf("tax.evaluate") == 0 {
		t.Error("refresh must queue classification and evaluation")
	}
	// The owner accepts the monitor.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return purStore.SetLineVerdict(ctx, tx, monitor.ID, A.UserID, today, LineVerdict{Decision: DecisionAccepted, WorkShare: ptr(dec("1"))})
	}); err != nil {
		t.Fatal(err)
	}
	// B sees nothing of A's private register.
	if got := f.purchases(t, B, 2025); len(got) != 0 {
		t.Errorf("spouse sees %d purchases", len(got))
	}

	// The matcher links them: one purchase, the receipt's id, the decision kept.
	f.link(t, A, r, o, scope.Private)
	st = f.refresh(t, A, 2025)
	ps = f.purchases(t, A, 2025)
	if len(ps) != 1 || ps[0].ID != receiptP.ID || st.Merged != 1 {
		t.Fatalf("linked: %+v %d purchases", st, len(ps))
	}
	if m, _ := lineByDesc(ps[0], "Dell"); m.Decision != DecisionAccepted || m.ID != monitor.ID {
		t.Errorf("decision lost: %+v", m)
	}
	if !ps[0].PaidOn.Equal(day(2025, 3, 3)) || len(ps[0].Members) != 2 {
		t.Errorf("paid_on %v members %d", ps[0].PaidOn, len(ps[0].Members))
	}

	// T-IDEMP: a second run changes nothing.
	st = f.refresh(t, A, 2025)
	if st.Changed() || st.Unchanged != 1 {
		t.Errorf("idempotent run changed: %+v", st)
	}

	// The link goes: the receipt keeps its purchase, the booking stands alone again.
	f.unlink(t, A, r)
	f.refresh(t, A, 2025)
	ps = f.purchases(t, A, 2025)
	if len(ps) != 2 {
		t.Fatalf("unlinked again: %d", len(ps))
	}
	for _, p := range ps {
		if p.ID == receiptP.ID {
			if m, _ := lineByDesc(p, "Dell"); m.Decision != DecisionAccepted {
				t.Error("accepted line must stay with the purchase that holds the extraction")
			}
		}
	}

	// The receipt and the booking vanish: the accepted purchase is orphaned, the rest deleted.
	f.src.mail, f.src.out = nil, nil
	st = f.refresh(t, A, 2025)
	ps = f.purchases(t, A, 2025)
	if len(ps) != 1 || ps[0].Status != PurchaseOrphaned || len(ps[0].Members) != 0 || st.Orphaned != 1 || st.Deleted != 1 {
		t.Errorf("orphan: %+v %+v", st, ps)
	}
	if st := f.refresh(t, A, 2025); st.Changed() {
		t.Errorf("orphan is stable: %+v", st)
	}
}

// TestRefreshSharedAndDerived: a household purchase is visible to the spouse; unsharing the
// receipt (the mail hook) makes it private in the same transaction; deleting the document removes
// it from its purchase.
func TestRefreshSharedAndDerived(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Household, Kind: "receipt", Merchant: "Thalia",
		Currency: "EUR", Total: ptr(dec("39.90")), Date: dp(day(2025, 4, 2)), Items: []PurchaseItem{item("Clean Code", "39.90")}}
	b := Outflow{ID: uuid.New(), OwnerID: B.UserID, AccountID: uuid.New(), Shared: true, AccountKind: AccountBank,
		BookingDate: day(2025, 4, 2), Amount: dec("-39.90"), Currency: "EUR", Name: "Thalia", MerchantName: "Thalia",
		MerchantKey: "thalia", CategoryKey: "shopping.books"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{b}
	f.link(t, A, r, b, scope.Household)
	f.refresh(t, A, 2025)
	ps := f.purchases(t, B, 2025)
	if len(ps) != 1 || ps[0].Visibility != scope.Household || ps[0].OwnerID != A.UserID {
		t.Fatalf("household purchase for B: %+v", ps)
	}
	if len(ps[0].Lines) != 1 || ps[0].Lines[0].Class.Category != LineArbeitsmittel {
		t.Errorf("Thalia line %+v", ps[0].Lines)
	}
	// Unshare the receipt: the derived rows follow at once.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return (ExtractionDerived{Purchases: purStore, Insurance: insStore}).SetExtractionVisibility(ctx, tx, r.ID, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.purchases(t, B, 2025); len(got) != 0 {
		t.Errorf("unshared receipt: spouse still sees %d purchases", len(got))
	}
	if got := f.purchases(t, A, 2025); len(got) != 1 || got[0].Visibility != scope.Private || got[0].Lines[0].Visibility != scope.Private {
		t.Errorf("owner's purchase after unshare: %+v", got)
	}

	f.src.mail[0].Visibility = scope.Private // what mail now reports

	// A document-only purchase: deleting the document deletes it (nothing accepted).
	doc := DocumentPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, DocType: "invoice",
		IssuerName: "Malermeister Schulz", Currency: "EUR", IssuedOn: dp(day(2025, 6, 1)), Total: ptr(dec("1000")),
		TaxCategory: "Handwerkerleistung_35a"}
	f.src.docs = []DocumentPurchase{doc}
	f.refresh(t, A, 2025)
	if got := f.purchases(t, A, 2025); len(got) != 2 {
		t.Fatalf("with document: %d", len(got))
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return (DocumentDerived{Purchases: purStore, Insurance: insStore}).DeleteSubject(ctx, tx, "document", doc.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.purchases(t, A, 2025); len(got) != 1 {
		t.Errorf("after document delete: %d", len(got))
	}
	// B's own refresh builds B's bank-only candidate from B's booking (§6.4) and never touches A's
	// rows.
	if st := f.refresh(t, B, 2025); st.Created != 1 || st.Deleted != 0 {
		t.Errorf("B's refresh over B's sources: %+v", st)
	}
	if got := f.purchases(t, A, 2025); len(got) != 2 {
		t.Errorf("A sees %d purchases after B's refresh", len(got))
	}
	for _, p := range f.purchases(t, B, 2025) {
		if p.OwnerID != B.UserID || p.Visibility != scope.Household || p.LineSource != lineSourceTransaction {
			t.Errorf("B's purchase %+v", p)
		}
	}
}

// TestRefreshConcurrentYears: two year runs of one owner overlap in their windows; the advisory
// lock serialises them and no merge is lost.
func TestRefreshConcurrentYears(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "order", Merchant: "Amazon.de",
		OrderRef: "302-0000000-0000099", Currency: "EUR", Total: ptr(dec("89.00")), Date: dp(day(2025, 12, 30)),
		DeliveredOn: dp(day(2026, 1, 4)), Items: []PurchaseItem{item("Webcam", "89.00")}}
	o := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountKind: AccountBank, BookingDate: day(2025, 12, 30),
		Amount: dec("-89.00"), Currency: "EUR", Name: "Amazon", MerchantKey: "amazon", CategoryKey: "shopping.online"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{o}
	f.link(t, A, r, o, scope.Private)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for _, y := range []int{2025, 2026, 2025, 2026} {
		wg.Add(1)
		go func(y int) {
			defer wg.Done()
			_, err := f.svc.RefreshPurchases(context.Background(), A, y, false)
			errs <- err
		}(y)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all := f.purchases(t, A, 0)
	if len(all) != 1 || all[0].Year != 2025 || !all[0].AcquiredOn.Equal(day(2026, 1, 4)) ||
		!slices.Contains(all[0].Flags, FlagYearBoundary) {
		t.Errorf("one purchase across the year windows: %+v", all)
	}
}

// TestClassifyPurchases covers A2 and the §9.3 batch rules.
func TestClassifyPurchases(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	A := f.hh.A
	mk := func(vis scope.Visibility, on time.Time, items ...PurchaseItem) MailPurchase {
		return MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: vis, Kind: "receipt", Merchant: "Amazon.de",
			Currency: "EUR", Total: ptr(dec("400")), Date: dp(on), Items: items}
	}
	r1 := mk(scope.Private, day(2025, 2, 1), item("Dell U2723QE Monitor", "349"), item("Bio Kaffee 1kg", "19"),
		item("Spielzeugauto", "32"))
	r2 := mk(scope.Household, day(2025, 2, 3), item("LG Monitor 27", "300"), item("Puzzle", "100"))
	f.src.mail = []MailPurchase{r1, r2}
	f.refresh(t, A, 2025)

	// Before a confirmed backfill, incremental classification waits (§9.2).
	res, err := f.svc.ClassifyPurchases(ctx, A, false)
	if err != nil || f.llm.count() != 0 || res.Classified != 0 {
		t.Fatalf("unconfirmed: %+v %v calls %d", res, err, f.llm.count())
	}
	if err := f.svc.StartPurchaseBackfill(ctx, A, 2025, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("backfill without confirm: %v", err)
	}
	if err := f.svc.StartPurchaseBackfill(ctx, A, 2025, true); err != nil {
		t.Fatal(err)
	}
	if f.jobsOf("tax.purchases_backfill") != 1 {
		t.Error("backfill job not queued")
	}
	// A user's classification is never sent.
	ps := f.purchases(t, A, 2025)
	var toy PurchaseLine
	for _, p := range ps {
		if l, ok := lineByDesc(p, "Spielzeugauto"); ok {
			toy = l
		}
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := purStore.SetLineClass(ctx, tx, toy.ID, LineClass{Category: LineNone, Classifier: classifierUser, Version: classVersion})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	res, err = f.svc.ClassifyPurchases(ctx, A, false)
	if err != nil {
		t.Fatal(err)
	}
	if f.llm.count() != 2 || res.Classified != 3 || res.Remaining != 0 {
		t.Fatalf("one call per visibility: calls %d %+v", f.llm.count(), res)
	}
	for _, req := range f.llm.reqs {
		if strings.Contains(req.Text, "Spielzeugauto") || strings.Contains(req.Text, "Kaffee") {
			t.Errorf("user-classified or rule-final line sent:\n%s", req.Text)
		}
		if strings.Contains(req.Text, "Monitor") && strings.Contains(req.Text, "Puzzle") && strings.Contains(req.Text, "Dell") {
			t.Error("a batch mixed visibilities")
		}
		if req.Task != classifyTask || req.Policy.AllowFallback || !strings.Contains(string(req.Schema), `"L1"`) {
			t.Errorf("request %s policy %+v", req.Task, req.Policy)
		}
	}
	for _, p := range f.purchases(t, A, 2025) {
		if l, ok := lineByDesc(p, "Dell"); ok && (l.Class.Category != LineArbeitsmittel || l.Class.Classifier != "llm:claude-haiku-5-5" ||
			l.Class.Reason != "it_equipment" || l.Class.Subcategory != "peripheral") {
			t.Errorf("classified monitor %+v", l.Class)
		}
	}

	// An identical text in a new purchase is answered from the cache: no call.
	r3 := mk(scope.Private, day(2025, 3, 1), item("Dell U2723QE Monitor", "349"))
	f.src.mail = append(f.src.mail, r3)
	f.refresh(t, A, 2025)
	res, err = f.svc.ClassifyPurchases(ctx, A, false)
	if err != nil || f.llm.count() != 2 || res.Cached != 1 {
		t.Errorf("cache: %+v %v calls %d", res, err, f.llm.count())
	}

	// The daily budget: the error reaches the job (snooze); nothing is lost.
	r4 := mk(scope.Private, day(2025, 3, 5), item("Ergonomic Monitor Arm", "80"))
	f.src.mail = append(f.src.mail, r4)
	f.refresh(t, A, 2025)
	f.llm.err = fmt.Errorf("wrapped: %w", llm.ErrBudgetExceeded)
	if _, err := f.svc.ClassifyPurchases(ctx, A, false); !errors.Is(err, llm.ErrBudgetExceeded) {
		t.Errorf("budget: %v", err)
	}
	// A model that never fits the schema parks the lines instead of retrying forever.
	f.llm.err = &llm.ValidationError{Task: classifyTask, Detail: "x"}
	res, err = f.svc.ClassifyPurchases(ctx, A, false)
	if err != nil || res.Failed != 1 || res.Remaining != 0 {
		t.Errorf("validation failure: %+v %v", res, err)
	}
}

func TestPurchaseBackfillEstimate(t *testing.T) {
	f := newRegisterFixture(t)
	A, B := f.hh.A, f.hh.B
	f.svc.classify.DailyBudgetUSD = 5
	f.src.mail = []MailPurchase{{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt",
		Merchant: "Amazon.de", Currency: "EUR", Total: ptr(dec("100")), Date: dp(day(2025, 5, 1)),
		Items: []PurchaseItem{item("Monitor", "60"), item("Monitor", "20"), item("Bio Milch", "20")}}}
	est, err := f.svc.PurchaseBackfillEstimate(context.Background(), A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if est.Sources.Mail != 1 || est.Purchases != 1 || est.Lines != 3 || est.LinesNeedingLLM != 1 || est.LLMCalls != 1 ||
		est.EstUSD <= 0 || est.BudgetLeftUSD == nil || *est.BudgetLeftUSD != 5 || est.Existing != 0 || est.Confirmed {
		t.Errorf("estimate %+v", est)
	}
	// T-RLS-7 (store part): B's estimate counts only B's sources.
	est, err = f.svc.PurchaseBackfillEstimate(context.Background(), B, 2025)
	if err != nil || est.Sources.Mail != 0 || est.Purchases != 0 {
		t.Errorf("spouse estimate %+v %v", est, err)
	}
	// The run reports progress privately to the owner.
	if err := f.svc.RunPurchaseBackfill(context.Background(), A, []int{2025}); err != nil {
		t.Fatal(err)
	}
	count := func(s scope.Scope) int {
		var n int
		if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE kind = $1`, KindPurchasesProgress).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(A) != 1 || count(B) != 0 {
		t.Errorf("progress events A %d B %d", count(A), count(B))
	}
}

// TestPurchaseEventHandler covers E1: each source event queues the owner's refresh for the
// record's year; a shared booking's change queues only the account owner's.
func TestPurchaseEventHandler(t *testing.T) {
	f := newRegisterFixture(t)
	A, B := f.hh.A, f.hh.B
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Thalia",
		Currency: "EUR", Total: ptr(dec("10")), Date: dp(day(2025, 6, 1))}
	shared := Outflow{ID: uuid.New(), OwnerID: A.UserID, Shared: true, AccountKind: AccountBank, BookingDate: day(2026, 3, 1),
		Amount: dec("-5"), Currency: "EUR"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{shared}
	h := NewEventHandler(f.db, f.jobs, f.svc.sources, func() time.Time { return today }, discard)
	refreshes := func() []PurchasesRefreshArgs {
		f.jobs.mu.Lock()
		defer f.jobs.mu.Unlock()
		var out []PurchasesRefreshArgs
		for _, a := range f.jobs.args {
			if x, ok := a.(PurchasesRefreshArgs); ok {
				out = append(out, x)
			}
		}
		f.jobs.args = nil
		return out
	}
	ctx := context.Background()
	if err := h.HandleEvent(ctx, events.Event{Kind: evMailReceipt, SubjectKind: "mail_extraction", SubjectID: r.ID,
		OwnerID: A.UserID, HouseholdID: A.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if got := refreshes(); len(got) != 1 || got[0].UserID != A.UserID || got[0].Year != 2025 {
		t.Errorf("mail event: %+v", got)
	}
	// B categorises A's shared booking: A's refresh for 2026, never B's.
	if err := h.HandleEvent(ctx, events.Event{Kind: evFinanceCategorized, SubjectKind: "transaction", SubjectID: shared.ID,
		OwnerID: B.UserID, HouseholdID: B.HouseholdID, Visibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	if got := refreshes(); len(got) != 1 || got[0].UserID != A.UserID || got[0].Year != 2026 {
		t.Errorf("finance event: %+v", got)
	}
	// A refunded return (shipments) and a document matched to its payment (finance) queue the
	// owner's refresh.
	if err := h.HandleEvent(ctx, events.Event{Kind: evShipmentRefund, SubjectKind: "purchase_return", SubjectID: uuid.New(),
		OwnerID: A.UserID, HouseholdID: A.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if got := refreshes(); len(got) == 0 || got[0].UserID != A.UserID {
		t.Errorf("refund event: %+v", got)
	}
	if err := h.HandleEvent(ctx, events.Event{Kind: evFinanceDocument, SubjectKind: "document", SubjectID: uuid.New(),
		OwnerID: A.UserID, HouseholdID: A.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if got := refreshes(); len(got) != 1 || got[0].UserID != A.UserID || got[0].Year != today.Year() {
		t.Errorf("document matched event: %+v", got)
	}
	// Deep events are not followed; unrelated kinds are ignored.
	_ = h.HandleEvent(ctx, events.Event{Kind: evMailReceipt, SubjectID: r.ID, OwnerID: A.UserID, HouseholdID: A.HouseholdID, Depth: 2})
	_ = h.HandleEvent(ctx, events.Event{Kind: "mail.offer_extracted", SubjectID: r.ID, OwnerID: A.UserID, HouseholdID: A.HouseholdID})
	if got := refreshes(); len(got) != 0 {
		t.Errorf("ignored events queued %+v", got)
	}
	// Payroll: evaluation only.
	if err := h.HandleEvent(ctx, events.Event{Kind: evPayrollCertificate, OwnerID: A.UserID, HouseholdID: A.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	evaluations := f.jobsOf("tax.evaluate")
	if got := refreshes(); len(got) != 0 || evaluations == 0 {
		t.Errorf("payroll event: %+v, %d evaluations", got, evaluations)
	}
}
