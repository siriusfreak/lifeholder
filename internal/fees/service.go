package fees

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service is the module's use cases. A member's run writes only rows they own (from their own
// bookings, broker accounts, letters and subscriptions); RLS lets each member read their own rows
// and the household's shared ones.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	bookings  Bookings
	brokers   Brokers
	subs      Subscriptions
	dunning   Dunning
	rates     Rates
	tasks     Tasks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

// windowStart is the first day of the 12 months that end today.
func windowStart(today time.Time) time.Time { return today.AddDate(0, -12, 1) }

// RunResult counts what a run did.
type RunResult struct {
	Items, Changed, Removed, Hints, Tasks int
	FXChecked, FXNoRate                   int
}

func visOf(shared bool) scope.Visibility {
	if shared {
		return scope.Household
	}
	return scope.Private
}

// accountStat is how one visible account converted foreign currency in the window.
type accountStat struct {
	label    string
	shared   bool
	checked  int
	share    decimal.Decimal
	explicit bool
}

// Audit is a member's run: it reads the member's own payments, broker fees, dunning letters and
// subscriptions of the last 12 months, stores the fees found (a member's mark «not a fee» stays),
// derives the hints and opens to-dos for the biggest.
func (s *Service) Audit(ctx context.Context, sc scope.Scope) (RunResult, error) {
	var res RunResult
	today := s.today()
	from := windowStart(today)
	var items []Item
	kinds := map[string]string{}
	keep := map[uuid.UUID]bool{} // converted payments whose markup could not be judged now: keep the stored one
	stats := map[string]*accountStat{}
	var statOrder []string

	var letters []DunningFee
	if s.dunning != nil {
		var err error
		if letters, err = s.dunning.DunningFees(ctx, sc); err != nil {
			return res, err
		}
	}

	if s.bookings != nil {
		bs, err := s.bookings.FeeBookings(ctx, sc, finport.FeeBookingFilter{From: from, To: today})
		if err != nil {
			return res, err
		}
		rates, failed := s.loadRates(ctx, sc, bs)
		for _, b := range bs {
			key := "account:" + b.AccountID.String()
			kinds[key] = b.AccountKind
			fx, fs := bookingFees(b, rates[foreignCcy(b)])
			if b.Foreign != nil {
				if fx.Checked {
					res.FXChecked++
					st, ok := stats[key]
					if !ok {
						st = &accountStat{label: b.AccountName, shared: b.Shared}
						stats[key] = st
						statOrder = append(statOrder, key)
					}
					st.checked++
					st.share = st.share.Add(fx.Share)
					st.explicit = st.explicit || fx.Explicit.Sign() > 0
				} else if failed[b.Foreign.Currency] {
					res.FXNoRate++
				}
			}
			if b.OwnerID != sc.UserID {
				continue
			}
			base := Item{OwnerID: b.OwnerID, Visibility: visOf(b.Shared), SourceKind: SourceTransaction, SourceID: b.ID,
				AccountKey: key, AccountLabel: b.AccountName, Counterparty: b.Name, BookedOn: civil(b.BookingDate)}
			for _, f := range fs {
				it := base
				it.Kind, it.Detail, it.Amount, it.FX = f.Kind, f.Detail, f.Amount, f.Check
				items = append(items, it)
			}
			if b.Foreign != nil && !fx.Checked && failed[b.Foreign.Currency] {
				keep[b.ID] = true
			}
		}
		// A booking that paid a dunning letter is the claim (its fees, a Rücklastschrift's costs
		// among them, count from the letter).
		letterPayments := map[uuid.UUID]bool{}
		for _, l := range letters {
			if l.PaymentTxID != nil {
				letterPayments[*l.PaymentTxID] = true
			}
		}
		items = slices.DeleteFunc(items, func(it Item) bool {
			return (it.Kind == KindDunning || it.Kind == KindReturnDebit) && it.SourceKind == SourceTransaction && letterPayments[it.SourceID]
		})
	}

	if s.brokers != nil {
		fs, err := s.brokers.BrokerFees(ctx, sc, from, today)
		if err != nil {
			return res, err
		}
		for _, f := range fs {
			if f.OwnerID != sc.UserID || f.Amount.Sign() <= 0 {
				continue
			}
			items = append(items, Item{OwnerID: f.OwnerID, Visibility: visOf(f.Shared), Kind: KindBroker, SourceKind: SourceBrokerEvent,
				SourceID: f.ID, AccountKey: "broker:" + f.AccountID.String(), AccountLabel: f.AccountLabel, Counterparty: f.Description,
				BookedOn: civil(f.Date), Amount: f.Amount.Round(2), Detail: brokerDetail(f.Kind)})
		}
	}

	for _, l := range letters {
		if l.Contested || l.Fees.Sign() <= 0 || l.Day.Before(from) || l.Day.After(today) {
			continue
		}
		items = append(items, Item{OwnerID: sc.UserID, Visibility: scope.Private, Kind: KindDunning, SourceKind: SourceDunning,
			SourceID: l.LetterID, AccountKey: "dunning", Counterparty: l.Creditor, BookedOn: civil(l.Day), Amount: l.Fees.Round(2),
			Claimed: !l.Paid, Detail: "letter"})
	}

	yearlyExtra := map[string]decimal.Decimal{}
	if s.subs != nil {
		subItems, extra, err := s.subscriptionFees(ctx, sc, from, today)
		if err != nil {
			return res, err
		}
		items = append(items, subItems...)
		yearlyExtra = extra
	}

	var alts []altCard
	for _, k := range statOrder {
		st := stats[k]
		if st.checked >= 2 && !st.explicit && st.share.DivRound(decimal.NewFromInt(int64(st.checked)), 6).LessThanOrEqual(altMaxShare) {
			alts = append(alts, altCard{Key: k, Label: st.label, Shared: st.shared})
		}
	}
	sort.SliceStable(alts, func(i, j int) bool { return stats[alts[i].Key].checked > stats[alts[j].Key].checked })

	changedHousehold := false
	var closeKeys []string
	var hints []Hint
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		existing, err := listItems(ctx, tx, time.Time{}, true)
		if err != nil {
			return err
		}
		old := map[itemKey]Item{}
		for _, it := range existing {
			old[it.key()] = it
		}
		seen := map[itemKey]bool{}
		for _, it := range items {
			k := it.key()
			if seen[k] {
				continue
			}
			seen[k] = true
			prev, had := old[k]
			if had && prev.fingerprint() == it.fingerprint() {
				continue
			}
			if err := upsertItem(ctx, tx, sc, it); err != nil {
				return err
			}
			res.Changed++
			if it.Visibility == scope.Household || (had && prev.Visibility == scope.Household) {
				changedHousehold = true
			}
		}
		res.Items = len(seen)
		var drop []uuid.UUID
		for k, it := range old {
			if seen[k] {
				continue
			}
			inWindow := !it.BookedOn.Before(from)
			if inWindow && (it.Dismissed || (it.Kind == KindFXMarkup && keep[it.SourceID])) {
				continue
			}
			drop = append(drop, it.ID)
			if it.Visibility == scope.Household {
				changedHousehold = true
			}
		}
		if len(drop) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM fee_items WHERE id = ANY($1) AND owner_id = lh_user_id()`, drop); err != nil {
				return err
			}
			res.Removed = len(drop)
		}
		if _, err := tx.Exec(ctx, `UPDATE fee_items SET seen_at = now() WHERE owner_id = lh_user_id()`); err != nil {
			return err
		}

		// Hints from the owner's live items of the window.
		live, err := listItems(ctx, tx, from, true)
		if err != nil {
			return err
		}
		built := buildHints(live, hintInput{AccountKinds: kinds, YearlyExtra: yearlyExtra, Alternatives: alts})
		oldHints, err := listHints(ctx, tx, true)
		if err != nil {
			return err
		}
		prevHint := map[string]Hint{}
		for _, h := range oldHints {
			prevHint[h.Code+"|"+h.AccountKey] = h
		}
		keepHint := map[string]bool{}
		for _, h := range built {
			k := h.Code + "|" + h.AccountKey
			keepHint[k] = true
			prev, had := prevHint[k]
			if had && prev.fingerprint() == h.fingerprint() {
				hints = append(hints, prev)
				continue
			}
			id, err := upsertHint(ctx, tx, sc, h)
			if err != nil {
				return err
			}
			h.ID = id
			if had {
				h.Dismissed, h.TaskKey = prev.Dismissed, prev.TaskKey
			}
			hints = append(hints, h)
			res.Changed++
			if h.Visibility == scope.Household || (had && prev.Visibility == scope.Household) {
				changedHousehold = true
			}
		}
		var dropHints []uuid.UUID
		for k, h := range prevHint {
			if keepHint[k] {
				continue
			}
			dropHints = append(dropHints, h.ID)
			if h.TaskKey != "" {
				closeKeys = append(closeKeys, h.TaskKey)
			}
			if h.Visibility == scope.Household {
				changedHousehold = true
			}
			res.Changed++
		}
		if len(dropHints) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM fee_hints WHERE id = ANY($1) AND owner_id = lh_user_id()`, dropHints); err != nil {
				return err
			}
		}
		res.Hints = len(hints)
		if res.Changed+res.Removed > 0 {
			vis := scope.Private
			if changedHousehold {
				vis = scope.Household
			}
			return s.publish(ctx, tx, sc, vis, "system")
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	s.closeKeys(ctx, sc, closeKeys)
	n, err := s.syncTasks(ctx, sc, hints)
	res.Tasks = n
	return res, err
}

