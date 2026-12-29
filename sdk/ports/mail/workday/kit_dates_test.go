package workday

import (
	"testing"
	"time"
)

// Without the mail module the kit reads ISO, numeric and English dates; the module's names replace
// the English ones (UseMonthNames).
func TestFindDates(t *testing.T) {
	ref := time.Date(2025, 2, 20, 0, 0, 0, 0, time.UTC)
	m := WorkdayMail{Sent: ref}
	got := m.Dates("on 2025-03-03, 12.03.2025 and 6 March 2025; not 5. März 2025")
	want := []time.Time{time.Date(2025, 3, 3, 0, 0, 0, 0, time.UTC), time.Date(2025, 3, 12, 0, 0, 0, 0, time.UTC),
		time.Date(2025, 3, 6, 0, 0, 0, 0, time.UTC)}
	if len(got) != len(want) {
		t.Fatalf("dates %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("date %d = %v, want %v", i, got[i], want[i])
		}
	}
	t.Cleanup(func() { kitMonths.Store(nil) })
	UseMonthNames(map[string]time.Month{"märz": time.March})
	if got := m.Dates("5. März 2025, 6 March 2025"); len(got) != 1 || got[0].Day() != 5 {
		t.Errorf("with the handed-in names: %v", got)
	}
}
