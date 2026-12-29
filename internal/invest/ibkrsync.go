package invest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// IBKR sync by explicit date ranges. The Flex query's saved period does not matter: every
// request names fd/td. The connection remembers the contiguous range of days it has imported
// (covered_from..covered_to):
//
//   - nothing covered yet: backfill history_start..yesterday in windows of at most 365 days,
//     oldest first;
//   - history_start moved before covered_from: backfill the gap, newest window first, so the
//     covered range stays contiguous after every window (a run cut short resumes correctly);
//   - then always re-read covered_to − 7 days .. yesterday, which picks up late bookings
//     (dividends, corrections). Today is never asked for: the daily job runs before IBKR's
//     day (New York) has even started, and a partial day would only move holdings back and forth.
//
// Re-reading is harmless: events are unique per IBKR transaction id and prices per day.

// resyncOverlap is how far back an incremental sync re-reads before the covered range's end.
const resyncOverlap = 7 * 24 * time.Hour

func dateOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func addDays(t time.Time, n int) time.Time { return t.AddDate(0, 0, n) }

// splitRange cuts from..to (both included) into windows of at most MaxFlexRangeDays days,
// oldest first. The windows are cut back from to, so a short remainder is the oldest window
// (usually before the account existed), never the most recent one.
func splitRange(from, to time.Time) []FlexRange {
	var out []FlexRange
	for end := to; !end.Before(from); {
		start := addDays(end, -(MaxFlexRangeDays - 1))
		if start.Before(from) {
			start = from
		}
		out = append(out, FlexRange{From: start, To: end})
		end = addDays(start, -1)
	}
	slices.Reverse(out)
	return out
}

// planWindows returns the ranges one sync requests, in order. covered is nil before the first
// successful sync. All dates are days (UTC midnight).
func planWindows(historyStart time.Time, coveredFrom, coveredTo *time.Time, now time.Time) []FlexRange {
	today := dateOnly(now)
	yesterday := addDays(today, -1)
	hs := dateOnly(historyStart)
	if hs.After(yesterday) {
		hs = yesterday
	}
	if coveredFrom == nil || coveredTo == nil {
		return splitRange(hs, yesterday)
	}
	cf, ct := dateOnly(*coveredFrom), dateOnly(*coveredTo)
	var out []FlexRange
	// The gap goes newest first, so the covered range grows downwards contiguously.
	if gap := splitRange(hs, addDays(cf, -1)); len(gap) > 0 {
		slices.Reverse(gap)
		out = append(out, gap...)
	}
	from := ct.Add(-resyncOverlap)
	if from.Before(hs) {
		from = hs
	}
	if from.After(yesterday) {
		from = yesterday
	}
	// Do not spend a request on the overlap alone: when it would push the range past one window,
	// re-read less of the already covered days.
	if (FlexRange{From: from, To: yesterday}).Days() > MaxFlexRangeDays {
		if alt := addDays(yesterday, -(MaxFlexRangeDays - 1)); !alt.After(addDays(ct, 1)) {
			from = alt
		}
	}
	return append(out, splitRange(from, yesterday)...)
}

// ---- reconciliation with IBKR's open positions ----

// netHoldings is the ledger's quantity per ISIN over time, unclamped: a sale of units whose
// purchase predates the imported history drives it negative, which is exactly the gap a
// reconciling transfer has to fill (before that sale).
type netHoldings map[string][]netPoint

type netPoint struct {
	day   time.Time
	qty   decimal.Decimal // after every event of day
	sold  bool            // a sale or transfer out of the instrument that day
	added bool            // a buy or transfer in of the instrument that day
}

// Reconciling transfers name in the last part of their source id how they were dated, so a later
// run knows which of them history may replace. Older ones have no tag and count as reconOpen.
const (
	reconOpen   = "open" // held since before the fetched days: history imported later may explain it
	reconChange = "chg"  // a change between two snapshots (a move to or from another account)
	// reconPre is a change booked on the previous snapshot's day because units also left during
	// the span (they need lots); it counts from the next day when compared with the snapshots.
	reconPre = "pre"
)

// reconTag is the dating tag of a reconciling transfer's source id ("" for older ones).
func reconTag(sourceID string) string {
	parts := strings.Split(strings.TrimPrefix(sourceID, reconSourcePrefix), ":")
	if len(parts) >= 4 {
		return parts[3]
	}
	return ""
}

