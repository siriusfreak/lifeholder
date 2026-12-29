package subscriptions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	utilport "github.com/siriusfreak/lifeholder/internal/utilities/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Promo and intro-price expiry (backlog item 8, ARCHITECTURE.md §9.29).
//
// A subscription may run at an introductory price that ends («die ersten 6 Monate 19,95 €, danach
// 49,95 €») or promise a Neukundenbonus. The facts come from the caller's own mail (the promo_end
// signal, always private, §9.11), from a contract document linked to the subscription (the link's
// visibility) or from a person (shared with a shared subscription unless kept private). Each member
// keeps at most one promo per subscription and source; the run of the promo's owner opens the
// to-dos: six weeks before the promo ends (or by the Kündigung deadline when that comes first),
// once the regular price shows up in the charges, and for the bonus when it is due and not
// credited. The spouse never sees a promo read from the other's mail: on a shared subscription they
// keep the bank's neutral facts (the charges and a price step).

// Promo sources and statuses.
const (
	PromoEmail    = "email"
	PromoDocument = "document"
	PromoManual   = "manual"

	PromoRunning   = "running"
	PromoEnded     = "ended"
	PromoDismissed = "dismissed"
)

// Promo event kinds.
const (
	// KindPromoEnding: the expiry to-do was opened; payload: promo_until, days_left.
	KindPromoEnding = "subscription.promo_ending"
	// KindPromoEnded: the regular price showed up in the charges; payload: on.
	KindPromoEnded = "subscription.promo_ended"
	// KindPromoBonusExpected: a Neukundenbonus is due; payload: expected_on. The receivables
	// module (backlog item 7) is to take it over as money owed to the household.
	KindPromoBonusExpected = "subscription.promo_bonus_expected"
)

// promoKindSpecs declares the promo kinds for the event catalog (KindSpecs appends them).
func promoKindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindPromoEnding, SubjectKind: SubjectSubscription, Description: "an introductory price ends soon; payload: promo_until, days_left (the promo's visibility: private when read from mail)"},
		{Kind: KindPromoEnded, SubjectKind: SubjectSubscription, Description: "the regular price started after an introductory price; payload: on"},
		{Kind: KindPromoBonusExpected, SubjectKind: SubjectSubscription, Description: "a Neukundenbonus is due and not credited yet; payload: expected_on"},
	}
}

// promoLead is how long before the promo's end the to-do is due (six weeks: time for a
// one-month notice and for asking the provider for a Bestandskundenangebot).
const promoLead = 42

// promoWindow: a to-do opens this many days before it is due (so the Kündigung deadline of terms
// entered meanwhile is in it, and the to-do list is not crowded by promos ending next year).
const promoWindow = 28

// Promo is one member's promo of a subscription.
type Promo struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	SubscriptionID uuid.UUID
	Source         string
	SourceID       *uuid.UUID
	PromoPrice     *decimal.Decimal
	RegularPrice   *decimal.Decimal
	Until          *time.Time
	BonusAmount    *decimal.Decimal
	BonusExpected  *time.Time
	BonusPaidOn    *time.Time
	Status         string
	TaskFor        *time.Time
	TaskGen        int
	BonusTaskFor   *time.Time
	JumpOn         *time.Time
	JumpAmount     *decimal.Decimal
	UpdatedAt      time.Time
}

// PromoInput is a promo a person enters.
type PromoInput struct {
	Until         *time.Time
	PromoPrice    *decimal.Decimal
	RegularPrice  *decimal.Decimal
	BonusAmount   *decimal.Decimal
	BonusExpected *time.Time
	// Private keeps a promo of a shared subscription the caller's own.
	Private bool
}

// PromoView is a promo with what the reader needs to act on it.
type PromoView struct {
	Promo
	// YearlyIncrease is (regular − promo price) a year, when both are known.
	YearlyIncrease *decimal.Decimal
	CancelBy       *time.Time
	TermEnd        *time.Time
	AnyTime        bool
}

const promoColumns = `id, owner_id, visibility, subscription_id, source, source_id, promo_price::text, regular_price::text,
	promo_until, bonus_amount::text, bonus_expected_on, bonus_paid_on, status, task_for, task_gen, bonus_task_for, jump_on,
	jump_amount::text, updated_at`

func scanPromo(row pgx.Row) (Promo, error) {
	var p Promo
	var vis string
	var promo, regular, bonus, jump *string
	if err := row.Scan(&p.ID, &p.OwnerID, &vis, &p.SubscriptionID, &p.Source, &p.SourceID, &promo, &regular, &p.Until, &bonus,
		&p.BonusExpected, &p.BonusPaidOn, &p.Status, &p.TaskFor, &p.TaskGen, &p.BonusTaskFor, &p.JumpOn, &jump, &p.UpdatedAt); err != nil {
		return p, err
	}
	p.Visibility = scope.Visibility(vis)
	p.PromoPrice, p.RegularPrice, p.BonusAmount, p.JumpAmount = promoDec(promo), promoDec(regular), promoDec(bonus), promoDec(jump)
	for _, t := range []**time.Time{&p.Until, &p.BonusExpected, &p.BonusPaidOn, &p.TaskFor, &p.BonusTaskFor, &p.JumpOn} {
		if *t != nil {
			d := day(**t)
			*t = &d
		}
	}
	return p, nil
}

func promoDec(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &d
}

func decArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.StringFixed(2)
}

