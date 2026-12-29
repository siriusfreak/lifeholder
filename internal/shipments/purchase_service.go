package shipments

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds of the purchases (orders, returns, warranty).
const (
	KindPurchaseUpdated = "shipment.purchase_updated"
	KindReturnUpdated   = "shipment.return_updated"
	KindRefundReceived  = "shipment.refund_received"
	KindRefundOverdue   = "shipment.refund_overdue"
)

// purchaseKindSpecs declares them (KindSpecs appends them).
func purchaseKindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindPurchaseUpdated, SubjectKind: "order", Description: "an order's warranty settings changed (delivery day, Garantie, hidden)"},
		{Kind: KindReturnUpdated, SubjectKind: SubjectReturn, Description: "a return of goods started, changed or was decided by its owner (private)"},
		{Kind: KindRefundReceived, SubjectKind: SubjectReturn, Description: "the refund of a return arrived on an account (private)"},
		{Kind: KindRefundOverdue, SubjectKind: SubjectReturn, Description: "a return waited too long without a refund (private)"},
	}
}

// PurchaseSources are the other modules' ports the purchases read, bound once they are built
// (shipments is built before mail and finance).
type PurchaseSources struct {
	// Mail reads the caller's order extractions and return/refund mail (mail/port); nil = off.
	Mail mailport.PurchaseMail
	// Bookings reads the credits a refund may be (finance/port); nil = no refund matching.
	Bookings finport.Bookings
	// Tasks creates and closes «Возврат денег не пришёл» (tasks/port; Closer optional); nil = none.
	Tasks tasksport.Creator
	// Location is the household's zone (calendar days); default UTC.
	Location *time.Location
	// RefundAlertDays is how long a return may wait (default DefaultRefundAlertDays).
	RefundAlertDays int
}

// BindPurchases connects the purchases to their sources; main calls it before the jobs start.
func (s *Service) BindPurchases(p PurchaseSources) {
	if p.Location == nil {
		p.Location = time.UTC
	}
	if p.RefundAlertDays <= 0 {
		p.RefundAlertDays = DefaultRefundAlertDays
	}
	s.purchases = p
}

// PurchasesBound reports whether the purchases have a mail source (the sync job runs then).
func (s *Service) PurchasesBound() bool { return s.purchases.Mail != nil }

func (s *Service) loc() *time.Location {
	if s.purchases.Location == nil {
		return time.UTC
	}
	return s.purchases.Location
}

// dayIn is t's calendar day in loc as UTC midnight.
func dayIn(t time.Time, loc *time.Location) time.Time { return region.Day(t.In(loc)) }

func (s *Service) today() time.Time { return dayIn(s.clock.Now(), s.loc()) }

// PurchaseRun summarises one sync.
type PurchaseRun struct {
	Orders, OrdersChanged, Returns, Refunded, Overdue int
}

// SyncPurchases imports the caller's orders from mail, records returns (return mail, parcels sent
// back), looks for their refunds on the caller's accounts and opens or closes the «возврат денег
// не пришёл» to-dos. Everything runs in the caller's scope; returns and refund links are private.
func (s *Service) SyncPurchases(ctx context.Context, sc scope.Scope) (PurchaseRun, error) {
	var run PurchaseRun
	if s.purchases.Mail == nil {
		return run, ErrPurchasesOff
	}
	now := s.clock.Now()
	today := s.today()
	mailOrders, err := s.purchases.Mail.Orders(ctx, sc, now.Add(-purchaseHistory))
	if err != nil {
		return run, err
	}
	sigs, err := s.purchases.Mail.ReturnSignals(ctx, sc, mailport.ReturnFilter{Since: now.Add(-returnHistory)})
	if err != nil {
		return run, err
	}
	var credits []finport.Booking
	if s.purchases.Bookings != nil {
		all, err := s.purchases.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: today.Add(-returnHistory)})
		if err != nil {
			return run, err
		}
		for _, b := range all {
			if b.Amount.IsPositive() && !b.IsTransfer {
				credits = append(credits, b)
			}
		}
	}
	var rows []*storedReturn
	var received []storedReturn
	locale := "en"
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale); err != nil {
			return err
		}
		groups := groupMailOrders(mailOrders)
		groupOrder := map[string]uuid.UUID{}
		var firstChanged uuid.UUID
		for _, g := range groups {
			id, changed, err := upsertMailOrder(ctx, tx, sc, g)
			if err != nil {
				return err
			}
			if changed {
				run.OrdersChanged++
				if firstChanged == uuid.Nil {
					firstChanged = id
				}
			}
			groupOrder[g.id] = id
			if err := linkShipmentsByEmail(ctx, tx, id, g.emailIDs); err != nil {
				return err
			}
		}
		if firstChanged != uuid.Nil {
			// One event per run (not per order): the owner's «Гарантии» list refreshes.
			if err := s.publisher.Publish(ctx, tx, events.Event{Kind: KindPurchaseUpdated, SubjectKind: "order",
				SubjectID: firstChanged, OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private,
				Origin: "ingest"}); err != nil {
				return err
			}
		}
		infos, err := loadOrderInfos(ctx, tx)
		if err != nil {
			return err
		}
		run.Orders = len(infos)
		byID := map[uuid.UUID]*orderInfo{}
		for _, o := range infos {
			byID[o.ID] = o
		}
		for _, g := range groups {
			o := byID[groupOrder[g.id]]
			if o == nil {
				continue
			}
			if len(g.items) > 0 {
				o.Items = g.items // with prices
			}
			for _, x := range g.extractionIDs {
				if !containsID(o.ExtractionIDs, x) {
					o.ExtractionIDs = append(o.ExtractionIDs, x)
				}
			}
			if o.Total == nil {
				o.Total = g.total
			}
		}
		// Locked: a decision the owner makes meanwhile (DecideReturn locks its row) waits for this run
		// and is not overwritten by it.
		stored, err := loadReturns(ctx, tx, true)
		if err != nil {
			return err
		}
		rows, received, err = s.reconcileReturns(ctx, tx, sc, stored, infos, byID, sigs, credits, today)
		return err
	})
	if err != nil {
		return run, err
	}
	run.Returns = len(rows)
	run.Refunded = len(received)
	overdue, err := s.returnTasks(ctx, sc, rows, today, locale)
	run.Overdue = overdue
	if err != nil {
		return run, err
	}
	return run, s.closeStalePickups(ctx, sc, now)
}

