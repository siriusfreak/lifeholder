package calendar

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Classifier decides what kind of day a date was (research: datev-calendar §2). Precedence:
//  1. the person's correction;
//  2. weekend, then a day off of the region calendar (Calendar: Berlin's public holidays for every
//     installation so far);
//  3. calendar markers: out-of-office and working-location events, all-day events whose title
//     names a kind (sick > vacation > business trip > office > home office: a day with a commute
//     counts for the Entfernungspauschale), any event at the configured office address (office),
//     and timed events whose title names a business trip (an appointment away from home);
//     Imported evidence (§9.73: the person's own mail, HiBob time off) is a marker of its kind in the
//     same ranking; on a tie the calendar's own marker names the day;
//  4. the configured office weekdays, else home office.
//
// A day with both a trip (office or business trip) and home office is a conflict (roadmap T03),
// resolved by §4 Abs. 5 Satz 1 Nr. 6c EStG: the Homeoffice-Tagespauschale is due for a day worked
// mainly at home on which no first place of work was visited, so
//   - office + home office: an office day (Entfernungspauschale), without the Tagespauschale unless
//     no other workplace is permanently available (Satz 3), then with both;
//   - an all-day (or multi-day) business trip + home office: a business trip, with the
//     Tagespauschale only under Satz 3.
//
// A timed appointment titled as a trip ("Kundentermin", "Dienstreise" within one day) does not
// mark the day by itself: it only adds time away. Under half a working day the day keeps its kind
// (an office visit still counts for the Entfernungspauschale, a home day stays mainly at home and
// keeps the Tagespauschale); from half a day on, a home-office day or a default office day becomes
// a business trip, while a day with an office marker stays an office day. Only more than 8 hours
// away (§9 Abs. 4a EStG) makes the day count for Verpflegungsmehraufwand.
type Classifier struct {
	OfficeDays []time.Weekday
	// OfficeAddress is the first place of work; an event located there is an office day.
	OfficeAddress string
	// NoOtherWorkplace: no other workplace is permanently available (§4 Abs. 5 Nr. 6c Satz 3).
	NoOtherWorkplace bool
	// Calendar is the household's region calendar (ADR 0005), whose days off (region.ForWork) are
	// holidays; nil: the installation default (region.Default()). Set it before the first
	// Classify: the days off are kept per year.
	Calendar     region.Calendar
	holidays     map[int]map[time.Time]string
	officeKey    string
	officeKeyFor string
}

// NewClassifier builds a classifier for the configured office weekdays.
func NewClassifier(officeDays []time.Weekday) *Classifier {
	return &Classifier{OfficeDays: officeDays, holidays: map[int]map[time.Time]string{}}
}

// calendar is the classifier's region calendar, the installation default when it has none.
func (c *Classifier) calendar() region.Calendar {
	if c.Calendar == nil {
		return defaultCalendar()
	}
	return c.Calendar
}

// Conflicts a day can carry (workday_log.conflict).
const (
	ConflictOfficeHome = "office_and_home_office"
	ConflictTripHome   = "trip_and_home_office"
)

// halfDay is the share of a working day an appointment away must stay under for the day to count
// as worked mainly at home.
const halfDay = 4 * time.Hour

// mealAbsence is the absence a day away needs for Verpflegungsmehraufwand (§9 Abs. 4a Satz 3 Nr. 3).
const mealAbsence = 8 * time.Hour

