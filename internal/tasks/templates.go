package tasks

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SourceTemplate is the source kind of the to-dos a template makes (source id = the template row).
const SourceTemplate = "task_template"

// Template is one entry of the opt-in template pack: a household chore (one per household) or a
// private yearly admin check (one per member).
type Template struct {
	Key string
	// Shared: one household-visible series per household; otherwise private, one per member.
	Shared bool
	// Every/Unit/From is the recurrence; Every 0 = a one-off to-do (a certificate's renewal, made
	// again when the expiry date changes).
	Every int
	Unit  Unit
	From  RecurFrom
	// NeedsCertDate: the to-do is planned from cert_expires_on (Germany: the ELSTER certificate),
	// CertLeadDays ahead.
	NeedsCertDate bool
	CertLeadDays  int
	// Levy is the household levy (tasks.levies, levies.go) whose double payment the template also
	// looks for in household data; "" none.
	Levy         string
	title, notes map[string]string
	// firstDue is the default first due day from today (in the household's zone).
	firstDue func(today time.Time) time.Time
}

// Template keys: the core's chores, and the German pack's admin checks (packs/de/data/tasks), whose
// keys are stored in task_templates.
const (
	TplSmokeAlarms     = "smoke_alarms"
	TplDescaling       = "descaling"
	TplBikeService     = "bike_service"
	TplElsterCert      = "elster_cert"
	TplSchufa          = "schufa"
	TplRundfunkCheck   = "rundfunk_check"
	TplDentalBonusheft = "dental_bonusheft"
)

func inDays(n int) func(time.Time) time.Time {
	return func(today time.Time) time.Time { return today.AddDate(0, 0, n) }
}

// nextOn is the next month/day on or after today.
func nextOn(m time.Month, d int) func(time.Time) time.Time {
	return func(today time.Time) time.Time {
		t := time.Date(today.Year(), m, d, 0, 0, 0, 0, time.UTC)
		if t.Before(today) {
			t = t.AddDate(1, 0, 0)
		}
		return t
	}
}

// onOrIn is month/day of this year, or n days from today once that day has passed (a check that
// counts per calendar year: this year's must still happen).
func onOrIn(m time.Month, d, n int) func(time.Time) time.Time {
	return func(today time.Time) time.Time {
		t := time.Date(today.Year(), m, d, 0, 0, 0, 0, time.UTC)
		if today.After(t) {
			return today.AddDate(0, 0, n)
		}
		return t
	}
}

// coreTemplates are the chores of every household, in the order the UI shows them; a pack's
// tasks.templates replace a core template of the same key in place and add their own after them.
var coreTemplates = []Template{
	{Key: TplSmokeAlarms, Shared: true, Every: 1, Unit: UnitYear, From: FromDue, firstDue: inDays(7),
		title: map[string]string{
			"ru": "Проверить дымовые извещатели: кнопка теста, батарейки",
			"en": "Test the smoke alarms: test button, batteries"},
		notes: map[string]string{
			"ru": "Нажмите кнопку теста на каждом извещателе и замените слабые батарейки.",
			"en": "Press the test button of every alarm and replace weak batteries."}},
	{Key: TplDescaling, Shared: true, Every: 3, Unit: UnitMonth, From: FromCompletion, firstDue: inDays(7),
		title: map[string]string{
			"ru": "Удалить накипь: чайник, кофемашина, душевые лейки",
			"en": "Descale: kettle, coffee machine, shower heads"},
		notes: map[string]string{
			"ru": "Повторяется через 3 месяца после выполнения.",
			"en": "Comes back three months after it was done."}},
	{Key: TplBikeService, Shared: true, Every: 1, Unit: UnitYear, From: FromDue, firstDue: nextOn(time.March, 15),
		title: map[string]string{
			"ru": "Сервис велосипедов: тормоза, цепь, свет, шины",
			"en": "Bike service: brakes, chain, lights, tyres"},
		notes: map[string]string{"ru": "", "en": ""}},
}

