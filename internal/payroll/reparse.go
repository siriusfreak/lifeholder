package payroll

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ReparseRun says what Reparse did.
type ReparseRun struct {
	Documents int // stale documents looked at
	Updated   int // read again by the layout parser
	Reviewed  int // values kept, review codes stored (an LLM reading the layout parser cannot replace)
	Removed   int // rows of documents that are no payroll document after all (Meldebescheinigung)
	Queued    int // handed to the full parse (LLM fallback): the kind changed or the layout parser now fails
}

// Reparse reads the caller's payroll documents again whose rows an older parser version wrote
// (the retro-clean after a parser fix; idempotent: a row at the current ParserVersion is left alone,
// and so is a payslip the owner fixed by hand). Only the deterministic parsers run here; a document
// that needs the LLM is queued for the regular parse job.
func (s *Service) Reparse(ctx context.Context, sc scope.Scope) (ReparseRun, error) {
	return s.ReparseYear(ctx, sc, 0)
}

// ReparseYear is Reparse limited to one year's payslips and certificates (0 = all).
func (s *Service) ReparseYear(ctx context.Context, sc scope.Scope, year int) (ReparseRun, error) {
	var run ReparseRun
	var stale []staleDoc
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		stale, err = stalePayrollDocuments(ctx, tx, year)
		return err
	}); err != nil {
		return run, err
	}
	seen := map[uuid.UUID]bool{}
	changed := false
	for _, sd := range stale {
		if seen[sd.documentID] {
			continue
		}
		seen[sd.documentID] = true
		run.Documents++
		doc, err := s.docs.Document(ctx, sc, sd.documentID)
		if errors.Is(err, ErrDocumentNotFound) {
			continue
		}
		if err != nil {
			return run, err
		}
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			c, err := s.reparseOne(ctx, tx, sc, doc, sd, &run)
			changed = changed || c
			return err
		})
		if err != nil {
			return run, err
		}
	}
	if changed && s.bookings != nil {
		at := s.clock.Now().Add(salaryDebounce)
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueSalaryMatch(ctx, s.jobs, tx, sc, &at) })
		return run, err
	}
	return run, nil
}

func (s *Service) reparseOne(ctx context.Context, tx pgx.Tx, sc scope.Scope, doc SourceDocument, sd staleDoc, run *ReparseRun) (bool, error) {
	pr, kind := detect(doc.Text, doc.DocType)
	st := stored{scope: sc, visibility: doc.Visibility, documentID: doc.ID}
	if pr != nil {
		st.parser = Parser(pr.ID())
	}
	queue := func() (bool, error) {
		run.Queued++
		_, err := s.jobs.InsertTx(ctx, tx, ParseArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: doc.ID}, nil)
		return false, err
	}
	switch kind {
	case KindNone:
		run.Removed++
		if err := deleteOwnPayslipOfDocument(ctx, tx, doc.ID); err != nil {
			return false, err
		}
		return true, deleteOwnCertificateOfDocument(ctx, tx, doc.ID)
	case KindPayslip:
		p, err := parsePayslipWith(pr, doc.Text)
		if sd.kind != KindPayslip {
			if err != nil {
				return queue()
			}
			if err := deleteOwnCertificateOfDocument(ctx, tx, doc.ID); err != nil {
				return false, err
			}
		}
		store := func() (bool, error) {
			run.Updated++
			id, _, err := upsertPayslip(ctx, tx, st, p)
			if err != nil {
				return false, err
			}
			return true, s.publishFrom(ctx, tx, KindPayslipImported, SubjectPayslip, id, sc, doc.Visibility, "system")
		}
		if err == nil && checkPayslip(p) == "" {
			return store()
		}
		old, oerr := ownPayslipOfDocument(ctx, tx, doc.ID)
		switch {
		case errors.Is(oerr, ErrNotFound):
			if err != nil {
				return queue()
			}
		case oerr != nil:
			return false, oerr
		case old.Parser == ParserLLM && checkPayslip(old.PayslipData) == "":
			// A plausible LLM reading stays; the layout parser has nothing better. Only its KV/PV
			// follow the Firmenzahler rows of the text (correctVoluntary, ParserVersion 7).
			if fixed := old.PayslipData; correctVoluntary(&fixed, doc.Text) && checkPayslip(fixed) == "" {
				run.Updated++
				llmSt := st
				llmSt.parser, llmSt.provider, llmSt.model = ParserLLM, old.Provider, old.Model
				id, _, err := upsertPayslip(ctx, tx, llmSt, fixed)
				if err != nil {
					return false, err
				}
				return true, s.publishFrom(ctx, tx, KindPayslipImported, SubjectPayslip, id, sc, doc.Visibility, "system")
			}
			run.Reviewed++
			return old.Review != "", markReviewed(ctx, tx, "payslip", old.ID, "")
		}
		if err == nil {
			// An implausible layout reading: stored for review, and the full parse tries the LLM (it
			// replaces the row only with a plausible reading), as for a new upload.
			changed, serr := store()
			if serr != nil {
				return false, serr
			}
			_, qerr := queue()
			return changed, qerr
		}
		review := checkPayslip(old.PayslipData)
		if old.Parser == ParserDATEV {
			// The layout parser misread this before and cannot read it now: the old values (a
			// year-to-date column, the form title as employer) feed nothing until the full parse
			// replaces them or the owner fixes the row.
			if err := markReviewed(ctx, tx, "payslip", old.ID, joinReview(review, ReviewReparsePending)); err != nil {
				return false, err
			}
			_, qerr := queue()
			return true, qerr
		}
		run.Reviewed++
		return old.Review != review, markReviewed(ctx, tx, "payslip", old.ID, review)
	case KindCertificate:
		c, err := parseCertificateWith(pr, doc.Text)
		store := func() (bool, error) {
			if err := deleteOwnPayslipOfDocument(ctx, tx, doc.ID); err != nil {
				return false, err
			}
			run.Updated++
			id, _, err := upsertCertificate(ctx, tx, st, c)
			if err != nil {
				return false, err
			}
			return true, s.publishFrom(ctx, tx, KindCertificateImported, SubjectCertificate, id, sc, doc.Visibility, "system")
		}
		if err == nil && checkCertificate(c) == "" {
			return store()
		}
		if sd.kind != KindCertificate {
			if err != nil {
				return queue()
			}
			changed, serr := store()
			if serr != nil {
				return false, serr
			}
			_, qerr := queue()
			return changed, qerr
		}
		old, oerr := ownCertificateOfDocument(ctx, tx, doc.ID)
		if oerr != nil {
			return false, oerr
		}
		if old.Parser == ParserLLM && checkCertificate(old.CertificateData) == "" {
			// A plausible LLM reading is never replaced by an implausible layout reading.
			run.Reviewed++
			return old.Review != "", markReviewed(ctx, tx, "certificate", old.ID, "")
		}
		if err == nil {
			changed, serr := store()
			if serr != nil {
				return false, serr
			}
			_, qerr := queue()
			return changed, qerr
		}
		review := checkCertificate(old.CertificateData)
		if old.Parser == ParserDATEV {
			if err := markReviewed(ctx, tx, "certificate", old.ID, joinReview(review, ReviewReparsePending)); err != nil {
				return false, err
			}
			_, qerr := queue()
			return true, qerr
		}
		run.Reviewed++
		return old.Review != review, markReviewed(ctx, tx, "certificate", old.ID, review)
	}
	return false, nil
}

