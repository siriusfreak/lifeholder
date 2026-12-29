package finance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		check   func(Config) bool
		wantErr bool
	}{
		{"defaults", nil, func(c Config) bool {
			return c.MaxUploadBytes == DefaultMaxUploadBytes && c.LLMModel == ""
		}, false},
		// The bank provider's keys are the enablebanking plugin's: finance reads none of them.
		{"set", map[string]string{"ENABLEBANKING_APP_ID": "app", "ENABLEBANKING_BASE_URL": "ftp://x",
			"FINANCE_MAX_UPLOAD_MB": "5", "FINANCE_LLM_MODEL": "claude-haiku-5-5"},
			func(c Config) bool { return c.MaxUploadBytes == 5<<20 && c.LLMModel == "claude-haiku-5-5" }, false},
		{"bad size", map[string]string{"FINANCE_MAX_UPLOAD_MB": "0"}, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr || (err == nil && !tc.check(got)) {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

// nopDB satisfies ModuleDB for wiring tests that never touch the database.
type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	m, err := New(Config{}, Deps{DB: nopDB{}, Publisher: events.NewOutbox(nil, &recordingInserter{}, clock.System{}),
		Jobs: &recordingInserter{}, Sealer: testSealer(t), Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 2 {
		t.Errorf("periodic jobs = %d", len(c.Periodic()))
	}
	if _, err := set.ActionRegistry(); err != nil {
		t.Fatal(err)
	}
	// The query tool and the diagnostics; the corrections come with a planner (§9.67).
	if tools, err := set.ToolRegistry(); err != nil || !slices.Equal(tools.Names(),
		[]string{"explain_receipt", "finance_health", "finance_review", "list_categories", "query_transactions"}) {
		t.Fatalf("tools = %v %v", tools, err)
	}
	if _, err := set.RefRegistry(); err != nil {
		t.Fatal(err)
	}
	if ch, err := set.Chunkers(); err != nil || ch[SubjectTransaction] == nil {
		t.Fatalf("chunkers = %v %v", ch, err)
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{withScope(me)})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/finance/categories", nil))
	if rec.Code != 200 {
		t.Fatalf("categories route: %d", rec.Code)
	}
	// Without Enable Banking the bank endpoints say so instead of failing.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/finance/bank/aspsps", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("banks without config: %d", rec.Code)
	}
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Error("module without deps accepted")
	}
}

type fakeQuerier struct {
	filter TxFilter
	by     GroupBy
}

func (q *fakeQuerier) ListTransactions(_ context.Context, _ scope.Scope, f TxFilter) (TxPage, error) {
	q.filter = f
	return TxPage{Items: []Transaction{sampleTx()}, NextCursor: "x"}, nil
}

func (q *fakeQuerier) Aggregate(_ context.Context, _ scope.Scope, f TxFilter, by GroupBy) ([]Group, error) {
	q.filter, q.by = f, by
	return []Group{{Category: "housing.repairs", Month: "2026-11", Total: "-860.00", Count: 1}}, nil
}

func TestQueryTool(t *testing.T) {
	q := &fakeQuerier{}
	out, err := queryForAgent(context.Background(), q, me, QueryTransactionsInput{From: "2026-01-01", Category: "housing",
		Whose: "household", Limit: 500})
	if err != nil || len(out.Transactions) != 1 || !out.More || q.filter.Limit != 100 || q.filter.Scope != ListHousehold {
		t.Fatalf("list: %+v %v %+v", out, err, q.filter)
	}
	tr := out.Transactions[0]
	if tr.Ref != "transaction:"+sampleTxID(tr.Ref) || tr.Amount != "-860.00" || !tr.Shared || !tr.Mine || tr.TaxTag != "handwerker_35a" {
		t.Errorf("tool transaction = %+v", tr)
	}
	out, err = queryForAgent(context.Background(), q, me, QueryTransactionsInput{GroupBy: "category_month", TaxTag: "handwerker_35a"})
	if err != nil || q.by != GroupCategoryMonth || len(out.Groups) != 1 || out.Groups[0].Total != "-860.00" {
		t.Fatalf("groups: %+v %v", out, err)
	}
	if _, err := queryForAgent(context.Background(), q, me, QueryTransactionsInput{From: "1.1.2026"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad date: %v", err)
	}
	if _, err := NewQueryTool(q); err != nil {
		t.Fatal(err)
	}
}

func sampleTxID(ref string) string {
	k, err := refs.ParseKey(ref)
	if err != nil {
		return ""
	}
	return k.ID.String()
}

func TestChunkerResolverActionAggregate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	f.ingest(t, f.hh.A, a, raw("2026-11-18", "-860.00", "Malermeister Krüger", "RE 2026-311 Malerarbeiten Flur"),
		raw("2026-10-18", "-40.00", "Malermeister Krüger", "Material"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	tx := f.txs(t, f.hh.B, TxFilter{Limit: 1})[0]

	// Chunker and resolver work in the spouse's scope for a shared transaction.
	err := f.db.InScope(ctx, f.hh.B, func(dbtx pgx.Tx) error {
		chunks, err := Chunker{}.Chunks(ctx, dbtx, tx.ID)
		if err != nil {
			return err
		}
		if len(chunks) != 1 || chunks[0].Visibility != scope.Household || chunks[0].OwnerID != f.hh.A.UserID ||
			chunks[0].Content != "Malermeister Krüger — RE 2026-311 Malerarbeiten Flur" {
			t.Errorf("chunks = %+v", chunks)
		}
		got, err := Resolver{}.Resolve(ctx, dbtx, []uuid.UUID{tx.ID, uuid.New()})
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].Title != "2026-11-18 · Malermeister Krüger · -860.00 EUR" || got[0].URL != "/money?tx="+tx.ID.String() {
			t.Errorf("refs = %+v", got)
		}
		none, err := Chunker{}.Chunks(ctx, dbtx, uuid.New())
		if err != nil || none != nil {
			t.Errorf("unknown id chunks = %v %v", none, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// finance.set_category: executed by the spouse (co-owned), idempotent per proposal, revertible.
	act := SetCategoryAction{svc: f.svc}
	if _, err := actions.NewRegistry(act); err != nil {
		t.Fatalf("schema: %v", err)
	}
	proposal := uuid.New()
	params, _ := json.Marshal(SetCategoryParams{TransactionID: tx.ID, Category: "housing.repairs", TaxTag: "handwerker_35a"})
	var result json.RawMessage
	for range 2 {
		err := f.db.InScope(ctx, f.hh.B, func(dbtx pgx.Tx) error {
			var err error
			result, err = act.Execute(ctx, actions.Run{ProposalID: proposal, Scope: f.hh.B, Params: params, Tx: dbtx})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var res setCategoryResult
	_ = json.Unmarshal(result, &res)
	if res.Previous.Category != "" || !res.Previous.Review {
		t.Errorf("result after retry = %s", result)
	}
	after := f.txs(t, f.hh.A, TxFilter{Limit: 1})[0]
	if after.CategoryKey != "housing.repairs" || after.TaxTag != TagHandwerker35a || after.CategorySource != SourceUser {
		t.Fatalf("after execute = %+v", after)
	}
	err = f.db.InScope(ctx, f.hh.B, func(dbtx pgx.Tx) error {
		return act.Revert(ctx, actions.Run{ProposalID: proposal, Scope: f.hh.B, Tx: dbtx}, result)
	})
	if err != nil {
		t.Fatal(err)
	}
	reverted := f.txs(t, f.hh.A, TxFilter{Limit: 1})[0]
	if reverted.CategoryKey != "" || !reverted.NeedsReview || reverted.TaxTag != "" {
		t.Errorf("after revert = %+v", reverted)
	}
	bad, _ := json.Marshal(SetCategoryParams{TransactionID: tx.ID, Category: "nope"})
	err = f.db.InScope(ctx, f.hh.B, func(dbtx pgx.Tx) error {
		_, err := act.Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: f.hh.B, Params: bad, Tx: dbtx})
		return err
	})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown category: %v", err)
	}

	groups, err := f.svc.Aggregate(ctx, f.hh.B, TxFilter{Query: "maler"}, GroupMonth)
	if err != nil || len(groups) != 2 || groups[0].Month != "2026-10" || groups[1].Total != "-860.00" {
		t.Errorf("aggregate = %+v %v", groups, err)
	}
	if _, err := f.svc.Aggregate(ctx, f.hh.B, TxFilter{}, "week"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad grouping: %v", err)
	}
}
