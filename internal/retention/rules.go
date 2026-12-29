package retention

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Rule codes, in the order they are tried: the first that matches a document decides.
const (
	RuleNeverPermit = "never_permit" // Pass, Aufenthaltstitel, Einbürgerung, Führerschein
	RuleNeverCivil  = "never_civil"  // Urkunden, Zeugnisse, Testament, Erbschein, Grundbuch
	RulePayslip     = "payslip"      // payslips, Lohnsteuerbescheinigung: until the Kontenklärung
	RuleLease       = "lease"        // Mietvertrag and Kaution: six months after the Kaution is repaid
	RuleHandwerker  = "handwerker"   // §14b UStG: a Handwerker invoice, 2 years after the year
	RuleTax         = "tax_evidence" // Belege of a tax year: until the Bescheid is final / the Festsetzungsfrist
	RuleInvoice     = "invoice"      // other invoices: the regular limitation period
	RuleReceipt     = "receipt"      // receipts: the statutory warranty
)

// Conditions a date waits on ("" = the date alone decides).
const (
	CondKontenklaerung = "kontenklaerung"    // the Versicherungsverlauf does not yet cover the year without gaps
	CondOwnerPension   = "owner_pension"     // another member's payslip: only its owner's pension data decides
	CondKautionOpen    = "kaution_open"      // a Mietkaution is still expected
	CondKautionUnknown = "kaution_untracked" // no Mietkaution in «Нам должны»: nothing proves it came back
	CondBescheid       = "bescheid_missing"  // no Einkommensteuerbescheid for the year yet (the date is the latest end)
	CondVorbehalt      = "vorbehalt"         // the Bescheid is under Vorbehalt der Nachprüfung (§164 AO)
)

// RuleSpec is one row of the rule table, with its legal source.
type RuleSpec struct {
	Code   string
	Never  bool
	Source string
}

// Rules is the rule table of the installation's pack (UseCatalogs sets it at the start, before any
// request; empty without a pack), kept for the callers that list it. The page reads the installed
// table itself (ruleTable): Rules is written only when its content changes, so composition roots
// built in parallel (tests) that install the same pack never write it while another reads it.
var Rules []RuleSpec

// ruleTable is the installed rule table, the one the page shows.
func ruleTable() []RuleSpec { return lex().table }

// The retention rules are the country pack's (ADR 0004 §3, retention.rules in
// packs/<id>/data/retention): the core engine applies them in its fixed order (RuleNeverPermit
// first, RuleReceipt last), and the pack gives each rule it knows the documents it covers, its
// periods and its legal source. The key is the rule code; a pack leaves out the rules its law does
// not have, and without a pack no rule applies (the register lists the papers without a date).
//
//   - never_permit, never_civil, payslip: pattern names the documents (title, issuer and the head of
//     the transcription);
//   - lease: pattern names a lease, rent a «Verträge» contract that speaks of renting; months after
//     the deposit came back; stop_words are words of a landlord's name too common to tell two apart;
//   - handwerker: tax_categories of the invoices, years after the invoice's year;
//   - tax_evidence: years after the year of the assessment notice, years_without_notice after the tax
//     year while there is none; notice reads the notice (tax and notice name it, year its tax year
//     with one group, reservation and reservation_lifted the reservation of review);
//   - invoice: years after the invoice's year; receipt: years after the receipt's day.
var rulesKind = catalog.Kind[rulesFile, *rulesFile]{ID: "retention.rules", Schema: 1, UniqueKeys: true,
	RequireSource: true, Check: checkRules}

func init() { catalog.Declare(rulesKind) }

type ruleEntry struct {
	catalog.Entry      `yaml:",inline"`
	Pattern            string      `yaml:"pattern,omitempty"`
	Rent               string      `yaml:"rent,omitempty"`
	StopWords          []string    `yaml:"stop_words,omitempty"`
	TaxCategories      []string    `yaml:"tax_categories,omitempty"`
	Years              int         `yaml:"years,omitempty"`
	YearsWithoutNotice int         `yaml:"years_without_notice,omitempty"`
	Months             int         `yaml:"months,omitempty"`
	Notice             *noticeSpec `yaml:"notice,omitempty"`
}

