package utilities

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	utilv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1/utilitiesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the UtilitiesAgentService (utilities_agent.proto): utilities_plan_reading, a
// generated tool over the same reading write as the page. It is registered on the in-process Agent
// server only. It checks what the agent's arguments name (meters the caller sees, readings the page
// would take) and records a plan; the plan's dry run and its class are the server's
// (actions.Proposals).
type AgentServer struct {
	svc *Service
	// planner records the plans; nil answers Unimplemented.
	planner agenttools.Planner
}

var _ utilitiesv1connect.UtilitiesAgentServiceHandler = (*AgentServer)(nil)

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

// meterID reads a meter's ref (utility_meter:<id>) or bare id.
func meterID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(s), SubjectMeter+":"))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: meter: a ref from energy_status (utility_meter:<id>)", ErrInvalid)
	}
	return id, nil
}

// PlanReading implements utilitiesv1connect.UtilitiesAgentServiceHandler: utilities_plan_reading.
func (a *AgentServer) PlanReading(ctx context.Context, req *utilv1.UtilitiesAgentServicePlanReadingRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanReading+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var p ReadingParams
	counts := map[string]int{}
	for _, r := range req.GetReadings() {
		id, err := meterID(r.GetMeter())
		if err != nil {
			return nil, agentError(err)
		}
		it := ReadingItem{MeterID: id, Op: protoconv.Short(r.GetOp()), ReadOn: r.GetReadOn()}
		if it.Op == ReadingOpSet {
			it.Value, it.Kind, it.Source = r.GetValue(), ReadingActual, SourceManual
			if r.Kind != nil {
				it.Kind = protoconv.Short(r.GetKind())
			}
			if r.Source != nil {
				it.Source = protoconv.Short(r.GetSource())
			}
		}
		p.Readings = append(p.Readings, it)
		counts[it.Op]++
	}
	if err := p.check(a.svc.today()); err != nil {
		return nil, agentError(err)
	}
	// Every meter named must be one the caller sees (RLS), before anything is recorded.
	if err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range p.Readings {
			if _, err := getMeter(ctx, tx, it.MeterID, false); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, agentError(err)
	}
	var parts []string
	for _, op := range []string{ReadingOpSet, ReadingOpRemove} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionReading, p, "Meter readings: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}

// refID reads a ref (<kind>:<id>) or a bare id.
func refID(kind, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(s), kind+":"))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: a ref from energy_status (%s:<id>)", ErrInvalid, kind)
	}
	return id, nil
}

// optRef is an optional link: nil when not set, "" when it clears, else the id.
func optRef(kind string, s *string) (*string, error) {
	if s == nil {
		return nil, nil
	}
	if strings.TrimSpace(*s) == "" {
		empty := ""
		return &empty, nil
	}
	id, err := refID(kind, *s)
	if err != nil {
		return nil, err
	}
	v := id.String()
	return &v, nil
}

// agentContractSet is the fields an AgentContract sets, as the action names them.
func agentContractSet(r *utilv1.AgentContract) map[string]string {
	set := map[string]string{}
	str := func(k string, v *string) {
		if v != nil {
			set[k] = strings.TrimSpace(*v)
		}
	}
	str("provider", r.Provider)
	str("supply_from", r.SupplyFrom)
	str("supply_to", r.SupplyTo)
	str("confirmed_on", r.ConfirmedOn)
	str("withdrawn_on", r.WithdrawnOn)
	str("contract_number", r.ContractNumber)
	str("customer_number", r.CustomerNumber)
	str("unit_price_ct", r.UnitPriceCt)
	str("base_price_year", r.BasePriceYear)
	str("abschlag", r.Abschlag)
	str("period_start", r.PeriodStart)
	str("min_term_until", r.MinTermUntil)
	str("price_guarantee_until", r.PriceGuaranteeUntil)
	str("notice_value", r.NoticeValue)
	str("bonus_amount", r.BonusAmount)
	str("bonus_condition_months", r.BonusConditionMonths)
	str("bonus_due_on", r.BonusDueOn)
	str("bonus_paid_on", r.BonusPaidOn)
	str("final_bill_on", r.FinalBillOn)
	str("final_balance", r.FinalBalance)
	if r.SupplyType != nil {
		set["supply_type"] = protoconv.Short(r.GetSupplyType())
	}
	if r.NoticeUnit != nil {
		set["notice_unit"] = protoconv.Short(r.GetNoticeUnit())
	}
	if r.BonusKind != nil {
		set["bonus_kind"] = protoconv.Short(r.GetBonusKind())
	}
	for k, v := range map[string]*bool{"notice_month_end": r.NoticeMonthEnd, "notice_anytime": r.NoticeAnytime, "shared": r.Shared} {
		if v != nil {
			set[k] = flag(*v)
		}
	}
	return set
}

