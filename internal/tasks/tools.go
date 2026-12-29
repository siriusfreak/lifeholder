package tasks

import (
	"context"
	"time"

	"connectrpc.com/connect/v2"

	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the TasksAgentService (ARCH-V2 R0.6): list_tasks and plan_task_update, generated
// from tasks_agent.proto with the names, descriptions and arguments MCP clients have always used.
// It is registered on the in-process Agent server only and calls the same use cases as the page.
type AgentServer struct {
	svc *Service
	// planner records plan_task_update plans (§9.67); nil answers Unimplemented.
	planner agenttools.Planner
}

var _ tasksv1connect.TasksAgentServiceHandler = (*AgentServer)(nil)

// Lister is the part of Service list_tasks needs.
type Lister interface {
	List(ctx context.Context, sc scope.Scope, f ListFilter) ([]Task, error)
}

// ListTasks implements tasksv1connect.TasksAgentServiceHandler: list_tasks, which sees what the
// user sees (RLS).
func (a *AgentServer) ListTasks(ctx context.Context, req *tasksv1.TasksAgentServiceListTasksRequest) (*tasksv1.TasksAgentServiceListTasksResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	out, err := listForAgent(ctx, a.svc, sc, req.GetClosed(), int(req.GetLimit()))
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

func listForAgent(ctx context.Context, l Lister, s scope.Scope, closed bool, limit int) (*tasksv1.TasksAgentServiceListTasksResponse, error) {
	if limit <= 0 {
		limit = 20
	}
	items, err := l.List(ctx, s, ListFilter{Scope: ListAll, Open: !closed, Limit: min(limit, 50)})
	if err != nil {
		return nil, err
	}
	out := &tasksv1.TasksAgentServiceListTasksResponse{Tasks: make([]*tasksv1.AgentTask, len(items))}
	for i, t := range items {
		tt := &tasksv1.AgentTask{Ref: refs.Key{Kind: SubjectKind, ID: t.ID}.String(), Title: t.Title, Status: string(t.Status),
			Shared: t.Visibility == scope.Household, Mine: t.OwnerID == s.UserID}
		if t.Due != nil {
			d := t.Due.Format(time.DateOnly)
			tt.Due = &d
		}
		if t.SourceKind != "" {
			src := refs.Key{Kind: t.SourceKind, ID: t.SourceID}.String()
			tt.Source = &src
		}
		out.Tasks[i] = tt
	}
	return out, nil
}

// PlanTaskUpdate implements tasksv1connect.TasksAgentServiceHandler: plan_task_update records the
// plan with its dry-run preview; nothing changes until it is applied.
func (a *AgentServer) PlanTaskUpdate(ctx context.Context, req *tasksv1.TasksAgentServicePlanTaskUpdateRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanUpdate+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	items := make([]PlanTaskItem, len(req.GetItems()))
	for i, it := range req.GetItems() {
		items[i] = PlanTaskItem{ID: it.GetId(), Op: it.GetOp(), Until: it.GetUntil()}
	}
	params, summary, err := planUpdate(ctx, a.svc, sc, items)
	if err != nil {
		return nil, rpcError(err)
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionUpdate, params, summary)
	if err != nil {
		return nil, rpcError(err)
	}
	return agenttools.PlanProto(out)
}
