package subscriptions

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Lister is the part of Service the agent tool needs.
type Lister interface {
	List(ctx context.Context, sc scope.Scope, f ListFilter) ([]Subscription, error)
}

// ListSubscriptionsInput is the list_subscriptions tool's argument.
type ListSubscriptionsInput struct {
	Status   string `json:"status,omitempty" jsonschema:"suggested, active, ignored or cancelled; empty = suggested and active"`
	Category string `json:"category,omitempty" jsonschema:"rent, insurance, telecom, streaming, software, news, fitness, utilities, broadcast, loan, mobility, membership or other"`
	// DuplicatesOnly answers only the likely duplicate pairs.
	DuplicatesOnly bool `json:"duplicates_only,omitempty" jsonschema:"only pairs that look like the same subscription twice (same amount and cadence, next charges within 5 days, a name or merchant word in common), both sides with name, merchant, amount, status and next charge, and a fix hint"`
}

// ToolSubscription is one subscription as the agent sees it.
type ToolSubscription struct {
	Ref        string `json:"ref" jsonschema:"citation key, subscription:<id>"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Category   string `json:"category"`
	Amount     string `json:"amount" jsonschema:"EUR per charge"`
	Cadence    string `json:"cadence"`
	Monthly    string `json:"monthly" jsonschema:"EUR per month"`
	NextCharge string `json:"next_charge,omitempty" jsonschema:"YYYY-MM-DD"`
	CancelBy   string `json:"cancel_by,omitempty" jsonschema:"last day to cancel, YYYY-MM-DD"`
	AnyTime    bool   `json:"cancellable_any_time,omitempty"`
	Account    string `json:"account,omitempty"`
	TaxKind    string `json:"tax,omitempty"`
	OpenAlerts int    `json:"open_alerts,omitempty"`
	Mine       bool   `json:"mine"`
	Shared     bool   `json:"shared"`
}

// ListSubscriptionsOutput is the tool's answer.
type ListSubscriptionsOutput struct {
	Subscriptions []ToolSubscription `json:"subscriptions"`
	MonthlyTotal  string             `json:"monthly_total" jsonschema:"EUR per month over the listed confirmed (active) subscriptions; suggested ones are not counted"`
	Duplicates    []DuplicatePair    `json:"duplicates,omitempty"`
}

// NewListTool builds the read-only list_subscriptions tool; it sees what the user sees.
func NewListTool(l Lister) (agenttools.Tool, error) {
	return agenttools.NewFunc("list_subscriptions",
		"Lists the user's subscriptions and recurring payments (and the spouse's shared ones): amount, cadence, monthly "+
			"cost, next charge, cancellation deadline (Kündigungsfrist), tax mark and open alerts (price increases, missing "+
			"or double charges). duplicates_only lists likely duplicate pairs with a plan_subscription_change hint.",
		func(ctx context.Context, s scope.Scope, in ListSubscriptionsInput) (ListSubscriptionsOutput, error) {
			f := ListFilter{Status: Status(in.Status), Category: Category(in.Category)}
			subs, err := l.List(ctx, s, f)
			if err != nil {
				return ListSubscriptionsOutput{}, err
			}
			if in.DuplicatesOnly {
				return ListSubscriptionsOutput{Subscriptions: []ToolSubscription{}, Duplicates: duplicates(subs)}, nil
			}
			out := ListSubscriptionsOutput{Subscriptions: []ToolSubscription{}}
			total := Subscription{}.Amount
			for _, x := range subs {
				if in.Status == "" && !x.Status.Counts() {
					continue
				}
				name := x.Display
				if name == "" {
					name = viaName(x)
				}
				ts := ToolSubscription{Ref: refs.Key{Kind: SubjectSubscription, ID: x.ID}.String(), Name: name,
					Status: string(x.Status), Category: string(x.Category), Amount: x.Amount.StringFixed(2),
					Cadence: string(x.Cadence), Monthly: x.Monthly().StringFixed(2), AnyTime: x.AnyTime, Account: x.AccountName,
					TaxKind: string(x.TaxKind), OpenAlerts: x.OpenEvents, Mine: x.OwnerID == s.UserID,
					Shared: x.Visibility == scope.Household}
				if x.NextCharge != nil {
					ts.NextCharge = x.NextCharge.Format("2006-01-02")
				}
				if x.CancelBy != nil && !x.AnyTime {
					ts.CancelBy = x.CancelBy.Format("2006-01-02")
				}
				if x.Status.InTotals() {
					total = total.Add(x.Monthly())
				}
				out.Subscriptions = append(out.Subscriptions, ts)
			}
			out.MonthlyTotal = total.StringFixed(2)
			return out, nil
		})
}

// Resolver turns subscription ids into citations; hidden ids are left out by RLS.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectSubscription }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, name, visibility FROM subscriptions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis string
		if err := rows.Scan(&r.ID, &r.Title, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectSubscription, scope.Visibility(vis)
		r.URL = "/subscriptions?sub=" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}
