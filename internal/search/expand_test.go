package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeLLM is the Extractor port: it records requests and answers with answer (or err).
type fakeLLM struct {
	mu     sync.Mutex
	reqs   []llm.ExtractRequest
	answer string
	err    error
	gate   chan struct{} // when set, a call waits for it (or its own context) before answering
}

func (f *fakeLLM) Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &llm.Extraction{JSON: json.RawMessage(f.answer), Provider: "fake", Model: req.Model}, nil
}

func (f *fakeLLM) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

// defaultLangs are the content languages of a household that set none.
var defaultLangs = []string{"de", "en", "ru"}

const mietvertragAnswer = `{"de": ["Mietvertrag", "Wohnung", "Mietwohnung"], "en": ["rental agreement", "lease"],
	"ru": ["договор аренды", "квартира"]}`

// fakeClock is a settable now.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestExpanderCachesPerUserAndNormalizedQuery(t *testing.T) {
	ex := &fakeLLM{answer: mietvertragAnswer}
	clk := &fakeClock{t: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)}
	e := NewLLMExpander(ex, "", 0, clk.now)
	ctx := context.Background()
	me, spouse := uuid.New(), uuid.New()

	x, err := e.Expand(ctx, me, defaultLangs, "Договор  на КВАРТИРУ ")
	if err != nil || !slices.Equal(x["de"], []string{"mietvertrag", "wohnung", "mietwohnung"}) ||
		!slices.Equal(x["ru"], []string{"договор аренды", "квартира"}) {
		t.Fatalf("expansion %+v %v", x, err)
	}
	// Only the normalized query goes to the LLM, Claude only, on the cheap model.
	req := ex.reqs[0]
	if req.Text != "договор на квартиру" || req.Policy.AllowFallback || req.Model != DefaultExpansionModel ||
		len(req.Attachments) != 0 || req.Task != ExpansionTask {
		t.Fatalf("request %+v", req)
	}
	if _, err := e.Expand(ctx, me, defaultLangs, "договор на квартиру"); err != nil || ex.calls() != 1 {
		t.Fatalf("same normalized query asked again: %d calls %v", ex.calls(), err)
	}
	// The other member's identical query is not served from my cache.
	if _, err := e.Expand(ctx, spouse, defaultLangs, "договор на квартиру"); err != nil || ex.calls() != 2 {
		t.Fatalf("spouse: %d calls %v", ex.calls(), err)
	}
	clk.add(ExpansionTTL - time.Minute)
	if _, _ = e.Expand(ctx, me, defaultLangs, "договор на квартиру"); ex.calls() != 2 {
		t.Fatal("cached entry expired early")
	}
	clk.add(2 * time.Minute)
	if _, _ = e.Expand(ctx, me, defaultLangs, "договор на квартиру"); ex.calls() != 3 {
		t.Fatal("cached entry outlived 24 h")
	}
}

func TestExpanderBudgetExceededAndCooldown(t *testing.T) {
	ex := &fakeLLM{err: fmt.Errorf("llm: metered: %w", llm.ErrBudgetExceeded)}
	clk := &fakeClock{t: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)}
	e := NewLLMExpander(ex, "claude-haiku-5-5", time.Second, clk.now)
	ctx := context.Background()
	me := uuid.New()
	if _, err := e.Expand(ctx, me, defaultLangs, "Kündigung"); !errors.Is(err, ErrExpansionUnavailable) || !errors.Is(err, llm.ErrBudgetExceeded) {
		t.Fatalf("budget exceeded: %v", err)
	}
	// While over budget, keystrokes do not ask the LLM again.
	for _, q := range []string{"Kündigung W", "Kündigung Wohnung"} {
		if _, err := e.Expand(ctx, me, defaultLangs, q); !errors.Is(err, ErrExpansionUnavailable) {
			t.Fatalf("%q: %v", q, err)
		}
	}
	if ex.calls() != 1 {
		t.Fatalf("%d LLM calls during the cool-down", ex.calls())
	}
	clk.add(budgetCooldown + time.Second)
	ex.err, ex.answer = nil, mietvertragAnswer
	if _, err := e.Expand(ctx, me, defaultLangs, "Kündigung"); err != nil || ex.calls() != 2 {
		t.Fatalf("after the cool-down: %v (%d calls)", err, ex.calls())
	}
	// A malformed answer is a failure too, not an empty expansion.
	ex.answer = `{"de": "not a list"}`
	if _, err := e.Expand(ctx, me, defaultLangs, "etwas anderes"); !errors.Is(err, ErrExpansionUnavailable) {
		t.Fatalf("malformed: %v", err)
	}
}

