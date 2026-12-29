package budget

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	budgetv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1/budgetv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the BudgetAgentService (budget_agent.proto): budget_status, the page's overview as
// an agent reads it, and budget_plan_change, a generated plan tool over the page's envelope write.
// It is registered on the in-process Agent server only. It checks what the agent's arguments name
// (envelopes the caller sees, limits the page would take) and records a plan; the plan's dry run and
// its class are the server's (actions.Proposals).
type AgentServer struct {
	svc *Service
	// planner records the plans; nil answers budget_plan_change Unimplemented.
	planner agenttools.Planner
}

var _ budgetv1connect.BudgetAgentServiceHandler = (*AgentServer)(nil)

// agentError maps a use case's or the plan engine's error to the catalogue.
func agentError(err error) error {
	if _, ok := errors.AsType[*apperr.Error](err); ok {
		// Already a catalogue error (the autonomy policy's refusal carries its own code and hint).
		return err
	}
	switch {
	case errors.Is(err, actions.ErrTooMany):
		return apperr.New(commonv1.AppError_APP_ERROR_BUDGET_EXCEEDED, "apply or discard open plans first").WithCause(err)
	case errors.Is(err, actions.ErrInvalid), errors.Is(err, actions.ErrUnknownKind):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	case errors.Is(err, actions.ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, err.Error()).WithCause(err)
	}
	return rpcError(err)
}

// trimRef reads kind:<id> or a bare id.
func trimRef(s, kind string) string { return strings.TrimPrefix(strings.TrimSpace(s), kind+":") }

// categoryName names a category key in locale (the key without a namer).
func (s *Service) categoryName(key, locale string) string {
	if s.names == nil {
		return key
	}
	return s.names(key, locale)
}

// envelopeURL opens the envelope's drawer on «Бюджет».
func envelopeURL(e EnvelopeStatus) string { return "/plan/budget?env=" + e.ID.String() }

// shownTo says whether a row of visibility vis belongs to the scope whose asks for.
func shownTo(whose string, vis scope.Visibility) bool {
	switch whose {
	case "mine":
		return vis == scope.Private
	case "household":
		return vis == scope.Household
	}
	return true
}

// BudgetStatus implements budgetv1connect.BudgetAgentServiceHandler: budget_status.
func (a *AgentServer) BudgetStatus(ctx context.Context, req *budgetv1.BudgetAgentServiceBudgetStatusRequest) (*budgetv1.BudgetAgentServiceBudgetStatusResponse, error) {
	return call(ctx, func(sc scope.Scope) (*budgetv1.BudgetAgentServiceBudgetStatusResponse, error) {
		whose, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		at, err := clock.ParseOptionalDate(req.GetDate())
		if err != nil {
			return nil, apperr.Under("date", err)
		}
		o, err := a.svc.Overview(ctx, sc, at)
		if err != nil {
			return nil, err
		}
		locale := "en"
		if err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			locale, err = userLocale(ctx, tx)
			return err
		}); err != nil {
			return nil, err
		}
		pv := periodOf(o)
		out := &budgetv1.BudgetAgentServiceBudgetStatusResponse{
			Period: &budgetv1.AgentBudgetPeriod{Start: clock.FormatDate(pv.Start), End: clock.FormatDate(pv.LastDay),
				Days: int32(pv.Days), DaysLeft: int32(pv.DaysLeft), Mode: protoconv.Of[budgetv1.PeriodMode](o.Settings.Mode)},
			Envelopes: []*budgetv1.AgentEnvelope{}, Pots: []*budgetv1.AgentPot{},
		}
		budgeted, spent, need := decimal.Zero, decimal.Zero, decimal.Zero
		for _, e := range o.Envelopes {
			if !shownTo(whose, e.Visibility) {
				continue
			}
			name := a.svc.categoryName(e.CategoryKey, locale)
			out.Envelopes = append(out.Envelopes, &budgetv1.AgentEnvelope{Ref: SubjectEnvelope + ":" + e.ID.String(),
				CategoryKey: e.CategoryKey, Category: name, Amount: eur(e.Amount), Limit: eur(e.Limit), Spent: eur(e.Spent),
				Remaining: eur(e.Remaining), Percent: int32(e.Percent), Level: protoconv.Of[budgetv1.Level](e.Level),
				Rollover: e.Rollover, Source: protoconv.Of[budgetv1.EnvelopeSource](e.Source),
				Shared: e.Visibility == scope.Household, Mine: e.OwnerID == sc.UserID, Url: envelopeURL(e)})
			budgeted, spent = budgeted.Add(e.Limit), spent.Add(e.Spent)
		}
		out.Budgeted, out.Spent = eur(budgeted), eur(spent)
		// The allowance is the caller's own private money: shown in mine and all, never as the
		// household's.
		if al := o.Allowance; al != nil && whose != "household" {
			out.Allowance = &budgetv1.AgentAllowance{Amount: eur(al.Amount), Spent: eur(al.Spent), Remaining: eur(al.Remaining),
				Percent: int32(al.Percent), Level: protoconv.Of[budgetv1.Level](al.Level)}
		}
		if p := o.Partner; p != nil && whose != "mine" {
			out.PartnerAllowance = &budgetv1.AgentAllowance{Amount: eur(p.Amount), Spent: eur(p.Spent),
				Remaining: eur(p.Amount.Sub(p.Spent))}
		}
		for _, p := range o.Pots {
			if !shownTo(whose, p.Visibility) {
				continue
			}
			ap := &budgetv1.AgentPot{Ref: SubjectPot + ":" + p.ID.String(), Name: p.Name, Target: eur(p.Target),
				Progress: int32(p.Progress), MonthlyNeed: eur(p.MonthlyNeed), Done: p.Done, Archived: p.Archived,
				Shared: p.Visibility == scope.Household, Mine: p.OwnerID == sc.UserID}
			if p.SavedKnown {
				ap.Saved = eur(p.Saved)
			}
			if p.TargetDate != nil {
				ap.TargetDate = clock.FormatDate(*p.TargetDate)
			}
			if !p.Archived {
				need = need.Add(p.MonthlyNeed)
			}
			out.Pots = append(out.Pots, ap)
		}
		out.PotsMonthlyNeed = eur(need)
		return out, nil
	})
}

// PlanChange implements budgetv1connect.BudgetAgentServiceHandler: budget_plan_change.
func (a *AgentServer) PlanChange(ctx context.Context, req *budgetv1.BudgetAgentServicePlanChangeRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanChange+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var p ChangeParams
	limits, rollovers := 0, 0
	for _, c := range req.GetChanges() {
		id, err := envelopeID(c.GetEnvelope())
		if err != nil {
			return nil, agentError(err)
		}
		it := EnvelopeChangeItem{EnvelopeID: id, Amount: c.GetAmount()}
		if c.Amount != nil {
			limits++
		}
		if c.Rollover != nil {
			r := c.GetRollover()
			it.Rollover = &r
			rollovers++
		}
		p.Changes = append(p.Changes, it)
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	// Every envelope named must be one the caller sees (RLS), before anything is recorded.
	if err := a.svc.checkEnvelopes(ctx, sc, p); err != nil {
		return nil, agentError(err)
	}
	var parts []string
	if limits > 0 {
		parts = append(parts, fmt.Sprintf("limit %d", limits))
	}
	if rollovers > 0 {
		parts = append(parts, fmt.Sprintf("rollover %d", rollovers))
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionChange, p, "Budget envelopes: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}
