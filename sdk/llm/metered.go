package llm

import (
	"context"
	"errors"
	"iter"
	"time"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// metered wraps one concrete model: it asks the Budget before the call and records the usage of
// every final response. It sits under Fallback, around each model separately, so the tokens a
// refusing primary spent are counted too.
type metered struct {
	next     model.LLM
	provider string
	budget   Budget
	rec      Recorder
	// hooks, when set, get one Call per request sent (the per-member log, §9.62).
	hooks *hooks
}

// Metered wraps next with budget enforcement and usage recording. provider names the backend for
// responses whose adapter did not annotate one. Either budget or rec may be nil.
func Metered(next model.LLM, provider string, budget Budget, rec Recorder) model.LLM {
	return &metered{next: next, provider: provider, budget: budget, rec: rec}
}

func (m *metered) Name() string { return m.next.Name() }

func (m *metered) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if m.budget != nil {
			if err := m.budget.Allow(ctx); err != nil {
				yield(nil, err)
				return
			}
		}
		started := time.Now()
		var (
			u        Usage
			last     *model.LLMResponse
			callErr  error
			finished bool
		)
		defer func() { m.logCall(ctx, started, u, last, callErr, finished) }()
		for resp, err := range m.next.GenerateContent(ctx, req, stream) {
			if err != nil {
				callErr = err
			}
			if err == nil && resp != nil && !resp.Partial {
				m.record(ctx, resp)
				u, last = u.Add(UsageOf(resp)), resp
			}
			if !yield(resp, err) {
				return
			}
		}
		finished = true
	}
}

// logCall hands one sent request to the call log, under the member's scope only (a call without
// a scope has no one to show it to).
func (m *metered) logCall(ctx context.Context, started time.Time, u Usage, last *model.LLMResponse, err error, finished bool) {
	if m.hooks == nil {
		return
	}
	log, _ := m.hooks.get()
	s, ok := scope.From(ctx)
	if log == nil || !ok || errors.Is(err, ErrBudgetExceeded) {
		return
	}
	c := Call{Scope: s, Task: TaskUnspecified, Provider: m.provider, Model: m.next.Name(), StartedAt: started,
		Duration: time.Since(started), Usage: u, Outcome: OutcomeOK}
	if n, ok := noteFrom(ctx); ok {
		c.Task, c.Redaction = n.task, cloneRedaction(n.red)
	}
	if last != nil {
		if p := ProviderOf(last); p != "" {
			c.Provider = p
		}
		if last.ModelVersion != "" {
			c.Model = last.ModelVersion
		}
	}
	switch {
	case err != nil || (!finished && last == nil):
		c.Outcome = OutcomeError
	case last != nil && (last.FinishReason == genai.FinishReasonSafety || last.ErrorCode == "refusal"):
		c.Outcome = OutcomeRefused
	}
	log.LogCall(context.WithoutCancel(ctx), c)
}

func (m *metered) record(ctx context.Context, resp *model.LLMResponse) {
	provider := ProviderOf(resp)
	if provider == "" {
		provider = m.provider
		Annotate(resp, provider, UsageOf(resp))
	}
	if m.rec == nil {
		return
	}
	u := UsageOf(resp)
	if u.IsZero() {
		return
	}
	modelID := resp.ModelVersion
	if modelID == "" {
		modelID = m.next.Name()
	}
	m.rec.Record(ctx, provider, modelID, u)
}
