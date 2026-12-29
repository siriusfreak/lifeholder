package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds. Ids only; everything is private to the member.
const (
	KindUpdated = "export.updated"
	SubjectRun  = "export_run"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectRun,
		Description: "an export archive was asked for, built, failed, downloaded, expired or removed (private)"}}
}

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	blobs     blob.Store
	sources   []Source
	docs      Documents
	summaries []Summaries
	options   Options
	tasks     Tasks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
	// slots bounds the downloads read at once.
	slots chan struct{}
	// tmpDir holds a table's two files while it is written ("" = the system's).
	tmpDir string
}

func (s *Service) now() time.Time { return s.clock.Now() }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectRun, SubjectID: id,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: json.RawMessage(`{}`),
		Origin: origin})
}

// Overview lists the member's runs and the choices.
func (s *Service) Overview(ctx context.Context, sc scope.Scope) (Overview, error) {
	var o Overview
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		o.Runs, err = listRuns(ctx, tx, sc)
		return err
	})
	if err != nil {
		return Overview{}, err
	}
	o.TaxYears = []int{}
	if s.options != nil {
		ys, err := s.options.TaxYears(ctx, sc)
		if err != nil {
			return Overview{}, err
		}
		o.TaxYears = ys
		if o.HasMail, err = s.options.HasMail(ctx, sc); err != nil {
			return Overview{}, err
		}
	}
	return o, nil
}

// Create asks for an archive and queues its build. One archive in the making per member (ErrRunning).
func (s *Service) Create(ctx context.Context, sc scope.Scope, in Input) (Run, error) {
	lang, langErr := ParseLang(in.Lang)
	if langErr != nil {
		return Run{}, langErr
	}
	in.Lang = lang
	switch in.Preset {
	case PresetFull:
		if in.TaxYear != nil {
			return Run{}, fmt.Errorf("%w: a tax year belongs to the tax_advisor preset", ErrInvalid)
		}
	case PresetTaxAdvisor:
		if in.TaxYear == nil || *in.TaxYear < 2000 || *in.TaxYear > s.now().In(s.loc).Year() {
			return Run{}, fmt.Errorf("%w: tax year", ErrInvalid)
		}
	default:
		return Run{}, fmt.Errorf("%w: preset", ErrInvalid)
	}
	if in.IncludeMail && !in.ConfirmMail {
		return Run{}, ErrMailConfirm
	}
	var run Run
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if run, err = insertRun(ctx, tx, sc, in, s.now()); err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, BuildArgs{ScopedArgs: jobs.Scoped(sc), RunID: run.ID}, nil); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, run.ID, "user")
	})
	return run, err
}

// Delete removes a run and its archive. A run being built cannot be removed (its parts are still being
// written): ErrRunning.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var keys []uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, k, err := getRun(ctx, tx, sc, id, true)
		if err != nil {
			return err
		}
		if r.Status == StatusRunning {
			return ErrRunning
		}
		keys = k
		if err := deleteRun(ctx, tx, sc, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, "user")
	})
	if err != nil {
		return err
	}
	s.deleteBlobs(ctx, keys)
	s.closeTodo(ctx, sc, id)
	return nil
}

// Download is the archive as one stream. The caller closes Body (which frees the download slot).
type Download struct {
	Body     io.ReadCloser
	Size     int64
	Filename string
}

// Download opens a ready archive: ErrNotReady while it is made or when it failed, ErrExpired after its
// expiry (the job removes it within the hour; the link refuses from the expiry second on).
func (s *Service) Download(ctx context.Context, sc scope.Scope, id uuid.UUID) (Download, error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return Download{}, ctx.Err()
	case <-time.After(20 * time.Second):
		return Download{}, ErrBusy
	}
	release := func() { <-s.slots }
	var run Run
	var keys []uuid.UUID
	var sizes []int64
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if run, keys, err = getRun(ctx, tx, sc, id, false); err != nil {
			return err
		}
		switch {
		case run.Status == StatusExpired || run.Status == StatusDone && !run.ExpiresAt.After(s.now()):
			return ErrExpired
		case run.Status != StatusDone:
			return ErrNotReady
		}
		if sizes, err = partSizes(ctx, tx, sc, id); err != nil {
			return err
		}
		return countDownload(ctx, tx, sc, id, s.now())
	})
	if err != nil {
		release()
		return Download{}, err
	}
	var size int64
	for _, n := range sizes {
		size += n
	}
	s.closeTodo(ctx, sc, id)
	name := "lifeholder-export-" + run.CreatedAt.In(s.loc).Format("2006-01-02")
	if run.Preset == PresetTaxAdvisor && run.TaxYear != nil {
		name = fmt.Sprintf("lifeholder-steuer-%d-%s", *run.TaxYear, run.CreatedAt.In(s.loc).Format("2006-01-02"))
	}
	return Download{Body: &partsReader{ctx: ctx, blobs: s.blobs, keys: keys, done: release}, Size: size,
		Filename: name + ".zip"}, nil
}

