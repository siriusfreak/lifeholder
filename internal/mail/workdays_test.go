package mail

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// Forwarded messages are dated and attributed by their header block, in every client format.
func TestUnwrapForwardOriginalDate(t *testing.T) {
	tests := []struct {
		name, subject, body string
		from                string
		date                time.Time
		bodyHas             string
	}{
		{"gmail en", "Fwd: Your booking is confirmed",
			"FYI\n\n---------- Forwarded message ---------\nFrom: Office <noreply@office.example>\nDate: Wed, Mar 5, 2025 at 9:12 AM\n" +
				"Subject: Your booking is confirmed\nTo: <someone@example.org>\n\nDesk booked for Thursday.",
			"noreply@office.example", day(2025, 3, 5), "Desk booked"},
		{"gmail de", "WG: Buchung",
			"---------- Weitergeleitete Nachricht ---------\nVon: Office <hello@office.example>\nDate: Mi., 5. März 2025 um 09:12 Uhr\n" +
				"Subject: Buchung bestätigt\nTo: <someone@example.org>\n\nText",
			"hello@office.example", day(2025, 3, 5), "Text"},
		{"apple", "Fwd: Itinerary",
			"Begin forwarded message:\n\nFrom: Travel <trips@travel.example>\nSubject: Itinerary\nDate: 14 January 2025 at 18:01:22 CET\n" +
				"To: someone@example.org\n\nFlight to Copenhagen",
			"trips@travel.example", day(2025, 1, 14), "Copenhagen"},
		{"outlook de without marker", "WG: Reiseplan",
			"Hallo\n\nVon: Reisestelle <reise@corp.example>\nGesendet: Dienstag, 4. Februar 2025 10:00\nAn: x@example.org\n" +
				"Betreff: Reiseplan Kopenhagen\n\nHotel 10.02.2025 - 12.02.2025",
			"reise@corp.example", day(2025, 2, 4), "Hotel"},
		{"russian gmail", "Fwd: бронь",
			"---------- Пересылаемое сообщение ---------\nОт: Booking <noreply@booking.com>\nDate: вт, 4 мар. 2025 г. в 10:00\n" +
				"Subject: Бронирование\nTo: x@example.org\n\nтекст",
			"noreply@booking.com", day(2025, 3, 4), "текст"},
	}
	for _, tc := range tests {
		f, ok := unwrapForward(tc.subject, tc.body)
		if !ok {
			t.Errorf("%s: not a forward", tc.name)
			continue
		}
		if f.FromAddr != tc.from || !f.Date.Equal(tc.date) || !strings.Contains(f.Body, tc.bodyHas) {
			t.Errorf("%s: from %q date %v body %q", tc.name, f.FromAddr, f.Date, f.Body)
		}
	}
	if _, ok := unwrapForward("Your booking", "Date: 5 March 2025\nFrom: nobody"); ok {
		t.Error("an ordinary mail is not a forward")
	}
}

func TestFindDates(t *testing.T) {
	ref := day(2025, 12, 20)
	got := findDates("Desk for Monday, 5 January (09:00) — booked 2025-12-19; also 3.2.2026 and March 7, 2026", ref)
	want := []time.Time{day(2026, 1, 5), day(2025, 12, 19), day(2026, 2, 3), day(2026, 3, 7)}
	if len(got) != len(want) {
		t.Fatalf("dates = %v", got)
	}
	for i := range want {
		if !got[i].day.Equal(want[i]) {
			t.Errorf("date %d = %v, want %v", i, got[i].day, want[i])
		}
	}
}

