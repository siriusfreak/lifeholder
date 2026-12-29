package permits

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// State of a document on a day.
const (
	StateValid      = "valid"
	StateExpiring   = "expiring"
	StateExpired    = "expired"
	StateSuperseded = "superseded"
	StateUnlimited  = "unlimited"
	StateUndated    = "undated"
	StateProposed   = "proposed"
	StateDismissed  = "dismissed"
)

// A renewal to-do is made this many days before it is due; an expired item keeps it for a year.
// How early it is due is the household's residence law's (residencelaw.Law.RenewalDue; the
// German lead times and Berlin's office practice are packs/de/regimes/permits).
const (
	showBeforeDays  = 60
	keepExpiredDays = 365
	// absenceWarningDays: the «be back by» to-do of a trip still going on appears this many days
	// before the law's limit.
	absenceWarningDays = 60
)

// legal is the residence law of the caller's household and its region; the zero value is none.
type legal struct {
	law    residencelaw.Law
	region string
}

// of is the law, the neutral one without.
func (l legal) of() residencelaw.Law {
	if l.law == nil {
		return neutralLaw{}
	}
	return l.law
}

// legalFor is the residence law of the caller's household (Deps.Law) with its region (Deps.Regions).
func (s *Service) legalFor(ctx context.Context, sc scope.Scope) legal {
	law, _ := regimes.Of(ctx, s.law, sc)
	reg, _ := region.Resolve(ctx, s.regions, sc)
	return legal{law: law, region: reg.Code()}
}

// neutralLaw is the register without a residence law: no document is read and no trip proposed,
// days abroad are counted without a limit, there is no settlement or naturalisation check, and a
// passport, ID card or driving licence is due for renewal six (three) months before it ends.
type neutralLaw struct{}

var _ residencelaw.Law = neutralLaw{}

func (neutralLaw) Country() string                                             { return "" }
func (neutralLaw) Parse(residencelaw.SourceDocument) []Candidate               { return nil }
func (neutralLaw) ProposeTrips([]CalendarEvent) []TripProposal                 { return nil }
func (neutralLaw) AbsenceMonths() int                                          { return 0 }
func (neutralLaw) SettlementLeadDays() int                                     { return 0 }
func (neutralLaw) Sources(string) []residencelaw.Source                        { return nil }
func (neutralLaw) Initial() Readiness                                          { return Readiness{} }
func (neutralLaw) KindTitle(Kind) string                                       { return "" }
func (neutralLaw) SettlementText(string, *Settlement, string) (string, string) { return "", "" }

func (neutralLaw) AbsenceText(string, time.Time, int, string, string) (string, string) { return "", "" }

func (neutralLaw) Assess(h Holder, docs []Document, trips []Trip, _ []time.Time, _ bool, today time.Time) Readiness {
	return Readiness{Abroad: residencelaw.CountAbroad(h, docs, trips, 0, "", today)}
}

func (neutralLaw) RenewalDue(d Document, e time.Time, _ string) (time.Time, bool) {
	switch d.Kind {
	case KindPassport, KindIDCard:
		return addMonths(e, -6), true
	case KindDrivingLicence:
		return addMonths(e, -3), true
	}
	return time.Time{}, false
}

func (neutralLaw) RenewalText(d Document, e time.Time, holder string, _ time.Time, locale string) (string, string) {
	name := d.Title
	if name == "" { // without a law a document entered without a title has none (KindTitle)
		name = neutralKindName(d.Kind, locale)
	}
	if locale != "ru" {
		return truncate(fmt.Sprintf("%s%s expires %s: renew it", name, who(holder), e.Format(time.DateOnly)), 200), ""
	}
	return truncate(fmt.Sprintf("%s%s истекает %s: продлить", name, who(holder), e.Format(time.DateOnly)), 200), ""
}

// neutralKindName names the kinds the neutral law renews, in the reader's locale.
func neutralKindName(k Kind, locale string) string {
	ru := locale == "ru"
	switch {
	case k == KindPassport && ru:
		return "Паспорт"
	case k == KindPassport:
		return "Passport"
	case k == KindIDCard && ru:
		return "Удостоверение личности"
	case k == KindIDCard:
		return "ID card"
	case k == KindDrivingLicence && ru:
		return "Водительское удостоверение"
	case k == KindDrivingLicence:
		return "Driving licence"
	}
	return string(k)
}

func who(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	return " (" + name + ")"
}