// altMaxShare: an account whose conversions cost at most this much above the ECB rate on average
// (and print no fee) is the card to pay abroad with.
var altMaxShare = decimal.RequireFromString("0.005")

func brokerDetail(kind string) string {
	switch kind {
	case "buy", "sell":
		return "trade"
	case "fee":
		return "fee"
	}
	return "other"
}

func foreignCcy(b finport.FeeBooking) string {
	if b.Foreign == nil {
		return ""
	}
	return b.Foreign.Currency
}

// loadRates fetches the ECB rates of each foreign currency once for the run's day range; a
// currency whose rates fail is reported in failed (its stored markups stay).
func (s *Service) loadRates(ctx context.Context, sc scope.Scope, bs []finport.FeeBooking) (map[string]map[string]decimal.Decimal, map[string]bool) {
	type span struct{ from, to time.Time }
	spans := map[string]*span{}
	for _, b := range bs {
		if b.Foreign == nil || b.Currency != "EUR" {
			continue
		}
		d := civil(fxDay(b))
		sp, ok := spans[b.Foreign.Currency]
		if !ok {
			spans[b.Foreign.Currency] = &span{d, d}
			continue
		}
		if d.Before(sp.from) {
			sp.from = d
		}
		if d.After(sp.to) {
			sp.to = d
		}
	}
	out := map[string]map[string]decimal.Decimal{}
	failed := map[string]bool{}
	ccys := make([]string, 0, len(spans))
	for c := range spans {
		ccys = append(ccys, c)
	}
	sort.Strings(ccys)
	for _, c := range ccys {
		sp := spans[c]
		if s.rates == nil {
			failed[c] = true
			continue
		}
		r, err := s.rates.Rates(ctx, sc, c, sp.from.AddDate(0, 0, -rateLookback), sp.to)
		if err != nil {
			s.logger.WarnContext(ctx, "fees: ECB rates unavailable", "currency", c, "err", err)
			failed[c] = true
			continue
		}
		out[c] = r
	}
	return out, failed
}