type noticeSpec struct {
	Tax               string `yaml:"tax"`
	Notice            string `yaml:"notice"`
	Year              string `yaml:"year"`
	Reservation       string `yaml:"reservation"`
	ReservationLifted string `yaml:"reservation_lifted"`
}

type rulesFile = catalog.File[ruleEntry, *ruleEntry]

// ruleCodes are the rules the engine knows, in the order it tries them.
var ruleCodes = []string{RuleNeverPermit, RuleNeverCivil, RulePayslip, RuleLease, RuleHandwerker, RuleTax, RuleInvoice, RuleReceipt}

// rule is one rule of the pack, compiled.
type rule struct {
	spec                                RuleSpec
	pattern, rent                       *regexp.Regexp
	stop                                map[string]bool
	categories                          []string
	years, yearsWithout, months         int
	tax, notice, taxYear, vorb, vorbOff *regexp.Regexp
}

func checkRules(f *rulesFile) error {
	var errs []error
	for _, e := range f.Entries {
		if _, err := e.compile(f.Header.Source); err != nil {
			errs = append(errs, fmt.Errorf("entry %q: %w", e.Key, err))
		}
	}
	return errors.Join(errs...)
}

func (e ruleEntry) compile(fileSource *catalog.Source) (rule, error) {
	r := rule{spec: RuleSpec{Code: e.Key, Never: e.Key == RuleNeverPermit || e.Key == RuleNeverCivil},
		categories: e.TaxCategories, years: e.Years, yearsWithout: e.YearsWithoutNotice, months: e.Months}
	if src := e.SourceOr(&catalog.Header{Source: fileSource}); src != nil {
		r.spec.Source = src.Label
	}
	var errs []error
	re := func(name, pattern string, groups int) *regexp.Regexp {
		if pattern == "" {
			errs = append(errs, fmt.Errorf("%s is missing", name))
			return nil
		}
		x, err := regexp.Compile(pattern)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return nil
		}
		if groups >= 0 && x.NumSubexp() != groups {
			errs = append(errs, fmt.Errorf("%s needs %d groups", name, groups))
		}
		return x
	}
	switch e.Key {
	case RuleNeverPermit, RuleNeverCivil, RulePayslip:
		r.pattern = re("pattern", e.Pattern, -1)
	case RuleLease:
		r.pattern, r.rent = re("pattern", e.Pattern, -1), re("rent", e.Rent, -1)
		r.stop = map[string]bool{}
		for _, w := range e.StopWords {
			r.stop[w] = true
		}
		if e.Months < 1 {
			errs = append(errs, errors.New("months is missing"))
		}
	case RuleHandwerker:
		if len(e.TaxCategories) == 0 || e.Years < 1 {
			errs = append(errs, errors.New("needs tax_categories and years"))
		}
	case RuleTax:
		if e.Notice == nil || e.Years < 1 || e.YearsWithoutNotice < e.Years {
			errs = append(errs, errors.New("needs notice, years and years_without_notice (at least years)"))
			break
		}
		n := e.Notice
		r.tax, r.notice, r.taxYear = re("notice.tax", n.Tax, -1), re("notice.notice", n.Notice, -1), re("notice.year", n.Year, 1)
		r.vorb, r.vorbOff = re("notice.reservation", n.Reservation, -1), re("notice.reservation_lifted", n.ReservationLifted, -1)
	case RuleInvoice, RuleReceipt:
		if e.Years < 1 {
			errs = append(errs, errors.New("years is missing"))
		}
	default:
		errs = append(errs, fmt.Errorf("no rule %q (the engine knows %v)", e.Key, ruleCodes))
	}
	if r.spec.Source == "" {
		errs = append(errs, errors.New("no source"))
	}
	return r, errors.Join(errs...)
}

// lexicon is the installation's pack's rules by code (nil map: none).
type lexicon struct {
	rules map[string]rule
	table []RuleSpec
}