// ---- build ----

// Build makes the archive of a queued run (job export.build). A run that is no longer queued or running
// (deleted, failed by the stale check) is left alone; a retry after a crash starts over, dropping the
// parts the earlier attempt stored.
func (s *Service) Build(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var run Run
	var old []uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if run, old, err = getRun(ctx, tx, sc, id, true); err != nil {
			return err
		}
		if run.Status != StatusQueued && run.Status != StatusRunning {
			return errSkip
		}
		if err := setRunning(ctx, tx, sc, id, s.now()); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, "system")
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, errSkip) {
		return nil
	}
	if err != nil {
		return err
	}
	s.deleteBlobs(ctx, old)

	res, err := s.write(ctx, sc, run)
	if err != nil {
		class := errorClass(ctx, err)
		s.logger.WarnContext(ctx, "export: build failed", "run", id, "class", class)
		return s.fail(context.WithoutCancel(ctx), sc, id, StatusFailed, class)
	}
	expires := s.now().Add(ExpiryDays * 24 * time.Hour)
	var ok bool
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if ok, err = finishRun(ctx, tx, sc, id, s.now(), finished{tables: len(res.Tables), rows: res.rows,
			files: res.Documents.Files + len(res.Summaries), skipped: res.skipped, expires: expires}); err != nil || !ok {
			return err
		}
		return s.publish(ctx, tx, sc, id, "system")
	})
	if err != nil {
		return err
	}
	if !ok {
		// Deleted or failed by the stale check meanwhile: whatever was recorded there is gone with it.
		return nil
	}
	s.readyTodo(ctx, sc, run, expires)
	return nil
}

var errSkip = errors.New("export: skip")

type built struct {
	Manifest
	rows, skipped int
}

// write streams the archive into parts.
func (s *Service) write(ctx context.Context, sc scope.Scope, run Run) (built, error) {
	var who people
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		who, err = members(ctx, tx, sc)
		return err
	}); err != nil {
		return built{}, err
	}
	q := Query{Preset: run.Preset, Mail: run.IncludeMail, Household: run.IncludeHousehold, Lang: run.Lang, Now: s.now()}
	if run.TaxYear != nil {
		q.Year = *run.TaxYear
	}
	pw := &partWriter{ctx: ctx, blobs: s.blobs, size: partSize, onPart: func(key uuid.UUID, size int64) error {
		var ok bool
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			ok, err = appendPart(ctx, tx, sc, run.ID, key, size)
			return err
		})
		if err == nil && !ok {
			err = errSkip
		}
		if err != nil {
			s.deleteBlobs(context.WithoutCancel(ctx), []uuid.UUID{key})
		}
		return err
	}}
	tmp, err := os.MkdirTemp(s.tmpDir, "lh-export-")
	if err != nil {
		return built{}, err
	}
	defer os.RemoveAll(tmp)
	b := newBuilder(ctx, pw, run, q, who, tmp)
	for _, src := range s.sources {
		if err := b.source(sc, src); err != nil {
			return built{}, err
		}
	}
	if s.docs != nil {
		if err := b.documents(sc, s.docs); err != nil {
			return built{}, err
		}
	}
	for _, sm := range s.summaries {
		if err := b.summaries(sc, sm); err != nil {
			return built{}, err
		}
	}
	if err := b.finish(); err != nil {
		return built{}, err
	}
	if err := pw.Close(); err != nil {
		return built{}, err
	}
	return built{Manifest: b.m, rows: b.rowTotal, skipped: b.skipped}, nil
}

// errorClass names a failure without its content (§9.2).
func errorClass(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "interrupted"
	case errors.Is(err, blob.ErrTooLarge):
		return "too_large"
	case errors.Is(err, errSkip):
		return "removed"
	case errors.Is(err, errArchive):
		return "archive"
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return "temp_files"
	}
	if strings.HasPrefix(err.Error(), "blob:") {
		return "storage"
	}
	return "internal"
}

