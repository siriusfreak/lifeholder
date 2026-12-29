package contracts

import (
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
)

// Lang is the language of the letters: the pack's legal language.
const Lang = "de"

// germanDate is «31.12.2026».
func germanDate(t time.Time) string { return t.Format("02.01.2006") }

// CancellationLetter implements contractlaw.Law: the Kündigung, in German (the company reads
// German), built from the contract's terms, numbers and the company's address.
func (Law) CancellationLetter(x contractlaw.LetterContract, in contractlaw.LetterInput, today time.Time) contractlaw.Letter {
	company := strings.TrimSpace(x.Merchant)
	if company == "" || x.NameManual {
		company = strings.TrimSpace(x.Name)
	}
	recipient := strings.TrimSpace(x.ProviderAddress)
	if recipient == "" {
		recipient = company
	} else if !strings.Contains(strings.ToLower(recipient), strings.ToLower(firstLine(company))) {
		recipient = company + "\n" + recipient
	}
	place := strings.TrimSpace(in.Place)
	if place == "" {
		place = "Berlin"
	}
	sender := strings.TrimSpace(strings.TrimSpace(in.SenderName) + "\n" + strings.TrimSpace(in.SenderAddress))
	out := contractlaw.Letter{Sender: sender, Recipient: recipient, PlaceDate: place + ", " + germanDate(today), Lang: Lang}

	subject := []string{"Kündigung " + strings.TrimSpace(x.Name)}
	if in.Reason == contractlaw.ReasonPriceIncrease {
		subject[0] = "Außerordentliche Kündigung " + strings.TrimSpace(x.Name)
	}
	if x.ContractNumber != "" {
		label := "Vertragsnummer"
		if x.Category == "insurance" {
			label = "Versicherungsscheinnummer"
		}
		subject = append(subject, label+": "+x.ContractNumber)
	}
	if x.CustomerNumber != "" {
		subject = append(subject, "Kundennummer: "+x.CustomerNumber)
	}
	out.Subject = strings.Join(subject, "\n")

	// The end: the stated one, else the computed deadline's (when the letter still makes it). A
	// move names the moving day, which is not the end: telecom ends a month after the notice at
	// the earliest (§60 Abs. 2 TKG), anything else at its next possible end.
	var ordinaryEnd *time.Time
	if x.TermEnd != nil && (x.CancelBy == nil || !x.CancelBy.Before(today) || x.AnyTime) {
		e := *x.TermEnd
		ordinaryEnd = &e
	}
	end := in.Effective
	switch {
	case in.Reason == contractlaw.ReasonMove && x.Category == "telecom":
		e := shiftMonths(day(today), 1)
		if in.Effective != nil && day(*in.Effective).After(e) {
			e = day(*in.Effective)
		}
		end = &e
	case in.Reason == contractlaw.ReasonMove:
		end = ordinaryEnd
	case in.Reason == contractlaw.ReasonPriceIncrease && x.Category == "rent" && in.Effective == nil:
		// §561 Abs. 1 BGB: to the end of the month after next.
		e := monthEnd(shiftMonths(monthEnd(day(today)), 2))
		end = &e
	case end == nil:
		end = ordinaryEnd
	}
	out.End = end
	rent := x.Category == "rent"
	if rent {
		out.Subject = strings.Replace(out.Subject, "Kündigung ", "Kündigung des Mietverhältnisses ", 1)
		// A rent Kündigung is void unless written and signed by hand by every tenant.
		out.Law = append(out.Law, "§ 568 Abs. 1 BGB")
	}

	var p []string
	p = append(p, "Sehr geehrte Damen und Herren,")
	switch {
	case in.Reason == contractlaw.ReasonPriceIncrease && rent:
		out.Law = append(out.Law, "§ 561 Abs. 1 BGB")
		p = append(p, fmt.Sprintf("hiermit kündige ich das Mietverhältnis außerordentlich gemäß § 561 Abs. 1 BGB aufgrund "+
			"Ihres Mieterhöhungsverlangens zum Ablauf des übernächsten Monats, also zum %s.",
			germanDate(*end)))
	case in.Reason == contractlaw.ReasonPriceIncrease:
		law, what := "", "der angekündigten Preiserhöhung"
		switch x.Category {
		case "utilities":
			// Energy only (water has no such statute); a Sondervertrag under §41 Abs. 5 EnWG, the
			// Grundversorgung under §5 Abs. 4 StromGVV/GasGVV — the letter names both.
			if x.Energy {
				law = "§ 41 Abs. 5 EnWG bzw. § 5 Abs. 4 StromGVV/GasGVV"
			}
		case "telecom":
			law, what = "§ 57 Abs. 1 TKG", "der einseitigen Vertragsänderung (Preiserhöhung)"
		case "insurance":
			law, what = "§ 40 VVG", "der angekündigten Beitragserhöhung"
		}
		basis := ""
		if law != "" {
			basis = " gemäß " + law
			out.Law = append(out.Law, law)
		}
		when := "zum Zeitpunkt ihres Wirksamwerdens"
		if in.Effective != nil {
			when = "zum " + germanDate(*in.Effective) + ", dem Zeitpunkt ihres Wirksamwerdens"
		}
		p = append(p, fmt.Sprintf("hiermit kündige ich den oben genannten Vertrag außerordentlich%s aufgrund %s %s, "+
			"hilfsweise ordentlich zum nächstmöglichen Zeitpunkt.", basis, what, when))
	case in.Reason == contractlaw.ReasonMove:
		when := ""
		if in.Effective != nil {
			when = " zum " + germanDate(*in.Effective)
		}
		if x.Category == "telecom" {
			out.Law = append(out.Law, "§ 60 Abs. 2 TKG")
			p = append(p, fmt.Sprintf("ich ziehe%s an eine neue Anschrift um. Sofern Sie die vertraglich vereinbarte Leistung "+
				"dort nicht in gleicher Art und Weise erbringen können, kündige ich den oben genannten Vertrag gemäß "+
				"§ 60 Abs. 2 TKG mit einer Frist von einem Monat, also zum %s, hilfsweise zum nächstmöglichen Zeitpunkt.",
				when, germanDate(*end)))
		} else {
			p = append(p, fmt.Sprintf("wegen meines Umzugs%s kündige ich den oben genannten Vertrag zum nächstmöglichen "+
				"Zeitpunkt.", when))
		}
	default:
		switch {
		case end != nil && !x.AnyTime:
			p = append(p, fmt.Sprintf("hiermit kündige ich den oben genannten Vertrag fristgerecht zum %s, hilfsweise "+
				"zum nächstmöglichen Zeitpunkt.", germanDate(*end)))
		case end != nil:
			p = append(p, fmt.Sprintf("hiermit kündige ich den oben genannten Vertrag fristgerecht zum nächstmöglichen "+
				"Zeitpunkt; nach meiner Berechnung ist das der %s.", germanDate(*end)))
		default:
			p = append(p, "hiermit kündige ich den oben genannten Vertrag fristgerecht zum nächstmöglichen Zeitpunkt.")
		}
		if x.Contract.Consumer && x.Contract.Start != nil && !x.Contract.Start.Before(fairContractsDay) {
			out.Law = append(out.Law, "§ 309 Nr. 9 BGB")
		}
		if x.Contract.Consumer && x.Category == "telecom" {
			out.Law = append(out.Law, "§ 56 Abs. 3 TKG")
		}
	}
	p = append(p, "Bitte bestätigen Sie mir den Eingang dieser Kündigung und das Vertragsende schriftlich.")
	if x.MandateRef != "" || x.CreditorID != "" {
		ref := ""
		if x.MandateRef != "" {
			ref = " (Mandatsreferenz " + x.MandateRef + ")"
		}
		p = append(p, "Das Ihnen erteilte SEPA-Lastschriftmandat"+ref+" widerrufe ich zum Vertragsende.")
	}
	p = append(p, "Einer Kontaktaufnahme zur Rückgewinnung widerspreche ich.")
	closing := "Mit freundlichen Grüßen\n\n\n" + strings.TrimSpace(in.SenderName)
	if rent {
		closing += "\n(eigenhändige Unterschriften aller Mieterinnen und Mieter)"
	}
	p = append(p, closing)
	out.Body = strings.Join(p, "\n\n")
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

func monthEnd(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), daysIn(t.Year(), t.Month()), 0, 0, 0, 0, time.UTC)
}

func isMonthEnd(t time.Time) bool { return t.Day() == daysIn(t.Year(), t.Month()) }

// shiftMonths moves a date by n months; a month's last day stays a month's last day.
func shiftMonths(t time.Time, n int) time.Time {
	target := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	if isMonthEnd(t) {
		return monthEnd(target)
	}
	return time.Date(target.Year(), target.Month(), min(t.Day(), daysIn(target.Year(), target.Month())), 0, 0, 0, 0, time.UTC)
}