// priceRiseCost is what a subscription's price changes cost up to end: each period's price above
// the price before the first rise, times its charges (an estimate). rise is the current price
// minus that base: a step down after a rise counts against it, so a price that wobbles around one
// level costs nothing. last is the day of the latest change.
func priceRiseCost(cadence string, changes []subport.PriceChange, end time.Time) (cost, rise decimal.Decimal, last time.Time) {
	cs := slices.Clone(changes)
	slices.SortStableFunc(cs, func(a, b subport.PriceChange) int { return a.On.Compare(b.On) })
	if len(cs) == 0 {
		return
	}
	base := cs[0].Old
	for i, pc := range cs {
		on := civil(pc.On)
		n := chargesBetween(cadence, on, end)
		if i+1 < len(cs) {
			n -= chargesBetween(cadence, civil(cs[i+1].On), end)
		}
		if d := pc.New.Sub(base); d.Sign() > 0 && n > 0 {
			cost = cost.Add(d.Mul(decimal.NewFromInt(int64(n))))
		}
		last = on
	}
	return cost, cs[len(cs)-1].New.Sub(base), last
}

// subscriptionFees: what price rises cost since they happened (each charge at the new price minus
// the old one, counted by cadence: an estimate) and the Ratenzuschlag of insurances paid in
// instalments (estimate). Only the caller's own subscriptions; suggestions do not count.
func (s *Service) subscriptionFees(ctx context.Context, sc scope.Scope, from, today time.Time) ([]Item, map[string]decimal.Decimal, error) {
	var out []Item
	extra := map[string]decimal.Decimal{}
	rs, err := s.subs.ReviewSubscriptions(ctx, sc, from, today)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rs {
		// Rent and loans are no subscription prices: the rent module owns a Mieterhöhung (§9.41).
		if r.OwnerID != sc.UserID || r.Status == "suggested" || r.Currency != "" && r.Currency != "EUR" ||
			r.Category == "rent" || r.Category == "loan" {
			continue
		}
		end := today
		if r.CancelledOn != nil && r.CancelledOn.Before(end) {
			end = civil(*r.CancelledOn)
		}
		cost, rise, last := priceRiseCost(r.Cadence, r.PriceChanges, end)
		if cost.Sign() <= 0 || rise.Sign() <= 0 {
			continue
		}
		key := "subscription:" + r.ID.String()
		out = append(out, Item{OwnerID: r.OwnerID, Visibility: r.Visibility, Kind: KindPriceRise, SourceKind: SourceSubscription,
			SourceID: r.ID, AccountKey: key, AccountLabel: r.Name, Counterparty: r.Name, BookedOn: last, Amount: cost.Round(2),
			Estimated: true, Detail: "price_change"})
		if r.CancelledOn == nil && r.Status != "cancelled" {
			extra[key] = rise.Mul(decimal.NewFromInt(int64(periodsPerYear(r.Cadence)))).Round(2)
		}
	}
	ps, err := s.subs.PlannedSubscriptions(ctx, sc)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range ps {
		if p.OwnerID != sc.UserID || p.Variable || p.Currency != "" && p.Currency != "EUR" || !insurance(p.Category, p.Name) {
			continue
		}
		sur, ok := instalmentSurcharge(p.Cadence, p.Amount)
		if !ok || sur.Sign() <= 0 {
			continue
		}
		on := today
		if p.LastCharge != nil {
			on = civil(*p.LastCharge)
		}
		if on.Before(from) {
			continue
		}
		key := "subscription:" + p.ID.String()
		out = append(out, Item{OwnerID: p.OwnerID, Visibility: p.Visibility, Kind: KindInstalment, SourceKind: SourceSubscription,
			SourceID: p.ID, AccountKey: key, AccountLabel: p.Name, Counterparty: p.Name, BookedOn: on, Amount: sur,
			Estimated: true, Detail: p.Cadence})
	}
	return out, extra, nil
}