// reviewText is the «check the documents found» to-do.
// It names no count: the to-do stays the same while the member works through the proposals.
func reviewText(locale string) string {
	if locale != "ru" {
		return "Documents and permits: check the items found in your documents"
	}
	return "Документы и ВНЖ: проверить найденное в документах"
}

// docEnd is the day the item stops being valid for the to-do: a settled title's card, else ValidUntil.
func docEnd(d Document) *time.Time {
	if d.Kind.Settled() {
		return d.ExpiresOn
	}
	return d.ValidUntil()
}

// dueOn is the day the renewal to-do is due (nil: none for this kind or no date).
func (l legal) dueOn(d Document) *time.Time {
	e := docEnd(d)
	if e == nil {
		return nil
	}
	due, ok := l.of().RenewalDue(d, *e, l.region)
	if !ok {
		return nil
	}
	return &due
}

// supersedes says whether e replaces d (same person, same group, newer).
func supersedes(e, d Document) bool {
	if e.ID == d.ID || e.Status != StatusConfirmed || e.HolderID == nil || d.HolderID == nil || *e.HolderID != *d.HolderID ||
		e.Kind.Group() != d.Kind.Group() {
		return false
	}
	if d.Kind.Residence() && !d.Kind.Settled() && e.Kind.Settled() {
		return true
	}
	if d.Kind.Settled() && !e.Kind.Settled() {
		return false
	}
	de, ee := docEnd(d), docEnd(e)
	if de == nil || ee == nil {
		return false
	}
	return ee.After(*de)
}

func superseded(d Document, all []Document) bool {
	for _, e := range all {
		if supersedes(e, d) {
			return true
		}
	}
	return false
}

// stateOf is the document's state on today among the owner's documents.
func (l legal) stateOf(d Document, all []Document, today time.Time) string {
	switch d.Status {
	case StatusProposed:
		return StateProposed
	case StatusDismissed:
		return StateDismissed
	}
	if superseded(d, all) {
		return StateSuperseded
	}
	e := docEnd(d)
	if e == nil {
		if d.Unlimited {
			return StateUnlimited
		}
		return StateUndated
	}
	if e.Before(today) {
		return StateExpired
	}
	if due := l.dueOn(d); due != nil && !today.Before(*due) {
		return StateExpiring
	}
	return StateValid
}

// renewalKey is the dedupe key of a document's renewal to-do ("" when none is due by today).
func (l legal) renewalKey(d Document, all []Document, today time.Time) string {
	if d.Status != StatusConfirmed || superseded(d, all) {
		return ""
	}
	due, e := l.dueOn(d), docEnd(d)
	if due == nil || today.Before(due.AddDate(0, 0, -showBeforeDays)) || e.Before(today.AddDate(0, 0, -keepExpiredDays)) {
		return ""
	}
	return "permits.renew:" + d.ID.String() + ":" + e.Format(time.DateOnly)
}

// absenceKey is the dedupe key of a trip's return to-do and the day to be back by ("" when none):
// a confirmed stay that is going on or planned and lasts, or may last, longer than the law's limit
// (none without one).
func (l legal) absenceKey(t Trip, today time.Time) (string, time.Time) {
	months := l.of().AbsenceMonths()
	by := addMonths(t.LeftOn, months)
	if !t.Counts() || months == 0 {
		return "", by
	}
	if t.ReturnedOn != nil {
		if t.ReturnedOn.Before(today) || !t.ReturnedOn.After(by) {
			return "", by
		}
	} else if today.Before(by.AddDate(0, 0, -absenceWarningDays)) {
		return "", by
	}
	return "permits.absence:" + t.ID.String() + ":" + by.Format(time.DateOnly), by
}

// neKey is the dedupe key of a person's «apply for the Niederlassungserlaubnis» to-do ("" when not
// yet): the months are reached within eight weeks.
func (l legal) neKey(h Holder, r Readiness, today time.Time) string {
	if r.Settled || r.NE == nil || r.NE.ReadyOn == nil || today.Before(r.NE.ReadyOn.AddDate(0, 0, -l.of().SettlementLeadDays())) {
		return ""
	}
	return "permits.ne:" + h.ID.String() + ":" + r.NE.Track
}

// familyOfBlueCard says whether a person other than h holds a Blue Card in force among docs.
func familyOfBlueCard(h uuid.UUID, docs []Document, today time.Time) bool {
	for _, d := range docs {
		if d.Status != StatusConfirmed || d.Kind != KindBlueCard || d.HolderID == nil || *d.HolderID == h {
			continue
		}
		if u := d.ValidUntil(); u == nil || !u.Before(today) {
			if !superseded(d, docs) {
				return true
			}
		}
	}
	return false
}