func queryPromos(ctx context.Context, tx pgx.Tx, where string, args ...any) ([]Promo, error) {
	rows, err := tx.Query(ctx, `SELECT `+promoColumns+` FROM subscription_promos WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Promo, error) { return scanPromo(r) })
}

// promoFacts is a promo read from mail or a document, before it is stored.
type promoFacts struct {
	subID      uuid.UUID
	source     string
	sourceID   uuid.UUID
	vis        scope.Visibility
	promo      *decimal.Decimal
	regular    *decimal.Decimal
	until      *time.Time
	bonus      *decimal.Decimal
	bonusOn    *time.Time
	received   time.Time
	months     int
	startOn    *time.Time
	bonusMonth int
	bonusDays  int
	// guessed: until (bonusGuessed: bonusOn) was counted from the fallback day (the mail's own
	// date), not from a stated start: each newer mail would push it later.
	guessed      bool
	bonusGuessed bool
}

// resolve turns the text's facts into dates: a length counts from the start the text names, else
// the contract's start, else fallback (the mail's day, or the first charge for a document).
func (f *promoFacts) resolve(sub Subscription, fallback *time.Time) {
	start := f.startOn
	if start == nil {
		start = sub.Terms.Start
	}
	guessed := false
	if start == nil {
		start, guessed = fallback, true
	}
	if f.until == nil && f.months > 0 && start != nil {
		u := termEnd(day(*start), f.months)
		f.until, f.guessed = &u, guessed
	}
	if f.bonus != nil && f.bonusOn == nil && start != nil {
		var on time.Time
		switch {
		case f.bonusDays > 0:
			on = day(*start).AddDate(0, 0, f.bonusDays)
		case f.bonusMonth > 0:
			on = termEnd(day(*start), f.bonusMonth).AddDate(0, 0, 1)
		default:
			// A Neukundenbonus is usually paid after the first contract year (energy).
			on = termEnd(day(*start), 12).AddDate(0, 0, 1)
		}
		f.bonusOn, f.bonusGuessed = &on, guessed
	}
}

func (f promoFacts) usable() bool { return f.until != nil || (f.bonus != nil && f.bonusOn != nil) }

// mergePromoFacts folds several reads of one subscription into one, the newest fact of each kind
// winning (facts are sorted oldest first). A date only counted from a mail's own day loses to a
// stated one, and among such guesses the earliest wins: the first mail (the order confirmation) is
// nearest the start, and later mails repeating «die ersten 6 Monate» must not push the end on. The
// merged promo has the narrowest visibility of its reads, so a private document's facts never
// reach the spouse through a shared one.
func mergePromoFacts(all []promoFacts) promoFacts {
	out := all[len(all)-1]
	for i := len(all) - 2; i >= 0; i-- {
		f := all[i]
		if f.vis == scope.Private {
			out.vis = scope.Private
		}
		if out.promo == nil {
			out.promo = f.promo
		}
		if out.regular == nil {
			out.regular = f.regular
		}
		if f.until != nil && (out.until == nil || out.guessed && (!f.guessed || f.until.Before(*out.until))) {
			out.until, out.guessed = f.until, f.guessed
		}
		if out.bonus == nil {
			out.bonus, out.bonusOn, out.bonusGuessed = f.bonus, f.bonusOn, f.bonusGuessed
		} else if f.bonusOn != nil && (out.bonusOn == nil || out.bonusGuessed && (!f.bonusGuessed || f.bonusOn.Before(*out.bonusOn))) {
			out.bonusOn, out.bonusGuessed = f.bonusOn, f.bonusGuessed
		}
	}
	return out
}

func promoFactsOf(p mailport.Promo) promoFacts {
	return promoFacts{promo: p.PromoPrice, regular: p.RegularPrice, until: p.Until, months: p.Months, startOn: p.StartOn,
		bonus: p.BonusAmount, bonusOn: p.BonusOn, bonusMonth: p.BonusMonths, bonusDays: p.BonusDays}
}

// promos stores what the caller's mail and contract documents say about introductory prices, then
// keeps the caller's promos' to-dos up to date. It runs inside the detection run, after the mail
// signals are linked and before upkeep (so a promo's expected price step is not also alarmed as a
// price increase).
func (r *run) promos(ctx context.Context, sigs []mailport.SubscriptionSignal, bookings []finport.Booking) error {
	subs, err := listSubs(ctx, r.tx, false)
	if err != nil {
		return err
	}
	labelSubs(subs, r.locale, true)
	byID := make(map[uuid.UUID]Subscription, len(subs))
	for _, x := range subs {
		byID[x.ID] = x
	}
	var closeKeys []string
	// Mail: the caller's promo_end signals, by the subscription their stored signal links to (a
	// person's link wins); a dismissed signal drops its promo.
	byEmail := map[uuid.UUID]mailport.SubscriptionSignal{}
	for _, g := range sigs {
		if g.Kind == mailport.SignalPromoEnd && g.Promo != nil {
			byEmail[g.EmailID] = g
		}
	}
	rows, err := r.tx.Query(ctx, `SELECT source_id, subscription_id FROM subscription_signals
		WHERE owner_id = lh_user_id() AND source = 'email' AND kind = $1 AND NOT dismissed AND subscription_id IS NOT NULL`,
		mailport.SignalPromoEnd)
	if err != nil {
		return err
	}
	type link struct{ email, sub uuid.UUID }
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (link, error) {
		var l link
		err := row.Scan(&l.email, &l.sub)
		return l, err
	})
	if err != nil {
		return err
	}
	mailFacts := map[uuid.UUID][]promoFacts{}
	for _, l := range links {
		g, ok := byEmail[l.email]
		sub, visible := byID[l.sub]
		if !ok || !visible {
			continue
		}
		f := promoFactsOf(*g.Promo)
		f.subID, f.source, f.sourceID, f.vis, f.received = l.sub, PromoEmail, l.email, scope.Private, g.ReceivedAt
		received := day(g.ReceivedAt)
		f.resolve(sub, &received)
		if f.usable() {
			mailFacts[l.sub] = append(mailFacts[l.sub], f)
		}
	}
	// Documents: the caller's own contract links (the link has the visibility both ends allow).
	docFacts, err := r.documentPromos(ctx, byID)
	if err != nil {
		return err
	}
	for _, group := range []map[uuid.UUID][]promoFacts{mailFacts, docFacts} {
		for _, all := range group {
			slices.SortFunc(all, func(a, b promoFacts) int { return a.received.Compare(b.received) })
			if err := r.putPromo(ctx, mergePromoFacts(all)); err != nil {
				return err
			}
		}
	}
	// A promo whose source went (the signal was unlinked or dismissed, the document unlinked) goes
	// with it.
	rows, err = r.tx.Query(ctx, `DELETE FROM subscription_promos p WHERE p.owner_id = lh_user_id() AND (
			(p.source = 'email' AND EXISTS (SELECT 1 FROM subscription_signals g WHERE g.owner_id = p.owner_id AND g.source = 'email'
				AND g.source_id = p.source_id AND g.kind = $1 AND (g.dismissed OR g.subscription_id IS DISTINCT FROM p.subscription_id)))
			OR (p.source = 'document' AND NOT EXISTS (SELECT 1 FROM evidence_links l WHERE l.owner_id = p.owner_id
				AND l.from_kind = $2 AND l.from_id = p.source_id AND l.to_kind = $3 AND l.to_id = p.subscription_id AND l.role = $4)))
		RETURNING `+promoColumns, mailport.SignalPromoEnd, linkFromKind, linkToKind, RoleContract)
	if err != nil {
		return err
	}
	gone, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Promo, error) { return scanPromo(row) })
	if err != nil {
		return err
	}
	for _, p := range gone {
		closeKeys = append(closeKeys, promoTaskKeys(p)...)
	}
	keys, err := r.promoUpkeep(ctx, byID, bookings, nil)
	if err != nil {
		return err
	}
	closeKeys = append(closeKeys, keys...)
	if len(closeKeys) > 0 {
		r.s.closeTasks(ctx, r.sc, closeKeys)
	}
	return nil
}

// maxPromoText bounds the document text the promo scan reads.
const maxPromoText = 60_000

// documentPromos reads the caller's own contract documents linked to visible subscriptions.
func (r *run) documentPromos(ctx context.Context, byID map[uuid.UUID]Subscription) (map[uuid.UUID][]promoFacts, error) {
	rows, err := r.tx.Query(ctx, `SELECT l.to_id, d.id, l.visibility, d.created_at, left(COALESCE(d.extracted->>'full_text', ''), $5)
		FROM evidence_links l JOIN documents d ON d.id = l.from_id
		WHERE l.owner_id = lh_user_id() AND l.from_kind = $1 AND l.to_kind = $2 AND l.role = $3 AND d.status = $4
		ORDER BY d.created_at, d.id`, linkFromKind, linkToKind, RoleContract, "extracted", maxPromoText)
	if err != nil {
		return nil, err
	}
	type doc struct {
		sub, id uuid.UUID
		vis     string
		created time.Time
		text    string
	}
	docs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (doc, error) {
		var d doc
		err := row.Scan(&d.sub, &d.id, &d.vis, &d.created, &d.text)
		return d, err
	})
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]promoFacts{}
	for _, d := range docs {
		sub, ok := byID[d.sub]
		if !ok || d.text == "" {
			continue
		}
		p, found := mailport.ReadPromo(d.text, time.Time{})
		if !found {
			continue
		}
		f := promoFactsOf(p)
		f.subID, f.source, f.sourceID, f.vis, f.received = d.sub, PromoDocument, d.id, scope.Visibility(d.vis), d.created
		f.resolve(sub, sub.FirstCharge)
		if f.usable() {
			out[d.sub] = append(out[d.sub], f)
		}
	}
	return out, nil
}

// putPromo stores read facts as the caller's promo of the source. A new end starts the promo again
// (a renewed offer); a promo a person dismissed stays dismissed while its source is the same.
func (r *run) putPromo(ctx context.Context, f promoFacts) error {
	var bonusOn any
	if f.bonus != nil {
		bonusOn = nullDate(f.bonusOn)
	}
	_, err := r.tx.Exec(ctx, `INSERT INTO subscription_promos (owner_id, household_id, visibility, subscription_id, source, source_id,
			promo_price, regular_price, promo_until, bonus_amount, bonus_expected_on)
		VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8::numeric, $9::date, $10::numeric, $11::date)
		ON CONFLICT (owner_id, subscription_id, source) DO UPDATE SET
			status = CASE WHEN subscription_promos.status = 'dismissed' AND subscription_promos.source_id IS NOT DISTINCT FROM EXCLUDED.source_id
					THEN 'dismissed'
				WHEN subscription_promos.promo_until IS DISTINCT FROM EXCLUDED.promo_until THEN 'running'
				ELSE subscription_promos.status END,
			jump_on = CASE WHEN subscription_promos.promo_until IS DISTINCT FROM EXCLUDED.promo_until THEN NULL ELSE subscription_promos.jump_on END,
			jump_amount = CASE WHEN subscription_promos.promo_until IS DISTINCT FROM EXCLUDED.promo_until THEN NULL
				ELSE subscription_promos.jump_amount END,
			visibility = EXCLUDED.visibility, source_id = EXCLUDED.source_id, promo_price = EXCLUDED.promo_price,
			regular_price = EXCLUDED.regular_price, promo_until = EXCLUDED.promo_until, bonus_amount = EXCLUDED.bonus_amount,
			bonus_expected_on = EXCLUDED.bonus_expected_on
		WHERE (subscription_promos.visibility, subscription_promos.source_id, subscription_promos.promo_price,
				subscription_promos.regular_price, subscription_promos.promo_until, subscription_promos.bonus_amount,
				subscription_promos.bonus_expected_on)
			IS DISTINCT FROM (EXCLUDED.visibility, EXCLUDED.source_id, EXCLUDED.promo_price, EXCLUDED.regular_price,
				EXCLUDED.promo_until, EXCLUDED.bonus_amount, EXCLUDED.bonus_expected_on)`,
		r.sc.UserID, r.sc.HouseholdID, string(f.vis), f.subID, f.source, f.sourceID, decArg(f.promo), decArg(f.regular),
		nullDate(f.until), decArg(f.bonus), bonusOn)
	return err
}

// promoTaskKeys are the to-dos a promo may have opened.
func promoTaskKeys(p Promo) []string {
	var keys []string
	if p.TaskFor != nil {
		keys = append(keys, p.expiryKey(*p.TaskFor))
	}
	if p.BonusTaskFor != nil {
		keys = append(keys, promoBonusKey(p.ID, *p.BonusTaskFor))
	}
	if p.JumpOn != nil {
		keys = append(keys, promoJumpKey(p.ID, *p.JumpOn))
	}
	return keys
}

func promoKey(id uuid.UUID, until time.Time) string {
	return fmt.Sprintf("subscriptions.promo:%s:%s", id, until.Format(time.DateOnly))
}

// expiryKey is the expiry to-do's key: a reactivated subscription's to-do gets a new one (the old,
// closed one would swallow it).
func (p Promo) expiryKey(until time.Time) string {
	if p.TaskGen > 0 {
		return fmt.Sprintf("%s:%d", promoKey(p.ID, until), p.TaskGen)
	}
	return promoKey(p.ID, until)
}

func promoBonusKey(id uuid.UUID, on time.Time) string {
	return fmt.Sprintf("subscriptions.promo_bonus:%s:%s", id, on.Format(time.DateOnly))
}

func promoJumpKey(id uuid.UUID, on time.Time) string {
	return fmt.Sprintf("subscriptions.promo_jump:%s:%s", id, on.Format(time.DateOnly))
}

// promoUpkeep walks the caller's own promos (only: one of them when only is set) and returns the
// keys of to-dos to close.
func (r *run) promoUpkeep(ctx context.Context, byID map[uuid.UUID]Subscription, bookings []finport.Booking, only *uuid.UUID) ([]string, error) {
	own, err := queryPromos(ctx, r.tx, `owner_id = lh_user_id() AND status <> 'dismissed' AND ($1::uuid IS NULL OR id = $1)
		ORDER BY created_at, id`, only)
	if err != nil {
		return nil, err
	}
	var closeKeys []string
	for _, p := range own {
		sub, ok := byID[p.SubscriptionID]
		if !ok {
			continue // not visible to the caller any more
		}
		// A promo typed for a shared subscription is shared only while the subscription is.
		if p.Source == PromoManual && p.Visibility == scope.Household && sub.Visibility != scope.Household {
			if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET visibility = 'private' WHERE id = $1`, p.ID); err != nil {
				return nil, err
			}
			p.Visibility = scope.Private
		}
		if !sub.Status.Counts() {
			// Cancelled or ignored: the promo's end needs no reminder (an owed bonus still does). Made
			// active again, the promo gets a new to-do.
			if p.TaskFor != nil {
				closeKeys = append(closeKeys, p.expiryKey(*p.TaskFor))
				if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET task_for = NULL, task_gen = task_gen + 1 WHERE id = $1`,
					p.ID); err != nil {
					return nil, err
				}
			}
		} else if p.Until != nil && p.Status == PromoRunning {
			keys, err := r.promoPrice(ctx, p, sub)
			if err != nil {
				return nil, err
			}
			closeKeys = append(closeKeys, keys...)
		}
		keys, err := r.promoBonus(ctx, p, sub, bookings)
		if err != nil {
			return nil, err
		}
		closeKeys = append(closeKeys, keys...)
	}
	return closeKeys, nil
}

// promoDeadline is the subscription's Kündigung deadline as of today, if its terms give one.
func (r *run) promoDeadline(sub Subscription) (Deadline, bool) {
	if !sub.Terms.Set() {
		return Deadline{}, false
	}
	return ComputeDeadline(withCategory(sub.Terms, sub.Category), r.today, r.law)
}

// promoPrice opens the expiry to-do while the promo runs, and after its end watches the charges for
// the regular price.
func (r *run) promoPrice(ctx context.Context, p Promo, sub Subscription) ([]string, error) {
	until := *p.Until
	var closeKeys []string
	if p.TaskFor != nil && !p.TaskFor.Equal(until) {
		closeKeys = append(closeKeys, p.expiryKey(*p.TaskFor))
		if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET task_for = NULL WHERE id = $1`, p.ID); err != nil {
			return nil, err
		}
		p.TaskFor = nil
	}
	if !until.Before(r.today) {
		if p.TaskFor != nil {
			return closeKeys, nil
		}
		return closeKeys, r.promoExpiryTask(ctx, p, sub)
	}
	// The promo is over: the first charges after it show whether the regular price started.
	charges, err := listCharges(ctx, r.tx, sub.ID)
	if err != nil {
		return nil, err
	}
	var before []decimal.Decimal
	var after []Charge
	for _, c := range charges {
		on := day(c.ChargedOn)
		switch {
		case on.After(until):
			after = append(after, c)
		case on.After(until.AddDate(0, -7, 0)):
			before = append(before, c.Amount)
		}
	}
	base := p.PromoPrice
	if base == nil && len(before) > 0 {
		m := median(before)
		base = &m
	}
	for i, c := range after[:min(2, len(after))] {
		if !isPromoStep(base, p.RegularPrice, c.Amount) {
			if i == 1 {
				// Two charges at the old price: the promo was extended or the text was wrong.
				keys, err := r.endPromo(ctx, p)
				return append(closeKeys, keys...), err
			}
			continue
		}
		keys, err := r.promoJump(ctx, p, sub, base, c)
		return append(closeKeys, keys...), err
	}
	if len(after) == 0 && r.today.After(until.AddDate(0, 0, int(sub.Cadence.days())+sub.Cadence.Grace())) {
		// No charge since the promo ended: cancelled in time, or the bank feed is behind.
		keys, err := r.endPromo(ctx, p)
		return append(closeKeys, keys...), err
	}
	return closeKeys, nil
}

