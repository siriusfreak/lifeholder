package payroll

import (
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A payslip prints only the employee's GRV: the summary adds the equal employer share for payslip
// months (§168 Abs. 1 Nr. 1 SGB VI) and keeps each month's contribution, so tax can tell an RSU
// month from an ordinary one; a certificate month's employer share is line 22a alone.
func TestSummarizeRVEmployerOfPayslipMonths(t *testing.T) {
	text := datevSlip("Juli 2025", "07", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81",
		"99.000,00", "18.000,00", "")
	jul := mk(t, text, ownerA, ParserDATEV, t0, scope.Private)
	rv, spike := d("700"), d("1300")
	jul.RV = &rv
	aug := jul
	aug.ID, aug.Period, aug.RV = uuid.New(), jul.Period.AddDate(0, 1, 0), &spike
	w := summarize(2025, resolvePayslips([]Payslip{jul, aug}), nil)[0]
	if !w.RVEmployee.Equal(d("2000")) || !w.RVEmployerEstimate.Equal(d("2000")) || !w.RVEmployer.IsZero() {
		t.Errorf("an %s ag estimate %s line 22a %s", w.RVEmployee, w.RVEmployerEstimate, w.RVEmployer)
	}
	if !w.RVByMonth[7].Equal(rv) || !w.RVByMonth[8].Equal(spike) || !w.RVByMonth[6].IsZero() {
		t.Errorf("by month %v", w.RVByMonth)
	}
}
