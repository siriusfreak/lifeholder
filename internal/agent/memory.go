package agent

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// maxSummaryRunes matches the column limit.
const maxSummaryRunes = 8000

// summarizeTimeout bounds the summary call; a failure only means the next turn sees a longer tail.
const summarizeTimeout = 90 * time.Second

// maybeSummarize keeps conversation memory bounded: once more than summarizeAfter messages follow
// the summary, everything but the last historyMessages is folded into it by the model. Only the
// last historyMessages messages plus the summary ever reach the model verbatim.
func (s *Service) maybeSummarize(ctx context.Context, sc scope.Scope, sessionID uuid.UUID, p prefs) error {
	var sess Session
	var fold []Message
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sess, err = getSession(ctx, tx, sessionID, false); err != nil {
			return err
		}
		n, err := countMessages(ctx, tx, sessionID, sess.SummarizedSeq)
		if err != nil || n <= summarizeAfter {
			return err
		}
		all, err := listMessages(ctx, tx, sessionID, sess.SummarizedSeq, 0)
		if err != nil {
			return err
		}
		fold = all[:len(all)-historyMessages]
		return nil
	})
	if err != nil || len(fold) == 0 {
		return err
	}
	if s.budget != nil {
		if err := s.budget.Allow(ctx); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, summarizeTimeout)
	defer cancel()
	summary, err := s.summarize(ctx, p, sess.Summary, fold)
	if err != nil {
		return err
	}
	through := fold[len(fold)-1].Seq
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return setSummary(ctx, tx, sessionID, summary, through) })
}

// summarize asks the model, without tools, for a new summary of the previous one plus msgs.
func (s *Service) summarize(ctx context.Context, p prefs, previous string, msgs []Message) (string, error) {
	var b strings.Builder
	b.WriteString("<conversation>\n")
	if previous != "" {
		b.WriteString("[summary so far]\n")
		b.WriteString(previous)
		b.WriteString("\n\n")
	}
	for _, m := range msgs {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		b.WriteString("[" + string(m.Role) + "]\n")
		b.WriteString(m.Content)
		b.WriteString("\n\n")
	}
	b.WriteString("</conversation>")
	mdl := s.models.Model(s.cfg.ModelID, llm.Policy{AllowFallback: p.FallbackPrivate, Task: "agent.memory"})
	req := &model.LLMRequest{
		Model:    s.cfg.ModelID,
		Contents: []*genai.Content{genai.NewContentFromText(b.String(), genai.RoleUser)},
		Config:   &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText(summaryInstruction(p.Locale), genai.RoleUser)},
	}
	var text strings.Builder
	for resp, err := range mdl.GenerateContent(ctx, req, false) {
		if err != nil {
			return "", err
		}
		if resp == nil || resp.Partial || resp.Content == nil {
			continue
		}
		for _, part := range resp.Content.Parts {
			if part != nil && !part.Thought {
				text.WriteString(part.Text)
			}
		}
	}
	out := strings.TrimSpace(text.String())
	if utf8.RuneCountInString(out) > maxSummaryRunes {
		out = string([]rune(out)[:maxSummaryRunes])
	}
	return out, nil
}