var active atomic.Pointer[lexicon]

func lex() *lexicon {
	if l := active.Load(); l != nil {
		return l
	}
	return &lexicon{}
}

// ruleOf is the pack's rule code; false when the pack has none.
func ruleOf(code string) (rule, bool) {
	r, ok := lex().rules[code]
	return r, ok
}

// UseCatalogs binds the retention rules of the installation's country pack (its catalogue set;
// nil for an installation without a pack: no rule). The composition root calls it once at the
// start, after the packs are enabled and before any request.
func UseCatalogs(s *catalog.Set) error {
	l := &lexicon{rules: map[string]rule{}}
	for _, f := range catalog.Docs(s, rulesKind) {
		for _, e := range f.Entries {
			if _, dup := l.rules[e.Key]; dup {
				return fmt.Errorf("retention.rules: %q is in two files", e.Key)
			}
			r, err := e.compile(f.Header.Source)
			if err != nil {
				return fmt.Errorf("retention.rules: %q: %w", e.Key, err)
			}
			l.rules[e.Key] = r
			l.table = append(l.table, r.spec)
		}
	}
	active.Store(l)
	if !slices.Equal(Rules, l.table) {
		Rules = l.table
	}
	return nil
}

// Decision is what a rule says about one document.
type Decision struct {
	Rule string // "" = no rule applies
	// KeepUntil is the last day the paper must be kept (nil: never, or no date known yet).
	KeepUntil *time.Time
	// Condition is what else must happen first ("" = none).
	Condition string
	// Year is the year the rule counted from (tax, payslip, invoice year).
	Year int
}

// Never reports a never-shred rule.
func (d Decision) Never() bool { return d.Rule == RuleNeverPermit || d.Rule == RuleNeverCivil }

// Shreddable reports whether the paper may go on today.
func (d Decision) Shreddable(today time.Time) bool {
	return d.Rule != "" && !d.Never() && (d.Condition == "" || d.waitsOnlyForDate()) && d.KeepUntil != nil &&
		today.After(*d.KeepUntil)
}

// Context is what the rules need besides the document.
type Context struct {
	Viewer   uuid.UUID // the caller (payslips: only the owner's pension data decides)
	Konten   *KontenStatus
	Deposits []Deposit
	// Bescheide are the Einkommensteuerbescheide the caller sees, by tax year.
	Bescheide map[int]Bescheid
	// Rules are the deadline rules of the caller's household (ADR 0005): the Einspruchsfrist a
	// tax document is kept for at least. nil: the installation default (region.Default).
	Rules region.DeadlineRules
}

// rules are c's deadline rules, the installation default when it has none.
func (c Context) rules() region.DeadlineRules {
	if c.Rules == nil {
		return region.Default().Rules
	}
	return c.Rules
}

// Bescheid is the newest Einkommensteuerbescheid of a year the caller sees.
type Bescheid struct {
	Issued    time.Time
	Vorbehalt bool
}

// head is the part of the text the never-rules read (a letter's body may name a passport in passing).
func head(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n])
	}
	return text
}

// endOfYear is 31 December of y.
func endOfYear(y int) time.Time { return time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC) }

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// docYear is the year a document belongs to: the tax year, else its date, else its upload.
func docYear(d Document, preferTax bool) int {
	if preferTax && d.TaxYear != nil && *d.TaxYear > 1990 && *d.TaxYear < 2200 {
		return *d.TaxYear
	}
	if d.Date != nil {
		return d.Date.Year()
	}
	return d.CreatedAt.Year()
}

func docDay(d Document) time.Time {
	if d.Date != nil {
		return civil(*d.Date)
	}
	return civil(d.CreatedAt)
}

func taxRelevant(cat string) bool { return cat != "" && cat != "none" }

func isHandwerker(cat string) bool {
	r, ok := ruleOf(RuleHandwerker)
	return ok && slices.Contains(r.categories, cat)
}

