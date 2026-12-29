package subscriptions

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func mustJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// RefreshResult says what one detection run did.
type RefreshResult struct {
	Detected int // new subscriptions
	Updated  int
	Events   int // new anomalies and deadlines
	Signals  int // mail signals seen
	Merged   int // duplicates merged into another subscription
	Unmerged int // earlier automatic merges the current rule no longer makes, undone
	Linked   int // contract documents linked to their subscriptions
}

// minNewConfidence is the confidence a new series needs to be suggested.
const minNewConfidence = 0.45

// recentDays: anomalies older than this when first seen are history, not alarms.
const recentDays = 45

// signalMonths is how far back mail is scanned for subscription news.
const signalMonths = 18

// series is a group of the caller's bookings to one payee.
type series struct {
	Series
	label    string
	shared   bool
	account  uuid.UUID
	creditor string
	mandate  string
	cats     map[string]int
	byID     map[uuid.UUID]bool // booking id → shared
	origin   Origin
}

// candidate is a finding with what persisting it needs.
type candidate struct {
	Finding
	label    string
	vis      scope.Visibility
	account  *uuid.UUID
	creditor string
	mandate  string
	category Category
	origin   Origin
	pointVis map[uuid.UUID]scope.Visibility
}

// Refresh is the detection run of one member, in their scope: it reads their bookings (and the
// receipts linked to them) and their mail receipts, finds recurring payments, stores them with
// their charges, raises anomalies and deadlines, and reads subscription news from their mail. It is
// idempotent: the event handler, the daily job (which also backfills after a deploy) and «check
// now» all just run it.
func (s *Service) Refresh(ctx context.Context, sc scope.Scope) (RefreshResult, error) {
	var res RefreshResult
	today := s.today()
	var bookings []finport.Booking
	if s.bookings != nil {
		var err error
		if bookings, err = s.bookings.Bookings(ctx, sc, finport.BookingFilter{}); err != nil {
			return res, fmt.Errorf("bookings: %w", err)
		}
	}
	var payables []mailport.Payable
	if s.payables != nil {
		var err error
		payables, err = s.payables.Payables(ctx, sc, mailport.PayableFilter{OwnOnly: true,
			Kinds: []string{mailport.PayableReceipt, mailport.PayableInvoice}})
		if err != nil {
			return res, fmt.Errorf("payables: %w", err)
		}
	}
	var signals []mailport.SubscriptionSignal
	if s.mail != nil {
		var err error
		if signals, err = s.mail.SubscriptionSignals(ctx, sc, mailport.SignalFilter{Since: today.AddDate(0, -signalMonths, 0)}); err != nil {
			return res, fmt.Errorf("mail signals: %w", err)
		}
	}
	cands, ownIDs := buildCandidates(sc.UserID, bookings, payables, today)
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r := &run{s: s, tx: tx, sc: sc, today: today, res: &res, law: s.contractLaw(ctx, sc)}
		locale, err := userLocale(ctx, tx)
		if err != nil {
			return err
		}
		r.locale = locale
		if err := r.persist(ctx, cands, ownIDs); err != nil {
			return err
		}
		if err := r.receiptSignals(ctx, bookings, payables); err != nil {
			return err
		}
		// Duplicates (bank and mail, or two bank routes of one merchant) become one before mail
		// news is linked and alerts are raised.
		if err := r.autoMerge(ctx); err != nil {
			return err
		}
		if err := r.mailSignals(ctx, signals); err != nil {
			return err
		}
		// Contract documents find their subscriptions; a new contract of one without terms has them
		// read in the background (a suggestion to review).
		links, err := r.linkContracts(ctx)
		if err != nil {
			return err
		}
		for _, l := range links {
			sub, err := getSub(ctx, tx, l.SubID, false)
			if err != nil {
				return err
			}
			if err := s.queueTerms(ctx, tx, sc, sub, l.DocID); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, KindUpdated, SubjectSubscription, l.SubID, sc, scope.Private, "ingest",
				map[string]string{"change": "document"}); err != nil {
				return err
			}
		}
		res.Linked = len(links)
		// Introductory prices (promo.go) before upkeep: an agreed price step is not alarmed twice.
		if err := r.promos(ctx, signals, bookings); err != nil {
			return err
		}
		return r.upkeep(ctx)
	})
	if err != nil {
		return res, err
	}
	res.Signals = len(signals)
	return res, nil
}