// isAgreedPrice: the charge is the regular price the promo named (within a cent or 1 %).
func isAgreedPrice(regular *decimal.Decimal, amount decimal.Decimal) bool {
	if regular == nil {
		return false
	}
	tol := decimal.Max(decimal.NewFromFloat(0.01), regular.Div(decimal.NewFromInt(100)))
	return amount.Sub(*regular).Abs().LessThanOrEqual(tol)
}

// isPromoStep: the charge is the regular price, not the promo's.
func isPromoStep(base, regular *decimal.Decimal, amount decimal.Decimal) bool {
	if base != nil {
		step := amount.Sub(*base)
		return step.GreaterThanOrEqual(decimal.NewFromFloat(0.05)) && step.GreaterThan(base.Div(decimal.NewFromInt(100)))
	}
	if regular != nil {
		return amount.GreaterThanOrEqual(regular.Mul(decimal.NewFromFloat(0.99)))
	}
	return false
}

func median(xs []decimal.Decimal) decimal.Decimal {
	s := slices.Clone(xs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	return s[len(s)/2]
}

// endPromo marks a promo over without a price step and closes its expiry to-do.
func (r *run) endPromo(ctx context.Context, p Promo) ([]string, error) {
	if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET status = 'ended' WHERE id = $1`, p.ID); err != nil {
		return nil, err
	}
	if p.TaskFor != nil {
		return []string{p.expiryKey(*p.TaskFor)}, nil
	}
	return nil, nil
}

// promoJump records the regular price's first charge. A recent one publishes promo_ended and opens
// a to-do with the Kündigung deadline. Only when the charge is the agreed regular price the promo
// named, the generic «got more expensive» alert of the same charge is recorded as known (an agreed
// price step gives no Sonderkündigungsrecht, and the to-do says so), and only when the promo has the
// subscription's own visibility (a private promo of a shared subscription leaves the household's
// neutral bank alert alone). A charge above the agreed price, or a promo without one, keeps the
// alert: it may be a Preiserhöhung, which does give a Sonderkündigungsrecht.
func (r *run) promoJump(ctx context.Context, p Promo, sub Subscription, base *decimal.Decimal, c Charge) ([]string, error) {
	on := day(c.ChargedOn)
	if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET status = 'ended', jump_on = $2, jump_amount = $3::numeric WHERE id = $1`,
		p.ID, on, c.Amount.StringFixed(2)); err != nil {
		return nil, err
	}
	var closeKeys []string
	if p.TaskFor != nil {
		closeKeys = append(closeKeys, p.expiryKey(*p.TaskFor))
	}
	if on.Before(r.today.AddDate(0, 0, -recentDays)) {
		return closeKeys, nil // history, not news
	}
	old := base
	if old == nil {
		old = p.PromoPrice
	}
	agreed := isAgreedPrice(p.RegularPrice, c.Amount)
	if agreed && sub.OwnerID == r.sc.UserID && p.Visibility == sub.Visibility && old != nil {
		if _, err := r.tx.Exec(ctx, `INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id, kind, on_date,
				old_amount, new_amount, source, status)
			VALUES ($1, $2, $3, $4, 'price_changed', $5, $6::numeric, $7::numeric, 'promo', 'resolved')
			ON CONFLICT (owner_id, subscription_id, kind, on_date) DO NOTHING`,
			r.sc.UserID, r.sc.HouseholdID, string(sub.Visibility), sub.ID, on, old.StringFixed(2), c.Amount.StringFixed(2)); err != nil {
			return nil, err
		}
	}
	if err := r.s.publish(ctx, r.tx, KindPromoEnded, SubjectSubscription, sub.ID, r.sc, p.Visibility, "ingest",
		map[string]any{"on": on.Format(time.DateOnly)}); err != nil {
		return nil, err
	}
	r.res.Events++
	due := r.today.AddDate(0, 0, 7)
	dl, ok := r.promoDeadline(sub)
	if ok && !dl.AnyTime && !dl.CancelBy.Before(r.today) && dl.CancelBy.Before(due) {
		due = dl.CancelBy
	}
	title, notes := r.promoJumpText(sub, old, c.Amount, p.RegularPrice, agreed, dl, ok)
	return closeKeys, r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectSubscription,
		SourceID: sub.ID, DedupeKey: promoJumpKey(p.ID, on), Visibility: p.Visibility})
}

