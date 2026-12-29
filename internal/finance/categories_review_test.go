package finance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// queueGroup finds a group of the queue by its label.
func queueGroup(q CategoryQueue, label string) (ReviewGroup, bool) {
	for _, g := range q.Groups {
		if g.Label == label {
			return g, true
		}
	}
	return ReviewGroup{}, false
}

func TestCategoryQueueAndBulk(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	giro := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	joint := f.account(t, f.hh.B, "DE02120300000000202051", scope.Household)
	spousePriv := f.account(t, f.hh.B, "DE75512108001245126199", scope.Private)
	f.ingest(t, f.hh.A, giro,
		raw("2026-11-01", "-20.00", "Klarna Bank AB", "Klarna Ratenkauf 1"),
		raw("2026-11-02", "-30.00", "Klarna Bank AB", "Klarna Ratenkauf 2"),
		raw("2026-11-02", "-15.50", "Jonas Weber", "Geschenk Anteil"),
		raw("2026-11-04", "-12.00", "Stadtbibliothek Musterstadt", "Gebühr"))
	f.ingest(t, f.hh.B, joint, raw("2026-11-05", "-40.00", "Klarna Bank AB", "Klarna Ratenkauf 3"))
	f.ingest(t, f.hh.B, spousePriv, raw("2026-11-06", "-99.00", "Klarna Bank AB", "Klarna privat"))
	x := &fakeExtractor{fn: answerBy(map[string]struct {
		cat  string
		conf float64
	}{
		"Klarna":          {"shopping.online", 0.4},
		"Stadtbibliothek": {"leisure.culture", 0.78},
	})}
	for _, s := range []scope.Scope{f.hh.A, f.hh.B} {
		if _, err := f.categorizer(nil, x).Run(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	q, err := f.svc.CategoryReview(ctx, f.hh.A, ListAll, true)
	if err != nil {
		t.Fatal(err)
	}
	klarna, ok := queueGroup(q, "Klarna Bank AB")
	if !ok {
		t.Fatalf("queue = %+v", q)
	}
	// A's two own Klarna bookings and B's shared one; B's private booking stays invisible.
	// Klarna is a payment intermediary: the group proposes no merchant rule (it would give every
	// shop paid through Klarna one category).
	if klarna.Count != 3 || klarna.ReviewCount != 3 || klarna.Suggested != "shopping.online" || klarna.RuleField != "" {
		t.Fatalf("klarna group = %+v", klarna)
	}
	lib, ok := queueGroup(q, "Stadtbibliothek Musterstadt")
	if !ok || lib.LowCount != 1 || lib.Items[0].Reason() != QueueLowModel {
		t.Fatalf("low-confidence group = %+v %v", lib, ok)
	}
	if q2, _ := f.svc.CategoryReview(ctx, f.hh.A, ListAll, false); q2.Low != 0 {
		t.Errorf("without low = %+v", q2)
	}
	if q2, _ := f.svc.CategoryReview(ctx, f.hh.A, ListMine, true); q2.Total != q.Total-1 {
		t.Errorf("mine = %d of %d", q2.Total, q.Total)
	}

	// One decision for the group, made a rule: the spouse's private Klarna booking is untouched
	// (A's private rule never reaches it).
	res, err := f.svc.Recategorize(ctx, f.hh.A, BulkCategoryChange{IDs: klarna.IDs, Category: "shopping.clothing",
		Rule: &Rule{Field: FieldCounterparty, Op: OpEquals, Value: "Klarna Bank AB"}})
	if err != nil || res.Changed != 3 || res.Skipped != 0 || res.Rule == nil || !res.RuleCreated || res.Rule.Status != RuleActive {
		t.Fatalf("bulk = %+v %v", res, err)
	}
	if after, _ := f.svc.CategoryReview(ctx, f.hh.A, ListAll, true); func() bool { _, ok := queueGroup(after, "Klarna Bank AB"); return ok }() {
		t.Error("klarna still queued")
	}
	shared, _ := byCounterparty(f.txs(t, f.hh.B, TxFilter{Query: "Ratenkauf 3"}), "Klarna Bank AB")
	if shared.CategoryKey != "shopping.clothing" || shared.CategorySource != SourceUser {
		t.Errorf("shared booking = %+v", shared)
	}
	priv, _ := byCounterparty(f.txs(t, f.hh.B, TxFilter{Query: "privat"}), "Klarna Bank AB")
	if priv.CategoryKey != "" || !priv.NeedsReview {
		t.Errorf("spouse private booking changed: %+v", priv)
	}
	// A new Klarna booking is categorised by the rule on import, before the LLM.
	f.ingest(t, f.hh.A, giro, raw("2026-11-10", "-15.00", "Klarna Bank AB", "Klarna Ratenkauf 4"))
	calls := x.calls
	if _, err := f.categorizer(nil, x).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	n4, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{Query: "Ratenkauf 4"}), "Klarna Bank AB")
	if n4.CategoryKey != "shopping.clothing" || n4.CategorySource != SourceUserRule || x.calls != calls {
		t.Errorf("new booking = %+v calls %d→%d", n4, calls, x.calls)
	}

	// Without a rule: corrections by hand, a suggested rule.
	weber, _ := queueGroup(q, "Jonas Weber")
	res, err = f.svc.Recategorize(ctx, f.hh.A, BulkCategoryChange{IDs: append(weber.IDs, uuid.New()), Category: "other.misc"})
	if err != nil || res.Changed != 1 || res.Skipped != 1 || res.Rule == nil || res.Rule.Status != RuleSuggested {
		t.Fatalf("bulk without rule = %+v %v", res, err)
	}
	// The spouse cannot categorise A's private booking.
	if res, err := f.svc.Recategorize(ctx, f.hh.B, BulkCategoryChange{IDs: lib.IDs, Category: "other.misc"}); err != nil ||
		res.Changed != 0 || res.Skipped != 1 {
		t.Errorf("spouse bulk = %+v %v", res, err)
	}
	if _, err := f.svc.Recategorize(ctx, f.hh.A, BulkCategoryChange{Category: "other.misc"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty bulk: %v", err)
	}
}

func TestRuleRetroPreviewAndExplain(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	giro := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	savings := f.account(t, f.hh.A, "DE75512108001245126199", scope.Private)
	f.ingest(t, f.hh.A, giro,
		raw("2026-11-01", "-9.99", "PayPal Europe", "Einkauf bei Mondkiosk"),
		raw("2026-11-02", "-9.99", "PayPal Europe", "Einkauf bei Mondkiosk Nov"),
		raw("2026-11-03", "-4.50", "PayPal Europe", "Einkauf bei Mondkiosk Gift"),
		raw("2026-11-04", "-9.99", "PayPal Europe", "Einkauf bei Mondkiosk hand"),
		raw("2026-11-05", "-9.99", "PayPal Europe", "Einkauf bei Mondkiosk pair"),
		raw("2026-11-06", "-55.08", "ARD ZDF Deutschlandradio Beitragsservice", "Rundfunk"))
	f.ingest(t, f.hh.A, savings, raw("2026-11-05", "9.99", "Ich", "Umbuchung"))
	x := &fakeExtractor{fn: answerBy(map[string]struct {
		cat  string
		conf float64
	}{"PayPal": {"shopping.online", 0.9}})}
	if _, err := f.categorizer(nil, x).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	all := f.txs(t, f.hh.A, TxFilter{})
	find := func(purpose string) Transaction {
		for _, x := range all {
			if x.Purpose == purpose {
				return x
			}
		}
		t.Fatalf("%s missing", purpose)
		return Transaction{}
	}
	hand := find("Einkauf bei Mondkiosk hand")
	if _, _, err := f.svc.Categorize(ctx, f.hh.A, hand.ID, CategoryChange{Category: "leisure.hobbies"}); err != nil {
		t.Fatal(err)
	}
	// The pairing made this one a transfer (simulated: what pairs.go stores).
	paired := find("Einkauf bei Mondkiosk pair")
	f.db.MustExec(t, f.hh.A, `UPDATE transactions SET category_key = 'transfers.internal', category_source = 'pair',
		is_transfer = true, pre_pair = '{"category":"shopping.online"}' WHERE id = $1`, paired.ID)

	draft := Rule{Field: FieldPurpose, Op: OpRegex, Value: `einkauf bei mondkiosk`, AmountMin: dec("5"), Direction: DirDebit,
		CategoryKey: "subscriptions.streaming"}
	p, err := f.svc.PreviewRule(ctx, f.hh.A, draft)
	if err != nil || p.Matches != 4 || p.Change != 2 || p.Protected != 2 {
		t.Fatalf("preview = %+v %v", p, err)
	}
	// Created without «apply to existing»: only the review queue (empty here) is touched.
	r, err := f.svc.CreateRule(ctx, f.hh.A, draft)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.txs(t, f.hh.A, TxFilter{Category: "subscriptions"}); len(got) != 0 {
		t.Fatalf("applied without opt-in: %+v", got)
	}
	n, err := f.svc.ApplyRule(ctx, f.hh.A, r.ID)
	if err != nil || n != 2 {
		t.Fatalf("apply = %d %v", n, err)
	}
	if again, _ := f.svc.ApplyRule(ctx, f.hh.A, r.ID); again != 0 {
		t.Errorf("second apply = %d", again)
	}
	all = f.txs(t, f.hh.A, TxFilter{})
	if got := find("Einkauf bei Mondkiosk hand"); got.CategoryKey != "leisure.hobbies" || got.CategorySource != SourceUser {
		t.Errorf("hand overwritten: %+v", got)
	}
	if got := find("Einkauf bei Mondkiosk pair"); got.CategoryKey != "transfers.internal" || got.CategorySource != SourcePair {
		t.Errorf("pair overwritten: %+v", got)
	}
	if got := find("Einkauf bei Mondkiosk Gift"); got.CategoryKey != "shopping.online" {
		t.Errorf("below the amount: %+v", got)
	}
	rules, _ := f.svc.ListRules(ctx, f.hh.A)
	for _, x := range rules {
		if x.ID == r.ID && (x.AppliedAt == nil || x.Hits != 2) {
			t.Errorf("rule after apply = %+v", x)
		}
	}

	// Why: the rule; a keyword; by hand; a rule that now matches an older LLM category.
	nov := find("Einkauf bei Mondkiosk Nov")
	e, err := f.svc.ExplainCategory(ctx, f.hh.A, nov.ID)
	if err != nil || e.Source != SourceUserRule || e.Rule == nil || e.Rule.ID != r.ID {
		t.Fatalf("explain rule = %+v %v", e, err)
	}
	e, _ = f.svc.ExplainCategory(ctx, f.hh.A, find("Rundfunk").ID)
	if e.Source != SourceHardRule || e.Hard != HardKeyword || e.Keyword == "" {
		t.Errorf("explain keyword = %+v", e)
	}
	e, _ = f.svc.ExplainCategory(ctx, f.hh.A, hand.ID)
	if e.Source != SourceUser || !e.ByMe || e.LastChange == nil || e.LastChange.From != "shopping.online" || e.NowRule != nil {
		t.Errorf("explain by hand = %+v", e)
	}
	if _, err := f.svc.ExplainCategory(ctx, f.hh.B, nov.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse explains a private booking: %v", err)
	}
	// Editing: a narrower amount; the rule is gone from the explanation once deleted.
	max5 := dec("4")
	if _, err := f.svc.UpdateRule(ctx, f.hh.A, r.ID, RulePatch{AmountMax: max5}); !errors.Is(err, ErrInvalid) {
		t.Errorf("min > max: %v", err)
	}
	disabled := RuleDisabled
	if got, err := f.svc.UpdateRule(ctx, f.hh.A, r.ID, RulePatch{Status: &disabled, ClearAmountMin: true}); err != nil ||
		got.Status != RuleDisabled || got.AmountMin != nil {
		t.Errorf("disable = %+v %v", got, err)
	}
	if _, err := f.svc.ApplyRule(ctx, f.hh.A, r.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("apply disabled: %v", err)
	}
	if _, err := f.svc.UpdateRule(ctx, f.hh.B, r.ID, RulePatch{Status: &disabled}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits private rule: %v", err)
	}
	if err := f.svc.DeleteRule(ctx, f.hh.A, r.ID); err != nil {
		t.Fatal(err)
	}
	if e, _ := f.svc.ExplainCategory(ctx, f.hh.A, nov.ID); !e.RuleGone {
		t.Errorf("deleted rule = %+v", e)
	}
}

func TestRuleAccountsAndOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	priv := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	spouse := f.account(t, f.hh.B, "DE75512108001245126199", scope.Private)
	if _, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldAny, AccountID: &priv.ID, AmountMax: dec("3"),
		CategoryKey: "dining.restaurant", Visibility: scope.Household}); !errors.Is(err, ErrInvalid) {
		t.Errorf("household rule on a private account: %v", err)
	}
	if _, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldAny, AccountID: &spouse.ID, AmountMax: dec("3"),
		CategoryKey: "dining.restaurant"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("rule on the spouse's account: %v", err)
	}
	small, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldAny, AccountID: &joint.ID, AmountMax: dec("3"),
		CategoryKey: "dining.restaurant", Visibility: scope.Household})
	if err != nil || small.AccountName == "" {
		t.Fatalf("account rule = %+v %v", small, err)
	}
	cafe, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldCounterparty, Op: OpContains, Value: "baeckerei",
		CategoryKey: "groceries.bakery", Visibility: scope.Household})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldCounterparty, Op: OpContains, Value: "BAECKEREI",
		CategoryKey: "groceries.bakery", Visibility: scope.Household}); err != nil || again.ID != cafe.ID {
		t.Errorf("same conditions return the existing rule: %+v %v", again, err)
	}
	// The counterparty rule is more specific in text, but the order decides.
	if _, err := f.svc.ReorderRules(ctx, f.hh.A, []uuid.UUID{cafe.ID, small.ID}); err != nil {
		t.Fatal(err)
	}
	f.ingest(t, f.hh.A, joint, raw("2026-11-01", "-2.50", "Baeckerei Mayer", "Brezel"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	got, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Baeckerei Mayer")
	if got.CategoryKey != "groceries.bakery" {
		t.Fatalf("ordered = %+v", got)
	}
	if _, err := f.svc.ReorderRules(ctx, f.hh.B, []uuid.UUID{cafe.ID}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse reorders: %v", err)
	}
	// The spouse sees the shared rules, with the shared account's name.
	rules, err := f.svc.ListRules(ctx, f.hh.B)
	if err != nil || len(rules) != 2 || rules[0].OwnerID != f.hh.A.UserID {
		t.Fatalf("spouse rules = %+v %v", rules, err)
	}
	// Deleting the account deletes the rules naming it.
	f.db.MustExec(t, f.hh.A, `DELETE FROM accounts WHERE id = $1`, joint.ID)
	var n int
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_rules WHERE account_id IS NOT NULL`).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("account rules after delete: %d %v", n, err)
	}
}

func TestCategoryHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	giro := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, giro, raw("2026-11-01", "-20.00", "Gartenbau Kowalski", "Ratenkauf"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv := NewServer(f.svc, f.bank, func() time.Time { return t0 })
	srv.cats = f.svc
	Mount(mux, httpx.Chain{withScope(f.hh.A)}, srv, discard)

	rec := do(t, mux, "GET", "/api/finance/category-review?scope=all", "", nil)
	if rec.Code != 200 {
		t.Fatalf("queue: %d %s", rec.Code, rec.Body)
	}
	var q struct {
		Groups []struct {
			IDs       []uuid.UUID `json:"ids"`
			RuleField string      `json:"rule_field"`
			RuleValue string      `json:"rule_value"`
			Items     []struct {
				Reason string `json:"reason"`
			} `json:"items"`
		} `json:"groups"`
		Review int `json:"review"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &q); err != nil || len(q.Groups) != 1 || q.Review != 1 ||
		q.Groups[0].Items[0].Reason != "review" || q.Groups[0].RuleField != "merchant" {
		t.Fatalf("queue body = %s", rec.Body)
	}
	body, _ := json.Marshal(map[string]any{"field": "purpose", "op": "regex", "value": "(", "category": "groceries"})
	if rec := do(t, mux, "POST", "/api/finance/rules/preview", "application/json", body); rec.Code != 400 {
		t.Errorf("bad regex preview: %d %s", rec.Code, rec.Body)
	}
	body, _ = json.Marshal(map[string]any{"field": "merchant", "op": "equals", "value": "Gartenbau Kowalski", "category": "shopping.online",
		"amount_max": "50"})
	rec = do(t, mux, "POST", "/api/finance/rules/preview", "application/json", body)
	if rec.Code != 200 || !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	var p struct {
		Change int `json:"change"`
		Review int `json:"review"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if p.Change != 1 || p.Review != 1 {
		t.Errorf("preview body = %s", rec.Body)
	}
	body, _ = json.Marshal(map[string]any{"ids": q.Groups[0].IDs, "category": "shopping.online",
		"rule": map[string]any{"field": q.Groups[0].RuleField, "op": "equals", "value": q.Groups[0].RuleValue}})
	rec = do(t, mux, "POST", "/api/finance/category-review/apply", "application/json", body)
	if rec.Code != 200 {
		t.Fatalf("apply: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		Changed int `json:"changed"`
		Rule    struct {
			ID string `json:"id"`
		} `json:"rule"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Changed != 1 || res.Rule.ID == "" {
		t.Fatalf("apply body = %s", rec.Body)
	}
	body, _ = json.Marshal(map[string]any{"name": "Klarna", "amount_min": "1", "priority": 5})
	rec = do(t, mux, "PATCH", "/api/finance/rules/"+res.Rule.ID, "application/json", body)
	if rec.Code != 200 {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body)
	}
	var edited struct {
		Name      string `json:"name"`
		AmountMin string `json:"amount_min"`
		Priority  int    `json:"priority"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &edited)
	if edited.Name != "Klarna" || edited.AmountMin != "1.00" || edited.Priority != 5 {
		t.Errorf("edited = %s", rec.Body)
	}
	body, _ = json.Marshal(map[string]any{"clear": []string{"amount_min"}})
	edited.AmountMin = ""
	if rec := do(t, mux, "PATCH", "/api/finance/rules/"+res.Rule.ID, "application/json", body); rec.Code != 200 ||
		json.Unmarshal(rec.Body.Bytes(), &edited) != nil || edited.AmountMin != "" {
		t.Errorf("clear: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, mux, "POST", "/api/finance/rules/"+res.Rule.ID+"/apply", "", nil); rec.Code != 200 {
		t.Errorf("apply rule: %d %s", rec.Code, rec.Body)
	}
	tx := f.txs(t, f.hh.A, TxFilter{})[0]
	rec = do(t, mux, "GET", "/api/finance/transactions/"+tx.ID.String()+"/category-explanation", "", nil)
	if rec.Code != 200 {
		t.Fatalf("explain: %d %s", rec.Code, rec.Body)
	}
	var e struct {
		Source string `json:"category_source"`
		ByMe   bool   `json:"by_me"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Source != "user" || !e.ByMe {
		t.Errorf("explain body = %s", rec.Body)
	}
	body, _ = json.Marshal(map[string]any{"ids": []string{res.Rule.ID}})
	if rec := do(t, mux, "PUT", "/api/finance/rules/order", "application/json", body); rec.Code != 200 {
		t.Errorf("order: %d %s", rec.Code, rec.Body)
	}
	// Not wired: 404.
	bare := http.NewServeMux()
	Mount(bare, httpx.Chain{withScope(f.hh.A)}, NewServer(f.svc, f.bank, func() time.Time { return t0 }), discard)
	if rec := do(t, bare, "GET", "/api/finance/category-review", "", nil); rec.Code != 404 {
		t.Errorf("unwired: %d", rec.Code)
	}
}

// Review finding: a household rule applied to existing bookings must not overwrite what the other
// member's own (private, hidden) rules decided on their shared bookings — neither a category nor a
// transfer — and the import keeps agreeing with history.
func TestHouseholdRuleKeepsSpouseRuleDecisions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.account(t, f.hh.B, "DE02120300000000202051", scope.Household)
	for _, r := range []Rule{
		{Field: FieldCounterparty, Op: OpContains, Value: "Foo GmbH", CategoryKey: "transfers.internal"},
		{Field: FieldCounterparty, Op: OpContains, Value: "Bar AG", CategoryKey: "dining.restaurant"},
	} {
		if _, err := f.svc.CreateRule(ctx, f.hh.B, r); err != nil {
			t.Fatal(err)
		}
	}
	f.ingest(t, f.hh.B, joint, raw("2026-11-01", "-10.00", "Foo GmbH", "Foo 1"),
		raw("2026-11-02", "-20.00", "Bar AG", "Bar 1"), raw("2026-11-03", "-30.00", "Bar AG Filiale", "unsure"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.B); err != nil {
		t.Fatal(err)
	}
	// One more of B's shared bookings the LLM categorised: a household rule may still change it.
	llm, _ := byCounterparty(f.txs(t, f.hh.B, TxFilter{Query: "unsure"}), "Bar AG Filiale")
	f.db.MustExec(t, f.hh.B, `UPDATE transactions SET category_key = 'shopping.other', category_source = 'llm',
		category_rule_id = NULL, needs_review = false WHERE id = $1`, llm.ID)

	for _, v := range []string{"Foo", "Bar"} {
		draft := Rule{Field: FieldCounterparty, Op: OpContains, Value: v, CategoryKey: "shopping.online", Visibility: scope.Household}
		p, err := f.svc.PreviewRule(ctx, f.hh.A, draft)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.svc.CreateRuleWith(ctx, f.hh.A, draft, true); err != nil {
			t.Fatal(err)
		}
		if v == "Foo" && (p.Change != 0 || p.Protected != 1) {
			t.Errorf("preview %s = %+v", v, p)
		}
		if v == "Bar" && (p.Change != 1 || p.Protected != 1) {
			t.Errorf("preview %s = %+v", v, p)
		}
	}
	all := f.txs(t, f.hh.B, TxFilter{})
	foo, _ := byCounterparty(all, "Foo GmbH")
	bar, _ := byCounterparty(all, "Bar AG")
	other, _ := byCounterparty(all, "Bar AG Filiale")
	if foo.CategoryKey != "transfers.internal" || !foo.IsTransfer {
		t.Errorf("spouse transfer overwritten: %+v", foo)
	}
	if bar.CategoryKey != "dining.restaurant" {
		t.Errorf("spouse rule category overwritten: %+v", bar)
	}
	if other.CategoryKey != "shopping.online" || other.CategorySource != SourceUserRule {
		t.Errorf("llm category kept: %+v", other)
	}
	// The drawer of A does not offer A's rule as the one that "would match now".
	e, err := f.svc.ExplainCategory(ctx, f.hh.A, bar.ID)
	if err != nil || !e.RuleGone || e.NowRule != nil {
		t.Errorf("explain = %+v %v", e, err)
	}
}

// Review finding: creating a rule whose conditions an existing one has (disabled, or a dismissed
// suggestion) stores the new category and settings instead of reviving the old ones.
func TestCreateRuleOverExistingConditions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	f.ingest(t, f.hh.A, joint, raw("2026-11-01", "-10.00", "Foo GmbH", "Foo 1"))
	old, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldCounterparty, Op: OpEquals, Value: "Foo GmbH",
		CategoryKey: "shopping.online"})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []RuleStatus{RuleDisabled, RuleDismissed} {
		if _, err := f.svc.SetRuleStatus(ctx, f.hh.A, old.ID, st); err != nil {
			t.Fatal(err)
		}
		cat := map[RuleStatus]string{RuleDisabled: "dining.restaurant", RuleDismissed: "fees.bank"}[st]
		r, n, err := f.svc.CreateRuleWith(ctx, f.hh.A, Rule{Field: FieldCounterparty, Op: OpEquals, Value: "Foo GmbH",
			CategoryKey: cat, Name: "new", Visibility: scope.Household, Priority: 7}, true)
		if err != nil || r.ID != old.ID || r.CategoryKey != cat || r.Name != "new" || r.Visibility != scope.Household ||
			r.Priority != 7 || r.Status != RuleActive || n != 1 {
			t.Fatalf("%s: rule = %+v applied %d %v", st, r, n, err)
		}
		got, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Foo GmbH")
		if got.CategoryKey != cat {
			t.Errorf("%s: booking = %+v", st, got)
		}
	}
}