// IsBescheid reports an income tax assessment notice (the pack's tax_evidence notice; Germany: an
// Einkommensteuerbescheid) and reads its tax year and reservation of review (Vorbehalt).
func IsBescheid(d Document) (year int, b Bescheid, ok bool) {
	r, known := ruleOf(RuleTax)
	if d.DocType != "tax_notice" || !known {
		return 0, b, false
	}
	h := head(d.Title+"\n"+d.Text, 3000)
	if !r.tax.MatchString(h) || !r.notice.MatchString(h) {
		return 0, b, false
	}
	if d.TaxYear != nil {
		year = *d.TaxYear
	} else if m := r.taxYear.FindStringSubmatch(h); m != nil {
		year, _ = strconv.Atoi(m[1])
	}
	if year == 0 || d.Date == nil {
		return 0, b, false
	}
	b = Bescheid{Issued: civil(*d.Date), Vorbehalt: r.vorb.MatchString(d.Text) && !r.vorbOff.MatchString(d.Text)}
	return year, b, true
}

// Decide applies the first matching rule of the installation's pack.
func Decide(d Document, c Context) Decision {
	text := d.Title + "\n" + d.Issuer + "\n" + head(d.Text, 600)
	matches := func(code string) bool { r, ok := ruleOf(code); return ok && r.pattern.MatchString(text) }
	switch d.DocType {
	case "invoice", "receipt", "payslip", "tax_notice", "broker_statement", "insurance":
	default:
		if matches(RuleNeverPermit) {
			return Decision{Rule: RuleNeverPermit}
		}
		if matches(RuleNeverCivil) {
			return Decision{Rule: RuleNeverCivil}
		}
	}
	if _, ok := ruleOf(RulePayslip); ok && (d.DocType == "payslip" || (d.DocType != "invoice" && matches(RulePayslip))) {
		return decidePayslip(d, c)
	}
	if lease, ok := ruleOf(RuleLease); ok && (d.DocType == "contract" || d.DocType == "other" || d.DocType == "") {
		text := d.Title + "\n" + head(d.Text, 2000)
		if lease.pattern.MatchString(text) || (slices.Contains(d.Links, "subscription:contract") && lease.rent.MatchString(d.Issuer+"\n"+text)) {
			return decideLease(d, c, lease)
		}
	}
	if hw, ok := ruleOf(RuleHandwerker); ok && (d.DocType == "invoice" || d.DocType == "receipt") && isHandwerker(d.TaxCategory) {
		y := docYear(d, false)
		dec := Decision{Rule: RuleHandwerker, Year: y}
		until := endOfYear(y + hw.years)
		// A known Bescheid of the tax year that is not final yet keeps it longer.
		if t, ok := taxUntil(docYear(d, true), c); ok && t.KeepUntil != nil && t.Condition != CondBescheid && t.KeepUntil.After(until) {
			until = *t.KeepUntil
		}
		dec.KeepUntil = &until
		return dec
	}
	if taxRelevant(d.TaxCategory) || d.DocType == "tax_notice" {
		if dec, ok := taxUntil(docYear(d, true), c); ok {
			dec.Rule = RuleTax
			return dec
		}
	}
	switch d.DocType {
	case "invoice":
		if r, ok := ruleOf(RuleInvoice); ok {
			y := docYear(d, false)
			until := endOfYear(y + r.years)
			return Decision{Rule: RuleInvoice, KeepUntil: &until, Year: y}
		}
	case "receipt":
		if r, ok := ruleOf(RuleReceipt); ok {
			day := docDay(d)
			until := day.AddDate(r.years, 0, 0)
			return Decision{Rule: RuleReceipt, KeepUntil: &until, Year: day.Year()}
		}
	}
	return Decision{}
}

