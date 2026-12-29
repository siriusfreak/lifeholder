package actions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	actionsv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1/actionsv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is the ActionsService of the web app (the «Решения» queue) over Proposals; the REST
// routes of http.go stay for the clients of today.
type RPCServer struct{ p *Proposals }

var _ actionsv1connect.ActionsServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(p *Proposals) *RPCServer { return &RPCServer{p: p} }

// rpcError gives the service's errors their catalogue codes; anything else is internal.
func rpcError(err error) error {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_NOT_OWNER, "not allowed for this member").WithCause(err)
	case errors.Is(err, ErrConflict):
		return apperr.Conflict.WithMessage("the decision is not in a state that allows this").WithCause(err)
	case errors.Is(err, ErrNeedsApproval):
		return apperr.New(commonv1.AppError_APP_ERROR_NEEDS_APPROVAL, "").WithCause(err)
	case errors.Is(err, ErrTooMany):
		return apperr.New(commonv1.AppError_APP_ERROR_TOO_MANY, "too many").WithCause(err)
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrUnknownKind):
		return apperr.New(commonv1.AppError_APP_ERROR_INVALID, err.Error()).WithCause(err)
	}
	return err
}

func parseUUID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil || len(s) != 36 {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func pageOffset(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, apperr.Field("page_token", "lifeholder.page_token", "must be a page token from a previous response")
	}
	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0, apperr.Field("page_token", "lifeholder.page_token", "must be a page token from a previous response")
	}
	return n, nil
}

func pageToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

// ListDecisions implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) ListDecisions(ctx context.Context, req *actionsv1.ListDecisionsRequest) (*actionsv1.ListDecisionsResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	f := QueueFilter{Decided: req.GetDecided(), Kinds: req.GetKinds(), Limit: page.Size(req.GetPageSize())}
	if f.Offset, err = pageOffset(req.GetPageToken()); err != nil {
		return nil, err
	}
	for _, st := range req.GetStatuses() {
		f.Statuses = append(f.Statuses, Status(protoconv.Short(st)))
	}
	for _, r := range req.GetRiskClasses() {
		f.Risks = append(f.Risks, riskFromProto(r))
	}
	for _, o := range req.GetOrigins() {
		f.Origins = append(f.Origins, Origin(protoconv.Short(o)))
	}
	if v := req.GetSessionId(); v != "" {
		if f.SessionID, err = parseUUID("session_id", v); err != nil {
			return nil, err
		}
	}
	switch req.GetWhose() {
	case actionsv1.Whose_WHOSE_MINE:
		f.Whose = WhoseMine
	case actionsv1.Whose_WHOSE_SPOUSE:
		f.Whose = WhoseSpouse
	}
	group := GroupNone
	switch req.GetGroupBy() {
	case actionsv1.GroupBy_GROUP_BY_SESSION:
		group = GroupSession
	case actionsv1.GroupBy_GROUP_BY_KIND:
		group = GroupKind
	case actionsv1.GroupBy_GROUP_BY_RISK:
		group = GroupRisk
	}
	q, err := h.p.ListDecisions(ctx, s, f, group)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &actionsv1.ListDecisionsResponse{Total: int32(q.Total), ByRisk: riskCounts(q.ByRisk)}
	for _, d := range q.Items {
		pd, err := decisionToProto(d, s)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, pd)
	}
	for _, g := range q.Groups {
		out.Groups = append(out.Groups, &actionsv1.DecisionGroup{Key: g.Key, Count: int32(g.Count), ByRisk: riskCounts(g.ByRisk),
			Batchable: int32(g.Batchable), Surface: surfaceToProto(g.Surface), ClientLabel: g.Label, IsMine: g.Mine})
	}
	next := ""
	if q.HasMore {
		next = pageToken(f.Offset + len(q.Items))
	}
	out.Page = page.Info(next, q.Total, false)
	return out, nil
}

// GetDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) GetDecision(ctx context.Context, req *actionsv1.GetDecisionRequest) (*actionsv1.GetDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.GetDecisionResponse{Decision: d}, nil
}

func (h *RPCServer) decision(ctx context.Context, s scope.Scope, id uuid.UUID) (*actionsv1.Decision, error) {
	d, err := h.p.GetDecision(ctx, s, id)
	if err != nil {
		return nil, rpcError(err)
	}
	return decisionToProto(d, s)
}

