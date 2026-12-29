package payroll

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the member fan-outs (daily salary matching, shared bookings).
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Event kinds this module publishes.
const (
	KindPayslipImported     = "payroll.payslip_imported"
	KindCertificateImported = "payroll.certificate_imported"
	KindNoticeReceived      = "payroll.notice_received"
	KindNoticeUpdated       = "payroll.notice_updated"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindPayslipImported, SubjectKind: SubjectPayslip, Description: "a payslip was read from a document"},
		{Kind: KindCertificateImported, SubjectKind: SubjectCertificate, Description: "a Lohnsteuerbescheinigung was read from a document"},
		{Kind: KindNoticeReceived, SubjectKind: SubjectNotice, Description: "mail says a new payslip waits in DATEV Arbeitnehmer online (private)"},
		{Kind: KindNoticeUpdated, SubjectKind: SubjectNotice, Description: "a payslip notice was closed by its payslip or dismissed"},
		{Kind: KindSalaryChecked, SubjectKind: SubjectSalary, Description: "a payslip's salary credit was matched, differs or is missing, or an extra employer credit was found"},
	}
}

// ANOURL is DATEV Arbeitnehmer online, where the employee downloads payslips by hand (DATEV offers
// no API for employees).
const ANOURL = "https://apps.datev.de/ano"

// Service holds the payroll use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	docs      DocumentReader
	extractor Extractor         // nil: no LLM fallback
	tasks     tasksport.Creator // nil: notices are only shown in payroll
	bookings  finport.Bookings  // nil: no salary matching
	mailDates MailDates         // nil: a notice is dated by its classification
	clock     clock.Clock
	logger    *slog.Logger
}

// MailDates reads when the caller's emails arrived (Gmail internal date), by email id; ids it
// does not know are left out. Wired in main over the mail tables (the caller's own mail only).
type MailDates interface {
	EmailDates(ctx context.Context, sc scope.Scope, ids []uuid.UUID) (map[uuid.UUID]time.Time, error)
}

// WithMailDates dates notices by their mail, not by when the mail was classified (a re-ingest
// classifies years of mail in one day).
func (s *Service) WithMailDates(m MailDates) *Service {
	s.mailDates = m
	return s
}

// WithBookings turns salary matching on: finance/port.Bookings reads the credits the caller sees.
func (s *Service) WithBookings(b finport.Bookings) *Service {
	s.bookings = b
	return s
}

var (
	_ port.Wages          = (*Service)(nil)
	_ port.PayslipNotices = (*Service)(nil)
)

// NewService builds the service.
func NewService(db DB, pub events.Publisher, ins Inserter, docs DocumentReader, ex Extractor, tasks tasksport.Creator,
	c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, jobs: ins, docs: docs, extractor: ex, tasks: tasks, clock: c, logger: logger}
}

// Result says what ParseDocument stored.
type Result struct {
	Kind     Kind
	RecordID uuid.UUID
	Parser   Parser
	Created  bool
}

// RequestParse queues reading a document as a payslip or certificate (the document's owner only).
func (s *Service) RequestParse(ctx context.Context, sc scope.Scope, documentID uuid.UUID) error {
	doc, err := s.docs.Document(ctx, sc, documentID)
	if err != nil {
		return err
	}
	if doc.OwnerID != sc.UserID {
		return ErrNotOwner
	}
	if _, kind := detect(doc.Text, doc.DocType); kind == KindNone {
		return ErrNotPayroll
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.jobs.InsertTx(ctx, tx, ParseArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: documentID}, nil)
		return err
	})
}

