package shipments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// shipments_plan_change (AGENT-FIRST §3.2, Этап 4): what a person settles about a parcel, as a plan
// they apply — it arrived though the carrier did not say so, it went back to the sender, or it
// belongs to an order of «Гарантии». Only the owner may, as on the page. The change keeps the
// parcel's tracking fields and order before and after; the revert sets them back while the parcel
// is still as the plan left it. A plan never carries a tracking number (they go to their own
// carrier only): the preview names a parcel by its id and carrier, the person's card by its record.

// ActionChange is the kind of the parcel change.
const ActionChange = "shipments.change"

// ToolPlanChange plans it.
const ToolPlanChange = "shipments_plan_change"

const maxPlanShipments = 20

// Parcel operations.
const (
	OpReceived = "received"
	OpReturned = "returned"
	OpLink     = "link"
)

// ChangeItem is one parcel of the plan. On is the day it arrived (received); OrderID the order it
// belongs to (link), resolved from the agent's order number when the plan was made.
type ChangeItem struct {
	ID      uuid.UUID  `json:"id"`
	Op      string     `json:"op"`
	On      string     `json:"on,omitempty"`
	OrderID *uuid.UUID `json:"order_id,omitempty"`
}

// ChangeParams are the action's parameters.
type ChangeParams struct {
	Changes []ChangeItem `json:"changes"`
}

// ParcelChange is what happened to one parcel, in display values: the status, the day it arrived
// and the order («Shop 123-456»).
type ParcelChange struct {
	ID                uuid.UUID `json:"id"`
	Carrier           string    `json:"carrier"`
	Visibility        string    `json:"visibility"`
	Op                string    `json:"op"`
	Outcome           string    `json:"outcome"` // changed, unchanged
	BeforeStatus      string    `json:"before_status"`
	AfterStatus       string    `json:"after_status"`
	BeforeDeliveredOn string    `json:"before_delivered_on"`
	AfterDeliveredOn  string    `json:"after_delivered_on"`
	BeforeOrder       string    `json:"before_order"`
	AfterOrder        string    `json:"after_order"`
}

// parcelUndo is what a changed parcel's revert needs beyond its change: the stored fields from
// before and after, kept beside the changes because the plan's digest is the changes alone.
type parcelUndo struct {
	ID     uuid.UUID     `json:"id"`
	Before parcelTracked `json:"before"`
	After  parcelTracked `json:"after"`
}

// parcelTracked are the parcel's columns a change may write.
type parcelTracked struct {
	Status       string     `json:"status"`
	StatusText   string     `json:"status_text"`
	PickupPoint  string     `json:"pickup_point,omitempty"`
	NextCheckAt  *time.Time `json:"next_check_at,omitempty"`
	DeliveredAt  *time.Time `json:"delivered_at,omitempty"`
	ClosedReason string     `json:"closed_reason,omitempty"`
	OrderID      *uuid.UUID `json:"order_id,omitempty"`
}

func trackedOf(sh Shipment) parcelTracked {
	t := parcelTracked{Status: string(sh.Status), StatusText: sh.StatusText, PickupPoint: sh.PickupPoint,
		NextCheckAt: sh.NextCheckAt, DeliveredAt: sh.DeliveredAt, ClosedReason: string(sh.ClosedReason)}
	if sh.Order != nil {
		id := sh.Order.ID
		t.OrderID = &id
	}
	return t
}

// ChangeResult is the action's result.
type ChangeResult struct {
	Changes []ParcelChange `json:"changes"`
	Undo    []parcelUndo   `json:"undo,omitempty"`
}

// ChangeAction settles parcels in the proposal owner's scope with the page's check: the owner's
// own parcels only (the spouse sees a shared one but does not change it).
type ChangeAction struct{ svc *Service }