// PlanContract implements utilitiesv1connect.UtilitiesAgentServiceHandler: utilities_plan_contract.
func (a *AgentServer) PlanContract(ctx context.Context, req *utilv1.UtilitiesAgentServicePlanContractRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanContract+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var p ContractParams
	counts := map[string]int{}
	for _, r := range req.GetContracts() {
		it := ContractItem{Set: agentContractSet(r)}
		if strings.TrimSpace(r.GetContract()) != "" {
			id, err := refID(SubjectContract, r.GetContract())
			if err != nil {
				return nil, agentError(err)
			}
			it.ContractID = &id
		}
		if strings.TrimSpace(r.GetMeter()) != "" {
			id, err := refID(SubjectMeter, r.GetMeter())
			if err != nil {
				return nil, agentError(err)
			}
			it.MeterID = &id
		}
		p.Contracts = append(p.Contracts, it)
		if it.ContractID == nil {
			counts[ContractOpCreate]++
		} else {
			counts[ContractOpEdit]++
		}
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	// Every contract and meter named must be one the caller sees (RLS), before anything is recorded.
	if err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range p.Contracts {
			if it.ContractID != nil {
				if _, err := getContract(ctx, tx, *it.ContractID, false); err != nil {
					return err
				}
			}
			if it.MeterID != nil {
				if _, err := getMeter(ctx, tx, *it.MeterID, false); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return nil, agentError(err)
	}
	var parts []string
	for _, op := range []string{ContractOpCreate, ContractOpEdit} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionContract, p, "Supply contracts: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}

// PlanSwitch implements utilitiesv1connect.UtilitiesAgentServiceHandler: utilities_plan_switch.
func (a *AgentServer) PlanSwitch(ctx context.Context, req *utilv1.UtilitiesAgentServicePlanSwitchRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanSwitch+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var p SwitchParams
	counts := map[string]int{}
	for _, r := range req.GetSwitches() {
		it := SwitchItem{Set: map[string]string{}, Closed: r.Closed, Confirm: r.GetConfirm()}
		if strings.TrimSpace(r.GetSwitch()) != "" {
			id, err := refID(SubjectSwitch, r.GetSwitch())
			if err != nil {
				return nil, agentError(err)
			}
			it.SwitchID = &id
		}
		for k, v := range map[string]*string{"from_contract": r.FromContract, "via_contract": r.ViaContract, "to_contract": r.ToContract} {
			ref, err := optRef(SubjectContract, v)
			if err != nil {
				return nil, agentError(err)
			}
			if ref != nil {
				it.Set[k] = *ref
			}
		}
		for k, v := range map[string]*string{"requested_on": r.RequestedOn, "expected_start": r.ExpectedStart} {
			if v != nil {
				it.Set[k] = *v
			}
		}
		if r.Channel != nil {
			it.Set["channel"] = protoconv.Short(r.GetChannel())
		}
		for _, st := range r.GetSteps() {
			it.Steps = append(it.Steps, StepItem{Step: st.GetStep(), Op: protoconv.Short(st.GetOp()), DoneOn: st.GetDoneOn()})
		}
		if len(it.Set) == 0 {
			it.Set = nil
		}
		p.Switches = append(p.Switches, it)
		if it.SwitchID == nil {
			counts[SwitchOpCreate]++
		} else {
			counts[SwitchOpEdit]++
		}
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	if err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range p.Switches {
			if it.SwitchID != nil {
				if _, err := getSwitch(ctx, tx, *it.SwitchID, false); err != nil {
					return err
				}
			}
			for _, k := range []string{"from_contract", "via_contract", "to_contract"} {
				if v := it.Set[k]; v != "" {
					if _, err := getContract(ctx, tx, uuid.MustParse(v), false); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		return nil, agentError(err)
	}
	var parts []string
	for _, op := range []string{SwitchOpCreate, SwitchOpEdit} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionSwitch, p, "Supplier switches: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}
