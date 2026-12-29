package tax

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	noticeport "github.com/siriusfreak/lifeholder/internal/taxbescheid/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The comparison of a Steuerbescheid with the filing sheet of its year (roadmap #12 / T30): per
// figure, what the household's calculation (the same Compute the sheet shows) says against what
// the Finanzamt printed. Root figures (wage, Werbungskosten, Vorsorge, Lohnsteuer credited, §35a)
// each become a row; the Festsetzung (ESt + Soli + KiSt) is the total. An unfavourable row's
// effect is estimated with the couple's marginal rate (income side) or taken as is (tax side).

// The stored notices and payments are taxbescheid's (taxbescheid/port): the core reads and
// writes them through port.Store.
type (
	TaxNotice     = noticeport.TaxNotice
	NoticePayment = noticeport.NoticePayment
	PaymentStatus = noticeport.PaymentStatus
)

const (
	PayMatched = noticeport.PayMatched
	PayDiffers = noticeport.PayDiffers
	PayMissing = noticeport.PayMissing
	PayPending = noticeport.PayPending
)

// Payment kinds.
const (
	PaySettlement = noticeport.PaySettlement
	PayPrepayment = noticeport.PayPrepayment
)

// Evidence link roles from a notice's document to the bank booking of a payment.
const (
	roleTaxSettlement = noticeport.RoleSettlement
	roleTaxPrepayment = noticeport.RolePrepayment
)

// NoticeFromParsed builds the stored form of a parsed notice of a document: its Bekanntgabe and
// Einspruch deadline follow from the issue date under the household's deadline rules (nil = the
// installation default; a region without the Einspruch leaves both empty).
func NoticeFromParsed(docID uuid.UUID, title string, v scope.Visibility, p ParsedNotice, rules region.DeadlineRules) TaxNotice {
	n := TaxNotice{DocumentID: docID, Title: excerpt(title, 300), Visibility: v, Kind: p.Kind, TaxYear: p.TaxYear,
		IssuedOn: p.IssuedOn, Amended: p.Amended, Joint: p.Joint, Figures: p.Figures, Refund: p.Refund,
		Provisional: p.Provisional, Provisions: excerpt(p.Provisions, 500), ReviewReserve: p.ReviewReserve,
		Deviation: p.Deviation, DeviationText: excerpt(p.DeviationText, 700), Prepayments: p.Prepayments,
		Finanzamt: excerpt(p.Finanzamt, 120), Steuernummer: excerpt(p.Steuernummer, 40), ParserVersion: BescheidParserVersion}
	if p.IssuedOn != nil {
		if d, ok := rulesOr(rules).Appeal(appealEinspruch, *p.IssuedOn, region.ChannelPost); ok {
			n.Bekanntgabe, n.AppealUntil = &d.Served, &d.Due
		}
	}
	return n
}

// CompareRow is one figure of the notice against the calculation.
type CompareRow struct {
	Key    string
	Person *uuid.UUID // per-person figures
	Ours   decimal.Decimal
	Theirs decimal.Decimal
	// Unfavourable: the Finanzamt's figure costs the household tax; Effect is the estimate (≥ 0).
	Unfavourable bool
	Effect       decimal.Decimal
}

// Diff is theirs − ours.
func (r CompareRow) Diff() decimal.Decimal { return r.Theirs.Sub(r.Ours) }

// Comparison of a notice with the year's calculation.
type Comparison struct {
	Rows []CompareRow // root figures with a difference worth naming
	// The Festsetzung: our ESt + Soli + KiSt (the Abgeltungsteuer left out) against the notice's.
	OursTax   decimal.Decimal
	TheirsTax decimal.Decimal
	HasTax    bool
	Assess    Assessment
}

// TaxDiff is the notice's Festsetzung minus ours (positive: the Finanzamt asks for more).
func (c Comparison) TaxDiff() decimal.Decimal { return c.TheirsTax.Sub(c.OursTax) }

// Unfavourable lists the rows that cost the household.
func (c Comparison) Unfavourable() []CompareRow {
	var out []CompareRow
	for _, r := range c.Rows {
		if r.Unfavourable {
			out = append(out, r)
		}
	}
	return out
}

// Tolerances: notices print whole euros (ours carry cents), so small differences are rounding.
var (
	rowTolerance = decimal.NewFromInt(2)
	taxTolerance = decimal.NewFromInt(10)
)

