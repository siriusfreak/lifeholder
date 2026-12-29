package llmlog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

func newModule(t *testing.T, d *dbtest.DB, now time.Time) (*Module, *fixedClock) {
	t.Helper()
	clk := &fixedClock{t: now}
	m, err := New(Deps{DB: d, Clock: clk, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	return m, clk
}

func TestUnitCursorAndValidation(t *testing.T) {
	k := cursorKey{at: time.Date(2026, 11, 22, 10, 0, 0, 123000, time.UTC), id: uuid.New()}
	got, err := decodeCursor(encodeCursor(k))
	if err != nil || !got.at.Equal(k.at) || got.id != k.id {
		t.Fatalf("cursor round trip %+v %v", got, err)
	}
	if _, err := decodeCursor("!!"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad cursor: %v", err)
	}
	m, err := New(Deps{DB: nopDB{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Service().SetDisabled(context.Background(), scope.Scope{}, []llm.Class{"name"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown class accepted: %v", err)
	}
	if clip("", 10) != "unknown" || clip("abcdef", 3) != "abc" {
		t.Fatal("clip")
	}
}

type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return nil }

// echo answers with what it received, so the test sees whether the backend got masked text.
type echo struct{ got []string }

func (e *echo) Name() string { return "claude-haiku-5-5" }

func (e *echo) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		txt := req.Contents[0].Parts[0].Text
		e.got = append(e.got, txt)
		yield(&model.LLMResponse{Content: genai.NewContentFromText(txt, genai.RoleModel), ModelVersion: "claude-haiku-5-5",
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 12, CandidatesTokenCount: 3}}, nil)
	}
}

func TestLogAndSettingsThroughTheProvider(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	m, clk := newModule(t, d, now)
	svc := m.Service()
	be := &echo{}
	p := llm.NewProvider(llm.Backend{Name: "anthropic", Build: func(string) model.LLM { return be }})
	p.UseCallLog(svc)
	p.UseRedactionPrefs(svc)
	ctxA := scope.With(context.Background(), h.A)
	ctxB := scope.With(context.Background(), h.B)
	call := func(ctx context.Context, task, in string) string {
		t.Helper()
		var out string
		for r, err := range p.Model("claude-haiku-5-5", llm.Policy{Task: task}).GenerateContent(ctx,
			&model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText(in, genai.RoleUser)}}, false) {
			if err != nil {
				t.Fatal(err)
			}
			out = r.Content.Parts[0].Text
		}
		return out
	}
	in := "Konto DE89370400440532013000, Tel +49 30 1234567"
	if out := call(ctxA, "mail_classification.v1", in); out != in {
		t.Fatalf("answer not unmasked: %q", out)
	}
	if be.got[0] != "Konto [IBAN_DE_1], Tel [PHONE_1]" {
		t.Fatalf("backend saw %q", be.got[0])
	}

	// A switches phone masking off: the next call sends the phone as it is.
	st, err := svc.SetDisabled(ctxA, h.A, []llm.Class{llm.ClassPhone, llm.ClassPhone})
	if err != nil || len(st.Disabled) != 1 {
		t.Fatalf("settings %+v %v", st, err)
	}
	call(ctxA, "finance_categorize", in)
	if be.got[1] != "Konto [IBAN_DE_1], Tel +49 30 1234567" {
		t.Fatalf("backend saw %q", be.got[1])
	}
	// B's switches are B's own: B's call still masks the phone.
	clk.t = now.Add(time.Minute)
	call(ctxB, "agent.turn", in)
	if be.got[2] != "Konto [IBAN_DE_1], Tel [PHONE_1]" {
		t.Fatalf("B's call sent %q", be.got[2])
	}
	got, err := svc.Settings(ctxB, h.B)
	if err != nil || len(got.Disabled) != 0 || len(got.TaskKeeps["document_extraction.v3"]) == 0 {
		t.Fatalf("B settings %+v %v", got, err)
	}

	// A sees two calls, newest first, with what was masked and kept; never the text.
	page, err := svc.List(ctxA, h.A, "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].Task != "finance_categorize" || page.Items[1].Task != "mail_classification.v1" {
		t.Fatalf("A's log %+v", page.Items)
	}
	c := page.Items[0]
	if c.Provider != "anthropic" || c.Model != "claude-haiku-5-5" || c.Outcome != llm.OutcomeOK || c.Usage.InputTokens != 12 ||
		c.Masked[llm.ClassIBAN] != 1 || c.Kept[llm.ClassPhone] != (llm.Kept{N: 1, Reason: llm.KeptBySetting}) {
		t.Fatalf("call %+v", c)
	}
	if s := page.Summary; s.Calls != 2 || s.Masked[llm.ClassIBAN] != 2 || s.Masked[llm.ClassPhone] != 1 ||
		len(s.Models) != 1 || s.Models[0].Calls != 2 || s.Days != 30 {
		t.Fatalf("summary %+v", s)
	}
	var raw string
	if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT string_agg(row_to_json(c)::text, ' ') FROM llm_calls c`).Scan(&raw)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "DE89") || strings.Contains(raw, "1234567") || strings.Contains(raw, "Konto") {
		t.Fatalf("the log stores content: %s", raw)
	}

	// B sees only B's own call.
	pb, err := svc.List(ctxB, h.B, "", 0, "")
	if err != nil || len(pb.Items) != 1 || pb.Items[0].Task != "agent.turn" || pb.Summary.Calls != 1 {
		t.Fatalf("B's log %+v %v", pb, err)
	}

	// Paging and the task filter.
	p1, err := svc.List(ctxA, h.A, "", 1, "")
	if err != nil || len(p1.Items) != 1 || p1.NextCursor == "" {
		t.Fatalf("page 1 %+v %v", p1, err)
	}
	p2, err := svc.List(ctxA, h.A, p1.NextCursor, 1, "")
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID == p1.Items[0].ID || p2.NextCursor != "" {
		t.Fatalf("page 2 %+v %v", p2, err)
	}
	if f, err := svc.List(ctxA, h.A, "", 0, "mail_classification.v1"); err != nil || len(f.Items) != 1 {
		t.Fatalf("filtered %+v %v", f, err)
	}

	// The app role cannot rewrite history.
	if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE llm_calls SET model = 'x'`)
		return err
	}); err == nil {
		t.Fatal("llm_calls must be append-only for the app role")
	}

	// Old rows are pruned on the member's first call of a new day; Clear empties the log.
	if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		return insertCall(context.Background(), tx, llm.Call{Scope: h.A, Task: "old", Provider: "anthropic", Model: "m",
			StartedAt: now.Add(-500 * 24 * time.Hour), Outcome: llm.OutcomeOK})
	}); err != nil {
		t.Fatal(err)
	}
	clk.t = now.Add(24 * time.Hour)
	call(ctxA, "search_query_expansion.v1", "x")
	if all, _ := svc.List(ctxA, h.A, "", 0, "old"); len(all.Items) != 0 {
		t.Fatalf("old call not pruned: %+v", all.Items)
	}
	if err := svc.Clear(ctxA, h.A); err != nil {
		t.Fatal(err)
	}
	if all, _ := svc.List(ctxA, h.A, "", 0, ""); len(all.Items) != 0 {
		t.Fatalf("not cleared: %+v", all.Items)
	}
	if pb, _ := svc.List(ctxB, h.B, "", 0, ""); len(pb.Items) != 1 {
		t.Fatalf("A's clear touched B's log: %+v", pb.Items)
	}
}