func joinReview(codes ...string) string {
	return strings.Join(slices.DeleteFunc(codes, func(c string) bool { return c == "" }), ",")
}

// ReparseArgs re-reads one member's stale payroll documents (Service.Reparse). Ids only.
type ReparseArgs struct {
	jobs.ScopedArgs
	// Year limits the run to one year (0 = all; an on-demand run, §9.67).
	Year int `json:"year,omitempty"`
}

// Kind implements river.JobArgs.
func (ReparseArgs) Kind() string { return "payroll.reparse" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReparseArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Reparser is the part of Service the worker needs.
type Reparser interface {
	ReparseYear(ctx context.Context, sc scope.Scope, year int) (ReparseRun, error)
}

// ReparseWorker runs ReparseArgs.
type ReparseWorker struct {
	river.WorkerDefaults[ReparseArgs]
	svc    Reparser
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *ReparseWorker) Timeout(*river.Job[ReparseArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *ReparseWorker) Work(ctx context.Context, job *river.Job[ReparseArgs]) error {
	run, err := w.svc.ReparseYear(ctx, job.Args.Scope(), job.Args.Year)
	if err != nil {
		return jobs.Safe("payroll reparse failed", err)
	}
	w.logger.InfoContext(ctx, "payroll: documents read again", "documents", run.Documents, "updated", run.Updated,
		"reviewed", run.Reviewed, "removed", run.Removed, "queued", run.Queued)
	return nil
}

// RequestReparse queues reading the caller's payroll documents again (stale rows only; year 0 =
// all years), unique among unfinished runs so it never collapses with the daily one.
func (s *Service) RequestReparse(ctx context.Context, sc scope.Scope, year int) (jobctl.Result, error) {
	var res jobctl.Result
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := s.jobs.InsertTx(ctx, tx, ReparseArgs{ScopedArgs: jobs.Scoped(sc), Year: year}, jobctl.OnDemand())
		res = jobctl.FromInsert(r)
		return err
	})
	return res, err
}

// ReparsePeriodicArgs fans ReparseArgs out to the members with rows an older parser wrote. It runs
// on start (the retro-clean after a deploy with a parser fix) and daily; with nothing stale it
// queues nothing.
type ReparsePeriodicArgs struct{}

// Kind implements river.JobArgs.
func (ReparsePeriodicArgs) Kind() string { return "payroll.reparse_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReparsePeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// ReparsePeriodicWorker fans out.
type ReparsePeriodicWorker struct {
	river.WorkerDefaults[ReparsePeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *ReparsePeriodicWorker) Timeout(*river.Job[ReparsePeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker. The system path sees ids only, so every member with a payslip or
// certificate gets a run; the run itself finds out whether anything is stale.
func (w *ReparsePeriodicWorker) Work(ctx context.Context, _ *river.Job[ReparsePeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "payroll: re-read payroll documents an older parser read, per member",
		`SELECT u.id, u.id, u.household_id FROM users u WHERE EXISTS (SELECT 1 FROM payslips p WHERE p.owner_id = u.id)
			OR EXISTS (SELECT 1 FROM wage_certificates c WHERE c.owner_id = u.id)`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ReparseArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

func reparsePeriodic() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return ReparsePeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