// promoExpiryTask opens the to-do «the introductory price ends»: due six weeks before the end, or
// on the Kündigung deadline when that comes first; it opens promoWindow days before it is due.
func (r *run) promoExpiryTask(ctx context.Context, p Promo, sub Subscription) error {
	until := *p.Until
	due := until.AddDate(0, 0, -promoLead)
	dl, ok := r.promoDeadline(sub)
	if ok && !dl.AnyTime && !dl.CancelBy.Before(r.today) && dl.CancelBy.Before(due) {
		due = dl.CancelBy
	}
	if r.today.Before(due.AddDate(0, 0, -promoWindow)) {
		return nil // a later run opens it
	}
	if due.Before(r.today) {
		due = r.today
	}
	if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET task_for = $2 WHERE id = $1`, p.ID, until); err != nil {
		return err
	}
	if err := r.s.publish(ctx, r.tx, KindPromoEnding, SubjectSubscription, sub.ID, r.sc, p.Visibility, "ingest",
		map[string]any{"promo_until": until.Format(time.DateOnly), "days_left": int(until.Sub(r.today).Hours() / 24)}); err != nil {
		return err
	}
	r.res.Events++
	title, notes := r.promoExpiryText(p, sub, dl, ok)
	return r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectSubscription, SourceID: sub.ID,
		DedupeKey: p.expiryKey(until), Visibility: p.Visibility})
}

// BonusClaim is a Neukundenbonus handed to the receivables module (backlog item 7) as money owed
// to the promo's owner.
type BonusClaim struct {
	PromoID        uuid.UUID
	SubscriptionID uuid.UUID
	Company        string
	Amount         decimal.Decimal
	ExpectedOn     time.Time
	Visibility     scope.Visibility
}

// BonusReceivables proposes a Neukundenbonus as a receivable (kind bonus) in the caller's scope;
// proposing the same promo again changes nothing (also after the owner dismissed it). The
// receivables port, adapted in server.
type BonusReceivables interface {
	ProposeBonus(ctx context.Context, s scope.Scope, b BonusClaim) error
}

// WithBonusReceivables hands every unpaid Neukundenbonus to the receivables module as a proposal
// (late-bound: receivables is wired after subscriptions). Call before the jobs start.
func (s *Service) WithBonusReceivables(b BonusReceivables) *Service {
	s.bonuses = b
	return s
}

// promoBonus watches a Neukundenbonus: credited (a credit of the amount from the company) closes its
// to-do; else a to-do two weeks after it is due. The owner's run also proposes the unpaid bonus to
// the receivables module (deduped there per promo), so it shows in «Нам должны» and, once
// confirmed, in the forecast and net worth; the check to-do here stays the reminder.
func (r *run) promoBonus(ctx context.Context, p Promo, sub Subscription, bookings []finport.Booking) ([]string, error) {
	if p.BonusAmount == nil || p.BonusExpected == nil || p.BonusPaidOn != nil {
		return nil, nil
	}
	expected := *p.BonusExpected
	if r.s.bonuses != nil && p.OwnerID == r.sc.UserID && !expected.Before(r.today.AddDate(-1, 0, 0)) {
		company := sub.Merchant
		if company == "" {
			company = sub.Name
		}
		if err := r.s.bonuses.ProposeBonus(ctx, r.sc, BonusClaim{PromoID: p.ID, SubscriptionID: sub.ID, Company: company,
			Amount: *p.BonusAmount, ExpectedOn: expected, Visibility: p.Visibility}); err != nil {
			// The bonus is still watched here; the next run proposes it again.
			r.s.logger.WarnContext(ctx, "subscriptions: propose bonus receivable", "promo", p.ID, "err", err)
		}
	}
	if paid := bonusCredit(p, sub, bookings, expected); paid != nil {
		if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET bonus_paid_on = $2 WHERE id = $1`, p.ID, *paid); err != nil {
			return nil, err
		}
		if p.BonusTaskFor != nil {
			return []string{promoBonusKey(p.ID, *p.BonusTaskFor)}, nil
		}
		return nil, nil
	}
	var closeKeys []string
	if p.BonusTaskFor != nil {
		if p.BonusTaskFor.Equal(expected) {
			return nil, nil
		}
		closeKeys = append(closeKeys, promoBonusKey(p.ID, *p.BonusTaskFor))
	}
	if r.today.Before(expected.AddDate(0, 0, -promoWindow)) || expected.Before(r.today.AddDate(-1, 0, 0)) {
		return closeKeys, nil
	}
	if _, err := r.tx.Exec(ctx, `UPDATE subscription_promos SET bonus_task_for = $2 WHERE id = $1`, p.ID, expected); err != nil {
		return nil, err
	}
	if err := r.s.publish(ctx, r.tx, KindPromoBonusExpected, SubjectSubscription, sub.ID, r.sc, p.Visibility, "ingest",
		map[string]any{"expected_on": expected.Format(time.DateOnly)}); err != nil {
		return nil, err
	}
	r.res.Events++
	due := expected.AddDate(0, 0, 14)
	if due.Before(r.today) {
		due = r.today
	}
	title, notes := r.promoBonusText(sub, *p.BonusAmount, expected)
	return closeKeys, r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectSubscription,
		SourceID: sub.ID, DedupeKey: promoBonusKey(p.ID, expected), Visibility: p.Visibility})
}

