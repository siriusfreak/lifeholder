package payroll

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const employerIBAN = "DE89370400440532013000"

func slip(employer string, year int, month time.Month, payout string) Payslip {
	p := Payslip{ID: uuid.New(), PayslipData: PayslipData{Employer: employer, Period: time.Date(year, month, 1, 0, 0, 0, 0, time.UTC),
		Gross: d("6000"), Net: d("4000")}, CreatedAt: t0}
	if payout != "" {
		v := d(payout)
		p.Payout = &v
	}
	return p
}

func credit(date string, amount, name, iban, purpose string) finport.Booking {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		panic(err)
	}
	return finport.Booking{ID: uuid.New(), BookingDate: day, Amount: d(amount), Currency: "EUR", Name: name,
		CounterpartyIBAN: iban, Purpose: purpose}
}

// filler bookings so the bank data covers a range.
func coverage(from, to string) []finport.Booking {
	return []finport.Booking{credit(from, "-10", "REWE", "", ""), credit(to, "-10", "REWE", "", "")}
}

func byPayslip(rs []salaryResult) map[uuid.UUID]salaryResult {
	out := map[uuid.UUID]salaryResult{}
	for _, r := range rs {
		if r.PayslipID != uuid.Nil {
			out[r.PayslipID] = r
		}
	}
	return out
}

func extras(rs []salaryResult) []salaryResult {
	var out []salaryResult
	for _, r := range rs {
		if r.Status == port.SalaryExtra {
			out = append(out, r)
		}
	}
	return out
}

func TestMatchSalaries(t *testing.T) {
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	aug := slip("Muster Software GmbH", 2026, 8, "3645.78")
	sep := slip("Muster Software GmbH", 2026, 9, "3645.78")
	oct := slip("Muster Software GmbH", 2026, 10, "3645.78")
	nov := slip("Muster Software GmbH", 2026, 11, "3645.78")
	augCredit := credit("2026-08-28", "3645.78", "MUSTER SOFTWARE GMBH", employerIBAN, "LOHN/GEHALT 08/2026")
	// September: same IBAN, but the payroll provider's name and 120 € less.
	sepCredit := credit("2026-09-29", "3525.78", "DATEV PAYROLL SERVICES", employerIBAN, "Bezüge 09/2026")
	// A refund of the same amount from someone else in October's window must not pass for salary
	// while the real credit is missing.
	bookings := append(coverage("2026-08-01", "2026-11-19"), augCredit, sepCredit,
		credit("2026-10-15", "200.00", "Amazon", "", "Erstattung"))
	rs := byPayslip(matchSalaries(matchInput{Slips: []Payslip{aug, sep, oct, nov}, Bookings: bookings, Now: now}))

	if r := rs[aug.ID]; r.Status != port.SalaryMatched || r.Booking.ID != augCredit.ID || r.Confidence != 1 {
		t.Errorf("august = %+v", r)
	}
	// The IBAN learnt in August names the employer in September; the amount differs.
	if r := rs[sep.ID]; r.Status != port.SalaryDiffers || r.Booking == nil || r.Booking.ID != sepCredit.ID {
		t.Errorf("september = %+v", r)
	}
	if r := rs[oct.ID]; r.Status != port.SalaryMissing || r.Booking != nil {
		t.Errorf("october = %+v", r)
	}
	// November's window is still open.
	if r := rs[nov.ID]; r.Status != port.SalaryPending {
		t.Errorf("november = %+v", r)
	}
}

