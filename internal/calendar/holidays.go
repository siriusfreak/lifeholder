package calendar

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Holidays are the region's (ADR 0005): a weekday is a working day unless the region calendar has
// a day off on it (region.ForWork). The module has no household resolver yet, so it uses the
// installation default (region.Default()): DE-BE while Germany is the only country, the Berlin
// holidays the module always used. Wiring the household's region is a Regions resolver in Deps
// (ADR 0005 §3 R-3), set as Classifier.Calendar.

// defaultCalendar is the installation default region's calendar.
func defaultCalendar() region.Calendar { return region.Default().Calendar }

// daysOff are the days off of year in cal by date, with their names; two on one date keep the
// later one's name, as the module's own Berlin list did.
func daysOff(cal region.Calendar, year int) map[time.Time]string {
	out := map[time.Time]string{}
	for _, h := range cal.Holidays(year) {
		if h.Counts(region.ForWork) {
			out[h.Date] = h.Name
		}
	}
	return out
}