func target(ctx context.Context, raw string) (scope.Scope, uuid.UUID, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return scope.Scope{}, uuid.Nil, rpcError(err)
	}
	id, err := parseUUID("id", raw)
	if err != nil {
		return scope.Scope{}, uuid.Nil, err
	}
	return s, id, nil
}

// CountDecisions implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) CountDecisions(ctx context.Context, _ *actionsv1.CountDecisionsRequest) (*actionsv1.CountDecisionsResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	c, err := h.p.CountOpen(ctx, s)
	if err != nil {
		return nil, rpcError(err)
	}
	return &actionsv1.CountDecisionsResponse{Total: int32(c.Total), ByRisk: riskCounts(c.ByRisk), SecondApprovals: int32(c.Spouse)}, nil
}

// ApproveDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) ApproveDecision(ctx context.Context, req *actionsv1.ApproveDecisionRequest) (*actionsv1.ApproveDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if _, err := h.p.Approve(ctx, s, id); err != nil {
		return nil, rpcError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.ApproveDecisionResponse{Decision: d}, nil
}

// RejectDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) RejectDecision(ctx context.Context, req *actionsv1.RejectDecisionRequest) (*actionsv1.RejectDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if _, err := h.p.RejectNote(ctx, s, id, req.GetNote()); err != nil {
		return nil, noteError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.RejectDecisionResponse{Decision: d}, nil
}

// noteError reports a refused note on its field.
func noteError(err error) error {
	if errors.Is(err, ErrInvalid) && strings.Contains(err.Error(), "note") {
		return apperr.Field("note", "lifeholder.note", "at most 500 characters and no links")
	}
	return rpcError(err)
}

// EditDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) EditDecision(ctx context.Context, req *actionsv1.EditDecisionRequest) (*actionsv1.EditDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	params, err := req.GetParams().MarshalJSON()
	if err != nil {
		return nil, apperr.Field("params", "required", "params must be a JSON object")
	}
	pr, err := h.p.EditParams(ctx, s, id, params)
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			return nil, apperr.Under("params", apperr.Field("", "lifeholder.params", err.Error()))
		}
		return nil, rpcError(err)
	}
	d, err := h.decision(ctx, s, pr.ID)
	if err != nil {
		return nil, err
	}
	return &actionsv1.EditDecisionResponse{Decision: d}, nil
}

// BatchApproveDecisions implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) BatchApproveDecisions(ctx context.Context, req *actionsv1.BatchApproveDecisionsRequest) (*actionsv1.BatchApproveDecisionsResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ids := make([]uuid.UUID, 0, len(req.GetIds()))
	for i, raw := range req.GetIds() {
		id, err := parseUUID("ids["+strconv.Itoa(i)+"]", raw)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	res, err := h.p.BatchApprove(ctx, s, ids)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &actionsv1.BatchApproveDecisionsResponse{}
	for _, r := range res {
		out.Results = append(out.Results, &actionsv1.BatchResult{Id: r.ID.String(), Status: statusToProto(r.Status), Error: r.Error})
	}
	return out, nil
}

// ObjectDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) ObjectDecision(ctx context.Context, req *actionsv1.ObjectDecisionRequest) (*actionsv1.ObjectDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if err := h.p.Object(ctx, s, id, req.GetNote()); err != nil {
		return nil, noteError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.ObjectDecisionResponse{Decision: d}, nil
}

// SecondApproveDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) SecondApproveDecision(ctx context.Context, req *actionsv1.SecondApproveDecisionRequest) (*actionsv1.SecondApproveDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if err := h.p.SecondApprove(ctx, s, id); err != nil {
		return nil, rpcError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.SecondApproveDecisionResponse{Decision: d}, nil
}

// VetoDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) VetoDecision(ctx context.Context, req *actionsv1.VetoDecisionRequest) (*actionsv1.VetoDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if err := h.p.Veto(ctx, s, id, req.GetNote()); err != nil {
		return nil, noteError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.VetoDecisionResponse{Decision: d}, nil
}

// RevertDecision implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) RevertDecision(ctx context.Context, req *actionsv1.RevertDecisionRequest) (*actionsv1.RevertDecisionResponse, error) {
	s, id, err := target(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	rep, err := h.p.Revert(ctx, s, id)
	if err != nil {
		return nil, rpcError(err)
	}
	d, err := h.decision(ctx, s, id)
	if err != nil {
		return nil, err
	}
	return &actionsv1.RevertDecisionResponse{Report: reportToProto(&rep), Decision: d}, nil
}