// CompareNotice compares an assessment with the calculation of the rule context's year.
func CompareNotice(n TaxNotice, c *RuleContext) Comparison {
	cmp := Comparison{Assess: c.Result.Chosen(c.Choice()).Kind}
	if n.Joint != nil {
		cmp.Assess = AssessSeparate
		if *n.Joint && c.Result.Joint != nil {
			cmp.Assess = AssessJoint
		}
	}
	v := c.Result.Chosen(cmp.Assess)
	rate := v.MarginalRate
	if fest := n.Figures[FigFestgesetzt]; len(fest) > 0 {
		cmp.HasTax = true
		cmp.TheirsTax = sumVals(fest)
		cmp.OursTax = v.ESt.Add(v.Soli).Add(v.KiSt).Round(2)
		if !cmp.Assess.isJoint() && len(c.Input.Persons) > 1 {
			// A separate notice concerns one spouse: compare with that spouse's tax.
			if i := c.noticePerson(n); i >= 0 && i < len(v.PerPerson) {
				pt := v.PerPerson[i]
				cmp.OursTax = pt.ESt.Add(pt.Soli).Add(pt.KiSt).Round(2)
			}
		}
	}
	add := func(key string, person *uuid.UUID, ours, theirs decimal.Decimal, worseWhenHigher, incomeSide bool) {
		diff := theirs.Sub(ours)
		if diff.Abs().LessThan(rowTolerance) {
			return
		}
		r := CompareRow{Key: key, Person: person, Ours: ours.Round(2), Theirs: theirs}
		if diff.IsPositive() == worseWhenHigher {
			r.Unfavourable = true
			r.Effect = diff.Abs()
			if incomeSide {
				r.Effect = diff.Abs().Mul(rate)
			}
			r.Effect = r.Effect.Round(0)
		}
		cmp.Rows = append(cmp.Rows, r)
	}
	order := c.personOrder(n)
	for col, i := range order {
		if i < 0 || i >= len(c.Input.Persons) {
			continue
		}
		pid := uid(c.Input.Persons[i].UserID)
		if t, ok := n.Fig(FigBrutto, col); ok {
			add(FigBrutto, pid, c.Input.Persons[i].Gross, t, true, true)
		}
		if t, ok := n.Fig(FigWerbungskosten, col); ok {
			add(FigWerbungskosten, pid, c.Result.Persons[i].WK, t, false, true)
		}
	}
	if t, ok := n.Fig(FigVorsorge, 0); ok {
		ours := v.Vorsorge.Deductible
		if len(order) == len(c.Result.Persons) {
			ours = ours.Add(v.Altersvorsorge.Deductible) // joint: the couple's one Höchstbetrag (§10 Abs. 3 S. 2)
		} else {
			for _, i := range order {
				if i >= 0 && i < len(c.Result.Persons) {
					ours = ours.Add(c.Result.Persons[i].Altersvorsorge)
				}
			}
		}
		if cmp.Assess.isJoint() || len(order) == len(c.Result.Persons) {
			add(FigVorsorge, nil, ours, t, false, true)
		}
	}
	if t, ok := n.Fig(FigSteuerabzugLohn, 0); ok {
		var ours decimal.Decimal
		for _, i := range order {
			if i >= 0 && i < len(c.Input.Persons) {
				ours = ours.Add(c.Input.Persons[i].LohnsteuerPaid)
			}
		}
		add(FigSteuerabzugLohn, nil, ours, t, false, false)
	}
	if t, ok := n.Fig(FigCredit35a, 0); ok {
		add(FigCredit35a, nil, v.Credit35a, t, false, false)
	}
	if t, ok := n.Fig(FigZvE, 0); ok && len(cmp.Rows) == 0 {
		// Only when no root figure explains it: a zvE difference points at a figure not read.
		ours := v.ZvE
		if !cmp.Assess.isJoint() && len(order) == 1 && order[0] >= 0 && order[0] < len(v.PerPerson) {
			ours = v.PerPerson[order[0]].ZvE
		}
		add(FigZvE, nil, ours, t, true, true)
	}
	return cmp
}

func (a Assessment) isJoint() bool { return a == AssessJoint }

// personOrder maps the notice's columns (Person A, B) to the input's persons: the assignment whose
// Bruttoarbeitslohn is closest. A separate notice has one column: the person it fits best.
func (c *RuleContext) personOrder(n TaxNotice) []int {
	brutto := n.Figures[FigBrutto]
	persons := c.Input.Persons
	switch {
	case len(persons) == 0:
		return nil
	case len(brutto) >= 2 && c.couple():
		dist := func(a, b int) decimal.Decimal {
			return brutto[0].Sub(persons[a].Gross).Abs().Add(brutto[1].Sub(persons[b].Gross).Abs())
		}
		if dist(1, 0).LessThan(dist(0, 1)) {
			return []int{1, 0}
		}
		return []int{0, 1}
	case len(brutto) == 1:
		return []int{c.closestGross(brutto[0])}
	case len(persons) == 1:
		return []int{0}
	case n.Joint != nil && *n.Joint:
		return []int{0, 1}
	}
	return []int{c.closestGross(decimal.Zero)}
}

func (c *RuleContext) closestGross(g decimal.Decimal) int {
	best, bi := decimal.Zero, 0
	for i, p := range c.Input.Persons {
		d := p.Gross.Sub(g).Abs()
		if i == 0 || d.LessThan(best) {
			best, bi = d, i
		}
	}
	return bi
}

