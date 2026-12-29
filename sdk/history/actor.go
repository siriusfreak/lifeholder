// Package history attributes writes to who made them (ARCHITECTURE.md §9.55). The trigger
// lh_history() records every change of the watched tables in entity_changes; it learns the actor and
// the run from transaction-local settings that db.SetScope fills from the Actor in the context. The
// context gets its Actor in one place per entry point: Middleware for API requests, MCP for the MCP
// endpoint and ForJob in the jobs middleware, so module code never deals with attribution.
//
// Stability: experimental
package history

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// Kind is who made a change.
type Kind string

const (
	User        Kind = "user"
	Agent       Kind = "agent"
	MCPClient   Kind = "mcp"
	Pipeline    Kind = "pipeline"
	Categorizer Kind = "categorizer"
	Import      Kind = "import"
	System      Kind = "system"
	// Action is an approved proposal (actions.execute): the trigger resolves it to Agent, or to
	// Pipeline for a rule's proposal, from proposed_actions.origin of the run (= the proposal id).
	Action Kind = "action"
)

// Kinds lists the kinds a history row can carry (Action never: the trigger resolves it).
var Kinds = []Kind{User, Agent, MCPClient, Pipeline, Categorizer, Import, System}

// MaxLabel is the longest run label kept (the column's check).
const MaxLabel = 120

// Actor is the writer of a unit of work. RunID groups everything one request, job or proposal
// changed, which is what "revert this run" reverts.
type Actor struct {
	Kind  Kind
	RunID uuid.UUID
	// label is read when a transaction starts: a request learns its route pattern only after the
	// API mux matched it, which is after the middleware ran.
	label func() string
}

// Label is the run's description: a route pattern or a job kind, never content.
func (a Actor) Label() string {
	if a.label == nil {
		return ""
	}
	l := a.label()
	if len(l) > MaxLabel {
		l = l[:MaxLabel]
	}
	return l
}

// New returns an actor with a fixed label.
func New(kind Kind, run uuid.UUID, label string) Actor {
	return Actor{Kind: kind, RunID: run, label: func() string { return label }}
}

type ctxKey struct{}

// With returns ctx carrying a.
func With(ctx context.Context, a Actor) context.Context { return context.WithValue(ctx, ctxKey{}, a) }

// From returns the actor in ctx, if any.
func From(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(ctxKey{}).(Actor)
	return a, ok
}

// Settings are the values db.SetScope writes to lh.actor, lh.run_id and lh.run_label. Without an
// actor all three are empty and the trigger records "system" without a run.
func Settings(ctx context.Context) (kind, run, label string) {
	a, ok := From(ctx)
	if !ok {
		return "", "", ""
	}
	if a.RunID != uuid.Nil {
		run = a.RunID.String()
	}
	return string(a.Kind), run, a.Label()
}

// Middleware marks an API request as the user's own change with a fresh run id. Uploads of bank and
// broker statements are imports. It sits right after authentication in the chain.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := User
		if strings.HasPrefix(r.URL.Path, "/api/finance/imports") || strings.HasPrefix(r.URL.Path, "/api/invest/imports") {
			kind = Import
		}
		// The label reads the request handed on (WithContext copies it), which the API mux matches.
		var inner *http.Request
		a := Actor{Kind: kind, RunID: newRun(), label: func() string { return requestLabel(inner) }}
		inner = r.WithContext(With(r.Context(), a))
		next.ServeHTTP(w, inner)
	})
}

// requestLabel is the matched route pattern ("PATCH /api/finance/transactions/{id}"): the path itself
// may carry ids, the pattern carries none. r is the request the API mux matched (Mount passes the same
// *http.Request down, and ServeMux sets Pattern on it).
func requestLabel(r *http.Request) string {
	if r.Pattern != "" && r.Pattern != "/api/" && r.Pattern != "/" {
		return r.Pattern
	}
	return r.Method
}

// MCP marks requests of the MCP endpoint (a spouse's bearer token, §9.26).
func MCP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := New(MCPClient, newRun(), "mcp")
		next.ServeHTTP(w, r.WithContext(With(r.Context(), a)))
	})
}

// jobNamespace derives a job's run id from its River id, so retries of one job are one run.
var jobNamespace = uuid.MustParse("6b1d3c1e-5f3e-4a0e-9a59-7c2f9d0e2a55")

// JobRun is the run id of River job id.
func JobRun(id int64) uuid.UUID {
	b, _ := json.Marshal(id)
	return uuid.NewSHA1(jobNamespace, b)
}

// ForJob is the actor of a River job: the categoriser, an import, an approved proposal (its run is the
// proposal) or, for everything else, a pipeline. Reverting a proposal is the person's own undo.
func ForJob(kind string, id int64, args []byte) Actor {
	run := JobRun(id)
	k := Pipeline
	switch {
	case kind == "actions.execute":
		k = Action
		if p := proposalID(args); p != uuid.Nil {
			run = p
		}
	case kind == "actions.revert":
		k = User
	case kind == "finance.categorize":
		k = Categorizer
	case isImport(kind):
		k = Import
	}
	return New(k, run, kind)
}

// importKinds are jobs that bring records in from outside (banks, brokers, mail, Drive, scans).
var importKinds = []string{"finance.sync_", "finance.resync_", "invest.ibkr_", "invest.pdf_", "mail.", "drive.",
	"documents.extract", "payroll.parse", "payroll.reparse", "calendar.sync"}

func isImport(kind string) bool {
	for _, p := range importKinds {
		if strings.HasPrefix(kind, p) {
			return true
		}
	}
	return false
}

func proposalID(args []byte) uuid.UUID {
	var a struct {
		ProposalID uuid.UUID `json:"proposal_id"`
	}
	if json.Unmarshal(args, &a) != nil {
		return uuid.Nil
	}
	return a.ProposalID
}

func newRun() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}
	return id
}