// reconEffective is the day from which a reconciling transfer counts against the snapshots.
func reconEffective(day time.Time, tag string) time.Time {
	day = dateOnly(day)
	if tag == reconPre {
		return addDays(day, 1)
	}
	return day
}

// ledgerNet builds netHoldings from an account's events in (trade_date, seq) order. A reconciling
// transfer tagged reconPre counts from the next day (as the snapshots see it).
func ledgerNet(evs []Event) netHoldings {
	type item struct {
		e   Event
		day time.Time
	}
	items := make([]item, 0, len(evs))
	for _, e := range evs {
		day := dateOnly(e.TradeDate)
		if e.Source == SourceIBKR && strings.HasPrefix(e.SourceID, reconSourcePrefix) {
			day = reconEffective(day, reconTag(e.SourceID))
		}
		items = append(items, item{e, day})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].day.Before(items[j].day) })
	out := netHoldings{}
	cur := map[string]decimal.Decimal{}
	for _, it := range items {
		e := it.e
		if e.Instrument == nil || e.Quantity.IsZero() {
			continue
		}
		isin := e.Instrument.ISIN
		q := cur[isin]
		switch e.Kind {
		case KindBuy, KindTransferIn:
			q = q.Add(e.Quantity.Abs())
		case KindSell, KindTransferOut:
			q = q.Sub(e.Quantity.Abs())
		case KindCorporateAction:
			// As Ledger.split: applies only to a positive holding that stays positive.
			if q.IsPositive() && q.Add(e.Quantity).IsPositive() {
				q = q.Add(e.Quantity)
			}
		default:
			continue
		}
		before := cur[isin]
		cur[isin] = q
		day := it.day
		sold := e.Kind == KindSell || e.Kind == KindTransferOut
		added := q.GreaterThan(before)
		pts := out[isin]
		if n := len(pts); n > 0 && pts[n-1].day.Equal(day) {
			pts[n-1].qty = q
			pts[n-1].sold = pts[n-1].sold || sold
			pts[n-1].added = pts[n-1].added || added
		} else {
			pts = append(pts, netPoint{day: day, qty: q, sold: sold, added: added})
		}
		out[isin] = pts
	}
	return out
}

// at is the quantity of isin at the end of day.
func (n netHoldings) at(isin string, day time.Time) decimal.Decimal {
	pts := n[isin]
	i := sort.Search(len(pts), func(i int) bool { return pts[i].day.After(day) })
	if i == 0 {
		return decimal.Zero
	}
	return pts[i-1].qty
}

// firstNegative is the first day the ledger's quantity of isin is negative (zero if never).
func (n netHoldings) firstNegative(isin string) time.Time {
	for _, p := range n[isin] {
		if p.qty.IsNegative() {
			return p.day
		}
	}
	return time.Time{}
}

// soldIn reports whether units of isin left the ledger on a day in (from, to].
func (n netHoldings) soldIn(isin string, from, to time.Time) bool {
	for _, p := range n[isin] {
		if p.day.After(from) && !p.day.After(to) && p.sold {
			return true
		}
	}
	return false
}

// addedIn reports whether units of isin entered the ledger on a day in (from, to].
func (n netHoldings) addedIn(isin string, from, to time.Time) bool {
	for _, p := range n[isin] {
		if p.day.After(from) && !p.day.After(to) && p.added {
			return true
		}
	}
	return false
}

// lateStartSlack is how long after the first statement of another account in the same query an
// account's first statement may begin (weekends, holidays) before it counts as opened later.
const lateStartSlack = 5