func TestHTTP(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	m, _ := newModule(t, d, time.Now())
	m.Service().LogCall(context.Background(), llm.Call{Scope: h.A, Task: "document_extraction.v1", Provider: "anthropic",
		Model: "claude-sonnet-5-5", StartedAt: time.Now(), Duration: 1500 * time.Millisecond, Outcome: llm.OutcomeOK,
		Usage:     llm.Usage{InputTokens: 900, OutputTokens: 120, CacheReadTokens: 4000, CacheWriteTokens: 100},
		Redaction: llm.Redaction{Masked: map[llm.Class]int{llm.ClassPhone: 1}, Kept: map[llm.Class]llm.Kept{llm.ClassIBAN: {N: 1, Reason: llm.KeptByTask}}, Attachments: 1}})
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	do := func(sc scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), sc))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(h.A, http.MethodGet, "/api/llmlog/calls", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Items []struct {
			Task        string `json:"task"`
			DurationMs  int    `json:"duration_ms"`
			Attachments int    `json:"attachments"`
			Kept        []struct {
				Class, Reason string
			} `json:"kept"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].DurationMs != 1500 ||
		page.Items[0].Attachments != 1 || page.Items[0].Kept[0].Class != "iban" || page.Items[0].Kept[0].Reason != "task" {
		t.Fatalf("page %s", rec.Body)
	}
	// The summary counts prompt tokens as each row does: plain input plus cache reads and writes.
	if !strings.Contains(rec.Body.String(), `"input_tokens":5000`) {
		t.Fatalf("summary input tokens: %s", rec.Body)
	}
	if rec := do(h.B, http.MethodGet, "/api/llmlog/calls", ""); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("B sees A's calls: %s", rec.Body)
	}
	if rec := do(h.A, http.MethodPut, "/api/llmlog/settings", `{"disabled":["card"]}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `{"class":"card","masked":false}`) ||
		!strings.Contains(rec.Body.String(), `"task":"document_extraction.v3"`) {
		t.Fatalf("put settings %d %s", rec.Code, rec.Body)
	}
	if rec := do(h.A, http.MethodPut, "/api/llmlog/settings", `{"disabled":["name"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown class %d %s", rec.Code, rec.Body)
	}
	if rec := do(h.A, http.MethodGet, "/api/llmlog/calls?cursor=%21", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor %d", rec.Code)
	}
	if rec := do(h.A, http.MethodDelete, "/api/llmlog/calls", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("clear %d", rec.Code)
	}
	if rec := do(scope.Scope{}, http.MethodGet, "/api/llmlog/settings", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unscoped %d", rec.Code)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	for _, tc := range []struct{ insert, read string }{
		{`INSERT INTO llm_calls (owner_id, household_id, visibility, task, provider, model, started_at, duration_ms, outcome)
			VALUES ($1, $2, $3, $4, 'anthropic', 'm', now(), 1, 'ok') RETURNING id`, `SELECT count(*) FROM llm_calls WHERE id = $1`},
		{`INSERT INTO llm_redaction_settings (owner_id, household_id, visibility, disabled) VALUES ($1, $2, $3, ARRAY[$4]::text[]) RETURNING id`,
			`SELECT count(*) FROM llm_redaction_settings WHERE id = $1`},
	} {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			val := "task"
			if strings.Contains(tc.insert, "redaction") {
				val = "phone"
			}
			err := tx.QueryRow(ctx, tc.insert, s.UserID, s.HouseholdID, string(v), val).Scan(&id)
			return id, err
		}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, tc.read, id).Scan(&n)
			return n > 0, err
		}, dbtest.PrivateOnly())
	}
}

// Calls stored under the OpenAI-compatible backend's old id read under its current one, and join
// its row in the summary.
func TestLegacyProviderLabel(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	m, _ := newModule(t, d, now)
	for _, prov := range []string{"tokenfactory", "openai_compat"} {
		d.MustExec(t, h.A, `INSERT INTO llm_calls (owner_id, household_id, task, provider, model, started_at, duration_ms, outcome,
				input_tokens, output_tokens) VALUES ($1, $2, 'mail_classification.v1', $3, 'example/model-1', $4, 10, 'ok', 5, 2)`,
			h.A.UserID, h.A.HouseholdID, prov, now.Add(-time.Hour))
	}
	page, err := m.Service().List(scope.With(context.Background(), h.A), h.A, "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].Provider != "openai_compat" || page.Items[1].Provider != "openai_compat" {
		t.Fatalf("items = %+v", page.Items)
	}
	if len(page.Summary.Models) != 1 || page.Summary.Models[0] != (ModelUse{Provider: "openai_compat", Model: "example/model-1", Calls: 2, Input: 10, Output: 4}) {
		t.Fatalf("summary = %+v", page.Summary.Models)
	}
}
