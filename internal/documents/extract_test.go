package documents

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// sampleExtraction is a valid document_extraction v2 answer.
const sampleExtraction = `{"doc_type":"tax_notice","language":"de","title":"Finanzamt Bescheid 2025",
 "issuer":{"name":"Finanzamt München","vat_id":null},"date":"2026-05-04",
 "amounts":{"total":"1234.56","currency":"EUR","vat":[]},"line_items":[],
 "tax_relevance":{"category":"none","person":"joint","year":2025},
 "deadline":"2026-06-04","action_required":"Einspruch prüfen","full_text":"Bescheid für 2025 über Einkommensteuer",
 "summary":"Einkommensteuerbescheid 2025."}`

type fakeExtractor struct {
	mu   sync.Mutex
	reqs []llm.ExtractRequest
	res  *llm.Extraction
	err  error
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)
	return f.res, f.err
}

func okExtractor() *fakeExtractor {
	return &fakeExtractor{res: &llm.Extraction{JSON: json.RawMessage(sampleExtraction), Provider: "anthropic", Model: "claude-sonnet-5-5", Attempts: 1}}
}

func TestExtractWorker(t *testing.T) {
	tests := []struct {
		name        string
		ex          *fakeExtractor
		maxAttempts int
		wantEvent   river.EventKind
		wantErr     bool
		wantStatus  Status
		wantKind    string // last event kind, "" = only document.created
	}{
		{"success", okExtractor(), 4, river.EventKindJobCompleted, false, StatusExtracted, KindExtracted},
		{"refusal is permanent", &fakeExtractor{err: llm.ErrRefused}, 4, river.EventKindJobCancelled, false, StatusFailed, KindExtractionFailed},
		{"invalid answer is permanent", &fakeExtractor{err: &llm.ValidationError{Task: ExtractionTask}}, 4, river.EventKindJobCancelled, false, StatusFailed, KindExtractionFailed},
		{"no LLM provider is permanent", &fakeExtractor{err: llm.ErrNotConfigured}, 4, river.EventKindJobCancelled, false, StatusFailed, KindExtractionFailed},
		{"budget snoozes", &fakeExtractor{err: llm.ErrBudgetExceeded}, 4, river.EventKindJobSnoozed, false, StatusExtracting, ""},
		{"transient retries", &fakeExtractor{err: errors.New("connection reset")}, 4, river.EventKindJobFailed, true, StatusExtracting, ""},
		{"transient on last attempt gives up", &fakeExtractor{err: errors.New("connection reset")}, 1, river.EventKindJobFailed, true, StatusFailed, KindExtractionFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			doc := f.upload(t, f.hh.A, pdf, scope.Household)
			w := NewExtractWorker(f.db, f.blobs, tc.ex, f.outbox, false, discard)
			res, err := jobstest.Run(t, f.db, w, ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID},
				&river.InsertOpts{MaxAttempts: tc.maxAttempts})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "connection reset") {
				t.Errorf("job error not redacted: %v", err)
			}
			if res != nil && res.EventKind != tc.wantEvent {
				t.Errorf("event = %s, want %s", res.EventKind, tc.wantEvent)
			}
			got, gerr := f.svc.Get(context.Background(), f.hh.A, doc.ID)
			if gerr != nil {
				t.Fatal(gerr)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("status = %s, want %s", got.Status, tc.wantStatus)
			}
			ev := f.eventsFor(t, f.hh.B, doc.ID)
			last := ev[len(ev)-1].kind
			if (tc.wantKind == "" && last != KindCreated) || (tc.wantKind != "" && last != tc.wantKind) {
				t.Errorf("events = %+v, want last %q", ev, tc.wantKind)
			}

			req := tc.ex.reqs[0]
			if req.Task != ExtractionTask || req.Policy.AllowFallback || len(req.Attachments) != 1 ||
				req.Attachments[0].MIMEType != "application/pdf" || string(req.Attachments[0].Data) != string(pdf) {
				t.Errorf("request = %+v", req)
			}
			if tc.wantStatus == StatusExtracted {
				if got.DocType == nil || *got.DocType != "tax_notice" || got.Issuer == nil || *got.Issuer != "Finanzamt München" ||
					got.DocumentDate == nil || got.DocumentDate.Format("2006-01-02") != "2026-05-04" ||
					got.ExtractionProvider == nil || *got.ExtractionProvider != "anthropic" || len(got.Extracted) == 0 {
					t.Errorf("stored extraction = %+v", got)
				}
			}
		})
	}
}

func TestExtractWorkerSkipsExtractedAndMissing(t *testing.T) {
	f := newFixture(t)
	doc := f.upload(t, f.hh.A, pdf, scope.Private)
	ex := okExtractor()
	w := NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, discard)
	args := ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID}
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if len(ex.reqs) != 1 {
		t.Errorf("extractor calls = %d, want 1 (idempotent)", len(ex.reqs))
	}
	// The spouse's scope cannot see A's private document: cancelled, nothing extracted.
	res, err := jobstest.Run(t, f.db, w, ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.B), DocumentID: doc.ID}, nil)
	if err != nil || res.EventKind != river.EventKindJobCancelled {
		t.Fatalf("wrong scope: %v %v", err, res)
	}
}

