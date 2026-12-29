package dunning

import (
	"fmt"
	"strings"
)

// Texts of the to-dos in the owner's locale (§9.8): German legal terms (Mahnung, Inkasso,
// Mahnbescheid, Widerspruch, Verjährung) stay German in both languages. A to-do holds no amounts
// beyond what the owner needs to recognise the letter, and never mail text.

func who(l Letter) string {
	switch {
	case l.Collector != "" && l.Creditor != "":
		return l.Collector + " (" + l.Creditor + ")"
	case l.Collector != "":
		return l.Collector
	case l.Creditor != "":
		return l.Creditor
	}
	return "?"
}

func stageName(stage string) string {
	switch stage {
	case StageReminder:
		return "Zahlungserinnerung"
	case StageInkasso:
		return "Inkasso"
	case StageLawyer:
		return "Anwaltsschreiben"
	case StageCourtOrder:
		return "Mahnbescheid"
	case StageEnforcementOrder:
		return "Vollstreckungsbescheid"
	}
	return "Mahnung"
}

// taskText is the to-do of an open letter.
func taskText(l Letter, ev Evaluation, locale string) (title, notes string) {
	name := who(l)
	dl := ""
	if ev.Deadline != nil {
		dl = ev.Deadline.Format("02.01.2006")
	}
	en := locale != "ru"
	switch {
	case l.Stage == StageCourtOrder && en:
		title = fmt.Sprintf("Mahnbescheid from %s: Widerspruch by %s", name, dl)
	case l.Stage == StageCourtOrder:
		title = fmt.Sprintf("Mahnbescheid от %s: Widerspruch до %s", name, dl)
	case l.Stage == StageEnforcementOrder && en:
		title = fmt.Sprintf("Vollstreckungsbescheid from %s: Einspruch by %s", name, dl)
	case l.Stage == StageEnforcementOrder:
		title = fmt.Sprintf("Vollstreckungsbescheid от %s: Einspruch до %s", name, dl)
	case en:
		title = fmt.Sprintf("%s from %s: check and answer by %s", stageName(l.Stage), name, dl)
	default:
		title = fmt.Sprintf("%s от %s: проверить и ответить до %s", stageName(l.Stage), name, dl)
	}
	var n []string
	for _, f := range ev.Findings {
		if s := findingLine(f, en); s != "" {
			n = append(n, "• "+s)
		}
	}
	if en {
		n = append(n, "Lifeholder never sends anything: open «Mahnungen» for the checks and a reply letter to print.")
	} else {
		n = append(n, "Lifeholder ничего не отправляет сам: в разделе «Mahnungen» — проверки и письмо-ответ для печати.")
	}
	return title, strings.Join(n, "\n")
}

// findingLine is a short line for the to-do's notes (the page shows the full text).
func findingLine(f Finding, en bool) string {
	p := f.Params
	switch f.Code {
	case FCourtDeadline:
		if en {
			return "Court deadline: two weeks from service (" + p["deadline"] + "), a Notfrist."
		}
		return "Судебный срок: две недели с вручения (" + p["deadline"] + ")."
	case FPaidBefore:
		if en {
			return fmt.Sprintf("Already paid on %s (%s €): reply «bereits bezahlt».", p["date"], p["amount"])
		}
		return fmt.Sprintf("Уже оплачено %s (%s €): ответ «bereits bezahlt».", p["date"], p["amount"])
	case FTimeBarred:
		if en {
			return "Verjährung ended " + p["end"] + ": raise it, do not pay or acknowledge."
		}
		return "Verjährung истекла " + p["end"] + ": заявить её, не платить и не признавать."
	case FCollectionOverMax, FCollectionHigh:
		if en {
			return fmt.Sprintf("Inkasso costs %s € above the cap (%s €).", p["charged"], p["usual"])
		}
		return fmt.Sprintf("Inkasso-расходы %s € выше предела (%s €).", p["charged"], p["usual"])
	case FDunningFeeFirst, FDunningFeeHigh, FFlatFee40, FInterestHigh:
		if en {
			return "Fees or interest look too high."
		}
		return "Сборы или проценты выглядят завышенными."
	case FUnknownClaim:
		if en {
			return "No invoice, contract or payment found: ask for proof («Forderung bestritten»)."
		}
		return "Не найдено ни счёта, ни договора, ни платежа: запросить доказательства («Forderung bestritten»)."
	}
	return ""
}
