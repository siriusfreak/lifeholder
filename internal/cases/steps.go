package cases

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taskport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Step is a suggested next step of a case kind: a to-do with a computed due day and its legal basis
// (the pack's cases.steps, with the link to the law from cases.links). Nothing is created until a
// person adds it.
type Step struct {
	Key   string
	Title string
	Notes string
	Law   string
	URL   string
	Due   *time.Time
}

type stepDef struct {
	key string
	// title, notes and noBescheid are per locale (the catalogue's), en required; a locale without
	// a title reads English.
	title, notes map[string]string
	law, url     string
	// due computes the due day from a day (the opening day, or the notice's date) under the
	// household's deadline rules; nil when the rules give none.
	due func(rules region.DeadlineRules, from time.Time) *time.Time
	// fromBescheid: the due day counts from the date of the latest notice in the case (dueFrom),
	// not from the opening day; without one the step has no due day and says why.
	fromBescheid bool
	noBescheid   map[string]string
}

// in is d's text of m in locale: the locale's when the step has a title in it, else its
// language's ("de-AT" reads de), else English.
func (d stepDef) in(m map[string]string, locale string) string {
	for _, l := range []string{locale, string(i18n.Locale(locale).Language())} {
		if _, ok := d.title[l]; ok {
			return m[l]
		}
	}
	return m["en"]
}

// The steps of the case kinds are the country pack's (ADR 0004 §3): cases.steps lists the steps
// (key, texts per locale, the law and a link of cases.links, the due rule) and, per case kind, the
// steps it suggests in order; cases.links are the deep links to the law with their sources. The
// steps take no household, so they are the installation's pack's (one country per installation,
// owner decision 2), bound at the start by UseCatalogs. Without a pack a case suggests no steps.
//
// A step's due is one of days (from the opening day), months (calendar months by the region's
// rules), limitation_years (31 December of the opening year plus that many years: a claim's
// regular limitation period) or appeal: tax_notice (the region's appeal deadline against a tax
// notice dated on the case's latest notice; from_notice, with no_notice saying why there is none
// yet). notice_title names a notice by its title (Germany: «Bescheid»).
var (
	stepsKind = catalog.Kind[stepsFile, *stepsFile]{ID: "cases.steps", Schema: 1, UniqueKeys: true, Check: checkSteps}
	linksKind = catalog.Kind[linksFile, *linksFile]{ID: "cases.links", Schema: 1, UniqueKeys: true, RequireSource: true,
		Check: checkLinks}
)

func init() {
	catalog.Declare(stepsKind)
	catalog.Declare(linksKind)
}

type stepsFile struct {
	catalog.Header `yaml:",inline"`
	NoticeTitle    string            `yaml:"notice_title"`
	Kinds          map[Kind][]string `yaml:"kinds"`
	Entries        []stepEntry       `yaml:"entries"`
}