func TestExtractWorkerSendsTextFilesAsText(t *testing.T) {
	f := newFixture(t)
	d, _, err := f.svc.Upload(context.Background(), f.hh.A, UploadInput{Filename: "notes.txt", Data: []byte("Rechnung Nr. 42")})
	if err != nil {
		t.Fatal(err)
	}
	ex := okExtractor()
	if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, ex, f.outbox, true, discard),
		ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: d.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if r := ex.reqs[0]; r.Text != "Rechnung Nr. 42" || len(r.Attachments) != 0 || !strings.Contains(r.Instructions, "Russian") {
		t.Errorf("request = %+v", r)
	}
}

// TestExtractFallbackNeedsOwnerOptIn: §9.3 — the fallback provider sees a private document only
// when the process allows it AND the document's owner opted in; the spouse's choice is irrelevant.
func TestExtractFallbackNeedsOwnerOptIn(t *testing.T) {
	tests := []struct {
		name             string
		enabled, ownerIn bool
		spouseIn         bool
		want             bool
	}{
		{"owner opted in", true, true, false, true},
		{"nobody opted in", true, false, false, false},
		{"only the spouse opted in", true, false, true, false},
		{"kill switch off", false, true, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.db.MustExec(t, f.hh.A, `UPDATE users SET llm_fallback_private = $2 WHERE id = $1`, f.hh.A.UserID, tc.ownerIn)
			f.db.MustExec(t, f.hh.B, `UPDATE users SET llm_fallback_private = $2 WHERE id = $1`, f.hh.B.UserID, tc.spouseIn)
			d, _, err := f.svc.Upload(context.Background(), f.hh.A, UploadInput{Filename: "notes.txt", Data: []byte("Rechnung")})
			if err != nil {
				t.Fatal(err)
			}
			ex := okExtractor()
			if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, ex, f.outbox, tc.enabled, discard),
				ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: d.ID}, nil); err != nil {
				t.Fatal(err)
			}
			if got := ex.reqs[0].Policy.AllowFallback; got != tc.want {
				t.Fatalf("AllowFallback = %v, want %v", got, tc.want)
			}
		})
	}
}

// scriptedModel answers every call with fixed text.
type scriptedModel struct{ text string }

func (m scriptedModel) Name() string { return "scripted" }
func (m scriptedModel) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{Content: genai.NewContentFromText(m.text, genai.RoleModel)}, nil)
	}
}

type scriptedSource struct{ m model.LLM }

func (s scriptedSource) Model(string, llm.Policy) model.LLM { return s.m }

// The schema must compile in the real Extractor and accept a realistic answer; this is the
// contract between the prompt and the columns read back from extracted.
func TestExtractionSchemaContract(t *testing.T) {
	ex := llm.NewExtractor(scriptedSource{scriptedModel{sampleExtraction}}, "claude-sonnet-5-5", discard)
	res, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: ExtractionTask, Instructions: instructions("en", prompts.Default()).Text,
		Text: "x", Schema: ExtractionSchema})
	if err != nil || res.Attempts != 1 {
		t.Fatalf("valid answer rejected: %v", err)
	}
	bad := strings.Replace(sampleExtraction, `"1234.56"`, `1234.56`, 1)
	_, err = llm.NewExtractor(scriptedSource{scriptedModel{bad}}, "m", discard).Extract(context.Background(),
		llm.ExtractRequest{Task: ExtractionTask, Instructions: "x", Text: "x", Schema: ExtractionSchema})
	var verr *llm.ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("float amount accepted: %v", err)
	}
}

// resettingExtractor resets the document to "uploaded" while the model reads it, as a page
// deletion or restore during a running extraction does.
type resettingExtractor struct {
	*fakeExtractor
	reset func()
}

func (r resettingExtractor) Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	r.reset()
	return r.fakeExtractor.Extract(ctx, req)
}

// TestExtractWorkerDropsSupersededResult: a change queued during a running extraction (status back
// to "uploaded") wins; the running job's stale result is not stored, so the newer job reads the
// current file instead of skipping an "extracted" document.
func TestExtractWorkerDropsSupersededResult(t *testing.T) {
	f := newFixture(t)
	doc := f.upload(t, f.hh.A, pdf, scope.Private)
	ex := resettingExtractor{fakeExtractor: okExtractor(), reset: func() {
		if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
			return setStatus(context.Background(), tx, doc.ID, StatusUploaded)
		}); err != nil {
			t.Error(err)
		}
	}}
	w := NewExtractWorker(f.db, f.blobs, ex, f.outbox, false, discard)
	if _, err := jobstest.Run(t, f.db, w, ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: doc.ID}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(context.Background(), f.hh.A, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusUploaded || len(got.Extracted) != 0 {
		t.Fatalf("status = %s, extracted = %d bytes; want the stale result dropped", got.Status, len(got.Extracted))
	}
	// The re-request is a distinct job: River's by-args uniqueness must not merge it with the first.
	a, b := reextractArgs(f.hh.A, doc.ID), reextractArgs(f.hh.A, doc.ID)
	if a.Rerun == b.Rerun || a.Rerun == uuid.Nil {
		t.Fatal("re-extraction args are not distinct")
	}
}