// reconcileStep walks the account's snapshots oldest first and returns the transfers that make the
// ledger equal IBKR's open positions on every snapshot day: the holding from before the fetched
// days first, then every later change at the span where it happened, so a move between two
// accounts is out on one and in on the other at the same days and the oldest units keep their
// date. Instead it returns stored reconciling transfers to drop first when imported history now
// explains them (dropped remembers those, so a span is reset at most once per run). snaps are the
// account's readable daily snapshots of this run, oldest first. lateStart reports that the
// account's statements began well after another account's of the same query: it was opened (or
// joined the query) then, so units it holds on its first day arrived then (not at IBKR's
// carried-over open date).
func reconcileStep(snaps []HoldingSnapshot, net netHoldings, existing []reconEvent,
	dropped map[string]bool, lateStart bool) (ins []NewEvent, del []uuid.UUID) {
	if len(snaps) == 0 {
		return nil, nil
	}
	isins := map[string]bool{}
	for _, sn := range snaps {
		for isin := range sn.Positions {
			isins[isin] = true
		}
	}
	for isin := range net {
		for _, sn := range snaps {
			if !net.at(isin, sn.Day).IsZero() {
				isins[isin] = true
				break
			}
		}
	}
	sorted := make([]string, 0, len(isins))
	for isin := range isins {
		sorted = append(sorted, isin)
	}
	sort.Strings(sorted)
	for _, isin := range sorted {
		// A short position: the ledger only models long holdings, so such a day says nothing.
		var pts []HoldingSnapshot
		for _, sn := range snaps {
			if !sn.Positions[isin].Quantity.IsNegative() {
				pts = append(pts, sn)
			}
		}
		var mine []NewEvent
		var drop []uuid.UUID
		booked := decimal.Zero
		for j := range pts {
			c := pts[j].Positions[isin].Quantity.Sub(net.at(isin, pts[j].Day)).Sub(booked)
			if c.IsZero() {
				continue
			}
			if drop = staleRecon(isin, c, pts, j, existing, dropped); len(drop) > 0 {
				break
			}
			mine = append(mine, reconTransfer(isin, c, pts, j, net, lateStart && pts[0].Day.Equal(snaps[0].Day)))
			booked = booked.Add(c)
		}
		if len(drop) > 0 {
			// Start over for this ISIN once the stale transfers are gone.
			del = append(del, drop...)
			continue
		}
		ins = append(ins, mine...)
	}
	return ins, del
}

// staleRecon returns the stored reconciling transfers that stand in for history now imported:
// a change of c is needed at pts[j], and transfers booked there point the other way (the ledger
// now has the units twice). At the first snapshot only the transfers for units held from before
// the fetched days count (a later move keeps its date); inside the days, those booked in the span
// where the change appears, older-style and opening ones first.
func staleRecon(isin string, c decimal.Decimal, pts []HoldingSnapshot, j int, existing []reconEvent,
	dropped map[string]bool) []uuid.UUID {
	key := isin + "|" + pts[j].Day.Format(time.DateOnly)
	if dropped[key] {
		return nil
	}
	in := func(r reconEvent) bool {
		eff := reconEffective(r.day, r.tag)
		if j == 0 {
			return !eff.After(pts[0].Day)
		}
		return eff.After(pts[j-1].Day) && !eff.After(pts[j].Day)
	}
	opening := func(r reconEvent) bool { return r.tag == "" || r.tag == reconOpen }
	for _, group := range []func(reconEvent) bool{opening, func(r reconEvent) bool { return j > 0 && !opening(r) }} {
		sum := decimal.Zero
		var ids []uuid.UUID
		for _, r := range existing {
			if r.isin == isin && in(r) && group(r) {
				sum = sum.Add(r.qty)
				ids = append(ids, r.id)
			}
		}
		if len(ids) > 0 && !sum.IsZero() && sum.Sign() != c.Sign() {
			dropped[key] = true
			return ids
		}
	}
	return nil
}