func TestTripSignal(t *testing.T) {
	sent := day(2025, 1, 10)
	s := func(v string) *string { return &v }
	a := tripAnswer{IsTrip: true, Purpose: "unknown", City: s("Copenhagen"), Country: s("DK"), StartDate: s("2025-02-10"),
		EndDate: s("2025-02-12")}
	if r := tripSignal(a, true, sent); r.kind != port.WorkdayBusinessTrip || !r.from.Equal(day(2025, 2, 10)) ||
		!r.to.Equal(day(2025, 2, 12)) || r.place != "Copenhagen" || r.country != "DK" {
		t.Errorf("forwarded unknown purpose = %+v", r)
	}
	if r := tripSignal(a, false, sent); r.kind != "" {
		t.Errorf("own unknown-purpose booking counted: %+v", r)
	}
	if r := tripSignal(tripAnswer{IsTrip: true, Purpose: "business", Country: s("nl"), StartDate: s("2025-02-10")}, false, sent); r.country != "" {
		t.Errorf("invalid country kept: %+v", r)
	}
	a.Purpose = "business"
	if r := tripSignal(a, false, sent); r.kind != port.WorkdayBusinessTrip {
		t.Errorf("business = %+v", r)
	}
	a.Purpose = "private"
	if r := tripSignal(a, true, sent); r.kind != "" {
		t.Errorf("private trip counted: %+v", r)
	}
	a.Purpose, a.Cancelled = "business", true
	if r := tripSignal(a, true, sent); r.kind != "" {
		t.Errorf("cancelled counted: %+v", r)
	}
}

type recordingListener struct{ calls []scope.Scope }

func (l *recordingListener) WorkdaySignalsChanged(_ context.Context, _ pgx.Tx, s scope.Scope) error {
	l.calls = append(l.calls, s)
	return nil
}

// officeRule is a provider rule as an overlay registers one: the example coworking operator's
// bookings and check-ins, dated by the labelled date or else by the mail.
func officeRule() WorkdayRule {
	return WorkdayRule{Name: "office_example", Senders: `office\.example`, Subjects: `office example`,
		Match: func(m WorkdayMail) bool { return m.FromProvider("office.example") },
		Read: func(m WorkdayMail) WorkdayRead {
			if strings.Contains(strings.ToLower(m.Subject), "invoice") {
				return WorkdayRead{}
			}
			d := m.Sent
			for _, l := range LabelledDates(m.Subject + "\n" + m.BodyStart(4000)) {
				if ds := m.Dates(l); len(ds) > 0 {
					d = ds[0]
					break
				}
			}
			return WorkdayRead{Kind: port.WorkdayOffice, From: d, To: d, Place: KnownCity(m.BodyStart(4000))}
		}}
}

