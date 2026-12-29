package server

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	calport "github.com/siriusfreak/lifeholder/internal/calendar/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters from the provider ports (payroll, calendar) to the sources the tax module declares
// (invest's capital figures reach it through the German capital-tax ledger, UseCapitalTax). They
// copy fields; visibility always travels with the record.

// taxWages is tax.WageSource over payroll/port.Wages; equity (optional) adds the RSU vests on
// the payslips to each employment (R137 Fünftelregelung).
type taxWages struct {
	wages  payport.Wages
	equity payport.EquityCompensation
}

func (a taxWages) AnnualWages(ctx context.Context, s scope.Scope, year int) ([]tax.WageSummary, error) {
	in, err := a.wages.AnnualWageSummary(ctx, s, year)
	if err != nil {
		return nil, err
	}
	out := make([]tax.WageSummary, 0, len(in))
	for _, w := range in {
		ev := make([]tax.EvidenceKey, 0, len(w.PayslipIDs)+len(w.DocumentIDs))
		for _, id := range w.DocumentIDs {
			ev = append(ev, tax.EvidenceKey{Kind: "document", ID: id})
		}
		for _, id := range w.PayslipIDs {
			ev = append(ev, tax.EvidenceKey{Kind: "payslip", ID: id})
		}
		ws := tax.WageSummary{UserID: w.PersonID, Employer: w.Employer, Gross: w.Gross,
			Lohnsteuer: w.Lohnsteuer, Soli: w.Soli, KiSt: w.Kirchensteuer.Add(w.KirchensteuerOneOff), RVEmployee: w.RVEmployee,
			RVEmployer: w.RVEmployer, KVEmployee: w.KVEmployee, PVEmployee: w.PVEmployee, AVEmployee: w.AVEmployee,
			BAV: w.BAV, KVSubsidy: w.KVEmployerFree.Add(w.PKVEmployerFree).Add(w.PVEmployerFree), PVSubsidy: w.PVEmployerFree,
			PKVReported: w.PKVReported, TaxFreeCommute: w.TaxFreeCommute, FlatTaxedCommute: w.FlatTaxedCommute, TaxClass: romanTaxClass(w.TaxClass), Faktor: w.Faktor,
			Certificate: w.Certificate, Evidence: ev, Visibility: w.Visibility, NeedsReview: w.NeedsReview}
		if w.MismatchChecked {
			ws.Mismatch, ws.Restated = w.Mismatch, w.Restated
		}
		ws.Uncovered, ws.UncoveredBefore, ws.UncoveredMonth = w.Uncovered, w.UncoveredBefore, w.UncoveredMonth
		ws.BAVEmployer, ws.BAVMonths = w.BAVEmployer, w.BAVMonths // §9.64 bAV subsidy check
		ws.BAVChecked, ws.BAVInGross = w.BAVChecked, w.BAVInGross
		ws.RVEmployerEstimate, ws.RVByMonth = w.RVEmployerEstimate, w.RVByMonth // GRV of payslip months
		ws.VacationTaken, ws.VacationMonth = w.VacationTaken, w.VacationMonth   // R134 calendar completeness
		ws.VacationCounters = w.VacationCounters                                // R134 risk by month (§9.80)
		for _, b := range w.Basis {
			switch b.Kind {
			case payport.BasisCertificate:
				span := tax.MonthSpan{From: b.From, To: b.To, Gross: b.Gross, Lohnsteuer: b.Lohnsteuer}
				if !b.PeriodFrom.IsZero() && !b.PeriodTo.IsZero() {
					span.FromDay, span.ToDay = b.PeriodFrom.Day(), b.PeriodTo.Day()
				}
				ws.CertificateSpans = append(ws.CertificateSpans, span)
			case payport.BasisPayslips:
				ws.PayslipMonths = append(ws.PayslipMonths, b.Months...)
			}
		}
		for _, m := range w.SlipMonths {
			ws.SlipMonths = append(ws.SlipMonths, tax.SlipMonth{Month: m.Month, Summed: m.Summed, Covered: m.Covered,
				Review: m.Review, Gross: m.Gross, Lohnsteuer: m.Lohnsteuer, OneOff: m.OneOff, KV: m.KV, PV: m.PV, RV: m.RV, AV: m.AV,
				Unprinted: m.Unprinted})
		}
		out = append(out, ws)
	}
	if a.equity != nil && len(out) > 0 {
		vests, err := a.equity.EquityVests(ctx, s, time.Date(year-2, time.January, 1, 0, 0, 0, 0, time.UTC),
			time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC))
		if err != nil {
			return nil, err
		}
		attachVests(out, vests, year)
		if err := a.attachEmployedSince(ctx, s, out, year, in); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// attachEmployedSince sets EmployedSince on the employments with RSU vests of year: the first
// month a payslip or certificate of the person and employer shows, in year and the two before
// (R137: no grant of the employer lies before it).
func (a taxWages) attachEmployedSince(ctx context.Context, s scope.Scope, ws []tax.WageSummary, year int,
	current []payport.WageSummary) error {
	need := false
	for _, w := range ws {
		need = need || len(w.RSUVests) > 0
	}
	if !need {
		return nil
	}
	type key struct {
		person   uuid.UUID
		employer string
	}
	norm := func(e string) string { return strings.ToLower(strings.TrimSpace(e)) }
	first := map[key]time.Time{}
	note := func(sums []payport.WageSummary, y int) {
		for _, w := range sums {
			m := firstWageMonth(w)
			if m == 0 {
				continue
			}
			k := key{w.PersonID, norm(w.Employer)}
			t := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
			if cur, ok := first[k]; !ok || t.Before(cur) {
				first[k] = t
			}
		}
	}
	for y := year - 2; y < year; y++ {
		prev, err := a.wages.AnnualWageSummary(ctx, s, y)
		if err != nil {
			return err
		}
		note(prev, y)
	}
	note(current, year)
	for i, w := range ws {
		if len(w.RSUVests) > 0 {
			ws[i].EmployedSince = first[key{w.UserID, norm(w.Employer)}]
		}
	}
	return nil
}

// firstWageMonth is the first month (1..12) a payslip or certificate of the summary covers, 0 none.
func firstWageMonth(w payport.WageSummary) int {
	m := 0
	low := func(v int) {
		if v >= 1 && v <= 12 && (m == 0 || v < m) {
			m = v
		}
	}
	for _, b := range w.Basis {
		if b.Kind == payport.BasisCertificate {
			low(b.From)
		}
		for _, v := range b.Months {
			low(v)
		}
	}
	for _, sm := range w.SlipMonths {
		low(sm.Month)
	}
	return m
}

// attachVests puts each RSU vest of year on the person's employment of that employer (else the
// person's first one), counts the employer's vests of the year before and lists its vest months
// of the two years before (R137).
func attachVests(ws []tax.WageSummary, vests []payport.EquityVest, year int) {
	find := func(person uuid.UUID, employer string) int {
		first := -1
		for i, w := range ws {
			if w.UserID != person {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(w.Employer), strings.TrimSpace(employer)) {
				return i
			}
			if first < 0 {
				first = i
			}
		}
		return first
	}
	for _, v := range vests {
		if v.Kind != payport.EquityRSU {
			continue
		}
		i := find(v.PersonID, v.Employer)
		if i < 0 {
			continue
		}
		sameEmployer := strings.EqualFold(strings.TrimSpace(ws[i].Employer), strings.TrimSpace(v.Employer))
		switch y := v.Period.Year(); {
		case y == year:
			ws[i].RSUVests = append(ws[i].RSUVests, tax.EquityVest{Period: v.Period, Amount: v.Amount, Label: v.Label,
				Inferred: v.Inferred, PayslipID: v.PayslipID})
		case y < year && y >= year-2 && sameEmployer && v.Amount.IsPositive():
			if y == year-1 {
				ws[i].PriorYearVests++
			}
			ws[i].PriorVests = append(ws[i].PriorVests, v.Period)
		}
	}
}

func romanTaxClass(c int) string {
	if c < 1 || c > 6 {
		return ""
	}
	return [...]string{"I", "II", "III", "IV", "V", "VI"}[c-1]
}

// taxWorkdays is tax.WorkdaySource over calendar/port.Workdays. Calendars are private, so the
// stats are the caller's own; unconfigured settings give nothing rather than default guesses.
type taxWorkdays struct{ days calport.Workdays }

func (a taxWorkdays) Workdays(ctx context.Context, s scope.Scope, year int) ([]tax.WorkdaySummary, error) {
	st, err := a.days.WorkdayStats(ctx, s, year)
	if err != nil {
		return nil, err
	}
	if !st.Configured {
		return nil, nil
	}
	trips := make([]tax.TripSpan, len(st.Trips))
	for i, t := range st.Trips {
		trips[i] = tax.TripSpan{From: t.From, To: t.To, Days: t.Days(), Title: t.Summary, Location: t.Location,
			Continues: t.Continues}
	}
	var months [12]tax.WorkMonth
	for i, m := range st.Months {
		months[i] = tax.WorkMonth{Office: m.Office, Home: m.HomeOffice, Trip: m.BusinessTrip, Vacation: m.Vacation, Sick: m.Sick}
	}
	return []tax.WorkdaySummary{{UserID: s.UserID, OfficeDays: st.OfficeDays, HomeofficeDays: st.HomeOfficeDays,
		CommuteKm: st.DistanceKm, Visibility: scope.Private, BusinessTripDays: st.BusinessTripDays, Trips: trips,
		ConflictDays: st.ConflictDays, NoOtherWorkplace: st.NoOtherWorkplace, Months: months,
		VacationDays: st.VacationDays, SickDays: st.SickDays, Through: st.Through}}, nil
}

var (
	_ tax.WageSource    = taxWages{}
	_ tax.WorkdaySource = taxWorkdays{}
)
