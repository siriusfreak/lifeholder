package health

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Kind is a bonus activity's kind.
type Kind string

const (
	KindDentist     Kind = "dentist"
	KindCheckup     Kind = "checkup"
	KindVaccination Kind = "vaccination"
	KindScreening   Kind = "screening"
	KindSports      Kind = "sports"
	KindCourse      Kind = "course"
	KindOther       Kind = "other"
)

// Valid reports whether k is known.
func (k Kind) Valid() bool {
	return slices.Contains([]Kind{KindDentist, KindCheckup, KindVaccination, KindScreening, KindSports, KindCourse, KindOther}, k)
}

// Entry statuses and sources.
const (
	StatusProposed  = "proposed"
	StatusConfirmed = "confirmed"
	StatusDismissed = "dismissed"
	SourceManual    = "manual"
	SourceCalendar  = "calendar"
)

// CalendarEvent is a calendar event as health sees it (server adapts calendar.Service.Events).
type CalendarEvent struct {
	// Ref identifies the event within the person's calendars (calendar and event id).
	Ref     string
	Summary string
	Day     time.Time // the (first) Berlin day
}

// keywords classify a calendar event title (German, Russian, English; lower case, umlauts folded).
var keywords = []struct {
	kind  Kind
	words []string
}{
	{KindDentist, []string{"zahnarzt", "zahnaerzt", "zahnreinigung", "prophylaxe", "pzr", "zahnkontrolle", "kieferorthop",
		"dentist", "dental", "стоматолог", "зубн", "дантист"}},
	{KindVaccination, []string{"impfung", "impfen", "auffrischung", "grippeschutz", "vaccin", "booster",
		"прививк", "вакцин"}},
	{KindScreening, []string{"krebsvorsorge", "krebsfrueherkennung", "hautkrebs", "screening", "darmspiegelung", "koloskopie",
		"mammograph", "скрининг", "маммограф", "колоноскоп"}},
	{KindCheckup, []string{"check-up", "checkup", "check up", "gesundheitscheck", "vorsorgeuntersuchung", "vorsorge",
		"чекап", "чек-ап", "диспансеризац", "профосмотр"}},
}

// classify returns the bonus kind a calendar title names, or ok false.
func classify(summary string) (Kind, bool) {
	s := fold(summary)
	for _, k := range keywords {
		for _, w := range k.words {
			if strings.Contains(s, w) {
				return k.kind, true
			}
		}
	}
	return "", false
}

// fold lower-cases and folds German umlauts (ä → ae).
func fold(s string) string {
	s = strings.ToLower(s)
	return strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(s)
}

// calendarRef is the stored key of an event: sha256 of its reference and day, so a moved recurring
// instance is a new proposal and no calendar id is stored.
func calendarRef(e CalendarEvent) string {
	sum := sha256.Sum256([]byte(e.Ref + "|" + e.Day.Format(time.DateOnly)))
	return hex.EncodeToString(sum[:])
}

// Entry is one bonus programme activity.
type Entry struct {
	ID        uuid.UUID
	Kind      Kind
	DoneOn    time.Time
	Title     string
	Source    string
	Status    string
	CreatedAt time.Time
}

// BonusYear is the hand-in and payout state of a programme year.
type BonusYear struct {
	Year         int
	SubmittedOn  *time.Time
	PayoutAmount *decimal.Decimal
	PaidOn       *time.Time
	PayoutTxIDs  []uuid.UUID
	PayoutManual bool
}

// Profile is the person's Krankenkasse settings (defaults when never saved).
type Profile struct {
	InsurerName string
	InsurerIBAN string
	// MemberNo is the Krankenversichertennummer (A123456789; optional).
	MemberNo           string
	WatchZusatz        bool
	BonusProgramme     bool
	BonusDeadlineMonth int
	BonusDeadlineDay   int
	Bonusheft          bool
	Saved              bool
}

// DefaultProfile is what a person without saved settings gets: the Zusatzbeitrag watch and the
// Bonusheft reminder on, the bonus programme off (not everyone takes part).
func DefaultProfile() Profile {
	return Profile{WatchZusatz: true, BonusDeadlineMonth: 3, BonusDeadlineDay: 31, Bonusheft: true}
}

// deadline is the year's hand-in deadline (in the following year), clamped to the month's length.
func (p Profile) deadline(year int) time.Time {
	last := monthEnd(time.Date(year+1, time.Month(p.BonusDeadlineMonth), 1, 0, 0, 0, 0, time.UTC))
	return time.Date(year+1, time.Month(p.BonusDeadlineMonth), min(p.BonusDeadlineDay, last.Day()), 0, 0, 0, 0, time.UTC)
}

// counts reports whether an entry counts as recorded (a proposal does: the calendar says it happened).
func (e Entry) counts() bool { return e.Status != StatusDismissed }

// hasDentist reports whether a dentist visit of the year is recorded.
func hasDentist(entries []Entry, year int) bool {
	return slices.ContainsFunc(entries, func(e Entry) bool {
		return e.counts() && e.Kind == KindDentist && e.DoneOn.Year() == year
	})
}

func countYear(entries []Entry, year int) int {
	n := 0
	for _, e := range entries {
		if e.counts() && e.DoneOn.Year() == year {
			n++
		}
	}
	return n
}

// bonusWords mark a credit as a bonus payout in its name or purpose.
var bonusWords = []string{"bonus", "praemie", "pramie", "gesundheitsbonus", "bonusprogramm", "bonuszahlung", "cashback",
	"vorsorgebonus", "aktivbonus"}