var (
	_ actions.Action        = ChangeAction{}
	_ actions.DryRunner     = ChangeAction{}
	_ actions.MCPApplicable = ChangeAction{}
	_ actions.EmptyRefuser  = ChangeAction{}
	_ actions.DiffSpecer    = ChangeAction{}
	_ actions.RiskClasser   = ChangeAction{}
)

// Kind implements actions.Action.
func (ChangeAction) Kind() string { return ActionChange }

// DryRunSafe implements actions.DryRunner: database rows and events only (no carrier is asked).
func (ChangeAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ChangeAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: parcels already as planned are refused, not a card.
func (ChangeAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own parcel; the server raises it for
// a shared one and for many (shipments_plan_change's option says the same).
func (ChangeAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer: the rows are parcels (their resolver says who sees them).
func (ChangeAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectKind, Table: "shipments"}
}

// ParamsSchema implements actions.Action.
func (ChangeAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["changes"],"additionalProperties":false,
		"properties":{"changes":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"required":["id","op"],"additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},
		"op":{"type":"string","enum":["received","returned","link"]},
		"on":{"type":"string","pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
		"order_id":{"type":"string","format":"uuid"}}}}}}`, maxPlanShipments))
}

func (p ChangeParams) check(today time.Time) error {
	if len(p.Changes) == 0 || len(p.Changes) > maxPlanShipments {
		return fmt.Errorf("%w: 1..%d parcels", ErrInvalid, maxPlanShipments)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range p.Changes {
		if it.ID == uuid.Nil || seen[it.ID] {
			return fmt.Errorf("%w: one change per parcel", ErrInvalid)
		}
		seen[it.ID] = true
		switch it.Op {
		case OpReceived:
			d, err := time.Parse(time.DateOnly, it.On)
			if err != nil || d.After(today) || d.Year() < 2000 {
				return fmt.Errorf("%w: received needs the day it arrived, not after today", ErrInvalid)
			}
		case OpReturned:
		case OpLink:
			if it.OrderID == nil || *it.OrderID == uuid.Nil {
				return fmt.Errorf("%w: link needs the order", ErrInvalid)
			}
		default:
			return fmt.Errorf("%w: op", ErrInvalid)
		}
	}
	return nil
}

// orderName is an order as the preview shows it («Amazon 302-1234567-1234567»).
func orderName(o *Order) string {
	if o == nil {
		return ""
	}
	return strings.TrimSpace(ShopDisplayName(o.Shop) + " " + o.OrderRef)
}

// ownOrder is one of the caller's own orders that a parcel of visibility vis may point at.
func ownOrder(ctx context.Context, tx pgx.Tx, id uuid.UUID, vis scope.Visibility) (Order, error) {
	var o Order
	var ov string
	err := tx.QueryRow(ctx, `SELECT id, shop, order_ref, visibility FROM orders WHERE id = $1 AND owner_id = lh_user_id()`, id).
		Scan(&o.ID, &o.Shop, &o.OrderRef, &ov)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrNotFound
	}
	if err != nil {
		return o, err
	}
	return o, linkable(scope.Visibility(ov), vis)
}

// linkable: an order has the same visibility as the parcel that points at it (the schema's rule,
// kept by SetVisibility). A private order on a shared parcel would show the spouse its shop and
// number in the plan's diff and on the parcel, so the link is refused until both match.
func linkable(order, parcel scope.Visibility) error {
	if order == parcel {
		return nil
	}
	if parcel == scope.Household {
		return fmt.Errorf("%w: the order is private and the parcel is shared: make the parcel private first", ErrInvalid)
	}
	return fmt.Errorf("%w: the order is shared and the parcel is private: share the parcel first", ErrInvalid)
}

// findOrder is the caller's own order with the shop's order number (and the shop, when given)
// that a parcel of visibility vis may point at.
func findOrder(ctx context.Context, tx pgx.Tx, ref, shop string, vis scope.Visibility) (Order, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Order{}, fmt.Errorf("%w: link needs the order number", ErrInvalid)
	}
	type found struct {
		Order
		vis scope.Visibility
	}
	rows, err := tx.Query(ctx, `SELECT id, shop, order_ref, visibility FROM orders WHERE owner_id = lh_user_id() AND order_ref = $1
		ORDER BY created_at, id`, ref)
	if err != nil {
		return Order{}, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (found, error) {
		var o found
		var v string
		err := r.Scan(&o.ID, &o.Shop, &o.OrderRef, &v)
		o.vis = scope.Visibility(v)
		return o, err
	})
	if err != nil {
		return Order{}, err
	}
	var hits []found
	key := normalizeShop(shop)
	for _, o := range all {
		if shop == "" || o.Shop == key || strings.EqualFold(ShopDisplayName(o.Shop), strings.TrimSpace(shop)) {
			hits = append(hits, o)
		}
	}
	switch len(hits) {
	case 0:
		return Order{}, fmt.Errorf("%w: no order of yours has this number", ErrNotFound)
	case 1:
		return hits[0].Order, linkable(hits[0].vis, vis)
	}
	return Order{}, fmt.Errorf("%w: two of your orders have this number: name the shop", ErrInvalid)
}

// receivedAt is the noon of the day it arrived, in the household's zone (its calendar day is the
// day whatever the zone the delivery day is read in).
func (s *Service) receivedAt(day string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: on", ErrInvalid)
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, s.loc()), nil
}

func localDay(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return t.In(loc).Format(time.DateOnly)
}

// writeTracked stores a parcel's tracked columns.
func writeTracked(ctx context.Context, tx pgx.Tx, id uuid.UUID, t parcelTracked) error {
	var pickup, closed any
	if t.PickupPoint != "" {
		pickup = t.PickupPoint
	}
	if t.ClosedReason != "" {
		closed = t.ClosedReason
	}
	_, err := tx.Exec(ctx, `UPDATE shipments SET status = $2, status_text = $3, pickup_point = $4, next_check_at = $5,
		delivered_at = $6, closed_reason = $7, order_id = $8 WHERE id = $1`,
		id, t.Status, t.StatusText, pickup, t.NextCheckAt, t.DeliveredAt, closed, t.OrderID)
	return err
}

// Execute implements actions.Action; idempotent (a second run finds each parcel as planned).
func (a ChangeAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ChangeParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(a.svc.today()); err != nil {
		return nil, err
	}
	loc := a.svc.loc()
	res := ChangeResult{Changes: []ParcelChange{}}
	for _, it := range p.Changes {
		sh, err := a.svc.lockOwned(ctx, run.Tx, run.Scope, it.ID)
		if err != nil {
			return nil, err
		}
		before := trackedOf(sh)
		after := before
		order := sh.Order
		switch it.Op {
		case OpReceived:
			at, err := a.svc.receivedAt(it.On)
			if err != nil {
				return nil, err
			}
			if sh.Status != StatusDelivered || localDay(sh.DeliveredAt, loc) != it.On {
				after.Status, after.StatusText, after.PickupPoint, after.NextCheckAt, after.ClosedReason =
					string(StatusDelivered), "", "", nil, ""
				after.DeliveredAt = &at
			}
		case OpReturned:
			if sh.Status != StatusReturned {
				after.Status, after.StatusText, after.PickupPoint, after.NextCheckAt, after.ClosedReason =
					string(StatusReturned), "", "", nil, ""
			}
		case OpLink:
			o, err := ownOrder(ctx, run.Tx, *it.OrderID, sh.Visibility)
			if err != nil {
				return nil, err
			}
			order = &o
			after.OrderID = &o.ID
		}
		ch := ParcelChange{ID: sh.ID, Carrier: sh.Carrier.DisplayName(), Visibility: string(sh.Visibility), Op: it.Op,
			Outcome: "unchanged", BeforeStatus: before.Status, AfterStatus: after.Status,
			BeforeDeliveredOn: localDay(before.DeliveredAt, loc), AfterDeliveredOn: localDay(after.DeliveredAt, loc),
			BeforeOrder: orderName(sh.Order), AfterOrder: orderName(order)}
		if ch.BeforeStatus != ch.AfterStatus || ch.BeforeDeliveredOn != ch.AfterDeliveredOn || !sameID(before.OrderID, after.OrderID) {
			if err := writeTracked(ctx, run.Tx, sh.ID, after); err != nil {
				return nil, err
			}
			if err := a.svc.publish(ctx, run.Tx, sh, KindUpdated, sh.Visibility, "user"); err != nil {
				return nil, err
			}
			ch.Outcome = "changed"
			res.Undo = append(res.Undo, parcelUndo{ID: sh.ID, Before: before, After: after})
		}
		res.Changes = append(res.Changes, ch)
	}
	return json.Marshal(res)
}

func sameID(a, b *uuid.UUID) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// Revert implements actions.Action: a parcel still as the plan left it gets its status, delivery
// day, polling and order back, and the return the purchase sync opened from a «returned» it set
// (a carrier-only one, still waiting, nobody decided) goes with it; a parcel changed since (the
// carrier reported, the owner edited it) is left alone and reported.
func (a ChangeAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ChangeResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	for _, u := range r.Undo {
		// Only the owner changes a parcel, so a spouse's revert sets it back as its owner, the plan's
		// author.
		if err := run.AsAuthor(ctx, func() error { return a.revertParcel(ctx, run, u) }); err != nil {
			return err
		}
	}
	return nil
}

// revertParcel sets one parcel back in its owner's scope.
func (a ChangeAction) revertParcel(ctx context.Context, run actions.Run, u parcelUndo) error {
	ref := SubjectKind + ":" + u.ID.String()
	sh, err := getShipment(ctx, run.Tx, u.ID, true)
	if errors.Is(err, ErrNotFound) {
		run.Skip(ref, actions.SkipDeleted)
		return nil
	}
	if err != nil {
		return err
	}
	now := trackedOf(sh)
	if now.Status != u.After.Status || !sameTime(now.DeliveredAt, u.After.DeliveredAt) || !sameID(now.OrderID, u.After.OrderID) {
		run.Skip(ref, actions.SkipChangedSince)
		return nil
	}
	if err := writeTracked(ctx, run.Tx, u.ID, u.Before); err != nil {
		return err
	}
	if u.After.Status == string(StatusReturned) && u.Before.Status != string(StatusReturned) {
		if _, err := run.Tx.Exec(ctx, `DELETE FROM purchase_returns WHERE owner_id = lh_user_id() AND key = $1
			AND source = 'shipment' AND NOT manual AND status = 'awaiting' AND order_id IS NULL AND refund_tx_id IS NULL
			AND refund_email_id IS NULL AND merchant = '' AND item = ''`, "shipment:"+u.ID.String()); err != nil {
			return err
		}
	}
	return a.svc.publish(ctx, run.Tx, sh, KindUpdated, sh.Visibility, "user")
}

func sameTime(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

// planChange checks one parcel of the agent's request in the caller's scope: the caller's own
// parcel, the day it arrived (default today), the order its number names.
func (s *Service) planChange(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, op, on, orderRef, shop string) (ChangeItem, error) {
	it := ChangeItem{ID: id, Op: op}
	sh, err := getShipment(ctx, tx, id, false)
	if err != nil {
		return it, err
	}
	if sh.OwnerID != sc.UserID {
		return it, ErrForbidden
	}
	switch op {
	case OpReceived:
		it.On = on
		if it.On == "" {
			it.On = s.today().Format(time.DateOnly)
		}
	case OpLink:
		o, err := findOrder(ctx, tx, orderRef, shop, sh.Visibility)
		if err != nil {
			return it, err
		}
		it.OrderID = &o.ID
	}
	return it, nil
}
