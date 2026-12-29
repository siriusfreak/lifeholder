package subscriptions

import (
	"testing"
	"time"

	"strings"

	"github.com/shopspring/decimal"
)

func dp(s string) *time.Time { t := d(s); return &t }

func TestComputeDeadline(t *testing.T) {
	tests := []struct {
		name     string
		terms    Terms
		today    string
		cancelBy string
		termEnd  string
		anyTime  bool
	}{
		{
			// Concluded before March 2022: «3 Monate zum Laufzeitende», renews by a year.
			name: "3 Monate zum Laufzeitende, old consumer contract",
			terms: Terms{Start: dp("2020-01-15"), MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths,
				RenewalMonths: 12, Consumer: true},
			today: "2026-11-20", cancelBy: "2027-10-14", termEnd: "2028-01-14",
		},
		{
			name: "3 Monate zum Laufzeitende, deadline still ahead",
			terms: Terms{Start: dp("2020-01-15"), MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths,
				RenewalMonths: 12, Consumer: true},
			today: "2026-10-14", cancelBy: "2026-10-14", termEnd: "2027-01-14",
		},
		{
			// Insurance (VVG, not §309 BGB): yearly renewal, three months to the end of the insurance year.
			name: "insurance year ends on a month's last day",
			terms: Terms{Start: dp("2024-03-01"), MinTermMonths: 12, NoticeValue: 3, NoticeUnit: NoticeMonths,
				RenewalMonths: 12, Consumer: false},
			today: "2026-11-20", cancelBy: "2026-11-30", termEnd: "2027-02-28",
		},
		{
			// Since 1 March 2022 (§309 Nr. 9 BGB): after the minimum term, any time with one month.
			name: "jederzeit mit 1 Monat Frist after the minimum term",
			terms: Terms{Start: dp("2023-05-10"), MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths,
				RenewalMonths: 12, Consumer: true},
			today: "2026-11-20", cancelBy: "2026-11-20", termEnd: "2026-12-20", anyTime: true,
		},
		{
			name: "new consumer contract inside the minimum term: notice capped at one month",
			terms: Terms{Start: dp("2023-05-10"), MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths,
				RenewalMonths: 12, Consumer: true},
			today: "2025-03-01", cancelBy: "2025-04-09", termEnd: "2025-05-09",
		},
		{
			name:  "monthly cancellable to the month's end",
			terms: Terms{NoticeValue: 1, NoticeUnit: NoticeMonths, NoticeMonthEnd: true, Consumer: true},
			today: "2026-11-20", cancelBy: "2026-11-30", termEnd: "2026-12-31", anyTime: true,
		},
		{
			name:  "two weeks notice, no term",
			terms: Terms{NoticeValue: 2, NoticeUnit: NoticeWeeks, Consumer: true},
			today: "2026-11-20", cancelBy: "2026-11-20", termEnd: "2026-12-04", anyTime: true,
		},
		{
			name: "fixed end date, days notice",
			terms: Terms{Start: dp("2025-06-01"), End: dp("2026-12-31"), NoticeValue: 30, NoticeUnit: NoticeDays,
				Consumer: true},
			today: "2026-11-20", cancelBy: "2026-12-01", termEnd: "2026-12-31",
		},
		{
			name:  "start on the 31st, one month (§188 Abs. 3 BGB)",
			terms: Terms{Start: dp("2026-01-31"), MinTermMonths: 1, NoticeValue: 7, NoticeUnit: NoticeDays, Consumer: false},
			today: "2026-02-01", cancelBy: "2026-02-21", termEnd: "2026-02-28",
		},
		{
			// Only a renewal period stated (no minimum term): the periods run from the start.
			name: "insurance with start and yearly renewal only",
			terms: Terms{Start: dp("2020-05-01"), NoticeValue: 3, NoticeUnit: NoticeMonths, RenewalMonths: 12,
				Consumer: false},
			today: "2026-11-20", cancelBy: "2027-01-31", termEnd: "2027-04-30",
		},
		{
			name: "3 Monate zum Laufzeitende with only a yearly renewal, old consumer contract",
			terms: Terms{Start: dp("2019-07-15"), NoticeValue: 3, NoticeUnit: NoticeMonths, RenewalMonths: 12,
				Consumer: true},
			today: "2026-11-20", cancelBy: "2027-04-14", termEnd: "2027-07-14",
		},
		{
			// Since 2022 with only a renewal period: after the first period, any time with one month.
			name: "new consumer contract, renewal only, first period over",
			terms: Terms{Start: dp("2024-02-01"), NoticeValue: 3, NoticeUnit: NoticeMonths, RenewalMonths: 12,
				Consumer: true},
			today: "2026-11-20", cancelBy: "2026-11-20", termEnd: "2026-12-20", anyTime: true,
		},
		{
			name: "rent: three months, indefinite",
			terms: Terms{Start: dp("2019-08-01"), NoticeValue: 3, NoticeUnit: NoticeMonths, NoticeMonthEnd: true,
				Consumer: false},
			today: "2026-11-20", cancelBy: "2026-11-30", termEnd: "2027-02-28", anyTime: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dl, ok := ComputeDeadline(tc.terms, d(tc.today), de)
			if !ok {
				t.Fatal("no deadline")
			}
			if got := dl.CancelBy.Format(time.DateOnly); got != tc.cancelBy {
				t.Errorf("cancel by %s, want %s", got, tc.cancelBy)
			}
			if got := dl.TermEnd.Format(time.DateOnly); got != tc.termEnd {
				t.Errorf("term end %s, want %s", got, tc.termEnd)
			}
			if dl.AnyTime != tc.anyTime {
				t.Errorf("any time %v", dl.AnyTime)
			}
		})
	}
	if _, ok := ComputeDeadline(Terms{Consumer: true}, d("2026-11-20"), de); ok {
		t.Error("deadline without terms")
	}
}

