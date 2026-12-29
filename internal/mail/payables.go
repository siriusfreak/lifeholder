package mail

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	shipport "github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PayableReader implements port.Payables for the finance module: receipts, invoices and orders with
// a total, read in the caller's scope. The source email joins under RLS, so for the spouse (a shared
// receipt) every email-derived field stays empty: no subject, no date of arrival, no documents, no
// due date or payment method read from the text (§9.11).
type PayableReader struct {
	db  DB
	loc *time.Location
	// deliveries dates the owner's orders by their parcels (nil = DeliveredOn stays empty).
	deliveries shipport.Deliveries
	// scans keeps what the text scans found, by the text's hash (shared by the copies).
	scans *textScans
}

var _ port.Payables = (*PayableReader)(nil)

// NewPayableReader builds the reader; loc is the household's zone (the day an email arrived).
func NewPayableReader(db DB, loc *time.Location) *PayableReader {
	if loc == nil {
		loc = time.UTC
	}
	return &PayableReader{db: db, loc: loc, scans: newTextScans()}
}

// WithDeliveries returns the reader that also fills Payable.DeliveredOn from shipments.
func (r *PayableReader) WithDeliveries(d shipport.Deliveries) *PayableReader {
	c := *r
	c.deliveries = d
	return &c
}

// maxScanBody bounds how much of an email's text the due date / payment method scan reads.
const maxScanBody = 20_000