// noticePerson is the person a separate notice concerns (-1 when unknown).
func (c *RuleContext) noticePerson(n TaxNotice) int {
	if o := c.personOrder(n); len(o) == 1 {
		return o[0]
	}
	return -1
}

// figureLabelDE is the German name of a compared figure (the Einspruch draft and the texts).
var figureLabelDE = map[string]string{
	FigBrutto:          "Bruttoarbeitslohn",
	FigWerbungskosten:  "Werbungskosten (Einkünfte aus nichtselbständiger Arbeit)",
	FigVorsorge:        "Vorsorgeaufwendungen",
	FigSteuerabzugLohn: "Anzurechnende Lohnsteuer (Steuerabzug vom Lohn)",
	FigCredit35a:       "Steuerermäßigung nach § 35a EStG",
	FigZvE:             "Zu versteuerndes Einkommen",
	FigFestgesetzt:     "Festgesetzte Steuern",
}

// FigureLabel returns the German label of a figure key.
func FigureLabel(key string) string {
	if l, ok := figureLabelDE[key]; ok {
		return l
	}
	return key
}

func eurDE(x decimal.Decimal) string {
	s := FormatEUR(x, LocaleRU) // «1 234,56 €» with non-breaking spaces
	return strings.ReplaceAll(strings.ReplaceAll(s, " €", " €"), " ", ".")
}

// EinspruchDraft is a German Einspruch letter against the notice naming each unfavourable row;
// names maps the persons to their display names (the Ehemann/Ehefrau wording is left to the
// household). It is a draft to check and complete, never sent anywhere.
func EinspruchDraft(n TaxNotice, cmp Comparison, names map[uuid.UUID]string) string {
	var b strings.Builder
	fa := n.Finanzamt
	if fa == "" {
		fa = "Finanzamt [Name]"
	}
	stnr := n.Steuernummer
	if stnr == "" {
		stnr = "[Steuernummer]"
	}
	issued := "[Datum]"
	if n.IssuedOn != nil {
		issued = n.IssuedOn.Format("02.01.2006")
	}
	year := "[Jahr]"
	if n.TaxYear > 0 {
		year = fmt.Sprint(n.TaxYear)
	}
	fmt.Fprintf(&b, "[Vorname Name, Anschrift]\n\nAn das %s\n\nSteuernummer: %s\n\n", fa, stnr)
	fmt.Fprintf(&b, "Einspruch gegen den Bescheid für %s über Einkommensteuer, Solidaritätszuschlag und Kirchensteuer vom %s\n\n", year, issued)
	b.WriteString("Sehr geehrte Damen und Herren,\n\n")
	b.WriteString("gegen den oben genannten Bescheid lege ich / legen wir hiermit Einspruch ein (§ 347 Abs. 1, § 355 Abs. 1 AO).\n\n")
	b.WriteString("Begründung:\n")
	rows := cmp.Unfavourable()
	if len(rows) == 0 {
		b.WriteString("Der Bescheid weicht von der eingereichten Steuererklärung ab. [Abweichung beschreiben]\n")
	} else {
		b.WriteString("Der Bescheid weicht in folgenden Punkten zu unseren Ungunsten von der eingereichten Steuererklärung ab:\n")
	}
	for _, r := range rows {
		who := ""
		if r.Person != nil {
			if name := names[*r.Person]; name != "" {
				who = " (" + name + ")"
			}
		}
		fmt.Fprintf(&b, "- %s%s: erklärt %s, im Bescheid angesetzt %s.\n", FigureLabel(r.Key), who, eurDE(r.Ours), eurDE(r.Theirs))
	}
	if n.DeviationText != "" {
		fmt.Fprintf(&b, "\nIn den Erläuterungen heißt es: „%s“\n", n.DeviationText)
	}
	b.WriteString("\nWir beantragen, die Besteuerungsgrundlagen wie erklärt anzusetzen und die Steuer entsprechend herabzusetzen. ")
	b.WriteString("Die Nachweise fügen wir bei bzw. reichen sie auf Anforderung nach.\n")
	if n.Refund != nil && n.Refund.IsNegative() {
		b.WriteString("\nZugleich beantragen wir die Aussetzung der Vollziehung in Höhe des streitigen Betrags (§ 361 AO).\n")
	}
	b.WriteString("\nMit freundlichen Grüßen\n\n[Unterschrift(en) – bei Zusammenveranlagung beider Ehegatten]\n")
	return b.String()
}

// unfavourableKeys is the sorted list of unfavourable row keys (finding params, task dedupe).
func unfavourableKeys(cmp Comparison) []string {
	var out []string
	for _, r := range cmp.Unfavourable() {
		if !slices.Contains(out, r.Key) {
			out = append(out, r.Key)
		}
	}
	slices.Sort(out)
	return out
}