// buildCandidates groups the caller's own payments into series and runs the detector, then does
// the same for mail receipts and invoices no visible booking paid.
func buildCandidates(me uuid.UUID, bookings []finport.Booking, payables []mailport.Payable, today time.Time) ([]candidate, map[uuid.UUID]bool) {
	pay := map[uuid.UUID]mailport.Payable{}
	for _, p := range payables {
		pay[p.ID] = p
	}
	linked := map[uuid.UUID]bool{}
	ownIDs := map[uuid.UUID]bool{}
	groups := map[string]*series{}
	var order []string
	for _, b := range bookings {
		for _, l := range b.Payables {
			linked[l.ExtractionID] = true
		}
		if b.OwnerID != me {
			continue
		}
		ownIDs[b.ID] = true
		if !b.Amount.IsNegative() || b.IsTransfer || (b.Currency != "" && b.Currency != "EUR") {
			continue
		}
		via := ""
		for _, l := range b.Payables {
			// A shared booking is named only by a shared receipt: the private one names it for its
			// owner through a private signal instead.
			if p, ok := pay[l.ExtractionID]; ok && p.Merchant != "" && (!b.Shared || l.Shared) {
				via = p.Merchant
				break
			}
		}
		key, label, strong, ok := SeriesKey(BookingIn{Name: b.Name, CreditorID: b.CreditorID, MandateRef: b.MandateRef,
			IBAN: b.CounterpartyIBAN, MerchantKey: b.MerchantKey, MerchantName: b.MerchantName, Purpose: b.Purpose, ViaMerchant: via})
		if !ok || (!strong && skippedCategory(b.CategoryKey)) {
			continue
		}
		prefix := "p|"
		if b.Shared {
			prefix = "h|"
		}
		key = prefix + key
		g := groups[key]
		if g == nil {
			g = &series{Series: Series{Key: key, Strong: strong}, label: label, shared: b.Shared, cats: map[string]int{},
				byID: map[uuid.UUID]bool{}, origin: OriginBank}
			groups[key] = g
			order = append(order, key)
		}
		g.Points = append(g.Points, Point{ID: b.ID, Date: day(b.BookingDate), Amount: b.Amount.Neg()})
		g.account, g.creditor, g.mandate, g.label = b.AccountID, b.CreditorID, b.MandateRef, label
		g.cats[b.CategoryKey]++
		g.byID[b.ID] = b.Shared
	}
	var out []candidate
	bankNames := map[string]bool{}
	for _, k := range order {
		g := groups[k]
		for _, f := range Detect(g.Series, today) {
			c := candidate{Finding: f, label: g.label, vis: scope.Private, creditor: g.creditor, mandate: g.mandate,
				origin: OriginBank, pointVis: map[uuid.UUID]scope.Visibility{}}
			if g.shared {
				c.vis = scope.Household
			}
			acc := g.account
			c.account = &acc
			c.category = GuessCategory(g.label, topKey(g.cats))
			for _, p := range f.Points {
				c.pointVis[p.ID] = visOf(g.byID[p.ID])
			}
			out = append(out, c)
			bankNames[normalizeName(strings.Split(g.label, " · ")[0])] = true
		}
	}
	// Mail: receipts and invoices with no booking (paid by card, PayPal or an account lifeholder
	// does not see), by merchant.
	mailGroups := map[string]*series{}
	var mailOrder []string
	// The invoice and the payment receipt of one charge (or two mails of one order) are one point.
	twins := map[string][]mailport.Payable{}
	sorted := slices.Clone(payables)
	slices.SortStableFunc(sorted, func(a, b mailport.Payable) int {
		da, db := a.Date(), b.Date()
		switch {
		case da == nil || db == nil:
			return cmp.Compare(nilDate(da), nilDate(db))
		default:
			return da.Compare(*db)
		}
	})
	for _, p := range sorted {
		if linked[p.ID] || p.Merchant == "" || !p.Total.IsPositive() || p.Date() == nil {
			continue
		}
		// Receipts of a merchant the bank already shows are its charges, except on a platform: the
		// yearly membership mail names may be another creator than the monthly ones at the bank (the
		// merge step joins a receipt series that is the same subscription).
		n := normalizeName(p.Merchant)
		if n == "" || (bankNames[n] && platformOf(p.Merchant) == "") {
			continue
		}
		key := "mail:" + n
		g := mailGroups[key]
		if g == nil {
			g = &series{Series: Series{Key: key}, label: clean(p.Merchant), shared: true, byID: map[uuid.UUID]bool{}, origin: OriginMail}
			mailGroups[key] = g
			mailOrder = append(mailOrder, key)
		}
		if slices.ContainsFunc(twins[key], func(q mailport.Payable) bool { return mailTwin(q, p) }) {
			continue // the earlier mail of the pair stands for the charge
		}
		twins[key] = append(twins[key], p)
		g.Points = append(g.Points, Point{ID: p.ID, Date: day(*p.Date()), Amount: p.Total})
		g.byID[p.ID] = p.Visibility == scope.Household
	}
	for _, k := range mailOrder {
		g := mailGroups[k]
		for _, f := range Detect(g.Series, today) {
			c := candidate{Finding: f, label: g.label, vis: scope.Household, origin: OriginMail,
				category: GuessCategory(g.label, ""), pointVis: map[uuid.UUID]scope.Visibility{}}
			for _, p := range f.Points {
				c.pointVis[p.ID] = visOf(g.byID[p.ID])
				if !g.byID[p.ID] {
					c.vis = scope.Private // one private receipt keeps the subscription private
				}
			}
			out = append(out, c)
		}
	}
	return out, ownIDs
}

