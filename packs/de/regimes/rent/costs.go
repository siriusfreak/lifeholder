package rent

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Nebenkosten: the cost lines of a statement by BetrKV category, their plausibility against the
// Betriebskostenspiegel (params.go) and the §12 HeizkostenV cut. Pure. Sources: §§1, 2 BetrKV
// (Nr. 15 a/b: cable TV user fees only until 30.06.2024; §1 Abs. 2: administration, maintenance and
// repairs are never Betriebskosten), §12 Abs. 1 HeizkostenV, §556 Abs. 3 Satz 5 BGB (objections
// within twelve months of the Zugang).

// fold lower-cases and spells umlauts out, so keywords match either spelling.
func fold(s string) string {
	s = strings.ToLower(s)
	return strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "−", "-").Replace(s)
}

// catKeywords map folded keywords to a category; the first matching group wins, so specific
// groups come first (Warmwasser before Wasser, Straßenreinigung before Reinigung).
var catKeywords = []struct {
	cat   string
	words []string
}{
	{CatVerwaltung, []string{"verwaltungskosten", "verwaltungsgebuehr", "hausverwaltung", "kontofuehrung", "bankgebuehr", "porto"}},
	{CatInstandhaltung, []string{"instandhaltung", "instandsetzung", "reparatur"}},
	{CatWarmwasser, []string{"warmwasser", "wassererwaermung", "legionell"}},
	{CatHeizSonstige, []string{"heizungswartung", "wartung heizung", "wartung der heizung", "messdienst", "ablesung",
		"verbrauchserfassung", "geraetemiete", "miete erfassungsgeraete", "heizkostenverteiler", "betriebsstrom heizung"}},
	{CatHeizung, []string{"heizkosten", "heizung", "fernwaerme", "waermelieferung", "brennstoff", "heizoel", "erdgas"}},
	{CatEntwaesserung, []string{"entwaesserung", "abwasser", "schmutzwasser", "niederschlag", "regenwasser", "sielgebuehr", "kanalgebuehr"}},
	{CatWasser, []string{"wasserversorgung", "kaltwasser", "frischwasser", "wassergeld", "wasser"}},
	{CatGrundsteuer, []string{"grundsteuer", "oeffentliche lasten"}},
	{CatAufzug, []string{"aufzug", "fahrstuhl", "personenaufzug"}},
	{CatStrasse, []string{"strassenreinigung", "strassenreinig"}},
	{CatWinterdienst, []string{"winterdienst", "schneebeseitigung", "schnee"}},
	{CatMuell, []string{"muell", "abfall", "bsr"}},
	{CatHauswart, []string{"hauswart", "hausmeister"}},
	{CatReinigung, []string{"hausreinigung", "treppenhausreinigung", "treppenreinigung", "gebaeudereinigung",
		"ungeziefer", "schaedlingsbekaempfung", "reinigung"}},
	{CatGarten, []string{"gartenpflege", "garten", "gruenanlage", "gruenflaeche", "spielplatz"}},
	{CatBeleuchtung, []string{"beleuchtung", "allgemeinstrom", "hausstrom", "strom allgemein"}},
	{CatSchornstein, []string{"schornstein", "kaminfeger", "immissionsmessung"}},
	{CatVersicherung, []string{"versicherung"}},
	{CatAntenne, []string{"kabelfernsehen", "kabelanschluss", "breitband", "antenne", "kabel-tv", "kabel tv", "tv-versorgung"}},
	{CatWaesche, []string{"waschkueche", "waschmaschine", "waeschepflege", "trockner"}},
	{CatSonstige, []string{"rauchwarnmelder", "rauchmelder", "dachrinne", "feuerloescher", "sonstige betriebskosten", "sonstige kosten"}},
}

// ClassifyLine implements rentlaw.Law: the category of a cost line's text (CatUnknown when nothing matches).
func (Law) ClassifyLine(label string) string {
	f := fold(label)
	for _, g := range catKeywords {
		for _, w := range g.words {
			if strings.Contains(f, w) {
				return g.cat
			}
		}
	}
	return CatUnknown
}

var (
	// A German money amount (1.234,56 / 1234,56), optionally signed; a third decimal, a percentage,
	// an area, a key or a consumption unit right after it means it is no money amount.
	moneyRe = regexp.MustCompile(`(^|[^\d,.])(-|−)?\s?(\d{1,3}(?:\.\d{3})+|\d+),(\d{2})(\d?)(\s?(%|m²|m2\b|qm\b|kwh\b|m³|m3\b|einheiten\b|tage\b|personen\b|anteile?\b))?`)
	// Lines that are totals, advances or the balance, never a cost.
	skipLineRe = regexp.MustCompile(`\b(summe|gesamt|gesamtsumme|zwischensumme|gesamtkosten|insgesamt|vorauszahlung|vorauszahlungen|abschlag|abschlaege|nachzahlung|guthaben|saldo|ergebnis|uebertrag)\b`)
)

