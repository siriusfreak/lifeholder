package utilities

import (
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Bill check findings.
const (
	FindAbschlagMismatch    = "abschlag_mismatch"    // the bill's Abschläge differ from the debits found
	FindConsumptionMismatch = "consumption_mismatch" // the bill's consumption differs from the readings
)

// BillFacts are what a Jahresabrechnung states (each nil when not found).
type BillFacts struct {
	PeriodFrom, PeriodTo *time.Time
	Consumption          *decimal.Decimal
	ConsumptionUnit      string // kwh | m3
	Abschlaege           *decimal.Decimal
	// Balance: > 0 Nachzahlung, < 0 Guthaben.
	Balance *decimal.Decimal
}

// BillCheck compares one bill with the readings and the Abschläge found.
type BillCheck struct {
	DocumentID uuid.UUID
	Title      string
	Date       *time.Time
	BillFacts
	// Paid is what the debits found add up to over the bill's period (nil: the bookings do not cover it).
	Paid *decimal.Decimal
	// Measured is the consumption the readings give over the bill's period, in the bill's unit (nil: not covered).
	Measured *decimal.Decimal
	Findings []string
}

var (
	reAmount  = `(-?\d{1,3}(?:\.\d{3})*,\d{2}|-?\d+,\d{2})`
	rePeriod  = regexp.MustCompile(`(?is)(?:abrechnungszeitraum|abrechnungsperiode|zeitraum|lieferzeitraum)\D{0,40}?(\d{2}\.\d{2}\.\d{4})\s*(?:-|–|bis)\s*(\d{2}\.\d{2}\.\d{4})`)
	reAbschl  = regexp.MustCompile(`(?is)(?:geleistete|gezahlte|bezahlte|abz(?:ü|ue)glich|summe\s+(?:der\s+)?|ihre)\s*abschl(?:ä|ae)ge?\D{0,60}?` + reAmount)
	reNachz   = regexp.MustCompile(`(?is)(?:nachzahlung|nachzahlungsbetrag|zu\s+zahlender\s+betrag)\D{0,40}?` + reAmount)
	reGuthab  = regexp.MustCompile(`(?is)(?:guthaben|r(?:ü|ue)ckerstattung|erstattungsbetrag)\D{0,40}?` + reAmount)
	reConsum  = regexp.MustCompile(`(?is)(?:gesamtverbrauch|verbrauch\s+gesamt|ihr\s+verbrauch|verbrauch)\D{0,40}?(\d{1,3}(?:\.\d{3})+|\d+)(?:,(\d+))?\s*(kwh|m³|m3|cbm)`)
	reNoSpace = regexp.MustCompile(`\s+`)
)

func germanAmount(s string) (decimal.Decimal, bool) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, ".", ""), ",", ".")
	d, err := decimal.NewFromString(s)
	return d, err == nil
}

func germanDay(s string) *time.Time {
	t, err := time.Parse("02.01.2006", s)
	if err != nil {
		return nil
	}
	return &t
}

// ParseBill reads the facts of a Jahresabrechnung's transcription.
func ParseBill(text string) BillFacts {
	var f BillFacts
	if m := rePeriod.FindStringSubmatch(text); m != nil {
		f.PeriodFrom, f.PeriodTo = germanDay(m[1]), germanDay(m[2])
		if f.PeriodFrom != nil && f.PeriodTo != nil && !f.PeriodTo.After(*f.PeriodFrom) {
			f.PeriodFrom, f.PeriodTo = nil, nil
		}
	}
	if m := reAbschl.FindStringSubmatch(text); m != nil {
		if v, ok := germanAmount(m[1]); ok {
			v = v.Abs()
			f.Abschlaege = &v
		}
	}
	if m := reNachz.FindStringSubmatch(text); m != nil {
		if v, ok := germanAmount(m[1]); ok && !v.IsZero() {
			v = v.Abs()
			f.Balance = &v
		}
	} else if m := reGuthab.FindStringSubmatch(text); m != nil {
		if v, ok := germanAmount(m[1]); ok && !v.IsZero() {
			v = v.Abs().Neg()
			f.Balance = &v
		}
	}
	if m := reConsum.FindStringSubmatch(text); m != nil {
		n := strings.ReplaceAll(m[1], ".", "")
		if m[2] != "" {
			n += "." + m[2]
		}
		if v, err := decimal.NewFromString(n); err == nil && v.IsPositive() {
			f.Consumption = &v
			f.ConsumptionUnit = UnitKWh
			if u := strings.ToLower(m[3]); u != "kwh" {
				f.ConsumptionUnit = UnitM3
			}
		}
	}
	return f
}

// normNumber folds a meter or customer number for matching (spaces dropped, lower case).
func normNumber(s string) string { return strings.ToLower(reNoSpace.ReplaceAllString(s, "")) }

// CheckBill compares a bill with the contract's readings and payments.
func CheckBill(c Contract, b Bill, readings []Reading, paid []MonthPaid) BillCheck {
	out := BillCheck{DocumentID: b.ID, Title: b.Title, Date: b.Date, BillFacts: ParseBill(b.Text)}
	f := out.BillFacts
	if f.PeriodFrom == nil {
		return out
	}
	from, to := *f.PeriodFrom, *f.PeriodTo
	// Abschläge: only when the debits cover at least 80 % of the period's months.
	months := 0
	covered := map[time.Time]bool{}
	sum := decimal.Zero
	for m := monthOf(from); !m.After(monthOf(to)); m = m.AddDate(0, 1, 0) {
		months++
	}
	for _, p := range paid {
		mo := monthOf(p.Month)
		if mo.Before(monthOf(from)) || mo.After(monthOf(to)) {
			continue
		}
		sum = sum.Add(p.Amount)
		covered[mo] = true
	}
	if months > 0 && float64(len(covered)) >= 0.8*float64(months) {
		out.Paid = &sum
		if f.Abschlaege != nil {
			diff := f.Abschlaege.Sub(sum).Abs()
			if diff.GreaterThan(decimal.NewFromInt(5)) && diff.GreaterThan(f.Abschlaege.Mul(decimal.RequireFromString("0.03"))) {
				out.Findings = append(out.Findings, FindAbschlagMismatch)
			}
		}
	}
	// Consumption: the readings interpolated at the period's ends.
	if f.Consumption != nil {
		if m := ConsumptionBetween(readings, from, to.AddDate(0, 0, 1)); m != nil {
			v := *m
			if c.Kind == KindGas && c.Unit == UnitM3 && f.ConsumptionUnit == UnitKWh {
				conv := defaultConversion
				if c.Conversion != nil && c.Conversion.IsPositive() {
					conv = *c.Conversion
				}
				v = v.Mul(conv).Round(1)
			}
			out.Measured = &v
			if f.Consumption.IsPositive() &&
				v.Sub(*f.Consumption).Abs().Div(*f.Consumption).GreaterThan(decimal.RequireFromString("0.10")) {
				out.Findings = append(out.Findings, FindConsumptionMismatch)
			}
		}
	}
	return out
}