// stalePickupDays: a parcel the carrier last reported at a pickup point this long ago was picked
// up or sent back long since — its «Забрать посылку» to-do is over.
const stalePickupDays = 14

// closeStalePickups closes the caller's pickup to-dos (rule dedupe key «pickup:<id>»,
// pipelines/seeds.go) of the parcels they see whose pickup status is older than stalePickupDays or that
// the expire run closed as pickup_expired. Daily and on start
// (the purchases sync), so it is also the backfill of to-dos a re-ingest of old mail created; a
// to-do the owner completed, dismissed or deleted is left alone (Closer).
func (s *Service) closeStalePickups(ctx context.Context, sc scope.Scope, now time.Time) error {
	closer, ok := s.purchases.Tasks.(tasksport.Closer)
	if !ok {
		return nil
	}
	var ids []uuid.UUID
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// Also the pickups the expire run turned into a problem or closed (closed_reason
		// pickup_expired), for three months.
		return tx.QueryRow(ctx, `SELECT COALESCE(array_agg(id), '{}') FROM shipments
			WHERE (status = 'ready_for_pickup' AND last_event_at < $1)
			   OR (closed_reason = 'pickup_expired' AND last_event_at >= $2)`,
			now.AddDate(0, 0, -stalePickupDays), now.AddDate(0, 0, -90)).Scan(&ids)
	}); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := closer.CloseTask(ctx, sc, "pickup:"+id.String()); err != nil {
			return err
		}
	}
	return nil
}

func containsID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// signature is what a stored return's row holds, to write only the ones that changed.
func (r *storedReturn) signature() string {
	d := func(p *decimal.Decimal) string {
		if p == nil {
			return "-"
		}
		return p.StringFixed(2)
	}
	t := func(p *time.Time) string {
		if p == nil {
			return "-"
		}
		return p.Format(time.DateOnly)
	}
	u := func(p *uuid.UUID) string {
		if p == nil {
			return "-"
		}
		return p.String()
	}
	return strings.Join([]string{u(r.OrderID), u(r.ShipmentID), r.Merchant, r.OrderRef, r.Item, d(r.ExpectedAmount), r.Currency,
		r.StartedOn.Format(time.DateOnly), r.Source, u(r.StartEmailID), u(r.RefundEmailID), t(r.RefundAnnouncedOn),
		u(r.RefundTxID), d(r.RefundAmount), t(r.RefundedOn), string(r.Status), fmt.Sprint(r.Manual, r.TaskOpen, r.TaskSeq)}, "|")
}