// Payables implements port.Payables.
func (r *PayableReader) Payables(ctx context.Context, s scope.Scope, f port.PayableFilter) ([]port.Payable, error) {
	kinds := f.Kinds
	if len(kinds) == 0 {
		kinds = []string{port.PayableReceipt, port.PayableInvoice, port.PayableOrder}
	}
	for _, k := range kinds {
		if k != port.PayableReceipt && k != port.PayableInvoice && k != port.PayableOrder {
			return nil, fmt.Errorf("%w: payable kind", ErrInvalid)
		}
	}
	var ids any
	if f.IDs != nil {
		ids = f.IDs
	}
	// The SQL bound is a day wider on each side (the mail date's zone is applied in Go); the
	// exact range is checked on Payable.Date below.
	var from, to any
	if !f.From.IsZero() {
		from = f.From.AddDate(0, 0, -1)
	}
	if !f.To.IsZero() {
		to = f.To.AddDate(0, 0, 1)
	}
	var out []port.Payable
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT x.id, x.owner_id, u.display_name, x.visibility, x.kind, x.merchant, x.total::text,
				COALESCE(x.currency, 'EUR'), x.occurred_on, x.order_ref, x.items, x.created_at,
				e.id, e.subject, e.internal_at,
				(SELECT coalesce(jsonb_agg(jsonb_build_object('id', a.document_id, 'filename', a.filename) ORDER BY a.part_index), '[]')
					FROM email_attachments a WHERE a.email_id = e.id AND a.document_id IS NOT NULL),
				CASE WHEN e.id IS NOT NULL AND e.body_text IS NOT NULL AND (x.kind = 'invoice' OR $4)
					THEN sha256(convert_to(COALESCE(e.subject, '') || E'\n' || left(e.body_text, $5), 'UTF8')) END
			FROM mail_extractions x JOIN users u ON u.id = x.owner_id LEFT JOIN emails e ON e.id = x.email_id
			WHERE x.kind = ANY($1) AND ($6 OR x.total IS NOT NULL)
			  AND (NOT $2 OR x.owner_id = lh_user_id())
			  AND ($3::uuid[] IS NULL OR x.id = ANY($3))
			  AND ($7::date IS NULL OR COALESCE(x.occurred_on, e.internal_at::date) >= $7)
			  AND ($8::date IS NULL OR COALESCE(x.occurred_on, e.internal_at::date) <= $8)
			ORDER BY x.occurred_on DESC NULLS LAST, x.created_at DESC, x.id`, kinds, f.OwnOnly, ids, f.WithHints, maxScanBody,
			f.IncludeNoTotal, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		var scans []pendingScan
		for rows.Next() {
			var p port.Payable
			var vis string
			var total *string
			var items, docs []byte
			var emailID *uuid.UUID
			var subject *string
			var at *time.Time
			var textKey []byte
			if err := rows.Scan(&p.ID, &p.OwnerID, &p.OwnerName, &vis, &p.Kind, &p.Merchant, &total, &p.Currency,
				&p.OccurredOn, &p.OrderRef, &items, &p.CreatedAt, &emailID, &subject, &at, &docs, &textKey); err != nil {
				return err
			}
			p.Visibility = scope.Visibility(vis)
			if total == nil {
				p.NoTotal = true
			} else {
				if p.Total, err = decimal.NewFromString(*total); err != nil {
					return err
				}
				p.Credit = p.Total.IsNegative()
				p.Total = p.Total.Abs()
			}
			p.Items = payableItems(items)
			if emailID != nil && at != nil {
				p.EmailID, p.EmailSubject = emailID, deref(subject)
				local := at.In(r.loc)
				day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
				p.MailDate = &day
				var ds []SourceDocument
				if err := json.Unmarshal(docs, &ds); err != nil {
					return err
				}
				for _, d := range ds {
					p.Documents = append(p.Documents, port.PayableDocument{ID: d.ID, Filename: d.Filename})
				}
			}
			if !inRange(p.Date(), f.From, f.To) {
				continue
			}
			if len(textKey) == sha256.Size && emailID != nil {
				scans = append(scans, pendingScan{at: len(out), email: *emailID, key: [sha256.Size]byte(textKey)})
			}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return r.scanTexts(ctx, tx, out, scans, f.WithHints)
	})
	if err != nil {
		return nil, err
	}
	if err := r.fillDeliveries(ctx, s, out); err != nil {
		return nil, err
	}
	return out, nil
}

// pendingScan is a payable whose mail text is to be scanned: out[at], its mail and the hash of the
// text (subject, a newline, the body's first maxScanBody characters).
type pendingScan struct {
	at    int
	email uuid.UUID
	key   [sha256.Size]byte
}

// scanTexts fills the due date (invoices) and, withHints, the payment hints from the mail texts. The
// scans are regular expressions over up to 20 KB each, which took seconds per listing of a few
// hundred invoices: a result is kept by the text's hash and the date it is read against, so only a
// new or changed text is read from the database and scanned again.
func (r *PayableReader) scanTexts(ctx context.Context, tx pgx.Tx, out []port.Payable, pending []pendingScan, withHints bool) error {
	needs := func(p port.Payable) (due bool, issue time.Time) {
		if p.Kind != port.PayableInvoice {
			return false, time.Time{}
		}
		if d := p.Date(); d != nil {
			return true, *d
		}
		return false, time.Time{}
	}
	apply := func(p *port.Payable, res scanResult) {
		p.DueOn = res.due
		if withHints {
			p.PaymentHint, p.CardLast4, p.PaidStated = res.hint, res.card, res.paid
		}
	}
	var missing []uuid.UUID
	var misses []pendingScan
	for _, ps := range pending {
		due, issue := needs(out[ps.at])
		if !due && !withHints {
			continue
		}
		if res, ok := r.scans.get(ps.key, due, issue, withHints); ok {
			apply(&out[ps.at], res)
			continue
		}
		misses = append(misses, ps)
		missing = append(missing, ps.email)
	}
	if len(misses) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(subject, '') || E'\n' || left(body_text, $2) FROM emails
		WHERE id = ANY($1) AND body_text IS NOT NULL`, missing, maxScanBody)
	if err != nil {
		return err
	}
	texts := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			rows.Close()
			return err
		}
		texts[id] = text
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ps := range misses {
		text, ok := texts[ps.email]
		if !ok {
			continue
		}
		p := &out[ps.at]
		due, issue := needs(*p)
		var res scanResult
		if due {
			res.due = FindDueDate(text, issue)
		}
		if withHints {
			res.hint, res.card, res.paid = FindPaymentHint(text), FindCardLast4(text), FindPaidStated(text)
		}
		// Kept under the hash of the text just read (it may have changed since the first query).
		r.scans.put(sha256.Sum256([]byte(text)), due, issue, withHints, res)
		apply(p, res)
	}
	return nil
}

// scanResult is what the scans of one text found.
type scanResult struct {
	due              *time.Time
	hint, card       string
	paid             bool
	hasDue, hasHints bool
}

// textScans keeps scan results by the text's hash: a pure function of the text (and the invoice
// date), so it holds no one's view and may serve every caller who can read the same text.
type textScans struct {
	mu sync.Mutex
	m  map[scanKey]scanResult
}

