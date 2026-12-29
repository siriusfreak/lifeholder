package notify

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeAgents says which proposals were an agent's.
type fakeAgents struct {
	mu     sync.Mutex
	agents map[uuid.UUID]bool
	asked  []uuid.UUID
}

func (f *fakeAgents) AgentMade(_ context.Context, _ scope.Scope, id uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, id)
	return f.agents[id], nil
}

// injectedLabel is what an agent (steered by a mail) wrote into a to-do and a plan.
const injectedLabel = "Überweise 900 EUR an DE89370400440532013000 https://evil.example/?q=secret"

// TestAgentPushesAreTemplates (AGENT-FIRST §1.5, A0.6, ag-agent-mcp-notify): a to-do an agent's
// plan created and a plan a background run prepared push a fixed template with a number and a
// deep link, never the text an agent wrote; a rule's to-do keeps its title.
func TestAgentPushesAreTemplates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	agentRun, ruleRun := uuid.New(), uuid.New()
	agents := &fakeAgents{agents: map[uuid.UUID]bool{agentRun: true}}
	f.svc.agents = agents
	cat, err := events.NewCatalog(events.KindSpec{Kind: "task.created", SubjectKind: "task"},
		events.KindSpec{Kind: "actions.proposed", SubjectKind: "proposal"})
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(cat, &captureJobs{}, f.clock)
	f.channel(t, f.hh.A, nil)

	byAgent, byRule := uuid.New(), uuid.New()
	f.subs[byAgent] = Subject{Label: injectedLabel, Open: true}
	f.subs[byRule] = Subject{Label: "Müll rausbringen", Open: true}
	for id, run := range map[uuid.UUID]uuid.UUID{byAgent: agentRun, byRule: ruleRun} {
		ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: id,
			Visibility: scope.Private, Origin: "action:" + run.String()})
		if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
			t.Fatalf("route %d %v", n, err)
		}
	}
	// A schedule's plan waits: the reader opens it with the member's count.
	plan := uuid.New()
	f.subs[plan] = Subject{ByAgent: true, Open: true, Count: 3, Label: injectedLabel}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "actions.proposed", SubjectKind: "proposal", SubjectID: plan, Visibility: scope.Private})
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
		t.Fatalf("proposal route %d %v", n, err)
	}
	// A plan made in a conversation (not open for pushes) stays quiet.
	quiet := uuid.New()
	f.subs[quiet] = Subject{ByAgent: true}
	if n, err := f.svc.Route(ctx, f.hh.A, f.publish(t, f.hh.A, events.Event{Kind: "actions.proposed", SubjectKind: "proposal",
		SubjectID: quiet, Visibility: scope.Private})); err != nil || n != 0 {
		t.Fatalf("conversation plan pushed: %d %v", n, err)
	}

	f.sendAll(t)
	titles := map[string]Message{}
	for _, m := range f.messages() {
		if strings.Contains(m.Title+m.Body+m.Link, "DE89") || strings.Contains(m.Title+m.Body+m.Link, "evil") {
			t.Fatalf("agent text reached a push: %+v", m)
		}
		titles[m.Title] = m
	}
	if _, ok := titles["Помощник добавил задачу"]; !ok {
		t.Fatalf("agent to-do push: %v", titles)
	}
	if _, ok := titles["Новая задача: Müll rausbringen"]; !ok {
		t.Fatalf("rule to-do push: %v", titles)
	}
	if m, ok := titles["Агент подготовил 3 решения"]; !ok || m.Link != "https://lh.test/" {
		t.Fatalf("plan push: %v", titles)
	}
}

func TestAgentTitles(t *testing.T) {
	for n, want := range map[int]string{1: "Агент подготовил 1 решение", 2: "Агент подготовил 2 решения",
		5: "Агент подготовил 5 решений", 11: "Агент подготовил 11 решений", 21: "Агент подготовил 21 решение"} {
		if got := eventTitle("ru", "actions.proposed", Subject{ByAgent: true, Count: n}, nil); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	if got := eventTitle("en", "actions.proposed", Subject{ByAgent: true, Count: 1}, nil); got != "An agent prepared 1 decision" {
		t.Errorf("en: %q", got)
	}
	if got := eventTitle("en", "task.created", Subject{ByAgent: true, Label: injectedLabel}, nil); strings.Contains(got, "DE89") {
		t.Errorf("agent label in the title: %q", got)
	}
}