// A palette that gives up (the next keystroke cancels its request) does not waste the LLM call:
// the answer is still cached, identical queries in flight share one call, and giving up does not
// start the cool-down.
func TestExpanderKeepsTheAnswerOfACancelledQuery(t *testing.T) {
	gate := make(chan struct{})
	ex := &fakeLLM{answer: mietvertragAnswer, gate: gate}
	e := NewLLMExpander(ex, "", 5*time.Second, nil)
	me := uuid.New()

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 2)
	go func() { _, err := e.Expand(ctx, me, defaultLangs, "Mietvertrag"); errs <- err }()
	go func() { _, err := e.Expand(ctx, me, defaultLangs, "mietvertrag "); errs <- err }()
	for ex.calls() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	for range 2 {
		if err := <-errs; !errors.Is(err, ErrExpansionUnavailable) || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller: %v", err)
		}
	}
	close(gate) // the LLM answers after the callers left
	deadline := time.Now().Add(5 * time.Second)
	for {
		x, err := e.Expand(context.Background(), me, defaultLangs, "MIETVERTRAG")
		if err == nil {
			if len(x["de"]) == 0 || ex.calls() != 1 {
				t.Fatalf("cached answer %+v after %d calls", x, ex.calls())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("answer never cached: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Giving up did not cool the expander down: another query is asked right away.
	if _, err := e.Expand(context.Background(), me, defaultLangs, "Kündigung"); err != nil || ex.calls() != 2 {
		t.Fatalf("after a cancelled caller: %v (%d calls)", err, ex.calls())
	}
}

func TestExpansionTermsAreSanitized(t *testing.T) {
	x := Expansion{
		"de": []string{"Miet-Vertrag", "a' OR 1=1 --", "", "Mietvertrag", "miet vertrag", "eins zwei drei vier", "x:*&!"},
		"en": []string{"lease"},
		"ru": []string{"квартира"},
		"fr": []string{"bail"}, // not a content language: dropped
	}.clean(defaultLangs)
	if want := []string{"miet vertrag", "a or 1", "mietvertrag", "eins zwei drei"}; !slices.Equal(x["de"], want) {
		t.Fatalf("de %q, want %q", x["de"], want)
	}
	if _, ok := x["fr"]; ok || len(x) != 3 {
		t.Fatalf("languages %v", x)
	}
	terms := x.terms(defaultLangs)
	if terms[2].Text != "mietvertrag" || !terms[2].Prefix || terms[2].Config != "german" || terms[0].Prefix ||
		terms[len(terms)-1].Config != "russian" {
		t.Fatalf("terms %+v", terms)
	}
	if worthExpanding("00340434161094000501") || worthExpanding("12,50") || !worthExpanding("Miete") {
		t.Fatal("worthExpanding")
	}
}

// The motivating case: «договор на квартиру» found nothing although German mail about a
// "Mietvertrag" was there. With the expansion the full-text side finds it, without any vector.
func TestRussianQueryFindsGermanMailViaExpansion(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mail := uuid.New()
	f.mails.set(mail, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{
		"Sehr geehrter Herr Muster, anbei erhalten Sie den unterschriebenen Mietvertrag für die Wohnung in der Lindenstraße 5."}})
	if _, err := f.index.Index(ctx, a, "email", mail); err != nil {
		t.Fatal(err)
	}
	doc := f.note(t, a, scope.Household, "de", "Mietverträge und Nebenkostenabrechnung 2025")
	noise := f.note(t, a, scope.Private, "de", "Stromrechnung Stadtwerke")

	q := Query{Text: "договор на квартиру", Expand: true}
	if got := f.search(t, a, q); len(got.Hits) != 0 || got.Expansion != nil {
		t.Fatalf("without an expander the Russian query matched %v", hitIDs(got))
	}

	llmFake := &fakeLLM{answer: mietvertragAnswer}
	svc := NewService(f.db, nil, f.refs, discard, WithExpander(NewLLMExpander(llmFake, "", 0, nil)))
	res, err := svc.Search(ctx, a, q)
	if err != nil {
		t.Fatal(err)
	}
	got := hitIDs(res)
	if !slices.Contains(got, mail) || !slices.Contains(got, doc) || slices.Contains(got, noise) {
		t.Fatalf("hits %v (mail %v doc %v noise %v)", got, mail, doc, noise)
	}
	if res.Expansion == nil || len(res.Degraded) != 0 {
		t.Fatalf("expansion %+v degraded %v", res.Expansion, res.Degraded)
	}
	for _, h := range res.Hits {
		if h.Ref.ID == mail && !containsFold(h.Snippet, "Mietvertrag") {
			t.Fatalf("snippet %q", h.Snippet)
		}
	}
	// The spouse's identical search never reaches the owner's mail (§9.11), only the shared document.
	resB, err := svc.Search(ctx, b, q)
	if err != nil || !slices.Equal(hitIDs(resB), []uuid.UUID{doc}) {
		t.Fatalf("spouse hits %v %v", hitIDs(resB), err)
	}
	// The agent's queries are not expanded (Expand false): no LLM call.
	calls := llmFake.calls()
	if res, err := svc.Search(ctx, a, Query{Text: "договор на квартиру"}); err != nil || res.Expansion != nil || llmFake.calls() != calls {
		t.Fatalf("unexpanded query: %+v %v", res, err)
	}
	// Over budget: the search still answers as typed and says the expansion is missing.
	over := NewService(f.db, nil, f.refs, discard, WithExpander(NewLLMExpander(&fakeLLM{err: llm.ErrBudgetExceeded}, "", 0, nil)))
	res, err = over.Search(ctx, a, Query{Text: "Stromrechnung", Expand: true})
	if err != nil || !slices.Equal(res.Degraded, []Degradation{DegradedExpansion}) || !slices.Equal(hitIDs(res), []uuid.UUID{noise}) {
		t.Fatalf("over budget: %v degraded %v err %v", hitIDs(res), res.Degraded, err)
	}
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// TestExpansionEnglishOnly: English keywords alone are a usable expansion; the German and Russian
// lists may be empty. The schema keeps every list required, as strict structured output (the
// OpenAI-compatible json_schema with strict: true) refuses a property that is not.
func TestExpansionEnglishOnly(t *testing.T) {
	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(expansionSchema(defaultLangs), &schema); err != nil {
		t.Fatal(err)
	}
	for k := range schema.Properties {
		if !slices.Contains(schema.Required, k) {
			t.Errorf("schema property %q is not required (strict structured output refuses that)", k)
		}
	}
	if strings.Contains(string(expansionSchema(defaultLangs)), "minItems") {
		t.Error("schema must let a language list be empty")
	}
	ex := &fakeLLM{answer: `{"de": [], "en": ["Rental agreement", "lease"], "ru": []}`}
	e := NewLLMExpander(ex, "", 0, nil)
	x, err := e.Expand(context.Background(), uuid.New(), defaultLangs, "rental agreement")
	if err != nil || x.Empty() || !slices.Equal(x["en"], []string{"rental agreement", "lease"}) || x["de"] != nil || x["ru"] != nil {
		t.Fatalf("expansion = %+v, %v", x, err)
	}
	terms := x.terms(defaultLangs)
	if len(terms) != 2 || terms[0].Config != "english" || terms[1].Config != "english" {
		t.Errorf("terms = %+v, want two english terms", terms)
	}
	if !slices.Equal(x.All(defaultLangs), []string{"rental agreement", "lease"}) {
		t.Errorf("all = %v", x.All(defaultLangs))
	}
}
