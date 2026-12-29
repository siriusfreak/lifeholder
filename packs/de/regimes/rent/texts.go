package rent

import (
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// To-do texts in the owner's locale (§9.8); German legal terms stay German.

func leaseLabel(l Lease) string {
	for _, s := range []string{l.Title, l.Landlord, strings.SplitN(l.PropertyAddress, "\n", 2)[0]} {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return "Miete"
}

// eurLocale is an amount in the reader's locale: "€12.34" in English, "12,34 €" where the
// decimal mark is a comma (Russian, German).
func eurLocale(v decimal.Decimal, locale string) string {
	if !commaLocale(locale) {
		return "€" + v.StringFixed(2)
	}
	return strings.Replace(v.StringFixed(2), ".", ",", 1) + " €"
}

func commaLocale(locale string) bool {
	switch i18n.Locale(locale).Language() {
	case i18n.RU, "de":
		return true
	}
	return false
}

// say is the catalogue message key in locale, formatted with args.
func say(locale, key string, args ...any) string {
	return texts.Message(key).Sprintf(args...).Pick(i18n.Locale(locale))
}

// ReplyTask implements rentlaw.Law.
func (Law) ReplyTask(l Lease, r Request, c RequestCheck, locale string) (title, notes string) {
	name := leaseLabel(l)
	what := "Mieterhöhung"
	if r.Kind == Req557b {
		what = "Indexmiete"
	}
	var findings []string
	for _, is := range c.Issues {
		switch is {
		case IssueSperrfrist, IssueEarlyAfterStart, IssueExcludedIndex, IssueExcludedStaffel:
			findings = append(findings, texts.Message("the_request_looks_void").Pick(i18n.Locale(locale)))
		case IssueOverCap:
			findings = append(findings, texts.Message("above_the_kappungsgrenze").Pick(i18n.Locale(locale)))
		case IssueOverRef, IssueOverUpper:
			findings = append(findings, texts.Message("above_the_mietspiegel_value").Pick(i18n.Locale(locale)))
		case IssueOverIndex:
			findings = append(findings, texts.Message("more_than_the_index_allows").Pick(i18n.Locale(locale)))
		}
	}
	title = say(locale, "reply_task.title", what, name, dayDE(*c.ReplyBy))
	if r.Kind == Req557b {
		title = say(locale, "reply_task.title_index", what, name)
	}
	notes = say(locale, "reply_task.notes", eurLocale(r.RequestedRent, locale), dayDE(c.OwedFrom), eurLocale(c.Allowed, locale))
	if len(findings) > 0 {
		notes += say(locale, "reply_task.found", strings.Join(dedupe(findings), ", "))
	}
	notes += say(locale, "reply_task.letters")
	return title, notes
}

func dedupe(xs []string) []string {
	var out []string
	for _, x := range xs {
		if !containsStr(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func containsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// StartRentTask implements rentlaw.Law.
func (Law) StartRentTask(l Lease, c MPBCheck, locale string) (title, notes string) {
	name := leaseLabel(l)
	return say(locale, "start_rent_task.title", name, dayDE(*c.RuegeBy)),
		say(locale, "start_rent_task.notes", eurLocale(*c.StartRent, locale), eurLocale(*c.Limit, locale), eurLocale(*c.Excess, locale))
}

// HeatTask implements rentlaw.Law.
func (Law) HeatTask(st Statement, c StatementCheck, locale string) (title, notes string) {
	name := or(st.Title, "Betriebskostenabrechnung")
	title = say(locale, "heat_task.title", eurLocale(c.HeatCut, locale), name)
	notes = say(locale, "heat_task.notes", eurLocale(c.HeatingTotal, locale), c.HeatCutPct.String())
	if c.ObjectionBy != nil {
		notes += say(locale, "heat_task.by", dayDE(*c.ObjectionBy))
	}
	return title, notes + say(locale, "heat_task.letter")
}

// StepTask implements rentlaw.Law.
func (Law) StepTask(l Lease, s Step, old decimal.Decimal, locale string) (title, notes string) {
	name := leaseLabel(l)
	return say(locale, "step_task.title", dayDE(s.From), name),
		say(locale, "step_task.notes", eurLocale(*s.Gross, locale), eurLocale(old, locale))
}
