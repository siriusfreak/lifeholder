package budget

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
)

func at(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestPeriodAnchoredOn27thAcrossMonths(t *testing.T) {
	r := Rule{Mode: ModeDay, AnchorDay: 27}
	for _, c := range []struct{ day, start, end string }{
		{"2026-11-27", "2026-11-27", "2026-12-27"},
		{"2026-11-26", "2026-10-27", "2026-11-27"},
		{"2026-12-31", "2026-12-27", "2027-01-27"},
		{"2027-01-01", "2026-12-27", "2027-01-27"},
		{"2027-02-27", "2027-02-27", "2027-03-27"},
		{"2027-02-26", "2027-01-27", "2027-02-27"},
		{"2028-02-28", "2028-02-27", "2028-03-27"},
	} {
		p := r.PeriodAt(at(c.day))
		if !p.Start.Equal(at(c.start)) || !p.End.Equal(at(c.end)) {
			t.Errorf("%s: got %s..%s, want %s..%s", c.day, p.Start.Format(time.DateOnly), p.End.Format(time.DateOnly), c.start, c.end)
		}
		if !p.Contains(at(c.day)) {
			t.Errorf("%s: not in its own period", c.day)
		}
	}
	// Walking forward and back meets every day exactly once.
	p := r.PeriodAt(at("2026-01-10"))
	for range 24 {
		n := r.Next(p)
		if !n.Start.Equal(p.End) || !r.Prev(n).Start.Equal(p.Start) {
			t.Fatalf("next/prev broken at %s", p.Start)
		}
		p = n
	}
}

func TestPeriodClampsAndPayday(t *testing.T) {
	// Day 31: the month's last day.
	r := Rule{Mode: ModeDay, AnchorDay: 31}
	if p := r.PeriodAt(at("2027-03-01")); !p.Start.Equal(at("2027-02-28")) || !p.End.Equal(at("2027-03-31")) {
		t.Errorf("31st: %s..%s", p.Start, p.End)
	}
	// Payday 27: 27 Feb 2027 is a Saturday, so the period starts on Friday the 26th; 27 March is a
	// Saturday and 26 March Good Friday, so the next one starts on Thursday the 25th.
	pr := Rule{Mode: ModePayday, AnchorDay: 27}
	if p := pr.PeriodAt(at("2027-02-26")); !p.Start.Equal(at("2027-02-26")) || !p.End.Equal(at("2027-03-25")) {
		t.Errorf("payday shift: %s..%s", p.Start.Format(time.DateOnly), p.End.Format(time.DateOnly))
	}
	// Payday 1: 1 Nov 2026 is a Sunday → Friday 30 Oct, and that day belongs to November's period.
	p1 := Rule{Mode: ModePayday, AnchorDay: 1}
	if p := p1.PeriodAt(at("2026-10-30")); !p.Start.Equal(at("2026-10-30")) || !p.End.Equal(at("2026-12-01")) {
		t.Errorf("payday 1: %s..%s", p.Start.Format(time.DateOnly), p.End.Format(time.DateOnly))
	}
	// Payday 31 = last working day: 31 Oct 2026 is a Saturday (and Reformationstag is no Berlin holiday).
	p31 := Rule{Mode: ModePayday, AnchorDay: 31}
	if p := p31.PeriodAt(at("2026-11-15")); !p.Start.Equal(at("2026-10-30")) || !p.End.Equal(at("2026-11-30")) {
		t.Errorf("payday 31: %s..%s", p.Start.Format(time.DateOnly), p.End.Format(time.DateOnly))
	}
	m := Rule{Mode: ModeMonth, AnchorDay: 27}
	if p := m.PeriodAt(at("2026-11-30")); !p.Start.Equal(at("2026-11-01")) || p.Days() != 30 {
		t.Errorf("month: %s %d", p.Start, p.Days())
	}
}

func TestLearnPayday(t *testing.T) {
	person := uuid.New()
	m := func(day string, status string) payport.SalaryMatch {
		d := at(day)
		amt := decimal.NewFromInt(3000)
		return payport.SalaryMatch{PayslipID: uuid.New(), PersonID: person, Status: status, TransactionID: uuid.New(),
			BookingDate: &d, Received: &amt}
	}
	if _, ok := LearnPayday(deBE.Calendar, nil, person); ok {
		t.Error("learnt from nothing")
	}
	got, ok := LearnPayday(deBE.Calendar, []payport.SalaryMatch{m("2026-08-27", payport.SalaryMatched),
		m("2026-09-25", payport.SalaryMatched), m("2026-10-27", payport.SalaryMatched), m("2026-07-01", payport.SalaryMatched),
		m("2026-11-03", payport.SalaryMissing)}, person)
	if !ok || got != 27 {
		t.Errorf("median: %d %v", got, ok)
	}
	// Every credit on its month's last working day: 31 (30 Oct 2026 is a Friday).
	got, _ = LearnPayday(deBE.Calendar, []payport.SalaryMatch{m("2026-08-31", payport.SalaryMatched),
		m("2026-09-30", payport.SalaryDiffers), m("2026-10-30", payport.SalaryMatched)}, person)
	if got != 31 {
		t.Errorf("month end: %d", got)
	}
	// Another person's credits and bonuses do not count.
	other := m("2026-10-15", payport.SalaryMatched)
	other.PersonID = uuid.New()
	bonus := m("2026-10-15", payport.SalaryMatched)
	bonus.Bonus = true
	if _, ok := LearnPayday(deBE.Calendar, []payport.SalaryMatch{other, bonus}, person); ok {
		t.Error("learnt from others")
	}
}