// bonusCredit finds the bonus among the caller's credits: about the amount (± 1 €), from the
// subscription's company, no earlier than ten months before it is due. A shared promo is matched
// only on shared bookings (its row is the spouse's to read).
func bonusCredit(p Promo, sub Subscription, bookings []finport.Booking, expected time.Time) *time.Time {
	from := expected.AddDate(0, -10, 0)
	for _, b := range bookings {
		if !b.Amount.IsPositive() || b.IsTransfer || (p.Visibility == scope.Household && !b.Shared) || day(b.BookingDate).Before(from) {
			continue
		}
		if b.Amount.Sub(*p.BonusAmount).Abs().GreaterThan(decimal.NewFromInt(1)) {
			continue
		}
		if matchScore([]string{sub.Name, sub.Merchant}, b.Name, b.MerchantName) == 0 {
			continue
		}
		on := day(b.BookingDate)
		return &on
	}
	return nil
}

// ---- texts (the owner's locale; German legal terms stay German) ----

func (r *run) promoMoney(d decimal.Decimal) string {
	if r.locale != "ru" {
		return "€" + d.StringFixed(2)
	}
	return strings.Replace(d.StringFixed(2), ".", ",", 1) + " €"
}

func (r *run) promoDate(t time.Time) string {
	if r.locale != "ru" {
		return t.Format("2 Jan 2006")
	}
	return t.Format("02.01.2006")
}

