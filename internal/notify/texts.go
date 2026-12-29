package notify

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Texts of pushes and feeds in the recipient's locale (§9.8): ru by default, en on request;
// German tax terms stay German.

// fmtDay is a day as the locale writes it: day first with dots in ru and de (German has no
// English weekday names).
func fmtDay(locale string, d time.Time) string {
	if l := i18n.Locale(locale).Language(); l != i18n.RU && l != i18n.DE {
		return d.Format("Mon 2 Jan 2006")
	}
	return d.Format("02.01.2006")
}

// taxKinds are the tax deadline kinds with a label of their own, catalogue key tax_kind_<kind> (as
// the seeded rule's task titles name them).
var taxKinds = map[string]bool{
	"filing":           true,
	"advisor":          true,
	"voluntary":        true,
	"verlustbesch":     true,
	"lst_ermaessigung": true,
	"vz_q1":            true,
	"vz_q2":            true,
	"vz_q3":            true,
	"vz_q4":            true,
	"basisrente":       true,
}

func taxLabel(locale, kind string, year int) string {
	label := texts.Message("tax_deadline").Pick(i18n.Locale(locale))
	if taxKinds[kind] {
		label = texts.Message("tax_kind_" + kind).Pick(i18n.Locale(locale))
	}
	if year > 0 {
		label += fmt.Sprintf(" %d", year)
	}
	return label
}

// deadlineLabel names a deadline of the list: its label, or for a tax deadline its kind and year.
func deadlineLabel(locale string, d Deadline) string {
	switch {
	case d.Label != "" && d.Category == "subscription" && d.Kind == "cancel_by":
		return texts.Message("last_day_to_cancel").Pick(i18n.Locale(locale)) + d.Label
	case d.Category == "invoice" && d.Kind == "pay_by":
		return texts.Message("pay_the_invoice").Pick(i18n.Locale(locale)) + labelOr(d.Label)
	case d.Category == "invoice" && d.Kind == "debit_on":
		return texts.Message("direct_debit_of_the_invoice").Pick(i18n.Locale(locale)) + labelOr(d.Label)
	case d.Label != "":
		return d.Label
	case d.Category == "tax":
		return taxLabel(locale, d.Kind, d.Year)
	}
	return texts.Message("deadline").Pick(i18n.Locale(locale))
}

// labelOr is a deadline's label, «?» when it has none (an invoice without a merchant).
func labelOr(label string) string {
	if label == "" {
		return "?"
	}
	return label
}

// deadlineLink is the in-app page of a deadline.
func deadlineLink(d Deadline) string {
	if d.TaskID == uuid.Nil {
		switch d.Category {
		case "subscription":
			return "/subscriptions"
		case "invoice":
			return "/inbox" // the mail and what was found in it
		case "tax":
			if d.Year > 0 {
				return fmt.Sprintf("/papers/tax/%d/summary", d.Year)
			}
			return "/papers/tax"
		}
	}
	return "/deadlines"
}

// subjectLink is the in-app page of an event's subject kind.
func subjectLink(kind string) string {
	switch kind {
	case "subscription":
		return "/subscriptions"
	case "tax_year":
		return "/papers/tax"
	case "bank_connection", "account":
		return "/money/accounts"
	case "proposal":
		return "/" // the decision queue on Home
	}
	return "/deadlines"
}

// inDays says «in N days» / «через N дн.».
func inDays(locale string, n int) string {
	if n == 1 {
		return texts.Message("tomorrow").Pick(i18n.Locale(locale))
	}
	return texts.Message("in_d_days").Sprintf(n).Pick(i18n.Locale(locale))
}

func dueLine(locale string, due *time.Time) string {
	if due == nil {
		return ""
	}
	return texts.Message("due").Pick(i18n.Locale(locale)) + fmtDay(locale, *due)
}

