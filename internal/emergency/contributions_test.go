package emergency

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// titled is a source whose one candidate carries its title.
type titled struct {
	prefix, title string
	owner         uuid.UUID
}

func (s titled) Prefix() string { return s.prefix }

func (s titled) Candidates(context.Context, scope.Scope) ([]Candidate, error) {
	return []Candidate{{SourceKey: SourceKey(s.prefix, "drv"), Section: SectionPension, Title: s.title, OwnerID: s.owner}}, nil
}

// TestPartsRunByRank: the binder reads the parts by rank, so of two sources with the same key the
// one of the lower rank wins, whatever order they were handed over in.
func TestPartsRunByRank(t *testing.T) {
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Tasks: newFakeTasks(), Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	payslips := titled{prefix: PrefixPension, title: "from the payslips", owner: sc.UserID}
	letters := titled{prefix: PrefixPension, title: "from the DRV letters", owner: sc.UserID}
	accounts := titled{prefix: PrefixAccount, title: "Giro", owner: sc.UserID}
	if err := m.UseParts(Part{Rank: 70, Source: payslips}, Part{Rank: 10, Source: accounts}, Part{Rank: 60, Source: letters}); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range m.Sources() {
		order = append(order, s.(titled).title)
	}
	if got, want := strings.Join(order, ", "), "Giro, from the DRV letters, from the payslips"; got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
	got, failed := m.svc.gather(context.Background(), sc)
	if len(failed) != 0 {
		t.Fatalf("failed %v", failed)
	}
	if c := got[SourceKey(PrefixPension, "drv")]; c.Title != "from the DRV letters" {
		t.Fatalf("the pension entry came from %q", c.Title)
	}
	if err := m.UseParts(Part{Rank: 3}); err == nil || !strings.Contains(err.Error(), "the part of rank 3 has no source") {
		t.Fatalf("err %v", err)
	}
}
