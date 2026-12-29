package mail

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/ports/mail/workday"
)

// The module hands every language's month names to the SDK's workday kit when it loads: a rule's
// WorkdayMail reads a German or a Russian date as the module's own readers do.
func TestKitReadsTheModulesMonthNames(t *testing.T) {
	m := workday.WorkdayMail{Sent: time.Date(2025, 2, 20, 0, 0, 0, 0, time.UTC)}
	if got := m.Dates("5. März 2025, 7 марта 2025"); len(got) != 2 || got[0].Day() != 5 || got[1].Day() != 7 {
		t.Errorf("dates %v", got)
	}
}
