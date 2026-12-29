// Package rent is the German rent law of the rent register (ADR 0004 §5, rentlaw.Law): the checks
// of a Mieterhöhungsverlangen (§558 BGB, the Kappungsgrenze of the Berlin Verordnung), an index
// declaration (§557b) and a Staffel (§557a), the Mietpreisbremse at the start of a tenancy (§§556d
// ff., Berlin's Verordnungen), the reading and the check of a Betriebs- and Heizkostenabrechnung
// (BetrKV, HeizkostenV, the Berlin and the DMB Betriebskostenspiegel), the letters to the landlord
// in German, the to-dos' texts and the Kaution's review period (§548 BGB). The code moved here
// unchanged from internal/rent (legal.go, params.go, letters.go, costs.go, texts.go; K9).
package rent

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Law is the German rent law.
type Law struct{}

var _ rentlaw.Law = Law{}

// Lang is the language of the letters to the landlord: always German, the explanation in the
// reader's locale (§9.8).
const Lang = "de"

// Language implements rentlaw.Law.
func (Law) Language() string { return Lang }

// DefaultCity implements rentlaw.Law: the Berlin Verordnungen (Kappungsgrenze, Mietpreisbremse,
// the Berlin Betriebskostenübersicht) for a household in Berlin, the federal defaults elsewhere.
func (Law) DefaultCity(region string) string {
	if region == "DE-BE" {
		return CityBerlin
	}
	return CityOther
}

// ReplyDeadline implements rentlaw.Law: the end of the second calendar month after the Zugang
// (§558b Abs. 2 BGB).
func (Law) ReplyDeadline(received time.Time) (time.Time, bool) { return replyDeadline(received), true }

// depositReviewMonths: after the flat is handed back the landlord may take a reasonable time to
// check for claims — in practice up to six months, the period after which his own claims for
// damage expire (§548 Abs. 1 BGB) and he can no longer hold the Kaution back for them.
const depositReviewMonths = 6

// DepositDue implements rentlaw.Law.
func (Law) DepositDue(rules region.DeadlineRules, moveOut time.Time) time.Time {
	return rules.AddMonths(moveOut, depositReviewMonths)
}

// The law's types (rentlaw).
type (
	Mietspiegel    = rentlaw.Mietspiegel
	Lease          = rentlaw.Lease
	Step           = rentlaw.Step
	Request        = rentlaw.Request
	CostLine       = rentlaw.CostLine
	Statement      = rentlaw.Statement
	RequestCheck   = rentlaw.RequestCheck
	MPBCheck       = rentlaw.MPBCheck
	Outlook        = rentlaw.Outlook
	CatCheck       = rentlaw.CatCheck
	StatementCheck = rentlaw.StatementCheck
	Letter         = rentlaw.Letter
)

