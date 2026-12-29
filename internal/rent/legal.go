package rent

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The law that judges the register is the household's country's (rentlaw.Law, ADR 0004 §5; the
// German law, with Berlin's Verordnungen, is packs/de/regimes/rent). Without one the register keeps
// tenancies, their history, requests and statements, matches the rent series and proposes
// tenancies and steps, and reports no issue, no deadline and no letter (neutralLaw).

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

// stepKinds are the step kinds the register stores; Categories the cost categories of a statement.
var (
	stepKinds  = rentlaw.StepKinds
	Categories = rentlaw.Categories
)

// law is the rent law of the caller's household, the neutral one without.
func (s *Service) law(ctx context.Context, sc scope.Scope) rentlaw.Law {
	return regimes.OrNeutral[rentlaw.Law](ctx, s.laws, sc, neutralLaw{})
}

// defaultCity is the city attribute a new tenancy of the caller's household gets: the law's for
// the household's region.
func (s *Service) defaultCity(ctx context.Context, sc scope.Scope, law rentlaw.Law) string {
	reg, _ := region.Resolve(ctx, s.regions, sc)
	return law.DefaultCity(reg.Code())
}

// errNoLaw answers a letter without a rent law.
var errNoLaw = fmt.Errorf("%w: no letter without a rent law for the household's country", ErrInvalid)

// neutralLaw is the register without a rent law: the request is what the landlord asked, nothing
// is checked, nothing is due and there is no letter.
type neutralLaw struct{}

var _ rentlaw.Law = neutralLaw{}

func (neutralLaw) Language() string                          { return "" }
func (neutralLaw) DefaultCity(string) string                 { return CityOther }
func (neutralLaw) ClassifyLine(string) string                { return CatUnknown }
func (neutralLaw) ParseCostLines(string) []CostLine          { return nil }
func (neutralLaw) DetectHeating(string) (string, string)     { return HeatUnknown, Unknown }
func (neutralLaw) ReplyDeadline(time.Time) (time.Time, bool) { return time.Time{}, false }

func (neutralLaw) CheckRequest(l Lease, r Request) RequestCheck {
	c := RequestCheck{Kind: r.Kind, Requested: r.RequestedRent, Current: rentAt(l.Steps, civil(r.ReceivedOn)),
		OwedFrom: civil(r.ReceivedOn), Allowed: r.RequestedRent}
	if r.RequestedFrom != nil {
		c.OwedFrom = civil(*r.RequestedFrom)
	}
	if c.Current != nil {
		inc := c.Requested.Sub(*c.Current)
		c.Increase = &inc
	}
	return c
}

// CheckStart: no start-rent cap without a law. The reason stays empty: the reasons the APIs list
// (api/rent.yaml: empty, no_start, not_berlin, outside, new_build, modernised) are the German law's,
// and the web shows any of them as "checked for Berlin only"; with Applies false and no reason it
// shows no box at all.
func (neutralLaw) CheckStart(Lease, time.Time) MPBCheck { return MPBCheck{} }

func (neutralLaw) Outlook(l Lease, today time.Time) Outlook {
	o := Outlook{Current: rentAt(l.Steps, civil(today))}
	if o.Current != nil && l.AreaM2 != nil && l.AreaM2.IsPositive() {
		p := o.Current.Div(*l.AreaM2).Round(2)
		o.PerM2 = &p
	}
	return o
}

func (neutralLaw) CheckStatement(st Statement, _ string, area *decimal.Decimal) StatementCheck {
	c := StatementCheck{Area: area}
	if st.AreaM2 != nil {
		c.Area = st.AreaM2
	}
	for _, ln := range st.Lines {
		c.Total = c.Total.Add(ln.Amount)
	}
	return c
}

func (neutralLaw) RequestLetter(string, Lease, Request, RequestCheck, time.Time, string) (Letter, error) {
	return Letter{}, errNoLaw
}

func (neutralLaw) RuegeLetter(Lease, MPBCheck, time.Time, string) (Letter, error) {
	return Letter{}, errNoLaw
}

func (neutralLaw) ObjectionLetter(Lease, Statement, StatementCheck, time.Time, string) (Letter, error) {
	return Letter{}, errNoLaw
}

func (neutralLaw) ReplyTask(Lease, Request, RequestCheck, string) (string, string) { return "", "" }
func (neutralLaw) StartRentTask(Lease, MPBCheck, string) (string, string)          { return "", "" }
func (neutralLaw) HeatTask(Statement, StatementCheck, string) (string, string)     { return "", "" }
func (neutralLaw) DepositDue(_ region.DeadlineRules, moveOut time.Time) time.Time  { return moveOut }

func (neutralLaw) StepTask(l Lease, st Step, old decimal.Decimal, locale string) (string, string) {
	name := leaseTitle(l)
	loc := i18n.Locale(locale)
	return texts.Message("step_task.title").Sprintf(st.From.Format(time.DateOnly), name).Pick(loc),
		texts.Message("step_task.notes").Sprintf(st.Gross.StringFixed(2), old.StringFixed(2)).Pick(loc)
}

// leaseTitle names a tenancy in a to-do.
func leaseTitle(l Lease) string {
	for _, s := range []string{l.Title, l.Landlord, l.PropertyAddress} {
		if s != "" {
			return s
		}
	}
	return "—"
}

// ---- days and the rent history (the register's own arithmetic) ----

func civil(t time.Time) time.Time {
	y, m, dd := t.Date()
	return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}

// addMonths adds n months by §188 Abs. 3 BGB (as most civil codes count): the same day number, the
// month's last day when the month has no such day.
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(t.Day(), last), 0, 0, 0, 0, time.UTC)
}

func firstOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// effectiveSteps are the confirmed steps with a net rent, oldest first.
func effectiveSteps(steps []Step) []Step {
	var out []Step
	for _, s := range steps {
		if s.Status == StepConfirmed && s.Net != nil {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b Step) int { return a.From.Compare(b.From) })
	return out
}

// rentAt is the net rent owed on day (nil: no history that early).
func rentAt(steps []Step, day time.Time) *decimal.Decimal {
	var out *decimal.Decimal
	for _, s := range effectiveSteps(steps) {
		if s.From.After(day) {
			break
		}
		out = s.Net
	}
	return out
}
