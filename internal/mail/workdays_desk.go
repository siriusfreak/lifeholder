package mail

import (
	"regexp"
	"strconv"
	"time"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// Office desk bookings (§9.85): a coworking or office provider's confirmation that a shared desk
// was booked for a day — «Buchung des gemeinsamen Arbeitsbereichs bestätigt für 09-11-2026 in
// <address>», «Shared workspace booking confirmed for 7-15-2026 at <address>», «Desk booking
// confirmed for …». A member forwards them (each as an attached message) to record office days.
// The day written in the subject mixes day-first and month-first dashed dates, so it is read
// from the body first; the subject decides only when one reading is possible (a part above 12) or
// exactly one reading fits the message's own date. Nothing is guessed: no day, no signal.

var (
	deskBookingSubject = regexp.MustCompile(`(?i)(buchung (des|eines) (gemeinsamen )?(arbeitsbereichs|arbeitsplatzes|schreibtischs)|` +
		`arbeitsplatz(buchung)? (gebucht|bestätigt)|(shared )?(workspace|desk|hot ?desk) (booking|reservation) (is )?confirmed|` +
		`(booking|reservation) (of|for) (a |your )?(shared )?(workspace|desk))`)
	deskCancelled = regexp.MustCompile(`(?i)(storn|abgesagt|cancel|annul|отмен)`)
	// «für 09-11-2026», «for 7/15/2026», «am 9.11.2026»: the booked day after the preposition.
	deskSubjectDay = regexp.MustCompile(`(?i)\b(?:für|for|am|on)\s+(\d{1,2})[-./](\d{1,2})[-./](\d{4})\b`)
	// «in <address>» / «at <address>»: the rest of the subject.
	deskSubjectPlace = regexp.MustCompile(`(?i)\s(?:in|at|im|bei)\s+(.+)$`)
)

// isDeskBooking: the (inner) subject says a desk or shared workspace was booked.
func isDeskBooking(in mailInput) bool {
	return deskBookingSubject.MatchString(in.Subject)
}

// ReadDeskBooking reads an office desk booking confirmation: the booked day and the city the
// address names, if any.
func ReadDeskBooking(subject, body string, sent time.Time) (day time.Time, place string, ok bool) {
	r := readDeskBooking(mailInput{Subject: subject, Body: body, Sent: sent})
	return r.from, r.place, r.kind != ""
}

func readDeskBooking(in mailInput) workdayRead {
	if deskCancelled.MatchString(in.Subject) {
		return workdayRead{}
	}
	body := truncateRunes(in.Body, 6000)
	readings := subjectDayReadings(in.Subject)
	plausible := func(d time.Time) bool {
		return in.Sent.IsZero() || !d.Before(in.Sent.AddDate(0, -2, 0)) && !d.After(in.Sent.AddDate(0, 6, 0))
	}
	var day time.Time
	bodyDays := findDates(body, in.Sent)
	// 1. A reading of the subject's date the body also writes (in any form) is the day.
	for _, r := range readings {
		for _, d := range bodyDays {
			if d.day.Equal(r) {
				day = r
				break
			}
		}
		if !day.IsZero() {
			break
		}
	}
	// 2. A labelled date in the body («Datum: Montag, 9. November 2026»).
	if day.IsZero() {
		for _, m := range dateLabel.FindAllStringSubmatch(body, 4) {
			if ds := findDates(m[2], in.Sent); len(ds) > 0 && plausible(ds[0].day) {
				day = ds[0].day
				break
			}
		}
	}
	// 3. The subject alone: its one reading, or of two the only one in the days a confirmation is
	// sent for (from the day before the message to three months after it).
	switch {
	case !day.IsZero():
	case len(readings) == 1 && plausible(readings[0]):
		day = readings[0]
	case len(readings) == 2 && !in.Sent.IsZero():
		var fit []time.Time
		for _, r := range readings {
			if !r.Before(in.Sent.AddDate(0, 0, -1)) && !r.After(in.Sent.AddDate(0, 3, 0)) {
				fit = append(fit, r)
			}
		}
		if len(fit) == 1 {
			day = fit[0]
		}
	}
	// 4. No date in the subject: the only date the body writes near the message's date.
	if day.IsZero() && len(readings) == 0 {
		var fit []time.Time
		for _, d := range bodyDays {
			if plausible(d.day) && !containsDay(fit, d.day) {
				fit = append(fit, d.day)
			}
		}
		if len(fit) == 1 {
			day = fit[0]
		}
	}
	if day.IsZero() {
		return workdayRead{}
	}
	place := ""
	if m := deskSubjectPlace.FindStringSubmatch(in.Subject); m != nil {
		place = cityRe.FindString(m[1])
	}
	if place == "" {
		place = cityRe.FindString(body)
	}
	return workdayRead{kind: port.WorkdayOffice, from: day, to: day, place: place}
}

// subjectDayReadings returns the possible days of the subject's dashed or dotted date: one when a
// part above 12 fixes the order, two (day-first and month-first) when both are valid and differ.
func subjectDayReadings(subject string) []time.Time {
	m := deskSubjectDay.FindStringSubmatch(subject)
	if m == nil {
		return nil
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	y, _ := strconv.Atoi(m[3])
	var out []time.Time
	add := func(d, mon int) {
		if mon < 1 || mon > 12 || d < 1 || d > 31 || y < 2000 || y > 2100 {
			return
		}
		t := time.Date(y, time.Month(mon), d, 0, 0, 0, 0, time.UTC)
		if t.Day() == d && !containsDay(out, t) {
			out = append(out, t)
		}
	}
	add(a, b) // day-first (German)
	add(b, a) // month-first (US)
	return out
}

func containsDay(ds []time.Time, d time.Time) bool {
	for _, x := range ds {
		if x.Equal(d) {
			return true
		}
	}
	return false
}
