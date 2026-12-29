package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// answerBy scripts the model: the first counterparty substring found in a line decides.
func answerBy(rules map[string]struct {
	cat  string
	conf float64
}) func(llm.ExtractRequest) (*llm.Extraction, error) {
	return func(req llm.ExtractRequest) (*llm.Extraction, error) {
		var items []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(req.Text), "\n") {
			id, _, _ := strings.Cut(line, " | ")
			for sub, a := range rules {
				if strings.Contains(line, sub) {
					items = append(items, map[string]any{"id": id, "category": a.cat, "confidence": a.conf})
					break
				}
			}
		}
		b, _ := json.Marshal(map[string]any{"items": items})
		return &llm.Extraction{JSON: b, Provider: "anthropic", Model: "claude-haiku-5-5"}, nil
	}
}

func TestPipelineOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	giro := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	savings := f.account(t, f.hh.A, "DE75512108001245126199", scope.Private)
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)

	emb := newFakeEmbedder().on("Backstube", "bakery bread rolls").on("Bäckerei", "bakery bread rolls")
	// A labelled neighbour for the kNN step: seen by the pipeline once (so it has an embedding),
	// then set by hand without teaching the merchant.
	f.ingest(t, f.hh.A, giro, raw("2026-10-01", "-4.20", "Backstube Mayer", "Brötchen"))
	if _, err := f.categorizer(emb, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	f.db.MustExec(t, f.hh.A, `UPDATE transactions SET category_key = 'groceries.bakery', category_source = 'user',
		needs_review = false WHERE counterparty = 'Backstube Mayer'`)
	// User rules: one that a hard rule must beat, one that must beat the merchant directory.
	for _, r := range []Rule{
		{Field: FieldCounterparty, Op: OpContains, Value: "Ich selbst", CategoryKey: "other.misc"},
		{Field: FieldMerchant, Op: OpEquals, Value: "Amazon", CategoryKey: "work.equipment"},
	} {
		if _, err := f.svc.CreateRule(ctx, f.hh.A, r); err != nil {
			t.Fatal(err)
		}
	}
	toSavings := raw("2026-11-10", "-500.00", "Ich selbst", "Sparen")
	toSavings.CounterpartyIBAN = savings.IBAN
	f.ingest(t, f.hh.A, giro,
		toSavings,
		raw("2026-11-11", "-129.99", "AMZN Mktp DE*1A2B3C", "Bestellung 302-1234"),
		raw("2026-11-12", "-54.12", "REWE Markt GmbH", "Kartenzahlung girocard"),
		raw("2026-11-13", "-3.80", "Bäckerei Schmidt", "Kartenzahlung"),
		raw("2026-11-14", "-12.00", "Stadtbibliothek Berlin", "Jahresgebühr"),
		raw("2026-11-15", "-50.00", "Max Mustermann", "Danke"))
	f.ingest(t, f.hh.A, joint, raw("2026-11-16", "-310.00", "Kinderladen Sonnenschein e.V.", "Beitrag November"))

	x := &fakeExtractor{fn: answerBy(map[string]struct {
		cat  string
		conf float64
	}{
		"Stadtbibliothek": {"leisure.culture", 0.92},
		"Max Mustermann":  {"other.misc", 0.3},
		"Kinderladen":     {"children.childcare", 0.95},
	})}
	more, err := f.categorizer(emb, x).Run(ctx, f.hh.A)
	if err != nil || more {
		t.Fatalf("run: more=%v err=%v", more, err)
	}
	all := f.txs(t, f.hh.A, TxFilter{})
	want := []struct {
		counterparty string
		category     string
		source       CategorySource
		review       bool
		tag          TaxTag
	}{
		{"Ich selbst", "transfers.internal", SourceHardRule, false, ""},
		{"AMZN Mktp DE*1A2B3C", "work.equipment", SourceUserRule, false, TagWerbungskosten},
		{"REWE Markt GmbH", "groceries.supermarket", SourceMerchant, false, ""},
		{"Bäckerei Schmidt", "groceries.bakery", SourceKNN, false, ""},
		{"Stadtbibliothek Berlin", "leisure.culture", SourceLLM, false, ""},
		{"Max Mustermann", "", "", true, ""},
		{"Kinderladen Sonnenschein e.V.", "children.childcare", SourceLLM, false, TagKinderbetreuung},
	}
	for _, w := range want {
		got, ok := byCounterparty(all, w.counterparty)
		if !ok {
			t.Fatalf("%s missing", w.counterparty)
		}
		if got.CategoryKey != w.category || got.CategorySource != w.source || got.NeedsReview != w.review || got.TaxTag != w.tag {
			t.Errorf("%s: category=%q source=%q review=%v tag=%q, want %+v", w.counterparty, got.CategoryKey,
				got.CategorySource, got.NeedsReview, got.TaxTag, w)
		}
	}
	if mm, _ := byCounterparty(all, "Max Mustermann"); mm.SuggestedCategory != "other.misc" {
		t.Errorf("review suggestion = %q", mm.SuggestedCategory)
	}
	if tr, _ := byCounterparty(all, "Ich selbst"); !tr.IsTransfer {
		t.Error("own transfer not marked")
	}
	if a, _ := byCounterparty(all, "AMZN Mktp DE*1A2B3C"); a.MerchantName != "Amazon" {
		t.Errorf("merchant = %q", a.MerchantName)
	}
	// One LLM call per visibility: private and household rows never share a batch.
	if x.calls != 2 {
		t.Fatalf("llm calls = %d", x.calls)
	}
	for _, text := range x.texts {
		if strings.Contains(text, "Kinderladen") && strings.Contains(text, "Stadtbibliothek") {
			t.Errorf("batch mixes visibilities: %q", text)
		}
	}
	// The confident LLM answer is remembered per merchant; the next booking costs no call.
	f.ingest(t, f.hh.A, giro, raw("2026-11-20", "-2.00", "Stadtbibliothek Berlin", "Mahngebühr"))
	if _, err := f.categorizer(emb, x).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	again, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{Limit: 1}), "Stadtbibliothek Berlin")
	if again.CategoryKey != "leisure.culture" || again.CategorySource != SourceMerchant || x.calls != 2 {
		t.Errorf("cached merchant: %+v calls=%d", again, x.calls)
	}
	// Every row got an embedding; the second run embedded only the new one.
	var missing int
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE embedding IS NULL AND counterparty <> 'Backstube Mayer'`).Scan(&missing)
	}); err != nil || missing != 0 {
		t.Errorf("rows without embedding: %d %v", missing, err)
	}
	if emb.calls != 3 {
		t.Errorf("embed calls = %d", emb.calls)
	}
}

func TestPipelineWithoutModels(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a, raw("2026-11-14", "-12.00", "Stadtbibliothek Berlin", "Jahresgebühr"),
		raw("2026-11-15", "4120.00", "Arbeitgeber GmbH", "Lohn/Gehalt 11/2026"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	all := f.txs(t, f.hh.A, TxFilter{})
	if lib, _ := byCounterparty(all, "Stadtbibliothek Berlin"); !lib.NeedsReview {
		t.Errorf("without a model the unknown merchant goes to review: %+v", lib)
	}
	if sal, _ := byCounterparty(all, "Arbeitgeber GmbH"); sal.CategoryKey != "income.salary" {
		t.Errorf("salary = %+v", sal)
	}
	// The spouse's run does not touch A's rows.
	f.ingest(t, f.hh.A, a, raw("2026-11-16", "-1.00", "Kiosk", "x"))
	if more, err := f.categorizer(nil, nil).Run(ctx, f.hh.B); err != nil || more {
		t.Fatalf("spouse run: %v %v", more, err)
	}
	if k, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Kiosk"); k.NeedsReview || k.CategoryKey != "" {
		t.Errorf("spouse's run categorised A's row: %+v", k)
	}
}

func TestPipelineModelFailures(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantErr    error
		wantReview bool
	}{
		{"budget", fmt.Errorf("wrapped: %w", llm.ErrBudgetExceeded), errBudget, false},
		{"invalid answer", &llm.ValidationError{Task: "x"}, nil, true},
		{"refused", llm.ErrRefused, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
			f.ingest(t, f.hh.A, a, raw("2026-11-14", "-12.00", "Stadtbibliothek Berlin", "Jahresgebühr"))
			x := &fakeExtractor{fn: func(llm.ExtractRequest) (*llm.Extraction, error) { return nil, tc.err }}
			_, err := f.categorizer(nil, x).Run(ctx, f.hh.A)
			if !errors.Is(err, tc.wantErr) && !(tc.wantErr == nil && err == nil) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			got := f.txs(t, f.hh.A, TxFilter{})[0]
			if got.NeedsReview != tc.wantReview || got.CategoryKey != "" {
				t.Errorf("after %s: %+v", tc.name, got)
			}
		})
	}
}

func TestPipelineDeterministicOrder(t *testing.T) {
	own := map[string]bool{"DE75512108001245126199": true}
	rules := orderRules([]Rule{
		{Field: FieldPurpose, Op: OpContains, Value: "wohnung", CategoryKey: "housing.rent", Status: RuleActive},
		{Field: FieldCounterparty, Op: OpEquals, Value: "vermieter hausverwaltung", CategoryKey: "housing.utilities", Status: RuleActive},
		{Field: FieldMerchant, Op: OpEquals, Value: "rewe", CategoryKey: "dining.restaurant", Status: RuleSuggested},
	}, uuid.Nil)
	learned := map[string]learnedMerchant{"cafe luna": {Category: "dining.restaurant", Source: "llm", Confidence: 0.9},
		"weird": {Category: "other.misc", Source: "llm", Confidence: 0.5}}
	tests := []struct {
		name         string
		counterparty string
		purpose      string
		iban         string
		code         string
		amount       string
		want         string
		source       CategorySource
	}{
		{"own iban beats everything", "Vermieter Hausverwaltung", "Miete", "DE75 5121 0800 1245 1261 99", "", "-1", "transfers.internal", SourceHardRule},
		{"salary code", "Arbeitgeber", "Abrechnung", "", "NTRF+153+9310", "100", "income.salary", SourceHardRule},
		{"salary code needs a credit", "Arbeitgeber", "Rückzahlung", "", "153", "-100", "", ""},
		{"keyword", "ARD ZDF Deutschlandradio Beitragsservice", "Rundfunk", "", "", "-55.08", "housing.broadcast", SourceHardRule},
		{"exact rule before contains", "Vermieter Hausverwaltung", "Wohnung 11", "", "", "-1240", "housing.utilities", SourceUserRule},
		{"contains rule", "Hausverwaltung Nord", "Wohnung 11", "", "", "-1240", "housing.rent", SourceUserRule},
		{"suggested rule does nothing", "REWE Markt GmbH", "x", "", "", "-1", "groceries.supermarket", SourceMerchant},
		{"learned merchant", "Cafe Luna", "", "", "", "-1", "dining.restaurant", SourceMerchant},
		{"unsure learned merchant", "Weird", "", "", "", "-1", "", ""},
		{"nothing", "Max Mustermann", "Danke", "", "", "-1", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := candidate{Amount: decimal.RequireFromString(tc.amount), Counterparty: tc.counterparty, Purpose: tc.purpose,
				CounterpartyIBAN: tc.iban, BankTxCode: tc.code}
			c.Merchant, c.HasMerchant = normalizeMerchant(c.Counterparty, c.Purpose)
			d, ok := deterministic(c, own, rules, learned)
			if d.Category != tc.want || d.Source != tc.source || ok != (tc.want != "") {
				t.Errorf("got %+v %v, want %s/%s", d, ok, tc.want, tc.source)
			}
		})
	}
}

func TestVote(t *testing.T) {
	tests := []struct {
		name string
		ns   []neighbour
		want string
	}{
		{"agreeing neighbours", []neighbour{{"groceries", 0.97}, {"groceries", 0.95}, {"shopping", 0.80}}, "groceries"},
		{"weak majority", []neighbour{{"groceries", 0.97}, {"groceries", 0.95}, {"shopping", 0.93}}, ""},
		{"too far", []neighbour{{"groceries", 0.85}}, ""},
		{"split", []neighbour{{"a", 0.95}, {"b", 0.95}}, ""},
		{"none", nil, ""},
	}
	for _, tc := range tests {
		d, ok := vote(tc.ns, 0.9, 0.75)
		if d.Category != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %+v %v", tc.name, d, ok)
		}
	}
}

func TestCategorizeWorker(t *testing.T) {
	f := newFixture(t)
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a, raw("2026-11-14", "-12.00", "Stadtbibliothek Berlin", "Jahresgebühr"))
	budget := &fakeExtractor{fn: func(llm.ExtractRequest) (*llm.Extraction, error) { return nil, llm.ErrBudgetExceeded }}
	w := NewCategorizeWorker(f.categorizer(nil, budget))
	r, err := jobstest.Run(t, f.db, w, CategorizeArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil)
	if err != nil || r.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("over budget: %+v %v", r, err)
	}
	w = NewCategorizeWorker(f.categorizer(nil, nil))
	r, err = jobstest.Run(t, f.db, w, CategorizeArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil)
	if err != nil || r.EventKind != river.EventKindJobCompleted {
		t.Fatalf("done: %+v %v", r, err)
	}
	// A backlog larger than one batch snoozes to continue.
	c := f.categorizer(nil, nil)
	c.cfg.BatchSize = 1
	f.ingest(t, f.hh.A, a, raw("2026-11-15", "-1.00", "X", "1"), raw("2026-11-16", "-1.00", "Y", "2"))
	r, err = jobstest.Run(t, f.db, NewCategorizeWorker(c), CategorizeArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil)
	if err != nil || r.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("backlog: %+v %v", r, err)
	}
	if opts := (CategorizeArgs{}).InsertOpts(); !opts.UniqueOpts.ByArgs || opts.Queue != jobs.QueueDefault {
		t.Errorf("insert opts = %+v", opts)
	} else if slices.Contains(opts.UniqueOpts.ByState, rivertype.JobStateCompleted) {
		t.Errorf("a completed run must not block the next import's run: %+v", opts.UniqueOpts.ByState)
	}
}
