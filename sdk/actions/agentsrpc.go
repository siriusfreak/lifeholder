package actions

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentsRPC is lifeholder.agent.v1.AgentCallService and AgentPolicyService («Система → Агенты»):
// the caller's call journal and autonomy policy, over CallLog and Policies.
type AgentsRPC struct {
	calls    *CallLog
	policies *Policies
}

var (
	_ agentv1connect.AgentCallServiceHandler   = (*AgentsRPC)(nil)
	_ agentv1connect.AgentPolicyServiceHandler = (*AgentsRPC)(nil)
)

// NewAgentsRPC builds the services.
func NewAgentsRPC(calls *CallLog, policies *Policies) *AgentsRPC {
	return &AgentsRPC{calls: calls, policies: policies}
}

// ListAgentCalls implements agentv1connect.AgentCallServiceHandler.
func (h *AgentsRPC) ListAgentCalls(ctx context.Context, req *agentv1.ListAgentCallsRequest) (*agentv1.ListAgentCallsResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	offset, err := pageOffset(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	f := CallFilter{Offset: offset, Limit: int(req.GetPageSize()), Tool: req.GetTool()}
	if req.Surface != nil {
		f.Surface = surfaceName(req.GetSurface())
	}
	if req.TokenId != nil {
		id, err := parseUUID("token_id", req.GetTokenId())
		if err != nil {
			return nil, err
		}
		f.TokenID = &id
	}
	if req.SessionId != nil {
		id, err := parseUUID("session_id", req.GetSessionId())
		if err != nil {
			return nil, err
		}
		f.SessionID = &id
	}
	switch req.GetStatus() {
	case agentv1.CallStatus_CALL_STATUS_OK:
		f.Status = "ok"
	case agentv1.CallStatus_CALL_STATUS_ERROR:
		f.Status = "error"
	case agentv1.CallStatus_CALL_STATUS_NEEDS_APPROVAL:
		f.Status = CallNeedsApproval
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	items, total, err := h.calls.List(ctx, s, f)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &agentv1.ListAgentCallsResponse{Items: make([]*agentv1.AgentCall, 0, len(items)),
		Page: &commonv1.PageInfo{TotalSize: int32(total)}}
	for _, c := range items {
		pc, err := callToProto(c)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, pc)
	}
	if offset+len(items) < total {
		out.Page.NextPageToken = pageToken(offset + len(items))
	}
	return out, nil
}

// GetAgentCall implements agentv1connect.AgentCallServiceHandler.
func (h *AgentsRPC) GetAgentCall(ctx context.Context, req *agentv1.GetAgentCallRequest) (*agentv1.GetAgentCallResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := parseUUID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	c, err := h.calls.Get(ctx, s, id)
	if err != nil {
		return nil, rpcError(err)
	}
	pc, err := callToProto(c)
	if err != nil {
		return nil, err
	}
	return &agentv1.GetAgentCallResponse{Call: pc}, nil
}

func callToProto(c AgentCall) (*agentv1.AgentCall, error) {
	args := &structpb.Struct{}
	if len(c.Args) > 0 {
		var m map[string]any
		if err := json.Unmarshal(c.Args, &m); err != nil {
			return nil, fmt.Errorf("actions: stored call args: %w", err)
		}
		var err error
		if args, err = structpb.NewStruct(m); err != nil {
			return nil, err
		}
	}
	out := &agentv1.AgentCall{Id: c.ID.String(), Surface: surfaceProto(c.Surface), ClientLabel: c.ClientLabel, Tool: c.Tool,
		Risk: riskProto(c.Risk), Args: args, Status: agentv1.CallStatus_CALL_STATUS_OK, ErrorCode: c.ErrorCode,
		DurationMs: int32(c.Duration.Milliseconds()), ResultBytes: int32(c.ResultBytes), MailTaint: c.MailTaint,
		At: timestamppb.New(c.At), PlanIds: make([]string, len(c.PlanIDs))}
	switch c.Status {
	case "error":
		out.Status = agentv1.CallStatus_CALL_STATUS_ERROR
	case CallNeedsApproval:
		out.Status = agentv1.CallStatus_CALL_STATUS_NEEDS_APPROVAL
	}
	for k, n := range c.Masked {
		if out.Masked == nil {
			out.Masked = map[string]int32{}
		}
		out.Masked[k] = int32(n)
	}
	if c.TokenID != nil {
		t := c.TokenID.String()
		out.TokenId = &t
	}
	if c.SessionID != nil {
		t := c.SessionID.String()
		out.SessionId = &t
	}
	for i, id := range c.PlanIDs {
		out.PlanIds[i] = id.String()
	}
	return out, nil
}

// GetAutonomy implements agentv1connect.AgentPolicyServiceHandler.
func (h *AgentsRPC) GetAutonomy(ctx context.Context, req *agentv1.GetAutonomyRequest) (*agentv1.GetAutonomyResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var token *uuid.UUID
	if req.TokenId != nil {
		id, err := parseUUID("token_id", req.GetTokenId())
		if err != nil {
			return nil, err
		}
		token = &id
	}
	kinds, err := h.policies.Autonomy(ctx, s, token)
	if err != nil {
		return nil, rpcError(err)
	}
	rows, err := h.policies.List(ctx, s)
	if err != nil {
		return nil, rpcError(err)
	}
	changes, err := h.policies.Changes(ctx, s, 20)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &agentv1.GetAutonomyResponse{Kinds: make([]*agentv1.KindAutonomy, 0, len(kinds)),
		Policies: make([]*agentv1.AgentPolicy, 0, len(rows)), Changes: make([]*agentv1.PolicyChange, 0, len(changes))}
	for _, k := range kinds {
		pk := &agentv1.KindAutonomy{ActionKind: k.Kind, Risk: riskProto(k.Class), DefaultMode: modeProto(k.Default), Mail: k.Mail,
			Applicable: k.Applicable}
		for _, surface := range []string{PolicyMCP, PolicyChat} {
			pk.Surfaces = append(pk.Surfaces, &agentv1.SurfaceMode{Surface: surfaceProto(surface),
				Ceiling: modeProto(k.Ceiling[surface]), Effective: modeProto(k.Effective[surface])})
		}
		out.Kinds = append(out.Kinds, pk)
	}
	for _, p := range rows {
		out.Policies = append(out.Policies, policyToProto(p))
	}
	for _, c := range changes {
		pc := &agentv1.PolicyChange{Id: c.ID.String(), Before: modeProto(c.Before), After: modeProto(c.After), At: timestamppb.New(c.At)}
		pc.ActionKind, pc.Risk, pc.Surface, pc.TokenId = subjectProto(c.Kind, c.Class, c.Surface, c.TokenID)
		if pc.BeforeConditions, err = conditionsProto(c.BeforeConditions); err != nil {
			return nil, err
		}
		if pc.AfterConditions, err = conditionsProto(c.AfterConditions); err != nil {
			return nil, err
		}
		out.Changes = append(out.Changes, pc)
	}
	return out, nil
}

// SetAgentPolicy implements agentv1connect.AgentPolicyServiceHandler.
func (h *AgentsRPC) SetAgentPolicy(ctx context.Context, req *agentv1.SetAgentPolicyRequest) (*agentv1.SetAgentPolicyResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	in := PolicyInput{Kind: req.GetActionKind(), Mode: modeName(req.GetMode()),
		Conditions: Conditions{OnlyOwn: req.GetOnlyOwn(), MinConfidence: req.MinConfidence}}
	if req.Risk != nil {
		in.Class = riskName(req.GetRisk())
	}
	if req.Surface != nil {
		in.Surface = surfaceName(req.GetSurface())
	}
	if req.TokenId != nil {
		id, err := parseUUID("token_id", req.GetTokenId())
		if err != nil {
			return nil, err
		}
		in.TokenID = &id
	}
	if m := req.GetMaxAmount(); m != nil {
		if m.GetCurrency() != "EUR" {
			return nil, apperr.Field("max_amount.currency", "lifeholder.currency", "the policy's amounts are in EUR")
		}
		in.Conditions.MaxAmount = m.GetAmount()
	}
	p, err := h.policies.Set(ctx, s, in)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &agentv1.SetAgentPolicyResponse{}
	if p != nil {
		out.Policy = policyToProto(*p)
	}
	return out, nil
}

func policyToProto(p Policy) *agentv1.AgentPolicy {
	out := &agentv1.AgentPolicy{Id: p.ID.String(), Mode: modeProto(p.Mode), OnlyOwn: p.Conditions.OnlyOwn,
		MinConfidence: p.Conditions.MinConfidence, UpdatedAt: timestamppb.New(p.UpdatedAt)}
	out.ActionKind, out.Risk, out.Surface, out.TokenId = subjectProto(p.Kind, p.Class, p.Surface, p.TokenID)
	if p.Conditions.MaxAmount != "" {
		out.MaxAmount = &commonv1.Money{Amount: p.Conditions.MaxAmount, Currency: "EUR"}
	}
	return out
}

func subjectProto(kind string, class Risk, surface string, token *uuid.UUID) (*string, *agentv1.Risk, *agentv1.Surface, *string) {
	var k, t *string
	var r *agentv1.Risk
	var sf *agentv1.Surface
	if kind != "" {
		k = &kind
	}
	if class != "" {
		x := riskProto(class)
		r = &x
	}
	if surface != "" {
		x := surfaceProto(surface)
		sf = &x
	}
	if token != nil {
		x := token.String()
		t = &x
	}
	return k, r, sf, t
}

func conditionsProto(c Conditions) (*structpb.Struct, error) {
	m := map[string]any{}
	if c.MaxAmount != "" {
		m["max_amount"] = c.MaxAmount
	}
	if c.OnlyOwn {
		m["only_own"] = true
	}
	if c.MinConfidence != nil {
		m["min_confidence"] = *c.MinConfidence
	}
	return structpb.NewStruct(m)
}

func surfaceProto(s string) agentv1.Surface {
	switch s {
	case SurfaceMCP:
		return agentv1.Surface_SURFACE_MCP
	case SurfaceChat:
		return agentv1.Surface_SURFACE_CHAT
	case SurfaceSchedule:
		return agentv1.Surface_SURFACE_SCHEDULE
	}
	return agentv1.Surface_SURFACE_UNSPECIFIED
}

func surfaceName(s agentv1.Surface) string {
	switch s {
	case agentv1.Surface_SURFACE_MCP:
		return SurfaceMCP
	case agentv1.Surface_SURFACE_CHAT:
		return SurfaceChat
	case agentv1.Surface_SURFACE_SCHEDULE:
		return SurfaceSchedule
	}
	return ""
}

var riskProtos = map[Risk]agentv1.Risk{RiskR: agentv1.Risk_RISK_R, RiskP: agentv1.Risk_RISK_P, RiskC1: agentv1.Risk_RISK_C1,
	RiskC2: agentv1.Risk_RISK_C2, RiskC3: agentv1.Risk_RISK_C3, RiskX: agentv1.Risk_RISK_X}

func riskProto(r Risk) agentv1.Risk { return riskProtos[r] }

func riskName(r agentv1.Risk) Risk {
	for k, v := range riskProtos {
		if v == r {
			return k
		}
	}
	return ""
}

func modeProto(m Mode) agentv1.Mode {
	switch m {
	case ModeAgentApply:
		return agentv1.Mode_MODE_AGENT_APPLY
	case ModeHumanInApp:
		return agentv1.Mode_MODE_HUMAN_IN_APP
	case ModeForbidden:
		return agentv1.Mode_MODE_FORBIDDEN
	}
	return agentv1.Mode_MODE_UNSPECIFIED
}

func modeName(m agentv1.Mode) Mode {
	switch m {
	case agentv1.Mode_MODE_AGENT_APPLY:
		return ModeAgentApply
	case agentv1.Mode_MODE_HUMAN_IN_APP:
		return ModeHumanInApp
	case agentv1.Mode_MODE_FORBIDDEN:
		return ModeForbidden
	}
	return ""
}

// ModesFromDefaults turns the tool registry's defaults (gen/go/lhtools.ActionDefaults' modes) into
// UseDefaultModes' map.
func ModesFromDefaults(m map[string]agentv1.Mode) map[string]Mode {
	out := map[string]Mode{}
	for k, v := range m {
		if mode := modeName(v); mode != "" {
			out[k] = mode
		}
	}
	return out
}