type scanKey struct {
	text  [sha256.Size]byte
	issue time.Time // the invoice date the due date was read against (zero: none)
}

// maxTextScans bounds the cache (a few entries per mail; a household has some ten thousand).
const maxTextScans = 50_000

func newTextScans() *textScans { return &textScans{m: map[scanKey]scanResult{}} }

func (c *textScans) get(text [sha256.Size]byte, due bool, issue time.Time, hints bool) (scanResult, bool) {
	if c == nil {
		return scanResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	res, ok := c.m[scanKey{text: text, issue: issue}]
	return res, ok && (!due || res.hasDue) && (!hints || res.hasHints)
}

func (c *textScans) put(text [sha256.Size]byte, due bool, issue time.Time, hints bool, res scanResult) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := scanKey{text: text, issue: issue}
	old, ok := c.m[k]
	if !ok && len(c.m) >= maxTextScans {
		clear(c.m)
	}
	if due {
		old.due, old.hasDue = res.due, true
	}
	if hints {
		old.hint, old.card, old.paid, old.hasHints = res.hint, res.card, res.paid, true
	}
	c.m[k] = old
}

// inRange reports whether day d lies in [from, to] (inclusive; zero = open). With a bound set, a
// payable without a date is out.
func inRange(d *time.Time, from, to time.Time) bool {
	if from.IsZero() && to.IsZero() {
		return true
	}
	if d == nil {
		return false
	}
	return (from.IsZero() || !d.Before(from)) && (to.IsZero() || !d.After(to))
}

// fillDeliveries sets DeliveredOn on the caller's own payables with an order reference.
func (r *PayableReader) fillDeliveries(ctx context.Context, s scope.Scope, ps []port.Payable) error {
	if r.deliveries == nil {
		return nil
	}
	var refs []string
	for _, p := range ps {
		if p.OwnerID == s.UserID && p.OrderRef != "" {
			refs = append(refs, p.OrderRef)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	at, err := r.deliveries.DeliveredAt(ctx, s, refs)
	if err != nil {
		return err
	}
	for i := range ps {
		if ps[i].OwnerID != s.UserID || ps[i].OrderRef == "" {
			continue
		}
		if t, ok := at[ps[i].OrderRef]; ok {
			local := t.In(r.loc)
			day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
			ps[i].DeliveredOn = &day
		}
	}
	return nil
}

func payableItems(raw []byte) []port.PayableItem {
	var items []Item
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]port.PayableItem, 0, len(items))
	for _, it := range items {
		pi := port.PayableItem{Desc: it.Desc, Qty: it.Qty}
		if it.Amount != nil {
			if d, err := decimal.NewFromString(*it.Amount); err == nil {
				pi.Amount = &d
			}
		}
		out = append(out, pi)
	}
	return out
}

// ---- reading the mail text (deterministic, no LLM) ----

// The named-date grammar of the payables reader (and Klarna's): «22 December 2026», «22. Dezember
// 2026», «22nd of Dec. 2026», «22-Dec-2026», «22. Dezember» (nameDMY); «December 22, 2026», «Dec 22nd
// 2026», «December 22» (nameMDY). The day-month order, the ordinals and «of» are English and German
// grammar, so the month names are those languages' (data/lang/{en,de}/mail/months.yaml). nameDMY
// ends at a character that is no letter («22 Mar» is no «22 marks»; Go's \b is ASCII-only).
var namedDateLangs = []string{"en", "de"}

var (
	// monthName is a group of the month names, longest first: an alternation takes the first that fits.
	monthName = langMail.monthAlternation(namedDateLangs)
	nameDMY   = `(\d{1,2})(?:st|nd|rd|th)?\.?[ \t-]*(?:of[ \t]+)?` + monthName + `\.?(?:[ \t,-]+(\d{4}))?(?:[^\pL\d]|$)`
	nameMDY   = `\b` + monthName + `\.?[ \t]+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?[ \t]+(\d{4}))?\b`
)

