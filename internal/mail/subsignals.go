package mail

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubscriptionReader implements port.SubscriptionMail: a deterministic scan of the caller's own
// mailbox for news about subscriptions (no LLM; the text never leaves the database for this). Only
// the mailbox owner's rows are read (owner_id = lh_user_id() on top of RLS), so the spouse can never
// obtain a signal from the other mailbox, even for a shared subscription.
type SubscriptionReader struct{ db DB }

var _ port.SubscriptionMail = SubscriptionReader{}

// NewSubscriptionReader builds the reader.
func NewSubscriptionReader(db DB) SubscriptionReader { return SubscriptionReader{db: db} }

// maxSignalScan bounds the emails one scan reads, newest first.
const maxSignalScan = 6000

// signalScanBody is how much of a body the scan looks at.
const signalScanBody = 4000

// The subscription patterns are the pack's (mail.patterns, rules.go): subscriptions.sql_words is
// the cheap SQL pre-filter (a Postgres regular expression) and subscriptions.signal.<kind> decide,
// in the order of signalKinds. A trial signal needs the trial to be the reader's and ending
// (trial_ending); an advert that invites to start one («Starte jetzt deinen Probemonat», «Angebot
// gültig bis …», trial_promo) is not news about a subscription. Next to a signal the reader takes
// the amount (amount: two groups, the number before or after the currency; new_price: the amount
// after «auf», «neuer Preis», «to») and the date: day-first and ISO numbers here, and with a month
// name (date_day_month: day, month, year; date_month_day: month, day, year) read with monthNames.
var (
	sigDMY = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})\.(\d{4}|\d{2})\b`)
	sigISO = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
)

// SubscriptionSignals implements port.SubscriptionMail.
func (r SubscriptionReader) SubscriptionSignals(ctx context.Context, s scope.Scope, f port.SignalFilter) ([]port.SubscriptionSignal, error) {
	words := lex().sql[patSubscriptionWords]
	if words == "" {
		return nil, nil // no pack words: nothing to preselect, no signal to read
	}
	var since any
	if !f.Since.IsZero() {
		since = f.Since
	}
	var out []port.SubscriptionSignal
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.from_name, e.from_addr, e.subject, left(e.body_text, $3), e.internal_at,
				COALESCE(e.kind, ''),
				COALESCE((SELECT x.merchant FROM mail_extractions x WHERE x.email_id = e.id AND x.merchant <> '' ORDER BY x.kind LIMIT 1), '')
			FROM emails e
			WHERE e.owner_id = lh_user_id() AND ($1::timestamptz IS NULL OR e.internal_at >= $1)
			  AND (e.kind IS NULL OR e.kind NOT IN ('offer', 'discount', 'personal', 'shipping', 'payslip_notice'))
			  AND (e.subject || ' ' || left(e.body_text, $3)) ~* $2
			ORDER BY e.internal_at DESC LIMIT $4`, since, words, signalScanBody, maxSignalScan)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var fromName, fromAddr, subject, body, kind, merchant string
			var at time.Time
			if err := rows.Scan(&id, &fromName, &fromAddr, &subject, &body, &at, &kind, &merchant); err != nil {
				return err
			}
			for _, sig := range ReadSignals(subject, body, at) {
				// Bulk mail may announce a price change, but a trial or a promo in a newsletter is an advert.
				if (sig.Kind == port.SignalTrialEnd || sig.Kind == port.SignalPromoEnd) && kind == string(KindNewsletter) {
					continue
				}
				sig.EmailID, sig.Merchant, sig.Subject = id, merchant, truncateRunes(subject, 300)
				sig.SenderDomain = senderDomain(fromAddr)
				sig.Sender = strings.TrimSpace(fromName)
				if sig.Sender == "" {
					sig.Sender = sig.SenderDomain
				}
				sig.Sender = truncateRunes(sig.Sender, 200)
				out = append(out, sig)
			}
		}
		return rows.Err()
	})
	return out, err
}