// reconcileReturns brings the caller's returns up to date in tx: new ones from parcels sent back
// and return mail, refunds announced by mail, refunds found among the credits. It writes the rows
// that changed and the refund links and returns every return plus those whose money just came.
func (s *Service) reconcileReturns(ctx context.Context, tx pgx.Tx, sc scope.Scope, stored []storedReturn, infos []*orderInfo,
	byID map[uuid.UUID]*orderInfo, sigs []mailport.ReturnSignal, credits []finport.Booking, today time.Time) (
	[]*storedReturn, []storedReturn, error) {
	loc := s.loc()
	byKey := map[string]*storedReturn{}
	before := map[string]string{}
	wasOpen := map[string]bool{}
	var rows []*storedReturn
	for i := range stored {
		r := &stored[i]
		byKey[r.key] = r
		before[r.key] = r.signature()
		wasOpen[r.key] = r.Status.Open()
		rows = append(rows, r)
	}
	ensure := func(key string, started time.Time, source string) *storedReturn {
		if r := byKey[key]; r != nil {
			return r
		}
		r := &storedReturn{key: key, Return: Return{StartedOn: started, Source: source, Status: ReturnAwaiting, Currency: "EUR"}}
		byKey[key] = r
		rows = append(rows, r)
		return r
	}
	attachOrder := func(r *storedReturn, o *orderInfo) {
		if o == nil {
			return
		}
		id := o.ID
		r.OrderID = &id
		if r.Merchant == "" {
			r.Merchant = o.Merchant
			if r.Merchant == "" {
				r.Merchant = ShopDisplayName(o.Shop)
			}
		}
		if r.OrderRef == "" {
			r.OrderRef = o.Ref
		}
		if o.Currency != "" && len(o.Currency) == 3 {
			r.Currency = o.Currency
		}
	}

	// Parcels the carrier sent back (a refused or undeliverable parcel, or a return shipped with a
	// tracked label the owner added).
	parcels, err := returnedShipments(ctx, tx, today.Add(-returnHistory))
	if err != nil {
		return nil, nil, err
	}
	for _, p := range parcels {
		key := "shipment:" + p.id.String()
		var o *orderInfo
		if p.orderID != nil {
			o = byID[*p.orderID]
			key = "order:" + p.orderID.String()
		}
		day := dayIn(p.at, loc)
		r := ensure(key, day, "shipment")
		if r.Manual {
			continue
		}
		id := p.id
		if r.ShipmentID == nil {
			r.ShipmentID = &id
		}
		if day.Before(r.StartedOn) {
			r.StartedOn = day
		}
		attachOrder(r, o)
	}

	// Return and refund mail, oldest first.
	sort.SliceStable(sigs, func(i, j int) bool { return sigs[i].ReceivedAt.Before(sigs[j].ReceivedAt) })
	byRef := map[string]*storedReturn{}
	for _, r := range rows {
		if k := refKey(r.OrderRef); k != "" && r.OrderID == nil {
			byRef[k] = r
		}
	}
	for _, sig := range sigs {
		o := matchOrderForSignal(sig, infos)
		day := dayIn(sig.ReceivedAt, loc)
		var r *storedReturn
		switch {
		case o != nil:
			r = ensure("order:"+o.ID.String(), day, "mail")
		case byRef[refKey(sig.OrderRef)] != nil && refKey(sig.OrderRef) != "":
			r = byRef[refKey(sig.OrderRef)]
		case sig.Kind == mailport.RefundIssued:
			// A refund with no return and no order of ours (a cancelled booking, a PayPal refund of
			// something not ordered by mail): nothing to wait for.
			continue
		case refKey(sig.OrderRef) == "" && sig.Item == "":
			// Nothing identifies the goods: the label mail and the drop-off mail of one return are one
			// return of that merchant; a mail naming no shop at all (a carrier's) starts none.
			if strings.TrimSpace(sig.Merchant) == "" {
				continue
			}
			if r = nearbyReturn(rows, sig.Merchant, day); r == nil {
				r = ensure("email:"+sig.EmailID.String(), day, "mail")
			}
		default:
			r = ensure("email:"+sig.EmailID.String(), day, "mail")
			if k := refKey(sig.OrderRef); k != "" {
				byRef[k] = r
			}
		}
		if r.Manual {
			continue
		}
		attachOrder(r, o)
		email := sig.EmailID
		switch sig.Kind {
		case mailport.RefundIssued:
			if r.RefundEmailID == nil {
				r.RefundEmailID = &email
			}
			if r.RefundAnnouncedOn == nil || day.Before(*r.RefundAnnouncedOn) {
				r.RefundAnnouncedOn = &day
			}
			if sig.Amount != nil && sig.Amount.IsPositive() {
				a := *sig.Amount
				r.ExpectedAmount = &a // what the shop says it refunded beats an estimate
			}
		default:
			if r.StartEmailID == nil {
				r.StartEmailID = &email
			}
			if day.Before(r.StartedOn) {
				r.StartedOn = day
			}
			if sig.Amount != nil && sig.Amount.IsPositive() && r.RefundEmailID == nil {
				a := *sig.Amount
				r.ExpectedAmount = &a
			}
		}
		if r.Merchant == "" {
			r.Merchant = sig.Merchant
		}
		if r.Item == "" {
			r.Item = sig.Item
		}
		if r.OrderRef == "" && len(sig.OrderRef) <= 64 {
			r.OrderRef = sig.OrderRef
		}
	}

	// Refunds: finance's refund link of the order's mail first, else the credit pickRefund finds.
	// Earlier returns choose first; credits the owner linked by hand are taken.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].StartedOn.Before(rows[j].StartedOn) })
	creditByID := map[uuid.UUID]finport.Booking{}
	for _, b := range credits {
		creditByID[b.ID] = b
	}
	used := map[uuid.UUID]bool{}
	var links []refundLink
	// keep are returns whose refund link stays as it is although its credit is not among the credits
	// read (older than returnHistory, or the owner's own pick).
	var keep []uuid.UUID
	for _, r := range rows {
		if r.Manual && r.RefundTxID != nil {
			used[*r.RefundTxID] = true
			if _, ok := creditByID[*r.RefundTxID]; ok {
				links = append(links, refundLink{returnID: r.ID, txID: *r.RefundTxID, confidence: 1, manual: true})
			} else {
				keep = append(keep, r.ID)
			}
		}
	}
	creditsFrom := today.Add(-returnHistory).AddDate(0, 0, 7) // a margin over the bookings' Since
	var extractionIDs []uuid.UUID
	for _, o := range infos {
		extractionIDs = append(extractionIDs, o.ExtractionIDs...)
	}
	finLinks, err := financeRefundLinks(ctx, tx, extractionIDs)
	if err != nil {
		return nil, nil, err
	}
	type autoPick struct {
		r          *storedReturn
		txID       uuid.UUID
		confidence float64
	}
	var picks []autoPick // linked after the save (a new return gets its id there)
	for _, r := range rows {
		if r.Manual {
			continue
		}
		if r.Status == ReturnRefunded && r.RefundTxID != nil && r.RefundedOn != nil && r.RefundedOn.Before(creditsFrom) {
			if _, ok := creditByID[*r.RefundTxID]; !ok {
				// Settled long ago: its credit is older than the bookings read; it stays refunded.
				used[*r.RefundTxID] = true
				keep = append(keep, r.ID)
				continue
			}
		}
		var o *orderInfo
		if r.OrderID != nil {
			o = byID[*r.OrderID]
		}
		if r.ExpectedAmount == nil {
			r.ExpectedAmount = expectedRefund(nil, r.Item, o)
		}
		var pick *refundPick
		if o != nil {
		found:
			for _, x := range o.ExtractionIDs {
				for _, txID := range finLinks[x] {
					if b, ok := creditByID[txID]; ok && !used[txID] && !region.Day(b.BookingDate).Before(r.StartedOn.AddDate(0, 0, -3)) {
						pick = &refundPick{booking: b, confidence: 0.9}
						break found
					}
				}
			}
		}
		if pick == nil {
			if p, ok := pickRefund(r.Return, o, credits, used); ok {
				pick = &p
			}
		}
		if pick != nil {
			b := pick.booking
			used[b.ID] = true
			id, amount, day := b.ID, b.Amount, region.Day(b.BookingDate)
			r.RefundTxID, r.RefundAmount, r.RefundedOn, r.Status = &id, &amount, &day, ReturnRefunded
			picks = append(picks, autoPick{r: r, txID: b.ID, confidence: pick.confidence})
			continue
		}
		r.RefundTxID, r.RefundAmount, r.RefundedOn = nil, nil, nil
		r.Status = ReturnAwaiting
		if r.RefundAnnouncedOn != nil {
			r.Status = ReturnAnnounced
			if refundWindowOver(r.Return, today) {
				// The shop said it refunded and no credit can match any more (it went to a card or
				// account that is not connected): the shop's word settles it.
				d := region.Day(*r.RefundAnnouncedOn)
				r.Status, r.RefundedOn = ReturnRefunded, &d
			}
		}
	}
	var received []storedReturn
	for _, r := range rows {
		if before[r.key] != r.signature() || r.ID == uuid.Nil {
			if err := saveReturn(ctx, tx, sc, r); err != nil {
				return nil, nil, err
			}
			if err := s.publishReturn(ctx, tx, sc, r.ID, KindReturnUpdated, "ingest"); err != nil {
				return nil, nil, err
			}
			if r.Status == ReturnRefunded && r.RefundTxID != nil && (wasOpen[r.key] || before[r.key] == "") {
				received = append(received, *r)
				if err := s.publishReturn(ctx, tx, sc, r.ID, KindRefundReceived, "ingest"); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	for _, p := range picks {
		links = append(links, refundLink{returnID: p.r.ID, txID: p.txID, confidence: p.confidence})
	}
	if err := syncRefundLinks(ctx, tx, sc, links, keep); err != nil {
		return nil, nil, err
	}
	return rows, received, nil
}

func (s *Service) publishReturn(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, kind, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectReturn, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: origin})
}

// refundTaskKey is the dedupe key of a return's «возврат денег не пришёл» episode.
func refundTaskKey(id uuid.UUID, seq int) string {
	return fmt.Sprintf("shipments.refund_missing:%s:%d", id, seq)
}

// overdue reports whether a return should have its to-do open on day today. The horizon only
// keeps old returns (the first backfill) from opening a to-do; one already open stays open until
// the money comes or the owner decides.
func (s *Service) overdue(r Return, today time.Time) bool {
	if r.Manual || r.Status != ReturnAwaiting || carrierOnly(r) {
		return false
	}
	started := region.Day(r.StartedOn)
	if today.Before(started.AddDate(0, 0, s.purchases.RefundAlertDays)) {
		return false
	}
	return r.TaskOpen || !started.Before(today.AddDate(0, 0, -alertHorizonDays))
}

// carrierOnly: a return known only from a parcel's «returned» status — sent back to the sender
// (not collected, refused), no order, shop, article or amount. Nothing to claim a refund for, so
// no «возврат денег не пришёл» to-do (an open one closes on the next sync).
func carrierOnly(r Return) bool {
	return r.OrderID == nil && r.ShipmentID != nil && strings.TrimSpace(r.Merchant) == "" && r.Item == "" && r.ExpectedAmount == nil
}

// stale reports an open return older than the alert horizon with no to-do (found by the first
// backfill, its money most likely went to an account that is not connected): it stays in the
// full list but leaves the current one and the overview's count.
func stale(r Return, today time.Time) bool {
	horizon := today.AddDate(0, 0, -alertHorizonDays)
	return r.Status.Open() && !r.TaskOpen && region.Day(r.StartedOn).Before(horizon) &&
		(r.RefundAnnouncedOn == nil || region.Day(*r.RefundAnnouncedOn).Before(horizon))
}

// refundWindowOver: the last day a credit may refund the return (pickRefund) is past.
func refundWindowOver(r Return, today time.Time) bool {
	anchor := region.Day(r.StartedOn)
	if r.RefundAnnouncedOn != nil && r.RefundAnnouncedOn.After(anchor) {
		anchor = region.Day(*r.RefundAnnouncedOn)
	}
	return today.After(anchor.AddDate(0, 0, refundWindowDays))
}

// nearbyReturn is the caller's open, automatic return of the merchant started within 30 days of
// day (a second mail about a return that names no order or article).
func nearbyReturn(rows []*storedReturn, merchant string, day time.Time) *storedReturn {
	words := merchantWords(merchant)
	for _, r := range rows {
		if r.Manual || !r.Status.Open() || !sharesWord(words, merchantWords(r.Merchant)) {
			continue
		}
		if d := region.Day(r.StartedOn).Sub(day); d <= 30*24*time.Hour && d >= -30*24*time.Hour {
			return r
		}
	}
	return nil
}

// returnTasks opens the to-do of every return that waits too long and closes the ones whose
// reason went away (refund mail or credit, the owner's decision). It counts the open ones.
func (s *Service) returnTasks(ctx context.Context, sc scope.Scope, rows []*storedReturn, today time.Time, locale string) (int, error) {
	n := 0
	for _, r := range rows {
		want := s.overdue(r.Return, today)
		if want {
			n++
		}
		if want == r.TaskOpen || s.purchases.Tasks == nil {
			continue
		}
		seq := r.TaskSeq
		if want {
			seq++
			title, notes := refundTaskText(r.Return, today, locale)
			due := today
			if _, _, err := s.purchases.Tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
				SourceKind: SubjectReturn, SourceID: r.ID, DedupeKey: refundTaskKey(r.ID, seq), Visibility: scope.Private}); err != nil {
				return n, err
			}
		} else if err := s.closeRefundTask(ctx, sc, r.ID, seq); err != nil {
			return n, err
		}
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			if err := setReturnTask(ctx, tx, r.ID, seq, want); err != nil {
				return err
			}
			if want {
				return s.publishReturn(ctx, tx, sc, r.ID, KindRefundOverdue, "system")
			}
			return nil
		})
		if err != nil {
			return n, err
		}
		r.TaskSeq, r.TaskOpen = seq, want
	}
	return n, nil
}

