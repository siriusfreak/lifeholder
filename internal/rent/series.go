package rent

import (
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// The rent as the bank sees it: the monthly debits to the landlord's IBAN (category housing.rent or
// the IBAN a tenancy names), and the days the amount stepped to a new level that held. Pure.

// rentCategory is finance's rent category.
const rentCategory = "housing.rent"

// SeriesPoint is one rent month: what went to the landlord for it.
type SeriesPoint struct {
	Month  time.Time
	Amount decimal.Decimal
	Count  int
}

// SeriesStep is a change of the monthly amount that held for at least two months (or is the
// latest one twice in a row).
type SeriesStep struct {
	From     time.Time
	Old, New decimal.Decimal
}

// Series is the rent paid to one IBAN.
type Series struct {
	IBAN   string
	Name   string
	Points []SeriesPoint
	Steps  []SeriesStep
	// Shared: every booking of it is on a household account (the spouse sees them all).
	Shared bool
	First  time.Time
	Last   time.Time
}

// rentMonth is the month a payment is for: rent is due by the third working day (§556b Abs. 1 BGB),
// so a payment in the last week of a month pays the next one.
func rentMonth(day time.Time) time.Time { return firstOfMonth(civil(day).AddDate(0, 0, 7)) }

func normIBAN(s string) string { return strings.ToUpper(strings.ReplaceAll(s, " ", "")) }

// BuildSeries groups the visible EUR debits of category housing.rent, or to one of the IBANs in
// known, by the payee's IBAN.
func BuildSeries(bs []finport.Booking, known map[string]bool) map[string]*Series {
	out := map[string]*Series{}
	byMonth := map[string]map[time.Time]*SeriesPoint{}
	for _, b := range bs {
		iban := normIBAN(b.CounterpartyIBAN)
		if iban == "" || !b.Amount.IsNegative() || (b.Currency != "" && b.Currency != "EUR") || b.IsTransfer {
			continue
		}
		if b.CategoryKey != rentCategory && !known[iban] {
			continue
		}
		s := out[iban]
		if s == nil {
			s = &Series{IBAN: iban, Name: b.Name, Shared: true}
			out[iban] = s
			byMonth[iban] = map[time.Time]*SeriesPoint{}
		}
		s.Shared = s.Shared && b.Shared
		day := civil(b.BookingDate)
		if s.First.IsZero() || day.Before(s.First) {
			s.First = day
		}
		if day.After(s.Last) {
			s.Last, s.Name = day, b.Name
		}
		m := rentMonth(day)
		p := byMonth[iban][m]
		if p == nil {
			p = &SeriesPoint{Month: m}
			byMonth[iban][m] = p
		}
		p.Amount = p.Amount.Add(b.Amount.Neg())
		p.Count++
	}
	for iban, s := range out {
		for _, p := range byMonth[iban] {
			s.Points = append(s.Points, *p)
		}
		slices.SortFunc(s.Points, func(a, b SeriesPoint) int { return a.Month.Compare(b.Month) })
		s.Steps = DetectSteps(s.Points)
	}
	return out
}

var stepTolerance = decimal.RequireFromString("0.01")

func sameAmount(a, b decimal.Decimal) bool { return a.Sub(b).Abs().LessThanOrEqual(stepTolerance) }

// DetectSteps finds the changes of level: a month whose amount differs from the level and the next
// paid month repeats it. A single different month (a back payment, a missed debit made up) is no
// step.
func DetectSteps(ps []SeriesPoint) []SeriesStep {
	if len(ps) == 0 {
		return nil
	}
	var out []SeriesStep
	level := ps[0].Amount
	for i := 1; i < len(ps); i++ {
		if sameAmount(ps[i].Amount, level) {
			continue
		}
		if i+1 < len(ps) && sameAmount(ps[i+1].Amount, ps[i].Amount) {
			out = append(out, SeriesStep{From: ps[i].Month, Old: level, New: ps[i].Amount})
			level = ps[i].Amount
		}
	}
	return out
}

// Active says whether the series is still paid (a debit within the last 62 days).
func (s *Series) Active(today time.Time) bool { return !s.Last.Before(civil(today).AddDate(0, 0, -62)) }

// Latest is the latest monthly amount.
func (s *Series) Latest() decimal.Decimal {
	if len(s.Points) == 0 {
		return decimal.Zero
	}
	return s.Points[len(s.Points)-1].Amount
}

// nameWords are the distinctive words of a payee name (folded, ≥ 4 letters, or a three-letter
// acronym like a landlord company's «ABC»; legal forms and generic words out). An acronym counts
// only where capitals stand out: in a name with lower case, or as the whole name. Bank names are
// all capitals, so there every three-letter word would look like one («WEG», «VON»).
func nameWords(s string) []string {
	generic := map[string]bool{"gmbh": true, "mbh": true, "und": true, "miete": true, "hausverwaltung": true,
		"verwaltung": true, "immobilien": true, "wohnen": true, "wohnungsbau": true, "gesellschaft": true,
		"berlin": true, "deutsche": true, "eigentuemer": true, "grundstuecks": true, "ohg": true,
		// three-letter words that are no company's acronym
		"weg": true, "gbr": true, "von": true, "der": true, "die": true, "das": true, "den": true, "dem": true,
		"des": true, "bei": true, "zum": true, "zur": true, "str": true, "the": true, "and": true, "kto": true}
	raw := strings.FieldsFunc(s, func(r rune) bool { return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') })
	long := 0
	for _, w := range raw {
		if len(w) >= 3 && !generic[strings.ToLower(w)] {
			long++
		}
	}
	standsOut := strings.ToUpper(s) != s || long == 1
	acronyms := map[string]bool{}
	for _, w := range raw {
		if standsOut && len(w) == 3 && strings.ToUpper(w) == w {
			acronyms[strings.ToLower(w)] = true
		}
	}
	var out []string
	for _, w := range nameTokens(s) {
		if (len(w) >= 4 || acronyms[w]) && !generic[w] {
			out = append(out, w)
		}
	}
	return out
}

// nameTokens are a name's folded words.
func nameTokens(s string) []string {
	return strings.FieldsFunc(fold(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
}

// namesMatch says whether two payee names share a word that is distinctive in one of them (a
// contract's «ABC» in the bank's «ABC WOHNEN GMBH»).
func namesMatch(a, b string) bool {
	ta, tb := nameTokens(a), nameTokens(b)
	for _, w := range nameWords(a) {
		if slices.Contains(tb, w) {
			return true
		}
	}
	for _, w := range nameWords(b) {
		if slices.Contains(ta, w) {
			return true
		}
	}
	return false
}
