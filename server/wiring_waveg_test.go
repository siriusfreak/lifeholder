package server

import (
	"net/http"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/internal/comments"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	"github.com/siriusfreak/lifeholder/internal/search"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The tracks merged in wave g (§9.61 export, §9.62 LLM redaction and log, §9.63 comments, §9.64 small
// tax checks, §9.65 calm mode, §9.66 category scope and import preview) are all wired once: every
// module is in the set, the export reads the comments and the LLM log, every new route registers on
// one mux without a clash, each new job kind has exactly one worker and no event handler is wired
// twice.
func TestWiringWaveG(t *testing.T) {
	e := newE2E(t)
	names := e.app.modules.Names()
	for _, want := range []string{"export", "llmlog", "comments", "tax", "notify", "identity", "finance"} {
		if !slices.Contains(names, want) {
			t.Errorf("module %s not in the set %v", want, names)
		}
	}

	mux := http.NewServeMux()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("a route registered twice: %v", r)
			}
		}()
		for _, m := range e.app.modules.Modules() {
			m.Routes(mux, nil)
		}
		e.app.apiRoutes(mux, nil)
	}()
	const id = "00000000-0000-0000-0000-000000000001"
	for _, r := range []struct{ method, path string }{
		// §9.61
		{http.MethodGet, "/api/export"},
		{http.MethodPost, "/api/export/runs"},
		{http.MethodGet, "/api/export/runs/" + id + "/download"},
		{http.MethodDelete, "/api/export/runs/" + id},
		// §9.62
		{http.MethodGet, "/api/llmlog/calls"},
		{http.MethodDelete, "/api/llmlog/calls"},
		{http.MethodGet, "/api/llmlog/settings"},
		{http.MethodPut, "/api/llmlog/settings"},
		// §9.63
		{http.MethodGet, "/api/comments"},
		{http.MethodGet, "/api/comments/summary"},
		{http.MethodGet, "/api/comments/subjects/transaction/" + id},
		{http.MethodPost, "/api/comments/subjects/transaction/" + id + "/comments"},
		{http.MethodPost, "/api/comments/subjects/document/" + id + "/requests"},
		{http.MethodPost, "/api/comments/subjects/subscription/" + id + "/read"},
		{http.MethodPatch, "/api/comments/items/" + id},
		{http.MethodDelete, "/api/comments/items/" + id},
		{http.MethodPost, "/api/comments/requests/" + id + "/close"},
		{http.MethodPut, "/api/comments/threads/" + id + "/resolved"},
		// §9.65
		{http.MethodGet, "/api/identity/prefs"},
		{http.MethodPut, "/api/identity/prefs"},
		{http.MethodPut, "/api/notify/mutes/task.comments.request"},
		{http.MethodDelete, "/api/notify/mutes/task.comments.request"},
		// §9.66
		{http.MethodPost, "/api/finance/transactions/" + id + "/category-scope/preview"},
		{http.MethodPost, "/api/finance/transactions/" + id + "/category-scope"},
		{http.MethodGet, "/api/finance/merchant-noauto"},
		{http.MethodPost, "/api/finance/merchant-noauto"},
		{http.MethodDelete, "/api/finance/merchant-noauto/" + id},
		{http.MethodPost, "/api/finance/imports/preview"},
		{http.MethodPost, "/api/invest/imports/tr-csv/preview"},
	} {
		req, _ := http.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern == "" {
			t.Errorf("%s %s: no route", r.method, r.path)
		}
	}
	// §9.64: the small checks are an RPC (the tax REST twin is retired, ADR 0006 §6).
	served := false
	for spec := range e.app.rpc.Public.Specs() {
		served = served || spec.Procedure == taxv1connect.TaxServiceGetTaxChecksProcedure
	}
	if !served {
		t.Error("TaxService.GetTaxChecks is not served")
	}

	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	for kind, again := range map[string]func() error{
		"export.build":           func() error { return addAgain[export.BuildArgs](c) },
		"export.expire":          func() error { return addAgain[export.ExpireArgs](c) },
		"export.periodic":        func() error { return addAgain[export.PeriodicArgs](c) },
		"comments.request_task":  func() error { return addAgain[comments.RequestTaskArgs](c) },
		"comments.close_task":    func() error { return addAgain[comments.CloseTaskArgs](c) },
		"comments.sweep":         func() error { return addAgain[comments.SweepArgs](c) },
		"comments.periodic":      func() error { return addAgain[comments.PeriodicArgs](c) },
		"tax.elster_refresh":     func() error { return addAgain[tax.ElsterRefreshArgs](c) },
		"tax.elster_refresh_all": func() error { return addAgain[tax.ElsterRefreshAllArgs](c) },
	} {
		if again() == nil {
			t.Errorf("job kind %s has no worker", kind)
		}
	}
	if _, err := e.app.modules.EventCatalog(); err != nil {
		t.Errorf("event kinds: %v", err)
	}
	count := map[string]int{}
	for _, h := range e.app.handlerNames {
		count[h]++
	}
	for h, n := range count {
		if n > 1 {
			t.Errorf("event handler %s wired %d times", h, n)
		}
	}

	// The export reads every module of the wave that keeps member records of its own.
	var srcs []string
	for _, s := range compModule[*export.Module](t, e.app.modules.Modules()).Sources() {
		srcs = append(srcs, s.Name())
	}
	for _, want := range []string{"comments", "llmlog", "finance", "tax", "tasks", "mail"} {
		if !slices.Contains(srcs, want) {
			t.Errorf("export source %s missing: %v", want, srcs)
		}
	}
}

// The redaction layer keys its unmasked classes by task name (§9.62): document_extraction.v3 must
// keep the IBAN, IdNr, Versicherungsnummer and document numbers that GiroCode, payment matching,
// pensions, permits and the Bescheid check later parse out of full_text. A renamed task (a «.v4»)
// would silently start masking them in the stored record, so every key must name a live task.
func TestRedactionKeepsNameLiveTasks(t *testing.T) {
	keeps := llm.TaskKeeps()
	got := keeps[documents.ExtractionTask]
	for _, c := range []llm.Class{llm.ClassIBAN, llm.ClassTaxID, llm.ClassSocialSecurity, llm.ClassIDDocument} {
		if !slices.Contains(got, c) {
			t.Errorf("%s does not keep %s: %v", documents.ExtractionTask, c, got)
		}
	}
	live := []string{documents.ExtractionTask, documents.PagesTask, payroll.PayslipTask, payroll.CertificateTask,
		mail.ClassificationTask, invest.PDFExtractionTask, subscriptions.TermsTask, utilities.ScanTask, search.ExpansionTask}
	for task := range keeps {
		if !slices.Contains(live, task) {
			t.Errorf("redaction keeps for unknown task %q", task)
		}
	}
}