// The scan reads the owner's mail once (forwards by their original date), a registered provider
// rule reads its provider's mail, only travel mail goes to the model, and the signals are the
// owner's alone.
func TestWorkdayScanOwnMailOnly(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	add := func(s scope.Scope, from, subject, body string, at time.Time) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			if id, err = seedEmail(ctx, tx, s, scope.Private); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE emails SET from_addr = $2, subject = $3, body_text = $4, internal_at = $5 WHERE id = $1`,
				id, from, subject, body, at)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := time.Date(2025, 6, 1, 10, 0, 0, 0, time.UTC)
	fwdAt := time.Date(2025, 5, 30, 10, 0, 0, 0, time.UTC) // forwarded long after the fact
	office := add(h.A, "me@example.org", "Fwd: Your booking is confirmed",
		"---------- Forwarded message ---------\nFrom: Office <noreply@office.example>\nDate: Mon, Mar 3, 2025 at 8:00 AM\n"+
			"Subject: Your booking is confirmed\nTo: <me@example.org>\n\nYour desk is booked.\nDate: Tuesday, 4 March 2025", fwdAt)
	trip := add(h.A, "me@example.org", "Fwd: Your trip to Copenhagen",
		"---------- Forwarded message ---------\nFrom: Travel <trips@travel.example>\nDate: Fri, Jan 10, 2025 at 8:00 AM\n"+
			"Subject: Your trip to Copenhagen\nTo: <me@example.org>\n\nFlight BER-CPH 10.02.2025, return 12.02.2025", fwdAt)
	add(h.A, "news@shop.example", "Spring sale", "nothing", fwdAt)
	spouse := add(h.B, "noreply@office.example", "You're checked in!", "Welcome to the office", fwdAt)

	ext := &fakeExtractor{answer: `{"is_trip":true,"cancelled":false,"purpose":"unknown","city":"Copenhagen","country":"DK",` +
		`"start_date":"2025-02-10","end_date":"2025-02-12"}`}
	l := &recordingListener{}
	sc := &WorkdayScanner{db: d, extractor: ext, rules: []WorkdayRule{officeRule()}, loc: time.UTC, now: func() time.Time { return now },
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)), listener: func() WorkdayListener { return l }}
	if n, more, err := sc.Scan(ctx, h.A); err != nil || n != 2 || more {
		t.Fatalf("scan = %d %v %v", n, more, err)
	}
	if len(ext.reqs) != 1 || ext.reqs[0].Task != WorkdayTripTask || strings.Contains(ext.reqs[0].Text, "me@example.org") {
		t.Fatalf("LLM calls = %+v", ext.reqs)
	}
	if len(l.calls) != 1 || l.calls[0] != h.A {
		t.Errorf("listener = %v", l.calls)
	}
	// Idempotent: nothing left to read, no second model call.
	if n, _, err := sc.Scan(ctx, h.A); err != nil || n != 0 || len(ext.reqs) != 1 {
		t.Fatalf("rescan = %d %v (%d calls)", n, err, len(ext.reqs))
	}
	r := WorkdayReader{db: d}
	sigs, err := r.WorkdaySignals(ctx, h.A, day(2025, 1, 1), day(2026, 1, 1))
	if err != nil || len(sigs) != 2 {
		t.Fatalf("signals = %+v %v", sigs, err)
	}
	byEmail := map[uuid.UUID]port.WorkdaySignal{}
	for _, s := range sigs {
		byEmail[s.EmailID] = s
	}
	if w := byEmail[office]; w.Kind != port.WorkdayOffice || !w.From.Equal(day(2025, 3, 4)) || !w.Forwarded || w.Provider != "office.example" ||
		w.Method != "rule" {
		t.Errorf("office = %+v", w)
	}
	if tr := byEmail[trip]; tr.Kind != port.WorkdayBusinessTrip || !tr.From.Equal(day(2025, 2, 10)) || !tr.To.Equal(day(2025, 2, 12)) ||
		tr.Place != "Copenhagen" || tr.Country != "DK" || tr.Method != "llm" || !tr.At.Equal(day(2025, 1, 10)) {
		t.Errorf("trip = %+v", tr)
	}
	// The spouse's scan and reader never see the owner's rows, and the owner never sees theirs.
	if _, _, err := sc.Scan(ctx, h.B); err != nil {
		t.Fatal(err)
	}
	bs, err := r.WorkdaySignals(ctx, h.B, day(2025, 1, 1), day(2026, 1, 1))
	if err != nil || len(bs) != 1 || bs[0].EmailID != spouse {
		t.Fatalf("spouse signals = %+v %v", bs, err)
	}
	as, _ := r.WorkdaySignals(ctx, h.A, day(2025, 1, 1), day(2026, 1, 1))
	for _, s := range as {
		if s.EmailID == spouse {
			t.Error("the owner sees the spouse's signal")
		}
	}
	var n int
	if err := d.InScope(ctx, h.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM mail_workday_signals WHERE email_id = ANY($1)`, []uuid.UUID{office, trip}).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("spouse reads %d of the owner's rows (%v)", n, err)
	}
}

