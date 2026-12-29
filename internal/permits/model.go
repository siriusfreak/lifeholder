package permits

import (
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// The register's types (residencelaw).
type (
	Kind           = residencelaw.Kind
	Holder         = residencelaw.Holder
	Document       = residencelaw.Document
	Trip           = residencelaw.Trip
	Check          = residencelaw.Check
	Settlement     = residencelaw.Settlement
	Naturalisation = residencelaw.Naturalisation
	Abroad         = residencelaw.Abroad
	Readiness      = residencelaw.Readiness
	SourceDocument = residencelaw.SourceDocument
	Candidate      = residencelaw.Candidate
	Found          = residencelaw.Found
	CalendarEvent  = residencelaw.CalendarEvent
	TripProposal   = residencelaw.TripProposal
	Source         = residencelaw.Source
	SourceEntry    = residencelaw.SourceEntry
	SourcesFile    = residencelaw.SourcesFile
)

// The register's values (residencelaw).
const (
	KindPassport         = residencelaw.KindPassport
	KindIDCard           = residencelaw.KindIDCard
	KindResidencePermit  = residencelaw.KindResidencePermit
	KindBlueCard         = residencelaw.KindBlueCard
	KindSettlementPermit = residencelaw.KindSettlementPermit
	KindEUPermanent      = residencelaw.KindEUPermanent
	KindFiktion          = residencelaw.KindFiktion
	KindDrivingLicence   = residencelaw.KindDrivingLicence
	KindPINLetter        = residencelaw.KindPINLetter
	KindHealthCard       = residencelaw.KindHealthCard
	KindOther            = residencelaw.KindOther
	StatusProposed       = residencelaw.StatusProposed
	StatusConfirmed      = residencelaw.StatusConfirmed
	StatusDismissed      = residencelaw.StatusDismissed
	SourceManual         = residencelaw.SourceManual
	SourceDoc            = residencelaw.SourceDoc
	SourceCalendar       = residencelaw.SourceCalendar
)

// Kinds lists every kind.
var Kinds = residencelaw.Kinds

func validKind(k Kind) bool { return residencelaw.ValidKind(k) }

func civil(t time.Time) time.Time            { return residencelaw.Civil(t) }
func civilPtr(t *time.Time) *time.Time       { return residencelaw.CivilPtr(t) }
func daysBetween(a, b time.Time) int         { return residencelaw.DaysBetween(a, b) }
func monthsBetween(a, b time.Time) int       { return residencelaw.MonthsBetween(a, b) }
func addMonths(t time.Time, n int) time.Time { return residencelaw.AddMonths(t, n) }
func nameTokens(name string) []string        { return residencelaw.NameTokens(name) }
func sameName(a, b string) bool              { return residencelaw.SameName(a, b) }
func truncate(s string, n int) string        { return residencelaw.Truncate(s, n) }
func dayKey(t *time.Time) string             { return residencelaw.DayKey(t) }

// Merge keeps one reading per card (residencelaw.Merge).
func Merge(fs []Found) []Found { return residencelaw.Merge(fs) }

// HolderInput is what a member types about a person.
type HolderInput struct {
	Name            string
	ResidentSince   *time.Time
	BlueCardSince   *time.Time
	GermanLevel     string
	TestPassedOn    *time.Time
	LivelihoodOK    bool
	RVMonthsManual  int
	RVManualThrough *time.Time
}

// DocumentInput is what a member types about a document.
type DocumentInput struct {
	HolderID        uuid.UUID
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
	Notes           string
}

// TripInput is a trip typed by hand (or a proposal confirmed with corrections).
type TripInput struct {
	HolderID    uuid.UUID
	LeftOn      time.Time
	ReturnedOn  *time.Time
	Destination string
	// StillAbroad confirms an open trip that started more than openTripGraceDays ago.
	StillAbroad bool
}

// openTripGraceDays is how long a trip may stay without a return date before the member must say they
// are still away (a calendar trip whose return was not found would otherwise count as a long stay).
const openTripGraceDays = 14