// The pack's templates (ADR 0004 §3): tasks.templates, one entry per template in the order the UI
// shows them. first_due is the default first due day: in_days from today, or on (MM-DD) the next
// such day, or on this year's and passed_in_days from today once it has passed. cert_date plans the
// one-off to-do lead_days before the certificate's expiry instead (every is then 0); levy names the
// household levy the template checks (tasks.levies). title and notes are per locale, en required;
// {date} in a title is the certificate's expiry.
var templatesKind = catalog.Kind[templatesFile, *templatesFile]{ID: "tasks.templates", Schema: 1, UniqueKeys: true,
	Check: checkTemplates}

type templateEntry struct {
	catalog.Entry `yaml:",inline"`
	Shared        bool              `yaml:"shared,omitempty"`
	Every         int               `yaml:"every,omitempty"`
	Unit          Unit              `yaml:"unit,omitempty"`
	From          RecurFrom         `yaml:"from,omitempty"`
	FirstDue      *firstDueSpec     `yaml:"first_due,omitempty"`
	CertDate      *certDateSpec     `yaml:"cert_date,omitempty"`
	Levy          string            `yaml:"levy,omitempty"`
	Title         map[string]string `yaml:"title"`
	Notes         map[string]string `yaml:"notes"`
}

type firstDueSpec struct {
	InDays       int    `yaml:"in_days,omitempty"`
	On           string `yaml:"on,omitempty"`
	PassedInDays int    `yaml:"passed_in_days,omitempty"`
}

type certDateSpec struct {
	LeadDays int `yaml:"lead_days"`
}

type templatesFile = catalog.File[templateEntry, *templateEntry]