// Rules join the candidate pre-filter, are asked after the built-in desk bookings and before the HR
// notices, in order, and a rule's «nothing» is nothing.
func TestWorkdayRules(t *testing.T) {
	other := WorkdayRule{Name: "second", Senders: `second\.example`,
		Match: func(m WorkdayMail) bool { return m.FromProvider("example") },
		Read:  func(WorkdayMail) WorkdayRead { return WorkdayRead{Kind: port.WorkdayOffice} }}
	w := &WorkdayScanner{rules: []WorkdayRule{officeRule(), other}}
	// The rules' shorthand joins the built-in signals as office signals, in the rules' order.
	sigs := w.signalsFor(context.Background(), scope.Scope{})
	n := len(workdaySignals)
	if len(sigs) != n+3 || sigs[n] != (port.Signal{Purpose: port.SignalWorkdayOffice, Key: "office_example.senders", Sender: `office\.example`}) ||
		sigs[n+1] != (port.Signal{Purpose: port.SignalWorkdayOffice, Key: "office_example.subjects", Subject: `office example`}) ||
		sigs[n+2].Key != "second.senders" {
		t.Errorf("signals = %+v", sigs[n:])
	}
	if s := (&WorkdayScanner{}).signalsFor(context.Background(), scope.Scope{}); len(s) != n {
		t.Errorf("without rules = %+v", s)
	}
	for _, sig := range workdaySignals {
		if strings.Contains(sig.Sender+sig.Subject, "office") {
			t.Errorf("a built-in signal names the example provider: %+v", sig)
		}
	}
	sent := day(2025, 3, 3)
	in := effectiveMail("noreply@office.example", "Your booking is confirmed",
		"Your desk in Berlin is booked.\nDate: Thursday, 6 March 2025", sent, sent)
	r := w.ruleFor(in)
	if r == nil || r.rule.Name != "office_example" {
		t.Fatalf("rule = %+v", r)
	}
	if got := r.read(); got.kind != port.WorkdayOffice || !got.from.Equal(day(2025, 3, 6)) || !got.to.Equal(got.from) ||
		got.place != "Berlin" {
		t.Errorf("read = %+v", got)
	}
	if got := w.ruleFor(effectiveMail("billing@office.example", "Your invoice", "", sent, sent)).read(); got.kind != "" {
		t.Errorf("invoice = %+v", got)
	}
	// A second rule claims what the first does not.
	if r := w.ruleFor(effectiveMail("hi@example.com", "Checked in", "", sent, sent)); r == nil || r.rule.Name != "second" {
		t.Errorf("second rule = %+v", r)
	}
	if r := w.ruleFor(effectiveMail("noreply@hibob.com", "Your Holiday request has been approved", "", sent, sent)); r != nil {
		t.Errorf("an HR notice went to %s", r.rule.Name)
	}
	if r := (&WorkdayScanner{}).ruleFor(in); r != nil {
		t.Errorf("no rules, but %+v", r)
	}
}

// The built-in signals are the scan's pre-filter before X8b, split by purpose: the same sender
// pattern and the same subject words, so the same mails are candidates (WorkdayScanVersion stays).
func TestWorkdaySignalsAreTheOldPrefilter(t *testing.T) {
	const oldSenders = `(lufthansa|klm\.|airfrance|eurowings|easyjet|ryanair|condor\.|transavia|` +
		`austrian\.|swiss\.com|brusselsairlines|sas\.|bahn\.de|deutschebahn|nsinternational|ns\.nl|eurostar|flixbus|trainline|omio\.|` +
		`booking\.com|airbnb|expedia|hotels\.com|marriott|hilton|accor|ihg\.|motel-one|citizenm|nh-hotels|hyatt|radisson|premierinn|` +
		`meininger|ibis\.|navan\.|tripactions|concur|egencia|bcdtravel|amexgbt|travelperk|hrs\.|lodgify|holidayinn)`
	const oldSubjects = `(desk|booking confirm|buchungsbest|reservierungsbest|reservation confirm|your (trip|booking|reservation|` +
		`itinerary|flight|stay|journey)|ihre (reise|buchung|reservierung|flug|fahrkarte)|deine (reise|buchung|reservierung)|e-?ticket|` +
		`itinerar|reiseplan|reisebest|dienstreise|business trip|boarding pass|bordkarte|time off|time-off|abwesenheit|urlaubsantrag|` +
		`leave request|holiday request|vacation|krankmeldung|checked in|eingecheckt|day pass|arbeitsbereich|workspace|` +
		`reiseübersicht|reisekostenabrechnung|travel expense|expense report)`
	if err := port.CheckSignals(workdaySignals); err != nil {
		t.Fatal(err)
	}
	var senders []string
	var subjects []string
	for _, sig := range workdaySignals {
		if !sig.Purpose.Workday() || sig.Body != "" || sig.VerifiedSender || (sig.Sender == "") == (sig.Subject == "") {
			t.Errorf("signal %s is not a plain sender or subject signal", sig.Key)
		}
		if sig.Sender != "" {
			senders = append(senders, sig.Sender)
		}
		if sig.Subject != "" {
			subjects = append(subjects, alternatives(sig.Subject)...)
		}
	}
	if len(senders) != 1 || senders[0] != oldSenders {
		t.Errorf("senders = %q", senders)
	}
	old := alternatives(oldSubjects)
	slices.Sort(old)
	slices.Sort(subjects)
	if !slices.Equal(old, subjects) {
		t.Errorf("subject words differ:\n old %q\n new %q", old, subjects)
	}
	// The trip reader claims the same providers' mail as before.
	travel := travelSenders(workdaySignals)
	for addr, want := range map[string]bool{"noreply@lufthansa.com": true, "info@mail.bahn.de": true, "a@office.example": false} {
		if got := tripCandidate(mailInput{FromAddr: addr, Subject: "Hello"}, travel); got != want {
			t.Errorf("trip candidate %s = %v", addr, got)
		}
	}
	if travelSenders(nil) != nil || tripCandidate(mailInput{FromAddr: "noreply@lufthansa.com"}, nil) {
		t.Error("a travel sender without a trip signal")
	}
}

