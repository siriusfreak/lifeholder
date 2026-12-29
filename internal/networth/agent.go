package networth

import (
	"context"

	networthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1/networthv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the NetWorthAgentService (networth_agent.proto): networth_status, the page's
// overview as an agent reads it, on the in-process Agent server only. It reads through the same use
// case as «Капитал», so it sees what the caller's page sees: the spouse's private items never.
type AgentServer struct{ uc UseCases }

var _ networthv1connect.NetWorthAgentServiceHandler = (*AgentServer)(nil)

// defaultAgentMonths is how much history networth_status returns by default.
const defaultAgentMonths = 13

// NetWorthStatus implements networthv1connect.NetWorthAgentServiceHandler: networth_status.
func (a *AgentServer) NetWorthStatus(ctx context.Context, req *networthv1.NetWorthAgentServiceNetWorthStatusRequest) (*networthv1.NetWorthAgentServiceNetWorthStatusResponse, error) {
	return call(ctx, func(sc scope.Scope) (*networthv1.NetWorthAgentServiceNetWorthStatusResponse, error) {
		whose, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		// The global scope as «Капитал» reads it: household is the household's view; mine and all
		// the caller's own (all they see, their private items included, at their part).
		view := ViewMine
		if whose == "household" {
			view = ViewHousehold
		}
		o, err := a.uc.Overview(ctx, sc, view)
		if err != nil {
			return nil, err
		}
		out := &networthv1.NetWorthAgentServiceNetWorthStatusResponse{View: protoconv.Of[networthv1.View](string(o.View)),
			AsOf: clock.FormatDate(o.AsOf), Totals: totalsToProto(o.Totals), Estimated: o.Estimated, Pending: o.Pending,
			Excluded: int32(o.Excluded), Members: []*networthv1.AgentMemberNet{}, Items: []*networthv1.AgentNetWorthItem{},
			History: []*networthv1.AgentNetWorthMonth{}, Terms: []*networthv1.AgentSavingsTerm{}}
		for _, m := range o.Members {
			out.Members = append(out.Members, &networthv1.AgentMemberNet{Name: m.Name, Me: m.Me, Net: eur(m.Net),
				Shared: eur(m.Shared), OptIn: eur(m.OptIn)})
		}
		for _, iv := range o.Items {
			item := string(iv.Key.Kind) + ":" + iv.Key.ID.String()
			ai := &networthv1.AgentNetWorthItem{Item: item, Kind: protoconv.Of[networthv1.ItemKind](string(iv.Key.Kind)),
				SubKind: iv.SubKind, Name: iv.Name, Class: protoconv.Of[networthv1.Class](string(classOf(iv))), Value: eur(iv.Value),
				MyValue: eur(iv.MyValue), MyPct: amt(iv.MyPct), Shared: iv.Shared, Mine: iv.Mine, Estimated: iv.Estimated,
				Behind: int32(iv.Behind), Url: "/plan/networth?item=" + item}
			if iv.Plan != nil && !iv.Plan.DebtFreeOn.IsZero() {
				ai.DebtFreeOn = clock.FormatDate(iv.Plan.DebtFreeOn)
			}
			out.Items = append(out.Items, ai)
		}
		months := int(req.GetMonths())
		if months == 0 {
			months = defaultAgentMonths
		}
		hist := o.History
		if len(hist) > months {
			hist = hist[len(hist)-months:]
		}
		for _, h := range hist {
			out.History = append(out.History, &networthv1.AgentNetWorthMonth{Month: h.Month.Format("2006-01"),
				Assets: eur(h.Assets), Liabilities: eur(h.Liabilities), Net: eur(h.Net), Estimated: h.Estimated})
		}
		for _, t := range o.Terms {
			at := &networthv1.AgentSavingsTerm{Name: t.AccountName, Balance: eur(t.Balance), Rate: t.Rate.StringFixed(2),
				YearlyInterest: eur(t.YearlyInterest), Mine: t.Mine}
			if t.PromoUntil != nil {
				at.PromoUntil = clock.FormatDate(*t.PromoUntil)
			}
			if t.FollowRate != nil {
				at.FollowRate = t.FollowRate.StringFixed(2)
			}
			if t.MaturesOn != nil {
				at.MaturesOn = clock.FormatDate(*t.MaturesOn)
			}
			out.Terms = append(out.Terms, at)
		}
		return out, nil
	})
}