func (s *Service) closeRefundTask(ctx context.Context, sc scope.Scope, id uuid.UUID, seq int) error {
	closer, ok := s.purchases.Tasks.(tasksport.Closer)
	if !ok || seq == 0 {
		return nil
	}
	_, err := closer.CloseTask(ctx, sc, refundTaskKey(id, seq))
	return err
}

// refundTaskText is the to-do in the owner's locale (§9.8).
func refundTaskText(r Return, today time.Time, locale string) (string, string) {
	days := r.Waiting(today)
	what := r.Merchant
	if what == "" {
		what = "?"
	}
	amount := ""
	if r.ExpectedAmount != nil {
		amount = money(*r.ExpectedAmount, r.Currency, locale)
	}
	if locale != "ru" {
		title := "Refund has not arrived: " + what
		if r.OrderRef != "" {
			title += ", order " + r.OrderRef
		}
		notes := fmt.Sprintf("The return started on %s, %d days ago", r.StartedOn.Format("2 Jan 2006"), days)
		if r.Item != "" {
			notes += " (" + r.Item + ")"
		}
		notes += ". Neither a refund mail nor a credit on your accounts was found"
		if amount != "" {
			notes += "; expected " + amount
		}
		return truncateRunes(title, 200), notes + ". Check the return with the shop, or open a PayPal/card dispute."
	}
	title := "Возврат денег не пришёл: " + what
	if r.OrderRef != "" {
		title += ", заказ " + r.OrderRef
	}
	notes := fmt.Sprintf("Возврат начат %s, прошло %d дн.", r.StartedOn.Format("02.01.2006"), days)
	if r.Item != "" {
		notes += " Товар: " + r.Item + "."
	}
	notes += " Ни письма о возврате денег, ни поступления на ваших счетах не найдено"
	if amount != "" {
		notes += "; ожидается " + amount
	}
	return truncateRunes(title, 200), notes + ". Проверьте статус возврата у продавца или откройте спор в PayPal/по карте."
}