// yearlyIncrease is (regular − promo) per year at the subscription's cadence.
func yearlyIncrease(promo, regular *decimal.Decimal, c Cadence) *decimal.Decimal {
	if promo == nil || regular == nil || !regular.GreaterThan(*promo) {
		return nil
	}
	y := regular.Sub(*promo).Mul(c.PerMonth()).Mul(decimal.NewFromInt(12)).Round(2)
	return &y
}

// promoDeadlineText says how to leave before the regular price, by the contract's terms.
func (r *run) promoDeadlineText(dl Deadline, ok bool, until time.Time) string {
	en := r.locale != "ru"
	switch {
	case !ok:
		if en {
			return "The cancellation terms are unknown: add the contract's terms (minimum term, notice) to get the last day to cancel."
		}
		return "Условия расторжения неизвестны: добавьте условия договора (Mindestlaufzeit, Kündigungsfrist), чтобы узнать последний день."
	case dl.AnyTime:
		if en {
			return fmt.Sprintf("The contract can be cancelled any time: a Kündigung sent today ends it on %s.", r.promoDate(dl.TermEnd))
		}
		return fmt.Sprintf("Договор можно расторгнуть в любой момент: Kündigung, отправленная сегодня, закончит его %s.", r.promoDate(dl.TermEnd))
	case dl.TermEnd.After(until.AddDate(0, 1, 0)):
		if en {
			return fmt.Sprintf("The minimum term runs until %s (Kündigung by %s): ask for a Bestandskundenangebot or a cheaper plan.",
				r.promoDate(dl.TermEnd), r.promoDate(dl.CancelBy))
		}
		return fmt.Sprintf("Минимальный срок идёт до %s (Kündigung до %s): спросите Bestandskundenangebot или более дешёвый тариф.",
			r.promoDate(dl.TermEnd), r.promoDate(dl.CancelBy))
	}
	if en {
		return fmt.Sprintf("To leave before the regular price, the Kündigung must arrive by %s (the contract ends on %s).",
			r.promoDate(dl.CancelBy), r.promoDate(dl.TermEnd))
	}
	return fmt.Sprintf("Чтобы не платить полную цену, Kündigung должна дойти до %s (договор закончится %s).",
		r.promoDate(dl.CancelBy), r.promoDate(dl.TermEnd))
}

func (r *run) promoSourceText(source string) string {
	en := r.locale != "ru"
	switch source {
	case PromoEmail:
		if en {
			return "Found in your mail."
		}
		return "Найдено в вашей почте."
	case PromoDocument:
		if en {
			return "From the contract document."
		}
		return "Из документа договора."
	}
	if en {
		return "Entered by hand."
	}
	return "Указано вручную."
}

func (r *run) promoExpiryText(p Promo, sub Subscription, dl Deadline, ok bool) (string, string) {
	name, until := sub.Display, *p.Until
	if name == "" {
		name = sub.Name
	}
	var title string
	if r.locale != "ru" {
		title = fmt.Sprintf("Introductory price of %s ends on %s", name, r.promoDate(until))
		if p.RegularPrice != nil {
			title += fmt.Sprintf(": then %s", r.promoMoney(*p.RegularPrice))
		}
	} else {
		title = fmt.Sprintf("Акционная цена %s заканчивается %s", name, r.promoDate(until))
		if p.RegularPrice != nil {
			title += fmt.Sprintf(": дальше %s", r.promoMoney(*p.RegularPrice))
		}
	}
	notes := []string{r.promoDeadlineText(dl, ok, until)}
	if y := yearlyIncrease(p.PromoPrice, p.RegularPrice, sub.Cadence); y != nil {
		if r.locale != "ru" {
			notes = append(notes, fmt.Sprintf("%s → %s: %s more a year.", r.promoMoney(*p.PromoPrice), r.promoMoney(*p.RegularPrice), r.promoMoney(*y)))
		} else {
			notes = append(notes, fmt.Sprintf("%s → %s: на %s в год больше.", r.promoMoney(*p.PromoPrice), r.promoMoney(*p.RegularPrice), r.promoMoney(*y)))
		}
	}
	notes = append(notes, r.promoSourceText(p.Source))
	return truncateRunes(title, 200), strings.Join(notes, " ")
}