// genericInsurerWords never identify an insurer on their own.
var genericInsurerWords = map[string]bool{"krankenkasse": true, "krankenversicherung": true, "kasse": true,
	"gesundheitskasse": true, "ersatzkasse": true, "betriebskrankenkasse": true, "die": true, "der": true, "deutsche": true,
	"gesetzliche": true, "versicherung": true, "ag": true, "ev": true, "e": true, "v": true, "und": true, "fuer": true,
	"kv": true, "gkv": true, "bkk": true, "ikk": true, "kk": true}

func words(s string) []string {
	return strings.FieldsFunc(fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// insurerWords are the distinctive words of the insurer's name («Techniker Krankenkasse» → techniker;
// «TK» → tk; «AOK Nordost» → aok, nordost).
func insurerWords(name string) []string {
	var out []string
	for _, w := range words(name) {
		if len(w) >= 2 && !genericInsurerWords[w] {
			out = append(out, w)
		}
	}
	return out
}

func normIBAN(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

// fromInsurer reports whether a booking comes from the person's insurer: its IBAN, or a distinctive
// word of the insurer's name as a whole word of the counterparty name.
func fromInsurer(b finport.Booking, p Profile) bool {
	if iban := normIBAN(p.InsurerIBAN); iban != "" && normIBAN(b.CounterpartyIBAN) == iban {
		return true
	}
	iw := insurerWords(p.InsurerName)
	if len(iw) == 0 {
		return false
	}
	name := words(b.Name)
	return slices.ContainsFunc(iw, func(w string) bool { return slices.Contains(name, w) })
}

func bonusWorded(b finport.Booking) bool {
	s := fold(b.Name + " " + b.Purpose)
	return slices.ContainsFunc(bonusWords, func(w string) bool { return strings.Contains(s, w) })
}

// payoutLimit: no bonus programme pays more per person and year.
var payoutLimit = decimal.NewFromInt(1000)

// insured identifies the person in bookings: their own (not household) accounts are theirs; a booking
// on a joint account counts only when its purpose or name carries their Krankenversichertennummer or
// given name — both spouses may be with the same insurer, and the account owner is not the insured.
type insured struct {
	userID    uuid.UUID
	memberNo  string
	givenName string
}

func (in insured) owns(b finport.Booking) bool {
	if !b.Shared {
		return b.OwnerID == in.userID
	}
	if in.memberNo != "" && strings.Contains(compact(b.Purpose+" "+b.Name), in.memberNo) {
		return true
	}
	return in.givenName != "" && slices.Contains(words(b.Name+" "+b.Purpose), in.givenName)
}

// compact upper-cases s and drops everything but letters and digits.
func compact(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, s)
}

// matchPayout finds the year's bonus payout among the person's bookings: EUR credits of at most
// 1 000 € from the insurer (IBAN or name) booked from 1 January to 31 December of the following year —
// the year the booklet is handed in — whose name or purpose names a bonus. Several such credits (a
// programme paying per activity) add up. A credit that names no bonus is never taken: insurers also
// refund Zahnreinigung, Osteopathie or travel vaccinations, and those are not the bonus (the person
// can enter an unlabelled payout by hand).
func matchPayout(bookings []finport.Booking, p Profile, in insured, year int) []finport.Booking {
	from := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(year+1, 12, 31, 0, 0, 0, 0, time.UTC)
	var out []finport.Booking
	for _, b := range bookings {
		day := time.Date(b.BookingDate.Year(), b.BookingDate.Month(), b.BookingDate.Day(), 0, 0, 0, 0, time.UTC)
		if b.IsTransfer || b.Currency != "" && b.Currency != "EUR" || !b.Amount.IsPositive() ||
			b.Amount.GreaterThan(payoutLimit) || day.Before(from) || day.After(to) || !fromInsurer(b, p) ||
			!bonusWorded(b) || !in.owns(b) {
			continue
		}
		out = append(out, b)
	}
	return out
}

// bonusSubmitTask is the February to-do to hand in the previous year's booklet.
func bonusSubmitText(p Profile, year, entries int, locale string) (title, notes string) {
	insurer := strings.TrimSpace(p.InsurerName)
	if locale != "ru" {
		title = fmt.Sprintf("Hand in the %d bonus programme", year)
		if insurer != "" {
			title += " (" + insurer + ")"
		}
		notes = fmt.Sprintf("%d activities are recorded for %d. Most insurers take the booklet or the app upload until %s; the payout is matched from your bookings once it arrives.",
			entries, year, dayLabel(p.deadline(year), locale))
		return title, notes
	}
	title = fmt.Sprintf("Сдать бонусную программу за %d", year)
	if insurer != "" {
		title += " (" + insurer + ")"
	}
	notes = fmt.Sprintf("За %d записано мероприятий: %d. Обычно касса принимает буклет или загрузку в приложении до %s; выплата найдётся в выписках, когда придёт.",
		year, entries, dayLabel(p.deadline(year), locale))
	return title, notes
}

func bonusheftText(year int, locale string) (title, notes string) {
	if locale != "ru" {
		return fmt.Sprintf("Dental check-up for the Bonusheft (%d)", year),
			"No dentist visit is recorded this year. One check-up per calendar year keeps the Bonusheft chain: after 5 years without gaps the insurer pays 70 % of the Regelversorgung for dentures, after 10 years 75 % (instead of 60 %). Have it stamped (or in the e-Bonusheft)."
	}
	return fmt.Sprintf("Контроль у стоматолога для Bonusheft (%d)", year),
		"В этом году визит к стоматологу не записан. Одна проверка за календарный год сохраняет непрерывность Bonusheft: после 5 лет без пропусков касса платит 70 % Regelversorgung на протезирование, после 10 лет — 75 % (вместо 60 %). Не забудьте отметку (или e-Bonusheft)."
}
