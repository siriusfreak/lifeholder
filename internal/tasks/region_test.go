package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/region"
	// The German regions register themselves, so region.Default() is DE-BE here as in the binary
	// (tests may link the implementation; production code asks a resolver).
	_ "github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// defaultLaw is the installation default the service uses while no resolver is wired: DE-BE.
var defaultLaw = func() law {
	d := region.Default()
	return law{cal: d.Calendar, rules: d.Rules}
}()

var neutralLaw = law{cal: region.Neutral().Calendar, rules: region.Neutral().Rules}

func TestDefaultLawIsBerlin(t *testing.T) {
	if got := defaultLaw.cal.Code(); got != "DE-BE" {
		t.Fatalf("installation default %s, want DE-BE (behaviour before the region port)", got)
	}
	// Unset resolver = the installation default; a wired one wins.
	s := &Service{}
	if got := s.law(context.Background(), scope.Scope{}).cal.Code(); got != "DE-BE" {
		t.Errorf("unset resolver: %s", got)
	}
	s.regions = region.Fixed(region.Neutral())
	if got := s.law(context.Background(), scope.Scope{}).cal.Code(); got != region.Neutral().Code {
		t.Errorf("wired resolver: %s", got)
	}
}

// A module's recurring deadline moves off the household's holidays (Berlin's Women's Day here); a
// region without them leaves it on the day.
func TestNextDueFollowsTheRegion(t *testing.T) {
	// 8 March 2027 is a Monday and a Berlin holiday; the series is monthly from 8 February.
	tk := Task{ID: uuid.New(), Due: day("2027-02-08"), Recurrence: RecurMonthly, Origin: OriginModule}
	if due, _ := nextDue(tk, defaultLaw); due.Format(time.DateOnly) != "2027-03-09" {
		t.Errorf("DE-BE: %s, want 2027-03-09 (after Frauentag)", due.Format(time.DateOnly))
	}
	if due, _ := nextDue(tk, neutralLaw); due.Format(time.DateOnly) != "2027-03-08" {
		t.Errorf("neutral: %s, want 2027-03-08", due.Format(time.DateOnly))
	}
	// A person's own reminder is never moved.
	tk.Origin = OriginUser
	if due, _ := nextDue(tk, defaultLaw); due.Format(time.DateOnly) != "2027-03-08" {
		t.Errorf("own reminder: %s", due.Format(time.DateOnly))
	}
}

// A Bescheid's appeal to-do needs its appeal kind in the household's region: none without it, the
// other to-dos of the document stay.
func TestAppealNeedsTheRegionsAppealKind(t *testing.T) {
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Title: "Einkommensteuerbescheid 2025",
		DocType: "tax_notice", Date: day("2026-11-19"), Text: "Rechtsbehelfsbelehrung: Einspruch"}
	today := *day("2026-11-20")
	if p := planDocument(d, today, "en", defaultLaw); len(p) != 1 || p[0].Key != keyDocAppeal+d.ID.String() ||
		p[0].Due.Format(time.DateOnly) != "2026-12-23" {
		t.Fatalf("DE-BE: %+v", p)
	}
	if p := planDocument(d, today, "en", neutralLaw); len(p) != 0 {
		t.Errorf("neutral region: %+v", p)
	}
}
