package tasks

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	fport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The household levy check (ADR 0004 §6): a levy due once per household or dwelling (Germany:
// the Rundfunkbeitrag, one per flat) that two members, or two accounts, pay for the same period.
// The levies are the pack's (tasks.levies, packs/<id>/data/levies); a template with a Levy turns
// the check on for its household. Without a pack there is no levy and no check.

// Bookings is what the levy check reads from finance (finance/port.Bookings), in the caller's
// scope; the check keeps only household-visible bookings.
type Bookings interface {
	Bookings(ctx context.Context, s scope.Scope, f fport.BookingFilter) ([]fport.Booking, error)
}

// LevyFinding is what the check saw in the household's shared bookings of the last window.
type LevyFinding struct {
	Since time.Time
	// Debits is the number of the levy's debits; Accounts how many shared accounts paid.
	Debits   int
	Accounts int
	// Numbers are the levy's reference numbers read from the purpose lines (Beitragsnummern).
	Numbers []string
	// Double: two reference numbers, or two accounts paying within OverlapDays of each other.
	Double bool
}

// RundfunkFinding is LevyFinding under the name the API and the jobs gave it first.
type RundfunkFinding = LevyFinding

// leviesKind is the pack's household levies: tasks.levies (kind "levies"). An entry is one levy: a
// booking is its debit when finance categorised it as Category or its name, merchant or purpose
// contains one of Names (lower case); Reference reads its reference number (RE2, one group);
// WindowDays is how far back the check looks (a yearly payer shows up once), OverlapDays how close
// two debits from different accounts pay the same period twice. TaskKey is the to-do's dedupe key
// (":<year>" appended: one per household and year); Title and Notes per locale, Notes with
// {debits}, {accounts}, {since} and {numbers} (NumbersText with {list} when numbers were read).
var leviesKind = catalog.Kind[leviesFile, *leviesFile]{ID: "levies", Schema: 1, UniqueKeys: true,
	RequireSource: true, Check: checkLevies}

type levyEntry struct {
	catalog.Entry `yaml:",inline"`
	Category      string            `yaml:"category"`
	Names         []string          `yaml:"names"`
	Reference     string            `yaml:"reference"`
	WindowDays    int               `yaml:"window_days"`
	OverlapDays   int               `yaml:"overlap_days"`
	TaskKey       string            `yaml:"task_key"`
	Title         map[string]string `yaml:"title"`
	Notes         map[string]string `yaml:"notes"`
	NumbersText   map[string]string `yaml:"numbers_text"`
}

type leviesFile = catalog.File[levyEntry, *levyEntry]

// levy is one levy, compiled.
type levy struct {
	key                       string
	category                  string
	names                     []string
	reference                 *regexp.Regexp
	window                    time.Duration
	overlap                   time.Duration
	taskKey                   string
	title, notes, numbersText map[string]string
}

func checkLevies(f *leviesFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, err := e.compile(); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func (e levyEntry) compile() (levy, error) {
	lv := levy{key: e.Key, category: e.Category, window: time.Duration(e.WindowDays) * 24 * time.Hour,
		overlap: time.Duration(e.OverlapDays) * 24 * time.Hour, taskKey: e.TaskKey, title: e.Title, notes: e.Notes,
		numbersText: e.NumbersText}
	var errs []error
	for _, n := range e.Names {
		if n == "" || n != strings.ToLower(n) {
			errs = append(errs, fmt.Errorf("name %q is not lower case", n))
		}
		lv.names = append(lv.names, n)
	}
	if len(e.Names) == 0 && e.Category == "" {
		errs = append(errs, errors.New("needs names or a category"))
	}
	if e.Reference != "" {
		re, err := regexp.Compile(e.Reference)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("reference: %w", err))
		case re.NumSubexp() != 1:
			errs = append(errs, errors.New("reference needs one group, the number"))
		}
		lv.reference = re
	}
	if e.WindowDays < 31 || e.WindowDays > 800 || e.OverlapDays < 1 || e.OverlapDays > e.WindowDays {
		errs = append(errs, errors.New("window_days 31-800, overlap_days 1 to window_days"))
	}
	if !catalog.ValidKey(strings.TrimPrefix(e.TaskKey, "tpl.")) || !strings.HasPrefix(e.TaskKey, "tpl.") {
		errs = append(errs, fmt.Errorf("task_key %q is not tpl.<key>", e.TaskKey))
	}
	if e.Title["en"] == "" || e.Notes["en"] == "" {
		errs = append(errs, errors.New("title and notes need en"))
	}
	return lv, errors.Join(errs...)
}

