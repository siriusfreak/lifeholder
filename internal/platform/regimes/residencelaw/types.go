package residencelaw

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Kind is a document kind.
type Kind string

// Document kinds.
const (
	KindPassport         Kind = "passport"
	KindIDCard           Kind = "id_card"
	KindResidencePermit  Kind = "residence_permit"  // Aufenthaltserlaubnis
	KindBlueCard         Kind = "blue_card"         // Blaue Karte EU
	KindSettlementPermit Kind = "settlement_permit" // Niederlassungserlaubnis
	KindEUPermanent      Kind = "eu_permanent"      // Erlaubnis zum Daueraufenthalt-EU
	KindFiktion          Kind = "fiktion"           // Fiktionsbescheinigung (§81 Abs. 5 AufenthG)
	KindDrivingLicence   Kind = "driving_licence"
	KindPINLetter        Kind = "eat_pin_letter"
	KindHealthCard       Kind = "health_card" // elektronische Gesundheitskarte
	KindOther            Kind = "other"
)

// Kinds lists every kind.
var Kinds = []Kind{KindPassport, KindIDCard, KindResidencePermit, KindBlueCard, KindSettlementPermit, KindEUPermanent,
	KindFiktion, KindDrivingLicence, KindPINLetter, KindHealthCard, KindOther}

// ValidKind reports whether k is one of Kinds.
func ValidKind(k Kind) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Group is what supersedes what: a newer document of the same group replaces an older one.
func (k Kind) Group() string {
	switch k {
	case KindResidencePermit, KindBlueCard, KindSettlementPermit, KindEUPermanent, KindFiktion:
		return "residence"
	}
	return string(k)
}

// Residence says whether the kind is a residence title (or a Fiktionsbescheinigung).
func (k Kind) Residence() bool { return k.Group() == "residence" }

// Settled kinds are titles without an end (§9 Abs. 1 S. 1, §9a AufenthG).
func (k Kind) Settled() bool { return k == KindSettlementPermit || k == KindEUPermanent }

// Status of a proposed item.
const (
	StatusProposed  = "proposed"
	StatusConfirmed = "confirmed"
	StatusDismissed = "dismissed"

	SourceManual   = "manual"
	SourceDoc      = "document"
	SourceCalendar = "calendar"
)

// German levels (GER; §2 Abs. 9–12 AufenthG: einfache = A1, hinreichende = A2, ausreichende = B1,
// gute = B2, beherrschen = C1).
var levels = map[string]int{"": 0, "a1": 1, "a2": 2, "b1": 3, "b2": 4, "c1": 5, "c2": 6}

// ValidLevel says whether l is a language level ("" for none).
func ValidLevel(l string) bool {
	_, ok := levels[l]
	return ok
}

// LevelAtLeast says whether the language level have reaches want.
func LevelAtLeast(have, want string) bool { return levels[have] >= levels[want] && levels[want] > 0 }

// Holder is a person whose documents the member keeps.
type Holder struct {
	ID              uuid.UUID
	Name            string
	IsSelf          bool
	Aliases         []string
	ResidentSince   *time.Time
	BlueCardSince   *time.Time
	GermanLevel     string
	TestPassedOn    *time.Time
	LivelihoodOK    bool
	RVMonthsManual  int
	RVManualThrough *time.Time
	NETaskKey       string
}

// Document is one identity document or residence title.
type Document struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	Visibility      scope.Visibility
	HolderID        *uuid.UUID
	HolderName      string
	HolderHint      string
	Kind            Kind
	Title           string
	Country         string
	NumberTail      string
	IssuedOn        *time.Time
	ExpiresOn       *time.Time
	TitleValidUntil *time.Time
	Unlimited       bool
	LegalBasis      string
	DocumentID      *uuid.UUID
	Source          string
	DocKey          string
	Status          string
	Notes           string
	TaskKey         string
	CreatedAt       time.Time
}

// ValidUntil is the day the document (for a residence title: the title) stops being valid; nil when it
// has no end or none is known.
func (d Document) ValidUntil() *time.Time {
	if d.Unlimited {
		return nil
	}
	if d.Kind.Residence() && d.TitleValidUntil != nil {
		return d.TitleValidUntil
	}
	return d.ExpiresOn
}

// Trip is a stay abroad.
type Trip struct {
	ID          uuid.UUID
	HolderID    uuid.UUID
	LeftOn      time.Time
	ReturnedOn  *time.Time
	Destination string
	Source      string
	CalendarRef string
	Status      string
	TaskKey     string
}

// Counts says whether the trip is part of the days-abroad count.
func (t Trip) Counts() bool { return t.Status == StatusConfirmed }

// End is the last day away: the return day, or today for a trip still going on (a planned return in the
// future counts up to that day).
func (t Trip) End(today time.Time) time.Time {
	if t.ReturnedOn != nil {
		return *t.ReturnedOn
	}
	if today.Before(t.LeftOn) {
		return t.LeftOn
	}
	return today
}

// Days is the number of calendar days away, the days of leaving and returning included.
func (t Trip) Days(today time.Time) int { return DaysBetween(t.LeftOn, t.End(today)) + 1 }