// EmailText implements port.SubscriptionMail: the caller's own email only.
func (r SubscriptionReader) EmailText(ctx context.Context, s scope.Scope, emailID uuid.UUID) (port.EmailText, error) {
	var out port.EmailText
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT subject, body_text FROM emails WHERE id = $1 AND owner_id = lh_user_id()`, emailID).
			Scan(&out.Subject, &out.Text)
		if errors.Is(err, pgx.ErrNoRows) {
			return port.ErrEmailNotFound
		}
		return err
	})
	return out, err
}

// ReadSignal decides whether an email is subscription news (subject first, then the body) and
// reads the price and date the text gives next to it.
func ReadSignal(subject, body string, receivedAt time.Time) (port.SubscriptionSignal, bool) {
	l := lex()
	trialEnding, trialPromo := l.pattern(patTrialEnding), l.pattern(patTrialPromo)
	for _, text := range []string{subject, body} {
		for _, kind := range signalKinds {
			loc := l.pattern(patSignalPrefix + kind).FindStringIndex(text)
			if loc == nil {
				continue
			}
			sig := port.SubscriptionSignal{Kind: kind, ReceivedAt: receivedAt}
			// The facts are near the words: the window around the match in this text, plus the body
			// when the words were in the subject.
			window := text[max(0, loc[0]-200):min(len(text), loc[1]+400)]
			if text == subject {
				window += "\n" + body[:min(len(body), 1500)]
			}
			if kind == port.SignalTrialEnd && (!trialEnding.MatchString(window) || trialPromo.MatchString(subject+"\n"+window)) {
				continue
			}
			if kind == port.SignalPriceChange {
				sig.Amount = newPrice(window)
			} else if kind != port.SignalCancellation {
				sig.Amount = firstAmount(window)
			}
			day := time.Date(receivedAt.Year(), receivedAt.Month(), receivedAt.Day(), 0, 0, 0, 0, time.UTC)
			sig.EffectiveOn = firstDateFrom(window, day.AddDate(0, 0, -1))
			return sig, true
		}
	}
	return port.SubscriptionSignal{}, false
}

func parseAmount(s string) *decimal.Decimal {
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", "."))
	if err != nil || !d.IsPositive() {
		return nil
	}
	return &d
}

func firstAmount(text string) *decimal.Decimal {
	m := lex().pattern(patSigAmount).FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	return parseAmount(m[1] + m[2])
}

// newPrice prefers the amount after «auf», «neuer Preis», «to»; else the last amount of the window.
func newPrice(text string) *decimal.Decimal {
	l := lex()
	if m := l.pattern(patSigNewPrice).FindStringSubmatch(text); m != nil {
		return parseAmount(m[1] + m[2])
	}
	all := l.pattern(patSigAmount).FindAllStringSubmatch(text, -1)
	if len(all) == 0 {
		return nil
	}
	last := all[len(all)-1]
	return parseAmount(last[1] + last[2])
}

// firstDateFrom returns the earliest-positioned date in text that is not before from.
func firstDateFrom(text string, from time.Time) *time.Time {
	type hit struct {
		pos int
		d   time.Time
	}
	var best *hit
	consider := func(pos, y, m, d int) {
		if y < 100 {
			y += 2000
		}
		t, ok := makeDate(y, m, d)
		if !ok || t.Before(from) || t.After(from.AddDate(3, 0, 0)) {
			return
		}
		if best == nil || pos < best.pos {
			best = &hit{pos, t}
		}
	}
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	for _, m := range sigDMY.FindAllStringSubmatchIndex(text, 10) {
		consider(m[0], atoi(text[m[6]:m[7]]), atoi(text[m[4]:m[5]]), atoi(text[m[2]:m[3]]))
	}
	for _, m := range sigISO.FindAllStringSubmatchIndex(text, 10) {
		consider(m[0], atoi(text[m[2]:m[3]]), atoi(text[m[4]:m[5]]), atoi(text[m[6]:m[7]]))
	}
	month := func(name string) int { return int(monthNames[strings.ToLower(name)]) }
	l := lex()
	for _, m := range l.pattern(patSigDayMonth).FindAllStringSubmatchIndex(text, 10) {
		consider(m[0], atoi(text[m[6]:m[7]]), month(text[m[4]:m[5]]), atoi(text[m[2]:m[3]]))
	}
	for _, m := range l.pattern(patSigMonthDay).FindAllStringSubmatchIndex(text, 10) {
		consider(m[0], atoi(text[m[6]:m[7]]), month(text[m[2]:m[3]]), atoi(text[m[4]:m[5]]))
	}
	if best == nil {
		return nil
	}
	return &best.d
}

// senderDomain is the registrable part of the address's domain («news.netflix.com» → «netflix.com»).
func senderDomain(addr string) string {
	_, dom, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok {
		return ""
	}
	dom = strings.Trim(dom, ">. ")
	parts := strings.Split(dom, ".")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, ".")
}