func checkTemplates(f *templatesFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, err := e.template(); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

// template is the entry as a Template.
func (e templateEntry) template() (Template, error) {
	t := Template{Key: e.Key, Shared: e.Shared, Every: e.Every, Unit: e.Unit, From: e.From, Levy: e.Levy,
		title: e.Title, notes: e.Notes}
	if e.Title["en"] == "" {
		return t, errors.New("title needs en")
	}
	if _, ok := e.Notes["en"]; !ok {
		return t, errors.New("notes need en (it may be empty)")
	}
	switch {
	case e.CertDate != nil:
		if e.Every != 0 || e.FirstDue != nil || e.CertDate.LeadDays < 1 || e.CertDate.LeadDays > 366 {
			return t, errors.New("a cert_date template is a one-off (no every, no first_due) with lead_days 1-366")
		}
		t.NeedsCertDate, t.CertLeadDays = true, e.CertDate.LeadDays
		return t, nil
	case e.Every < 1 || e.Every > 100:
		return t, errors.New("every must be 1-100 (a one-off needs cert_date)")
	case e.Unit != UnitDay && e.Unit != UnitWeek && e.Unit != UnitMonth && e.Unit != UnitYear:
		return t, fmt.Errorf("unit %q", e.Unit)
	case e.From != FromDue && e.From != FromCompletion:
		return t, fmt.Errorf("from %q", e.From)
	case e.FirstDue == nil:
		return t, errors.New("first_due is missing")
	}
	fd := *e.FirstDue
	switch {
	case fd.On == "" && fd.InDays > 0 && fd.PassedInDays == 0:
		t.firstDue = inDays(fd.InDays)
	case fd.On != "" && fd.InDays == 0:
		day, err := time.Parse("01-02", fd.On)
		if err != nil {
			return t, fmt.Errorf("first_due.on %q is not MM-DD", fd.On)
		}
		if fd.PassedInDays > 0 {
			t.firstDue = onOrIn(day.Month(), day.Day(), fd.PassedInDays)
		} else {
			t.firstDue = nextOn(day.Month(), day.Day())
		}
	default:
		return t, errors.New("first_due needs in_days or on (with passed_in_days)")
	}
	return t, nil
}

// templatesOf merges the pack's templates over the core's.
func templatesOf(s *catalog.Set) ([]Template, error) {
	out := slices.Clone(coreTemplates)
	seen := map[string]bool{}
	for _, f := range catalog.Docs(s, templatesKind) {
		for _, e := range f.Entries {
			if seen[e.Key] {
				return nil, fmt.Errorf("tasks.templates: %q is in two files", e.Key)
			}
			seen[e.Key] = true
			t, err := e.template()
			if err != nil {
				return nil, fmt.Errorf("tasks.templates: %q: %w", e.Key, err)
			}
			if i := slices.IndexFunc(out, func(c Template) bool { return c.Key == t.Key }); i >= 0 {
				out[i] = t
			} else {
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// Templates is the template pack, in the order the UI shows it: the core's chores and the
// installation's pack's (UseCatalogs).
func Templates() []Template { return taskLex().templates }

// TemplateByKey finds a template of the pack.
func TemplateByKey(key string) (Template, bool) {
	for _, t := range Templates() {
		if t.Key == key {
			return t, true
		}
	}
	return Template{}, false
}

// Title is the template's to-do title in locale (en default); certDate fills the certificate's date.
func (t Template) Title(locale string, certDate *time.Time) string {
	s := t.title[locale]
	if s == "" {
		s = t.title["en"]
	}
	if certDate != nil {
		s = strings.ReplaceAll(s, "{date}", certDate.Format("02.01.2006"))
	}
	return s
}

func (t Template) notesIn(locale string) string {
	if s, ok := t.notes[locale]; ok {
		return s
	}
	return t.notes["en"]
}

func (t Template) visibility() scope.Visibility {
	if t.Shared {
		return scope.Household
	}
	return scope.Private
}

// TemplateState is a template as the caller sees it.
type TemplateState struct {
	Template
	Enabled bool
	// EnabledByMe is false for a household template another member switched on; EnabledBy is who.
	EnabledByMe   bool
	EnabledBy     uuid.UUID
	CertExpiresOn *time.Time
	// Next is the open to-do the template made (nil when none is open).
	Next *Task
	// Rundfunk is the levy check's double-payment finding over household-visible bookings
	// (templates with a Levy that are on, when finance is wired); the API calls it rundfunk.
	Rundfunk *LevyFinding
}

// TemplateChange switches a template on or off. FirstDue overrides the default first due day;
// CertExpiresOn is a certificate template's expiry (needed to switch it on, and a new date
// replaces the open renewal to-do).
type TemplateChange struct {
	Enabled       bool
	FirstDue      *time.Time
	CertExpiresOn *time.Time
}

type templateRow struct {
	id      uuid.UUID
	owner   uuid.UUID
	enabled bool
	cert    *time.Time
}

// templateRow reads the caller's row of tpl: the household's for a shared template, the caller's
// own otherwise. forUpdate locks it. ok is false when there is none.
func readTemplateRow(ctx context.Context, tx pgx.Tx, tpl Template, forUpdate bool) (templateRow, bool, error) {
	q := `SELECT id, owner_id, enabled, cert_expires_on FROM task_templates WHERE template_key = $1 AND `
	if tpl.Shared {
		q += `visibility = 'household'`
	} else {
		q += `owner_id = lh_user_id()`
	}
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var r templateRow
	err := tx.QueryRow(ctx, q, tpl.Key).Scan(&r.id, &r.owner, &r.enabled, &r.cert)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// openTemplateTask is the open to-do made from template row id (visible in the caller's scope).
func openTemplateTask(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Task, error) {
	t, err := scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks
		WHERE source_kind = $1 AND source_id = $2 AND status = 'open' ORDER BY due_on NULLS LAST, created_at LIMIT 1`,
		SourceTemplate, id))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Templates lists the template pack with the caller's state of each.
func (s *Service) Templates(ctx context.Context, sc scope.Scope) ([]TemplateState, error) {
	all := Templates()
	out := make([]TemplateState, 0, len(all))
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, tpl := range all {
			st, err := s.templateState(ctx, tx, sc, tpl)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		if lv, ok := levyOf(out[i].Template); ok && out[i].Enabled && s.bookings != nil {
			f, err := s.levyFinding(ctx, sc, lv)
			if err != nil {
				return nil, err
			}
			out[i].Rundfunk = &f
		}
	}
	return out, nil
}

func (s *Service) templateState(ctx context.Context, tx pgx.Tx, sc scope.Scope, tpl Template) (TemplateState, error) {
	st := TemplateState{Template: tpl}
	row, ok, err := readTemplateRow(ctx, tx, tpl, false)
	if err != nil || !ok {
		return st, err
	}
	st.Enabled, st.EnabledByMe, st.EnabledBy, st.CertExpiresOn = row.enabled, row.owner == sc.UserID, row.owner, row.cert
	if row.enabled {
		st.Next, err = openTemplateTask(ctx, tx, row.id)
	}
	return st, err
}

// SetTemplate switches a template on (making its first to-do unless one is open) or off
// (dismissing its open to-dos). Either member may switch a household template; a private one is
// the caller's own.
func (s *Service) SetTemplate(ctx context.Context, sc scope.Scope, key string, ch TemplateChange) (TemplateState, error) {
	tpl, ok := TemplateByKey(key)
	if !ok {
		return TemplateState{}, ErrNotFound
	}
	if ch.CertExpiresOn != nil {
		d := dateOnly(*ch.CertExpiresOn)
		ch.CertExpiresOn = &d
	}
	if ch.FirstDue != nil {
		d := dateOnly(*ch.FirstDue)
		ch.FirstDue = &d
	}
	if ch.CertExpiresOn != nil && !tpl.NeedsCertDate {
		return TemplateState{}, fmt.Errorf("%w: cert_expires_on is for a certificate template only", ErrInvalid)
	}
	var st TemplateState
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		row, ok, err := readTemplateRow(ctx, tx, tpl, true)
		if err != nil {
			return err
		}
		if !ch.Enabled {
			if ok {
				if _, err := tx.Exec(ctx, `UPDATE task_templates SET enabled = false WHERE id = $1`, row.id); err != nil {
					return mapPGError(err)
				}
				if err := s.dismissTemplateTasks(ctx, tx, sc, row.id); err != nil {
					return err
				}
			}
			st, err = s.templateState(ctx, tx, sc, tpl)
			return err
		}
		cert := ch.CertExpiresOn
		if cert == nil && ok {
			cert = row.cert
		}
		if tpl.NeedsCertDate && cert == nil {
			return fmt.Errorf("%w: the certificate's expiry date is needed", ErrInvalid)
		}
		certChanged := ok && ch.CertExpiresOn != nil && (row.cert == nil || !row.cert.Equal(*ch.CertExpiresOn))
		if !ok {
			if row, err = s.insertTemplateRow(ctx, tx, sc, tpl, cert); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `UPDATE task_templates SET enabled = true, cert_expires_on = $2 WHERE id = $1`,
			row.id, cert); err != nil {
			return mapPGError(err)
		}
		if certChanged {
			if err := s.dismissTemplateTasks(ctx, tx, sc, row.id); err != nil {
				return err
			}
		}
		open, err := openTemplateTask(ctx, tx, row.id)
		if err != nil {
			return err
		}
		if open == nil {
			if err := s.createFromTemplate(ctx, tx, sc, tpl, row.id, ch.FirstDue, cert); err != nil {
				return err
			}
		}
		st, err = s.templateState(ctx, tx, sc, tpl)
		return err
	})
	return st, err
}

// insertTemplateRow adds the template row; when another member switched a household template on
// at the same moment, theirs is used.
func (s *Service) insertTemplateRow(ctx context.Context, tx pgx.Tx, sc scope.Scope, tpl Template, cert *time.Time) (templateRow, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO task_templates (owner_id, household_id, visibility, template_key, cert_expires_on)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		sc.UserID, sc.HouseholdID, string(tpl.visibility()), tpl.Key, cert); err != nil {
		return templateRow{}, err
	}
	row, ok, err := readTemplateRow(ctx, tx, tpl, true)
	if err == nil && !ok {
		err = fmt.Errorf("tasks: template %s vanished", tpl.Key)
	}
	return row, err
}

// createFromTemplate makes a template's to-do in the caller's locale: a certificate's renewal
// CertLeadDays before the expiry (snoozed until then, so it appears that day), otherwise the first
// occurrence of the series (on firstDue or the template's default day).
func (s *Service) createFromTemplate(ctx context.Context, tx pgx.Tx, sc scope.Scope, tpl Template, rowID uuid.UUID,
	firstDue, cert *time.Time) error {
	locale, err := ownLocale(ctx, tx)
	if err != nil {
		return err
	}
	today := s.today()
	n := NewTask{Title: tpl.Title(locale, cert), Notes: tpl.notesIn(locale), SourceKind: SourceTemplate, SourceID: rowID,
		Visibility: tpl.visibility(), Origin: OriginUser}
	switch {
	case tpl.NeedsCertDate:
		due := cert.AddDate(0, 0, -tpl.CertLeadDays)
		n.Due = &due
		if due.After(today) {
			n.SnoozedUntil = &due
		}
		if !today.Before(*cert) {
			n.Priority = PriorityHigh // already expired
		}
	default:
		due := tpl.firstDue(today)
		if firstDue != nil {
			due = *firstDue
		}
		n.Due, n.RecurEvery, n.RecurUnit, n.RecurFrom = &due, tpl.Every, tpl.Unit, tpl.From
	}
	_, _, err = s.createTx(ctx, tx, sc, n, nil)
	return err
}

// dismissTemplateTasks dismisses the open to-dos of template row id the caller may change.
func (s *Service) dismissTemplateTasks(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT id FROM tasks WHERE source_kind = $1 AND source_id = $2 AND status = 'open'
		AND (owner_id = lh_user_id() OR visibility = 'household')`, SourceTemplate, id)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	dismissed := StatusDismissed
	for _, tid := range ids {
		t, err := updateTask(ctx, tx, tid, Patch{Status: &dismissed, actor: sc.UserID}, s.clock.Now())
		if err != nil {
			return err
		}
		if err := s.publisher.Publish(ctx, tx, s.event(t, KindUpdated, sc, t.Visibility, "user")); err != nil {
			return err
		}
	}
	return nil
}

// The tasks module's catalogues (ADR 0004 §3): the template pack (tasks.templates, above), the
// appeal and prepayment notices the documents sync reads (tasks.appeals, tasks.prepayments,
// docplan.go), the words of recurring actions (tasks.patterns) and the household levies
// (tasks.levies, levies.go) are the country pack's (packs/<id>/data/tasks, levies). The readers
// take no household, so they read the installation's pack (one country per installation, owner
// decision 2), bound at the start by UseCatalogs. Without a pack a household has the core's chores,
// no appeal, prepayment or levy check, and the English and Russian recurrence words.
func init() {
	catalog.Declare(templatesKind)
	catalog.Declare(appealsKind)
	catalog.Declare(prepaymentsKind)
	catalog.Declare(taskPatternsKind)
	catalog.Declare(leviesKind)
}

// taskLexicon is one pack's tasks catalogues, compiled, or the neutral defaults.
type taskLexicon struct {
	templates   []Template
	appeals     *appeals
	prepayments []prepayment
	recur       recurrence
	levies      map[string]levy
}

var (
	neutralTasks = mustTaskLexicon(nil)
	activeTasks  atomic.Pointer[taskLexicon]
)

func mustTaskLexicon(s *catalog.Set) *taskLexicon {
	l, err := newTaskLexicon(s)
	if err != nil {
		panic("internal/tasks: " + err.Error())
	}
	return l
}

func taskLex() *taskLexicon {
	if l := activeTasks.Load(); l != nil {
		return l
	}
	return neutralTasks
}

// UseCatalogs binds the tasks catalogues of the installation's country pack (its catalogue set;
// nil for an installation without a pack: the country-neutral defaults). The composition root
// calls it once at the start, after the packs are enabled; an error (a template naming a levy no
// file gives) stops the start.
func UseCatalogs(s *catalog.Set) error {
	l, err := newTaskLexicon(s)
	if err != nil {
		return err
	}
	activeTasks.Store(l)
	return nil
}

func newTaskLexicon(s *catalog.Set) (*taskLexicon, error) {
	l := &taskLexicon{}
	var err error
	if l.templates, err = templatesOf(s); err != nil {
		return nil, err
	}
	if l.appeals, err = appealsOf(s); err != nil {
		return nil, err
	}
	if l.prepayments, err = prepaymentsOf(s); err != nil {
		return nil, err
	}
	if l.recur, err = recurrenceWords(s); err != nil {
		return nil, err
	}
	if l.levies, err = leviesOf(s); err != nil {
		return nil, err
	}
	for _, t := range l.templates {
		if _, ok := l.levies[t.Levy]; t.Levy != "" && !ok {
			return nil, fmt.Errorf("tasks.templates: %q checks the levy %q, which no tasks.levies file gives", t.Key, t.Levy)
		}
	}
	return l, nil
}
