package receivables

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// Backend texts of the to-dos, in the owner's locale (§9.8). German legal terms stay German.

func overdueText(r Receivable, locale string) (title, notes string) {
	name := label(r)
	amount := ""
	if o := r.Outstanding(); o != nil {
		amount = eur(*o, locale)
	}
	exp := dayLabel(*r.ExpectedBy, locale)
	if locale != "ru" {
		title = "Money not received: " + name
		if r.Kind == port.KindDeposit {
			title = "Kaution not returned: " + name
		}
		if amount != "" {
			title += " (" + amount + ")"
		}
		notes = fmt.Sprintf("Expected by %s.", exp)
		switch r.Kind {
		case port.KindDeposit:
			notes += " The landlord must settle the Kaution within a reasonable time after the flat was handed back — " +
				"usually within six months, when his own claims for damage expire (§548 BGB). Ask for the " +
				"Kautionsabrechnung in writing."
			if r.ClaimDeadline != nil {
				notes += fmt.Sprintf(" Your claim becomes time-barred on %s (§§195, 199 BGB).", dayLabel(*r.ClaimDeadline, locale))
			}
		case port.KindLoanToPerson:
			notes += " A friendly reminder to " + nonEmpty(r.Counterparty, "them") + " may help."
		default:
			if r.ClaimDeadline != nil {
				notes += fmt.Sprintf(" Last day to claim: %s.", dayLabel(*r.ClaimDeadline, locale))
			}
		}
		return title, notes + " Mark it paid or written off in «Owed to us»."
	}
	title = "Не пришли деньги: " + name
	if r.Kind == port.KindDeposit {
		title = "Kaution не вернули: " + name
	}
	if amount != "" {
		title += " (" + amount + ")"
	}
	notes = fmt.Sprintf("Ожидались до %s.", exp)
	switch r.Kind {
	case port.KindDeposit:
		notes += " Арендодатель должен рассчитаться с Kaution в разумный срок после сдачи квартиры — обычно до шести " +
			"месяцев, когда истекают его претензии по ущербу (§548 BGB). Попросите Kautionsabrechnung письменно."
		if r.ClaimDeadline != nil {
			notes += fmt.Sprintf(" Ваше требование истекает %s (§§195, 199 BGB).", dayLabel(*r.ClaimDeadline, locale))
		}
	case port.KindLoanToPerson:
		notes += " Можно мягко напомнить: " + nonEmpty(r.Counterparty, "должнику") + "."
	default:
		if r.ClaimDeadline != nil {
			notes += fmt.Sprintf(" Последний день для заявления: %s.", dayLabel(*r.ClaimDeadline, locale))
		}
	}
	return title, notes + " Отметьте «пришли» или «списать» в разделе «Нам должны»."
}

func claimText(r Receivable, locale string) (title, notes string) {
	d := dayLabel(*r.ClaimDeadline, locale)
	if locale != "ru" {
		title = fmt.Sprintf("Claim compensation by %s: %s", d, label(r))
		if r.Kind == port.KindRailComp {
			return title, "Fahrgastrechte: claim within three months of the trip (DB Navigator, bahn.de or the " +
				"Fahrgastrechte form): 25 % of the fare from 60 minutes' delay, 50 % from 120 minutes."
		}
		return title, "EU 261/2004: 250 / 400 / 600 € for a delay of three hours or more, a cancellation or denied " +
			"boarding (by distance). The claim becomes time-barred at the end of the third year (§195 BGB)."
	}
	title = fmt.Sprintf("Заявить компенсацию до %s: %s", d, label(r))
	if r.Kind == port.KindRailComp {
		return title, "Fahrgastrechte: заявление в течение трёх месяцев после поездки (DB Navigator, bahn.de или " +
			"форма Fahrgastrechte): 25 % цены билета при опоздании от 60 минут, 50 % — от 120 минут."
	}
	return title, "EU 261/2004: 250 / 400 / 600 € при задержке от трёх часов, отмене или отказе в посадке (по " +
		"дальности). Срок давности — до конца третьего года (§195 BGB)."
}

func tripText(r Receivable, locale string) (title, notes string) {
	d := dayLabel(*r.ClaimDeadline, locale)
	day := ""
	if r.OriginOn != nil {
		day = dayLabel(*r.OriginOn, locale)
	}
	if locale != "ru" {
		what := "Train delayed?"
		if r.Kind == port.KindFlightComp {
			what = "Flight delayed or cancelled?"
		}
		return fmt.Sprintf("%s %s %s — compensation until %s", what, label(r), day, d),
			"Open «Owed to us» to turn it into a claim with one tap, or dismiss it if the trip was on time."
	}
	what := "Поезд опоздал?"
	if r.Kind == port.KindFlightComp {
		what = "Рейс задержали или отменили?"
	}
	return fmt.Sprintf("%s %s %s — компенсация до %s", what, label(r), day, d),
		"Откройте «Нам должны», чтобы одним нажатием завести требование, или отклоните, если всё было вовремя."
}

func label(r Receivable) string {
	return nonEmpty(strings.TrimSpace(r.Title), strings.TrimSpace(r.Counterparty))
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func dayLabel(t time.Time, locale string) string {
	if locale != "ru" {
		return t.Format("2 January 2006")
	}
	return t.Format("02.01.2006")
}

// eur formats euros («1 234,50 €» / «€1,234.50»).
func eur(v decimal.Decimal, locale string) string {
	v = v.Round(2)
	whole := v.Truncate(0).StringFixed(0)
	var groups []string
	for len(whole) > 3 {
		groups = append([]string{whole[len(whole)-3:]}, groups...)
		whole = whole[:len(whole)-3]
	}
	groups = append([]string{whole}, groups...)
	cents := ""
	if !v.Equal(v.Truncate(0)) {
		f := v.StringFixed(2)
		cents = f[len(f)-3:]
	}
	if locale != "ru" {
		return "€" + strings.Join(groups, ",") + cents
	}
	return strings.Join(groups, " ") + strings.Replace(cents, ".", ",", 1) + " €"
}
