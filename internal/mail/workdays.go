package mail

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Workday evidence from the owner's own mail (ARCHITECTURE.md §9.73). The scan reads mails whose
// (original) sender or subject looks like an office desk booking, a provider's mail a workday rule
// reads (a coworking operator's bookings, an HR system's time-off notices: the hibob plugin's rule
// since R2 wave 6, X8) or a travel booking, also forwarded ones (dated by the forwarded header
// block). Desk bookings and the rules' providers are read deterministically; travel bookings, whose
// dates and destination have no common layout, go to the mail_workday_trip extraction. One row per scanned mail (kind 'none' when it says nothing),
// so each mail is read once per WorkdayScanVersion. Only kind, days, destination and the sender's
// domain are kept.

// WorkdayScanVersion is the scan's version; raising it rescans every candidate mail.
const WorkdayScanVersion = 1

// WorkdayTripTask names the travel extraction (logs, §9.62 redaction: every class masked). v2 adds
// the employer's travel expense statement and its reimbursed amount (§9.85).
const WorkdayTripTask = "mail_workday_trip.v2"

// WorkdayTripSchema is mail_workday_trip v2.
var WorkdayTripSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["is_trip", "cancelled", "purpose", "city", "country", "start_date", "end_date", "expense_statement", "reimbursed_amount", "currency"],
  "properties": {
    "is_trip": {"type": "boolean", "description": "The mail confirms a booked journey or stay of the recipient: flight, train, bus, hotel, apartment or a travel itinerary."},
    "cancelled": {"type": "boolean", "description": "The booking was cancelled."},
    "purpose": {"type": "string", "enum": ["business", "private", "unknown"], "description": "business: booked through a corporate travel tool, for a company, a business trip, a client visit or a conference; private: a holiday or family visit; unknown otherwise."},
    "city": {"type": ["string", "null"], "maxLength": 80, "description": "The destination city where the recipient stays, not the departure city."},
    "country": {"type": ["string", "null"], "pattern": "^[A-Z]{2}$", "description": "ISO 3166-1 alpha-2 code of the destination."},
    "start_date": {"type": ["string", "null"], "pattern": "` + datePattern + `", "description": "First day away: outbound departure or check-in, YYYY-MM-DD."},
    "end_date": {"type": ["string", "null"], "pattern": "` + datePattern + `", "description": "Last day away: return arrival or check-out, YYYY-MM-DD; the start date for a one-way ticket."},
    "expense_statement": {"type": "boolean", "description": "The mail is the employer's settled travel expense statement of a business trip (Reisekostenabrechnung, Reiseübersicht abgerechnet, expense report approved or paid)."},
    "reimbursed_amount": {"type": ["string", "null"], "pattern": "` + reimbursedSchemaPattern + `", "description": "For an expense statement: the total the employer reimburses or pays out to the employee for the trip, as a decimal with a dot (e.g. 123.45); null when the mail does not state it."},
    "currency": {"type": ["string", "null"], "pattern": "^[A-Z]{3}$", "description": "ISO 4217 code of the reimbursed amount."}
  }
}`)

const workdayTripInstructions = "You read one travel e-mail of a private mailbox and say whether it confirms a booked journey " +
	"or stay of the recipient, where to and on which days. Use null for anything the mail does not state; never guess " +
	"dates. A round trip goes from the outbound departure day to the return day; a hotel from check-in to check-out. " +
	"Marketing, price alerts, check-in reminders without a booking, receipts for taxis or meals are not trips. " +
	"An employer's settled travel expense statement of a business trip is a trip too (is_trip true, purpose business): " +
	"give the trip's days and destination from it, set expense_statement and the total reimbursed to the employee."

// reimbursedSchemaPattern is a non-negative decimal amount, escaped for the JSON schema text;
// reimbursedRe is the same pattern for Go.
const reimbursedSchemaPattern = `^[0-9]{1,9}(\\.[0-9]{1,2})?$`

// maxTripInput bounds what one travel mail sends to the model.
const maxTripInput = 8000

// workdayBatch bounds the mails one scan run reads; a full batch queues the next run.
const workdayBatch = 150

// workdayScanBody is how much of a body the scan reads.
const workdayScanBody = 30_000

// workdayLookback is how far back the scan reads mail (the classification keeps two full years).
const workdayLookback = 3

// The scan's preselection is mail signals (port.Signal, roadmap X8b) of the workday purposes: the
// built-in ones below, the workday rules' (WorkdayRule.Signals) and the household's pack's
// (pack.Provide[port.Signals]). A mail one of them matches is a candidate; the readers decide. The
// built-in signals are public data, country-neutral: travel providers and booking words, office and
// time-off words. Their union is the pre-filter the scan had before the signals (WorkdayScanVersion
// stays: the same mails are candidates).
var workdaySignals = port.SignalList{
	{Purpose: port.SignalWorkdayTrip, Key: "travel.providers", Sender: `(lufthansa|klm\.|airfrance|eurowings|easyjet|ryanair|` +
		`condor\.|transavia|austrian\.|swiss\.com|brusselsairlines|sas\.|bahn\.de|deutschebahn|nsinternational|ns\.nl|eurostar|` +
		`flixbus|trainline|omio\.|booking\.com|airbnb|expedia|hotels\.com|marriott|hilton|accor|ihg\.|motel-one|citizenm|` +
		`nh-hotels|hyatt|radisson|premierinn|meininger|ibis\.|navan\.|tripactions|concur|egencia|bcdtravel|amexgbt|travelperk|` +
		`hrs\.|lodgify|holidayinn)`},
	{Purpose: port.SignalWorkdayTrip, Key: "travel.bookings", Subject: `(booking confirm|buchungsbest|reservierungsbest|` +
		`reservation confirm|your (trip|booking|reservation|itinerary|flight|stay|journey)|ihre (reise|buchung|reservierung|flug|` +
		`fahrkarte)|deine (reise|buchung|reservierung)|e-?ticket|itinerar|reiseplan|reisebest|dienstreise|business trip|` +
		`boarding pass|bordkarte|reiseübersicht|reisekostenabrechnung|travel expense|expense report)`},
	{Purpose: port.SignalWorkdayOffice, Key: "office.bookings", Subject: `(desk|checked in|eingecheckt|day pass|arbeitsbereich|workspace)`},
	{Purpose: port.SignalWorkdayTimeOff, Key: "time_off.notices", Subject: `(time off|time-off|abwesenheit|urlaubsantrag|` +
		`leave request|holiday request|vacation|krankmeldung)`},
}

// WorkdaySignals are the scan's built-in signals (public data; tests and docs read them).
func WorkdaySignals() []port.Signal { return slices.Clone(workdaySignals) }

// workdayForward is a forward's subject: its text is matched against the signals' sender and
// subject patterns too.
const workdayForward = `^\s*(\[[^\]]*\]\s*)?(fwd?|wg|fw|tr|weitergeleitet|пересл)`

var (
	dateLabel = regexp.MustCompile(`(?im)^[\s*]*(date|datum|when|wann|booking date|reservation date|day|tag|дата)\s*:\s*(.+)$`)

	// knownCities are cities an office or coworking mail may name (the classification compares them with the
	// office address); also accepted as trip destinations.
	knownCities = []string{"Berlin", "Amsterdam", "Hamburg", "München", "Munich", "Frankfurt", "Köln", "Cologne", "Düsseldorf",
		"Stuttgart", "Leipzig", "Dresden", "Hannover", "Nürnberg", "London", "Paris", "Brussels", "Brüssel", "Rotterdam",
		"Utrecht", "The Hague", "Den Haag", "Vienna", "Wien", "Zürich", "Zurich", "Prague", "Prag", "Warsaw", "Warschau",
		"Copenhagen", "Kopenhagen", "Stockholm", "Dublin", "Madrid", "Barcelona", "Lisbon", "Lissabon", "Milan", "Mailand"}
	cityRe = regexp.MustCompile(`\b(` + strings.Join(knownCities, "|") + `)\b`)
)

// mailInput is one candidate mail as the readers see it.
type mailInput struct {
	FromAddr string
	Subject  string
	Body     string
	// Sent is the (forwarded) message's day in the household's zone.
	Sent time.Time
	// At orders mails: the mail's time, or a forwarded message's day when its block gives one.
	At        time.Time
	Forwarded bool
}

// effectiveMail resolves a forward: the forwarded message's sender, subject, day and text.
func effectiveMail(fromAddr, subject, body string, sent, at time.Time) mailInput {
	in := mailInput{FromAddr: strings.ToLower(fromAddr), Subject: subject, Body: body, Sent: sent, At: at}
	if f, ok := unwrapForward(subject, body); ok {
		in.Forwarded = true
		if f.FromAddr != "" {
			in.FromAddr = f.FromAddr
		}
		if f.Subject != "" {
			in.Subject = f.Subject
		}
		if !f.Date.IsZero() {
			in.Sent, in.At = f.Date, f.Date
		}
		in.Body = f.Body
	}
	return in
}

// workdayRead is what a deterministic reader found.
type workdayRead struct {
	kind     string // "" = nothing
	from, to time.Time
	halfDay  bool
	place    string
	country  string // ISO 3166-1 alpha-2 of a trip's destination
	// reimbursed and currency: an employer's expense statement's reimbursed total (decimal string).
	reimbursed string
	currency   string
}

// fromProvider: the (original) sender's domain names the provider, or a forward whose header
// block had no address names it in its text.
func fromProvider(in mailInput, name string) bool {
	if strings.Contains(senderDomain(in.FromAddr), name) {
		return true
	}
	return in.Forwarded && strings.Contains(strings.ToLower(in.Subject+" "+truncateRunes(in.Body, 3000)), name)
}

// tripAnswer is the validated mail_workday_trip.v1 answer.
type tripAnswer struct {
	IsTrip    bool    `json:"is_trip"`
	Cancelled bool    `json:"cancelled"`
	Purpose   string  `json:"purpose"`
	City      *string `json:"city"`
	Country   *string `json:"country"`
	StartDate *string `json:"start_date"`
	EndDate   *string `json:"end_date"`
	// v2: an employer's settled expense statement and what it reimburses.
	ExpenseStatement bool    `json:"expense_statement"`
	Reimbursed       *string `json:"reimbursed_amount"`
	Currency         *string `json:"currency"`
}

// tripSignal maps an answer to evidence: a booked, not cancelled trip with dates, for business —
// or of unknown purpose when the person forwarded it (they forward business bookings to record
// them). A private trip says nothing about work.
func tripSignal(a tripAnswer, forwarded bool, sent time.Time) workdayRead {
	if a.ExpenseStatement && a.Purpose != "private" {
		a.IsTrip, a.Purpose = true, "business" // the employer settled it: a business trip
	}
	if !a.IsTrip || a.Cancelled || a.Purpose == "private" || a.Purpose != "business" && !forwarded {
		return workdayRead{}
	}
	from, to := parseDate(a.StartDate), parseDate(a.EndDate)
	if from == nil {
		return workdayRead{}
	}
	if to == nil || to.Before(*from) {
		to = from
	}
	if to.Sub(*from) > 60*24*time.Hour || from.Before(sent.AddDate(-1, 0, 0)) || from.After(sent.AddDate(1, 6, 0)) {
		return workdayRead{}
	}
	r := workdayRead{kind: port.WorkdayBusinessTrip, from: *from, to: *to}
	if a.City != nil {
		r.place = truncateRunes(strings.TrimSpace(*a.City), 80)
	}
	if a.Country != nil && countryCode.MatchString(*a.Country) {
		r.country = *a.Country
	}
	if a.ExpenseStatement && a.Reimbursed != nil && reimbursedRe.MatchString(*a.Reimbursed) {
		r.reimbursed = *a.Reimbursed
		if a.Currency != nil && currencyCode.MatchString(*a.Currency) {
			r.currency = *a.Currency
		}
	}
	return r
}

var (
	reimbursedRe = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,2})?$`)
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
)

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// WorkdayListener hears that a person's mail evidence changed (the calendar queues its refresh in
// the same transaction); nil = nobody listens.
type WorkdayListener interface {
	WorkdaySignalsChanged(ctx context.Context, tx pgx.Tx, s scope.Scope) error
}