// ParseDocument reads one of the caller's documents: the pack's layout parser first (DATEV), the LLM
// extraction over the same text when the layout parser misses required values or reads implausible
// ones (the LLM reading is kept only when it is plausible; otherwise the layout reading is stored for
// review). Documents that are neither payslips nor certificates are left alone (ErrNotPayroll), and
// a document read before as the other kind loses that row.
func (s *Service) ParseDocument(ctx context.Context, sc scope.Scope, documentID uuid.UUID) (Result, error) {
	doc, err := s.docs.Document(ctx, sc, documentID)
	if err != nil {
		return Result{}, err
	}
	if doc.OwnerID != sc.UserID {
		return Result{}, ErrNotOwner
	}
	pr, kind := detect(doc.Text, doc.DocType)
	st := stored{scope: sc, visibility: doc.Visibility, documentID: doc.ID}
	switch kind {
	case KindPayslip:
		st.parser = Parser(pr.ID())
		p, err := parsePayslipWith(pr, doc.Text)
		if s.extractor != nil && (errors.Is(err, ErrUnparsed) || err == nil && checkPayslip(p) != "") {
			lp, ex, lerr := extractPayslip(ctx, s.extractor, doc.Text)
			switch {
			case lerr == nil && (err != nil || checkPayslip(lp) == ""):
				p, err = lp, nil
				st.parser, st.provider, st.model = ParserLLM, ex.Provider, ex.Model
			case err != nil:
				err = lerr
			}
		}
		if err != nil {
			return Result{}, err
		}
		return s.storePayslip(ctx, st, p)
	case KindCertificate:
		st.parser = Parser(pr.ID())
		c, err := parseCertificateWith(pr, doc.Text)
		if s.extractor != nil && (errors.Is(err, ErrUnparsed) || err == nil && checkCertificate(c) != "") {
			lc, ex, lerr := extractCertificate(ctx, s.extractor, doc.Text)
			switch {
			case lerr == nil && (err != nil || checkCertificate(lc) == ""):
				c, err = lc, nil
				st.parser, st.provider, st.model = ParserLLM, ex.Provider, ex.Model
			case err != nil:
				err = lerr
			}
		}
		if err != nil {
			return Result{}, err
		}
		return s.storeCertificate(ctx, st, c)
	}
	return Result{}, ErrNotPayroll
}

func (s *Service) storePayslip(ctx context.Context, st stored, p PayslipData) (Result, error) {
	res := Result{Kind: KindPayslip, Parser: st.parser}
	err := s.db.InScope(ctx, st.scope, func(tx pgx.Tx) error {
		if err := deleteOwnCertificateOfDocument(ctx, tx, st.documentID); err != nil {
			return err
		}
		id, inserted, err := upsertPayslip(ctx, tx, st, p)
		if err != nil {
			return err
		}
		res.RecordID, res.Created = id, inserted
		if err := s.publish(ctx, tx, KindPayslipImported, SubjectPayslip, id, st.scope, st.visibility); err != nil {
			return err
		}
		if s.bookings != nil {
			at := s.clock.Now().Add(salaryDebounce)
			if err := queueSalaryMatch(ctx, s.jobs, tx, st.scope, &at); err != nil {
				return err
			}
		}
		notice, err := resolveNotice(ctx, tx, id, p.Period)
		if err != nil || notice == uuid.Nil {
			return err
		}
		return s.publish(ctx, tx, KindNoticeUpdated, SubjectNotice, notice, st.scope, scope.Private)
	})
	return res, err
}

func (s *Service) storeCertificate(ctx context.Context, st stored, c CertificateData) (Result, error) {
	res := Result{Kind: KindCertificate, Parser: st.parser}
	err := s.db.InScope(ctx, st.scope, func(tx pgx.Tx) error {
		if err := deleteOwnPayslipOfDocument(ctx, tx, st.documentID); err != nil {
			return err
		}
		id, inserted, err := upsertCertificate(ctx, tx, st, c)
		if err != nil {
			return err
		}
		res.RecordID, res.Created = id, inserted
		return s.publish(ctx, tx, KindCertificateImported, SubjectCertificate, id, st.scope, st.visibility)
	})
	return res, err
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, kind, subject string, id uuid.UUID, sc scope.Scope, v scope.Visibility) error {
	return s.publishFrom(ctx, tx, kind, subject, id, sc, v, "ingest")
}

func (s *Service) publishFrom(ctx context.Context, tx pgx.Tx, kind, subject string, id uuid.UUID, sc scope.Scope, v scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: v, Origin: origin})
}

// Payslips lists the payslips of a year visible to the caller, each with its place among the
// payslips of its month (canonical, duplicate, replaced) and whether a certificate covers the month.
// The resolution runs over all rows the caller sees, so the scope filter applies afterwards.
func (s *Service) Payslips(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]Payslip, error) {
	if ls == "" {
		ls = ListAll
	}
	if !ls.Valid() || year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year or scope", ErrInvalid)
	}
	slips, _, err := s.yearSources(ctx, sc, year)
	if err != nil {
		return nil, err
	}
	out := slips[:0:0]
	for _, p := range slips {
		if ls == ListAll || ls == ListMine && p.OwnerID == sc.UserID || ls == ListHousehold && p.Visibility == scope.Household {
			out = append(out, p)
		}
	}
	return out, nil
}

// yearSources reads and resolves the year's payslips and certificates the caller sees.
func (s *Service) yearSources(ctx context.Context, sc scope.Scope, year int) ([]Payslip, []Certificate, error) {
	return s.yearSourcesIn(ctx, sc, year, ListAll)
}

