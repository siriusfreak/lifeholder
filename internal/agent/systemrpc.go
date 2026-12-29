package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SystemRPC is lifeholder.agent.v1.AgentScheduleService and AgentInstructionService («Система →
// Агенты → Расписания, Постоянные инструкции») over Service.
type SystemRPC struct{ svc *Service }

var (
	_ agentv1connect.AgentScheduleServiceHandler    = (*SystemRPC)(nil)
	_ agentv1connect.AgentInstructionServiceHandler = (*SystemRPC)(nil)
)

// NewSystemRPC builds the services.
func NewSystemRPC(svc *Service) *SystemRPC { return &SystemRPC{svc: svc} }

// Register adds both services to server.
func (h *SystemRPC) Register(server *connect.Server) {
	agentv1connect.RegisterAgentScheduleServiceHandler(server, h)
	agentv1connect.RegisterAgentInstructionServiceHandler(server, h)
}

func sysError(err error) error {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_NOT_OWNER, err.Error()).WithCause(err)
	case errors.Is(err, ErrStale):
		return apperr.Conflict.WithMessage(err.Error()).WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.Invalid.WithMessage(err.Error()).WithCause(err)
	}
	return err
}

func idOf(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil || len(s) != 36 {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func strID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

var runStatus = map[string]agentv1.ScheduleRunStatus{RunRunning: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_RUNNING,
	RunDone: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_DONE, RunWaiting: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_WAITING,
	RunBudget: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_BUDGET, RunFailed: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_FAILED,
	RunSuperseded: agentv1.ScheduleRunStatus_SCHEDULE_RUN_STATUS_SUPERSEDED}

func runProto(r ScheduleRun) *agentv1.ScheduleRun {
	out := &agentv1.ScheduleRun{Id: r.ID.String(), ScheduleId: r.ScheduleID.String(), Status: runStatus[r.Status], ErrorCode: r.ErrorCode,
		ConversationId: strID(r.ConversationID), PlanIds: make([]string, len(r.PlanIDs)), Plans: int32(r.Plans), Calls: int32(r.Calls),
		Steps: int32(r.Steps), Tokens: int32(r.Tokens), StartedAt: timestamppb.New(r.StartedAt), FinishedAt: ts(r.FinishedAt)}
	for i, id := range r.PlanIDs {
		out.PlanIds[i] = id.String()
	}
	return out
}

func scheduleProto(s Schedule) *agentv1.AgentSchedule {
	out := &agentv1.AgentSchedule{Id: s.ID.String(), Name: s.Name, Prompt: s.Prompt, Rrule: s.RRule, Tz: s.TZ, Paused: s.Paused,
		AllowMail: s.AllowMail, TokenBudget: int32(s.TokenBudget), MaxSteps: int32(s.MaxSteps), MaxPlans: int32(s.MaxPlans),
		NextRunAt: ts(s.NextRunAt), LastRunAt: ts(s.LastRunAt), CreatedAt: timestamppb.New(s.CreatedAt)}
	if s.LastRun != nil {
		out.LastRun = runProto(*s.LastRun)
	}
	return out
}

func scheduleInput(in *agentv1.ScheduleInput) ScheduleInput {
	return ScheduleInput{Name: in.GetName(), Prompt: in.GetPrompt(), RRule: in.GetRrule(), TZ: in.GetTz(), Paused: in.GetPaused(),
		AllowMail: in.GetAllowMail(), TokenBudget: int(in.GetTokenBudget()), MaxSteps: int(in.GetMaxSteps()), MaxPlans: int(in.GetMaxPlans())}
}

// ListSchedules implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) ListSchedules(ctx context.Context, _ *agentv1.ListSchedulesRequest) (*agentv1.ListSchedulesResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	items, err := h.svc.ListSchedules(ctx, sc)
	if err != nil {
		return nil, sysError(err)
	}
	out := &agentv1.ListSchedulesResponse{Items: make([]*agentv1.AgentSchedule, len(items))}
	for i, s := range items {
		out.Items[i] = scheduleProto(s)
	}
	return out, nil
}

// CreateSchedule implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) CreateSchedule(ctx context.Context, req *agentv1.CreateScheduleRequest) (*agentv1.CreateScheduleResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	s, err := h.svc.CreateSchedule(ctx, sc, scheduleInput(req.GetSchedule()))
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.CreateScheduleResponse{Schedule: scheduleProto(s)}, nil
}

// UpdateSchedule implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) UpdateSchedule(ctx context.Context, req *agentv1.UpdateScheduleRequest) (*agentv1.UpdateScheduleResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	s, err := h.svc.UpdateSchedule(ctx, sc, id, scheduleInput(req.GetSchedule()))
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.UpdateScheduleResponse{Schedule: scheduleProto(s)}, nil
}

// DeleteSchedule implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) DeleteSchedule(ctx context.Context, req *agentv1.DeleteScheduleRequest) (*agentv1.DeleteScheduleResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteSchedule(ctx, sc, id); err != nil {
		return nil, sysError(err)
	}
	return &agentv1.DeleteScheduleResponse{}, nil
}

// RunScheduleNow implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) RunScheduleNow(ctx context.Context, req *agentv1.RunScheduleNowRequest) (*agentv1.RunScheduleNowResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	s, err := h.svc.RunScheduleNow(ctx, sc, id)
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.RunScheduleNowResponse{Schedule: scheduleProto(s)}, nil
}

