package mail

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// nopDB satisfies ModuleDB for wiring tests that never touch the database.
type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return nil }
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error     { return nil }

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

func TestModuleWiring(t *testing.T) {
	m, err := New(testConfig(), Deps{DB: nopDB{}, Sealer: testSealer(t), Blobs: blob.NewMemory(nil),
		Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Extractor: &fakeExtractor{}, Shipments: &fakeRecorder{},
		Documents: &fakeSink{}, Proposer: &fakeProposer{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := set.EventCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{KindEmailReceived, KindEmailClassified, KindReceiptExtracted, KindOfferExtracted, KindGoogleNeedsReauth} {
		if _, ok := cat.Lookup(k); !ok {
			t.Errorf("kind %s not declared", k)
		}
	}
	reg, err := set.ActionRegistry()
	if err != nil || !slices.Equal(reg.Kinds(), []string{ActionArchive, ActionLabel}) {
		t.Fatalf("actions: %v %v", reg, err)
	}
	tools, err := set.ToolRegistry()
	if err != nil || !slices.Equal(tools.Names(), []string{"read_mail", "search_mail_extractions"}) {
		t.Fatalf("tools: %v %v", tools, err)
	}
	chunkers, err := set.Chunkers()
	if _, ok := chunkers[SubjectEmail]; err != nil || !ok {
		t.Fatalf("chunkers: %v %v", chunkers, err)
	}
	refs, err := set.RefRegistry()
	if err != nil || !slices.Equal(refs.Kinds(), []string{SubjectEmail, SubjectExtraction}) {
		t.Fatalf("resolvers: %v %v", refs, err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil || len(c.Periodic()) != 3 { // sync, workday evidence scan (§9.73), nested reparse (§9.85)
		t.Fatalf("jobs: %v periodic=%d", err, len(c.Periodic()))
	}
	if m.Tokens() == nil {
		t.Fatal("no GoogleTokens for drive/calendar")
	}

	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	for _, path := range []string{"/api/mail/summary", "/api/google/account"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a scope: %d", path, rec.Code)
		}
	}

	if _, err := New(Config{}, Deps{}); err == nil {
		t.Error("New accepted missing dependencies")
	}
}
