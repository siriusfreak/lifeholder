package shipments

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	shipmentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1/shipmentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the ShipmentsAgentService (shipments_agent.proto): shipments_plan_change, a
// generated tool over the parcel's own rows. It is registered on the in-process Agent server only.
// It checks what the agent's arguments name (the caller's own parcels, an order of theirs by its
// number) and records a plan; the plan's dry run and its class are the server's
// (actions.Proposals). Nothing here calls a carrier.
type AgentServer struct {
	svc *Service
	// planner records the plans; nil answers Unimplemented (bound late: BindPlanner).
	planner func() agenttools.Planner
}

var _ shipmentsv1connect.ShipmentsAgentServiceHandler = (*AgentServer)(nil)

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
	return rpcError(err, errProblem)
}

// PlanChange implements shipmentsv1connect.ShipmentsAgentServiceHandler: shipments_plan_change.
func (a *AgentServer) PlanChange(ctx context.Context, req *shipmentsv1.ShipmentsAgentServicePlanChangeRequest) (*agentv1.Plan, error) {
	var planner agenttools.Planner
	if a.planner != nil {
		planner = a.planner()
	}
	if planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanChange+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, agentError(err)
	}
	var p ChangeParams
	counts := map[string]int{}
	err = a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, c := range req.GetChanges() {
			id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(c.GetShipment()), SubjectKind+":"))
			if err != nil {
				return fmt.Errorf("%w: shipment: a ref from list_shipments (shipment:<id>)", ErrInvalid)
			}
			op := protoconv.Short(c.GetOp())
			it, err := a.svc.planChange(ctx, tx, sc, id, op, c.GetOn(), c.GetOrderRef(), c.GetShop())
			if err != nil {
				return err
			}
			p.Changes = append(p.Changes, it)
			counts[op]++
		}
		return nil
	})
	if err == nil {
		err = p.check(a.svc.today())
	}
	if err != nil {
		return nil, agentError(err)
	}
	var parts []string
	for _, op := range []string{OpReceived, OpReturned, OpLink} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	out, err := agenttools.RecordPlan(ctx, sc, planner, ActionChange, p, "Parcels: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}