// money formats an amount for the to-do text («12,99 €» / «€12.99»).
func money(d decimal.Decimal, currency, locale string) string {
	if currency == "" {
		currency = "EUR"
	}
	sym := currency
	if currency == "EUR" {
		sym = "€"
	}
	if locale != "ru" {
		return sym + d.StringFixed(2)
	}
	return strings.Replace(d.StringFixed(2), ".", ",", 1) + " " + sym
}

// QueuePurchaseSync enqueues the caller's sync («check now»).
func (s *Service) QueuePurchaseSync(ctx context.Context, sc scope.Scope) error {
	if !s.PurchasesBound() {
		return ErrPurchasesOff
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return queuePurchaseSync(ctx, s.jobs, tx, sc, nil)
	})
}

// PurchaseFilter selects the «Гарантии» list.
type PurchaseFilter string

const (
	// PurchasesActive: goods whose Gewährleistung or Garantie still runs (default).
	PurchasesActive PurchaseFilter = "active"
	// PurchasesAll: every goods order, expired ones too.
	PurchasesAll PurchaseFilter = "all"
	// PurchasesHidden: orders marked «not a warranty item» and orders of services, travel or food.
	PurchasesHidden PurchaseFilter = "hidden"
)

// ListPurchases returns the caller's visible orders with their warranty dates, newest first.
func (s *Service) ListPurchases(ctx context.Context, sc scope.Scope, f PurchaseFilter) ([]Purchase, error) {
	switch f {
	case "":
		f = PurchasesActive
	case PurchasesActive, PurchasesAll, PurchasesHidden:
	default:
		return nil, fmt.Errorf("%w: filter", ErrInvalid)
	}
	_, rules := region.Resolve(ctx, s.regions, sc)
	terms := s.saleTerms(ctx, sc)
	var rows []purchaseRow
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		rows, err = listPurchases(ctx, tx, s.loc().String())
		return err
	})
	if err != nil {
		return nil, err
	}
	today := s.today()
	out := make([]Purchase, 0, len(rows))
	for _, r := range rows {
		p := s.finishPurchase(rules, terms, r, sc)
		goods := !p.Hidden && (p.ShipmentCount > 0 || GoodsLikely(p.Merchant, p.Shop))
		switch f {
		case PurchasesHidden:
			if goods {
				continue
			}
		case PurchasesAll:
			if !goods {
				continue
			}
		default:
			if !goods || p.Warranty == nil || !p.stillCovered(today) {
				continue
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// stillCovered: the Gewährleistung or the Garantie runs on day today.
func (p Purchase) stillCovered(today time.Time) bool {
	if p.Warranty == nil {
		return false
	}
	if !p.Warranty.WarrantyUntil.Before(today) {
		return true
	}
	return p.Warranty.GarantieUntil != nil && !p.Warranty.GarantieUntil.Before(today)
}

// finishPurchase derives the delivery day and the warranty dates (by the household's deadline
// rules), and hides the owner-only fields (the order mail, the invoice, the return) from the spouse.
func (s *Service) finishPurchase(rules region.DeadlineRules, terms contractlaw.SaleTerms, r purchaseRow, sc scope.Scope) Purchase {
	p := r.Purchase
	if p.OrderedOn == nil {
		d := r.createdOn
		p.OrderedOn = &d
	}
	switch {
	case r.manualDelivery != nil:
		d := region.Day(*r.manualDelivery)
		p.DeliveredOn, p.Delivery = &d, DeliveryManual
	case r.firstDelivery != nil:
		d := dayIn(*r.firstDelivery, s.loc())
		p.DeliveredOn, p.Delivery = &d, DeliveryShipment
	case p.OrderedOn != nil:
		d := region.Day(*p.OrderedOn)
		p.DeliveredOn, p.Delivery = &d, DeliveryEstimated
	default:
		p.Delivery = DeliveryUnknown
	}
	if p.DeliveredOn != nil {
		w := WarrantyFrom(rules, terms, *p.DeliveredOn, p.GarantieMonths)
		p.Warranty = &w
	}
	if p.OwnerID != sc.UserID {
		p.ExtractionID, p.DocumentID, p.ReturnID, p.ReturnStatus = nil, nil, nil, ""
	}
	return p
}

// PurchasePatch changes the owner's warranty settings of an order; nil fields stay.
type PurchasePatch struct {
	Hidden *bool
	// GarantieMonths: 0 removes the Garantie, 1…240 sets it by hand.
	GarantieMonths *int
	DeliveredOn    *time.Time
	// ClearDelivered drops the hand-set delivery day.
	ClearDelivered bool
}

// UpdatePurchase applies p (owner only: the spouse gets ErrForbidden for a shared order).
func (s *Service) UpdatePurchase(ctx context.Context, sc scope.Scope, id uuid.UUID, p PurchasePatch) (Purchase, error) {
	if p.GarantieMonths != nil && (*p.GarantieMonths < 0 || *p.GarantieMonths > 240) {
		return Purchase{}, fmt.Errorf("%w: garantie_months", ErrInvalid)
	}
	if p.DeliveredOn != nil {
		d := region.Day(*p.DeliveredOn)
		if d.Year() < 2000 || d.After(s.today().AddDate(0, 0, 1)) {
			return Purchase{}, fmt.Errorf("%w: delivered_on", ErrInvalid)
		}
		p.DeliveredOn = &d
	}
	var vis scope.Visibility
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		owner, err := getOrderOwner(ctx, tx, id)
		if err != nil {
			return err
		}
		if owner != sc.UserID {
			return ErrForbidden
		}
		if p.Hidden != nil {
			if _, err := tx.Exec(ctx, `UPDATE orders SET warranty_hidden = $2 WHERE id = $1`, id, *p.Hidden); err != nil {
				return err
			}
		}
		if p.GarantieMonths != nil {
			var months, source any
			if *p.GarantieMonths > 0 {
				months, source = *p.GarantieMonths, "manual"
			}
			if _, err := tx.Exec(ctx, `UPDATE orders SET garantie_months = $2, garantie_source = $3 WHERE id = $1`,
				id, months, source); err != nil {
				return err
			}
		}
		if p.DeliveredOn != nil || p.ClearDelivered {
			if _, err := tx.Exec(ctx, `UPDATE orders SET delivered_on_manual = $2 WHERE id = $1`, id, p.DeliveredOn); err != nil {
				return err
			}
		}
		var v string
		if err := tx.QueryRow(ctx, `SELECT visibility FROM orders WHERE id = $1`, id).Scan(&v); err != nil {
			return err
		}
		vis = scope.Visibility(v)
		return s.publisher.Publish(ctx, tx, events.Event{Kind: KindPurchaseUpdated, SubjectKind: "order", SubjectID: id,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "user"})
	})
	if err != nil {
		return Purchase{}, err
	}
	list, err := s.ListPurchases(ctx, sc, PurchasesAll)
	if err != nil {
		return Purchase{}, err
	}
	for _, x := range list {
		if x.ID == id {
			return x, nil
		}
	}
	hidden, err := s.ListPurchases(ctx, sc, PurchasesHidden)
	if err != nil {
		return Purchase{}, err
	}
	for _, x := range hidden {
		if x.ID == id {
			return x, nil
		}
	}
	return Purchase{}, ErrNotFound
}

// ReturnFilter selects the returns list.
type ReturnFilter string

const (
	// ReturnsCurrent: open ones and those decided in the last 60 days (default).
	ReturnsCurrent ReturnFilter = "current"
	ReturnsAll     ReturnFilter = "all"
)

// ListReturns returns the caller's returns, open first then newest.
func (s *Service) ListReturns(ctx context.Context, sc scope.Scope, f ReturnFilter) ([]Return, error) {
	if f == "" {
		f = ReturnsCurrent
	}
	if f != ReturnsCurrent && f != ReturnsAll {
		return nil, fmt.Errorf("%w: filter", ErrInvalid)
	}
	var stored []storedReturn
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		stored, err = loadReturns(ctx, tx, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	today := s.today()
	cut := today.AddDate(0, 0, -60)
	out := make([]Return, 0, len(stored))
	for _, r := range stored {
		if f == ReturnsCurrent && stale(r.Return, today) {
			continue
		}
		if f == ReturnsCurrent && !r.Status.Open() {
			decided := r.RefundedOn
			if decided == nil {
				t := region.Day(r.CreatedAt)
				decided = &t
			}
			if decided.Before(cut) {
				continue
			}
		}
		out = append(out, r.Return)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Status.Open() != out[j].Status.Open() {
			return out[i].Status.Open()
		}
		return out[i].StartedOn.After(out[j].StartedOn)
	})
	return out, nil
}

// StartReturn records that the owner sent (part of) an order back.
func (s *Service) StartReturn(ctx context.Context, sc scope.Scope, orderID uuid.UUID, item string, amount *decimal.Decimal) (Return, error) {
	if amount != nil && !amount.IsPositive() {
		return Return{}, fmt.Errorf("%w: amount", ErrInvalid)
	}
	var out storedReturn
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		owner, err := getOrderOwner(ctx, tx, orderID)
		if err != nil {
			return err
		}
		if owner != sc.UserID {
			return ErrForbidden
		}
		infos, err := loadOrderInfos(ctx, tx)
		if err != nil {
			return err
		}
		var o *orderInfo
		for _, x := range infos {
			if x.ID == orderID {
				o = x
			}
		}
		key := "order:" + orderID.String()
		r, err := s.returnByKey(ctx, tx, key)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if errors.Is(err, ErrNotFound) {
			r = storedReturn{key: key, Return: Return{StartedOn: s.today(), Source: "manual", Currency: "EUR"}}
		}
		r.Status, r.Manual = ReturnAwaiting, false
		r.RefundTxID, r.RefundAmount, r.RefundedOn = nil, nil, nil
		id := orderID
		r.OrderID = &id
		if o != nil {
			r.Merchant, r.OrderRef = o.Merchant, o.Ref
			if r.Merchant == "" {
				r.Merchant = ShopDisplayName(o.Shop)
			}
		}
		if item = strings.TrimSpace(item); item != "" {
			r.Item = truncateRunes(item, 300)
		}
		r.ExpectedAmount = expectedRefund(amount, r.Item, o)
		if err := saveReturn(ctx, tx, sc, &r); err != nil {
			return err
		}
		out = r
		if err := s.queueSyncTx(ctx, tx, sc); err != nil {
			return err
		}
		return s.publishReturn(ctx, tx, sc, r.ID, KindReturnUpdated, "user")
	})
	return out.Return, err
}