// ListScheduleRuns implements agentv1connect.AgentScheduleServiceHandler.
func (h *SystemRPC) ListScheduleRuns(ctx context.Context, req *agentv1.ListScheduleRunsRequest) (*agentv1.ListScheduleRunsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("schedule_id", req.GetScheduleId())
	if err != nil {
		return nil, err
	}
	offset := 0
	if t := req.GetPageToken(); t != "" {
		b, derr := base64.RawURLEncoding.DecodeString(t)
		n, cerr := strconv.Atoi(string(b))
		if derr != nil || cerr != nil || n < 0 {
			return nil, apperr.Field("page_token", "lifeholder.page_token", "must be a page token from a previous response")
		}
		offset = n
	}
	items, total, err := h.svc.ListScheduleRuns(ctx, sc, id, offset, page.Size(req.GetPageSize()))
	if err != nil {
		return nil, sysError(err)
	}
	out := &agentv1.ListScheduleRunsResponse{Items: make([]*agentv1.ScheduleRun, len(items)), Page: &commonv1.PageInfo{TotalSize: int32(total)}}
	for i, r := range items {
		out.Items[i] = runProto(r)
	}
	if offset+len(items) < total {
		out.Page.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset + len(items))))
	}
	return out, nil
}

func visProto(v scope.Visibility) commonv1.Visibility {
	if v == scope.Household {
		return commonv1.Visibility_VISIBILITY_HOUSEHOLD
	}
	return commonv1.Visibility_VISIBILITY_PRIVATE
}

func instructionProto(in Instruction) *agentv1.AgentInstruction {
	return &agentv1.AgentInstruction{Id: in.ID.String(), No: int32(in.No), Text: in.Text, Visibility: visProto(in.Visibility),
		Active: in.Active, Version: int32(in.Version), Mine: in.Mine, OwnerName: in.OwnerName, EditedByName: in.EditedByName,
		EditedByMe: in.EditedByMe, UpdatedAt: timestamppb.New(in.UpdatedAt), Uses: int32(in.Uses),
		AcceptedVersion: int32(in.AcceptedVersion), AcceptedText: in.AcceptedText, AcceptedActive: in.AcceptedActive, Pending: in.Pending}
}

// ListInstructions implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) ListInstructions(ctx context.Context, _ *agentv1.ListInstructionsRequest) (*agentv1.ListInstructionsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	items, err := h.svc.ListInstructions(ctx, sc)
	if err != nil {
		return nil, sysError(err)
	}
	out := &agentv1.ListInstructionsResponse{Items: make([]*agentv1.AgentInstruction, len(items))}
	for i, in := range items {
		out.Items[i] = instructionProto(in)
	}
	return out, nil
}

// GetInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) GetInstruction(ctx context.Context, req *agentv1.GetInstructionRequest) (*agentv1.GetInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in, vs, us, err := h.svc.GetInstruction(ctx, sc, id)
	if err != nil {
		return nil, sysError(err)
	}
	out := &agentv1.GetInstructionResponse{Instruction: instructionProto(in), Versions: make([]*agentv1.InstructionVersion, len(vs)),
		Uses: make([]*agentv1.InstructionUse, len(us))}
	for i, v := range vs {
		out.Versions[i] = &agentv1.InstructionVersion{Version: int32(v.Version), Text: v.Text, Active: v.Active, ByName: v.ByName,
			ByMe: v.ByMe, At: timestamppb.New(v.At)}
	}
	for i, u := range us {
		out.Uses[i] = &agentv1.InstructionUse{Version: int32(u.Version), ConversationId: strID(u.ConversationID), RunId: strID(u.RunID),
			ScheduleName: u.ScheduleName, ConversationTitle: u.ConversationTitle, At: timestamppb.New(u.At)}
	}
	return out, nil
}

// CreateInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) CreateInstruction(ctx context.Context, req *agentv1.CreateInstructionRequest) (*agentv1.CreateInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	vis := scope.Private
	if req.GetVisibility() == commonv1.Visibility_VISIBILITY_HOUSEHOLD {
		vis = scope.Household
	}
	active := true
	if req.Active != nil {
		active = req.GetActive()
	}
	in, err := h.svc.CreateInstruction(ctx, sc, req.GetText(), vis, active)
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.CreateInstructionResponse{Instruction: instructionProto(in)}, nil
}

// UpdateInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) UpdateInstruction(ctx context.Context, req *agentv1.UpdateInstructionRequest) (*agentv1.UpdateInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in, err := h.svc.UpdateInstruction(ctx, sc, id, req.Text, req.Active)
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.UpdateInstructionResponse{Instruction: instructionProto(in)}, nil
}

// RevertInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) RevertInstruction(ctx context.Context, req *agentv1.RevertInstructionRequest) (*agentv1.RevertInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in, err := h.svc.RevertInstruction(ctx, sc, id, int(req.GetVersion()))
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.RevertInstructionResponse{Instruction: instructionProto(in)}, nil
}

// DeleteInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) DeleteInstruction(ctx context.Context, req *agentv1.DeleteInstructionRequest) (*agentv1.DeleteInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteInstruction(ctx, sc, id); err != nil {
		return nil, sysError(err)
	}
	return &agentv1.DeleteInstructionResponse{}, nil
}

// AcceptInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) AcceptInstruction(ctx context.Context, req *agentv1.AcceptInstructionRequest) (*agentv1.AcceptInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in, err := h.svc.AcceptInstruction(ctx, sc, id, int(req.GetVersion()))
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.AcceptInstructionResponse{Instruction: instructionProto(in)}, nil
}

// RejectInstruction implements agentv1connect.AgentInstructionServiceHandler.
func (h *SystemRPC) RejectInstruction(ctx context.Context, req *agentv1.RejectInstructionRequest) (*agentv1.RejectInstructionResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sysError(err)
	}
	id, err := idOf("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in, err := h.svc.RejectInstruction(ctx, sc, id, int(req.GetVersion()))
	if err != nil {
		return nil, sysError(err)
	}
	return &agentv1.RejectInstructionResponse{Instruction: instructionProto(in)}, nil
}