// alternatives splits a pattern «(a|b (c|d)|e)» into its top-level alternatives.
func alternatives(p string) []string {
	p = strings.TrimSuffix(strings.TrimPrefix(p, "("), ")")
	var out []string
	depth, start := 0, 0
	for i, r := range p {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case '|':
			if depth == 0 {
				out = append(out, p[start:i])
				start = i + 1
			}
		}
	}
	return append(out, p[start:])
}

// The scan's signals are the built-in ones, the rules' and the household pack's, of the workday
// purposes only; a signal port.CheckSignals refuses is left out.
func TestWorkdaySignalsFor(t *testing.T) {
	rule := WorkdayRule{Name: "hr", Signals: []port.Signal{
		{Purpose: port.SignalWorkdayTimeOff, Key: "hr.notices", Sender: `hr\.example`, Subject: `approved`},
		{Purpose: port.SignalDunning, Key: "hr.dunning", Subject: `mahnung`},
		{Purpose: port.SignalWorkdayTimeOff, Key: "hr.empty"},
		{Purpose: port.SignalWorkdayTimeOff, Key: "hr.broken", Subject: `(x`},
	}}
	w := &WorkdayScanner{rules: []WorkdayRule{rule}, signals: fixedSignals(
		port.Signal{Purpose: port.SignalWorkdayTrip, Key: "pack.travel", Sender: `travel\.example`},
		port.Signal{Purpose: port.SignalDunning, Key: "pack.dunning", Subject: `inkasso`},
	), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var keys []string
	for _, sig := range w.signalsFor(context.Background(), scope.Scope{})[len(workdaySignals):] {
		keys = append(keys, sig.Key)
	}
	if !slices.Equal(keys, []string{"hr.notices", "pack.travel"}) {
		t.Errorf("signals = %q", keys)
	}
	travel := travelSenders(w.signalsFor(context.Background(), scope.Scope{}))
	if !tripCandidate(mailInput{FromAddr: "bookings@travel.example", Subject: "Confirmation 4711"}, travel) {
		t.Error("the pack's travel provider is not read as travel")
	}
	// A sender-only signal is a workday purpose's privilege.
	if err := port.CheckSignals([]port.Signal{{Purpose: port.SignalDunning, Key: "d", Sender: `x\.example`}}); err == nil {
		t.Error("a sender-only dunning signal passed")
	}
	if err := port.CheckSignals([]port.Signal{{Purpose: port.SignalWorkdayOffice, Key: "o", Sender: `x\.example`}}); err != nil {
		t.Error(err)
	}
}

// Contributed signals preselect mail in the database as the built-in ones do: a pack's travel
// provider goes to the extraction, a rule's signal needs its sender and its subject, and a signal
// requiring a verified sender skips a mail without DMARC.
func TestWorkdayScanContributedSignals(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	add := func(from, subject string, verified bool) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
			var err error
			if id, err = seedEmail(ctx, tx, h.A, scope.Private); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE emails SET from_addr = $2, subject = $3, body_text = 'Hello', internal_at = $4,
				sender_verified = $5 WHERE id = $1`, id, from, subject, day(2025, 5, 1), verified)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	travel := add("bookings@travel.example", "Confirmation 4711", false)
	add("bookings@elsewhere.example", "Confirmation 4711", false)
	approved := add("noreply@hr.example", "Approved: 5 May 2025", false)
	add("noreply@hr.example", "Our newsletter", false)
	add("noreply@verified.example", "Day 5 May 2025", false)
	verified := add("noreply@verified.example", "Day 6 May 2025", true)
	// A forward whose own sender passed DMARC says nothing about the sender it names: the signal
	// that requires a verified sender does not preselect it through its text (final review of 7a).
	fwd := add("me@home.example", "Fwd: a note", true)
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE emails SET body_text = $2 WHERE id = $1`, fwd,
			"---------- Forwarded message ---------\nFrom: Office <noreply@verified.example>\n"+
				"Date: Thu, May 8, 2025 at 9:00 AM\nSubject: Day 8 May 2025\n\nHello")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	read := func(m WorkdayMail) WorkdayRead {
		ds := m.Dates(m.Subject)
		if len(ds) == 0 {
			return WorkdayRead{}
		}
		return WorkdayRead{Kind: port.WorkdayOffice, From: ds[0], To: ds[0]}
	}
	rules := []WorkdayRule{
		{Name: "hr", Signals: []port.Signal{{Purpose: port.SignalWorkdayTimeOff, Key: "hr", Sender: `hr\.example`, Subject: `approved`}},
			Match: func(m WorkdayMail) bool { return m.FromProvider("hr.example") }, Read: read},
		{Name: "verified", Signals: []port.Signal{{Purpose: port.SignalWorkdayOffice, Key: "verified", Sender: `verified\.example`,
			VerifiedSender: true, Subject: `day`}},
			Match: func(m WorkdayMail) bool { return m.FromProvider("verified.example") }, Read: read},
	}
	ext := &fakeExtractor{answer: `{"is_trip":true,"cancelled":false,"purpose":"business","city":"Copenhagen","country":"DK",` +
		`"start_date":"2025-05-10","end_date":"2025-05-12","expense_statement":false,"reimbursed_amount":null,"currency":null}`}
	sc := &WorkdayScanner{db: d, extractor: ext, rules: rules, loc: time.UTC, now: func() time.Time { return day(2025, 6, 1) },
		signals: fixedSignals(port.Signal{Purpose: port.SignalWorkdayTrip, Key: "pack.travel", Sender: `travel\.example`}),
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil))}
	if n, _, err := sc.Scan(ctx, h.A); err != nil || n != 3 {
		t.Fatalf("scan = %d %v", n, err)
	}
	if len(ext.reqs) != 1 {
		t.Fatalf("LLM calls = %d", len(ext.reqs))
	}
	sigs, err := WorkdayReader{db: d}.WorkdaySignals(ctx, h.A, day(2025, 1, 1), day(2026, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]string{}
	for _, s := range sigs {
		got[s.EmailID] = s.Kind + " " + s.From.Format(time.DateOnly)
	}
	want := map[uuid.UUID]string{travel: "business_trip 2025-05-10", approved: "office 2025-05-05", verified: "office 2025-05-06"}
	if len(got) != len(want) {
		t.Errorf("signals = %v", got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("signal of %s = %q, want %q", id, got[id], w)
		}
	}
}