func (s *Service) returnByKey(ctx context.Context, tx pgx.Tx, key string) (storedReturn, error) {
	return scanReturn(tx.QueryRow(ctx, `SELECT `+returnColumns+` FROM purchase_returns WHERE owner_id = lh_user_id() AND key = $1`, key))
}

func (s *Service) queueSyncTx(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if !s.PurchasesBound() {
		return nil
	}
	return queuePurchaseSync(ctx, s.jobs, tx, sc, nil)
}

// ReturnAction is the owner's decision on a return.
type ReturnAction string

const (
	// ActionDismiss: nothing to expect (exchanged, kept, voucher).
	ActionDismiss ReturnAction = "dismiss"
	// ActionRefunded: the money came (on a credit the owner picks, or outside the connected accounts).
	ActionRefunded ReturnAction = "refunded"
	// ActionReopen: back to automatic (the next run decides again).
	ActionReopen ReturnAction = "reopen"
)

// DecideReturn applies the owner's decision. A credit given with ActionRefunded must be a credit
// the caller can see.
func (s *Service) DecideReturn(ctx context.Context, sc scope.Scope, id uuid.UUID, a ReturnAction, txID *uuid.UUID) (Return, error) {
	if a != ActionDismiss && a != ActionRefunded && a != ActionReopen {
		return Return{}, fmt.Errorf("%w: action", ErrInvalid)
	}
	var credit *finport.Booking
	if a == ActionRefunded && txID != nil {
		if s.purchases.Bookings == nil {
			return Return{}, ErrNotCredit
		}
		all, err := s.purchases.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: s.today().Add(-returnHistory)})
		if err != nil {
			return Return{}, err
		}
		for i := range all {
			if all[i].ID == *txID && all[i].Amount.IsPositive() {
				credit = &all[i]
			}
		}
		if credit == nil {
			return Return{}, ErrNotCredit
		}
	}
	var out storedReturn
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getReturn(ctx, tx, id, true)
		if err != nil {
			return err
		}
		today := s.today()
		switch a {
		case ActionDismiss:
			r.Status, r.Manual = ReturnDismissed, true
			r.RefundTxID, r.RefundAmount, r.RefundedOn = nil, nil, nil
		case ActionRefunded:
			r.Status, r.Manual = ReturnRefunded, true
			r.RefundTxID, r.RefundAmount, r.RefundedOn = nil, nil, &today
			if credit != nil {
				cid, amount, day := credit.ID, credit.Amount, region.Day(credit.BookingDate)
				r.RefundTxID, r.RefundAmount, r.RefundedOn = &cid, &amount, &day
			}
		case ActionReopen:
			r.Manual = false
			r.Status = ReturnAwaiting
			r.RefundTxID, r.RefundAmount, r.RefundedOn = nil, nil, nil
		}
		if err := saveReturn(ctx, tx, sc, &r); err != nil {
			return err
		}
		// The links of a decided return follow at once; the next run rewrites the rest.
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $1 AND from_id = $2
			AND role = $3`, SubjectReturn, r.ID, linkRoleRefund); err != nil {
			return err
		}
		if r.RefundTxID != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
					to_id, role, confidence, manual) VALUES ($1, $2, 'private', $3, $4, 'transaction', $5, $6, 1, true)`,
				sc.UserID, sc.HouseholdID, SubjectReturn, r.ID, *r.RefundTxID, linkRoleRefund); err != nil {
				return err
			}
		}
		out = r
		if a == ActionReopen {
			if err := s.queueSyncTx(ctx, tx, sc); err != nil {
				return err
			}
		}
		return s.publishReturn(ctx, tx, sc, r.ID, KindReturnUpdated, "user")
	})
	if err != nil {
		return Return{}, err
	}
	if a != ActionReopen && out.TaskOpen && s.purchases.Tasks != nil {
		if err := s.closeRefundTask(ctx, sc, out.ID, out.TaskSeq); err != nil {
			return out.Return, err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return setReturnTask(ctx, tx, out.ID, out.TaskSeq, false) }); err != nil {
			return out.Return, err
		}
		out.TaskOpen = false
	}
	return out.Return, nil
}

