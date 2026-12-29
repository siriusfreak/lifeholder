package payroll

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ParseArgs reads one document as a payslip or certificate, in its owner's scope. Ids only.
type ParseArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
}

// Kind implements river.JobArgs.
func (ParseArgs) Kind() string { return "payroll.parse" }

// InsertOpts implements river.JobArgsWithInsertOpts: the bulk LLM queue (the fallback may call the
// model), unique per document while queued or running; a finished parse may be requested again.
func (ParseArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, MaxAttempts: 4,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// DocumentParser is the part of Service the worker needs.
type DocumentParser interface {
	ParseDocument(ctx context.Context, sc scope.Scope, documentID uuid.UUID) (Result, error)
}

// ParseWorker runs ParseArgs.
type ParseWorker struct {
	river.WorkerDefaults[ParseArgs]
	svc    DocumentParser
	logger *slog.Logger
}

// NewParseWorker builds the worker.
func NewParseWorker(svc DocumentParser, logger *slog.Logger) *ParseWorker {
	return &ParseWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker: the LLM fallback over a two-page text.
func (w *ParseWorker) Timeout(*river.Job[ParseArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *ParseWorker) Work(ctx context.Context, job *river.Job[ParseArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	res, err := w.svc.ParseDocument(ctx, sc, job.Args.DocumentID)
	var verr *llm.ValidationError
	switch {
	case err == nil:
		w.logger.InfoContext(ctx, "payroll: document read", "document_id", job.Args.DocumentID, "kind", res.Kind,
			"parser", res.Parser, "created", res.Created)
		return nil
	case errors.Is(err, ErrNotPayroll), errors.Is(err, ErrDocumentNotFound), errors.Is(err, ErrNotOwner):
		return nil
	case errors.Is(err, ErrUnparsed), errors.Is(err, llm.ErrRefused), errors.As(err, &verr):
		// Nothing a retry changes: the text lacks the values (or the model would not read them).
		w.logger.WarnContext(ctx, "payroll: document could not be read", "document_id", job.Args.DocumentID)
		return river.JobCancel(jobs.Safe("payroll document unreadable", err))
	case errors.Is(err, llm.ErrBudgetExceeded):
		return river.JobSnooze(time.Hour)
	}
	return jobs.Safe("payroll parse failed", err)
}