// The payment-deadline patterns are the pack's (mail.patterns, rules.go): payables.due_dmy
// («zahlbar bis 15.12.2026», «due date: 15/12/2026»; groups day, month, year), due_iso (groups year,
// month, day), due_debit («Der Betrag wird am 03.12.2026 abgebucht»; day, month, year), due_name_dmy
// and due_name_mdy (a lead and a named date, «fällig am 22. Dezember 2026», «due on December 22»;
// day, month, year in the order of the date), due_name_trail (a named date with the lead after it,
// «am 22. Dezember 2026 fällig»), due_days_before and due_days_after («zahlbar innerhalb von 14
// Tagen», «within 30 days of the invoice»; the days), due_now («zahlbar sofort») and not_payment
// (words around a date or term that make it something else: delivery, returns, withdrawal,
// appointments). Their shared fragments are payables.due_lead and due_after; {{date.name_dmy}} and
// {{date.name_mdy}} name the grammar above.
func namedDateFragments() map[string]string {
	return map[string]string{"date.name_dmy": nameDMY, "date.name_mdy": nameMDY}
}

// notPaymentContext reports whether the sentence around a match — up to 60 bytes before start and
// (withAfter, for day terms) 40 after end — is about delivery, returns or appointments rather than
// payment.
func notPaymentContext(text string, start, end int, withAfter bool) bool {
	before := text[max(0, start-60):start]
	if i := max(strings.LastIndex(before, ". "), strings.LastIndex(before, "\n")); i >= 0 {
		before = before[i+1:]
	}
	after := ""
	if withAfter {
		after = text[end:min(len(text), end+40)]
	}
	if i := strings.Index(after, ". "); i >= 0 {
		after = after[:i]
	}
	if i := strings.Index(after, "\n"); i >= 0 {
		after = after[:i]
	}
	return lex().pattern(patDueNotPayment).MatchString(before + " " + text[start:end] + " " + after)
}

// FindDueDate reads an invoice's payment deadline from its text, issued on issue. Dates before the
// invoice or more than four months after it are not deadlines, nor are dates and day terms next to
// delivery, return or appointment words.
func FindDueDate(text string, issue time.Time) *time.Time {
	l := lex()
	ok := func(d time.Time) *time.Time {
		if d.Before(issue.AddDate(0, 0, -1)) || d.After(issue.AddDate(0, 4, 0)) {
			return nil
		}
		return &d
	}
	dates := func(re *regexp.Regexp, ymd [3]int) *time.Time {
		for _, m := range re.FindAllStringSubmatchIndex(text, 5) {
			if notPaymentContext(text, m[0], m[1], false) {
				continue
			}
			num := func(g int) int {
				n, _ := strconv.Atoi(text[m[2*g]:m[2*g+1]])
				return n
			}
			year, month, day := num(ymd[0]), num(ymd[1]), num(ymd[2])
			if year < 100 {
				year += 2000
			}
			if d, valid := makeDate(year, month, day); valid {
				if r := ok(d); r != nil {
					return r
				}
			}
		}
		return nil
	}
	if r := dates(l.pattern(patDueDMY), [3]int{3, 2, 1}); r != nil {
		return r
	}
	if r := dates(l.pattern(patDueISO), [3]int{1, 2, 3}); r != nil {
		return r
	}
	if r := dates(l.pattern(patDueDebit), [3]int{3, 2, 1}); r != nil {
		return r
	}
	named := func(re *regexp.Regexp, dayGroup, monthGroup, yearGroup int) *time.Time {
		for _, m := range re.FindAllStringSubmatchIndex(text, 5) {
			if notPaymentContext(text, m[0], m[1], false) {
				continue
			}
			group := func(g int) string {
				if m[2*g] < 0 {
					return ""
				}
				return text[m[2*g]:m[2*g+1]]
			}
			day, _ := strconv.Atoi(group(dayGroup))
			month, known := monthNames[strings.ToLower(group(monthGroup))]
			if !known {
				continue
			}
			year, _ := strconv.Atoi(group(yearGroup))
			if year == 0 {
				// No year: the first such day from the invoice date on.
				year = issue.Year()
				if d, valid := makeDate(year, int(month), day); valid && d.Before(issue.AddDate(0, 0, -1)) {
					year++
				}
			}
			if d, valid := makeDate(year, int(month), day); valid {
				if r := ok(d); r != nil {
					return r
				}
			}
		}
		return nil
	}
	if r := named(l.pattern(patDueNameDMY), 1, 2, 3); r != nil {
		return r
	}
	if r := named(l.pattern(patDueNameMDY), 2, 1, 3); r != nil {
		return r
	}
	if r := named(l.pattern(patDueNameTrail), 1, 2, 3); r != nil {
		return r
	}
	for _, re := range []*regexp.Regexp{l.pattern(patDueDaysBefore), l.pattern(patDueDaysAfter)} {
		for _, m := range re.FindAllStringSubmatchIndex(text, 5) {
			if notPaymentContext(text, m[0], m[1], true) {
				continue
			}
			n, _ := strconv.Atoi(text[m[2]:m[3]])
			if n > 0 && n <= 120 {
				if r := ok(issue.AddDate(0, 0, n)); r != nil {
					return r
				}
			}
		}
	}
	if l.pattern(patDueNow).MatchString(text) {
		return ok(issue)
	}
	return nil
}