func TestMatchSalariesEvidence(t *testing.T) {
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	oct := slip("Beispiel AG", 2026, 10, "2665.92")
	cases := []struct {
		name     string
		bookings []finport.Booking
		status   string
		conf     float64
	}{
		{"cents off with the employer's name", []finport.Booking{credit("2026-10-30", "2665.90", "Beispiel AG", "", "")},
			port.SalaryMatched, 0.9},
		{"exact amount, salary wording only", []finport.Booking{credit("2026-11-02", "2665.92", "Lohnbuero Nord", "", "Gehalt Oktober")},
			port.SalaryMatched, 0.85},
		{"exact amount, nothing else: one candidate", []finport.Booking{credit("2026-10-31", "2665.92", "X", "", "")},
			port.SalaryMatched, 0.6},
		{"exact amount, nothing else: two candidates is ambiguous", []finport.Booking{credit("2026-10-31", "2665.92", "X", "", ""),
			credit("2026-11-03", "2665.92", "Y", "", "")}, port.SalaryMissing, 0},
		{"a transfer between own accounts is no salary", []finport.Booking{func() finport.Booking {
			b := credit("2026-10-31", "2665.92", "Beispiel AG", "", "")
			b.IsTransfer = true
			return b
		}()}, port.SalaryMissing, 0},
		{"outside the window", []finport.Booking{credit("2026-11-16", "2665.92", "Beispiel AG", "", "")}, port.SalaryMissing, 0},
		{"another currency", []finport.Booking{func() finport.Booking {
			b := credit("2026-10-31", "2665.92", "Beispiel AG", "", "")
			b.Currency = "USD"
			return b
		}()}, port.SalaryMissing, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bs := append(coverage("2026-09-01", "2026-11-19"), c.bookings...)
			r := byPayslip(matchSalaries(matchInput{Slips: []Payslip{oct}, Bookings: bs, Now: now}))[oct.ID]
			if r.Status != c.status || r.Confidence != c.conf {
				t.Errorf("= %s %v, want %s %v", r.Status, r.Confidence, c.status, c.conf)
			}
		})
	}

	// Without bank data for the month, nothing is called missing.
	r := byPayslip(matchSalaries(matchInput{Slips: []Payslip{oct}, Bookings: coverage("2026-11-01", "2026-11-19"), Now: now}))[oct.ID]
	if r.Status != port.SalaryNoData {
		t.Errorf("no data = %s", r.Status)
	}
	// A payslip without an Auszahlungsbetrag cannot be matched.
	none := slip("Beispiel AG", 2026, 10, "")
	if r := byPayslip(matchSalaries(matchInput{Slips: []Payslip{none}, Now: now}))[none.ID]; r.Status != port.SalaryNoPayout {
		t.Errorf("no payout = %s", r.Status)
	}
}

func TestMatchSalariesBonusAndExtras(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	var slips []Payslip
	var bookings []finport.Booking
	for m := time.July; m <= time.November; m++ {
		s := slip("Muster Software GmbH", 2026, m, "3600.00")
		if m == time.November {
			v := d("5400.00") // Weihnachtsgeld month
			s.Payout = &v
		}
		slips = append(slips, s)
		bookings = append(bookings, credit(time.Date(2026, m, 28, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), s.Payout.String(),
			"Muster Software GmbH", employerIBAN, "Lohn"))
	}
	// A correction of October replaces the first one; the earlier payslip is superseded.
	octOld := slips[3]
	octOld.CreatedAt = t0.Add(-time.Hour)
	octNew := slip("Muster Software GmbH", 2026, 10, "3600.00")
	v := d("500")
	octNew.OneOff = &v
	slips[3] = octNew
	slips = append(slips, octOld)
	// September: a separate bonus transfer from the same IBAN.
	bonus := credit("2026-09-15", "1000.00", "Muster Software", employerIBAN, "Bonus 2026")
	bookings = append(bookings, bonus)
	bookings = append(bookings, coverage("2026-06-01", "2026-12-19")...)
	rs := matchSalaries(matchInput{Slips: slips, Bookings: bookings, Now: now})
	by := byPayslip(rs)
	if r := by[slips[4].ID]; r.Status != port.SalaryMatched || !r.Bonus {
		t.Errorf("november (high payout) = %+v", r)
	}
	if r := by[slips[0].ID]; r.Bonus {
		t.Errorf("july flagged as bonus")
	}
	if r := by[octNew.ID]; r.Status != port.SalaryMatched || !r.Bonus {
		t.Errorf("october with Einmalbezug = %+v", r)
	}
	if r := by[octOld.ID]; r.Status != port.SalarySuperseded {
		t.Errorf("old october = %+v", r)
	}
	ex := extras(rs)
	if len(ex) != 1 || ex[0].Booking.ID != bonus.ID || !ex[0].Bonus || ex[0].Confidence != 0.9 ||
		ex[0].Period.Month() != time.September {
		t.Fatalf("extras = %+v", ex)
	}

	// A payslip settled by hand is left out; its credit is reserved and teaches the IBAN.
	manualTx := bookings[0].ID
	rs = matchSalaries(matchInput{Slips: slips, Bookings: bookings, Now: now,
		Manual: map[uuid.UUID]uuid.UUID{slips[0].ID: manualTx}})
	if _, ok := byPayslip(rs)[slips[0].ID]; ok {
		t.Error("manual payslip re-matched")
	}
	for _, r := range rs {
		if r.Booking != nil && r.Booking.ID == manualTx {
			t.Errorf("reserved credit used by %+v", r)
		}
	}
}