// RefundCandidates lists the credits the owner may link to a return by hand: credits visible to
// the caller from 3 days before the return to 60 days after it, nearest amount first.
func (s *Service) RefundCandidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]finport.Booking, error) {
	var r storedReturn
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		r, err = getReturn(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	if s.purchases.Bookings == nil {
		return []finport.Booking{}, nil
	}
	from := region.Day(r.StartedOn).AddDate(0, 0, -3)
	to := region.Day(r.StartedOn).AddDate(0, 0, 60)
	all, err := s.purchases.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: from})
	if err != nil {
		return nil, err
	}
	out := []finport.Booking{}
	for _, b := range all {
		d := region.Day(b.BookingDate)
		if b.Amount.IsPositive() && !b.IsTransfer && !d.After(to) {
			out = append(out, b)
		}
	}
	dist := func(b finport.Booking) decimal.Decimal {
		if r.ExpectedAmount == nil {
			return decimal.Zero
		}
		return b.Amount.Sub(*r.ExpectedAmount).Abs()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := dist(out[i]).Cmp(dist(out[j])); c != 0 {
			return c < 0
		}
		return out[i].BookingDate.Before(out[j].BookingDate)
	})
	return out[:min(len(out), 30)], nil
}

// EndingSoon is a warranty date within the next weeks.
type EndingSoon struct {
	PurchaseID uuid.UUID
	Title      string
	Shop       string
	// Kind: withdrawal, presumption, warranty or garantie.
	Kind string
	Date time.Time
}