// moneyAmounts returns the money amounts of a line, in order.
func moneyAmounts(line string) []decimal.Decimal {
	var out []decimal.Decimal
	for _, m := range moneyRe.FindAllStringSubmatch(line, -1) {
		if m[5] != "" || m[7] != "" {
			continue
		}
		v, err := decimal.NewFromString(strings.ReplaceAll(m[3], ".", "") + "." + m[4])
		if err != nil {
			continue
		}
		if m[2] != "" {
			v = v.Neg()
		}
		out = append(out, v)
	}
	return out
}

// ParseCostLines reads the cost lines of a statement's text: a line naming a category with at least
// one money amount; the last amount is the tenant's share (the tables run Gesamtkosten → Schlüssel →
// Ihr Anteil). Totals, advances and the balance are skipped; a line repeated with the same amount
// counts once.
func (l Law) ParseCostLines(text string) []CostLine {
	var out []CostLine
	seen := map[string]bool{}
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || len(line) > 240 {
			continue
		}
		f := fold(line)
		if skipLineRe.MatchString(f) {
			continue
		}
		cat := l.ClassifyLine(line)
		if cat == CatUnknown {
			continue
		}
		amts := moneyAmounts(line)
		if len(amts) == 0 {
			continue
		}
		amt := amts[len(amts)-1]
		if !amt.IsPositive() {
			continue
		}
		label := strings.TrimSpace(moneyRe.ReplaceAllString(line, "$1"))
		label = strings.Trim(strings.Join(strings.Fields(label), " "), " :;-|€")
		if len(label) > 120 {
			label = label[:120]
		}
		key := cat + "|" + fold(label) + "|" + amt.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, CostLine{Cat: cat, Label: label, Amount: amt})
	}
	return out
}

// DetectHeating reads from a statement's text how heating was billed: consumption when it names a
// consumption share or meters, flat when it bills heating by area or as a lump sum without either,
// unknown otherwise. Also whether it says the meters are read remotely.
func (Law) DetectHeating(text string) (mode, remote string) {
	f := fold(text)
	mode, remote = HeatUnknown, Unknown
	if strings.Contains(f, "fernablesbar") || strings.Contains(f, "funkablesung") || strings.Contains(f, "funkzaehler") ||
		strings.Contains(f, "funkerfassung") {
		remote = Yes
	}
	hasHeat := strings.Contains(f, "heizkosten") || strings.Contains(f, "heizung") || strings.Contains(f, "waerme")
	if !hasHeat {
		return mode, remote
	}
	for _, w := range []string{"verbrauchskosten", "verbrauchsanteil", "verbrauchsabhaengig", "heizkostenverteiler",
		"waermemengenzaehler", "waermezaehler", "verbrauchseinheiten", "ablesewerte", "verbrauchswerte"} {
		if strings.Contains(f, w) {
			return HeatConsumption, remote
		}
	}
	for _, w := range []string{"nach wohnflaeche", "nach flaeche", "pauschal", "nach m²", "nach qm", "flaechenschluessel"} {
		if strings.Contains(f, w) {
			return HeatFlat, remote
		}
	}
	return mode, remote
}

// monthsOf counts the months of a period (12 without one).
func monthsOf(from, to *time.Time) int {
	if from == nil || to == nil || to.Before(*from) {
		return 12
	}
	n := (to.Year()-from.Year())*12 + int(to.Month()-from.Month()) + 1
	if to.Day() < from.Day() { // 15.03.–14.03. is twelve months
		n--
	}
	return max(1, min(n, 24))
}