// Classify returns the kind of day for date given the events overlapping it and the person's
// correction (nil when none).
func (c *Classifier) Classify(date time.Time, evs []Event, override *Kind) Day {
	if override != nil {
		// The person's word: a business trip they record counts as a trip day (an overnight one
		// when the next day is a trip day too).
		trip := *override == KindBusinessTrip
		return Day{Date: date, Kind: *override, Source: SourceUser, HomeOffice: *override == KindHomeOffice,
			Away: trip, Continues: trip}
	}
	if wd := date.Weekday(); wd == time.Saturday || wd == time.Sunday {
		away, cont := c.away(date, evs)
		return Day{Date: date, Kind: KindWeekend, Source: SourceRule, Away: away, Continues: cont}
	}
	if c.holidays == nil {
		c.holidays = map[int]map[time.Time]string{}
	}
	hs, ok := c.holidays[date.Year()]
	if !ok {
		hs = daysOff(c.calendar(), date.Year())
		c.holidays[date.Year()] = hs
	}
	if name, ok := hs[date]; ok {
		away, cont := c.away(date, evs)
		return Day{Date: date, Kind: KindHoliday, Source: SourceRule, Reason: name, Away: away, Continues: cont}
	}
	best, reason, bestSrc := Kind(""), "", Source("")
	var apptReason, tripLoc, apptLoc string
	home, fullTrip, cont := false, false, false
	var appt time.Duration
	for _, e := range evs {
		if !covers(e, date) {
			continue
		}
		k := c.eventKind(e)
		if k == "" {
			continue
		}
		switch k {
		case KindHomeOffice:
			home = true
		case KindBusinessTrip:
			if !wholeDays(e) {
				// A timed appointment within the day: time away, not a marker.
				if apptReason == "" {
					apptReason, apptLoc = e.Summary, e.Location
				}
				appt += e.EndAt.Sub(*e.StartAt)
				continue
			}
			fullTrip = true
			cont = cont || e.EndDate.After(date.AddDate(0, 0, 1))
			if tripLoc == "" {
				tripLoc = e.Location
			}
		}
		if best == "" || rank(k) < rank(best) || rank(k) == rank(best) && bestSrc != "" && e.Source == "" {
			best, reason, bestSrc = k, e.Summary, e.Source
		}
	}
	day := Day{Date: date, Kind: best, Source: SourceCalendar, Reason: reason}
	if bestSrc != "" {
		day.Source = bestSrc
	}
	switch {
	case best == "":
		day.Source, day.Reason = SourceDefault, ""
		day.Kind = KindHomeOffice
		if slices.Contains(c.OfficeDays, date.Weekday()) {
			day.Kind = KindOffice
		}
	case best == KindOffice && home:
		day.Conflict, day.HomeOffice = ConflictOfficeHome, c.NoOtherWorkplace
	case best == KindBusinessTrip && home:
		day.Conflict, day.HomeOffice = ConflictTripHome, c.NoOtherWorkplace
	}
	if appt > 0 {
		switch {
		case day.Kind == KindHomeOffice:
			if home {
				day.Conflict = ConflictTripHome
			}
			if appt >= halfDay {
				day.Kind, day.Source, day.Reason = KindBusinessTrip, SourceCalendar, apptReason
				day.HomeOffice = home && c.NoOtherWorkplace
			}
		case day.Kind == KindOffice && day.Source == SourceDefault && appt >= halfDay:
			day.Kind, day.Source, day.Reason = KindBusinessTrip, SourceCalendar, apptReason
		}
	}
	if day.Kind == KindHomeOffice {
		day.HomeOffice = true
	}
	if day.Kind == KindBusinessTrip {
		day.Away = fullTrip || appt > mealAbsence
		day.Continues = fullTrip && cont
		if day.Away {
			day.Location = tripLoc
			if !fullTrip {
				day.Location = apptLoc
			}
		}
	}
	return day
}

// covers reports whether a live event overlaps date.
func covers(e Event, date time.Time) bool {
	return e.Status != "cancelled" && e.StartDate.Compare(date) <= 0 && e.EndDate.After(date)
}

// wholeDays reports whether an event fills its days: all-day, out of office, or spanning several
// days (a timed trip from Friday morning to Monday evening).
func wholeDays(e Event) bool {
	return e.AllDay || e.StartAt == nil || e.EndAt == nil || e.EventType == "outOfOffice" ||
		e.EndDate.After(e.StartDate.AddDate(0, 0, 1))
}

// away reports whether a whole-day business trip covers a day off (a weekend inside a trip), and
// whether that trip goes on into the next day.
func (c *Classifier) away(date time.Time, evs []Event) (away, cont bool) {
	for _, e := range evs {
		if covers(e, date) && wholeDays(e) && c.eventKind(e) == KindBusinessTrip {
			away = true
			cont = cont || e.EndDate.After(date.AddDate(0, 0, 1))
		}
	}
	return away, cont
}

// eventKind is what one event says about its days for this person's settings.
func (c *Classifier) eventKind(e Event) Kind {
	if k := markerKind(e); k != "" {
		return k
	}
	if c.atOffice(e.Location) {
		return KindOffice
	}
	// A timed appointment titled as a trip ("Kundentermin", "Dienstreise") is time away from home.
	if !e.AllDay && keywordKind(e.Summary) == KindBusinessTrip {
		return KindBusinessTrip
	}
	return ""
}