func leviesOf(s *catalog.Set) (map[string]levy, error) {
	out := map[string]levy{}
	for _, f := range catalog.Docs(s, leviesKind) {
		for _, e := range f.Entries {
			if _, dup := out[e.Key]; dup {
				return nil, fmt.Errorf("levies: %q is in two files", e.Key)
			}
			lv, err := e.compile()
			if err != nil {
				return nil, fmt.Errorf("levies: %q: %w", e.Key, err)
			}
			out[e.Key] = lv
		}
	}
	return out, nil
}

// levyOf is the levy template t checks; false for a template without one.
func levyOf(t Template) (levy, bool) {
	if t.Levy == "" {
		return levy{}, false
	}
	lv, ok := taskLex().levies[t.Levy]
	return lv, ok
}

// is reports whether booking b is a debit of the levy.
func (lv levy) is(b fport.Booking) bool {
	if lv.category != "" && b.CategoryKey == lv.category {
		return true
	}
	text := strings.ToLower(b.Name + " " + b.MerchantName + " " + b.Purpose)
	return slices.ContainsFunc(lv.names, func(n string) bool { return strings.Contains(text, n) })
}

// analyzeLevy looks at household-visible debits of the levy since since. A member's private
// bookings are never read (they are not Shared even when the caller owns them).
func analyzeLevy(lv levy, bs []fport.Booking, since time.Time) LevyFinding {
	f := LevyFinding{Since: since}
	type debit struct {
		day     time.Time
		account uuid.UUID
	}
	var debits []debit
	accounts := map[uuid.UUID]bool{}
	numbers := map[string]bool{}
	for _, b := range bs {
		if !b.Shared || b.IsTransfer || !b.Amount.IsNegative() || b.BookingDate.Before(since) || !lv.is(b) {
			continue
		}
		debits = append(debits, debit{day: b.BookingDate, account: b.AccountID})
		accounts[b.AccountID] = true
		if lv.reference == nil {
			continue
		}
		for _, m := range lv.reference.FindAllStringSubmatch(b.Purpose+" "+b.MandateRef, -1) {
			numbers[strings.ReplaceAll(m[1], " ", "")] = true
		}
	}
	f.Debits, f.Accounts = len(debits), len(accounts)
	for n := range numbers {
		f.Numbers = append(f.Numbers, n)
	}
	slices.Sort(f.Numbers)
	f.Double = len(f.Numbers) >= 2
	for i := range debits {
		for j := i + 1; j < len(debits) && !f.Double; j++ {
			a, b := debits[i], debits[j]
			gap := a.day.Sub(b.day)
			if gap < 0 {
				gap = -gap
			}
			f.Double = a.account != b.account && gap <= lv.overlap
		}
	}
	return f
}

// levyFinding runs the check of lv in sc over household-visible bookings.
func (s *Service) levyFinding(ctx context.Context, sc scope.Scope, lv levy) (LevyFinding, error) {
	since := s.today().Add(-lv.window)
	bs, err := s.bookings.Bookings(ctx, sc, fport.BookingFilter{Since: since})
	if err != nil {
		return LevyFinding{}, err
	}
	return analyzeLevy(lv, bs, since), nil
}

// CheckRundfunk runs the levy check for the household of sc: for each template with a levy that
// is on, and on a double payment, one household to-do per levy and year (in sc's locale). The
// finding is the last template's; created reports whether it made a to-do. (The name is the job's:
// the check was the Rundfunkbeitrag's before levies were the pack's.)
func (s *Service) CheckRundfunk(ctx context.Context, sc scope.Scope) (LevyFinding, bool, error) {
	if s.bookings == nil {
		return LevyFinding{}, false, nil
	}
	var finding LevyFinding
	created := false
	for _, tpl := range Templates() {
		lv, ok := levyOf(tpl)
		if !ok {
			continue
		}
		f, made, err := s.checkLevy(ctx, sc, tpl, lv)
		if err != nil {
			return f, created, err
		}
		finding, created = f, created || made
	}
	return finding, created, nil
}