// reconTransfer builds the transfer of c units of isin that appear at pts[j]: they arrived (or
// left) after pts[j-1]. A transfer in is dated the next day, or on pts[j-1]'s day when units also
// left during the span (events of a day replay in import order and the transfer is booked last;
// tagged reconPre); a transfer out is dated the next day too, so both sides of a move between two
// accounts get the same date, or at pts[j]'s day when units also arrived during the span.
// A difference present since the first snapshot predates the fetched data: a transfer in is
// dated at the position's open date or the day before the first snapshot (and before any sale
// the ledger could not cover), so earlier sales find their lots in FIFO order.
func reconTransfer(isin string, c decimal.Decimal, pts []HoldingSnapshot, j int, net netHoldings, lateStart bool) NewEvent {
	at := pts[j]
	pos, ok := at.Positions[isin]
	if !ok || !pos.Quantity.IsPositive() {
		for _, sn := range pts[j:] {
			if p, ok := sn.Positions[isin]; ok && p.Quantity.IsPositive() {
				pos = p
				break
			}
		}
	}
	var day time.Time
	tag := reconChange
	switch {
	case j == 0 && c.IsNegative():
		day, tag = pts[0].Day, reconOpen
	case j == 0:
		tag = reconOpen
		day = addDays(pts[0].Day, -1)
		if !lateStart && !pos.OpenDate.IsZero() && pos.OpenDate.Before(day) {
			day = pos.OpenDate
		}
		if neg := net.firstNegative(isin); !neg.IsZero() && !neg.After(day) {
			day = addDays(neg, -1)
		}
	case c.IsNegative():
		day = addDays(pts[j-1].Day, 1)
		if net.addedIn(isin, pts[j-1].Day, at.Day) {
			day = at.Day
		}
	default:
		day = addDays(pts[j-1].Day, 1)
		if net.soldIn(isin, pts[j-1].Day, at.Day) {
			day, tag = pts[j-1].Day, reconPre
		}
	}
	qty := c.Abs()
	e := NewEvent{ISIN: isin, TradeDate: day, Quantity: qty, Currency: "EUR", FXRate: decimal.NewFromInt(1),
		SourceID: fmt.Sprintf("%s%s:%s:%s:%s", reconSourcePrefix, isin, day.Format("20060102"), c.String(), tag),
		Raw: map[string]string{"reason": "reconcile_open_positions", "ibkr_position": at.Positions[isin].Quantity.String(),
			"report_date": at.Day.Format(time.DateOnly)}}
	if len(pos.Currency) == 3 && pos.FX.IsPositive() {
		e.Currency, e.FXRate = pos.Currency, pos.FX
	}
	if c.IsPositive() {
		e.Kind = KindTransferIn
		e.Description = "Units received without a trade (reconciled with IBKR open positions)"
		unit := pos.MarkPrice // in the position currency
		if pos.CostMoney.IsPositive() && pos.Quantity.IsPositive() {
			unit = pos.CostMoney.Div(pos.Quantity)
		} else if pos.CostPrice.IsPositive() {
			unit = pos.CostPrice
		}
		e.Price = unit.Round(8)
		e.Amount = unit.Mul(qty).Round(2)
		e.AmountEUR = unit.Mul(qty).Mul(e.FXRate).Round(2)
	} else {
		e.Kind = KindTransferOut
		e.Description = "Units delivered without a trade (reconciled with IBKR open positions)"
	}
	return e
}

// reconcile books transfers until the account's holdings equal IBKR's latest open positions.
// It returns how many transfers were booked or dropped.
func (s *Service) reconcile(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, snaps []HoldingSnapshot,
	lateStart bool, importID uuid.UUID) (int, error) {
	if len(snaps) == 0 {
		return 0, nil
	}
	changed := 0
	dropped := map[string]bool{}
	// One pass books every change; dropping stale transfers needs another pass per span they sat in.
	for range 32 {
		evs, err := accountEvents(ctx, tx, a.ID)
		if err != nil {
			return changed, err
		}
		existing, err := reconEvents(ctx, tx, a.ID)
		if err != nil {
			return changed, err
		}
		ins, del := reconcileStep(snaps, ledgerNet(evs), existing, dropped, lateStart)
		if len(ins) == 0 && len(del) == 0 {
			break
		}
		progress := len(del) > 0
		if err := deleteEvents(ctx, tx, del); err != nil {
			return changed, err
		}
		changed += len(del)
		for _, e := range ins {
			var inst uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM instruments WHERE owner_id = lh_user_id() AND isin = $1`, e.ISIN).Scan(&inst)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return changed, err
			}
			_, ok, err := insertEvent(ctx, tx, insertEventArgs{sc: sc, account: a, instrument: &inst, importID: importID,
				source: SourceIBKR, e: e})
			if err != nil {
				return changed, err
			}
			if ok {
				changed++
				progress = true
			}
		}
		if !progress {
			break // only ISINs without an instrument (or already booked) are left
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if err := s.refreshPositions(ctx, tx, sc, a, "ingest"); err != nil {
		return changed, err
	}
	return changed, s.publish(ctx, tx, KindEventsImported, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, "ingest",
		map[string]string{"import_id": importID.String(), "source": string(SourceIBKR)})
}