// PurchaseSummary is the overview card: returns waiting for money and warranty dates ending soon.
type PurchaseSummary struct {
	Awaiting  int
	Announced int
	Overdue   int
	Expected  decimal.Decimal
	Returns   []Return
	Ending    []EndingSoon
	Covered   int
}

// summaryHorizonDays is how far ahead the overview looks for ending dates.
const summaryHorizonDays = 30

// Summary returns the overview card's data.
func (s *Service) Summary(ctx context.Context, sc scope.Scope) (PurchaseSummary, error) {
	out := PurchaseSummary{Returns: []Return{}, Ending: []EndingSoon{}}
	returns, err := s.ListReturns(ctx, sc, ReturnsCurrent)
	if err != nil {
		return out, err
	}
	today := s.today()
	for _, r := range returns {
		if !r.Status.Open() {
			continue
		}
		if r.Status == ReturnAwaiting {
			out.Awaiting++
		} else {
			out.Announced++
		}
		if s.overdue(r, today) {
			out.Overdue++
		}
		if r.ExpectedAmount != nil && (r.Currency == "" || r.Currency == "EUR") {
			out.Expected = out.Expected.Add(*r.ExpectedAmount) // in EUR only: no sum across currencies
		}
		out.Returns = append(out.Returns, r)
	}
	purchases, err := s.ListPurchases(ctx, sc, PurchasesActive)
	if err != nil {
		return out, err
	}
	out.Covered = len(purchases)
	horizon := today.AddDate(0, 0, summaryHorizonDays)
	for _, p := range purchases {
		w := p.Warranty
		add := func(kind string, d *time.Time) {
			if d != nil && !d.Before(today) && !d.After(horizon) {
				out.Ending = append(out.Ending, EndingSoon{PurchaseID: p.ID, Title: p.Title(), Shop: p.ShopName(), Kind: kind, Date: *d})
			}
		}
		if p.Delivery != DeliveryEstimated {
			add("withdrawal", &w.WithdrawalUntil)
		}
		add("presumption", &w.PresumptionUntil)
		add("warranty", &w.WarrantyUntil)
		add("garantie", w.GarantieUntil)
	}
	sort.SliceStable(out.Ending, func(i, j int) bool { return out.Ending[i].Date.Before(out.Ending[j].Date) })
	return out, nil
}

var _ port.Refunds = (*Service)(nil)

// Refunds implements port.Refunds: the caller's refunded returns since since (tax reads them to
// leave refunded purchases out; ids only cross).
func (s *Service) Refunds(ctx context.Context, sc scope.Scope, since time.Time) ([]port.Refund, error) {
	out := []port.Refund{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id, o.extraction_id, r.merchant, r.order_ref, r.item, r.refund_tx_id,
				COALESCE(r.refund_amount, r.expected_amount)::text, r.refunded_on
			FROM purchase_returns r LEFT JOIN orders o ON o.id = r.order_id
			WHERE r.owner_id = lh_user_id() AND r.status = 'refunded' AND r.refunded_on >= $1
			ORDER BY r.refunded_on, r.id`, since)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x port.Refund
			var amount *string
			if err := rows.Scan(&x.ReturnID, &x.OrderExtractionID, &x.Merchant, &x.OrderRef, &x.Item, &x.TransactionID,
				&amount, &x.RefundedOn); err != nil {
				return err
			}
			if amount != nil {
				x.Amount = *amount
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}
