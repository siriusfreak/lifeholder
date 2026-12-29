package rpc

import (
	"context"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/history"
)

// MCPLabelPrefix starts the run label of an MCP client's call on the Agent server ("mcp
// /lifeholder.tasks.v1.TasksAgentService/PlanTaskUpdate"): the history view reads a label that
// starts with "mcp" as the MCP client's, as it does for history.MCP's plain "mcp".
const MCPLabelPrefix = "mcp "

// History attributes the Public server's writes (lh_history, §9.55). Over HTTP history.Middleware
// has already made the person's actor with a fresh run; the call keeps its kind and run, and the
// label becomes the procedure (/lifeholder.<area>.v1.<X>Service/<Method>, which the history view
// reads as the area and the kind of edit). kinds names the procedures whose writes are not the
// person's own (CommitImport → history.Import): the REST middleware learns that from
// /api/…/imports, which RPC paths do not have. A call without an actor is the person's with a
// fresh run.
func History(kinds map[string]history.Kind) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			kind, run := history.User, uuid.Nil
			if a, ok := history.From(ctx); ok {
				kind, run = a.Kind, a.RunID
			} else {
				run = newRun()
			}
			return next(history.With(ctx, actorFor(kinds, spec.Procedure, kind, run)), spec, stream)
		}
	}
}

// AgentHistory attributes the Agent server's writes. An MCP client's call keeps the actor and run
// history.MCP made, labelled MCPLabelPrefix + the procedure. Every other call is the agent's own
// with a fresh run, whatever actor the context already holds: the assistant's turn runs on the
// chat request's context, whose actor is the person's, and the agent's writes must not read as
// theirs.
func AgentHistory(kinds map[string]history.Kind) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if a, ok := history.From(ctx); ok && a.Kind == history.MCPClient {
				return next(history.With(ctx, history.New(a.Kind, a.RunID, MCPLabelPrefix+spec.Procedure)), spec, stream)
			}
			return next(history.With(ctx, actorFor(kinds, spec.Procedure, history.Agent, newRun())), spec, stream)
		}
	}
}

func actorFor(kinds map[string]history.Kind, procedure string, kind history.Kind, run uuid.UUID) history.Actor {
	if k, set := kinds[procedure]; set {
		kind = k
	}
	return history.New(kind, run, procedure)
}

func newRun() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}
	return id
}