func TestEmployerTokens(t *testing.T) {
	if got := employerTokens("Muster Software GmbH & Co. KG"); len(got) != 2 || got[0] != "muster" {
		t.Errorf("tokens = %v", got)
	}
	if got := employerTokens("SAP SE"); len(got) != 1 || got[0] != "sap" {
		t.Errorf("tokens = %v", got)
	}
	if eur(decimal.RequireFromString("3645.78"), "ru") != "3.645,78 €" || eur(decimal.RequireFromString("-1234567.5"), "en") != "-€1,234,567.50" {
		t.Errorf("eur = %q %q", eur(decimal.RequireFromString("3645.78"), "ru"), eur(decimal.RequireFromString("-1234567.5"), "en"))
	}
}

// Review findings on the matcher (wave 1-C).
func TestMatchSalariesReviewCases(t *testing.T) {
	owner := uuid.Nil
	t.Run("a generic first word does not name the employer", func(t *testing.T) {
		now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		oct := slip("Deutsche Telekom AG", 2026, 10, "3645.78")
		refund := credit("2026-10-20", "812.40", "Deutsche Rentenversicherung Bund", "DE11500000000000000001", "Erstattung")
		salary := credit("2026-10-30", "3645.78", "DEUTSCHE TELEKOM AG", employerIBAN, "Gehalt")
		rs := matchSalaries(matchInput{Owner: owner, Slips: []Payslip{oct}, Now: now,
			Bookings: append(coverage("2026-09-01", "2026-11-19"), refund, salary)})
		if len(extras(rs)) != 0 {
			t.Errorf("refund taken for a bonus: %+v", extras(rs))
		}
		rs = matchSalaries(matchInput{Owner: owner, Slips: []Payslip{oct}, Now: now,
			Bookings: append(coverage("2026-09-01", "2026-11-19"), refund)})
		if r := byPayslip(rs)[oct.ID]; r.Status != port.SalaryMissing {
			t.Errorf("refund taken for the salary: %+v", r)
		}
		if !namesEmployer(employerTokens("Deutsche Telekom AG"), salary) {
			t.Error("the employer's own credit does not name it")
		}
	})

	t.Run("a mid-month payer is matched to the right month", func(t *testing.T) {
		now := time.Date(2026, 1, 20, 9, 0, 0, 0, time.UTC)
		var slips []Payslip
		var bs []finport.Booking
		for _, m := range []time.Month{time.August, time.September, time.October, time.November, time.December} {
			slips = append(slips, slip("Muster Software GmbH", 2025, m, "3600.00"))
			pay := time.Date(2025, m, 15, 0, 0, 0, 0, time.UTC)
			if pay.Weekday() == time.Saturday {
				pay = pay.AddDate(0, 0, -1)
			}
			if pay.Weekday() == time.Sunday {
				pay = pay.AddDate(0, 0, -2)
			}
			bs = append(bs, credit(pay.Format(time.DateOnly), "3600.00", "Muster Software GmbH", employerIBAN, "Gehalt"))
		}
		bs = append(bs, coverage("2025-07-01", "2026-01-19")...)
		rs := matchSalaries(matchInput{Owner: owner, Slips: slips, Bookings: bs, Now: now})
		by := byPayslip(rs)
		for i, p := range slips {
			r := by[p.ID]
			if r.Status != port.SalaryMatched || r.Booking.ID != bs[i].ID {
				t.Errorf("%s = %s %v, want %s", p.Period.Format("2006-01"), r.Status, r.Booking, bs[i].BookingDate)
			}
		}
		if len(extras(rs)) != 0 {
			t.Errorf("extras = %+v", extras(rs))
		}
	})

	t.Run("a stalled salary account is no data, whatever else syncs", func(t *testing.T) {
		now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		salaryAcc, otherAcc := uuid.New(), uuid.New()
		sep := slip("Muster Software GmbH", 2026, 9, "3645.78")
		oct := slip("Muster Software GmbH", 2026, 10, "3645.78")
		sepTx := credit("2026-09-29", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt")
		sepTx.AccountID = salaryAcc
		bs := []finport.Booking{sepTx}
		// The salary account's consent ran out on 3 October; the spouse's shared account keeps syncing.
		for _, b := range coverage("2026-08-01", "2026-10-03") {
			b.AccountID = salaryAcc
			bs = append(bs, b)
		}
		for _, b := range coverage("2026-08-01", "2026-11-19") {
			b.AccountID, b.Shared, b.OwnerID = otherAcc, true, uuid.New()
			bs = append(bs, b)
		}
		by := byPayslip(matchSalaries(matchInput{Owner: owner, Slips: []Payslip{sep, oct}, Bookings: bs, Now: now}))
		if r := by[oct.ID]; r.Status != port.SalaryNoData {
			t.Errorf("october = %s, want no_data", r.Status)
		}
		// Once the salary account syncs again, the month is missing.
		for _, b := range coverage("2026-10-04", "2026-11-19") {
			b.AccountID = salaryAcc
			bs = append(bs, b)
		}
		by = byPayslip(matchSalaries(matchInput{Owner: owner, Slips: []Payslip{sep, oct}, Bookings: bs, Now: now}))
		if r := by[oct.ID]; r.Status != port.SalaryMissing {
			t.Errorf("october = %s, want missing", r.Status)
		}
	})

	t.Run("the spouse's salary on a shared account is no bonus", func(t *testing.T) {
		now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
		oct := slip("Muster Software GmbH", 2026, 10, "3645.78")
		own := credit("2026-10-30", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt")
		hers := credit("2026-10-30", "2800.00", "Muster Software GmbH", employerIBAN, "Gehalt")
		hers.OwnerID, hers.Shared, hers.AccountID = uuid.New(), true, uuid.New()
		rs := matchSalaries(matchInput{Owner: owner, Slips: []Payslip{oct}, Now: now,
			Bookings: append(coverage("2026-09-01", "2026-11-19"), own, hers)})
		if len(extras(rs)) != 0 {
			t.Errorf("extras = %+v", extras(rs))
		}
		// Equal payouts: the credit she already claims is not his.
		hers.Amount = own.Amount
		rs = matchSalaries(matchInput{Owner: owner, Slips: []Payslip{oct}, Now: now, Reserved: map[uuid.UUID]bool{own.ID: true},
			Bookings: append(coverage("2026-09-01", "2026-11-19"), own, hers)})
		if r := byPayslip(rs)[oct.ID]; r.Booking == nil || r.Booking.ID != hers.ID {
			t.Errorf("reserved credit = %+v", r)
		}
	})

	t.Run("a shared payslip's bonus flag ignores private payslips", func(t *testing.T) {
		now := time.Date(2027, 1, 20, 9, 0, 0, 0, time.UTC)
		var slips []Payslip
		for m := time.August; m <= time.November; m++ {
			slips = append(slips, slip("Muster Software GmbH", 2026, m, "3000.00"))
		}
		dec := slip("Muster Software GmbH", 2026, 12, "5000.00")
		dec.Visibility = scope.Household
		slips = append(slips, dec)
		if r := byPayslip(matchSalaries(matchInput{Owner: owner, Slips: slips, Now: now}))[dec.ID]; r.Bonus {
			t.Error("shared December flagged from private months")
		}
		dec.Visibility = scope.Private
		slips[4] = dec
		if r := byPayslip(matchSalaries(matchInput{Owner: owner, Slips: slips, Now: now}))[dec.ID]; !r.Bonus {
			t.Error("private December not flagged")
		}
	})
}

// TestSalaryDiffersNeedsCoverage: the December payslip's pay window starts before the bank data
// does; a small employer credit in early January is not «the salary, but a different amount» — the
// month has no data (audit 2026-11).
func TestSalaryDiffersNeedsCoverage(t *testing.T) {
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	dec := slip("Muster Software GmbH", 2024, 12, "3645.78")
	jan := slip("Muster Software GmbH", 2025, 1, "3645.78")
	small := credit("2025-01-03", "250.00", "MUSTER SOFTWARE GMBH", employerIBAN, "Erstattung Reisekosten")
	janCredit := credit("2025-01-30", "3645.78", "MUSTER SOFTWARE GMBH", employerIBAN, "LOHN/GEHALT 01/2025")
	bookings := append(coverage("2025-01-02", "2025-03-01"), small, janCredit)
	rs := byPayslip(matchSalaries(matchInput{Slips: []Payslip{dec, jan}, Bookings: bookings, Now: now}))
	if r := rs[dec.ID]; r.Status != port.SalaryNoData || r.Booking != nil {
		t.Errorf("december = %+v", r)
	}
	if r := rs[jan.ID]; r.Status != port.SalaryMatched || r.Booking.ID != janCredit.ID {
		t.Errorf("january = %+v", r)
	}
}

// The employer paying back expenses is neither the salary that «differs» nor a bonus extra: worded
// as expenses, or categorised a reimbursement by finance's stories run. A credit equal to the
// payout stays the salary whatever finance thought.
func TestMatchSalariesSkipsExpenseCredits(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	sep := slip("Muster Software GmbH", 2026, 9, "3600.00")
	oct := slip("Muster Software GmbH", 2026, 10, "3600.00")
	nov := slip("Muster Software GmbH", 2026, 11, "3600.00")
	sepPay := credit("2026-09-28", "3600.00", "Muster Software GmbH", employerIBAN, "Lohn 09/2026")
	octPay := credit("2026-10-28", "3600.00", "Muster Software GmbH", employerIBAN, "Lohn 10/2026")
	// November's salary has not come yet; only expenses did.
	worded := credit("2026-11-26", "245.10", "Muster Software GmbH", employerIBAN, "Expenses Nov 25")
	// October: an expense credit without wording that finance already linked to its purchase.
	categorised := credit("2026-10-20", "2571.18", "Muster Software GmbH", employerIBAN, "")
	categorised.CategoryKey = finport.CategoryReimbursement
	bookings := append(coverage("2026-08-01", "2026-12-19"), sepPay, octPay, worded, categorised)
	rs := matchSalaries(matchInput{Slips: []Payslip{sep, oct, nov}, Bookings: bookings, Now: now})
	by := byPayslip(rs)
	if r := by[nov.ID]; r.Booking != nil || r.Status == port.SalaryDiffers {
		t.Errorf("november = %+v", r)
	}
	if ex := extras(rs); len(ex) != 0 {
		t.Errorf("extras = %+v", ex[0].Booking)
	}

	// The payout itself, even categorised a reimbursement, is the salary.
	octPay.CategoryKey = finport.CategoryReimbursement
	bookings = append(coverage("2026-08-01", "2026-12-19"), sepPay, octPay)
	by = byPayslip(matchSalaries(matchInput{Slips: []Payslip{sep, oct}, Bookings: bookings, Now: now}))
	if r := by[oct.ID]; r.Status != port.SalaryMatched || r.Booking == nil || r.Booking.ID != octPay.ID {
		t.Errorf("october = %+v", r)
	}
}

// An RSU vest taxed «deduct from payroll» whose wage tax exceeds the cash pay leaves a negative
// payout, which the owner transfers back to the employer: the matcher finds that debit (the amount
// within a euro, around the pay day, to the employer or worded as the vest's tax) and never takes it
// for salary. Invented employer and amounts.
func TestMatchSalariesRepaidPayout(t *testing.T) {
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	owner, spouse := uuid.New(), uuid.New()
	jul := slip("Muster Software GmbH", 2026, 7, "3645.78")
	sep := slip("Muster Software GmbH", 2026, 9, "-24000.00")
	own := func(b finport.Booking) finport.Booking { b.OwnerID = owner; return b }
	julCredit := own(credit("2026-07-28", "3645.78", "MUSTER SOFTWARE GMBH", employerIBAN, "LOHN/GEHALT 07/2026"))
	payback := own(credit("2026-09-28", "-24000.40", "Muster Software", employerIBAN, "RSU vesting September 2026 tax reimbursement"))
	base := append([]finport.Booking{julCredit}, coverage("2026-07-01", "2026-12-29")...)
	for i := range base {
		base[i].OwnerID = owner
	}
	run := func(bs ...finport.Booking) salaryResult {
		t.Helper()
		in := matchInput{Owner: owner, Slips: []Payslip{jul, sep}, Bookings: append(append([]finport.Booking{}, base...), bs...), Now: now}
		return byPayslip(matchSalaries(in))[sep.ID]
	}
	// Decoys: the same amount to the landlord, the spouse's worded debit, an own-account transfer.
	rent := own(credit("2026-09-29", "-24000.00", "Hausverwaltung", "DE02120300000000202051", "Kaufpreis"))
	spouseDebit := credit("2026-09-28", "-24000.00", "Muster Software", employerIBAN, "RSU vesting tax")
	spouseDebit.OwnerID = spouse
	transfer := own(credit("2026-09-27", "-24000.00", "Muster Software", employerIBAN, "RSU tax"))
	transfer.IsTransfer = true

	r := run(rent, spouseDebit, transfer, payback)
	if r.Status != port.SalaryNoPayout || r.Booking != nil || r.Repaid == nil || r.Repaid.ID != payback.ID || r.RepaidConfidence != 1 {
		t.Fatalf("payback = %+v", r)
	}
	if r := run(rent, spouseDebit, transfer); r.Repaid != nil {
		t.Fatalf("a decoy taken: %+v", r.Repaid)
	}
	// Worded only (paid to the payroll provider's IBAN): still the payback, less sure.
	provider := own(credit("2026-10-03", "-24000.00", "Payroll Services", "DE75512108001245126199", "Erstattung Steuer RSU 09/2026"))
	if r := run(provider); r.Repaid == nil || r.Repaid.ID != provider.ID || r.RepaidConfidence != 0.8 {
		t.Fatalf("worded = %+v", r)
	}
	// The employer's IBAN without the wording; and too late (beyond 45 days after the pay day).
	plain := own(credit("2026-10-10", "-23999.50", "", employerIBAN, "Überweisung"))
	if r := run(plain); r.Repaid == nil || r.Repaid.ID != plain.ID || r.RepaidConfidence != 0.9 {
		t.Fatalf("iban only = %+v", r)
	}
	late := own(credit("2026-11-20", "-24000.00", "Muster Software", employerIBAN, "RSU tax reimbursement"))
	if r := run(late); r.Repaid != nil {
		t.Fatalf("late = %+v", r.Repaid)
	}
	// The closer amount wins over another payback-like debit.
	if r := run(plain, payback); r.Repaid == nil || r.Repaid.ID != payback.ID {
		t.Fatalf("closest = %+v", r.Repaid)
	}
}
