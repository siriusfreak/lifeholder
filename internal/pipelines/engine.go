package pipelines

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/pipelines/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the scoped database port; the engine never needs the system role: rules are found in the
// event owner's scope and run in the rule owner's.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter is satisfied by *river.Client[pgx.Tx] (and jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Event kinds this module publishes (UI invalidation; rules cannot trigger on them).
const (
	KindRuleChanged = "pipeline.rule_changed"
	KindRunRecorded = "pipeline.run_recorded"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindRuleChanged, SubjectKind: SubjectRule, Description: "a rule was created, changed, switched or deleted"},
		{Kind: KindRunRecorded, SubjectKind: SubjectRun, Description: "a rule matched, failed or was loop-cut"},
	}
}

// RunArgs runs one rule against one event in the rule owner's scope (§9.2: args carry rule, event
// and acting user only). Unique by args, so a retried dispatch does not double the work.
type RunArgs struct {
	jobs.ScopedArgs
	RuleID  uuid.UUID `json:"rule_id"`
	EventID uuid.UUID `json:"event_id"`
}

// Kind implements river.JobArgs.
func (RunArgs) Kind() string { return "pipelines.run_rule" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// engine holds what both the dispatcher hook and the worker need. compiler and actions are set by
// Module.Bind, before River starts.
type engine struct {
	db        DB
	jobs      Inserter
	publisher events.Publisher
	clock     clock.Clock
	logger    *slog.Logger
	compiler  *Compiler
	actions   ActionCatalog
	seeds     *seeder
}

func (en *engine) ready() error {
	if en.compiler == nil || en.actions == nil {
		return ErrNotBound
	}
	return nil
}

// Handler is the rules engine's events.Handler: the dispatcher calls it in the event owner's job,
// and it enqueues one RunArgs per enabled rule that sees the event.
type Handler struct{ en *engine }

var _ events.Handler = Handler{}

// Name implements events.Handler.
func (Handler) Name() string { return "pipelines" }

// HandleEvent implements events.Handler.
func (h Handler) HandleEvent(ctx context.Context, e events.Event) error {
	en := h.en
	if err := en.ready(); err != nil {
		return err
	}
	if e.Depth >= events.MaxDepth || !triggerable(e.Kind) {
		return nil // the dispatcher already loop-cuts; pipeline events never trigger rules
	}
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	if err := en.seeds.ensure(ctx, owner); err != nil {
		return err
	}
	return en.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		targets, err := matchingRules(ctx, tx, e.Kind, e.OwnerID, e.Visibility)
		if err != nil {
			return err
		}
		for _, t := range targets {
			args := RunArgs{ScopedArgs: jobs.ScopedArgs{UserID: t.owner, HouseholdID: e.HouseholdID}, RuleID: t.id, EventID: e.ID}
			if _, err := en.jobs.InsertTx(ctx, tx, args, nil); err != nil {
				return fmt.Errorf("enqueue rule run: %w", err)
			}
		}
		return nil
	})
}

// RunWorker evaluates one rule for one event and records the run.
type RunWorker struct {
	river.WorkerDefaults[RunArgs]
	en *engine
}

// Timeout implements river.Worker.
func (*RunWorker) Timeout(*river.Job[RunArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *RunWorker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	en := w.en
	if err := en.ready(); err != nil {
		return err
	}
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	var r Rule
	var e events.Event
	var done bool
	err = en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		if r, err = getRule(ctx, tx, job.Args.RuleID); err != nil {
			return err
		}
		if e, err = events.Load(ctx, tx, job.Args.EventID); err != nil {
			return err
		}
		done, err = runExists(ctx, tx, r.ID, e.ID)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, events.ErrEventNotFound) {
		return river.JobCancel(err) // rule deleted, or the event is not visible to the rule owner
	}
	if err != nil {
		return err
	}
	if done || !r.Enabled || r.OwnerID != s.UserID || !r.sees(e.OwnerID, e.Visibility) {
		return nil
	}
	return en.run(ctx, s, r, e)
}

// run evaluates r for e in the rule owner's scope s and records the outcome.
func (en *engine) run(ctx context.Context, s scope.Scope, r Rule, e events.Event) error {
	if e.Depth >= events.MaxDepth {
		en.logger.WarnContext(ctx, "loop_cut", "rule_id", r.ID, "event_id", e.ID, "depth", e.Depth)
		return en.record(ctx, s, r, e, RunLoopCut, "event chain too deep", nil)
	}
	cp, err := en.compiler.Compile(r.Draft())
	if err != nil {
		// The trigger kind or an action went away since the rule was saved.
		return en.record(ctx, s, r, e, RunFailed, err.Error(), nil)
	}
	facts, err := en.facts(ctx, s, cp, e.SubjectID)
	if err != nil {
		return err
	}
	matched, steps, err := cp.evaluate(en.compiler.env(cp, e, r.OwnerID, facts, en.clock.Now()), en.actions)
	switch {
	case err != nil:
		return en.record(ctx, s, r, e, RunFailed, err.Error(), nil)
	case !matched:
		return nil
	}
	return en.record(ctx, s, r, e, RunMatched, "", steps)
}

func (en *engine) facts(ctx context.Context, s scope.Scope, cp *compiled, subject uuid.UUID) (map[string]any, error) {
	if !cp.needFacts {
		return nil, nil
	}
	f, err := en.compiler.facts[cp.subject].Facts(ctx, s, subject)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return f, err
}

// record writes the run, its proposals (auto-approved ones with their actions job) and the run
// event in one transaction; a run that already exists makes it a no-op.
func (en *engine) record(ctx context.Context, s scope.Scope, r Rule, e events.Event, status RunStatus, msg string, rendered []Rendered) error {
	runID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	steps := make([]RunStep, len(rendered))
	for i, st := range rendered {
		steps[i] = RunStep{Action: st.Action, ProposalID: uuid.New(), Auto: st.Auto}
	}
	return en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		inserted, err := insertRun(ctx, tx, s, newRun{id: runID, rule: r, status: status, err: msg, steps: steps,
			event: eventRef{id: e.ID, kind: e.Kind, subjectKind: e.SubjectKind, subjectID: e.SubjectID}})
		if err != nil || !inserted {
			return err
		}
		for i, st := range rendered {
			id := steps[i].ProposalID
			if err := insertProposal(ctx, tx, s, id, r.Visibility, st, actions.OriginRule, originRef(runID), st.Auto); err != nil {
				return err
			}
			if st.Auto {
				if _, err := en.jobs.InsertTx(ctx, tx, actions.ExecuteArgs{ScopedArgs: jobs.Scoped(s), ProposalID: id}, nil); err != nil {
					return err
				}
			}
		}
		return en.publisher.Publish(ctx, tx, events.Event{Kind: KindRunRecorded, SubjectKind: SubjectRun, SubjectID: runID,
			OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: r.Visibility, Origin: "system"}.CausedBy(e))
	})
}

// Causes implements port.Causes for actions executed from rule runs.
type Causes struct{}

var _ port.Causes = Causes{}

// CauseOf implements port.Causes.
func (Causes) CauseOf(ctx context.Context, tx pgx.Tx, proposal uuid.UUID) (port.Cause, bool, error) {
	id, corr, depth, err := causeOf(ctx, tx, proposal)
	if errors.Is(err, ErrNotFound) {
		return port.Cause{}, false, nil
	}
	if err != nil {
		return port.Cause{}, false, err
	}
	return port.Cause{EventID: id, CorrelationID: corr, Depth: depth}, true, nil
}
