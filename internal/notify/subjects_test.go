package notify

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// kindReader answers every subject with its own label and records the kinds it was asked for.
type kindReader struct {
	label string
	asked *[]string
}

func (r kindReader) Subject(_ context.Context, _ scope.Scope, kind string, _ uuid.UUID) (Subject, bool, error) {
	*r.asked = append(*r.asked, kind)
	return Subject{Label: r.label, Open: true}, true, nil
}

func TestSubjectsReadEachKindThroughItsSource(t *testing.T) {
	var asked []string
	s, err := NewSubjects(SubjectSource{Kind: "task", Reader: kindReader{"t", &asked}},
		SubjectSource{Kind: "tax_year", Reader: kindReader{"y", &asked}})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Kinds(); !slices.Equal(got, []string{"task", "tax_year"}) {
		t.Fatalf("kinds %v", got)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for kind, want := range map[string]string{"task": "t", "tax_year": "y"} {
		sub, ok, err := s.Subject(ctx, sc, kind, uuid.New())
		if err != nil || !ok || sub.Label != want {
			t.Fatalf("%s: %+v %v %v", kind, sub, ok, err)
		}
	}
	if _, ok, err := s.Subject(ctx, sc, "bank_connection", uuid.New()); ok || err != nil {
		t.Fatalf("a kind without a source: %v %v", ok, err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"task", "tax_year"}) {
		t.Fatalf("asked %v", asked)
	}
}

func TestSubjectsRefuseBadSources(t *testing.T) {
	r := kindReader{asked: new([]string)}
	for name, tc := range map[string]struct {
		sources []SubjectSource
		want    string
	}{
		"no kind":   {[]SubjectSource{{Reader: r}}, "without a kind"},
		"no reader": {[]SubjectSource{{Kind: "task"}}, `subject source of "task" has no reader`},
		"twice":     {[]SubjectSource{{Kind: "task", Reader: r}, {Kind: "task", Reader: r}}, `two subject sources for "task"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewSubjects(tc.sources...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}

// noDB is a ModuleDB that is never asked (the subjects need no database).
type noDB struct{}

func (noDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return nil }
func (noDB) AsSystem(context.Context, string, func(pgx.Tx) error) error     { return nil }

// A module built without a subject reader reads no subject until the units' sources arrive.
func TestUseSubjects(t *testing.T) {
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": []byte(strings.Repeat("k", 32))}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: noDB{}, Jobs: &captureJobs{}, Sealer: sealer, Deadlines: fakeDeadlines{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if _, ok, _ := m.svc.subjects.Subject(ctx, sc, "task", uuid.New()); ok {
		t.Fatal("a subject before UseSubjects")
	}
	if err := m.UseSubjects(SubjectSource{Kind: "task", Reader: kindReader{"t", new([]string)}}); err != nil {
		t.Fatal(err)
	}
	if got := m.SubjectKinds(); !slices.Equal(got, []string{"task"}) {
		t.Fatalf("kinds %v", got)
	}
	if sub, ok, _ := m.svc.subjects.Subject(ctx, sc, "task", uuid.New()); !ok || sub.Label != "t" {
		t.Fatalf("after UseSubjects: %+v %v", sub, ok)
	}
	if err := m.UseSubjects(SubjectSource{Kind: "task"}); err == nil {
		t.Fatal("a source without a reader was taken")
	}
}