// Review finding: «chosen by hand by you» only when the caller's own last correction is the
// category the booking has now.
func TestExplainByMeOnlyForCurrentChoice(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	f.ingest(t, f.hh.A, joint, raw("2026-11-01", "-10.00", "Foo GmbH", "Foo 1"))
	tx, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Foo GmbH")
	if _, _, err := f.svc.Categorize(ctx, f.hh.A, tx.ID, CategoryChange{Category: "shopping.online"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := f.svc.ExplainCategory(ctx, f.hh.A, tx.ID); !e.ByMe {
		t.Errorf("own choice: %+v", e)
	}
	if _, _, err := f.svc.Categorize(ctx, f.hh.B, tx.ID, CategoryChange{Category: "dining.restaurant"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := f.svc.ExplainCategory(ctx, f.hh.A, tx.ID); e.ByMe || e.LastChange == nil {
		t.Errorf("spouse changed it since: %+v", e)
	}
	if e, _ := f.svc.ExplainCategory(ctx, f.hh.B, tx.ID); !e.ByMe {
		t.Errorf("spouse's choice: %+v", e)
	}
}

// Merge review finding: a booking the stories run categorised is protected from rules, so the
// drawer offers no rule that "would match now".
func TestExplainStoryBookingOffersNoRule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.account(t, f.hh.A, "DE02120300000000202051", scope.Private)
	f.ingest(t, f.hh.A, acc, raw("2026-11-01", "25.00", "Anna Muster", "Kino zurueck"))
	tx, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Anna Muster")
	if err := f.db.InScope(ctx, f.hh.A, func(dbtx pgx.Tx) error {
		_, err := dbtx.Exec(ctx, `UPDATE transactions SET category_key = 'income.reimbursement', category_source = 'story'
			WHERE id = $1`, tx.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	draft := Rule{Field: FieldCounterparty, Op: OpContains, Value: "Anna", CategoryKey: "shopping.online", Visibility: scope.Private}
	if _, _, err := f.svc.CreateRuleWith(ctx, f.hh.A, draft, false); err != nil {
		t.Fatal(err)
	}
	e, err := f.svc.ExplainCategory(ctx, f.hh.A, tx.ID)
	if err != nil || e.Source != SourceStory || e.NowRule != nil {
		t.Fatalf("explain story booking = %+v %v", e, err)
	}
}
