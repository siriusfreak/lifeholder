package rent

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
)

// German letters to the landlord (always German; the explanation in the reader's locale, §9.8).
// Nothing is stored or sent: the UI shows the text to copy or print. Every tenant who signed the
// contract signs the letter.

// eurDE formats an amount the German way: 1.234,56 €.
func eurDE(v decimal.Decimal) string {
	s := v.Abs().StringFixed(2)
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	sign := ""
	if v.IsNegative() {
		sign = "-"
	}
	return sign + b.String() + "," + frac + " €"
}

func dayDE(t time.Time) string { return t.Format("02.01.2006") }

// numDE writes a plain number the German way (13,71; 70,5).
func numDE(v decimal.Decimal, places int32) string {
	s := v.String()
	if places >= 0 {
		s = v.StringFixed(places)
	}
	return strings.Replace(s, ".", ",", 1)
}

func or(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// header is the sender/recipient block, place and date, and the subject line.
func header(l Lease, today time.Time, subject string) string {
	var b strings.Builder
	b.WriteString(or(l.TenantNames, "[Ihre Namen]") + "\n" + or(l.PropertyAddress, "[Ihre Anschrift]") + "\n\n")
	b.WriteString(or(l.Landlord, "[Vermieter]") + "\n" + or(l.LandlordAddress, "[Anschrift des Vermieters]") + "\n\n")
	place := "Berlin"
	if l.City != CityBerlin {
		place = "[Ort]"
	}
	b.WriteString(place + ", den " + dayDE(today) + "\n\n")
	b.WriteString(subject + "\n\n")
	b.WriteString("Sehr geehrte Damen und Herren,\n\n")
	return b.String()
}

func footer(l Lease) string {
	return "\nMit freundlichen Grüßen\n\n\n" + or(l.TenantNames, "[Unterschriften aller Mieter]") + "\n"
}

func objectRef(l Lease) string {
	if l.PropertyAddress != "" {
		return " – Mietobjekt " + strings.ReplaceAll(strings.TrimSpace(l.PropertyAddress), "\n", ", ")
	}
	return ""
}

func requestRef(r Request) string {
	s := "Ihr Mieterhöhungsverlangen"
	if r.Kind == Req557b {
		s = "Ihre Erklärung zur Indexmiete"
	}
	if r.LetterDate != nil {
		s += " vom " + dayDE(*r.LetterDate)
	}
	return s + ", zugegangen am " + dayDE(r.ReceivedOn)
}

// reasonsDE are the German grounds of a check's issues.
func reasonsDE(l Lease, c RequestCheck) []string {
	var out []string
	for _, is := range c.Issues {
		switch is {
		case IssueExcludedIndex:
			out = append(out, "Es ist eine Indexmiete vereinbart. Eine Erhöhung nach § 558 BGB ist während ihrer Geltung ausgeschlossen (§ 557b Abs. 2 Satz 3 BGB).")
		case IssueExcludedStaffel:
			out = append(out, "Es ist eine Staffelmiete vereinbart. Während ihrer Laufzeit ist eine Erhöhung nach §§ 558 bis 559b BGB ausgeschlossen (§ 557a Abs. 2 Satz 2 BGB).")
		case IssueSperrfrist:
			out = append(out, fmt.Sprintf("Die letzte Mieterhöhung wurde am %s wirksam. Ein Erhöhungsverlangen kann frühestens ein Jahr danach geltend gemacht werden (§ 558 Abs. 1 Satz 2 BGB); Ihr Verlangen ist daher unwirksam.", dayDE(*c.LastChange)))
		case IssueEarlyAfterStart:
			out = append(out, fmt.Sprintf("Das Mietverhältnis begann am %s. Ein Erhöhungsverlangen kann frühestens ein Jahr nach Beginn des Mietverhältnisses geltend gemacht werden (§ 558 Abs. 1 Satz 2 BGB); Ihr Verlangen ist daher unwirksam.", dayDE(*c.LastChange)))
		case IssueWait15:
			out = append(out, fmt.Sprintf("Die Miete ist erst ab dem %s seit 15 Monaten unverändert (§ 558 Abs. 1 Satz 1 BGB). Eine erhöhte Miete könnte frühestens ab diesem Tag geschuldet sein.", dayDE(c.OwedFrom)))
		case IssueEarlyEffective:
			out = append(out, fmt.Sprintf("Die erhöhte Miete wäre frühestens ab dem %s geschuldet (%s).", dayDE(c.OwedFrom),
				map[bool]string{true: "§ 557b Abs. 3 Satz 3 BGB", false: "§ 558b Abs. 1 BGB"}[c.Kind == Req557b]))
		case IssueOverCap:
			capLaw := "§ 558 Abs. 3 BGB"
			if c.CapReduced {
				capLaw += " i. V. m. der Kappungsgrenzen-Verordnung des Landes Berlin"
			}
			out = append(out, fmt.Sprintf("Die Miete darf sich innerhalb von drei Jahren um höchstens %s %% erhöhen (Kappungsgrenze, %s). Ausgehend von einer Nettokaltmiete von %s am %s sind höchstens %s zulässig.",
				c.CapPct.String(), capLaw, eurDE(*c.CapBase), dayDE(c.CapBaseDate), eurDE(*c.CapLimit)))
		case IssueOverRef, IssueOverUpper:
			if strings.Contains(strings.Join(out, ""), "ortsübliche Vergleichsmiete") {
				continue
			}
			ms := strings.TrimSpace(or(l.MS.Edition, "dem Mietspiegel") + " " + map[bool]string{true: "(Feld " + l.MS.Field + ")", false: ""}[l.MS.Field != ""])
			lim, per := c.RefLimit, c.RefPerM2
			if is == IssueOverUpper && lim == nil {
				lim, per = c.UpperLimit, l.MS.Upper
			}
			out = append(out, fmt.Sprintf("Die verlangte Miete von %s €/m² übersteigt die ortsübliche Vergleichsmiete. Nach %s beträgt sie für unsere Wohnung (%s m²) %s €/m², also höchstens %s monatlich (§ 558 Abs. 1, 2 BGB).",
				numDE(*c.RequestedPerM2, 2), ms, numDE(*l.AreaM2, -1), numDE(*per, 2), eurDE(*lim)))
		case IssueNotIndex:
			out = append(out, "Eine Indexmiete (§ 557b BGB) ist in unserem Mietvertrag nicht vereinbart.")
		case IssueIndexTooSoon:
			out = append(out, fmt.Sprintf("Die Miete muss jeweils mindestens ein Jahr unverändert bleiben (§ 557b Abs. 2 Satz 1 BGB); eine Änderung ist frühestens ab dem %s möglich.", dayDE(c.OwedFrom)))
		case IssueOverIndex:
			out = append(out, fmt.Sprintf("Die Änderung übersteigt die Änderung des Verbraucherpreisindex: zulässig sind höchstens %s (§ 557b Abs. 1 BGB).", eurDE(*c.IndexLimit)))
		}
	}
	return out
}

func bullets(lines []string) string {
	var b strings.Builder
	for _, x := range lines {
		b.WriteString("– " + x + "\n")
	}
	return b.String()
}

// RequestLetter builds the answer to a request.
func (Law) RequestLetter(kind string, l Lease, r Request, c RequestCheck, today time.Time, locale string) (Letter, error) {
	subject := requestRef(r) + objectRef(l)
	body := header(l, today, subject)
	cur := "[bisherige Miete]"
	if c.Current != nil {
		cur = eurDE(*c.Current)
	}
	reasons := reasonsDE(l, c)
	switch kind {
	case LetterAgree:
		body += fmt.Sprintf("wir stimmen der Erhöhung der Nettokaltmiete von %s auf %s monatlich ab dem %s zu.\n", cur,
			eurDE(r.RequestedRent), dayDE(c.OwedFrom))
	case LetterPartial:
		if c.Void || !c.Allowed.LessThan(r.RequestedRent) {
			return Letter{}, fmt.Errorf("%w: a partial consent needs a lower allowed rent", rentlaw.ErrInvalid)
		}
		body += fmt.Sprintf("wir haben Ihr Verlangen auf Zustimmung zur Erhöhung der Nettokaltmiete von %s auf %s geprüft.\n\n", cur, eurDE(r.RequestedRent))
		body += fmt.Sprintf("Wir stimmen der Erhöhung teilweise zu, und zwar auf eine Nettokaltmiete von %s monatlich ab dem %s. Im Übrigen stimmen wir der Erhöhung nicht zu.\n",
			eurDE(c.Allowed), dayDE(c.OwedFrom))
		if len(reasons) > 0 {
			body += "\nBegründung:\n" + bullets(reasons)
		}
	case LetterReject, LetterIndex:
		if c.Kind == Req557b {
			body += fmt.Sprintf("wir haben Ihre Erklärung, die Nettokaltmiete von %s auf %s zu ändern, geprüft. Die Änderung ist nicht wirksam.\n", cur, eurDE(r.RequestedRent))
		} else {
			body += fmt.Sprintf("wir haben Ihr Verlangen auf Zustimmung zur Erhöhung der Nettokaltmiete von %s auf %s geprüft. Wir stimmen der Erhöhung nicht zu.\n", cur, eurDE(r.RequestedRent))
		}
		if len(reasons) > 0 {
			body += "\nBegründung:\n" + bullets(reasons)
		}
		if c.Kind == Req557b && c.IndexLimit != nil && c.IndexLimit.LessThan(r.RequestedRent) && !c.Has(IssueNotIndex) {
			body += fmt.Sprintf("\nEine Nettokaltmiete von %s ab dem %s werden wir zahlen.\n", eurDE(c.Allowed), dayDE(c.OwedFrom))
		}
		body += "\nBis zur Klärung zahlen wir die bisherige Miete weiter.\n"
	default:
		return Letter{}, fmt.Errorf("%w: letter kind", rentlaw.ErrInvalid)
	}
	body += footer(l)
	return Letter{Kind: kind, Subject: subject, Body: body, Explanation: requestExplanation(kind, c, locale)}, nil
}

func requestExplanation(kind string, c RequestCheck, locale string) string {
	var parts []string
	if c.ReplyBy != nil {
		parts = append(parts, say(locale, "explain.reply_by", dayDE(*c.ReplyBy), dayDE(*c.SueBy)))
	}
	switch kind {
	case LetterAgree, LetterPartial:
		parts = append(parts, say(locale, "explain.consent", dayDE(c.OwedFrom)))
	case LetterReject, LetterIndex:
		parts = append(parts, say(locale, "explain.reject"))
	}
	if c.Kind == Req558 && c.ReplyBy != nil {
		parts = append(parts, say(locale, "explain.notice", dayDE(*c.ReplyBy)))
	}
	parts = append(parts, say(locale, "explain.sign"))
	return strings.Join(parts, " ")
}

// RuegeLetter builds the §556g Abs. 2 Rüge with the request for information (§556g Abs. 3).
func (Law) RuegeLetter(l Lease, c MPBCheck, today time.Time, locale string) (Letter, error) {
	if !c.Over || c.Limit == nil || c.StartRent == nil {
		return Letter{}, fmt.Errorf("%w: no excess to object to", rentlaw.ErrInvalid)
	}
	subject := "Rüge nach § 556g Abs. 2 BGB (Mietpreisbremse)" + objectRef(l)
	body := header(l, today, subject)
	start := "[Mietbeginn]"
	if l.StartOn != nil {
		start = dayDE(*l.StartOn)
	}
	body += fmt.Sprintf("für die oben genannte Wohnung haben wir zum Mietbeginn am %s eine Nettokaltmiete von %s monatlich vereinbart.\n\n", start, eurDE(*c.StartRent))
	ms := or(l.MS.Edition, "dem Mietspiegel")
	body += fmt.Sprintf("Die Wohnung liegt in einem Gebiet mit angespanntem Wohnungsmarkt (Mietenbegrenzungsverordnung des Landes Berlin). Die Miete durfte die ortsübliche Vergleichsmiete daher zu Beginn des Mietverhältnisses höchstens um 10 Prozent übersteigen (§ 556d Abs. 1 BGB). Nach %s betrug die ortsübliche Vergleichsmiete %s €/m², bei %s m² also %s; zulässig waren höchstens %s.\n\n",
		ms, numDE(*l.StartRef, 2), numDE(*l.AreaM2, -1), eurDE(l.StartRef.Mul(*l.AreaM2).Round(2)), eurDE(*c.Limit))
	body += fmt.Sprintf("Wir rügen hiermit einen Verstoß gegen die Vorschriften über die zulässige Miethöhe bei Mietbeginn (§ 556g Abs. 2 BGB). Die vereinbarte Miete übersteigt die zulässige Miete um %s monatlich.\n\n", eurDE(*c.Excess))
	body += "Wir bitten Sie, uns nach § 556g Abs. 3 BGB Auskunft über die Tatsachen zu erteilen, die für die Zulässigkeit der vereinbarten Miete maßgeblich sind, insbesondere über die Höhe der Vormiete (§ 556e Abs. 1 BGB), Modernisierungsmaßnahmen der letzten drei Jahre vor Mietbeginn (§ 556e Abs. 2 BGB) und eine etwaige erstmalige Nutzung nach dem 1. Oktober 2014 oder umfassende Modernisierung (§ 556f BGB).\n\n"
	if c.RuegeBy != nil && !civil(today).After(*c.RuegeBy) {
		body += "Wir fordern Sie auf, die Miete auf die zulässige Höhe herabzusetzen und die seit Beginn des Mietverhältnisses zu viel gezahlte Miete zurückzuzahlen.\n"
	} else {
		body += "Wir fordern Sie auf, die Miete auf die zulässige Höhe herabzusetzen und die ab Zugang dieser Rüge zu viel gezahlte Miete zurückzuzahlen.\n"
	}
	body += footer(l)
	ex := say(locale, "explain.ruege")
	return Letter{Kind: LetterRuege, Subject: subject, Body: body, Explanation: ex}, nil
}

// ObjectionLetter builds the Einwendungen gegen die Betriebskostenabrechnung.
func (Law) ObjectionLetter(l Lease, st Statement, c StatementCheck, today time.Time, locale string) (Letter, error) {
	var points []string
	if c.HeatCut.IsPositive() {
		switch {
		case st.HeatingMode == HeatFlat:
			points = append(points, fmt.Sprintf("Die Heiz- und Warmwasserkosten (%s) wurden nicht verbrauchsabhängig abgerechnet. Wir kürzen den auf uns entfallenden Anteil nach § 12 Abs. 1 Satz 1 HeizkostenV um 15 Prozent, also um %s.",
				eurDE(c.HeatingTotal), eurDE(c.HeatCut)))
		case st.RemoteReadable == No:
			points = append(points, fmt.Sprintf("Die Ausstattung zur Verbrauchserfassung ist nicht fernablesbar (§ 5 Abs. 2 HeizkostenV). Wir kürzen den auf uns entfallenden Anteil der Heiz- und Warmwasserkosten nach § 12 Abs. 1 Satz 2 HeizkostenV um 3 Prozent, also um %s.", eurDE(c.HeatCut)))
		default:
			points = append(points, fmt.Sprintf("Die monatlichen Abrechnungs- und Verbrauchsinformationen nach § 6a HeizkostenV wurden uns nicht mitgeteilt. Wir kürzen den auf uns entfallenden Anteil der Heiz- und Warmwasserkosten nach § 12 Abs. 1 Satz 3 HeizkostenV um 3 Prozent, also um %s.", eurDE(c.HeatCut)))
		}
	}
	for _, cc := range c.Cats {
		switch cc.Flag {
		case FlagNotAllowed:
			points = append(points, fmt.Sprintf("Die Position „%s“ (%s) enthält Verwaltungs- oder Instandhaltungskosten. Diese sind keine Betriebskosten (§ 1 Abs. 2 BetrKV) und nicht umlagefähig.", labelOf(st, cc.Cat), eurDE(cc.Amount)))
		case FlagCableAfter:
			fee, labels := cableFees(st)
			if len(labels) == 0 {
				labels = []string{cc.Cat}
			}
			points = append(points, fmt.Sprintf("Die Position „%s“ (%s) betrifft Kabelfernsehen. Nutzungsentgelte und Grundgebühren für den Breitbandanschluss sind nur bis zum 30. Juni 2024 umlagefähig (§ 2 Nr. 15 BetrKV). Bitte schlüsseln Sie die Position auf und streichen Sie die Kosten für die Zeit danach.", strings.Join(labels, ", "), eurDE(fee)))
		case FlagHigh:
			points = append(points, fmt.Sprintf("Die Position „%s“ liegt mit %s €/m² im Monat deutlich über dem Vergleichswert (%s). Wir bitten um Erläuterung und Prüfung der Wirtschaftlichkeit (§ 556 Abs. 3 Satz 1 BGB).", labelOf(st, cc.Cat), numDE(*cc.PerM2Month, 2), c.Benchmark))
		}
	}
	if len(points) == 0 {
		return Letter{}, fmt.Errorf("%w: nothing to object to", rentlaw.ErrInvalid)
	}
	subject := "Einwendungen gegen die Betriebskostenabrechnung"
	if st.PeriodFrom != nil && st.PeriodTo != nil {
		subject += " für den Zeitraum " + dayDE(*st.PeriodFrom) + " bis " + dayDE(*st.PeriodTo)
	}
	subject += objectRef(l)
	body := header(l, today, subject)
	body += "gegen die oben genannte Abrechnung erheben wir nach § 556 Abs. 3 Satz 5 BGB folgende Einwendungen:\n\n" + bullets(points)
	body += "\nWir bitten um Einsicht in die Abrechnungsunterlagen (Rechnungen, Verträge, Verteilerschlüssel) und um eine berichtigte Abrechnung. Bis dahin behalten wir uns weitere Einwendungen vor.\n"
	body += footer(l)
	ex := say(locale, "explain.objection")
	if c.ObjectionBy != nil {
		ex += say(locale, "explain.objection_by", dayDE(*c.ObjectionBy))
	}
	ex += say(locale, "explain.objection_rest")
	return Letter{Kind: LetterObjection, Subject: subject, Body: body, Explanation: ex}, nil
}

// labelOf names a category by the statement's own wording.
func labelOf(st Statement, cat string) string {
	var ls []string
	for _, l := range st.Lines {
		if l.Cat == cat && l.Label != "" {
			ls = append(ls, l.Label)
		}
	}
	if len(ls) == 0 {
		return cat
	}
	return strings.Join(ls, ", ")
}
