package finance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the FinanceAgentService (finance_agent.proto): finance_plan_links and
// finance_plan_merchant_rule, generated tools over the same use cases as the review page and the
// rules. It is registered on the in-process Agent server only. Each method checks what the
// agent's arguments name (the records exist and are the caller's to decide) and records a plan;
// the plan's dry run and its class are the server's (actions.Proposals).
type AgentServer struct {
	svc  *Service
	rcpt *ReceiptService
	// planner records the plans; nil answers Unimplemented.
	planner agenttools.Planner
}

var _ financev1connect.FinanceAgentServiceHandler = (*AgentServer)(nil)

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

func (a *AgentServer) record(ctx context.Context, sc scope.Scope, kind string, params any, summary string) (*agentv1.Plan, error) {
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, kind, params, summary)
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}

// PlanLinks implements financev1connect.FinanceAgentServiceHandler: finance_plan_links.
func (a *AgentServer) PlanLinks(ctx context.Context, req *financev1.FinanceAgentServicePlanLinksRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanLinks+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	params, summary, err := a.planLinks(ctx, sc, req)
	if err != nil {
		return nil, agentError(err)
	}
	return a.record(ctx, sc, ActionLinks, params, summary)
}

func (a *AgentServer) planLinks(ctx context.Context, sc scope.Scope, req *financev1.FinanceAgentServicePlanLinksRequest) (LinksParams, string, error) {
	var p LinksParams
	counts := map[string]int{}
	for _, l := range req.GetLinks() {
		d := LinkDecision{Kind: LinkKind(protoconv.Short(l.GetKind())), Confirm: l.GetConfirm()}
		var err error
		if d.A, err = uuid.Parse(l.GetAId()); err != nil {
			return p, "", fmt.Errorf("%w: a_id", ErrInvalid)
		}
		if d.B, err = uuid.Parse(l.GetBId()); err != nil {
			return p, "", fmt.Errorf("%w: b_id", ErrInvalid)
		}
		p.Links = append(p.Links, d)
		verb := "confirm"
		if !d.Confirm {
			verb = "reject"
		}
		counts[verb+" "+string(d.Kind)]++
	}
	for _, r := range req.GetReceipts() {
		id, err := uuid.Parse(r.GetReceiptId())
		if err != nil {
			return p, "", fmt.Errorf("%w: receipt_id", ErrInvalid)
		}
		pay, err := a.rcpt.ownPayable(ctx, sc, id)
		if err != nil {
			return p, "", err
		}
		it := ReceiptResolveItem{ReceiptID: id, Action: ResolveUnlink}
		if r.GetConfirm() {
			it.Action = ResolveMatch
			for _, t := range r.GetTxIds() {
				txID, err := uuid.Parse(t)
				if err != nil {
					return p, "", fmt.Errorf("%w: tx_ids", ErrInvalid)
				}
				it.TxIDs = append(it.TxIDs, txID)
			}
			if len(it.TxIDs) == 0 {
				best, err := a.bestCandidate(ctx, sc, pay.ID)
				if err != nil {
					return p, "", err
				}
				it.TxIDs = []uuid.UUID{best}
			}
			counts["confirm receipt"]++
		} else {
			counts["reject receipt"]++
		}
		p.Receipts = append(p.Receipts, it)
	}
	if err := p.check(); err != nil {
		return p, "", err
	}
	var parts []string
	for _, k := range []string{"confirm pair", "confirm duplicate", "confirm broker", "confirm story", "reject pair",
		"reject duplicate", "reject broker", "reject story", "confirm receipt", "reject receipt"} {
		if counts[k] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
		}
	}
	return p, "Review decisions: " + strings.Join(parts, ", "), nil
}

// bestCandidate is a receipt's most likely booking as the matcher stored it.
func (a *AgentServer) bestCandidate(ctx context.Context, sc scope.Scope, id uuid.UUID) (uuid.UUID, error) {
	var best uuid.UUID
	err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := readReceiptState(ctx, tx, id)
		if err != nil {
			return err
		}
		conf := -1.0
		for _, c := range st.Candidates {
			if c.Confidence > conf {
				best, conf = c.TxID, c.Confidence
			}
		}
		return nil
	})
	if err == nil && best == uuid.Nil {
		err = fmt.Errorf("%w: the receipt has no candidate: name its bookings in tx_ids", ErrInvalid)
	}
	return best, err
}

// PlanMerchantRule implements financev1connect.FinanceAgentServiceHandler: finance_plan_merchant_rule.
func (a *AgentServer) PlanMerchantRule(ctx context.Context, req *financev1.FinanceAgentServicePlanMerchantRuleRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanMerchantRule+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	p := MerchantRuleParams{Kind: protoconv.Short(req.GetKind()), Field: RuleField(protoconv.Short(req.GetField())),
		Value: req.GetValue(), Category: req.GetCategory(), ApplyToExisting: req.GetApplyToExisting(), Shared: req.GetShared()}
	if req.GetOp() != financev1.RuleOp_RULE_OP_UNSPECIFIED {
		p.Op = RuleOp(protoconv.Short(req.GetOp()))
	}
	if req.TaxTag != nil {
		p.TaxTag = TaxTag(protoconv.Short(req.GetTaxTag()))
	}
	if req.Direction != nil {
		p.Direction = RuleDirection(protoconv.Short(req.GetDirection()))
	}
	if p.Kind == MerchantNoAuto {
		// «Never guess» takes the merchant alone: the rule's fields would only be stored unused.
		p.Op, p.Category, p.TaxTag, p.Direction, p.ApplyToExisting, p.Shared = "", "", "", "", false, false
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	var summary string
	if p.Kind == MerchantNoAuto {
		summary = fmt.Sprintf("Never guess a category automatically for %s %q", p.Field, p.Value)
	} else {
		r, _ := p.rule()
		summary = fmt.Sprintf("Rule: %s %s %q → %s", r.Field, r.Op, r.Value, r.CategoryKey)
		if p.ApplyToExisting {
			summary += ", also for the existing bookings"
		}
		if p.Shared {
			summary += " (household rule)"
		}
	}
	return a.record(ctx, sc, ActionMerchantRule, p, summary)
}
