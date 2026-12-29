package tasks

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DeadlineDocument is what the documents → tasks sync reads of one of the caller's own extracted
// documents (the adapter in server fills it from the extraction).
type DeadlineDocument struct {
	ID         uuid.UUID
	Visibility scope.Visibility
	Source     string // upload | gmail | drive | broker
	Title      string
	DocType    string // extraction doc_type
	Issuer     string
	Date       *time.Time // document date (for a Bescheid: the day it was posted)
	Deadline   *time.Time // extraction deadline
	// ActionRequired is the extraction's action_required in the owner's language ("" = none).
	ActionRequired string
	// Text is the transcription (may be cut by the adapter); only scanned for a few legal markers.
	Text      string
	CreatedAt time.Time
	// ReceivedAt is when the document reached the household (the mail it came with; Drive's
	// times do not tell); nil = CreatedAt. A re-ingest re-creates documents with today's CreatedAt.
	ReceivedAt *time.Time
	// Claimed: a module read the document as its own kind of letter and keeps its to-dos (an energy
	// letter, §9.71): the generic deadline and action to-dos are not made, and open ones are dismissed.
	Claimed bool
}

// oldOnArrival: a document without a date of its own that reached the household more than
// actionWindow days before it was stored (a re-ingest of old mail): its action was over then.
func (d DeadlineDocument) oldOnArrival() bool {
	return d.Date == nil && d.ReceivedAt != nil && dateOnly(*d.ReceivedAt).Before(dateOnly(d.CreatedAt).AddDate(0, 0, -actionWindow))
}

// seenOn is the day the document's news is from: its own date, else when it arrived.
func (d DeadlineDocument) seenOn() time.Time {
	if d.Date != nil {
		return *d.Date
	}
	if d.ReceivedAt != nil && d.ReceivedAt.Before(d.CreatedAt) {
		return *d.ReceivedAt
	}
	return d.CreatedAt
}

// Dedupe key prefixes of the tasks the sync issues; each is followed by the document id.
const (
	keyDocDeadline = "doc.deadline:"
	keyDocAction   = "doc.action:"
	keyDocAppeal   = "doc.appeal:"
	keyDocPrepay   = "doc.prepay:"
)

// How far back the sync still issues to-dos: a deadline at most this many days overdue, an
// action without a deadline on a document at most actionWindow old (older letters were handled
// or are moot; they stay findable in documents).
const (
	overdueWindow = 30
	actionWindow  = 45
)

// docTask is one to-do the sync wants for a document.
type docTask struct {
	Key        string
	Title      string
	Notes      string
	Due        *time.Time
	Recurrence Recurrence
	Priority   Priority
	Anchor     *time.Time // nominal day of a recurring series when Due was moved off a holiday
}

// The appeal notices (ADR 0004 §3, the pack's tasks.appeals): what makes a document an official
// notice a household may appeal, which remedy it names and the to-do's texts. In Germany a
// tax_notice, or a document whose title or text says «Bescheid» and whose Rechtsbehelfsbelehrung
// names an Einspruch (AO) or a Widerspruch (VwGO/SGG). The deadline is the region's (ADR 0005:
// Appeal of the rule's appeal kind), so a region without that appeal kind gets no to-do.
var appealsKind = catalog.Kind[appealsFile, *appealsFile]{ID: "tasks.appeals", Schema: 1, UniqueKeys: true,
	RequireSource: true, Check: checkAppeals}

// appealsFile is a tasks.appeals file: the notice and the remedies, tried in order.
type appealsFile struct {
	catalog.Header `yaml:",inline"`
	// Notice makes a document a notice: Head (RE2, case-insensitive) on its title and issuer, or
	// Text on its transcription, or TextIfTaxNotice on the transcription of a tax_notice. Title
	// ({remedy}, {due}, {name}) and Notes ({date}, {served}, {remedy}, {law}, {due}) are the to-do's,
	// per locale.
	Notice struct {
		Head            string            `yaml:"head"`
		Text            string            `yaml:"text"`
		TextIfTaxNotice string            `yaml:"text_if_tax_notice"`
		Title           map[string]string `yaml:"title"`
		Notes           map[string]string `yaml:"notes"`
	} `yaml:"notice"`
	Entries []appealEntry `yaml:"entries"`
}

