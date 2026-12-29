package utilities

import (
	"testing"

	deutilities "github.com/siriusfreak/lifeholder/packs/de/regimes/utilities"
)

// de is the German energy-supply law the register runs with in a German household.
var de = legalOf(deutilities.Law{})

// The legal parameters are pinned: a change of the law is a new dated entry, and this test says so.
func TestLegalParams(t *testing.T) {
	on := day("2027-01-01")
	for _, c := range []struct {
		name, unit, cite string
		value            int
	}{
		{"FinalBillWeeks", "week", "§40c Abs. 1 EnWG", 6},
		{"RefundDays", "day", "§40c Abs. 3 EnWG", 14},
		{"BasicNoticeDays", "day", "§20 Abs. 1 StromGVV/GasGVV", 14},
		{"SubstituteMaxMonths", "month", "§38 Abs. 2 EnWG", 3},
		{"PriceNoticeSpecialMonths", "month", "§41 Abs. 5 EnWG", 1},
		{"PriceNoticeBasicWeeks", "week", "§5 Abs. 2 StromGVV/GasGVV", 6},
		{"AfterMinTermNoticeMonths", "month", "§309 Nr. 9 BGB", 1},
		{"SepaRefundWeeks", "week", "§675x BGB", 8},
		{"ComplaintAnswerWeeks", "week", "§111a EnWG", 4},
		{"ClaimYears", "year", "§§195, 199 BGB", 3},
	} {
		p := de.Legal(c.name, on)
		if p.Value != c.value || p.Unit != c.unit || p.Citation != c.cite || p.Since.IsZero() {
			t.Errorf("%s = %+v", c.name, p)
		}
	}
	if p := de.Legal("AfterMinTermNoticeMonths", day("2022-02-28")); p.Value != 0 {
		t.Errorf("§309 Nr. 9 BGB applies only to contracts since 2022-03: %+v", p)
	}
	for _, c := range []struct {
		name string
		got  string
		want string
	}{
		{"final bill", de.FinalBillDue(day("2027-03-31")).Format("2006-01-02"), "2027-05-12"},
		{"refund", de.RefundDue(day("2027-05-01")).Format("2006-01-02"), "2027-05-15"},
		{"substitute end", de.SubstituteEnd(day("2027-02-01")).Format("2006-01-02"), "2027-04-30"},
		{"price notice special", de.PriceNoticeLatest(day("2028-09-01"), false).Format("2006-01-02"), "2028-08-01"},
		{"price notice basic", de.PriceNoticeLatest(day("2028-09-01"), true).Format("2006-01-02"), "2028-07-21"},
		{"sepa", de.SepaRefundEnd(day("2027-04-15")).Format("2006-01-02"), "2027-06-10"},
		{"claim", de.ClaimDeadline(day("2027-05-15")).Format("2006-01-02"), "2030-12-31"},
		{"month end", addMonths(day("2027-01-31"), 1).Format("2006-01-02"), "2027-02-28"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", c.name, c.got, c.want)
		}
	}
}
