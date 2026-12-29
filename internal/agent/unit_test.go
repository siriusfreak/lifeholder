package agent

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
)

var testNow = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func TestCitationKeys(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	text := "Счёт [[document:" + a.String() + "]], письмо [[email:" + strings.ToUpper(b.String()) + "]], снова [[document:" +
		a.String() + "]], не ссылка [[Document:" + a.String() + "]] и [[x:not-a-uuid]]"
	got := keyStrings(citationKeys(text))
	want := []string{"document:" + a.String(), "email:" + b.String()}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestToolLabel(t *testing.T) {
	tests := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"query": "  Rechnung\nHandwerker  "}, "Rechnung Handwerker"},
		{map[string]any{"limit": 3, "name": "Rule"}, "Rule"},
		{map[string]any{"query": strings.Repeat("я", 70)}, strings.Repeat("я", 60) + "…"},
		{map[string]any{"active_only": true}, ""},
	}
	for _, tc := range tests {
		if got := toolLabel(tc.args); got != tc.want {
			t.Errorf("toolLabel(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestTitleFrom(t *testing.T) {
	tests := []struct{ in, want string }{
		{"  Где гарантия\nна пылесос? ", "Где гарантия на пылесос?"},
		{strings.Repeat("слово ", 20), "слово слово слово слово слово слово слово слово слово слово…"},
		{strings.Repeat("я", 80), strings.Repeat("я", 60) + "…"},
	}
	for _, tc := range tests {
		if got := titleFrom(tc.in); got != tc.want {
			t.Errorf("titleFrom(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatWebResultsIsSafeMarkdown(t *testing.T) {
	out := formatWebResults("§35a *limit*", []WebSearchHit{
		{Title: "Good [page]", URL: "https://example.org/a b(c)", Content: "text <script>alert(1)</script>"},
		{Title: "Evil", URL: "javascript:alert(1)", Content: "x"},
		{Title: "Relative", URL: "/etc/passwd", Content: "y"},
	})
	for _, bad := range []string{"javascript:", "<script>", "](/etc", "*limit*"} {
		if strings.Contains(out, bad) {
			t.Fatalf("unsafe %q in:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "[Good \\[page\\]](https://example.org/a%20b%28c%29)") || !strings.Contains(out, "- Evil\n") {
		t.Fatalf("links:\n%s", out)
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := LoadConfig(env(nil))
	if err != nil || cfg.ModelID != DefaultModel || cfg.MaxSteps != DefaultMaxSteps {
		t.Fatalf("defaults %+v %v", cfg, err)
	}
	cfg, err = LoadConfig(env(map[string]string{"LLM_MODEL_AGENT": "claude-opus-5-5", "AGENT_MAX_STEPS": "4"}))
	if err != nil || cfg.ModelID != "claude-opus-5-5" || cfg.MaxSteps != 4 {
		t.Fatalf("set %+v %v", cfg, err)
	}
	for _, bad := range []string{"1", "31", "x"} {
		if _, err := LoadConfig(env(map[string]string{"AGENT_MAX_STEPS": bad})); err == nil {
			t.Errorf("AGENT_MAX_STEPS=%s accepted", bad)
		}
	}
}

func TestInstructionMentionsSummaryAndWeb(t *testing.T) {
	in := instruction("en", household{Adults: 2, Country: "DE"}, prompts.Default(), testNow, "earlier facts", false).Text
	if !strings.Contains(in, "<conversation_summary>\nearlier facts") || !strings.Contains(in, "Web search is not available") ||
		!strings.Contains(in, "[[document:") {
		t.Fatal(in)
	}
	if ru := instruction("ru", household{Adults: 2, Country: "DE"}, prompts.Default(), testNow, "", true).Text; strings.Contains(ru, "conversation_summary") || strings.Contains(ru, "недоступен") {
		t.Fatal(ru)
	}
}

// max_plans holds when the model calls several planning tools in one step: the slots are taken
// before the calls run, so of many concurrent calls exactly max_plans are admitted, and a failed
// call (refused ones included) gives its slot back.
func TestRunPlanSlots(t *testing.T) {
	r := &runSpec{maxPlans: 3}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if r.reservePlan() {
				admitted.Add(1)
			} else {
				r.releasePlan() // the refusal's after-callback
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 3 || r.planCalls.Load() != 3 {
		t.Fatalf("admitted %d, slots %d", admitted.Load(), r.planCalls.Load())
	}
	r.releasePlan() // one admitted call failed
	if !r.reservePlan() || r.reservePlan() {
		t.Fatal("a failed call's slot was not given back exactly once")
	}
}