// rxHealthInsurer names a Kranken- or Pflegekasse (statutory or private): subscriptions keep one
// flat «insurance» category, so the payee's name tells health insurance apart.
var rxHealthInsurer = regexp.MustCompile(`(?i)krankenkasse|krankenversicherung|krankenvers\b|pflegekasse|pflegeversicherung|` +
	`pflegevers\b|\bkv\b|\bpkv\b|\bgkv\b|\btk\b|techniker|\baok\b|barmer|\bdak\b|\bikk\b|\bbkk\b|\bkkh\b|\bhek\b|\bhkk\b|` +
	`knappschaft|\bsbk\b|viactiv|mhplus|health insurance`)

// insurance: private insurances charge a Ratenzuschlag; health and care insurance (statutory or
// private) is paid monthly without one, and the statutory one cannot be paid yearly at all.
func insurance(category, name string) bool {
	if category != "insurance" && !strings.HasPrefix(category, "insurance.") || category == "insurance.health" {
		return false
	}
	return !rxHealthInsurer.MatchString(name)
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectAudit, SubjectID: sc.UserID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: origin})
}

// ---- to-dos ----

// taskKey is the dedupe key of a hint's to-do: one per code and account (a to-do the owner closed
// or deleted is not opened again for the same hint).
func taskKey(h Hint) string { return "fees.hint:" + h.Code + ":" + h.AccountKey }

// syncTasks opens a to-do for the top hints of the owner's (taskHints) and closes those of hints
// dismissed or fallen below taskMin.
func (s *Service) syncTasks(ctx context.Context, sc scope.Scope, hints []Hint) (int, error) {
	if s.tasks == nil {
		return 0, nil
	}
	locale := "en"
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return 0, err
	}
	sort.SliceStable(hints, func(i, j int) bool { return hints[i].Saving.GreaterThan(hints[j].Saving) })
	want := taskHints(hints)
	var closeKeys []string
	created := 0
	for _, h := range hints {
		k := h.Code + "|" + h.AccountKey
		switch {
		case want[k] && h.TaskKey == "":
			key := taskKey(h)
			title, notes := taskText(h, locale)
			if _, ok, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectHint,
				SourceID: h.ID, DedupeKey: key, Visibility: h.Visibility}); err != nil {
				return created, err
			} else if ok {
				created++
			}
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveTaskKey(ctx, tx, h.ID, key) }); err != nil {
				return created, err
			}
		case h.TaskKey != "" && (h.Dismissed || h.Saving.LessThan(taskMin)):
			closeKeys = append(closeKeys, h.TaskKey)
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveTaskKey(ctx, tx, h.ID, "") }); err != nil {
				return created, err
			}
		}
	}
	s.closeKeys(ctx, sc, closeKeys)
	return created, nil
}

func (s *Service) closeKeys(ctx context.Context, sc scope.Scope, keys []string) {
	if s.tasks == nil {
		return
	}
	for _, k := range keys {
		if _, err := s.tasks.CloseTask(ctx, sc, k); err != nil {
			s.logger.WarnContext(ctx, "fees: closing a to-do failed", "err", err)
		}
	}
}