func nilDate(d *time.Time) int {
	if d == nil {
		return 1
	}
	return 0
}

// mailTwinDays is how far apart an invoice and its payment receipt may be dated.
const mailTwinDays = 10

// mailTwin reports whether b (dated on or after a) is another mail of a's charge: the same amount
// within mailTwinDays, and an invoice next to a receipt or the same order reference. Two separate
// orders at one price stay two charges.
func mailTwin(a, b mailport.Payable) bool {
	da, db := a.Date(), b.Date()
	if da == nil || db == nil || !a.Total.Equal(b.Total) {
		return false
	}
	if gap := day(*db).Sub(day(*da)); gap < 0 || gap > mailTwinDays*24*time.Hour {
		return false
	}
	kinds := (a.Kind == mailport.PayableInvoice && b.Kind == mailport.PayableReceipt) ||
		(a.Kind == mailport.PayableReceipt && b.Kind == mailport.PayableInvoice)
	ref := strings.TrimSpace(a.OrderRef) != "" && strings.EqualFold(strings.TrimSpace(a.OrderRef), strings.TrimSpace(b.OrderRef))
	return kinds || ref
}

func visOf(shared bool) scope.Visibility {
	if shared {
		return scope.Household
	}
	return scope.Private
}

func topKey(m map[string]int) string {
	best, n := "", 0
	for k, v := range m {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

// run is one Refresh transaction.
type run struct {
	s      *Service
	tx     pgx.Tx
	sc     scope.Scope
	today  time.Time
	locale string
	res    *RefreshResult
	// law is the household's consumer-contract law (nil: the terms as stated, no price right).
	law contractlaw.Law
	// supplyEnds: utility contracts' last supply day per subscription, read once per run (nil: not yet).
	supplyEnds map[uuid.UUID]time.Time
	// utilityLinked: the subscriptions a utility contract is linked to, read once per run (nil: not yet).
	utilityLinked map[uuid.UUID]bool
}

// utilityContract reports a subscription a utility contract is linked to: its price changes are the utilities'
// (price steps, the price_change alert, §9.71), so no price_changed to-do here.
func (r *run) utilityContract(ctx context.Context, id uuid.UUID) bool {
	if r.s.supplyEnds == nil {
		return false
	}
	if r.utilityLinked == nil {
		m, err := r.s.supplyEnds.LinkedSubscriptions(ctx, r.sc)
		if err != nil {
			r.s.logger.WarnContext(ctx, "subscriptions: reading utility-linked subscriptions", "err", err)
			m = nil
		}
		if m == nil {
			m = map[uuid.UUID]bool{}
		}
		r.utilityLinked = m
	}
	return r.utilityLinked[id]
}

// utilitySupplyEnd is the last supply day of a utility contract linked to the subscription (ok false: none).
func (r *run) utilitySupplyEnd(ctx context.Context, id uuid.UUID) (time.Time, bool) {
	if r.s.supplyEnds == nil {
		return time.Time{}, false
	}
	if r.supplyEnds == nil {
		m, err := r.s.supplyEnds.SupplyEnds(ctx, r.sc)
		if err != nil {
			r.s.logger.WarnContext(ctx, "subscriptions: reading utility supply ends", "err", err)
			m = nil
		}
		if m == nil {
			m = map[uuid.UUID]time.Time{}
		}
		r.supplyEnds = m
	}
	t, ok := r.supplyEnds[id]
	return t, ok
}

type ownSub struct {
	id      uuid.UUID
	key     string
	origin  Origin
	status  Status
	vis     scope.Visibility
	name    string
	amount  decimal.Decimal
	charges map[uuid.UUID]bool // transaction or extraction ids
}

// persist matches candidates to the caller's stored subscriptions (by shared charges first, then
// by key, then a manual one of the same name and amount) and writes them.
func (r *run) persist(ctx context.Context, cands []candidate, ownIDs map[uuid.UUID]bool) error {
	rows, err := r.tx.Query(ctx, `SELECT s.id, COALESCE(s.detect_key, ''), s.origin, s.status, s.visibility, s.name, s.amount::text,
			COALESCE(array_agg(COALESCE(c.transaction_id, c.extraction_id)) FILTER (WHERE c.id IS NOT NULL), '{}')
		FROM subscriptions s LEFT JOIN subscription_charges c ON c.subscription_id = s.id
		WHERE s.owner_id = lh_user_id() GROUP BY s.id ORDER BY s.created_at, s.id`)
	if err != nil {
		return err
	}
	var own []*ownSub
	for rows.Next() {
		o := &ownSub{charges: map[uuid.UUID]bool{}}
		var amount, vis string
		var ids []uuid.UUID
		if err := rows.Scan(&o.id, &o.key, &o.origin, &o.status, &vis, &o.name, &amount, &ids); err != nil {
			rows.Close()
			return err
		}
		o.amount, _ = decimal.NewFromString(amount)
		o.vis = scope.Visibility(vis)
		for _, id := range ids {
			o.charges[id] = true
		}
		own = append(own, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	byKey := map[string]*ownSub{}
	for _, o := range own {
		if o.key != "" {
			byKey[o.key] = o
		}
	}
	// The strongest candidates claim first.
	sort.SliceStable(cands, func(i, j int) bool { return len(cands[i].Points) > len(cands[j].Points) })
	claimed := map[uuid.UUID]bool{}
	for _, c := range cands {
		var match *ownSub
		best := 0
		for _, o := range own {
			if claimed[o.id] || o.origin != c.origin && o.origin != OriginManual || !o.accepts(c) {
				continue
			}
			n := 0
			for _, p := range c.Points {
				if o.charges[p.ID] {
					n++
				}
			}
			if n > best {
				match, best = o, n
			}
		}
		if match == nil {
			if o := byKey[c.Key]; o != nil && !claimed[o.id] && o.accepts(c) {
				match = o
			}
		}
		if match == nil {
			for _, o := range own {
				if !claimed[o.id] && o.origin == OriginManual && o.key == "" && o.accepts(c) && sameName(o.name, c.label) &&
					relDiff(o.amount, c.Amount) <= 0.2 {
					match = o
					break
				}
			}
		}
		if match == nil {
			// A part split off a stored subscription is kept even when it has stopped (one of two
			// creators an earlier run held for one, cancelled since): its charges are the stored
			// one's history and must not vanish from it.
			status, split := splitStatus(own, c)
			if !split && (c.Lapsed || c.Confidence < minNewConfidence) {
				continue
			}
			id, err := r.insert(ctx, c, status)
			if err != nil {
				return err
			}
			claimed[id] = true
			r.res.Detected++
			continue
		}
		claimed[match.id] = true
		// Keep the key unless another subscription holds it.
		key := c.Key
		if o := byKey[key]; o != nil && o.id != match.id {
			key = match.key
		}
		if err := r.update(ctx, match.id, key, c); err != nil {
			return err
		}
		r.res.Updated++
	}
	// Charges of bookings that are gone (account deleted, or no longer the caller's).
	ids := make([]uuid.UUID, 0, len(ownIDs))
	for id := range ownIDs {
		ids = append(ids, id)
	}
	_, err = r.tx.Exec(ctx, `DELETE FROM subscription_charges WHERE owner_id = lh_user_id() AND source = 'bank'
		AND NOT (transaction_id = ANY($1))`, ids)
	return err
}

// splitStatus is the status of a new subscription split off a stored one (two creators an earlier
// run held for one), and whether it is one. The person's decision about the stored one holds for
// both: a confirmed one's other half is confirmed and an ignored one's stays ignored (never
// resurrected as a suggestion); a half that has stopped ends as cancelled on its last charge, the
// way a suggestion ends (unless ignored). The stored one is the subscription of the candidate's
// origin that holds most of its charges; anything else is a new suggestion.
func splitStatus(own []*ownSub, c candidate) (Status, bool) {
	var donor *ownSub
	best := 0
	for _, o := range own {
		if o.origin != c.origin {
			continue
		}
		n := 0
		for _, p := range c.Points {
			if o.charges[p.ID] {
				n++
			}
		}
		if n > best {
			donor, best = o, n
		}
	}
	if donor == nil || best*2 < len(c.Points) {
		return StatusSuggested, false
	}
	switch {
	case donor.status == StatusIgnored:
		return StatusIgnored, true
	case c.Lapsed:
		return StatusCancelled, true
	case donor.status == StatusActive:
		return StatusActive, true
	}
	return StatusSuggested, true
}

// accepts reports whether a candidate may be attached to the stored subscription. A detected one
// follows its payments' visibility, but a manual one keeps the visibility its owner chose: a shared
// manual subscription must never take on private payments (their payee, account, dates and
// anomalies would reach the spouse through it), so it takes shared candidates only.
func (o *ownSub) accepts(c candidate) bool {
	return o.origin != OriginManual || o.vis != scope.Household || c.vis == scope.Household
}

// genericNameWords say nothing about who a company is on their own: regions, "German", payment
// processors, and mail sender boilerplate.
var genericNameWords = map[string]bool{
	"deutsche": true, "deutscher": true, "deutsches": true, "deutschland": true, "german": true, "germany": true,
	"berliner": true, "berlin": true, "hamburger": true, "muenchner": true, "koelner": true, "stadtwerke": true,
	"bank": true, "versicherung": true, "service": true, "services": true, "kundenservice": true, "kundenbetreuung": true,
	"support": true, "billing": true, "rechnung": true, "abrechnung": true, "account": true, "kundenkonto": true,
	"customer": true, "team": true, "info": true, "noreply": true, "reply": true, "mail": true, "news": true,
	"newsletter": true, "online": true, "shop": true, "store": true, "the": true, "und": true, "and": true,
	"der": true, "die": true, "das": true, "mein": true, "dein": true, "ihr": true, "your": true,
	"paypal": true, "klarna": true, "visa": true, "mastercard": true, "sumup": true, "stripe": true, "adyen": true,
}

// specificWords are a name's normalised words of three letters or more that are not generic.
func specificWords(s string) []string {
	var out []string
	for _, w := range strings.Fields(normalizeName(s)) {
		if len(w) >= 3 && !genericNameWords[w] && !identityNoise[w] {
			out = append(out, w)
		}
	}
	return out
}

// nameScore says how well two names agree: the number of specific words they share, when every
// specific word of the name with fewer of them appears in the other; 0 otherwise. Generic words
// («Deutsche», «Berliner», «PayPal», «Kundenservice») neither match nor block: «Telekom» and
// «Telekom Kundenservice» match «Deutsche Telekom», «Deutsche Bahn» does not.
//
// Two names of one well-known brand (identity.go: «Anthropic, PBC» and «ANTHROPIC* CLAUDE SUB»)
// score 3; legal forms, regions and descriptor noise («PBC», «EMEA», «SUB») are not specific.
func nameScore(a, b string) int {
	if ba := brandOf(a); ba != "" && ba == brandOf(b) {
		return 3
	}
	wa, wb := specificWords(a), specificWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	if len(wa) > len(wb) {
		wa, wb = wb, wa
	}
	long := map[string]bool{}
	for _, w := range wb {
		long[w] = true
	}
	for _, w := range wa {
		if !long[w] {
			return 0
		}
	}
	return len(wa)
}

// sameName reports whether two names name the same company (nameScore > 0).
func sameName(a, b string) bool { return nameScore(a, b) > 0 }

func (r *run) insert(ctx context.Context, c candidate, status Status) (uuid.UUID, error) {
	var id uuid.UUID
	err := r.tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, status, origin, detect_key, name,
			merchant, creditor_id, mandate_ref, category, account_id, amount, currency, cadence, variable, confidence,
			first_charge, last_charge, next_charge, cancelled_on)
		VALUES ($1, $2, $3, $18, $4, $5, $6, $6, $7, $8, $9, $10, $11::numeric, 'EUR', $12, $13, $14, $15, $16, $17,
			CASE WHEN $18 = 'cancelled' THEN $16::date END)
		RETURNING id`, r.sc.UserID, r.sc.HouseholdID, string(c.vis), string(c.origin), c.Key, c.label, nullText(c.creditor),
		nullText(c.mandate), string(c.category), c.account, c.Amount.StringFixed(2), string(c.Cadence), c.Variable, c.Confidence,
		c.First, c.Last, c.Next, string(status)).Scan(&id)
	if err != nil {
		return uuid.Nil, err
	}
	if err := r.syncCharges(ctx, id, c); err != nil {
		return uuid.Nil, err
	}
	return id, r.s.publish(ctx, r.tx, KindDetected, SubjectSubscription, id, r.sc, c.vis, "ingest",
		map[string]any{"cadence": c.Cadence, "confidence": c.Confidence, "origin": c.origin})
}

func (r *run) update(ctx context.Context, id uuid.UUID, key string, c candidate) error {
	if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET detect_key = NULLIF($2, ''), visibility = CASE WHEN origin = 'manual'
				THEN visibility ELSE $3 END,
			name = CASE WHEN name_manual THEN name ELSE $4 END, merchant = $4, creditor_id = $5, mandate_ref = $6,
			category = CASE WHEN category_manual THEN category ELSE $7 END, account_id = COALESCE($8, account_id),
			amount = CASE WHEN amount_manual THEN amount ELSE $9::numeric END,
			cadence = CASE WHEN cadence_manual THEN cadence ELSE $10 END, variable = $11, confidence = $12,
			first_charge = $13, last_charge = $14, next_charge = $15,
			-- A suggestion whose payments stopped ends by itself (on its last charge); if they start
			-- again it is suggested anew. A person's own «cancelled» (dated the day they set it) stays.
			status = CASE WHEN status = 'suggested' AND $16 THEN 'cancelled'
				WHEN status = 'cancelled' AND origin <> 'manual' AND NOT $16 AND cancelled_on = last_charge
					AND $14::date > last_charge THEN 'suggested' ELSE status END,
			cancelled_on = CASE WHEN status = 'suggested' AND $16 THEN $14::date
				WHEN status = 'cancelled' AND origin <> 'manual' AND NOT $16 AND cancelled_on = last_charge
					AND $14::date > last_charge THEN NULL ELSE cancelled_on END
		WHERE id = $1`, id, key, string(c.vis), c.label, nullText(c.creditor), nullText(c.mandate), string(c.category), c.account,
		c.Amount.StringFixed(2), string(c.Cadence), c.Variable, c.Confidence, c.First, c.Last, c.Next, c.Lapsed); err != nil {
		return err
	}
	if err := followVisibility(ctx, r.tx, id); err != nil {
		return err
	}
	// The participants follow at once (their names and IBANs are the subscription's personal data);
	// bank payments keep theirs until the pool run sees the bookings.
	if err := r.s.followPoolVisibility(ctx, r.tx, r.sc, id, nil); err != nil {
		return err
	}
	return r.syncCharges(ctx, id, c)
}

// syncCharges makes the stored charges the candidate's points, each with its source's visibility.
func (r *run) syncCharges(ctx context.Context, id uuid.UUID, c candidate) error {
	ids := make([]uuid.UUID, len(c.Points))
	for i, p := range c.Points {
		ids[i] = p.ID
	}
	col, source := "transaction_id", "bank"
	if c.origin == OriginMail {
		col, source = "extraction_id", "mail"
	}
	if _, err := r.tx.Exec(ctx, `DELETE FROM subscription_charges WHERE subscription_id = $1 AND owner_id = lh_user_id()
		AND NOT (`+col+` = ANY($2))`, id, ids); err != nil {
		return err
	}
	for _, p := range c.Points {
		if _, err := r.tx.Exec(ctx, `INSERT INTO subscription_charges (owner_id, household_id, visibility, subscription_id, source,
				`+col+`, charged_on, amount, currency)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, 'EUR')
			ON CONFLICT (subscription_id, `+col+`) DO UPDATE SET visibility = EXCLUDED.visibility, charged_on = EXCLUDED.charged_on,
				amount = EXCLUDED.amount`,
			r.sc.UserID, r.sc.HouseholdID, string(c.pointVis[p.ID]), id, source, p.ID, p.Date, p.Amount.StringFixed(2)); err != nil {
			return err
		}
	}
	// A private subscription (a manual one the detector attached to) keeps its charges private.
	_, err := r.tx.Exec(ctx, `UPDATE subscription_charges c SET visibility = 'private' FROM subscriptions s
		WHERE s.id = c.subscription_id AND c.subscription_id = $1 AND s.visibility = 'private' AND c.visibility <> 'private'`, id)
	return err
}

// receiptSignals stores what the caller's receipts say about their subscriptions, as signals with
// the receipt's visibility: the merchant behind a processor booking (a private receipt names a
// shared PayPal subscription for its owner only), and the product inside a platform subscription
// (the creator on Patreon, the app on the App Store: productOf), read back for the caller only
// (productColumn). Receipts count when linked to a bank charge of a visible subscription or when
// they are a mail subscription's own charges.
func (r *run) receiptSignals(ctx context.Context, bookings []finport.Booking, payables []mailport.Payable) error {
	pay := map[uuid.UUID]mailport.Payable{}
	for _, p := range payables {
		pay[p.ID] = p
	}
	byTx := map[uuid.UUID][]finport.LinkedPayable{}
	var txIDs []uuid.UUID
	for _, b := range bookings {
		for _, l := range b.Payables {
			if _, mine := pay[l.ExtractionID]; mine {
				byTx[b.ID] = append(byTx[b.ID], l)
			}
		}
		if len(byTx[b.ID]) > 0 {
			txIDs = append(txIDs, b.ID)
		}
	}
	payIDs := make([]uuid.UUID, 0, len(payables))
	for _, p := range payables {
		payIDs = append(payIDs, p.ID)
	}
	if len(txIDs) == 0 && len(payIDs) == 0 {
		return nil
	}
	rows, err := r.tx.Query(ctx, `SELECT COALESCE(c.transaction_id, c.extraction_id), c.source = 'bank', c.subscription_id,
			COALESCE(s.detect_key, '') ~ '^[ph]\|via:', s.merchant, s.name
		FROM subscription_charges c JOIN subscriptions s ON s.id = c.subscription_id
		WHERE (c.source = 'bank' AND c.transaction_id = ANY($1)) OR (c.source = 'mail' AND c.extraction_id = ANY($2))
		ORDER BY c.subscription_id, c.id`, txIDs, payIDs)
	if err != nil {
		return err
	}
	type link struct {
		id             uuid.UUID
		bank           bool
		sub            uuid.UUID
		via            bool
		merchant, name string
	}
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (link, error) {
		var l link
		err := row.Scan(&l.id, &l.bank, &l.sub, &l.via, &l.merchant, &l.name)
		return l, err
	})
	if err != nil {
		return err
	}
	for _, l := range links {
		var ps []mailport.Payable
		if l.bank {
			for _, lp := range byTx[l.id] {
				ps = append(ps, pay[lp.ExtractionID])
			}
		} else if p, ok := pay[l.id]; ok {
			ps = append(ps, p)
		}
		for _, p := range ps {
			if p.Merchant == "" || p.Date() == nil {
				continue
			}
			product := ""
			if l.via || platformOf(p.Merchant) != "" || platformOf(l.merchant) != "" || platformOf(l.name) != "" {
				product = productOf(p, firstNonEmpty(p.Merchant, l.merchant))
			}
			// A plain receipt of a named subscription says nothing new: only a processor's merchant
			// or a product is worth a signal.
			if !l.via && product == "" {
				continue
			}
			if _, err := r.tx.Exec(ctx, `INSERT INTO subscription_signals (owner_id, household_id, visibility, subscription_id,
					source, source_id, kind, sender, subject, received_on, amount)
				VALUES ($1, $2, $3, $4, 'extraction', $5, 'receipt', $6, $7, $8, $9::numeric)
				ON CONFLICT (owner_id, source, source_id, kind) DO UPDATE SET visibility = EXCLUDED.visibility,
					subscription_id = CASE WHEN subscription_signals.manual THEN subscription_signals.subscription_id
						ELSE EXCLUDED.subscription_id END, sender = EXCLUDED.sender, subject = EXCLUDED.subject,
					amount = EXCLUDED.amount`,
				r.sc.UserID, r.sc.HouseholdID, string(p.Visibility), l.sub, p.ID, clean(p.Merchant), product, *p.Date(),
				p.Total.StringFixed(2)); err != nil {
				return err
			}
		}
	}
	return nil
}

// visibleSub is what linking a mail signal needs.
type visibleSub struct {
	id      uuid.UUID
	owner   uuid.UUID
	vis     scope.Visibility
	status  Status
	name    string
	merch   string
	amount  decimal.Decimal
	cadence Cadence
}

// mailSignals stores the caller's mail signals (always private), links them to a visible
// subscription by name, and acts on them: a price change on a running subscription is an event,
// a trial that ends soon a to-do.
func (r *run) mailSignals(ctx context.Context, sigs []mailport.SubscriptionSignal) error {
	if len(sigs) == 0 {
		return nil
	}
	rows, err := r.tx.Query(ctx, `SELECT id, owner_id, visibility, status, name, merchant, amount::text, cadence FROM subscriptions
		WHERE status <> 'ignored' AND merged_into IS NULL ORDER BY (owner_id = lh_user_id()) DESC, (status = 'active') DESC, created_at, id`)
	if err != nil {
		return err
	}
	subs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (visibleSub, error) {
		var v visibleSub
		var vis, status, amount, cadence string
		if err := row.Scan(&v.id, &v.owner, &vis, &status, &v.name, &v.merch, &amount, &cadence); err != nil {
			return v, err
		}
		v.vis, v.status, v.cadence = scope.Visibility(vis), Status(status), Cadence(cadence)
		v.amount, err = decimal.NewFromString(amount)
		return v, err
	})
	if err != nil {
		return err
	}
	for _, g := range sigs {
		// The best-named subscription wins; on a tie the order above (mine, active, oldest) decides,
		// so the link is the same on every run.
		var subID *uuid.UUID
		var sub *visibleSub
		best, ties := 0, 0
		for i := range subs {
			x := &subs[i]
			n := matchScore([]string{x.name, x.merch}, g.Merchant, g.Sender, strings.Split(g.SenderDomain, ".")[0])
			switch {
			case n > best:
				subID, sub, best, ties = &x.id, x, n, 1
			case n == best && n > 0:
				ties++
			}
		}
		// Mail of a platform with several subscriptions (two creators on Patreon) names the platform,
		// not which of them: it stays unlinked for the person to link (a price change of one creator
		// must not land on another).
		if ties > 1 && sub != nil && (platformOf(sub.name) != "" || platformOf(sub.merch) != "") {
			subID, sub = nil, nil
		}
		received := day(g.ReceivedAt)
		var amount any
		if g.Amount != nil {
			amount = g.Amount.StringFixed(2)
		}
		var id uuid.UUID
		var inserted, taskDone bool
		var linked *uuid.UUID
		err := r.tx.QueryRow(ctx, `INSERT INTO subscription_signals (owner_id, household_id, visibility, subscription_id, source,
				source_id, kind, sender, subject, received_on, amount, effective_on)
			VALUES ($1, $2, 'private', $3, 'email', $4, $5, $6, $7, $8, $9::numeric, $10)
			ON CONFLICT (owner_id, source, source_id, kind) DO UPDATE SET
				subscription_id = CASE WHEN subscription_signals.manual THEN subscription_signals.subscription_id
					ELSE EXCLUDED.subscription_id END,
				sender = EXCLUDED.sender, subject = EXCLUDED.subject, amount = EXCLUDED.amount, effective_on = EXCLUDED.effective_on
			RETURNING id, (xmax = 0), task_created, subscription_id`,
			r.sc.UserID, r.sc.HouseholdID, subID, g.EmailID, g.Kind, clean(firstNonEmpty(g.Merchant, g.Sender)),
			truncateRunes(g.Subject, 300), received, amount, nullDate(g.EffectiveOn)).Scan(&id, &inserted, &taskDone, &linked)
		if err != nil {
			return err
		}
		if inserted {
			if err := r.s.publish(ctx, r.tx, KindSignalFound, SubjectSignal, id, r.sc, scope.Private, "ingest",
				map[string]string{"kind": g.Kind}); err != nil {
				return err
			}
		}
		if linked == nil {
			sub = nil
		} else if sub == nil || sub.id != *linked {
			sub = nil
			for i := range subs {
				if subs[i].id == *linked {
					sub = &subs[i]
				}
			}
		}
		switch g.Kind {
		case mailport.SignalPriceChange:
			if sub == nil || !sub.status.Counts() || g.Amount == nil || !g.Amount.GreaterThan(sub.amount) || r.utilityContract(ctx, sub.id) {
				continue
			}
			on := received
			if g.EffectiveOn != nil {
				on = day(*g.EffectiveOn)
			}
			old, nw := sub.amount, *g.Amount
			if err := r.raise(ctx, sub.id, scope.Private, sub.name, Anomaly{Kind: EvPriceChanged, On: on, Old: &old, New: &nw}, "mail"); err != nil {
				return err
			}
		case mailport.SignalTrialEnd:
			if taskDone || g.EffectiveOn == nil || day(*g.EffectiveOn).Before(r.today) {
				continue
			}
			if err := r.trialTask(ctx, id, firstNonEmpty(g.Merchant, g.Sender), day(*g.EffectiveOn)); err != nil {
				return err
			}
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// matchScore is the best nameScore between the subscription's names and the mail's names.
func matchScore(names []string, mail ...string) int {
	best := 0
	for _, n := range names {
		for _, m := range mail {
			if strings.TrimSpace(m) != "" {
				best = max(best, nameScore(n, m))
			}
		}
	}
	return best
}

// trialTask: «the free trial of X ends on …» becomes a private to-do the day before, and a
// trial_ending event on the signal.
func (r *run) trialTask(ctx context.Context, signalID uuid.UUID, sender string, ends time.Time) error {
	if _, err := r.tx.Exec(ctx, `UPDATE subscription_signals SET task_created = true WHERE id = $1`, signalID); err != nil {
		return err
	}
	days := int(ends.Sub(r.today).Hours() / 24)
	if err := r.s.publish(ctx, r.tx, KindTrialEnding, SubjectSignal, signalID, r.sc, scope.Private, "ingest",
		map[string]any{"cancel_by": ends.Format(time.DateOnly), "days_left": days}); err != nil {
		return err
	}
	if r.s.tasks == nil {
		return nil
	}
	due := ends.AddDate(0, 0, -1)
	if due.Before(r.today) {
		due = r.today
	}
	title := fmt.Sprintf("Пробный период %s заканчивается %s: отменить, если не нужно", sender, ends.Format("02.01.2006"))
	notes := "Иначе начнутся платные списания. Подписка найдена в почте."
	if r.locale != "ru" {
		title = fmt.Sprintf("%s trial ends on %s: cancel unless you want to keep it", sender, ends.Format("2 Jan 2006"))
		notes = "Paid charges start afterwards. Found in your mail."
	}
	_, _, err := r.s.tasks.CreateTask(ctx, r.sc, tasksport.NewTask{Title: truncateRunes(title, 200), Notes: notes, Due: &due,
		SourceKind: SubjectSignal, SourceID: signalID, DedupeKey: "subscriptions.trial:" + signalID.String(), Visibility: scope.Private})
	return err
}