// eventTitle titles a push of an allowlisted event; payload gives the tax deadline's kind.
func eventTitle(locale, kind string, sub Subject, payload json.RawMessage) string {
	label := sub.Label
	if sub.ByAgent {
		return agentTitle(locale, kind, sub)
	}
	switch kind {
	case "task.created":
		return texts.Message("new_to_do").Pick(i18n.Locale(locale)) + label
	case "tax.deadline_upcoming":
		var p struct {
			Kind string `json:"deadline_kind"`
			Year int    `json:"year"`
		}
		_ = json.Unmarshal(payload, &p)
		if p.Year == 0 {
			p.Year = sub.Year
		}
		return taxLabel(locale, p.Kind, p.Year)
	case "finance.consent_expiring":
		if label == "" {
			return texts.Message("bank_consent_expires").Pick(i18n.Locale(locale))
		}
		return texts.Message("bank_consent_expires_2").Pick(i18n.Locale(locale)) + label
	case "subscription.cancellation_due":
		return texts.Message("last_day_to_cancel").Pick(i18n.Locale(locale)) + label
	case "subscription.price_changed":
		return texts.Message("subscription_price_went_up").Pick(i18n.Locale(locale)) + label
	case "subscription.charge_missing":
		return texts.Message("expected_charge_missing").Pick(i18n.Locale(locale)) + label
	case "subscription.charged_twice":
		return texts.Message("charged_twice").Pick(i18n.Locale(locale)) + label
	}
	if label == "" {
		return "Lifeholder"
	}
	return label
}

// agentTitle is the push of something an agent made: a fixed template with a number, never a
// text the agent or a record wrote.
func agentTitle(locale, kind string, sub Subject) string {
	switch kind {
	case "task.created":
		return texts.Message("the_assistant_added_a_to_do").Pick(i18n.Locale(locale))
	case "actions.proposed":
		n := max(sub.Count, 1)
		return i18n.Text{i18n.RU: fmt.Sprintf("Агент подготовил %d %s", n, decisionsRu(n)),
			i18n.EN: fmt.Sprintf("An agent prepared %d %s", n, map[bool]string{true: "decision", false: "decisions"}[n == 1])}.Pick(i18n.Locale(locale))
	}
	return texts.Message("an_agent_changed_something_open_lifeholder").Pick(i18n.Locale(locale))
}

// decisionsRu is «решение» in the case a number asks for.
func decisionsRu(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return "решений"
	case n%10 == 1:
		return "решение"
	case n%10 >= 2 && n%10 <= 4:
		return "решения"
	}
	return "решений"
}

func minimalMessage(locale string) (string, string) {
	return "Lifeholder", texts.Message("you_have_a_new_reminder_open").Pick(i18n.Locale(locale))
}

// digestText is the weekly digest: counts, then up to maxDigestLines deadlines of the week.
func digestText(locale string, week, overdue []Deadline, minimal bool) (string, string) {
	title := texts.Message("this_week_d_due_d_overdue").Sprintf(len(week), len(overdue)).Pick(i18n.Locale(locale))
	if minimal {
		return title, ""
	}
	var b strings.Builder
	lines, shown := 0, 0
	write := func(prefix string, ds []Deadline) {
		for _, g := range groupByCause(ds) {
			if lines == maxDigestLines {
				return
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(prefix)
			d := g[0]
			if d.Due != nil {
				b.WriteString(d.Due.Format("02.01") + " ")
			}
			b.WriteString(deadlineLabel(locale, d))
			if len(g) > 1 {
				fmt.Fprintf(&b, " (+%d)", len(g)-1)
			}
			lines++
			shown += len(g)
		}
	}
	write("! ", overdue)
	write("• ", week)
	if rest := len(week) + len(overdue) - shown; rest > 0 {
		b.WriteString(texts.Message("and_d_more").Sprintf(rest).Pick(i18n.Locale(locale)))
	}
	if b.Len() == 0 {
		b.WriteString(texts.Message("nothing_due_this_week").Pick(i18n.Locale(locale)))
	}
	return title, b.String()
}

const maxDigestLines = 8

// groupByCause folds deadlines about one record (Deadline.CauseKey) into one digest line, kept in
// the order of their first member.
func groupByCause(ds []Deadline) [][]Deadline {
	var out [][]Deadline
	at := map[string]int{}
	for _, d := range ds {
		if d.CauseKey != "" {
			if i, ok := at[d.CauseKey]; ok {
				out[i] = append(out[i], d)
				continue
			}
			at[d.CauseKey] = len(out)
		}
		out = append(out, []Deadline{d})
	}
	return out
}
