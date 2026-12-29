package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	_ "github.com/siriusfreak/lifeholder/internal/platform/region/de" // the German regions: region.Default() is DE-BE, as in the app
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func regionRules(t *testing.T, code string) region.DeadlineRules {
	t.Helper()
	r, ok := region.Lookup(code)
	if !ok {
		t.Fatalf("region %s is not registered", code)
	}
	return r.Rules
}

// Without a resolver every date is the installation default's, DE-BE, which is what frist computed
// (region/de/parity_test.go); with one, the household's region moves the dates off its own holidays.
// 6 January is a holiday in Bavaria, not in Berlin.
func TestDeadlinesFollowTheHouseholdRegion(t *testing.T) {
	if got := region.Default().Code; got != "DE-BE" {
		t.Fatalf("installation default %s, want DE-BE", got)
	}
	be, by := regionRules(t, "DE-BE"), regionRules(t, "DE-BY")
	epiphany := utcDay(2027, time.January, 6) // a Wednesday
	if got := rollTax(rulesOr(nil), epiphany); !got.Equal(epiphany) {
		t.Errorf("default rolls %s to %s", epiphany.Format(time.DateOnly), got.Format(time.DateOnly))
	}
	if got := rollTax(by, epiphany); !got.Equal(utcDay(2027, time.January, 7)) {
		t.Errorf("Bavaria rolls %s to %s, want 2027-01-07", epiphany.Format(time.DateOnly), got.Format(time.DateOnly))
	}

	// An ELSTER notice provided on Saturday 2 January counts as served on the fourth day after.
	mail := utcDay(2027, time.January, 2).Add(9 * time.Hour)
	for _, c := range []struct {
		rules region.DeadlineRules
		want  time.Time
	}{{nil, epiphany}, {be, epiphany}, {by, utcDay(2027, time.January, 7)}} {
		n := ParseElsterNotice(uuid.New(), mail, "Ihr Einkommensteuerbescheid 2025", time.UTC, c.rules)
		if !n.Bekanntgabe.Equal(c.want) {
			t.Errorf("ELSTER Bekanntgabe %s, want %s", n.Bekanntgabe.Format(time.DateOnly), c.want.Format(time.DateOnly))
		}
	}
	// A Bescheid posted that Saturday: Bekanntgabe and Einspruch deadline under each region.
	issued := utcDay(2027, time.January, 2)
	for _, c := range []struct {
		rules region.DeadlineRules
		bek   time.Time
	}{{nil, epiphany}, {by, utcDay(2027, time.January, 7)}} {
		n := NoticeFromParsed(uuid.New(), "Bescheid", scope.Household, ParsedNotice{Kind: NoticeAssessment, TaxYear: 2025,
			IssuedOn: &issued}, c.rules)
		// One month after it: 6 or 7 February 2027, a weekend, so Monday the 8th.
		if until := utcDay(2027, time.February, 8); n.Bekanntgabe == nil || !n.Bekanntgabe.Equal(c.bek) ||
			n.AppealUntil == nil || !n.AppealUntil.Equal(until) {
			t.Errorf("notice Bekanntgabe %v, Einspruch %v; want %s, %s", n.Bekanntgabe, n.AppealUntil,
				c.bek.Format(time.DateOnly), until.Format(time.DateOnly))
		}
	}
	// A region without the German Einspruch leaves the dates empty rather than inventing them.
	n := NoticeFromParsed(uuid.New(), "Bescheid", scope.Household, ParsedNotice{Kind: NoticeAssessment, IssuedOn: &issued},
		region.Neutral().Rules)
	if n.Bekanntgabe != nil || n.AppealUntil != nil {
		t.Errorf("neutral region: Bekanntgabe %v, Einspruch %v", n.Bekanntgabe, n.AppealUntil)
	}

	// The service asks its resolver; without one it answers the installation default.
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	s := NewService(nil, nil, Sources{}, nil, nil)
	if got := s.DeadlineRules(context.Background(), sc).Served(issued, region.ChannelPost); !got.Equal(epiphany) {
		t.Errorf("service without resolver: served %s", got.Format(time.DateOnly))
	}
	bavaria, _ := region.Lookup("DE-BY")
	s.WithRegions(region.Fixed(bavaria))
	if got := s.DeadlineRules(context.Background(), sc).Served(issued, region.ChannelPost); !got.Equal(utcDay(2027, time.January, 7)) {
		t.Errorf("service with the Bavarian household: served %s", got.Format(time.DateOnly))
	}
}

// The deadlines of every supported year under the default rules are those of Deadlines and
// MoreDeadlines, and of the German system without rules (the root's taxUpcoming reads Deadlines).
func TestDeadlinesWithDefault(t *testing.T) {
	be := regionRules(t, "DE-BE")
	for _, y := range SupportedYears() {
		for i, d := range DeadlinesWith(y, be) {
			if got := Deadlines(y)[i]; got != d {
				t.Errorf("%d: %+v, want %+v", y, got, d)
			}
		}
		for i, d := range MoreDeadlinesWith(y, be) {
			if got := MoreDeadlines(y)[i]; got != d {
				t.Errorf("%d: %+v, want %+v", y, got, d)
			}
		}
	}
}