func (f *appealsFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

// appealEntry is one remedy: it applies when its Text is in the transcription, or the document is
// a tax_notice (TaxNotice), or its Head is in the title and issuer, unless NotText is in the
// transcription (the patterns RE2, case-insensitive). Appeal is the region port's appeal kind.
type appealEntry struct {
	catalog.Entry `yaml:",inline"`
	Appeal        region.AppealKind `yaml:"appeal"`
	Remedy        string            `yaml:"remedy"`
	Law           string            `yaml:"law"`
	Text          string            `yaml:"text,omitempty"`
	NotText       string            `yaml:"not_text,omitempty"`
	Head          string            `yaml:"head,omitempty"`
	TaxNotice     bool              `yaml:"tax_notice,omitempty"`
}

func checkAppeals(f *appealsFile) error {
	_, err := compileAppeals(f)
	return err
}

// appeals is a pack's appeal notices, compiled.
type appeals struct {
	head, text, textTax *regexp.Regexp
	title, notes        map[string]string
	rules               []appealRule
}

type appealRule struct {
	kind                region.AppealKind
	remedy, law         string
	text, notText, head *regexp.Regexp
	taxNotice           bool
}

// ci compiles an optional case-insensitive pattern; "" is nil.
func ci(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile(`(?i)(?:` + pattern + `)`)
}

func matches(re *regexp.Regexp, s string) bool { return re != nil && re.MatchString(s) }

func compileAppeals(f *appealsFile) (*appeals, error) {
	a := &appeals{title: f.Notice.Title, notes: f.Notice.Notes}
	var errs []error
	var err error
	if a.head, err = ci(f.Notice.Head); err != nil {
		errs = append(errs, fmt.Errorf("notice.head: %w", err))
	}
	if a.text, err = ci(f.Notice.Text); err != nil {
		errs = append(errs, fmt.Errorf("notice.text: %w", err))
	}
	if a.textTax, err = ci(f.Notice.TextIfTaxNotice); err != nil {
		errs = append(errs, fmt.Errorf("notice.text_if_tax_notice: %w", err))
	}
	if a.head == nil && a.text == nil && a.textTax == nil {
		errs = append(errs, errors.New("notice: no pattern"))
	}
	if a.title["en"] == "" || a.notes["en"] == "" {
		errs = append(errs, errors.New("notice: title and notes need en"))
	}
	for _, e := range f.Entries {
		r := appealRule{kind: e.Appeal, remedy: e.Remedy, law: e.Law, taxNotice: e.TaxNotice}
		var es []error
		var err error
		if r.text, err = ci(e.Text); err != nil {
			es = append(es, err)
		}
		if r.notText, err = ci(e.NotText); err != nil {
			es = append(es, err)
		}
		if r.head, err = ci(e.Head); err != nil {
			es = append(es, err)
		}
		if e.Appeal == "" || e.Remedy == "" || (r.text == nil && r.head == nil && !r.taxNotice) {
			es = append(es, errors.New("needs appeal, remedy and one of text, head, tax_notice"))
		}
		if err := errors.Join(es...); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
		a.rules = append(a.rules, r)
	}
	return a, errors.Join(errs...)
}

func appealsOf(s *catalog.Set) (*appeals, error) {
	files := catalog.Docs(s, appealsKind)
	switch len(files) {
	case 0:
		return nil, nil
	case 1:
		return compileAppeals(files[0])
	}
	return nil, errors.New("tasks.appeals: more than one file")
}

// appealOf is the remedy a document names: a notice (by its title, issuer or transcription) and
// the first rule that applies; nil when it is none or the pack has no appeals.
func appealOf(d DeadlineDocument) *appealRule {
	a := taskLex().appeals
	if a == nil {
		return nil
	}
	head := d.Title + " " + d.Issuer
	text := strings.ToLower(d.Text)
	if !matches(a.head, head) && !(d.DocType == "tax_notice" && matches(a.textTax, text)) && !matches(a.text, text) {
		return nil
	}
	for i, r := range a.rules {
		if matches(r.notText, text) {
			continue
		}
		if matches(r.text, text) || (r.taxNotice && d.DocType == "tax_notice") || matches(r.head, head) {
			return &a.rules[i]
		}
	}
	return nil
}

var yearPattern = regexp.MustCompile(`\b20[0-9]{2}\b`)

// The prepayment notices (the pack's tasks.prepayments): a notice that sets recurring prepayments
// of a tax, its due days and the to-do's texts. In Germany the Einkommensteuer-Vorauszahlungen
// (§37 EStG), due 10.3., 10.6., 10.9., 10.12., moved off weekends and the calendar's holidays
// (§108 Abs. 3 AO).
var prepaymentsKind = catalog.Kind[prepaymentsFile, *prepaymentsFile]{ID: "tasks.prepayments", Schema: 1,
	UniqueKeys: true, RequireSource: true, Check: checkPrepayments}

// prepaymentEntry is one kind of prepayment notice. A document is one when it is a tax_notice or
// its title or issuer names Issuer, and either its title names Head or its transcription Notice,
// or its transcription names Text with at least two due days as the notice prints them (Due: groups
// month and an optional year); and Zero does not set the prepayments to nothing. The patterns are
// RE2, case-insensitive. Days are the due days (MM-DD); Title ({name}) and Notes per locale.
type prepaymentEntry struct {
	catalog.Entry `yaml:",inline"`
	Issuer        string            `yaml:"issuer"`
	Head          string            `yaml:"head"`
	Notice        string            `yaml:"notice"`
	Text          string            `yaml:"text"`
	Zero          string            `yaml:"zero"`
	Due           string            `yaml:"due"`
	Days          []string          `yaml:"days"`
	Title         map[string]string `yaml:"title"`
	Notes         map[string]string `yaml:"notes"`
}

type prepaymentsFile = catalog.File[prepaymentEntry, *prepaymentEntry]

type prepayment struct {
	issuer, head, notice, text, zero, due *regexp.Regexp
	days                                  []time.Time // month and day, year 0
	title, notes                          map[string]string
}

func checkPrepayments(f *prepaymentsFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, err := e.compile(); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func (e prepaymentEntry) compile() (prepayment, error) {
	p := prepayment{title: e.Title, notes: e.Notes}
	var errs []error
	for _, f := range []struct {
		name, pattern string
		dst           **regexp.Regexp
	}{{"issuer", e.Issuer, &p.issuer}, {"head", e.Head, &p.head}, {"notice", e.Notice, &p.notice}, {"text", e.Text, &p.text},
		{"zero", e.Zero, &p.zero}, {"due", e.Due, &p.due}} {
		re, err := ci(f.pattern)
		if err != nil || re == nil {
			errs = append(errs, fmt.Errorf("%s: %v", f.name, err))
			continue
		}
		*f.dst = re
	}
	if p.due != nil && p.due.NumSubexp() != 2 {
		errs = append(errs, errors.New("due needs two groups, the month and the year"))
	}
	for _, d := range e.Days {
		t, err := time.Parse("01-02", d)
		if err != nil {
			errs = append(errs, fmt.Errorf("day %q is not MM-DD", d))
			continue
		}
		p.days = append(p.days, t)
	}
	if len(p.days) == 0 || !slices.IsSortedFunc(p.days, func(a, b time.Time) int { return a.Compare(b) }) {
		errs = append(errs, errors.New("days: at least one, in calendar order"))
	}
	if p.title["en"] == "" || p.notes["en"] == "" {
		errs = append(errs, errors.New("title and notes need en"))
	}
	return p, errors.Join(errs...)
}

func prepaymentsOf(s *catalog.Set) ([]prepayment, error) {
	var out []prepayment
	for _, f := range catalog.Docs(s, prepaymentsKind) {
		for _, e := range f.Entries {
			p, err := e.compile()
			if err != nil {
				return nil, fmt.Errorf("tasks.prepayments: %q: %w", e.Key, err)
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// prepaymentOf is the prepayment notice d is (the pack's first that fits), nil when none.
func prepaymentOf(d DeadlineDocument) *prepayment {
	text := strings.ToLower(d.Text)
	head := strings.ToLower(d.Title + " " + d.Issuer)
	ps := taskLex().prepayments
	for i, p := range ps {
		if d.DocType != "tax_notice" && !p.issuer.MatchString(head) {
			continue
		}
		if p.head.MatchString(head) || p.notice.MatchString(text) {
			if !p.zero.MatchString(text) {
				return &ps[i]
			}
			continue
		}
		if p.text.MatchString(text) && len(p.due.FindAllString(text, -1)) >= 2 && !p.zero.MatchString(text) {
			return &ps[i]
		}
	}
	return nil
}

// isPrepaymentNotice reports whether d sets prepayments (a tax's, as the pack defines them).
func isPrepaymentNotice(d DeadlineDocument) bool { return prepaymentOf(d) != nil }

// prepaymentYears are the calendar years a prepayment notice sets: the years of its dated due days
// («10.03.2027»), else the 20xx years it names from the notice's own year on (an earlier year is
// the assessed year, not one the prepayments are for).
func prepaymentYears(d DeadlineDocument) []int {
	var out []int
	add := func(m string) {
		y, _ := strconv.Atoi(m)
		if !slices.Contains(out, y) {
			out = append(out, y)
		}
	}
	if p := prepaymentOf(d); p != nil {
		for _, m := range p.due.FindAllStringSubmatch(d.Text, -1) {
			if m[2] != "" {
				add(m[2])
			}
		}
	}
	if len(out) == 0 {
		from := 0
		if d.Date != nil {
			from = d.Date.Year()
		}
		for _, m := range yearPattern.FindAllString(d.Title+" "+d.Text, -1) {
			if y, _ := strconv.Atoi(m); y >= from {
				add(m)
			}
		}
	}
	slices.Sort(out)
	return out
}

// PrepaymentYears is prepaymentYears for the tax adapter (the prepayment notices it announces).
func PrepaymentYears(d DeadlineDocument) ([]int, bool) {
	if !isPrepaymentNotice(d) {
		return nil, false
	}
	return prepaymentYears(d), true
}

// next is the first of p's due days (moved off weekends and the calendar's holidays) on or after
// today in one of years, and its nominal day; nil when none.
func (p *prepayment) next(cal region.Calendar, today time.Time, years []int) (due, nominal *time.Time) {
	for _, y := range []int{today.Year(), today.Year() + 1} {
		if !slices.Contains(years, y) {
			continue
		}
		for _, day := range p.days {
			n := time.Date(y, day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
			d := cal.NextWorkday(n, region.ForDeadline)
			if !d.Before(today) {
				return &d, &n
			}
		}
	}
	return nil, nil
}

// Recurrence words as adverbs, whole words only: «monatliche Rate», «jährlichen» (adjectives of a
// one-off) and «halbjährlich» (every six months, not a supported period) do not match. RE2's \b
// is ASCII-only, so the edges are spelled out as «not a letter».
func recurWord(words string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:` + words + `)(?:$|[^\p{L}])`)
}

// recurrence is the words of a recurring action and of «no action». The core knows the English
// and Russian ones (the UI languages the extraction writes action_required in); a pack adds its
// language's (tasks.patterns: recur.monthly, recur.quarterly, recur.yearly, no_action).
type recurrence struct {
	monthly, quarterly, yearly, noAction *regexp.Regexp
}

var coreRecurrence = map[string]string{
	"recur.monthly":   `monthly|every month|ежемесячно|каждый месяц`,
	"recur.quarterly": `quarterly|every quarter|ежеквартально|каждый квартал`,
	"recur.yearly":    `yearly|annually|every year|ежегодно|каждый год`,
	"no_action":       `none|no action( required)?|n/?a|-+|нет|не требуется|ничего`,
}

var taskPatternsKind = catalog.Kind[taskPatternsFile, *taskPatternsFile]{ID: "tasks.patterns", Schema: 1,
	UniqueKeys: true, Check: checkTaskPatterns}

type taskPatternEntry struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `yaml:"pattern"`
}

type taskPatternsFile = catalog.File[taskPatternEntry, *taskPatternEntry]

func checkTaskPatterns(f *taskPatternsFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, known := coreRecurrence[e.Key]; !known {
			errs = append(errs, fmt.Errorf("entry %q: no reader uses this pattern", e.Key))
		} else if _, err := regexp.Compile(`(?:` + e.Pattern + `)`); err != nil || e.Pattern == "" {
			errs = append(errs, fmt.Errorf("entry %q: %v", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

// recurrenceWords is the core's words with the pack's added.
func recurrenceWords(s *catalog.Set) (recurrence, error) {
	words := maps.Clone(coreRecurrence)
	seen := map[string]bool{}
	for _, f := range catalog.Docs(s, taskPatternsKind) {
		for _, e := range f.Entries {
			if seen[e.Key] {
				return recurrence{}, fmt.Errorf("tasks.patterns: %q is in two files", e.Key)
			}
			seen[e.Key] = true
			words[e.Key] += "|" + e.Pattern
		}
	}
	return recurrence{
		monthly:   recurWord(words["recur.monthly"]),
		quarterly: recurWord(words["recur.quarterly"]),
		yearly:    recurWord(words["recur.yearly"]),
		noAction:  regexp.MustCompile(`(?i)^\s*(` + words["no_action"] + `)\s*\.?\s*$`),
	}, nil
}

// recurrenceOf reads a recurrence the document's requested action states («jährlich nachweisen»).
func recurrenceOf(action string) Recurrence {
	r := taskLex().recur
	switch {
	case r.quarterly.MatchString(action):
		return RecurQuarterly
	case r.monthly.MatchString(action):
		return RecurMonthly
	case r.yearly.MatchString(action):
		return RecurYearly
	}
	return RecurNone
}

func cut(s string, n int) string {
	s = squash(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// squash collapses runs of white space into one space, keeping the no-break spaces ruAmounts puts
// inside a sum so the title does not wrap there.
func squash(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) && r != '\u00a0' && r != '\u202f'
	}), " ")
}

// maxActionTitle is where a requested action is cut for the title.
const maxActionTitle = 200

// actionText is the title and notes of a to-do for a document's requested action: the action is
// the title, and when it is too long for one the notes start with the whole of it, so the end of
// the instruction (often the actual step) can still be read.
func actionText(action, doc string) (title, notes string) {
	action = ruAmounts(squash(action))
	title = cut(action, maxActionTitle)
	if title == action {
		return title, doc
	}
	return title, cut(action, maxNotes/2) + "\n\n" + doc
}

func ddmmyyyy(t time.Time) string { return t.Format("02.01.2006") }

// planDocument returns the to-dos document d calls for on day today, titles in locale (ru|en),
// with the days of the household's region l.
//   - A notice the pack's tasks.appeals know (Germany: a Bescheid, tax_notice or «Bescheid» with a
//     Rechtsbehelfsbelehrung) with a date: «check it, Einspruch/Widerspruch by» the end of the
//     region's appeal period (Germany: one month after Bekanntgabe, §122 Abs. 2 AO: posted + 4 days
//     from 2025, moved off weekends/holidays), while it is open; escalated when a week or less is
//     left. A region without that appeal kind gets none.
//   - A private prepayment notice (tasks.prepayments; Germany: the Vorauszahlungsbescheid): the next
//     quarterly prepayment, recurring quarterly (a shared one is announced by the tax module to both
//     members instead).
//   - The extracted deadline (at most 30 days overdue) with the requested action as the title and
//     the recurrence it states; skipped when it is the appeal deadline, and for invoices that came
//     by mail (finance's «pay by» to-do covers them).
//   - Otherwise a requested action of a document from the last 45 days, without a due date.
func planDocument(d DeadlineDocument, today time.Time, locale string, l law) []docTask {
	today = dateOnly(today)
	ru := locale == "ru"
	pick := func(r, e string) string {
		if ru {
			return r
		}
		return e
	}
	name := cut(d.Title, 120)
	if name == "" {
		name = pick("документ", "document")
	}
	id := d.ID.String()
	var out []docTask
	var appealDue *time.Time
	if rule := appealOf(d); rule != nil && d.Date != nil {
		appeal, ok := l.rules.Appeal(rule.kind, *d.Date, region.ChannelPost)
		bekannt, deadline := appeal.Served, appeal.Due
		if ok && !deadline.Before(today) {
			appealDue = &deadline
			a := taskLex().appeals
			fill := strings.NewReplacer("{remedy}", rule.remedy, "{due}", ddmmyyyy(deadline), "{name}", name,
				"{date}", ddmmyyyy(*d.Date), "{served}", ddmmyyyy(bekannt), "{law}", rule.law)
			t := docTask{Key: keyDocAppeal + id, Due: &deadline, Priority: PriorityNormal,
				Title: fill.Replace(localized(a.title, locale)), Notes: fill.Replace(localized(a.notes, locale))}
			if deadline.Sub(today) <= 7*24*time.Hour {
				t.Priority = PriorityHigh
			}
			out = append(out, t)
		}
	}
	if p := prepaymentOf(d); d.Visibility == scope.Private && p != nil {
		if due, nominal := p.next(l.cal, today, prepaymentYears(d)); due != nil {
			out = append(out, docTask{Key: keyDocPrepay + id, Due: due, Anchor: nominal, Recurrence: RecurQuarterly, Priority: PriorityNormal,
				Title: strings.ReplaceAll(localized(p.title, locale), "{name}", name), Notes: localized(p.notes, locale)})
		}
	}
	action := strings.TrimSpace(d.ActionRequired)
	if taskLex().recur.noAction.MatchString(action) {
		action = ""
	}
	mailInvoice := d.Source == "gmail" && (d.DocType == "invoice" || d.DocType == "receipt")
	switch {
	case d.Claimed:
		// The claiming module's to-dos cover the deadline and the action.
	case d.Deadline != nil && !mailInvoice:
		due := dateOnly(*d.Deadline)
		if due.Before(today.AddDate(0, 0, -overdueWindow)) || (appealDue != nil && due.Equal(*appealDue)) {
			break
		}
		title := fmt.Sprintf(pick("Срок по документу: %s", "Document deadline: %s"), name)
		notes := ""
		if action != "" {
			title, notes = actionText(action, fmt.Sprintf(pick("Документ: %s", "Document: %s"), name))
		}
		t := docTask{Key: keyDocDeadline + id, Title: title, Notes: notes, Due: &due, Priority: PriorityNormal,
			Recurrence: recurrenceOf(action)}
		out = append(out, t)
	case action != "" && !mailInvoice:
		if dateOnly(d.seenOn()).Before(today.AddDate(0, 0, -actionWindow)) {
			break
		}
		title, notes := actionText(action, fmt.Sprintf(pick("Документ: %s", "Document: %s"), name))
		out = append(out, docTask{Key: keyDocAction + id, Title: title, Priority: PriorityNormal, Notes: notes})
	}
	return out
}

// localized is a text's locale variant, else its English one.
func localized(t map[string]string, locale string) string {
	if s, ok := t[locale]; ok && s != "" {
		return s
	}
	return t["en"]
}
