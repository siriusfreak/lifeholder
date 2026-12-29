package mail

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The workday scan's candidate query before X8b (wave 6, 2c7988ce), kept here verbatim to check
// that the signals preselect the same mails and inner messages on the database (WorkdayScanVersion
// stays 1, so nothing is rescanned and a mail missed now would never be read).
const workdayCandidatesWave6 = `SELECT * FROM (
	SELECT e.id, ''::text AS part, e.from_addr, e.subject, left(e.body_text, $6) AS body, e.internal_at AS at FROM emails e
		WHERE e.owner_id = lh_user_id() AND e.internal_at >= $1
		  AND (e.kind IS NULL OR e.kind NOT IN ('offer', 'discount', 'newsletter') OR e.subject ~* $5)
		  AND NOT EXISTS (SELECT 1 FROM mail_workday_signals w WHERE w.email_id = e.id AND w.part = '' AND w.version >= $2)
		  AND (e.from_addr ~* $3 OR e.subject ~* $4 OR (e.subject ~* $5 AND (e.body_text ~* $3 OR e.body_text ~* $4)))
	UNION ALL
	SELECT p.email_id, p.path, p.from_addr, p.subject, left(p.body_text, $6), coalesce(p.sent_at, e.internal_at) FROM email_parts p
		JOIN emails e ON e.id = p.email_id
		WHERE p.owner_id = lh_user_id() AND coalesce(p.sent_at, e.internal_at) >= $1
		  AND NOT EXISTS (SELECT 1 FROM mail_workday_signals w WHERE w.email_id = p.email_id AND w.part = p.path AND w.version >= $2)
		  AND (p.from_addr ~* $3 OR p.subject ~* $4 OR p.body_text ~* $4)
	) c ORDER BY at, id, part LIMIT $7`

// The wave-6 pre-filter's patterns (workdaySenders, workdaySubjects before X8b).
const (
	wave6Senders = `(lufthansa|klm\.|airfrance|eurowings|easyjet|ryanair|condor\.|transavia|` +
		`austrian\.|swiss\.com|brusselsairlines|sas\.|bahn\.de|deutschebahn|nsinternational|ns\.nl|eurostar|flixbus|trainline|omio\.|` +
		`booking\.com|airbnb|expedia|hotels\.com|marriott|hilton|accor|ihg\.|motel-one|citizenm|nh-hotels|hyatt|radisson|premierinn|` +
		`meininger|ibis\.|navan\.|tripactions|concur|egencia|bcdtravel|amexgbt|travelperk|hrs\.|lodgify|holidayinn)`
	wave6Subjects = `(desk|booking confirm|buchungsbest|reservierungsbest|reservation confirm|your (trip|booking|reservation|` +
		`itinerary|flight|stay|journey)|ihre (reise|buchung|reservierung|flug|fahrkarte)|deine (reise|buchung|reservierung)|e-?ticket|` +
		`itinerar|reiseplan|reisebest|dienstreise|business trip|boarding pass|bordkarte|time off|time-off|abwesenheit|urlaubsantrag|` +
		`leave request|holiday request|vacation|krankmeldung|checked in|eingecheckt|day pass|arbeitsbereich|workspace|` +
		`reiseübersicht|reisekostenabrechnung|travel expense|expense report)`
)