// RevertSession implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) RevertSession(ctx context.Context, req *actionsv1.RevertSessionRequest) (*actionsv1.RevertSessionResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	sid, err := parseUUID("session_id", req.GetSessionId())
	if err != nil {
		return nil, err
	}
	total, each, err := h.p.RevertSession(ctx, s, sid)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &actionsv1.RevertSessionResponse{Report: reportToProto(&total)}
	for _, r := range each {
		out.Results = append(out.Results, &actionsv1.SessionRevertResult{Id: r.ID.String(), Report: reportToProto(&r.Report), Error: r.Error})
	}
	return out, nil
}

// GetApprovalPolicy implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) GetApprovalPolicy(ctx context.Context, _ *actionsv1.GetApprovalPolicyRequest) (*actionsv1.GetApprovalPolicyResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	pol, pending, err := h.p.GetApprovalPolicy(ctx, s)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &actionsv1.GetApprovalPolicyResponse{Policy: approvalPolicyToProto(pol)}
	if pending != nil {
		if out.Pending, err = decisionToProto(*pending, s); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SetApprovalPolicy implements actionsv1connect.ActionsServiceHandler.
func (h *RPCServer) SetApprovalPolicy(ctx context.Context, req *actionsv1.SetApprovalPolicyRequest) (*actionsv1.SetApprovalPolicyResponse, error) {
	s, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	want := ApprovalPolicy{SharedC3: Quorum(protoconv.Short(req.GetSharedC3())), Veto: VetoRule(protoconv.Short(req.GetVeto()))}
	res, err := h.p.SetApprovalPolicy(ctx, s, want)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &actionsv1.SetApprovalPolicyResponse{Policy: approvalPolicyToProto(res.Policy), Applied: res.Applied}
	if res.Plan != nil {
		if out.Decision, err = h.decision(ctx, s, res.Plan.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// --- conversions ---

func approvalPolicyToProto(p ApprovalPolicy) *actionsv1.ApprovalPolicy {
	q, _ := protoconv.Enum[actionsv1.ApprovalQuorum](string(p.SharedC3))
	v, _ := protoconv.Enum[actionsv1.VetoRule](string(p.Veto))
	return &actionsv1.ApprovalPolicy{SharedC3: q, Veto: v}
}

func riskFromProto(r actionsv1.RiskClass) Risk { return Risk(strings.ToUpper(protoconv.Short(r))) }

// RiskToProto is the proto value of a class (unspecified for "" and unknown ones).
func RiskToProto(r Risk) actionsv1.RiskClass {
	v, _ := protoconv.Enum[actionsv1.RiskClass](strings.ToLower(string(r)))
	return v
}

func statusToProto(s Status) actionsv1.DecisionStatus {
	v, _ := protoconv.Enum[actionsv1.DecisionStatus](string(s))
	return v
}

func surfaceToProto(s string) actionsv1.Surface {
	v, _ := protoconv.Enum[actionsv1.Surface](s)
	return v
}

func riskCounts(m map[Risk]int) []*actionsv1.RiskCount {
	out := []*actionsv1.RiskCount{}
	for _, r := range riskOrder {
		if n := m[r]; n > 0 {
			out = append(out, &actionsv1.RiskCount{RiskClass: RiskToProto(r), Count: int32(n)})
		}
	}
	return out
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func reportToProto(r *RevertReport) *actionsv1.RevertReport {
	if r == nil {
		return nil
	}
	out := &actionsv1.RevertReport{Reverted: int32(r.Reverted), NotUndone: slices.Clone(r.NotUndone)}
	if out.NotUndone == nil {
		out.NotUndone = []string{}
	}
	for _, s := range r.Skipped {
		out.Skipped = append(out.Skipped, &actionsv1.Skipped{Ref: s.Ref, Reason: s.Reason})
	}
	return out
}

func diffToProto(rows []DiffRow) []*actionsv1.DiffRow {
	out := make([]*actionsv1.DiffRow, 0, len(rows))
	for _, r := range rows {
		pr := &actionsv1.DiffRow{Entity: r.Entity, Id: r.ID, Label: r.Label, Field: r.Field, Before: r.Before, After: r.After,
			Reason: r.Reason, Shared: r.Shared, FreeText: r.FreeText}
		if k, ok := refs.KindToProto(r.Entity); ok && isUUID(r.ID) {
			pr.Ref = &commonv1.Ref{Kind: k, KindName: r.Entity, Id: r.ID, Label: r.Label, Name: r.Name, Date: r.Date}
			if r.Amount != "" && r.Currency != "" {
				pr.Ref.Amount = &commonv1.Money{Amount: r.Amount, Currency: r.Currency}
			}
		}
		out = append(out, pr)
	}
	return out
}

func decisionToProto(d Decision, s scope.Scope) (*actionsv1.Decision, error) {
	v, _ := protoconv.Enum[actionsv1.Origin](string(d.Origin))
	c, _ := protoconv.Enum[actionsv1.Consent](string(d.Consent))
	a, _ := protoconv.Enum[actionsv1.Approval](string(d.Approval))
	out := &actionsv1.Decision{Id: d.ID.String(), Kind: d.Kind, Status: statusToProto(d.Status), Origin: v,
		Author:  &actionsv1.Author{IsMe: d.Mine, Surface: surfaceToProto(d.Surface), ClientLabel: d.ClientLabel},
		Summary: d.Summary, Diff: diffToProto(d.Diff), DiffRecords: int32(d.DiffRecords), RiskClass: RiskToProto(d.Risk),
		RiskReasons: slices.Clone(d.Reasons), Approval: a, NeedsSecond: d.NeedsSecond, SpouseApproved: d.SpouseApproved,
		Shared: d.Shared, OnlyShared: d.OnlyShared,
		Provenance: &actionsv1.Provenance{ReadUntrusted: d.Provenance.ReadUntrusted, Sources: slices.Clone(d.Provenance.Sources),
			MailTaint: d.Provenance.MailTaint, PrivateSource: d.PrivateSource},
		Cites: slices.Clone(d.Cites), DecidedByMe: d.DecidedBy != nil && *d.DecidedBy == s.UserID,
		DecidedByOther: d.DecidedBy != nil && *d.DecidedBy != s.UserID, Consent: c,
		DecisionNote: d.DecisionNote, Error: d.Error, CreatedAt: timestamppb.New(d.CreatedAt), ExpiresAt: ts(d.ExpiresAt),
		AuthorApprovedAt: ts(d.AuthorApprovedAt), DecidedAt: ts(d.DecidedAt), ExecutedAt: ts(d.ExecutedAt),
		RevertedAt: ts(d.RevertedAt), RevertedByMe: d.RevertedBy != nil && *d.RevertedBy == s.UserID,
		RevertReport: reportToProto(d.RevertReport), BatchBlock: d.BatchBlock,
		Can: &actionsv1.Abilities{Approve: d.Can.Approve, Reject: d.Can.Reject, Edit: d.Can.Edit, Object: d.Can.Object,
			SecondApprove: d.Can.SecondApprove, Veto: d.Can.Veto, Revert: d.Can.Revert},
		ApprovalsNeeded: int32(d.ApprovalsNeeded), ApprovalsGiven: int32(d.ApprovalsGiven), ApprovedBy: []string{}}
	for _, id := range d.ApprovedBy {
		out.ApprovedBy = append(out.ApprovedBy, id.String())
	}
	if out.Provenance.Sources == nil {
		out.Provenance.Sources = []string{}
	}
	if d.SessionID != nil {
		out.SessionId = d.SessionID.String()
	}
	if d.Mine && len(d.Params) > 0 {
		var m map[string]any
		if err := json.Unmarshal(d.Params, &m); err == nil {
			if st, err := structpb.NewStruct(m); err == nil {
				out.Params = st
			}
		}
		var sm map[string]any
		if err := json.Unmarshal(d.ParamsSchema, &sm); err == nil {
			if st, err := structpb.NewStruct(sm); err == nil {
				out.ParamsSchema = st
			}
		}
	}
	for _, r := range d.Reactions {
		k, _ := protoconv.Enum[actionsv1.ReactionKind](r.Kind)
		out.Reactions = append(out.Reactions, &actionsv1.Reaction{Kind: k, Note: r.Note, ByMe: r.Mine, At: timestamppb.New(r.At)})
	}
	return out, nil
}
