package dunning

import (
	"fmt"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
)

// Reply letters: German texts (Lang; the creditor and the court read German) the owner prints or
// copies and sends themselves — nothing is stored, nothing is sent, nothing leaves the app. The UI
// around them is in the reader's locale; the legal wording follows the cited provisions and the
// consumer centres' templates (Verbraucherzentrale Inkasso-Check). The code moved here unchanged
// from internal/dunning/reply.go (K9b).

// The law's types (dunninglaw).
type (
	ReplyInput = dunninglaw.ReplyInput
	Reply      = dunninglaw.Reply
)

func germanDate(t time.Time) string { return t.Format("02.01.2006") }

func germanMoney(s string) string {
	// "1234.50" → "1.234,50 €"
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	out := b.String() + "," + (frac + "00")[:2] + " €"
	if neg {
		out = "-" + out
	}
	return out
}

// buildReply writes the reply of kind to letter l (ev its evaluation, p the payment found).
func buildReply(l Letter, ev Evaluation, p *Payment, in ReplyInput, today time.Time) (Reply, error) {
	if !containsStr(ReplyKinds, in.Kind) || len([]rune(in.SenderName)) > 120 || len([]rune(in.SenderAddress)) > 400 ||
		len([]rune(in.Place)) > 80 {
		return Reply{}, fmt.Errorf("%w: reply", dunninglaw.ErrInvalid)
	}
	place := strings.TrimSpace(in.Place)
	if place == "" {
		place = "Berlin"
	}
	r := Reply{Kind: in.Kind, Lang: Lang, PlaceDate: place + ", " + germanDate(today),
		Sender: strings.TrimSpace(strings.TrimSpace(in.SenderName) + "\n" + strings.TrimSpace(in.SenderAddress))}
	recipient := l.Collector
	if recipient == "" {
		recipient = l.Creditor
	}
	if recipient == "" {
		recipient = "[Absender des Schreibens]"
	}
	r.Recipient = recipient
	if court(l.Stage) {
		// The Widerspruch goes to the court that issued the Mahnbescheid (§ 694 Abs. 1 ZPO), the
		// Einspruch to the court too (§ 700 Abs. 1, § 340 Abs. 1 ZPO) — never to the creditor.
		r.Recipient = "Amtsgericht – Zentrales Mahngericht – [Anschrift laut Bescheid]"
		if l.Reference != "" {
			r.Recipient += "\nGeschäftsnummer: " + l.Reference
		}
	}

	var subj []string
	switch {
	case l.Stage == StageCourtOrder:
		subj = append(subj, "Widerspruch gegen den Mahnbescheid")
	case l.Stage == StageEnforcementOrder:
		subj = append(subj, "Einspruch gegen den Vollstreckungsbescheid")
	default:
		subj = append(subj, "Ihr Schreiben")
		if l.LetterDate != nil {
			subj[0] += " vom " + germanDate(*l.LetterDate)
		}
	}
	if l.Reference != "" {
		subj = append(subj, "Ihr Zeichen / Aktenzeichen: "+l.Reference)
	}
	if len(l.InvoiceRefs) > 0 {
		subj = append(subj, "Rechnungsnummer: "+strings.Join(l.InvoiceRefs, ", "))
	}
	if len(l.CustomerRefs) > 0 {
		subj = append(subj, "Kundennummer: "+strings.Join(l.CustomerRefs, ", "))
	}
	if l.Creditor != "" && l.Collector != "" {
		subj = append(subj, "Gläubiger: "+l.Creditor)
	}
	r.Subject = strings.Join(subj, "\n")

	letterRef := "Ihr oben genanntes Schreiben"
	if l.LetterDate != nil {
		letterRef = "Ihr Schreiben vom " + germanDate(*l.LetterDate)
	}
	var b []string
	b = append(b, "Sehr geehrte Damen und Herren,")
	if court(l.Stage) {
		// The court's form decides; this text is the cover letter for the Widerspruch/Einspruch.
		what := "Widerspruch gegen den Mahnbescheid"
		if l.Stage == StageEnforcementOrder {
			what = "Einspruch gegen den Vollstreckungsbescheid"
			r.Law = append(r.Law, "§ 700 Abs. 1 ZPO", "§ 339 Abs. 1 ZPO")
			r.Sources = append(r.Sources, srcZPO700, srcZPO339)
		} else {
			r.Law = append(r.Law, "§ 694 Abs. 1 ZPO")
			r.Sources = append(r.Sources, srcZPO692, srcZPO694)
		}
		ref := ""
		if l.Reference != "" {
			ref = " (Geschäftsnummer " + l.Reference + ")"
		}
		full := "in voller Höhe (Gesamtwiderspruch)"
		if l.Stage == StageEnforcementOrder {
			full = "in voller Höhe"
		}
		// The court's own form (enclosed with a Mahnbescheid) is the safe way; the page says so.
		b = append(b, fmt.Sprintf("in dem Mahnverfahren%s erhebe ich hiermit %s, und zwar %s.", ref, what, full))
	}
	switch in.Kind {
	case ReplyPaid:
		r.Law = append(r.Law, "§ 362 Abs. 1 BGB")
		r.Sources = append(r.Sources, srcBGB362)
		if p != nil {
			b = append(b, fmt.Sprintf("%s ist offenbar mit meiner Zahlung überschnitten bzw. beruht auf einem Irrtum: "+
				"Den Betrag von %s habe ich bereits am %s per Überweisung/Lastschrift beglichen (Empfänger: %s). "+
				"Die Forderung ist damit durch Erfüllung erloschen (§ 362 Abs. 1 BGB). Einen Zahlungsnachweis füge ich bei.",
				letterRef, germanMoney(money(p.Amount)), germanDate(p.Date), nonEmpty(p.Name, recipient)))
		} else {
			b = append(b, fmt.Sprintf("%s beruht auf einem Irrtum: Die Forderung habe ich bereits am [Datum] in Höhe von "+
				"[Betrag] beglichen; sie ist damit durch Erfüllung erloschen (§ 362 Abs. 1 BGB). Einen Zahlungsnachweis "+
				"füge ich bei.", letterRef))
		}
		b = append(b, "Ich fordere Sie auf, den Vorgang zu schließen und mir dies schriftlich zu bestätigen. "+
			"Mahngebühren, Zinsen und Inkassokosten schulde ich nicht, da ich mich nicht in Verzug befand.")
	case ReplyTimeBarred:
		r.Law = append(r.Law, "§ 195 BGB", "§ 199 Abs. 1 BGB", "§ 214 Abs. 1 BGB")
		r.Sources = append(r.Sources, srcBGB195, srcBGB199, srcBGB214)
		when := ""
		if ev.LimitationEnd != nil && today.After(*ev.LimitationEnd) {
			when = fmt.Sprintf(" Die regelmäßige Verjährungsfrist von drei Jahren (§§ 195, 199 Abs. 1 BGB) ist mit "+
				"Ablauf des %s abgelaufen.", germanDate(*ev.LimitationEnd))
		}
		b = append(b, fmt.Sprintf("bezüglich der mit %s geltend gemachten Forderung erhebe ich die Einrede der "+
			"Verjährung.%s Ich verweigere daher die Leistung (§ 214 Abs. 1 BGB).", strings.ToLower(letterRef[:1])+letterRef[1:], when))
		b = append(b, "Dieses Schreiben ist kein Anerkenntnis der Forderung, weder dem Grunde noch der Höhe nach. "+
			"Ich fordere Sie auf, die Beitreibung einzustellen und mir die Einstellung schriftlich zu bestätigen.")
	case ReplyDisputed:
		r.Law = append(r.Law, "§ 13a Abs. 1 und 2 RDG")
		r.Sources = append(r.Sources, srcRDG13a)
		b = append(b, fmt.Sprintf("die mit %s geltend gemachte Forderung bestreite ich dem Grunde und der Höhe nach. "+
			"Mir ist kein Vertragsverhältnis bzw. keine offene Rechnung bekannt, aus der sich diese Forderung ergeben "+
			"könnte.", strings.ToLower(letterRef[:1])+letterRef[1:]))
		if collecting(l.Stage) {
			b = append(b, "Ich fordere Sie auf, mir gemäß § 13a Abs. 1 und 2 RDG den Namen bzw. die Firma Ihres "+
				"Auftraggebers und desjenigen, in dessen Person die Forderung entstanden ist, den Forderungsgrund mit "+
				"Vertragsgegenstand und Datum des Vertragsschlusses, eine nachvollziehbare Zinsberechnung sowie Art, Höhe "+
				"und Entstehungsgrund der Inkassokosten mitzuteilen.")
		} else {
			b = append(b, "Bitte übersenden Sie mir eine Kopie der zugrunde liegenden Rechnung und des Vertrags sowie eine "+
				"nachvollziehbare Aufstellung der Forderung.")
		}
		b = append(b, "Bis zur Klärung leiste ich keine Zahlung. Einer Meldung der bestrittenen Forderung an Auskunfteien "+
			"widerspreche ich ausdrücklich. Dieses Schreiben ist kein Anerkenntnis.")
	case ReplyFees:
		r.Law = append(r.Law, "§ 13e Abs. 1 RDG", "Nr. 2300 VV RVG", "§ 286 BGB")
		r.Sources = append(r.Sources, srcRDG13e, srcRVGVV, srcBGB286, srcBGB288)
		principal := "[Hauptforderung]"
		if l.Principal != nil {
			principal = germanMoney(money(*l.Principal))
		}
		b = append(b, fmt.Sprintf("die Hauptforderung von %s erkenne ich an bzw. begleiche ich hiermit. Die darüber "+
			"hinaus geltend gemachten Kosten weise ich zurück, soweit sie die gesetzlich erstattungsfähigen Beträge "+
			"übersteigen:", principal))
		for _, f := range ev.Findings {
			switch f.Code {
			case FCollectionOverMax, FCollectionHigh:
				b = append(b, fmt.Sprintf("– Inkassokosten: Erstattungsfähig sind höchstens die Kosten, die ein "+
					"Rechtsanwalt verlangen könnte (§ 13e Abs. 1 RDG). Für eine unbestrittene Forderung ist eine "+
					"Geschäftsgebühr von mehr als 0,9 nur bei besonderem Umfang oder besonderer Schwierigkeit zulässig "+
					"(Anm. Abs. 2 zu Nr. 2300 VV RVG); bei einem Gegenstandswert von %s sind das einschließlich "+
					"Auslagenpauschale (Nr. 7002 VV RVG) und Umsatzsteuer höchstens %s, berechnet wurden %s.",
					germanMoney(f.Params["value"]), germanMoney(f.Params["usual"]), germanMoney(f.Params["charged"])))
			case FDunningFeeFirst:
				b = append(b, "– Mahngebühren: Die erste, verzugsbegründende Mahnung ist kein Verzugsschaden und "+
					"darf nicht berechnet werden (§ 286 Abs. 1 BGB). Eine kalendermäßig bestimmte Leistungszeit "+
					"(§ 286 Abs. 2 Nr. 1 BGB) ist mir nicht bekannt.")
			case FDunningFeeHigh:
				b = append(b, fmt.Sprintf("– Mahngebühren: Ersatzfähig sind nur die tatsächlichen Kosten einer Mahnung "+
					"(Porto, Papier); eine Pauschale von %s übersteigt diese deutlich (vgl. LG Erfurt, Urteil vom "+
					"30.09.2021, Az. 3 O 489/21). Bitte weisen Sie die tatsächlich entstandenen Kosten nach.",
					germanMoney(f.Params["charged"])))
			case FFlatFee40:
				b = append(b, "– Verzugspauschale: Die Pauschale von 40 € nach § 288 Abs. 5 BGB kann gegenüber einem "+
					"Verbraucher nicht verlangt werden.")
			case FInterestHigh:
				b = append(b, fmt.Sprintf("– Zinsen: Der Verzugszinssatz beträgt für Verbraucher fünf Prozentpunkte "+
					"über dem Basiszinssatz (§ 288 Abs. 1 BGB), zum Datum Ihres Schreibens also %s %%.",
					strings.ReplaceAll(f.Params["max"], ".", ",")))
			case FDoubleCosts:
				b = append(b, "– Doppelte Kosten: Für Inkassodienstleister und Rechtsanwalt zusammen sind nur die Kosten "+
					"erstattungsfähig, die bei Beauftragung allein eines Rechtsanwalts entstanden wären (§ 13f RDG).")
			}
		}
		b = append(b, "Bitte bestätigen Sie mir schriftlich, dass die Angelegenheit mit Zahlung der Hauptforderung "+
			"[und der berechtigten Kosten] erledigt ist.")
	}
	b = append(b, "Mit freundlichen Grüßen", strings.TrimSpace(in.SenderName))
	r.Body = strings.TrimSpace(strings.Join(b, "\n\n"))
	return r, nil
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