// An owner-shaped mailbox (two members, the rules of the owner's private build: the overlay's
// coworking rule in its Senders/Subjects shorthand, here with a stand-in provider, and HiBob's
// notices as a sender-only time-off signal, both copied as literals) gives the same candidates
// with the wave-6 query and with the signals.
func TestWorkdayCandidatesSameAsWave6(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	at := time.Date(2025, 5, 1, 9, 0, 0, 0, time.UTC)
	type mailSpec struct {
		from, subject, body string
		kind                string // "" = NULL
		parts               [][3]string
	}
	mails := []mailSpec{
		{from: "noreply@lufthansa.com", subject: "Ihre Buchungsbestätigung", body: "Flug LH 123"},
		{from: "Noreply@Mail.Bahn.de", subject: "Ihre Fahrkarte", body: "ICE"},
		{from: "news@lufthansa.com", subject: "Miles & More Angebote", body: "Sale", kind: "newsletter"},
		{from: "news@shop.example", subject: "Spring sale", body: "Your booking confirmed?", kind: "offer"},
		{from: "news@shop.example", subject: "Fwd: something", body: "from booking.com", kind: "offer"},
		{from: "me@example.org", subject: "Fwd: Your trip to Copenhagen", body: "From: trips@travel.example\nFlight"},
		{from: "me@example.org", subject: "WG: Termin", body: "From: noreply@lufthansa.com\nBoarding"},
		{from: "me@example.org", subject: "Fwd: lunch", body: "nothing here"},
		{from: "me@example.org", subject: "[ext] FW: Abwesenheit", body: "x"},
		{from: "me@example.org", subject: "Пересл: бронь", body: "booking.com"},
		{from: "noreply@office.example", subject: "You're checked in!", body: "Welcome"},
		{from: "noreply@office.example", subject: "Desk reserved for Tuesday", body: "Desk 4"},
		{from: "hello@spacehub.example", subject: "Your day pass", body: "Spacehub Main Street"},
		{from: "hello@spacehub.example", subject: "Invoice", body: "Amount"},
		{from: "friend@example.org", subject: "Meet at Spacehub?", body: "see you"},
		{from: "friend@example.org", subject: "Fwd: hi", body: "sent from spacehub.example"},
		{from: "notifications@hibob.com", subject: "Your request was approved", body: "Time off 5 May"},
		{from: "notifications@app.hibob.io", subject: "Reminder", body: "x"},
		{from: "hr@company.example", subject: "Urlaubsantrag genehmigt", body: "x"},
		{from: "hr@company.example", subject: "Vacation policy", body: "x", kind: "newsletter"},
		{from: "ap@company.example", subject: "Reisekostenabrechnung 04/2025", body: "x"},
		{from: "bank@sparkasse.example", subject: "Kontoauszug", body: "Ihr Kontoauszug"},
		{from: "", subject: "", body: ""},
		{from: "me@example.org", subject: "Scans", body: "see attached", parts: [][3]string{
			{"noreply@lufthansa.com", "Booking", "x"},
			{"someone@example.org", "Hello", "your booking is confirmed"},
			{"someone@example.org", "Hello", "nothing"},
			{"hello@spacehub.example", "Check-in", "x"},
			{"x@example.org", "Re: spacehub", "x"},
			{"notifications@hibob.com", "Approved", "x"},
			{"", "", ""},
		}},
	}
	add := func(s scope.Scope, m mailSpec) {
		t.Helper()
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			id, err := seedEmail(ctx, tx, s, scope.Private)
			if err != nil {
				return err
			}
			var kind *string
			if m.kind != "" {
				kind = &m.kind
			}
			if _, err := tx.Exec(ctx, `UPDATE emails SET from_addr = $2, subject = $3, body_text = $4,
				internal_at = $5, kind = $6 WHERE id = $1`, id, m.from, m.subject, m.body, at, kind); err != nil {
				return err
			}
			for i, p := range m.parts {
				if _, err := tx.Exec(ctx, `INSERT INTO email_parts (owner_id, household_id, visibility, email_id, path, format, from_addr,
					subject, body_text) VALUES ($1, $2, 'private', $3, $4, 'eml', $5, $6, $7)`,
					s.UserID, s.HouseholdID, id, fmt.Sprint(i), p[0], p[1], p[2]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range mails {
		add(h.A, m)
		add(h.B, m)
	}

	office := WorkdayRule{Name: "coworking", Senders: `spacehub\.example`, Subjects: `spacehub`}
	hibob := WorkdayRule{Name: "hibob", Signals: []port.Signal{{Purpose: port.SignalWorkdayTimeOff, Key: "hibob.notices",
		Sender: `hibob\.com|hibob\.io`}}}
	sc := &WorkdayScanner{rules: []WorkdayRule{office, hibob}}
	since := at.AddDate(-1, 0, 0)
	const limit = 1000
	for _, s := range []scope.Scope{h.A, h.B} {
		var old, now []string
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			// Wave 6: rules joined the patterns as «|(<pattern>)», hibob's as its Senders.
			senders := wave6Senders + `|(spacehub\.example)|(hibob\.com|hibob\.io)`
			subjects := wave6Subjects + `|(spacehub)`
			var err error
			if old, err = candidateKeys(ctx, tx, workdayCandidatesWave6, since, WorkdayScanVersion, senders, subjects,
				workdayForward, workdayScanBody, limit); err != nil {
				return err
			}
			a := argsOf(sc.signalsFor(ctx, s))
			now, err = candidateKeys(ctx, tx, workdayCandidates, since, WorkdayScanVersion, a.sender, a.verified, a.subject, a.body,
				workdayForward, workdayScanBody, limit)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(old) == 0 || !slices.Equal(old, now) {
			t.Errorf("candidates differ:\n wave 6 %q\n now    %q", old, now)
		}
	}
}

// candidateKeys runs a candidate query and returns «from|subject|part» of each row, in order.
func candidateKeys(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id uuid.UUID
		var part string
		var from, subject, body *string
		var at time.Time
		if err := rows.Scan(&id, &part, &from, &subject, &body, &at); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s", id, part, deref(from), deref(subject)))
	}
	return out, rows.Err()
}