// WorkdayScanner runs the scan.
type WorkdayScanner struct {
	db        DB
	extractor Extractor
	// rules are the provider-specific readers (workdays_rules.go), asked in order.
	rules []WorkdayRule
	// signals answers the household's pack's signals of a purpose (nil = none); the built-in and
	// the rules' signals join them (signalsFor).
	signals               signalSource
	listener              func() WorkdayListener
	model, secondaryModel string
	fallbackEnabled       bool
	loc                   *time.Location
	now                   func() time.Time
	logger                *slog.Logger
}

// scanRow is one candidate: a mail ("" part) or a message inside one (its attachment path, §9.85).
type scanRow struct {
	id                      uuid.UUID
	part                    string
	fromAddr, subject, body string
	at                      time.Time
}

// workdayCandidates are the caller's unscanned mails and inner messages (email_parts, dated by
// their own sent time) a workday signal ($3..$6, as signalArgs) preselects. A mail matches a signal
// as the other purposes' readers match one (signalMatch), or, being a forward ($7), when its text
// matches a signal's sender or subject pattern; an inner message matches on its own sender, subject
// and body head, or when its text matches a signal's subject pattern. A signal with only a sender
// matches on the sender alone. A signal requiring a verified sender matches only a mail's own
// DMARC-verified sender: never an inner message or a forward's text, where DMARC says nothing about
// the sender named there.
const workdayCandidates = `SELECT * FROM (
	SELECT e.id, ''::text AS part, e.from_addr, e.subject, left(e.body_text, $8) AS body, e.internal_at AS at FROM emails e
		WHERE e.owner_id = lh_user_id() AND e.internal_at >= $1
		  AND (e.kind IS NULL OR e.kind NOT IN ('offer', 'discount', 'newsletter') OR e.subject ~* $7)
		  AND NOT EXISTS (SELECT 1 FROM mail_workday_signals w WHERE w.email_id = e.id AND w.part = '' AND w.version >= $2)
		  AND EXISTS (SELECT 1 FROM unnest($3::text[], $4::bool[], $5::text[], $6::text[]) AS sig(sender, verified, subj, body)
			WHERE ((sig.sender = '' OR lower(e.from_addr) ~* sig.sender) AND (NOT sig.verified OR e.sender_verified)
			    AND ((sig.subj = '' AND sig.body = '') OR (sig.subj <> '' AND e.subject ~* sig.subj)
			      OR (sig.body <> '' AND left(e.body_text, 2000) ~* sig.body)))
			   OR (e.subject ~* $7 AND NOT sig.verified
			    AND ((sig.sender <> '' AND e.body_text ~* sig.sender) OR (sig.subj <> '' AND e.body_text ~* sig.subj))))
	UNION ALL
	SELECT p.email_id, p.path, p.from_addr, p.subject, left(p.body_text, $8), coalesce(p.sent_at, e.internal_at) FROM email_parts p
		JOIN emails e ON e.id = p.email_id
		WHERE p.owner_id = lh_user_id() AND coalesce(p.sent_at, e.internal_at) >= $1
		  AND NOT EXISTS (SELECT 1 FROM mail_workday_signals w WHERE w.email_id = p.email_id AND w.part = p.path AND w.version >= $2)
		  AND EXISTS (SELECT 1 FROM unnest($3::text[], $4::bool[], $5::text[], $6::text[]) AS sig(sender, verified, subj, body)
			WHERE ((sig.sender = '' OR lower(p.from_addr) ~* sig.sender) AND NOT sig.verified
			    AND ((sig.subj = '' AND sig.body = '') OR (sig.subj <> '' AND p.subject ~* sig.subj)
			      OR (sig.body <> '' AND left(p.body_text, 2000) ~* sig.body)))
			   OR (NOT sig.verified AND sig.subj <> '' AND p.body_text ~* sig.subj))
	) c ORDER BY at, id, part LIMIT $9`