func makeDate(y, m, d int) (time.Time, bool) {
	if m < 1 || m > 12 || d < 1 || d > 31 || y < 2000 || y > 2100 {
		return time.Time{}, false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t, t.Day() == d
}

// The payment-method patterns are the pack's (mail.patterns): payables.hint.<hint> per hint of
// hintKinds, tried in that order; payment_context (the words that introduce how a purchase was paid:
// a method named right after one, «Zahlungsart: PayPal», «bezahlt mit Visa», is the method) and
// advert_context (words around a method named only as an offer, «Wir akzeptieren PayPal und Klarna»,
// a footer listing the payment options).

// FindPaymentHint says how a mail says the purchase was paid; "" when it does not say. A method
// right after a payment word («Zahlungsart:», «paid with») wins; otherwise the first method named
// outside an advertisement or a footer listing payment options (§9.18: a footer offering PayPal
// or Klarna is no payment).
func FindPaymentHint(text string) string {
	l := lex()
	low := strings.ToLower(text)
	type hit struct {
		hint string
		at   int
	}
	var stated *hit
	fallback := ""
	paymentContext, advertContext := l.pattern(patPayContext), l.pattern(patAdvertContext)
	for _, hint := range hintKinds {
		for _, m := range l.pattern(patHintPrefix+hint).FindAllStringIndex(low, 20) {
			before := low[max(0, m[0]-40):m[0]]
			if i := max(strings.LastIndex(before, "\n\n"), strings.LastIndex(before, ". ")); i >= 0 {
				before = before[i+1:]
			}
			if paymentContext.MatchString(before) {
				if stated == nil || m[0] < stated.at {
					stated = &hit{hint, m[0]}
				}
				break
			}
			if fallback == "" && !advertContext.MatchString(paymentLine(low, m[0], m[1])) {
				fallback = hint
			}
		}
	}
	if stated != nil {
		return stated.hint
	}
	return fallback
}

// paymentLine is the sentence or line around a match (up to 60 bytes either side).
func paymentLine(text string, start, end int) string {
	before := text[max(0, start-60):start]
	if i := max(strings.LastIndex(before, ". "), strings.LastIndex(before, "\n")); i >= 0 {
		before = before[i+1:]
	}
	after := text[end:min(len(text), end+60)]
	if i := strings.IndexAny(after, "\n"); i >= 0 {
		after = after[:i]
	}
	if i := strings.Index(after, ". "); i >= 0 {
		after = after[:i]
	}
	return before + text[start:end] + after
}

// The paid-already patterns are the pack's (mail.patterns): payables.card_last4 («Karte endet auf
// 1234», «card ending in 1234», «Visa •••• 1234», «XXXX XXXX XXXX 1234»; the group is the digits),
// paid_stated («bereits bezahlt», «payment received», «wurde ... belastet») and not_paid, which right
// before such a phrase makes it a denial or a request («must be paid on 15.12.»).

// FindCardLast4 reads the last four digits of the card a mail says was charged; "" when it names
// none.
func FindCardLast4(text string) string {
	if m := lex().pattern(patCardLast4).FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// FindPaidStated reports whether the mail says the amount is paid already (and not «noch nicht
// bezahlt»).
func FindPaidStated(text string) bool {
	l := lex()
	notPaid := l.pattern(patNotPaid)
	for _, m := range l.pattern(patPaidStated).FindAllStringIndex(text, 5) {
		if !notPaid.MatchString(text[max(0, m[0]-20):m[0]]) {
			return true
		}
	}
	return false
}