// atOffice reports whether an event location names the office address: the street part of the
// address (with its house number), normalised, appears in the location. An address without a
// street and house number ("Berlin") matches nothing.
func (c *Classifier) atOffice(location string) bool {
	if c.officeKeyFor != c.OfficeAddress {
		c.officeKey, c.officeKeyFor = officeStreet(c.OfficeAddress), c.OfficeAddress
	}
	if c.officeKey == "" || location == "" {
		return false
	}
	return strings.Contains(" "+normalizeAddress(location)+" ", " "+c.officeKey+" ")
}

// officeStreet is the normalised street and house number of an address: the first comma-separated
// part holding a word and a number that is not a postcode with its city ("10117 Berlin"), or "".
func officeStreet(address string) string {
	for part := range strings.SplitSeq(address, ",") {
		words := strings.Fields(normalizeAddress(part))
		if len(words) < 2 {
			continue
		}
		if postcodeRe.MatchString(words[0]) {
			continue
		}
		letters, digits := false, false
		for _, w := range words {
			for _, r := range w {
				letters = letters || unicode.IsLetter(r)
				digits = digits || unicode.IsDigit(r)
			}
		}
		if letters && digits {
			return strings.Join(words, " ")
		}
	}
	return ""
}

// ValidOfficeAddress reports whether an office address is empty or names a street and house number.
func ValidOfficeAddress(address string) bool {
	return strings.TrimSpace(address) == "" || officeStreet(address) != ""
}

var postcodeRe = regexp.MustCompile(`^\d{5}$`)

// normalizeAddress lower-cases, folds "Straße"/"Strasse"/"Str." to "str" and keeps letters and
// digits separated by single spaces.
func normalizeAddress(s string) string {
	s = strings.ToLower(s)
	for _, r := range []string{"straße", "strasse"} {
		s = strings.ReplaceAll(s, r, "str")
	}
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

func rank(k Kind) int {
	for i, kw := range keywords {
		if kw.kind == k {
			return i
		}
	}
	return len(keywords)
}

// markerKind is what one event says about its days, or "" when it says nothing.
func markerKind(e Event) Kind {
	if e.Kind != "" {
		return e.Kind // imported evidence
	}
	switch e.EventType {
	case "outOfOffice":
		if k := keywordKind(e.Summary); k == KindSick || k == KindBusinessTrip {
			return k
		}
		return KindVacation
	case "workingLocation":
		switch e.WorkingLocation {
		case "homeOffice":
			return KindHomeOffice
		case "officeLocation":
			return KindOffice
		}
		return keywordKind(e.Summary)
	}
	if !e.AllDay {
		return ""
	}
	return keywordKind(e.Summary)
}

// Keywords per kind in rank order, matched as whole words (or word sequences) in a lower-cased title.
var keywords = []struct {
	kind  Kind
	words []string
}{
	{KindSick, []string{"krank", "krankmeldung", "au", "sick", "sick leave", "больничный", "болею", "болезнь"}},
	{KindVacation, []string{"urlaub", "vacation", "ooo", "out of office", "day off", "отпуск", "выходной"}},
	{KindBusinessTrip, []string{"dienstreise", "geschäftsreise", "geschaeftsreise", "business trip", "kundentermin", "kundenbesuch",
		"auswärtstermin", "client visit", "командировка"}},
	{KindOffice, []string{"büro", "buero", "office", "офис"}},
	{KindHomeOffice, []string{"homeoffice", "home office", "ho", "wfh", "mobiles arbeiten", "mobile arbeit", "удалёнка", "удаленка", "из дома"}},
}

// keywordKind returns the highest-ranked kind whose keyword appears in title.
func keywordKind(title string) Kind {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) == 0 {
		return ""
	}
	text := " " + strings.Join(words, " ") + " "
	// "home office" names home office, not the office.
	officeText := strings.ReplaceAll(text, " home office ", " ")
	for _, kw := range keywords {
		t := text
		if kw.kind == KindOffice {
			t = officeText
		}
		for _, w := range kw.words {
			if strings.Contains(t, " "+w+" ") {
				return kw.kind
			}
		}
	}
	return ""
}