// CheckStatement checks st for a flat in city with area (the statement's own area wins).
func (Law) CheckStatement(st Statement, city string, area *decimal.Decimal) StatementCheck {
	c := StatementCheck{Months: monthsOf(st.PeriodFrom, st.PeriodTo), Area: area}
	if st.AreaM2 != nil {
		c.Area = st.AreaM2
	}
	b := benchmarksFor(city)
	c.Benchmark = b.Source
	sums := map[string]decimal.Decimal{}
	for _, l := range st.Lines {
		sums[l.Cat] = sums[l.Cat].Add(l.Amount)
		c.Total = c.Total.Add(l.Amount)
	}
	div := decimal.Zero
	if c.Area != nil && c.Area.IsPositive() {
		div = c.Area.Mul(decimal.NewFromInt(int64(c.Months)))
	}
	perM2 := func(v decimal.Decimal) *decimal.Decimal {
		if div.IsZero() {
			return nil
		}
		x := v.Div(div).Round(2)
		return &x
	}
	// The DMB names some categories together: compare their sum.
	combined := map[string]decimal.Decimal{}
	if city != CityBerlin {
		for cat, v := range sums {
			if to, ok := germanyCombined[cat]; ok {
				combined[to] = combined[to].Add(v)
			}
		}
	}
	var cold, warm decimal.Decimal
	for _, cat := range Categories {
		v, ok := sums[cat]
		if !ok {
			continue
		}
		cc := CatCheck{Cat: cat, Amount: v, PerM2Month: perM2(v)}
		switch {
		case heatingCats[cat]:
			warm = warm.Add(v)
			c.HeatingTotal = c.HeatingTotal.Add(v)
		case !notAllowedCats[cat] && cat != CatUnknown:
			cold = cold.Add(v)
		}
		cmpVal := v
		if _, merged := germanyCombined[cat]; merged && city != CityBerlin {
			c.Cats = append(c.Cats, cc) // compared under the combined category
			continue
		}
		if x, ok := combined[cat]; ok {
			cmpVal = cmpVal.Add(x)
			cc.PerM2Month = perM2(cmpVal) // shown as compared: with the categories the source names together
		}
		if bench, ok := b.ByCat[cat]; ok {
			mean := bench.Mean
			cc.Mean = &mean
			if !bench.Upper.IsZero() {
				up := bench.Upper
				cc.Upper = &up
			}
			if per := perM2(cmpVal); per != nil {
				high := mean.Mul(highFactor)
				if cc.Upper != nil {
					high = *cc.Upper
				}
				switch {
				case per.GreaterThan(high):
					cc.Flag = FlagHigh
				case per.GreaterThan(mean):
					cc.Flag = FlagAboveAvg
				}
			}
		}
		if notAllowedCats[cat] {
			cc.Flag = FlagNotAllowed
			c.NotAllowed = c.NotAllowed.Add(v)
		}
		if cat == CatAntenne && st.PeriodTo != nil && st.PeriodTo.After(cableUmlageEndsOn) {
			if fee, _ := cableFees(st); fee.IsPositive() {
				cc.Flag = FlagCableAfter
			}
		}
		c.Cats = append(c.Cats, cc)
	}
	c.ColdPerM2, c.WarmPerM2 = perM2(cold), perM2(warm)
	for _, cc := range c.Cats {
		if cc.Flag != "" && !slices.Contains(c.Flags, cc.Flag) {
			c.Flags = append(c.Flags, cc.Flag)
		}
	}
	switch {
	case st.HeatingMode == HeatFlat:
		c.HeatCutPct = heatCutFlat.Mul(hundred)
		c.HeatCut = c.HeatingTotal.Mul(heatCutFlat).Round(2)
	case st.RemoteReadable == No || (st.RemoteReadable == Yes && st.MonthlyInfo == No):
		c.HeatCutPct = heatCutRemote.Mul(hundred)
		c.HeatCut = c.HeatingTotal.Mul(heatCutRemote).Round(2)
		// Older meters need not be remotely readable before 2027 (§5 Abs. 2 Satz 2 HeizkostenV);
		// missing monthly information (§6a) is a breach on its own.
		c.HeatCutMaybe = st.RemoteReadable == No && (st.PeriodTo == nil || st.PeriodTo.Before(remoteAllFrom))
	}
	if st.ReceivedOn != nil {
		ob := addMonths(civil(*st.ReceivedOn), 12)
		c.ObjectionBy = &ob
	}
	return c
}

// Antenna lines §2 Nr. 15 BetrKV still lets the landlord charge after 30.06.2024: the operating
// electricity and the checks of a Gemeinschaftsantenne (a), the electricity of a broadband
// distribution system (b), and a fibre distribution system's electricity and §72 TKG
// Bereitstellungsentgelt (c).
var antenneChargeable = []string{"strom", "wartung", "pruefung", "einstellung", "glasfaser", "bereitstellungsentgelt", "72 tkg"}

// Antenna lines that name the cable TV user fees or broadband basic fees that ended on 30.06.2024.
var antenneFee = []string{"kabel", "tv", "fernseh", "nutzungsentgelt", "nutzungsgebuehr", "grundgebuehr", "urheber"}

// cableFees sums the antenna lines of st that are cable TV / broadband fees (not the still
// chargeable electricity, checks or fibre provision fee) and returns their labels. A line that
// names neither is left alone.
func cableFees(st Statement) (decimal.Decimal, []string) {
	var sum decimal.Decimal
	var labels []string
	for _, l := range st.Lines {
		if l.Cat != CatAntenne {
			continue
		}
		f := fold(l.Label)
		if slices.ContainsFunc(antenneChargeable, func(w string) bool { return strings.Contains(f, w) }) ||
			!slices.ContainsFunc(antenneFee, func(w string) bool { return strings.Contains(f, w) }) {
			continue
		}
		sum = sum.Add(l.Amount)
		if l.Label != "" {
			labels = append(labels, l.Label)
		}
	}
	return sum, labels
}