// The register's values (rentlaw).
const (
	LeaseProposed        = rentlaw.LeaseProposed
	LeaseActive          = rentlaw.LeaseActive
	LeaseEnded           = rentlaw.LeaseEnded
	LeaseDismissed       = rentlaw.LeaseDismissed
	CityBerlin           = rentlaw.CityBerlin
	CityOther            = rentlaw.CityOther
	KindStandard         = rentlaw.KindStandard
	KindIndex            = rentlaw.KindIndex
	KindStaffel          = rentlaw.KindStaffel
	StepStart            = rentlaw.StepStart
	Step558              = rentlaw.Step558
	Step557a             = rentlaw.Step557a
	Step557b             = rentlaw.Step557b
	Step559              = rentlaw.Step559
	Step560              = rentlaw.Step560
	StepAgreement        = rentlaw.StepAgreement
	StepOther            = rentlaw.StepOther
	StepUnknown          = rentlaw.StepUnknown
	StepProposed         = rentlaw.StepProposed
	StepConfirmed        = rentlaw.StepConfirmed
	StepDismissed        = rentlaw.StepDismissed
	Req558               = rentlaw.Req558
	Req557b              = rentlaw.Req557b
	DecisionOpen         = rentlaw.DecisionOpen
	DecisionAgreed       = rentlaw.DecisionAgreed
	DecisionPartial      = rentlaw.DecisionPartial
	DecisionRejected     = rentlaw.DecisionRejected
	HeatUnknown          = rentlaw.HeatUnknown
	HeatConsumption      = rentlaw.HeatConsumption
	HeatFlat             = rentlaw.HeatFlat
	Unknown              = rentlaw.Unknown
	Yes                  = rentlaw.Yes
	No                   = rentlaw.No
	SourceManual         = rentlaw.SourceManual
	SourceContract       = rentlaw.SourceContract
	SourceBookings       = rentlaw.SourceBookings
	SourceBank           = rentlaw.SourceBank
	SourceRequest        = rentlaw.SourceRequest
	SourceDocument       = rentlaw.SourceDocument
	IssueExcludedIndex   = rentlaw.IssueExcludedIndex
	IssueExcludedStaffel = rentlaw.IssueExcludedStaffel
	IssueSperrfrist      = rentlaw.IssueSperrfrist
	IssueEarlyAfterStart = rentlaw.IssueEarlyAfterStart
	IssueWait15          = rentlaw.IssueWait15
	IssueEarlyEffective  = rentlaw.IssueEarlyEffective
	IssueOverCap         = rentlaw.IssueOverCap
	IssueOverRef         = rentlaw.IssueOverRef
	IssueOverUpper       = rentlaw.IssueOverUpper
	IssueNoArea          = rentlaw.IssueNoArea
	IssueNoRef           = rentlaw.IssueNoRef
	IssueNoHistory       = rentlaw.IssueNoHistory
	IssueNotIndex        = rentlaw.IssueNotIndex
	IssueIndexTooSoon    = rentlaw.IssueIndexTooSoon
	IssueOverIndex       = rentlaw.IssueOverIndex
	IssueNoIndex         = rentlaw.IssueNoIndex
	IssueStaffelGap      = rentlaw.IssueStaffelGap
	IssueMPBOver         = rentlaw.IssueMPBOver
	IssueRuegeLate       = rentlaw.IssueRuegeLate
	FlagHigh             = rentlaw.FlagHigh
	FlagAboveAvg         = rentlaw.FlagAboveAvg
	FlagNotAllowed       = rentlaw.FlagNotAllowed
	FlagCableAfter       = rentlaw.FlagCableAfter
	CatGrundsteuer       = rentlaw.CatGrundsteuer
	CatWasser            = rentlaw.CatWasser
	CatEntwaesserung     = rentlaw.CatEntwaesserung
	CatAufzug            = rentlaw.CatAufzug
	CatStrasse           = rentlaw.CatStrasse
	CatMuell             = rentlaw.CatMuell
	CatHauswart          = rentlaw.CatHauswart
	CatReinigung         = rentlaw.CatReinigung
	CatWinterdienst      = rentlaw.CatWinterdienst
	CatGarten            = rentlaw.CatGarten
	CatBeleuchtung       = rentlaw.CatBeleuchtung
	CatSchornstein       = rentlaw.CatSchornstein
	CatVersicherung      = rentlaw.CatVersicherung
	CatAntenne           = rentlaw.CatAntenne
	CatWaesche           = rentlaw.CatWaesche
	CatSonstige          = rentlaw.CatSonstige
	CatHeizung           = rentlaw.CatHeizung
	CatWarmwasser        = rentlaw.CatWarmwasser
	CatHeizSonstige      = rentlaw.CatHeizSonstige
	CatVerwaltung        = rentlaw.CatVerwaltung
	CatInstandhaltung    = rentlaw.CatInstandhaltung
	CatUnknown           = rentlaw.CatUnknown
	LetterReject         = rentlaw.LetterReject
	LetterPartial        = rentlaw.LetterPartial
	LetterAgree          = rentlaw.LetterAgree
	LetterIndex          = rentlaw.LetterIndex
	LetterRuege          = rentlaw.LetterRuege
	LetterObjection      = rentlaw.LetterObjection
)

var (
	StepKinds  = rentlaw.StepKinds
	Categories = rentlaw.Categories
)