func (r *run) promoJumpText(sub Subscription, old *decimal.Decimal, nw decimal.Decimal, regular *decimal.Decimal, agreed bool, dl Deadline,
	ok bool) (string, string) {
	name := cmp.Or(sub.Display, sub.Name)
	en := r.locale != "ru"
	var title string
	switch {
	case en && old != nil:
		title = fmt.Sprintf("Introductory price of %s is over: %s → %s", name, r.promoMoney(*old), r.promoMoney(nw))
	case en:
		title = fmt.Sprintf("Introductory price of %s is over: now %s", name, r.promoMoney(nw))
	case old != nil:
		title = fmt.Sprintf("Акция %s закончилась: %s → %s", name, r.promoMoney(*old), r.promoMoney(nw))
	default:
		title = fmt.Sprintf("Акция %s закончилась: теперь %s", name, r.promoMoney(nw))
	}
	var notes []string
	if y := yearlyIncrease(old, &nw, sub.Cadence); y != nil {
		if en {
			notes = append(notes, fmt.Sprintf("%s more a year.", r.promoMoney(*y)))
		} else {
			notes = append(notes, fmt.Sprintf("На %s в год больше.", r.promoMoney(*y)))
		}
	}
	switch {
	case agreed && en:
		notes = append(notes, "This is the agreed regular price after the promo, not a price increase: it gives no Sonderkündigungsrecht.")
	case agreed:
		notes = append(notes, "Это оговорённая цена после акции, а не повышение цены: Sonderkündigungsrecht она не даёт.")
	case regular != nil && en:
		notes = append(notes, fmt.Sprintf("The agreed regular price was %s: a charge above it may be a price increase (Preiserhöhung), "+
			"which gives a Sonderkündigungsrecht. Check the provider's notice.", r.promoMoney(*regular)))
	case regular != nil:
		notes = append(notes, fmt.Sprintf("Оговорённая цена после акции — %s: списание выше неё может быть повышением цены (Preiserhöhung), "+
			"а оно даёт Sonderkündigungsrecht. Проверьте уведомление компании.", r.promoMoney(*regular)))
	case en:
		notes = append(notes, "Compare it with the price agreed for after the promo: the agreed price gives no Sonderkündigungsrecht, "+
			"a price increase (Preiserhöhung) beyond it does.")
	default:
		notes = append(notes, "Сравните с ценой, оговорённой на время после акции: она Sonderkündigungsrecht не даёт, "+
			"а повышение сверх неё (Preiserhöhung) — даёт.")
	}
	until := r.today
	if ok {
		until = dl.TermEnd.AddDate(0, -1, 0)
	}
	notes = append(notes, r.promoDeadlineText(dl, ok, until))
	return truncateRunes(title, 200), strings.Join(notes, " ")
}

func (r *run) promoBonusText(sub Subscription, amount decimal.Decimal, expected time.Time) (string, string) {
	name := cmp.Or(sub.Display, sub.Name)
	if r.locale != "ru" {
		return truncateRunes(fmt.Sprintf("Check the Neukundenbonus of %s from %s (%s)", r.promoMoney(amount), name, r.promoDate(expected)), 200),
			"The new-customer bonus is due. If it is offset in the annual bill (Jahresabrechnung), check the bill; otherwise ask the company."
	}
	return truncateRunes(fmt.Sprintf("Проверить Neukundenbonus %s от %s (%s)", r.promoMoney(amount), name, r.promoDate(expected)), 200),
		"Бонус для новых клиентов должен прийти. Если его засчитывают в Jahresabrechnung — проверьте счёт; иначе напишите компании."
}

// ---- use cases ----