// fail ends a run without an archive and drops its parts.
func (s *Service) fail(ctx context.Context, sc scope.Scope, id uuid.UUID, status, class string) error {
	var keys []uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if keys, err = failRun(ctx, tx, sc, id, status, class, s.now()); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, id, "system")
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s.deleteBlobs(ctx, keys)
	return nil
}

// ---- expiry ----

// ExpireResult counts what one member's run ended.
type ExpireResult struct{ Expired, Stale, Purged int }

// Expire removes the member's expired archives, fails runs whose job was lost and deletes runs ended
// over 30 days ago (job export.expire).
func (s *Service) Expire(ctx context.Context, sc scope.Scope) (ExpireResult, error) {
	var due []dueRun
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		due, err = dueRuns(ctx, tx, sc, s.now())
		return err
	})
	if err != nil {
		return ExpireResult{}, err
	}
	var res ExpireResult
	for _, d := range due {
		switch d.action {
		case "expire":
			if err := s.fail(ctx, sc, d.id, StatusExpired, ""); err != nil {
				return res, err
			}
			s.closeTodo(ctx, sc, d.id)
			res.Expired++
		case "stale":
			if err := s.fail(ctx, sc, d.id, StatusFailed, "interrupted"); err != nil {
				return res, err
			}
			res.Stale++
		default:
			var keys []uuid.UUID
			err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				_, k, err := getRun(ctx, tx, sc, d.id, true)
				if err != nil {
					return err
				}
				keys = k
				return deleteRun(ctx, tx, sc, d.id)
			})
			if err != nil && !errors.Is(err, ErrNotFound) {
				return res, err
			}
			s.deleteBlobs(ctx, keys)
			res.Purged++
		}
	}
	return res, nil
}

func (s *Service) deleteBlobs(ctx context.Context, keys []uuid.UUID) {
	for _, k := range keys {
		if err := s.blobs.Delete(ctx, k); err != nil && !errors.Is(err, blob.ErrNotFound) {
			s.logger.WarnContext(ctx, "export: a part could not be deleted", "err_class", "storage")
		}
	}
}

// ---- to-dos ----

func todoKey(id uuid.UUID) string { return "export.ready:" + id.String() }

// readyTodo gives the member a private to-do to download the archive before it expires. A failure is
// logged: the archive is on the page either way.
func (s *Service) readyTodo(ctx context.Context, sc scope.Scope, run Run, expires time.Time) {
	if s.tasks == nil {
		return
	}
	locale := i18n.Locale(s.locale(ctx, sc))
	day := expires.In(s.loc)
	due := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	title := i18n.Text{
		i18n.RU: fmt.Sprintf("Скачайте архив экспорта до %s", day.Format("02.01.2006")),
		i18n.EN: fmt.Sprintf("Download the export archive by %s", day.Format("2006-01-02")),
	}.Pick(locale)
	notes := i18n.Text{
		i18n.RU: fmt.Sprintf("Архив готов в «Экспорт архива» и будет удалён %s.", day.Format("02.01.2006")),
		i18n.EN: fmt.Sprintf("The archive is ready under «Data export» and is removed on %s.", day.Format("2006-01-02")),
	}.Pick(locale)
	if run.Preset == PresetTaxAdvisor && run.TaxYear != nil {
		title = i18n.Text{
			i18n.RU: fmt.Sprintf("Скачайте архив для Steuerberater %d до %s", *run.TaxYear, day.Format("02.01.2006")),
			i18n.EN: fmt.Sprintf("Download the Steuerberater archive %d by %s", *run.TaxYear, day.Format("2006-01-02")),
		}.Pick(locale)
	}
	if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
		DedupeKey: todoKey(run.ID), Visibility: scope.Private}); err != nil {
		s.logger.WarnContext(ctx, "export: the ready to-do failed", "run", run.ID)
	}
}

func (s *Service) closeTodo(ctx context.Context, sc scope.Scope, id uuid.UUID) {
	if s.tasks == nil {
		return
	}
	if _, err := s.tasks.CloseTask(ctx, sc, todoKey(id)); err != nil {
		s.logger.WarnContext(ctx, "export: closing the to-do failed", "run", id)
	}
}

func (s *Service) locale(ctx context.Context, sc scope.Scope) string {
	loc := "en"
	_ = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var l *string
		if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = $1`, sc.UserID).Scan(&l); err == nil && l != nil && *l == "ru" {
			loc = "ru"
		}
		return nil
	})
	return loc
}
