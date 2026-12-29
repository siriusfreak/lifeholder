package llm

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"

	"google.golang.org/adk/model"
	"google.golang.org/genai"
)

// fakeLLM answers each call with the next scripted outcome and counts calls.
type fakeLLM struct {
	name string
	mu   sync.Mutex
	outs []outcome
	reqs []*model.LLMRequest
}

type outcome struct {
	resp *model.LLMResponse
	err  error
}

func (f *fakeLLM) Name() string { return f.name }

func (f *fakeLLM) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		f.mu.Lock()
		f.reqs = append(f.reqs, req)
		n := len(f.reqs)
		f.mu.Unlock()
		if n > len(f.outs) {
			yield(nil, errors.New("fake: no more outcomes"))
			return
		}
		o := f.outs[n-1]
		yield(o.resp, o.err)
	}
}

func (f *fakeLLM) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func text(s string) *model.LLMResponse {
	return &model.LLMResponse{Content: genai.NewContentFromText(s, genai.RoleModel), FinishReason: genai.FinishReasonStop}
}

func collectAll(t *testing.T, m model.LLM, ctx context.Context) ([]*model.LLMResponse, error) {
	t.Helper()
	var out []*model.LLMResponse
	for r, err := range m.GenerateContent(ctx, &model.LLMRequest{}, false) {
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

func TestFallback(t *testing.T) {
	refusal := &model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel}, FinishReason: genai.FinishReasonSafety, ErrorCode: "refusal"}
	thoughtOnly := &model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{Thought: true, Text: "hmm"}}}}
	for _, tc := range []struct {
		name          string
		primary       outcome
		fallback      []outcome
		wantText      string
		wantErr       string
		wantFallbacks int
	}{
		{"primary answers", outcome{resp: text("p")}, nil, "p", "", 0},
		{"primary errors", outcome{err: errors.New("404 model gone")}, []outcome{{resp: text("f")}}, "f", "", 1},
		{"primary refuses", outcome{resp: refusal}, []outcome{{resp: text("f")}}, "f", "", 1},
		{"primary empty", outcome{resp: thoughtOnly}, []outcome{{resp: text("f")}}, "f", "", 1},
		{"both fail", outcome{err: errors.New("p down")}, []outcome{{err: errors.New("f down")}}, "", "p down\nf down", 1},
		{"budget is not a fallback reason", outcome{err: ErrBudgetExceeded}, nil, "", "budget exceeded", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakeLLM{name: "primary", outs: []outcome{tc.primary}}
			f := &fakeLLM{name: "fallback", outs: tc.fallback}
			m := NewFallback(p, f, nil)
			if m.Name() != "primary" {
				t.Errorf("name %q", m.Name())
			}
			resps, err := collectAll(t, m, context.Background())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want %q", err, tc.wantErr)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				last := resps[len(resps)-1]
				if got := last.Content.Parts[0].Text; got != tc.wantText {
					t.Fatalf("text %q, want %q", got, tc.wantText)
				}
			}
			if f.calls() != tc.wantFallbacks {
				t.Fatalf("fallback calls %d, want %d", f.calls(), tc.wantFallbacks)
			}
		})
	}
}

func TestFallbackNotOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &fakeLLM{name: "primary", outs: []outcome{{err: context.Canceled}}}
	f := &fakeLLM{name: "fallback", outs: []outcome{{resp: text("f")}}}
	if _, err := collectAll(t, NewFallback(p, f, nil), ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	if f.calls() != 0 {
		t.Fatal("a cancelled call must not fall back")
	}
}

func TestNewFallbackPassThrough(t *testing.T) {
	p := &fakeLLM{name: "same"}
	if NewFallback(p, nil, nil) != model.LLM(p) {
		t.Error("nil fallback returns the primary")
	}
	if NewFallback(p, &fakeLLM{name: "same"}, nil) != model.LLM(p) {
		t.Error("a fallback with the primary's name returns the primary")
	}
}