// yearSourcesIn is yearSources in a list scope: the household view keeps the shared payslips and
// certificates only (of both members), resolved among themselves, so its sums never mix in the
// caller's private ones.
func (s *Service) yearSourcesIn(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]Payslip, []Certificate, error) {
	var slips []Payslip
	var certs []Certificate
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if slips, err = listPayslips(ctx, tx, year, ListAll); err != nil {
			return err
		}
		certs, err = listCertificates(ctx, tx, year)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if ls == ListHousehold {
		slips = slices.DeleteFunc(slips, func(p Payslip) bool { return p.Visibility != scope.Household })
		certs = slices.DeleteFunc(certs, func(c Certificate) bool { return c.Visibility != scope.Household })
	}
	slips, certs = resolveYear(slips, certs)
	return slips, certs, nil
}

// Certificates lists the year's Lohnsteuerbescheinigungen visible to the caller, resolved.
func (s *Service) Certificates(ctx context.Context, sc scope.Scope, year int) ([]Certificate, error) {
	if year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	_, certs, err := s.yearSources(ctx, sc, year)
	return certs, err
}

// AnnualWageSummary implements port.Wages.
func (s *Service) AnnualWageSummary(ctx context.Context, sc scope.Scope, year int) ([]port.WageSummary, error) {
	return s.WageSummaryIn(ctx, sc, year, ListAll)
}

// WageSummaryIn is the year's wage summary in a list scope: «Общие» sums the shared payslips and
// certificates only, the caller's as well as the spouse's; «Мои» the caller's own summaries.
func (s *Service) WageSummaryIn(ctx context.Context, sc scope.Scope, year int, ls ListScope) ([]port.WageSummary, error) {
	if year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	if !ls.Valid() {
		return nil, fmt.Errorf("%w: scope", ErrInvalid)
	}
	slips, certs, err := s.yearSourcesIn(ctx, sc, year, ls)
	if err != nil {
		return nil, err
	}
	sums := summarize(year, slips, certs)
	if ls == ListMine {
		sums = slices.DeleteFunc(sums, func(w port.WageSummary) bool { return w.PersonID != sc.UserID })
	}
	return sums, nil
}

// PayslipFix are the owner's values for a payslip (amounts EUR; nil = not printed).
type PayslipFix struct {
	Gross, Net                                        decimal.Decimal
	TaxGross, Lohnsteuer, Soli, Kirchensteuer, Payout *decimal.Decimal
	// Employer and Period (the first of the month) fix a misread employer or month; nil = unchanged.
	Employer *string
	Period   *time.Time
}

// FixPayslip stores the owner's values for one of their payslips (or confirms the parsed ones): the
// payslip then counts for its month like a plausible one and no parser overwrites it.
func (s *Service) FixPayslip(ctx context.Context, sc scope.Scope, id uuid.UUID, f PayslipFix) error {
	if !f.Gross.IsPositive() || f.Net.IsNegative() {
		return fmt.Errorf("%w: gross must be positive and net not negative", ErrInvalid)
	}
	for _, d := range []*decimal.Decimal{f.TaxGross, f.Lohnsteuer, f.Soli, f.Kirchensteuer} {
		if d != nil && d.IsNegative() {
			return fmt.Errorf("%w: amounts must not be negative", ErrInvalid)
		}
	}
	if f.Period != nil && (f.Period.Year() < 2000 || f.Period.Year() > 2100) {
		return fmt.Errorf("%w: period", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		vis, err := fixPayslip(ctx, tx, id, f)
		if err != nil {
			return err
		}
		if err := s.publishFrom(ctx, tx, KindPayslipImported, SubjectPayslip, id, sc, vis, "user"); err != nil {
			return err
		}
		if s.bookings == nil {
			return nil
		}
		at := s.clock.Now().Add(salaryDebounce)
		return queueSalaryMatch(ctx, s.jobs, tx, sc, &at)
	})
}

// noticeTaskDays: a notice mail older than this needs no download to-do (the payslip is long in,
// or the owner knows); the notice itself stays listed in payroll.
const noticeTaskDays = 45

func noticeTaskKey(emailID uuid.UUID) string { return "payroll.notice:" + emailID.String() }