func TestShiftMonths(t *testing.T) {
	for in, want := range map[string]string{"2026-12-31": "2026-09-30", "2027-02-28": "2026-11-30", "2027-01-14": "2026-10-14",
		"2026-05-31": "2026-02-28", "2026-03-30": "2025-12-30"} {
		if got := shiftMonths(d(in), -3).Format(time.DateOnly); got != want {
			t.Errorf("%s − 3 months = %s, want %s", in, got, want)
		}
	}
}

// TestAnomalyTextLocale: the Russian to-do writes amounts with a decimal comma («13,99 €»), as the
// UI does; the English one keeps the point.
func TestAnomalyTextLocale(t *testing.T) {
	old, nw := decimal.RequireFromString("13.99"), decimal.RequireFromString("15.99")
	a := Anomaly{Kind: EvPriceChanged, On: d("2026-11-03"), Old: &old, New: &nw}
	if title, _ := (&run{locale: "ru"}).anomalyText("Netflix", a); title != "Netflix подорожала: 13,99 € → 15,99 €" {
		t.Errorf("ru: %q", title)
	}
	if title, _ := (&run{locale: "en"}).anomalyText("Netflix", a); title != "Netflix got more expensive: €13.99 → €15.99" {
		t.Errorf("en: %q", title)
	}
}

// TestDeadlineWithoutContractLaw: without a consumer-contract law a contract's deadline follows its
// terms as stated (no §309 Nr. 9 BGB or TKG cap), and there is no price right (ADR 0004 §5).
func TestDeadlineWithoutContractLaw(t *testing.T) {
	// A consumer telecom contract of 2023, 24 months from 01.02.2023, three months' notice, renewing
	// by 12 months: the German law lets it run on indefinitely with one month's notice; as stated it
	// renewed to 31.01.2026 and 31.01.2027, and the notice for that end passed on 31.10.2026.
	tm := Terms{Start: dp("2023-02-01"), MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths, RenewalMonths: 12, Consumer: true}
	dl, ok := ComputeDeadline(withCategory(tm, "telecom"), d("2026-11-20"), nil)
	if !ok || dl.AnyTime || dl.TermEnd.Format(time.DateOnly) != "2028-01-31" || dl.CancelBy.Format(time.DateOnly) != "2027-10-31" {
		t.Errorf("as stated: %+v %v", dl, ok)
	}
	if dl, ok := ComputeDeadline(withCategory(tm, "telecom"), d("2026-11-20"), de); !ok || !dl.AnyTime {
		t.Errorf("German law: %+v %v", dl, ok)
	}
	if got := (&run{locale: "en"}).priceRightText(Subscription{Category: "telecom"}); got != "" {
		t.Errorf("a price right without a law: %q", got)
	}
	if got := (&run{locale: "en", law: de}).priceRightText(Subscription{Category: "telecom"}); !strings.Contains(got, "§57 Abs. 1 TKG") {
		t.Errorf("the German price right: %q", got)
	}
}
