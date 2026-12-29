package module_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// follower follows every source; its name tells the instances apart.
type follower string

func (follower) SetSubjectVisibility(context.Context, pgx.Tx, string, uuid.UUID, scope.Visibility) error {
	return nil
}
func (follower) DeleteSubject(context.Context, pgx.Tx, string, uuid.UUID) error { return nil }
func (follower) SetSubjectsVisibility(context.Context, pgx.Tx, string, []uuid.UUID, scope.Visibility) error {
	return nil
}
func (follower) DeleteSubjects(context.Context, pgx.Tx, string, []uuid.UUID) error { return nil }
func (follower) SetExtractionVisibility(context.Context, pgx.Tx, uuid.UUID, scope.Visibility) error {
	return nil
}

// derivedModule implements DerivedProvider.
type derivedModule struct {
	capModule
	d module.Derived
}

func (m *derivedModule) Derived() module.Derived { return m.d }

func TestDerivedPerSourceInModuleOrder(t *testing.T) {
	s, _ := module.NewSet(
		&derivedModule{capModule{name: "finance"}, module.Derived{Documents: []module.DocumentFollower{follower("fin")},
			Extractions: []module.ExtractionFollower{follower("fin")}}},
		&capModule{name: "search"},
		&derivedModule{capModule{name: "tasks"}, module.Derived{Documents: []module.DocumentFollower{follower("tasks")},
			Transactions: []module.TransactionFollower{follower("tasks")}}},
	)
	idx := follower("search")
	_ = s.Supply(module.Legacy{Module: "search", Value: module.Derived{Documents: []module.DocumentFollower{idx},
		Transactions: []module.TransactionFollower{idx}, Mail: []module.MailFollower{idx}}})
	d, err := s.Derived()
	if err != nil {
		t.Fatal(err)
	}
	names := func(fs ...any) string {
		var out []string
		for _, f := range fs {
			out = append(out, string(f.(follower)))
		}
		return strings.Join(out, ",")
	}
	got := []string{names(anyOf(d.Documents)...), names(anyOf(d.Transactions)...), names(anyOf(d.Mail)...), names(anyOf(d.Extractions)...)}
	want := []string{"fin,search,tasks", "search,tasks", "search", "fin"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("source %d: %s, want %s", i, got[i], want[i])
		}
	}
	bad, _ := module.NewSet(&derivedModule{capModule{name: "x"}, module.Derived{Mail: []module.MailFollower{nil}}})
	if _, err := bad.Derived(); err == nil || !strings.Contains(err.Error(), "nil mail follower") {
		t.Fatalf("nil follower = %v", err)
	}
}

func anyOf[T any](fs []T) []any {
	out := make([]any, len(fs))
	for i, f := range fs {
		out[i] = f
	}
	return out
}