// Promos lists the visible promos of a subscription: the caller's own and the shared ones (never the
// other member's private ones, read from their mail).
func (s *Service) Promos(ctx context.Context, sc scope.Scope, subID uuid.UUID) ([]PromoView, error) {
	var out []PromoView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := getSub(ctx, tx, subID, false)
		if err != nil {
			return err
		}
		ps, err := queryPromos(ctx, tx, `subscription_id = $1 AND status <> 'dismissed'
			ORDER BY owner_id = lh_user_id() DESC, CASE source WHEN 'manual' THEN 0 WHEN 'document' THEN 1 ELSE 2 END, updated_at DESC, id`,
			subID)
		if err != nil {
			return err
		}
		for _, p := range ps {
			v := PromoView{Promo: p, YearlyIncrease: yearlyIncrease(p.PromoPrice, p.RegularPrice, sub.Cadence), CancelBy: sub.CancelBy,
				TermEnd: sub.TermEnd, AnyTime: sub.AnyTime}
			out = append(out, v)
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return out, err
}

// SetPromo stores the caller's manual promo of a visible subscription (shared with a shared
// subscription unless kept private) and opens its to-dos at once.
func (s *Service) SetPromo(ctx context.Context, sc scope.Scope, subID uuid.UUID, in PromoInput) (PromoView, error) {
	if in.Until == nil && in.BonusAmount == nil {
		return PromoView{}, fmt.Errorf("%w: a promo needs its end or a bonus", ErrInvalid)
	}
	for _, d := range []*decimal.Decimal{in.PromoPrice, in.RegularPrice} {
		if d != nil && (d.IsNegative() || d.GreaterThan(decimal.NewFromInt(1_000_000))) {
			return PromoView{}, fmt.Errorf("%w: price", ErrInvalid)
		}
	}
	if in.PromoPrice != nil && in.RegularPrice != nil && !in.RegularPrice.GreaterThan(*in.PromoPrice) {
		return PromoView{}, fmt.Errorf("%w: the regular price must be above the promo price", ErrInvalid)
	}
	if in.BonusAmount != nil && (!in.BonusAmount.IsPositive() || in.BonusAmount.GreaterThan(decimal.NewFromInt(100_000))) {
		return PromoView{}, fmt.Errorf("%w: bonus", ErrInvalid)
	}
	if in.BonusAmount == nil {
		in.BonusExpected = nil
	}
	today := s.today()
	var id uuid.UUID
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sub, err := getSub(ctx, tx, subID, false)
		if err != nil {
			return err
		}
		if in.BonusAmount != nil && in.BonusExpected == nil {
			f := promoFacts{bonus: in.BonusAmount}
			f.resolve(sub, sub.FirstCharge)
			in.BonusExpected = f.bonusOn
			if in.BonusExpected == nil {
				on := termEnd(today, 12).AddDate(0, 0, 1)
				in.BonusExpected = &on
			}
		}
		vis := scope.Private
		if sub.Visibility == scope.Household && !in.Private {
			vis = scope.Household
		}
		// A new end or bonus day replaces the earlier to-dos.
		old, err := queryPromos(ctx, tx, `owner_id = lh_user_id() AND subscription_id = $1 AND source = 'manual'`, subID)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO subscription_promos (owner_id, household_id, visibility, subscription_id, source,
				promo_price, regular_price, promo_until, bonus_amount, bonus_expected_on)
			VALUES ($1, $2, $3, $4, 'manual', $5::numeric, $6::numeric, $7::date, $8::numeric, $9::date)
			ON CONFLICT (owner_id, subscription_id, source) DO UPDATE SET visibility = EXCLUDED.visibility,
				promo_price = EXCLUDED.promo_price, regular_price = EXCLUDED.regular_price, promo_until = EXCLUDED.promo_until,
				bonus_amount = EXCLUDED.bonus_amount, bonus_expected_on = EXCLUDED.bonus_expected_on, status = 'running',
				jump_on = NULL, jump_amount = NULL,
				bonus_paid_on = CASE WHEN subscription_promos.bonus_amount IS NOT DISTINCT FROM EXCLUDED.bonus_amount
					THEN subscription_promos.bonus_paid_on END
			RETURNING id`, sc.UserID, sc.HouseholdID, string(vis), subID, decArg(in.PromoPrice), decArg(in.RegularPrice),
			nullDate(in.Until), decArg(in.BonusAmount), nullDate(in.BonusExpected)).Scan(&id); err != nil {
			return err
		}
		for _, o := range old {
			if o.TaskFor != nil && (in.Until == nil || !o.TaskFor.Equal(day(*in.Until))) {
				closeKeys = append(closeKeys, o.expiryKey(*o.TaskFor))
				if _, err := tx.Exec(ctx, `UPDATE subscription_promos SET task_for = NULL WHERE id = $1`, o.ID); err != nil {
					return err
				}
			}
			if o.BonusTaskFor != nil && (in.BonusExpected == nil || !o.BonusTaskFor.Equal(day(*in.BonusExpected))) {
				closeKeys = append(closeKeys, promoBonusKey(o.ID, *o.BonusTaskFor))
				if _, err := tx.Exec(ctx, `UPDATE subscription_promos SET bonus_task_for = NULL WHERE id = $1`, o.ID); err != nil {
					return err
				}
			}
		}
		locale, err := userLocale(ctx, tx)
		if err != nil {
			return err
		}
		subs, err := listSubs(ctx, tx, false)
		if err != nil {
			return err
		}
		labelSubs(subs, locale, true)
		byID := map[uuid.UUID]Subscription{}
		for _, x := range subs {
			byID[x.ID] = x
		}
		r := &run{s: s, tx: tx, sc: sc, today: today, locale: locale, res: &RefreshResult{}, law: s.contractLaw(ctx, sc)}
		keys, err := r.promoUpkeep(ctx, byID, nil, &id)
		closeKeys = append(closeKeys, keys...)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, subID, sc, vis, "user", map[string]string{"change": "promo"})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		return PromoView{}, err
	}
	s.closeTasks(ctx, sc, closeKeys)
	views, err := s.Promos(ctx, sc, subID)
	if err != nil {
		return PromoView{}, err
	}
	for _, v := range views {
		if v.ID == id {
			return v, nil
		}
	}
	return PromoView{}, ErrNotFound
}

// DismissPromo removes the caller's promo: a manual one is deleted, one read from mail or a document
// is kept as dismissed (the scan does not bring it back from the same source). Its to-dos close.
func (s *Service) DismissPromo(ctx context.Context, sc scope.Scope, subID, promoID uuid.UUID) error {
	var keys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ps, err := queryPromos(ctx, tx, `id = $1 AND subscription_id = $2`, promoID, subID)
		if err != nil {
			return err
		}
		if len(ps) == 0 {
			return ErrNotFound
		}
		p := ps[0]
		if p.OwnerID != sc.UserID {
			return ErrNotOwner
		}
		keys = promoTaskKeys(p)
		if p.Source == PromoManual {
			_, err = tx.Exec(ctx, `DELETE FROM subscription_promos WHERE id = $1`, p.ID)
		} else {
			_, err = tx.Exec(ctx, `UPDATE subscription_promos SET status = 'dismissed', task_for = NULL, bonus_task_for = NULL WHERE id = $1`, p.ID)
		}
		return err
	})
	if err != nil {
		return err
	}
	s.closeTasks(ctx, sc, keys)
	return nil
}

// BonusPromos implements port.PromoReader: the bonus promos the caller sees (not dismissed).
func (s *Service) BonusPromos(ctx context.Context, sc scope.Scope) ([]port.BonusPromo, error) {
	var out []port.BonusPromo
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, subscription_id, bonus_amount, bonus_expected_on, bonus_paid_on
			FROM subscription_promos WHERE bonus_amount IS NOT NULL AND status <> 'dismissed' ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.BonusPromo, error) {
			var b port.BonusPromo
			err := r.Scan(&b.PromoID, &b.SubscriptionID, &b.Amount, &b.ExpectedOn, &b.PaidOn)
			return b, err
		})
		return err
	})
	return out, err
}

// SupplyEnds is the utilities' last supply day per linked subscription (utilities/port, late-bound): the
// utilities module raises its own «debit after the end» alert for those, so the cancellation check here
// does not raise charged_after_cancel a second time.
type SupplyEnds = utilport.SupplyEnds

// WithSupplyEnds binds the utilities' supply ends (utilities is wired after subscriptions). Call before the
// jobs start.
func (s *Service) WithSupplyEnds(e SupplyEnds) *Service {
	s.supplyEnds = e
	return s
}