// NotePayslipNotice implements port.PayslipNotices: the mail says a payslip waits in DATEV
// Arbeitnehmer online. The notice is recorded once, dated by its mail; a payslip of its month that
// is in already resolves it at once. While it is open and recent, a to-do to download the PDF is
// created (idempotent by the mail).
func (s *Service) NotePayslipNotice(ctx context.Context, sc scope.Scope, emailID uuid.UUID, receivedAt time.Time) error {
	if emailID == uuid.Nil {
		return fmt.Errorf("%w: email id", ErrInvalid)
	}
	if s.mailDates != nil {
		dates, err := s.mailDates.EmailDates(ctx, sc, []uuid.UUID{emailID})
		if err != nil {
			return err
		}
		if at, ok := dates[emailID]; ok {
			receivedAt = at
		}
	}
	var n Notice
	locale := "en"
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var inserted bool
		var err error
		if n, inserted, err = upsertNotice(ctx, tx, sc, emailID, receivedAt); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale); err != nil {
			return err
		}
		if !inserted {
			return nil
		}
		if n.Status == "open" {
			done, err := resolveNoticeByPayslip(ctx, tx, n.ID)
			if err != nil {
				return err
			}
			if done {
				n.Status = "done"
			}
		}
		return s.publish(ctx, tx, KindNoticeReceived, SubjectNotice, n.ID, sc, scope.Private)
	})
	if err != nil || s.tasks == nil || n.Status != "open" || n.ReceivedAt.Before(s.clock.Now().AddDate(0, 0, -noticeTaskDays)) {
		return err
	}
	title, notes := "Скачать расчётный лист из DATEV Arbeitnehmer online",
		"Загрузите PDF в Документы или в папку Drive, lifeholder разберёт его сам. "+ANOURL
	if locale != "ru" {
		title, notes = "Download the payslip from DATEV Arbeitnehmer online",
			"Upload the PDF to Documents or the Drive folder; lifeholder reads it from there. "+ANOURL
	}
	due := n.ReceivedAt.AddDate(0, 0, 7)
	_, _, err = s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectNotice,
		SourceID: n.ID, DedupeKey: noticeTaskKey(emailID), Visibility: scope.Private})
	return err
}

// TidyNotices is the daily upkeep of the caller's notices (and the backfill after a re-ingest
// dated every notice by the day its mail was classified): it dates notices by their mail, pairs
// the ones it re-dated with the payslips again (one notice per payslip month), and closes the
// download to-dos of notices that are done, dismissed or older than noticeTaskDays. A to-do the
// owner completed, dismissed or deleted is left alone (Closer); a dismissed notice stays dismissed.
func (s *Service) TidyNotices(ctx context.Context, sc scope.Scope) error {
	var all []Notice
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		all, err = allNotices(ctx, tx)
		return err
	}); err != nil || len(all) == 0 {
		return err
	}
	if s.mailDates != nil {
		ids := make([]uuid.UUID, len(all))
		for i, n := range all {
			ids[i] = n.EmailID
		}
		dates, err := s.mailDates.EmailDates(ctx, sc, ids)
		if err != nil {
			return err
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var wasDone []uuid.UUID
			redated := false
			for i, n := range all {
				at, ok := dates[n.EmailID]
				if !ok || at.Equal(n.ReceivedAt) {
					continue
				}
				if err := redateNotice(ctx, tx, n.ID, at); err != nil {
					return err
				}
				if n.Status == "done" {
					wasDone = append(wasDone, n.ID)
				}
				all[i].ReceivedAt, redated = at, true
			}
			if !redated {
				return nil
			}
			if err := repairNotices(ctx, tx); err != nil {
				return err
			}
			// A notice that was done stays done when the new pairing finds no payslip for it (its
			// month has none, or a twin mail took it): re-dating must not reopen settled history.
			if _, err := tx.Exec(ctx, `UPDATE payslip_notices SET status = 'done' WHERE id = ANY($1)
				AND owner_id = lh_user_id() AND status = 'open'`, wasDone); err != nil {
				return err
			}
			var err error
			all, err = allNotices(ctx, tx)
			return err
		}); err != nil {
			return err
		}
	}
	closer, ok := s.tasks.(tasksport.Closer)
	if !ok {
		return nil
	}
	old := s.clock.Now().AddDate(0, 0, -noticeTaskDays)
	for _, n := range all {
		if n.Status != "open" || n.ReceivedAt.Before(old) {
			if _, err := closer.CloseTask(ctx, sc, noticeTaskKey(n.EmailID)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Notices lists the caller's open notices.
func (s *Service) Notices(ctx context.Context, sc scope.Scope) ([]Notice, error) {
	var out []Notice
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = openNotices(ctx, tx)
		return err
	})
	return out, err
}

// DismissNotice closes one of the caller's open notices without a payslip.
func (s *Service) DismissNotice(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := dismissNotice(ctx, tx, id); err != nil {
			return err
		}
		return s.publishFrom(ctx, tx, KindNoticeUpdated, SubjectNotice, id, sc, scope.Private, "user")
	})
}
