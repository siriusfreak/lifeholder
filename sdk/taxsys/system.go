package taxsys

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// System is one jurisdiction's income tax.
type System interface {
	// Jurisdiction is the ISO 3166-1 alpha-2 code stored in tax_years.jurisdiction ("DE"); its
	// lower case is the namespace of the system's rule ids and vocabularies ("de").
	Jurisdiction() string
	// Years are the supported tax years with their parameter sets, ascending.
	Years() []YearParams
	// Evaluate computes the snapshot, runs the system's rules and fills the worksheet. It reads
	// nothing but the snapshot.
	Evaluate(ctx context.Context, s Snapshot) (Evaluation, error)
	// Estimate computes a what-if over the snapshot (agent tools, prepayment checks).
	Estimate(ctx context.Context, s Snapshot, sc Scenario) (Result, error)
	// Deadlines are the dated deadlines of a year: the ones the year lists and the ones the engine
	// only announces (Deadline.Listed). settings is the year's settings object (Year.Settings); rules
	// are the deadline law of the household's region (ADR 0005), which moves a date off its
	// weekends and holidays.
	Deadlines(year int, settings json.RawMessage, rules region.DeadlineRules) []Deadline
	// Prepayments are the instalments that notices set for year, in due order: Amount > 0 is due,
	// < 0 is refunded. notices are in the order they were stored; rules as for Deadlines.
	Prepayments(year int, notices []Notice, rules region.DeadlineRules) []Instalment
	// Validate reports whether the system knows value for f (ErrInvalidValue otherwise; Unknown
	// builds the error). The engine calls it, after CheckShape, before every write of an opened
	// value set (ValidateValue): the database keeps only the shape (ADR 0006 §6).
	Validate(f Field, value string) error
}

// ParamState is how settled a year's parameter set is.
type ParamState string

const (
	ParamsProposal    ParamState = "proposal"    // a bill or a ministry's draft
	ParamsProvisional ParamState = "provisional" // enacted, some values still to be fixed (NL box 3 bank rate)
	ParamsFinal       ParamState = "final"
)

// Valid reports whether s is a known state.
func (s ParamState) Valid() bool {
	return s == ParamsProposal || s == ParamsProvisional || s == ParamsFinal
}

// YearParams is the parameter set of one tax year. Version and State are recorded on the year by
// every evaluation (tax_years.params_version, params_state).
type YearParams struct {
	Year    int
	Version string // "de-2026-11-19": at most 40 characters
	State   ParamState
	List    []NamedParam // display order
}

// NamedParam is one parameter with its key, value and source.
type NamedParam struct {
	Key    string
	Value  decimal.Decimal
	Unit   string // "EUR", "EUR/km", "EUR/day", "days", "rate"
	Source Source
	// State overrides the year's state for this value ("" = the year's).
	State ParamState
}

// Source is where a value or a rule comes from. Values not Verified are shown "to verify".
type Source struct {
	Label    string
	URL      string
	Verified bool
	// Checked is the day the value was last compared with the source (YYYY-MM-DD, "" = not recorded).
	Checked string
}

// YearOf returns the parameter set of year, if the system supports it.
func YearOf(s System, year int) (YearParams, bool) {
	for _, y := range s.Years() {
		if y.Year == year {
			return y, true
		}
	}
	return YearParams{}, false
}

var jurisdiction = regexp.MustCompile(`^[A-Z]{2}$`)

// ValidJurisdiction reports whether code has the shape tax_years.jurisdiction accepts.
func ValidJurisdiction(code string) bool { return jurisdiction.MatchString(code) }

// Namespace is the rule and vocabulary namespace of a jurisdiction ("DE" → "de").
func Namespace(jurisdiction string) string { return strings.ToLower(jurisdiction) }