// Check is one condition of a readiness (months, contributions, language, test, livelihood, title,
// residence).
type Check struct {
	Key   string
	OK    bool
	Have  *int
	Need  *int
	Level string // the German level needed (language)
}

// Settlement is the Niederlassungserlaubnis readiness.
type Settlement struct {
	Track          string // blue_card | skilled | general
	Basis          string
	Since          *time.Time
	RequiredMonths int
	TitleMonths    int
	RVMonths       int
	RVFromPayslips int
	ReadyOn        *time.Time
	Checks         []Check
	Ready          bool
}

// Naturalisation is the Einbürgerung readiness (§10 StAG).
type Naturalisation struct {
	ResidenceStart  *time.Time
	InterruptedBy   *uuid.UUID
	ResidenceMonths int
	RequiredMonths  int
	ReadyOn         *time.Time
	Checks          []Check
	Ready           bool
}

// Abroad counts a person's stays abroad.
type Abroad struct {
	LimitMonths      int
	LimitBasis       string
	DaysLast12Months int
	DaysSinceStart   int
	LongestDays      int
	TripsCounted     int
	Proposed         int
	CurrentTripID    *uuid.UUID
	ReturnBy         *time.Time
}

// Readiness is everything the page shows about one person's status.
type Readiness struct {
	Current        *Document // the residence title in force (or the last one)
	Settled        bool
	NE             *Settlement
	Naturalisation *Naturalisation
	Abroad         Abroad
}

// SourceDocument is one of the member's own extracted documents that may hold identity documents
// (server adapts documents.Service.IdentityDocuments).
type SourceDocument struct {
	ID     uuid.UUID
	Title  string
	Issuer string
	Date   *time.Time
	// Text is the transcription (head).
	Text string
}

// Candidate is an identity document read from a source document.
type Candidate struct {
	Kind            Kind
	HolderHint      string
	Title           string
	Country         string
	IssuedOn        *time.Time
	ExpiresOn       *time.Time
	TitleValidUntil *time.Time
	Unlimited       bool
	LegalBasis      string
}

// dates is what makes two readings one card (the person aside).
func (c Candidate) Dates() string {
	return string(c.Kind) + "|" + DayKey(c.ExpiresOn) + "|" + DayKey(c.TitleValidUntil) + "|" + strconv.FormatBool(c.Unlimited) + "|" +
		DayKey(c.IssuedOn)
}

// Found is a candidate with the document it was read from.
type Found struct {
	Candidate
	Document uuid.UUID
}

// Merge keeps one reading per card: readings with the same dates and the same person (or no name)
// are one, the one with the fullest name wins.
func Merge(fs []Found) []Found {
	sorted := slices.Clone(fs)
	sort.SliceStable(sorted, func(i, j int) bool {
		return len(NameTokens(sorted[i].HolderHint)) > len(NameTokens(sorted[j].HolderHint))
	})
	var out []Found
	for _, f := range sorted {
		dup := false
		for _, k := range out {
			if k.Dates() == f.Dates() && (f.HolderHint == "" || SameName(k.HolderHint, f.HolderHint)) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, f)
		}
	}
	return out
}

// Key is the proposal's identity: copies of one card in several scans come once.
func (c Candidate) Key(doc uuid.UUID) string {
	parts := []string{string(c.Kind), strings.Join(NameTokens(c.HolderHint), " "), DayKey(c.ExpiresOn),
		DayKey(c.TitleValidUntil), strconv.FormatBool(c.Unlimited)}
	if c.ExpiresOn == nil && c.TitleValidUntil == nil && !c.Unlimited {
		// Undated items (PIN letter) are one per letter date, else per source document.
		if c.IssuedOn != nil {
			parts = append(parts, DayKey(c.IssuedOn))
		} else {
			parts = append(parts, doc.String())
		}
	}
	h := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(h[:])
}

// DayKey is t as YYYY-MM-DD ("" for nil).
func DayKey(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// CalendarEvent is one of the member's own calendar events (server adapts calendar).
type CalendarEvent struct {
	Ref      string
	Summary  string
	Location string
	// Start and End are Berlin days, End exclusive (an all-day event of one day ends the next day).
	Start, End time.Time
}

// TripProposal is a stay abroad read from the calendar.
type TripProposal struct {
	Ref         string // sha256 hex of the starting event
	LeftOn      time.Time
	ReturnedOn  *time.Time
	Destination string
}

// Civil is t's calendar day at midnight UTC.
func Civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// CivilPtr is Civil of *t (nil: nil).
func CivilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := Civil(*t)
	return &c
}

// DaysBetween counts the days from a to b.
func DaysBetween(a, b time.Time) int { return int(Civil(b).Sub(Civil(a)).Hours() / 24) }

// MonthsBetween counts whole months from a to b (a day-of-month later counts the month as completed).
func MonthsBetween(a, b time.Time) int {
	if b.Before(a) {
		return 0
	}
	m := (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month())
	if b.Day() < a.Day() {
		m--
	}
	return max(m, 0)
}

// AddMonths adds months by calendar (§188 Abs. 2 BGB style: the same day number, the month's end when
// the month is shorter).
func AddMonths(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	first := time.Date(y, m+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(d, last), 0, 0, 0, 0, time.UTC)
}
