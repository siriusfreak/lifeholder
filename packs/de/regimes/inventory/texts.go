package inventory

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

// The to-do in the owner's locale; German insurance terms stay German (§9.8).

// eur formats whole euros («65 000 €» / «€65,000»).
func eur(v decimal.Decimal, locale string) string {
	whole := v.Round(0).StringFixed(0)
	neg := strings.HasPrefix(whole, "-")
	whole = strings.TrimPrefix(whole, "-")
	var groups []string
	for len(whole) > 3 {
		groups = append([]string{whole[len(whole)-3:]}, groups...)
		whole = whole[:len(whole)-3]
	}
	groups = append([]string{whole}, groups...)
	sign := ""
	if neg {
		sign = "−"
	}
	if locale != "ru" {
		return sign + "€" + strings.Join(groups, ",")
	}
	return sign + strings.Join(groups, " ") + " €"
}

func num(v decimal.Decimal, locale string) string {
	if locale != "ru" {
		return v.String()
	}
	return strings.Replace(v.String(), ".", ",", 1)
}

func amt(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

// TaskText is the to-do's title (the most severe finding) and notes (every finding and what to do).
func (Check) TaskText(set HausratSettings, t Totals, a Assessment, locale string) (string, string) {
	act := a.Actionable()
	ins := amt(set.InsuredSum)
	area := amt(set.LivingArea)
	var lines []string
	line := func(f Finding) string {
		switch f.Code {
		case FindBelowItems:
			pct := a.Ratio.Mul(decimal.NewFromInt(100)).Round(0).String()
			if locale != "ru" {
				return fmt.Sprintf("The Versicherungssumme %s is below the Neuwert of the listed items %s: with Unterversicherung the insurer pays only about %s %% of any claim (§75 VVG).",
					eur(ins, locale), eur(amt(f.Amount), locale), pct)
			}
			return fmt.Sprintf("Versicherungssumme %s ниже стоимости вещей по Neuwert %s: при Unterversicherung страховая платит только около %s %% любого ущерба (§75 VVG).",
				eur(ins, locale), eur(amt(f.Amount), locale), pct)
		case FindBelowItemsWaived:
			if locale != "ru" {
				return fmt.Sprintf("The Versicherungssumme %s is below the Neuwert of the listed items %s. The Unterversicherungsverzicht keeps partial claims paid in full, but a total loss (fire, burglary of everything) is paid only up to %s.",
					eur(ins, locale), eur(amt(f.Amount), locale), eur(ins, locale))
			}
			return fmt.Sprintf("Versicherungssumme %s ниже стоимости вещей по Neuwert %s. Unterversicherungsverzicht сохраняет полную выплату по частичному ущербу, но при полной потере (пожар, вынесли всё) страховая заплатит не больше %s.",
				eur(ins, locale), eur(amt(f.Amount), locale), eur(ins, locale))
		case FindBelowRule:
			if locale != "ru" {
				return fmt.Sprintf("The sum %s is below %s (%s m² × %s): the policy has no Unterversicherungsverzicht, so the insurer may cut payouts if the contents are worth more.",
					eur(ins, locale), eur(amt(f.Amount), locale), num(area, locale), eur(set.PerM2, locale))
			}
			return fmt.Sprintf("Сумма %s ниже %s (%s м² × %s), а Unterversicherungsverzicht в полисе нет: если имущество стоит больше, выплату урежут.",
				eur(ins, locale), eur(amt(f.Amount), locale), num(area, locale), eur(set.PerM2, locale))
		case FindVerzichtVoid:
			if locale != "ru" {
				return fmt.Sprintf("The Unterversicherungsverzicht usually requires at least %s (%s m² × %s); at %s it most likely does not apply.",
					eur(amt(f.Amount), locale), num(area, locale), eur(set.PerM2, locale), eur(ins, locale))
			}
			return fmt.Sprintf("Unterversicherungsverzicht обычно действует только при сумме не ниже %s (%s м² × %s); при %s он, скорее всего, не применяется.",
				eur(amt(f.Amount), locale), num(area, locale), eur(set.PerM2, locale), eur(ins, locale))
		case FindValuablesCap:
			if locale != "ru" {
				return fmt.Sprintf("Valuables (Wertsachen) %s exceed the cap of %s (%s %% of the sum).",
					eur(amt(f.Amount), locale), eur(amt(f.Limit), locale), num(set.ValuablesCapPct, locale))
			}
			return fmt.Sprintf("Ценности (Wertsachen) %s больше лимита %s (%s %% суммы).",
				eur(amt(f.Amount), locale), eur(amt(f.Limit), locale), num(set.ValuablesCapPct, locale))
		}
		return ""
	}
	for _, f := range act {
		lines = append(lines, "• "+line(f))
	}
	var title, todo string
	sugg := eur(amt(a.Suggested), locale)
	if locale != "ru" {
		title = "Hausrat: check the Versicherungssumme"
		switch act[0].Code {
		case FindBelowItems:
			title = fmt.Sprintf("Hausrat: sum %s below the items' value %s", eur(ins, locale), eur(t.Total(), locale))
		case FindValuablesCap:
			title = "Hausrat: valuables above the policy's cap"
		}
		withVerzicht := " and to include the Unterversicherungsverzicht"
		if set.Verzicht {
			withVerzicht = ""
		}
		todo = fmt.Sprintf("Ask the insurer to raise the Versicherungssumme to about %s%s; raise the Wertsachen limit if needed. Lifeholder → Inventory shows the details.", sugg, withVerzicht)
	} else {
		title = "Hausrat: проверить Versicherungssumme"
		switch act[0].Code {
		case FindBelowItems:
			title = fmt.Sprintf("Hausrat: сумма %s ниже стоимости вещей %s", eur(ins, locale), eur(t.Total(), locale))
		case FindValuablesCap:
			title = "Hausrat: ценности выше лимита полиса"
		}
		withVerzicht := " и включить Unterversicherungsverzicht"
		if set.Verzicht {
			withVerzicht = ""
		}
		todo = fmt.Sprintf("Попросите страховую поднять Versicherungssumme примерно до %s%s; при необходимости поднять лимит Wertsachen. Подробности — Lifeholder → Имущество.", sugg, withVerzicht)
	}
	return title, strings.Join(lines, "\n") + "\n\n" + todo
}
