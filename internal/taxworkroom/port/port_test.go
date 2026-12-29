package port

import "testing"

// The default home-office share is 100 / adults living in the home (ADR 0008 §6); NewSetup keeps the
// two-adult default of the releases before.
func TestSharedPctFor(t *testing.T) {
	for adults, want := range map[int]int{0: 100, 1: 100, 2: 50, 3: 33, 4: 25} {
		if got := SharedPctFor(adults); got != want {
			t.Errorf("SharedPctFor(%d) = %d, want %d", adults, got, want)
		}
		if s := NewSetupFor(2025, adults); s.SharedPct != want || s.Year != 2025 || s.Periods == nil || s.Costs == nil {
			t.Errorf("NewSetupFor(2025, %d) = %+v", adults, s)
		}
	}
	if s := NewSetup(2025); s.SharedPct != DefaultSharedPct || DefaultSharedPct != SharedPctFor(2) {
		t.Errorf("NewSetup = %+v", s)
	}
}