func (f *stepsFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

type stepEntry struct {
	catalog.Entry `yaml:",inline"`
	// Step is the step's key in the API (default: the entry key).
	Step       string            `yaml:"step,omitempty"`
	Title      map[string]string `yaml:"title"`
	Notes      map[string]string `yaml:"notes,omitempty"`
	Law        string            `yaml:"law,omitempty"`
	Link       string            `yaml:"link,omitempty"`
	Due        *dueSpec          `yaml:"due,omitempty"`
	FromNotice bool              `yaml:"from_notice,omitempty"`
	NoNotice   map[string]string `yaml:"no_notice,omitempty"`
}

type dueSpec struct {
	Days            int    `yaml:"days,omitempty"`
	Months          int    `yaml:"months,omitempty"`
	LimitationYears int    `yaml:"limitation_years,omitempty"`
	Appeal          string `yaml:"appeal,omitempty"`
}

// linkEntry is one deep link: its source is the page (label, URL, when it was checked).
type linkEntry struct {
	catalog.Entry `yaml:",inline"`
}

type linksFile = catalog.File[linkEntry, *linkEntry]

func checkLinks(f *linksFile) error {
	var errs []error
	for _, e := range f.Entries {
		if src := e.SourceOr(&f.Header); src == nil || !strings.HasPrefix(src.URL, "https://") {
			errs = append(errs, fmt.Errorf("entry %q: a link needs a source with an https URL", e.Key))
		}
	}
	return errors.Join(errs...)
}

func checkSteps(f *stepsFile) error {
	var errs []error
	keys := map[string]bool{}
	for _, e := range f.Entries {
		keys[e.Key] = true
		if _, err := e.def(nil); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	for k, steps := range f.Kinds {
		if !slices.Contains(Kinds, k) {
			errs = append(errs, fmt.Errorf("kinds: %q is no case kind", k))
		}
		for _, st := range steps {
			if !keys[st] {
				errs = append(errs, fmt.Errorf("kinds: %s: no step %q", k, st))
			}
		}
	}
	return errors.Join(errs...)
}

// def is the entry as a stepDef; links resolves its link (nil: not checked).
func (e stepEntry) def(links map[string]string) (stepDef, error) {
	d := stepDef{key: e.Key, title: maps.Clone(e.Title), notes: e.Notes, law: e.Law, fromBescheid: e.FromNotice,
		noBescheid: e.NoNotice}
	if e.Step != "" {
		d.key = e.Step
	}
	if d.title["en"] == "" {
		return d, errors.New("title needs en")
	}
	if d.title == nil {
		d.title = map[string]string{}
	}
	if d.title["ru"] == "" {
		d.title["ru"] = d.title["en"]
	}
	if e.Link != "" && links != nil {
		u, ok := links[e.Link]
		if !ok {
			return d, fmt.Errorf("link %q is in no cases.links file", e.Link)
		}
		d.url = u
	}
	if e.Due != nil {
		n := 0
		for _, set := range []bool{e.Due.Days > 0, e.Due.Months > 0, e.Due.LimitationYears > 0, e.Due.Appeal != ""} {
			if set {
				n++
			}
		}
		switch {
		case n != 1:
			return d, errors.New("due needs exactly one of days, months, limitation_years, appeal")
		case e.Due.Days > 0:
			d.due = days(e.Due.Days)
		case e.Due.Months > 0:
			d.due = months(e.Due.Months)
		case e.Due.LimitationYears > 0:
			d.due = limitationEnd(e.Due.LimitationYears)
		case e.Due.Appeal == "tax_notice":
			d.due = einspruchEnd
		default:
			return d, fmt.Errorf("due.appeal %q: only tax_notice", e.Due.Appeal)
		}
	}
	if e.FromNotice && (e.Due == nil || e.Due.Appeal == "" || d.noBescheid["en"] == "") {
		return d, errors.New("from_notice needs due.appeal and no_notice")
	}
	return d, nil
}

// stepsLexicon is the installation's pack's steps.
type stepsLexicon struct {
	byKind      map[Kind][]stepDef
	noticeTitle *regexp.Regexp
}

var activeSteps atomic.Pointer[stepsLexicon]

func stepsLex() *stepsLexicon {
	if l := activeSteps.Load(); l != nil {
		return l
	}
	return &stepsLexicon{}
}

// UseCatalogs binds the case steps of the installation's country pack (its catalogue set; nil for
// an installation without a pack: no steps). The composition root calls it once at the start,
// after the packs are enabled.
func UseCatalogs(s *catalog.Set) error {
	links := map[string]string{}
	for _, f := range catalog.Docs(s, linksKind) {
		for _, e := range f.Entries {
			if _, dup := links[e.Key]; dup {
				return fmt.Errorf("cases.links: %q is in two files", e.Key)
			}
			links[e.Key] = e.SourceOr(&f.Header).URL
		}
	}
	l := &stepsLexicon{byKind: map[Kind][]stepDef{}}
	files := catalog.Docs(s, stepsKind)
	if len(files) > 1 {
		return errors.New("cases.steps: more than one file")
	}
	for _, f := range files {
		defs := map[string]stepDef{}
		for _, e := range f.Entries {
			d, err := e.def(links)
			if err != nil {
				return fmt.Errorf("cases.steps: %q: %w", e.Key, err)
			}
			defs[e.Key] = d
		}
		for k, keys := range f.Kinds {
			for _, key := range keys {
				l.byKind[k] = append(l.byKind[k], defs[key])
			}
		}
		if f.NoticeTitle != "" {
			re, err := regexp.Compile(`(?i)(?:` + f.NoticeTitle + `)`)
			if err != nil {
				return fmt.Errorf("cases.steps: notice_title: %w", err)
			}
			l.noticeTitle = re
		}
	}
	activeSteps.Store(l)
	return nil
}

func days(n int) func(region.DeadlineRules, time.Time) *time.Time {
	return func(_ region.DeadlineRules, t time.Time) *time.Time { d := t.AddDate(0, 0, n); return &d }
}

// months adds calendar months by the region's rules (§188 Abs. 2, 3 BGB: 31 August + 6 months =
// 28/29 February, not Go's overflow into March).
func months(n int) func(region.DeadlineRules, time.Time) *time.Time {
	return func(rules region.DeadlineRules, t time.Time) *time.Time { d := rules.AddMonths(t, n); return &d }
}

// limitationEnd is the end of a regular limitation period of n years for a claim that arose (and
// became known) on day t: n years from the end of that year (Germany: three, §195, §199 Abs. 1 BGB).
func limitationEnd(n int) func(region.DeadlineRules, time.Time) *time.Time {
	return func(_ region.DeadlineRules, t time.Time) *time.Time {
		d := time.Date(t.Year()+n, 12, 31, 0, 0, 0, 0, time.UTC)
		return &d
	}
}

// einspruchEnd: the Einspruch deadline of a Bescheid dated (posted) on t, by the household's
// deadline rules (DE: §122 Abs. 2 Nr. 1 AO Bekanntgabe, §355 Abs. 1 AO one month, §108 AO with
// §188 Abs. 2, 3 BGB month ends, moved off weekends and the Land's holidays); nil in a region
// without an appeal against a tax notice. t is the Bescheid's date, never the case's opening day:
// a step without a Bescheid in the case has no due day.
func einspruchEnd(rules region.DeadlineRules, t time.Time) *time.Time {
	d, ok := taxAppeal(rules, t)
	if !ok {
		return nil
	}
	return &d.Due
}

// taxAppeal is the deadline of the region's appeal against a tax notice (the appeal kind whose
// documents include tax_notice: the Einspruch in Germany) issued on issued and sent by post; false
// when the region has none.
func taxAppeal(rules region.DeadlineRules, issued time.Time) (region.Deadline, bool) {
	for _, k := range rules.AppealKinds() {
		if slices.Contains(k.Documents, "tax_notice") {
			return rules.Appeal(k.Kind, issued, region.ChannelPost)
		}
	}
	return region.Deadline{}, false
}

// Steps returns the suggested steps of a visible case, in the caller's locale, their due days by
// the deadline rules of the caller's household (Deps.Regions).
func (s *Service) Steps(ctx context.Context, sc scope.Scope, caseID uuid.UUID) ([]Step, error) {
	_, rules := region.Resolve(ctx, s.regions, sc)
	var c Case
	var locale string
	var bescheid *time.Time
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if c, err = getCase(ctx, tx, caseID); err != nil {
			return err
		}
		locale = userLocale(ctx, tx)
		if !slices.ContainsFunc(stepsLex().byKind[c.Kind], func(d stepDef) bool { return d.fromBescheid }) {
			return nil
		}
		items, err := s.items(ctx, tx, sc, caseID)
		if err != nil {
			return err
		}
		bescheid = latestBescheid(items)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return steps(rules, c.Kind, c.OpenedOn, bescheid, locale), nil
}

// latestBescheid is the date of the newest visible document in the case titled as a notice (the
// pack's notice_title; Germany: a Bescheid).
func latestBescheid(items []Item) *time.Time {
	notice := stepsLex().noticeTitle
	if notice == nil {
		return nil
	}
	var out *time.Time
	for _, it := range items {
		if it.Kind != ItemDocument || it.Unavailable || it.OccurredOn == nil || !notice.MatchString(it.Title) {
			continue
		}
		if out == nil || it.OccurredOn.After(*out) {
			out = it.OccurredOn
		}
	}
	return out
}

func steps(rules region.DeadlineRules, k Kind, opened time.Time, bescheid *time.Time, locale string) []Step {
	defs := stepsLex().byKind[k]
	out := make([]Step, 0, len(defs))
	for _, d := range defs {
		st := Step{Key: d.key, Title: d.in(d.title, locale), Notes: d.in(d.notes, locale), Law: d.law, URL: d.url}
		switch {
		case d.fromBescheid && bescheid != nil:
			st.Due = d.due(rules, *bescheid)
		case d.fromBescheid:
			st.Notes += " " + d.in(d.noBescheid, locale)
		case d.due != nil:
			st.Due = d.due(rules, opened)
		}
		out = append(out, st)
	}
	return out
}

func userLocale(ctx context.Context, tx pgx.Tx) string {
	var l string
	if err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l); err != nil {
		return "en"
	}
	return l
}

func taskNew(c Case, t NewTask, key string) taskport.NewTask {
	vis := scope.Private
	if c.Visibility == scope.Household {
		vis = scope.Household
	}
	notes := t.Notes
	if notes == "" {
		notes = c.Title
	}
	return taskport.NewTask{Title: t.Title, Notes: notes, Due: t.Due, SourceKind: SubjectCase, SourceID: c.ID,
		DedupeKey: key, Visibility: vis}
}
