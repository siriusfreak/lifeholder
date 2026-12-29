package jobctl

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ToolRunJob is the operator tool over the allow-list.
const ToolRunJob = "run_job"

// RunJobIn is run_job's input.
type RunJobIn struct {
	Job  string `json:"job" jsonschema:"the run to start, one of the names listed in this tool's description"`
	Year int    `json:"year,omitempty" jsonschema:"tax or payroll year, for runs that take one"`
	ID   string `json:"id,omitempty" jsonschema:"record id (a document, an IBKR connection), for runs that take one"`
}

// RunJobOut is run_job's result.
type RunJobOut struct {
	Job string `json:"job"`
	Result
	Note string `json:"note"`
}

// Tool is run_job: start one allow-listed run for the caller (their own scoped jobs only).
func (s *Set) Tool() (agenttools.Tool, error) {
	var b strings.Builder
	b.WriteString("Starts one of the person's own background runs now (re-sync, re-match, re-parse, re-evaluate). " +
		"A run already queued and not finished is not queued twice (deduplicated: true). Runs: ")
	for i, n := range s.names {
		t := s.byName[n]
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(n)
		switch t.Needs {
		case NeedsYear:
			b.WriteString(" {year}")
		case NeedsOptionalYear:
			b.WriteString(" {year?}")
		case NeedsID:
			b.WriteString(" {id}")
		case NeedsOptionalID:
			b.WriteString(" {id?}")
		}
		if t.Summary != "" {
			b.WriteString(" — " + t.Summary)
		}
	}
	b.WriteString(". Queued runs: check the outcome later with system_status; a run that answers queued false " +
		"with a detail ran now and the detail is its outcome.")
	return agenttools.NewOp(ToolRunJob, b.String(), agenttools.OpSpec{Scope: agenttools.ScopeJobsRun},
		func(ctx context.Context, sc scope.Scope, in RunJobIn) (RunJobOut, error) {
			a := Args{Year: in.Year}
			if in.ID != "" {
				id, err := uuid.Parse(in.ID)
				if err != nil {
					return RunJobOut{}, fmt.Errorf("%w: id", ErrArgs)
				}
				a.ID = id
			}
			res, err := s.Run(ctx, sc, in.Job, a, agenttools.MailAllowed(ctx))
			if err != nil {
				return RunJobOut{}, err
			}
			return RunJobOut{Job: in.Job, Result: res, Note: runNote(res)}, nil
		})
}

// runNote tells the model what the result means: a run done synchronously (its detail is the
// outcome), one that found nothing to do, a duplicate, or a queued one to check later.
func runNote(res Result) string {
	switch {
	case res.Deduplicated:
		return "An identical run is already queued and not finished; nothing new was queued."
	case !res.Queued && res.Detail != nil:
		return "Ran now; detail has the outcome. Nothing was queued."
	case !res.Queued:
		return "Nothing to run: nothing was queued."
	case len(res.JobIDs) == 0:
		return "Queued; it runs in the background (no job ids to follow). Use system_status later to see whether it succeeded."
	}
	return "Queued; it runs in the background. Use system_status to see whether it succeeded."
}