// taxUntil is the pack's tax_evidence rule; false when it has none. In Germany a Bescheid can still be
// changed (§§ 172–175 AO) until the Festsetzungsfrist ends: four years from the end of the filing year
// (§ 169 Abs. 2 Satz 1 Nr. 2, § 170 Abs. 1 AO), and the return was filed at the latest in the
// Bescheid's year, so 31 December of the Bescheid's year + years (4) bounds it (never before the
// appeal deadline by the household's deadline rules: Bekanntgabe on the 4th day, one month, § 122
// Abs. 2 Nr. 1 / § 355 Abs. 1 AO). Under Vorbehalt (§ 164 Abs. 4 AO) the same date, labelled. Without
// a Bescheid the latest possible end of the Festsetzungsfrist (Anlaufhemmung up to three years, § 170
// Abs. 2 Nr. 1 AO): 31 December of year + years_without_notice (7).
func taxUntil(year int, c Context) (Decision, bool) {
	r, known := ruleOf(RuleTax)
	if !known {
		return Decision{}, false
	}
	dec := Decision{Year: year}
	b, ok := c.Bescheide[year]
	if !ok {
		u := endOfYear(year + r.yearsWithout)
		dec.KeepUntil, dec.Condition = &u, CondBescheid
		return dec, true
	}
	u := endOfYear(b.Issued.Year() + r.years)
	if a, ok := taxAppeal(c.rules(), b.Issued); ok && civil(a.Due).After(u) {
		u = civil(a.Due)
	}
	dec.KeepUntil = &u
	if b.Vorbehalt {
		dec.Condition = CondVorbehalt
	}
	return dec, true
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

// Conditions that only name why the date is what it is (the date alone decides once it passed).
func (d Decision) waitsOnlyForDate() bool {
	return d.Condition == CondBescheid || d.Condition == CondVorbehalt
}

func decidePayslip(d Document, c Context) Decision {
	y := docYear(d, false)
	dec := Decision{Rule: RulePayslip, Year: y}
	if d.OwnerID != c.Viewer {
		dec.Condition = CondOwnerPension
		return dec
	}
	k := c.Konten
	end := endOfYear(y)
	if k == nil || !k.HasVerlauf || k.OpenFindings > 0 || k.Through == nil || k.Through.Before(end) {
		dec.Condition = CondKontenklaerung
		return dec
	}
	dec.KeepUntil = &end
	return dec
}

// leaseWords are the distinctive words of a name (4+ letters, not a word of stop: a legal form,
// place or trade word too common to tell two landlords apart).
func leaseWords(s string, stop map[string]bool) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r == '-' || r == '.' || r >= 'a' && r <= 'z' || r >= 0xc0)
	}) {
		w = strings.Trim(w, ".-")
		if len([]rune(w)) < 4 || stop[w] {
			continue
		}
		out = append(out, w)
	}
	return out
}

// decideLease keeps a lease until its own Kaution came back plus the months in which the landlord's
// claims expire (Germany: six, § 548 Abs. 1 BGB). A Kaution counts only when it names the same landlord (a distinctive
// word of the issuer or title), belongs to the lease's owner or the household, and was not settled before
// the lease began (an earlier flat's deposit); with none of that, nothing proves it came back.
func decideLease(d Document, c Context, lease rule) Decision {
	dec := Decision{Rule: RuleLease, Year: docYear(d, false)}
	names := leaseWords(d.Issuer+" "+d.Title, lease.stop)
	var match []Deposit
	for _, x := range c.Deposits {
		if !x.Shared && x.OwnerID != d.OwnerID {
			continue
		}
		if x.PaidOn != nil && d.Date != nil && x.PaidOn.Before(civil(*d.Date)) {
			continue
		}
		cp := leaseWords(x.Counterparty, lease.stop)
		if slices.ContainsFunc(cp, func(w string) bool { return slices.Contains(names, w) }) {
			match = append(match, x)
		}
	}
	if len(match) == 0 {
		dec.Condition = CondKautionUnknown
		return dec
	}
	var last *time.Time
	for _, x := range match {
		if x.Open {
			dec.Condition = CondKautionOpen
			return dec
		}
		if x.PaidOn != nil && (last == nil || x.PaidOn.After(*last)) {
			p := civil(*x.PaidOn)
			last = &p
		}
	}
	if last == nil {
		dec.Condition = CondKautionUnknown
		return dec
	}
	u := last.AddDate(0, lease.months, 0)
	dec.KeepUntil = &u
	return dec
}
