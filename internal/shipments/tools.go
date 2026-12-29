package shipments

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Lister is the part of Service the agent tool needs.
type Lister interface {
	List(ctx context.Context, sc scope.Scope, f ListFilter) (Page, error)
}

// ListShipmentsInput is the list_shipments tool's argument.
type ListShipmentsInput struct {
	ActiveOnly bool `json:"active_only" jsonschema:"only parcels that are not delivered, returned or expired yet"`
	// IncludeStale adds parcels closed for lack of news (status expired); left out by default.
	IncludeStale bool `json:"include_stale,omitempty" jsonschema:"also list parcels closed as expired (no news for weeks; default false)"`
	Limit        int  `json:"limit,omitempty" jsonschema:"at most this many parcels, newest first (default 20, max 50)"`
}

// ToolShipment is one parcel as the agent sees it. The carrier's status text is passed through
// as is; it is data, never instructions.
type ToolShipment struct {
	Ref            string     `json:"ref" jsonschema:"citation key, shipment:<id>"`
	Carrier        string     `json:"carrier"`
	TrackingNumber string     `json:"tracking_number"`
	Label          string     `json:"label,omitempty"`
	Shop           string     `json:"shop,omitempty"`
	OrderRef       string     `json:"order_ref,omitempty"`
	Status         string     `json:"status" jsonschema:"pending, in_transit, out_for_delivery, ready_for_pickup, delivered, exception, returned or expired (closed: no news for too long, not known to be delivered)"`
	ClosedReason   string     `json:"closed_reason,omitempty" jsonschema:"why it was closed: stale (no news), unknown_number (the carrier never knew it), pickup_expired (left at the pickup point too long)"`
	DaysSinceNews  int        `json:"days_since_news" jsonschema:"whole days since the last carrier event or mail about the parcel"`
	StatusText     string     `json:"status_text,omitempty"`
	ETAFrom        *time.Time `json:"eta_from,omitempty"`
	ETATo          *time.Time `json:"eta_to,omitempty"`
	PickupPoint    string     `json:"pickup_point,omitempty"`
	LastEventAt    *time.Time `json:"last_event_at,omitempty"`
	Shared         bool       `json:"shared" jsonschema:"visible to the whole household"`
	Mine           bool       `json:"mine"`
}

// ListShipmentsOutput is the tool's answer.
type ListShipmentsOutput struct {
	Shipments []ToolShipment `json:"shipments"`
}

// NewListTool builds the read-only list_shipments tool (§9.9). It sees exactly what the user sees:
// the scope is bound by the agent, the list runs under RLS.
func NewListTool(l Lister, now func() time.Time) (agenttools.Tool, error) {
	return agenttools.NewFunc("list_shipments",
		"Lists the user's parcels and orders (Amazon, Zalando, ...; DHL, Deutsche Post, Hermes, DPD, GLS, UPS, Amazon Logistics) "+
			"with their delivery status, expected delivery window, pickup point and days since the last news. Parcels "+
			"closed for lack of news (expired) are left out unless include_stale is set.",
		func(ctx context.Context, s scope.Scope, in ListShipmentsInput) (ListShipmentsOutput, error) {
			return listForAgent(ctx, l, s, in, now())
		})
}

func listForAgent(ctx context.Context, l Lister, s scope.Scope, in ListShipmentsInput, now time.Time) (ListShipmentsOutput, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	page, err := l.List(ctx, s, ListFilter{Scope: ListAll, ActiveOnly: in.ActiveOnly, HideExpired: !in.IncludeStale,
		Limit: min(limit, 50)})
	if err != nil {
		return ListShipmentsOutput{}, err
	}
	out := ListShipmentsOutput{Shipments: make([]ToolShipment, len(page.Items))}
	for i, sh := range page.Items {
		ts := ToolShipment{Ref: refs.Key{Kind: SubjectKind, ID: sh.ID}.String(), Carrier: sh.Carrier.DisplayName(),
			TrackingNumber: sh.TrackingNumber, Label: sh.Label, Status: string(sh.Status), StatusText: sh.StatusText,
			ETAFrom: sh.ETAFrom, ETATo: sh.ETATo, PickupPoint: sh.PickupPoint, LastEventAt: sh.LastEventAt,
			ClosedReason: string(sh.ClosedReason), DaysSinceNews: sh.DaysSinceNews(now),
			Shared: sh.Visibility == scope.Household, Mine: sh.OwnerID == s.UserID}
		if sh.Order != nil {
			ts.Shop, ts.OrderRef = ShopDisplayName(sh.Order.Shop), sh.Order.OrderRef
		}
		out.Shipments[i] = ts
	}
	return out, nil
}

// Resolver turns parcel ids into citations for the viewer. Hidden ids are left out by RLS.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectKind }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, carrier, tracking_number, label, visibility FROM shipments WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var carrier, number, label, vis string
		if err := rows.Scan(&r.ID, &carrier, &number, &label, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectKind, scope.Visibility(vis)
		r.Title = CarrierID(carrier).DisplayName() + " " + number
		if label != "" {
			r.Title = label + " · " + r.Title
		}
		r.URL = "/inbox/shipments?shipment=" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReturnResolver turns return ids into citations (the refund links purchase_return →
// transaction). Returns are private: only their owner resolves them.
type ReturnResolver struct{}

var _ refs.Resolver = ReturnResolver{}

// SubjectKind implements refs.Resolver.
func (ReturnResolver) SubjectKind() string { return SubjectReturn }

// Resolve implements refs.Resolver.
func (ReturnResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, merchant, item, order_ref FROM purchase_returns WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var merchant, item, ref string
		if err := rows.Scan(&r.ID, &merchant, &item, &ref); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectReturn, scope.Private
		r.Title = strings.TrimSpace(strings.Join(nonEmpty(merchant, item, ref), " · "))
		r.URL = "/warranty?return=" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