// checkLevy runs one template's levy check while the template is on.
func (s *Service) checkLevy(ctx context.Context, sc scope.Scope, tpl Template, lv levy) (LevyFinding, bool, error) {
	var row templateRow
	var on bool
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, ok, err := readTemplateRow(ctx, tx, tpl, false)
		row, on = r, ok && r.enabled
		return err
	}); err != nil || !on {
		return LevyFinding{}, false, err
	}
	f, err := s.levyFinding(ctx, sc, lv)
	if err != nil || !f.Double {
		return f, false, err
	}
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		locale, err := ownLocale(ctx, tx)
		if err != nil {
			return err
		}
		year := s.today().Year()
		key := fmt.Sprintf("%s:%d", lv.taskKey, year)
		// Once per household and year, whoever's check made it.
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE dedupe_key = $1 AND visibility = 'household')`,
			key).Scan(&exists); err != nil || exists {
			return err
		}
		due := s.today().AddDate(0, 0, 14)
		_, created, err = s.createTx(ctx, tx, sc, NewTask{Title: localized(lv.title, locale), Notes: lv.notesText(locale, f),
			Due: &due, SourceKind: SourceTemplate, SourceID: row.id, DedupeKey: key, Visibility: scope.Household,
			Origin: OriginModule, Priority: PriorityHigh}, nil)
		return err
	})
	return f, created, err
}

// notesText is the to-do's notes for finding f in locale.
func (lv levy) notesText(locale string, f LevyFinding) string {
	nums := ""
	if len(f.Numbers) > 0 {
		nums = strings.ReplaceAll(localized(lv.numbersText, locale), "{list}", strings.Join(f.Numbers, ", "))
	}
	return strings.NewReplacer("{debits}", strconv.Itoa(f.Debits), "{accounts}", strconv.Itoa(f.Accounts),
		"{since}", f.Since.Format("02.01.2006"), "{numbers}", nums).Replace(localized(lv.notes, locale))
}

// --- jobs ---

// RundfunkCheckArgs runs the levy check for one household in the scope of the member who switched
// a levy template on. Ids only (§9.2). The job kinds keep the names of the first levy, the
// Rundfunkbeitrag (River stores them).
type RundfunkCheckArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (RundfunkCheckArgs) Kind() string { return "tasks.rundfunk_check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RundfunkCheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// RundfunkChecker is the part of Service the worker needs.
type RundfunkChecker interface {
	CheckRundfunk(ctx context.Context, sc scope.Scope) (LevyFinding, bool, error)
}

// RundfunkCheckWorker runs RundfunkCheckArgs.
type RundfunkCheckWorker struct {
	river.WorkerDefaults[RundfunkCheckArgs]
	svc RundfunkChecker
}

// Timeout implements river.Worker.
func (w *RundfunkCheckWorker) Timeout(*river.Job[RundfunkCheckArgs]) time.Duration {
	return 2 * time.Minute
}

// Work implements river.Worker.
func (w *RundfunkCheckWorker) Work(ctx context.Context, job *river.Job[RundfunkCheckArgs]) error {
	if _, _, err := w.svc.CheckRundfunk(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("levy check failed", err)
	}
	return nil
}

// RundfunkAllArgs is the weekly fan-out over the households with a levy template switched on.
type RundfunkAllArgs struct{}

// Kind implements river.JobArgs.
func (RundfunkAllArgs) Kind() string { return "tasks.rundfunk_check_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RundfunkAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// RundfunkAllWorker queues one check per enabled household template.
type RundfunkAllWorker struct {
	river.WorkerDefaults[RundfunkAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *RundfunkAllWorker) Work(ctx context.Context, _ *river.Job[RundfunkAllArgs]) error {
	var keys []string
	for _, t := range Templates() {
		if _, ok := levyOf(t); ok && t.Shared {
			keys = append(keys, "'"+t.Key+"'") // template keys are catalogue keys: [a-z0-9_.-]
		}
	}
	if len(keys) == 0 {
		return nil // no levy in the installation's pack
	}
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tasks: weekly household levy check per household",
		`SELECT DISTINCT ON (household_id) id, owner_id, household_id FROM task_templates
		  WHERE template_key IN (`+strings.Join(keys, ", ")+`) AND enabled AND visibility = 'household'
		  ORDER BY household_id, id`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return RundfunkCheckArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicRundfunkCheck runs the fan-out weekly (debits come monthly to yearly) and on start:
// River keeps the schedule in memory only, so without it a restart within a week postpones the
// check again. The check is cheap and makes at most one to-do per household and year.
func PeriodicRundfunkCheck() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(7*24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return RundfunkAllArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
