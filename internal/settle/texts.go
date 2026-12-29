package settle

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Texts of the to-do in the debtor's locale (§9.8). They name the other member and the sum, never a
// booking, merchant or account of anyone's private data.

// money formats EUR the way the locale writes it: «400,00 €» (ru), «€400.00» (en).
func money(d decimal.Decimal, locale string) string {
	s := d.StringFixed(2)
	intPart, frac, _ := strings.Cut(s, ".")
	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")
	sep, dec := " ", ","
	if locale != "ru" {
		sep, dec = ",", "."
	}
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	n := b.String() + dec + frac
	if neg {
		n = "-" + n
	}
	if locale != "ru" {
		return "€" + n
	}
	return n + " €"
}

// taskText is the debtor's settle-up to-do.
func taskText(locale, creditor string, p Proposal) (title, notes string) {
	amount := money(p.Amount, locale)
	if locale != "ru" {
		if creditor == "" {
			creditor = "your partner"
		}
		title = fmt.Sprintf("Settle up: transfer %s to %s", amount, creditor)
		notes = "Shared household costs: who owes whom. The bank transfer settles the balance by itself once it arrives."
		if p.JointAccountName != "" {
			notes += fmt.Sprintf(" Or deposit %s into «%s» (it counts at your share).", money(p.JointAmount, locale), p.JointAccountName)
		}
		return title, notes
	}
	if creditor == "" {
		creditor = "супругу"
	}
	title = fmt.Sprintf("Рассчитаться: перевести %s — %s", amount, creditor)
	notes = "Общие расходы: кто кому должен. Перевод сам закроет баланс, когда придёт в банк."
	if p.JointAccountName != "" {
		notes += fmt.Sprintf(" Или положить %s на «%s» (засчитывается по вашей доле).", money(p.JointAmount, locale), p.JointAccountName)
	}
	return title, notes
}

// taskTextN is the to-do of a payer in a household of three or more (N-way, ADR 0008 §5): their due
// transfers of the plan, each with the payee's name.
func taskTextN(locale string, ts []Transfer, nameOf func(uuid.UUID) string) (title, notes string) {
	ru := locale == "ru"
	name := func(id uuid.UUID) string {
		if n := nameOf(id); n != "" {
			return n
		}
		if ru {
			return "участнику"
		}
		return "a member"
	}
	if len(ts) == 1 {
		amount := money(ts[0].Amount, locale)
		if ru {
			return fmt.Sprintf("Рассчитаться: перевести %s — %s", amount, name(ts[0].PayeeID)),
				"Общие расходы: кто кому должен. Перевод сам закроет баланс, когда придёт в банк."
		}
		return fmt.Sprintf("Settle up: transfer %s to %s", amount, name(ts[0].PayeeID)),
			"Shared household costs: who owes whom. The bank transfer settles the balance by itself once it arrives."
	}
	var total decimal.Decimal
	lines := make([]string, 0, len(ts))
	for _, t := range ts {
		total = total.Add(t.Amount)
		lines = append(lines, fmt.Sprintf("%s — %s", money(t.Amount, locale), name(t.PayeeID)))
	}
	if ru {
		return fmt.Sprintf("Рассчитаться: перевести %s (переводов: %d)", money(total, locale), len(ts)),
			"Общие расходы: кто кому должен. Перевести " + strings.Join(lines, "; ") +
				". Каждый перевод сам закроет свою часть, когда придёт в банк."
	}
	return fmt.Sprintf("Settle up: transfer %s in %d transfers", money(total, locale), len(ts)),
		"Shared household costs: who owes whom. Transfer " + strings.Join(lines, "; ") +
			". Each bank transfer settles its part by itself once it arrives."
}