// Scan reads the next batch of the caller's unscanned candidate mails. more reports a full batch.
func (w *WorkdayScanner) Scan(ctx context.Context, s scope.Scope) (stored int, more bool, err error) {
	var cands []scanRow
	var prefs ownerPrefs
	since := w.now().AddDate(-workdayLookback, 0, 0)
	sigs := w.signalsFor(ctx, s)
	a := argsOf(sigs)
	travel := travelSenders(sigs)
	err = w.db.InScope(ctx, s, func(tx pgx.Tx) error {
		prefs = loadOwnerPrefs(ctx, tx, s.UserID)
		rows, err := tx.Query(ctx, workdayCandidates, since, WorkdayScanVersion, a.sender, a.verified, a.subject, a.body,
			workdayForward, workdayScanBody, workdayBatch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r scanRow
			if err := rows.Scan(&r.id, &r.part, &r.fromAddr, &r.subject, &r.body, &r.at); err != nil {
				return err
			}
			cands = append(cands, r)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, false, err
	}
	type result struct {
		row       scanRow
		read      workdayRead
		in        mailInput
		method    string
		forwarded bool
	}
	var results []result
	var stopErr error
	for _, c := range cands {
		local := c.at.In(w.loc)
		in := effectiveMail(c.fromAddr, c.subject, c.body, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC), c.at)
		if c.part != "" {
			in.Forwarded = true // a message forwarded as an attachment (§9.85)
		}
		res := result{row: c, in: in, method: "rule", forwarded: in.Forwarded}
		switch rule := w.ruleFor(in); {
		case isDeskBooking(in):
			res.read = readDeskBooking(in)
		case rule != nil:
			res.read = rule.read()
		case tripCandidate(in, travel):
			if w.extractor == nil {
				continue // read again once an extractor is configured
			}
			read, err := w.readTrip(ctx, in, prefs)
			if err != nil {
				stopErr = err
			}
			if stopErr != nil {
				break
			}
			res.read, res.method = read, "llm"
		}
		if stopErr != nil {
			break
		}
		results = append(results, res)
	}
	if len(results) > 0 {
		err = w.db.InScope(ctx, s, func(tx pgx.Tx) error {
			evidence := false
			for _, r := range results {
				kind := r.read.kind
				if kind == "" {
					kind = "none"
				}
				var from, to any
				if kind != "none" {
					from, to = r.read.from, r.read.to
					evidence = true
				}
				var reimbursed any
				if kind != "none" && r.read.reimbursed != "" {
					reimbursed = r.read.reimbursed
				}
				if _, err := tx.Exec(ctx, `INSERT INTO mail_workday_signals (owner_id, household_id, email_id, part, version, kind,
						start_date, end_date, half_day, place, country, provider, forwarded, method, mail_at, reimbursed, currency)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
					ON CONFLICT (email_id, part) DO UPDATE SET version = EXCLUDED.version, kind = EXCLUDED.kind,
						start_date = EXCLUDED.start_date, end_date = EXCLUDED.end_date, half_day = EXCLUDED.half_day,
						place = EXCLUDED.place, country = EXCLUDED.country, provider = EXCLUDED.provider,
						forwarded = EXCLUDED.forwarded, method = EXCLUDED.method, mail_at = EXCLUDED.mail_at,
						reimbursed = EXCLUDED.reimbursed, currency = EXCLUDED.currency`,
					s.UserID, s.HouseholdID, r.row.id, r.row.part, WorkdayScanVersion, kind, from, to, r.read.halfDay,
					truncateRunes(r.read.place, 80), r.read.country, truncateRunes(senderDomain(r.in.FromAddr), 100), r.forwarded,
					r.method, r.in.At, reimbursed, r.read.currency); err != nil {
					return err
				}
			}
			if evidence && w.listener != nil {
				if l := w.listener(); l != nil {
					return l.WorkdaySignalsChanged(ctx, tx, s)
				}
			}
			return nil
		})
		if err != nil {
			return 0, false, err
		}
	}
	if stopErr != nil {
		return len(results), false, stopErr
	}
	// A full batch that made progress has more to read.
	return len(results), len(cands) == workdayBatch && len(results) > 0, nil
}

// tripCandidate: a mail from a travel provider or travel tool a trip signal names (travel, the
// union of their sender patterns; nil = none), or a subject naming a booking.
var (
	tripSubject = regexp.MustCompile(`(?i)(\bbooking\b|\bbuchung|reservierung|reservation|itinerar|\breise(plan|best\S*|unterlagen|buchung)?\b|` +
		`\btrip\b|\bflight\b|\bflug\b|e-?ticket|fahrkarte|boarding|bordkarte|\bhotel\b|your stay|ihr aufenthalt|journey|` +
		`dienstreise|business trip|командировк|бронир)`)
)

func tripCandidate(in mailInput, travel *regexp.Regexp) bool {
	return travel != nil && travel.MatchString(senderDomain(in.FromAddr)) || tripSubject.MatchString(in.Subject)
}

// readTrip asks the travel extraction; the input is the (forwarded) message's sender domain, day,
// subject and text — the redaction layer masks identifiers (§9.62).
func (w *WorkdayScanner) readTrip(ctx context.Context, in mailInput, prefs ownerPrefs) (workdayRead, error) {
	var b strings.Builder
	b.WriteString("Sender domain: " + senderDomain(in.FromAddr) + "\n")
	b.WriteString("Date: " + in.Sent.Format(time.DateOnly) + "\n")
	b.WriteString("Subject: " + in.Subject + "\n\n")
	b.WriteString(truncateRunes(in.Body, maxTripInput))
	pol := llm.Policy{}
	if w.fallbackEnabled && prefs.llmFallback {
		pol = llm.Policy{AllowFallback: true, PreferFallback: true, FallbackModel: w.secondaryModel}
	}
	res, err := w.extractor.Extract(ctx, llm.ExtractRequest{Task: WorkdayTripTask, Instructions: workdayTripInstructions,
		Text: b.String(), Schema: WorkdayTripSchema, Policy: pol, Model: w.model})
	var verr *llm.ValidationError
	switch {
	case errors.Is(err, llm.ErrRefused) || errors.As(err, &verr):
		return workdayRead{}, nil // recorded as nothing, not retried
	case err != nil:
		return workdayRead{}, err
	}
	var a tripAnswer
	if err := json.Unmarshal(res.JSON, &a); err != nil {
		return workdayRead{}, nil
	}
	return tripSignal(a, in.Forwarded, in.Sent), nil
}

// WorkdayReader implements port.WorkdayMail over the caller's own signals.
type WorkdayReader struct{ db DB }

var _ port.WorkdayMail = WorkdayReader{}

// WorkdayMail returns the reader (wired into calendar in server).
func (m *Module) WorkdayMail() port.WorkdayMail { return WorkdayReader{db: m.deps.DB} }

// WorkdaySignals implements port.WorkdayMail: only the mailbox owner's rows (owner_id = lh_user_id()
// on top of RLS), overlapping [from, to).
func (r WorkdayReader) WorkdaySignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]port.WorkdaySignal, error) {
	var out []port.WorkdaySignal
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT email_id, part, kind, start_date, end_date, half_day, place, country, provider, forwarded,
				method, mail_at FROM mail_workday_signals WHERE owner_id = lh_user_id() AND kind <> 'none' AND start_date < $2 AND end_date >= $1
			ORDER BY start_date, email_id, part`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x port.WorkdaySignal
			if err := rows.Scan(&x.EmailID, &x.Part, &x.Kind, &x.From, &x.To, &x.HalfDay, &x.Place, &x.Country, &x.Provider,
				&x.Forwarded, &x.Method, &x.At); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

var _ port.TripReimbursementMail = WorkdayReader{}

// TripReimbursementMail returns the expense statement reader (wired into tax in server).
func (m *Module) TripReimbursementMail() port.TripReimbursementMail {
	return WorkdayReader{db: m.deps.DB}
}

// TripReimbursements implements port.TripReimbursementMail: the mailbox owner's expense statements
// (business-trip signals with a reimbursed amount) whose trip overlaps [from, to).
func (r WorkdayReader) TripReimbursements(ctx context.Context, s scope.Scope, from, to time.Time) ([]port.TripReimbursement, error) {
	var out []port.TripReimbursement
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT email_id, part, start_date, end_date, place, country, reimbursed::text, currency
			FROM mail_workday_signals WHERE owner_id = lh_user_id() AND kind = 'business_trip' AND reimbursed IS NOT NULL
			  AND start_date < $2 AND end_date >= $1
			ORDER BY start_date, email_id, part`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x port.TripReimbursement
			if err := rows.Scan(&x.EmailID, &x.Part, &x.From, &x.To, &x.Place, &x.Country, &x.Amount, &x.Currency); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// WorkdayScanArgs scans one owner's mail for workday evidence, in their scope. Ids only (§9.2).
type WorkdayScanArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (WorkdayScanArgs) Kind() string { return "mail.workday_scan" }

// InsertOpts implements river.JobArgsWithInsertOpts: bulk LLM queue, one per owner while unfinished.
func (WorkdayScanArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// workdayScan is the part of WorkdayScanner the worker needs.
type workdayScan interface {
	Scan(ctx context.Context, s scope.Scope) (stored int, more bool, err error)
}

// workdayContinue spaces the runs of a long backlog.
const workdayContinue = 5 * time.Second

// WorkdayScanWorker runs WorkdayScanArgs and snoozes for the next batch while there is more.
type WorkdayScanWorker struct {
	river.WorkerDefaults[WorkdayScanArgs]
	scanner workdayScan
}

// Timeout implements river.Worker: up to a batch of travel mails through the model.
func (w *WorkdayScanWorker) Timeout(*river.Job[WorkdayScanArgs]) time.Duration {
	return 14 * time.Minute
}

// Work implements river.Worker.
func (w *WorkdayScanWorker) Work(ctx context.Context, _ *river.Job[WorkdayScanArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	_, more, err := w.scanner.Scan(ctx, s)
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return river.JobSnooze(time.Hour)
	}
	if err != nil {
		return jobs.Safe("mail: workday scan failed", err)
	}
	if more {
		// The same job reads the next batch. A follow-up insert of the same args would collapse into
		// this running job (unique by args, running included) and the pass would stop after one batch.
		return river.JobSnooze(workdayContinue)
	}
	return nil
}

// WorkdayScanAllArgs is the periodic fan-out (and the backfill on start).
type WorkdayScanAllArgs struct{}

// Kind implements river.JobArgs.
func (WorkdayScanAllArgs) Kind() string { return "mail.workday_scan_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (WorkdayScanAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// WorkdayScanAllWorker queues a scan per owner of a linked Gmail account.
type WorkdayScanAllWorker struct {
	river.WorkerDefaults[WorkdayScanAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *WorkdayScanAllWorker) Work(ctx context.Context, _ *river.Job[WorkdayScanAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "mail: workday evidence scan per linked account", fanOutQuery,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return WorkdayScanArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicWorkdayScan scans new mail every few hours and once at start (the backfill on deploy).
func PeriodicWorkdayScan() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(3*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return WorkdayScanAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
