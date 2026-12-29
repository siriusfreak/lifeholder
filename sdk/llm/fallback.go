package llm

import (
	"context"
	"errors"
	"iter"
	"log/slog"

	"google.golang.org/adk/model"
	"google.golang.org/genai"
)

// Fallback runs a secondary model when the primary one cannot answer.
//
// Provider-side breakage is rarely a clean outage: a model may be withdrawn (404), reject a
// request shape its sibling accepts, time out, or burn its whole budget on hidden reasoning and
// return nothing. All of those leave the caller with no text, so "no usable answer" — not just a
// transport error — triggers the retry on the fallback model. A refusal (FinishReasonSafety) counts
// too: Haiku has no server-side fallback, so a classifier false positive is retried here.
//
// Context cancellation and an exhausted Budget are never fallback reasons: the first is our own
// shutdown, the second applies to the fallback just the same.
type Fallback struct {
	primary  model.LLM
	fallback model.LLM
	logger   *slog.Logger
}

// NewFallback wires primary with a stand-in. A nil fallback (or one with the primary's name)
// yields the primary unchanged, so callers can pass config through without branching.
func NewFallback(primary, fallback model.LLM, logger *slog.Logger) model.LLM {
	if fallback == nil || primary == nil || primary.Name() == fallback.Name() {
		return primary
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Fallback{primary: primary, fallback: fallback, logger: logger}
}

// Name is the primary's name: ADK uses it as the agent's model name.
func (f *Fallback) Name() string { return f.primary.Name() }

// Primary is the model asked first.
func (f *Fallback) Primary() model.LLM { return f.primary }

// Secondary is the stand-in model.
func (f *Fallback) Secondary() model.LLM { return f.fallback }

// GenerateContent asks the primary and, when it fails, the fallback. The log carries model names
// and the error only, never request or response content.
func (f *Fallback) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		responses, err := collect(ctx, f.primary, req, stream)

		reason := ""
		switch {
		case ctx.Err() != nil, errors.Is(err, ErrBudgetExceeded):
		case err != nil:
			reason = "error"
		case refused(responses):
			reason = "refusal"
		case !hasAnswer(responses):
			reason = "empty"
		}
		if reason == "" {
			emit(yield, responses, err)
			return
		}
		f.logger.WarnContext(ctx, "llm primary failed, falling back",
			"primary", f.primary.Name(), "fallback", f.fallback.Name(), "reason", reason, "err", err)

		fbResponses, fbErr := collect(ctx, f.fallback, req, stream)
		if fbErr != nil {
			// Both errors, so the caller sees why each model failed.
			emit(yield, fbResponses, errors.Join(err, fbErr))
			return
		}
		emit(yield, fbResponses, nil)
	}
}

func collect(ctx context.Context, m model.LLM, req *model.LLMRequest, stream bool) ([]*model.LLMResponse, error) {
	var out []*model.LLMResponse
	for resp, err := range m.GenerateContent(ctx, req, stream) {
		if err != nil {
			return out, err
		}
		out = append(out, resp)
	}
	return out, nil
}

// hasAnswer reports whether the model produced text or a tool call: an empty completion is a
// failure even when the API returned 200.
func hasAnswer(responses []*model.LLMResponse) bool {
	for _, r := range responses {
		if r == nil || r.Content == nil {
			continue
		}
		for _, p := range r.Content.Parts {
			if p != nil && !p.Thought && (p.Text != "" || p.FunctionCall != nil) {
				return true
			}
		}
	}
	return false
}

// refused reports a response the model's safety classifiers stopped.
func refused(responses []*model.LLMResponse) bool {
	for _, r := range responses {
		if r != nil && r.FinishReason == genai.FinishReasonSafety {
			return true
		}
	}
	return false
}

func emit(yield func(*model.LLMResponse, error) bool, responses []*model.LLMResponse, err error) {
	for _, r := range responses {
		if !yield(r, nil) {
			return
		}
	}
	if err != nil {
		yield(nil, err)
	}
}
