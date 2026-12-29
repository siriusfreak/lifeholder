package contracts

import (
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
)

// Lang is the language of the letters: the pack's legal language.
const Lang = "nl"

// dutchDate is «31-12-2026».
func dutchDate(t time.Time) string { return t.Format("02-01-2006") }

// CancellationLetter implements contractlaw.Law: the opzegging, in Dutch (the company reads Dutch),
// built from the contract's terms, numbers and the company's address. An online contract must also
// be cancellable online (ACM): the letter is the written form, not the only channel.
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
	placeDate := dutchDate(today)
	if place := strings.TrimSpace(in.Place); place != "" {
		placeDate = place + ", " + placeDate
	}
	sender := strings.TrimSpace(strings.TrimSpace(in.SenderName) + "\n" + strings.TrimSpace(in.SenderAddress))
	out := contractlaw.Letter{Sender: sender, Recipient: recipient, PlaceDate: placeDate, Lang: Lang}

	subject := []string{"Opzegging " + strings.TrimSpace(x.Name)}
	if x.Category == "rent" {
		subject[0] = "Opzegging huurovereenkomst " + strings.TrimSpace(x.Name)
	}
	if x.ContractNumber != "" {
		label := "Contractnummer"
		if x.Category == "insurance" {
			label = "Polisnummer"
		}
		subject = append(subject, label+": "+x.ContractNumber)
	}
	if x.CustomerNumber != "" {
		subject = append(subject, "Klantnummer: "+x.CustomerNumber)
	}
	out.Subject = strings.Join(subject, "\n")

	var ordinaryEnd *time.Time
	if x.TermEnd != nil && (x.CancelBy == nil || !x.CancelBy.Before(today) || x.AnyTime) {
		e := *x.TermEnd
		ordinaryEnd = &e
	}
	end := in.Effective
	if in.Reason == contractlaw.ReasonMove || end == nil {
		end = ordinaryEnd
	}
	out.End = end

	var p []string
	p = append(p, "Geachte heer, mevrouw,")
	switch in.Reason {
	case contractlaw.ReasonPriceIncrease:
		when := "per de datum waarop deze ingaat"
		if in.Effective != nil {
			when = "per " + dutchDate(*in.Effective) + ", de datum waarop deze ingaat"
		}
		if x.Category == "telecom" {
			out.Law = append(out.Law, "art. 7.2 lid 3 Telecommunicatiewet")
		}
		p = append(p, fmt.Sprintf("naar aanleiding van de aangekondigde wijziging van prijs of voorwaarden zeg ik de "+
			"bovengenoemde overeenkomst kosteloos op %s, en anders tegen de eerstvolgende mogelijke datum.", when))
	case contractlaw.ReasonMove:
		when := ""
		if in.Effective != nil {
			when = " per " + dutchDate(*in.Effective)
		}
		p = append(p, fmt.Sprintf("in verband met mijn verhuizing%s zeg ik de bovengenoemde overeenkomst op tegen de "+
			"eerstvolgende mogelijke datum.", when))
	default:
		switch {
		case end != nil && !x.AnyTime:
			p = append(p, fmt.Sprintf("hierbij zeg ik de bovengenoemde overeenkomst op tegen %s, en anders tegen de "+
				"eerstvolgende mogelijke datum.", dutchDate(*end)))
		case end != nil:
			p = append(p, fmt.Sprintf("hierbij zeg ik de bovengenoemde overeenkomst op tegen de eerstvolgende mogelijke "+
				"datum; volgens mijn berekening is dat %s.", dutchDate(*end)))
		default:
			p = append(p, "hierbij zeg ik de bovengenoemde overeenkomst op tegen de eerstvolgende mogelijke datum.")
		}
		if x.Contract.Consumer && x.Contract.Start != nil && !x.Contract.Start.Before(vanDamDay) {
			out.Law = append(out.Law, "art. 6:236 sub j BW")
		}
		if x.Contract.Consumer && x.Category == "telecom" {
			out.Law = append(out.Law, "art. 7.2ab Telecommunicatiewet")
		}
	}
	p = append(p, "Graag ontvang ik een schriftelijke bevestiging van deze opzegging en van de einddatum.")
	if x.MandateRef != "" || x.CreditorID != "" {
		ref := ""
		if x.MandateRef != "" {
			ref = " (kenmerk " + x.MandateRef + ")"
		}
		p = append(p, "De machtiging voor automatische incasso"+ref+" trek ik in per de einddatum.")
	}
	p = append(p, "Ik wil niet benaderd worden met een aanbod om de overeenkomst voort te zetten.")
	p = append(p, "Met vriendelijke groet,\n\n\n"+strings.TrimSpace(in.SenderName))
	out.Body = strings.Join(p, "\n\n")
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
