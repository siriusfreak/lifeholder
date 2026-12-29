package tax

import (
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The filling sheet (research report §7 option A): per Anlage and person, the field label, its
// Kennzahl and the value to type into Mein ELSTER, with the records it comes from. Line numbers
// change every year, so lines are keyed by field; Kennzahlen are per-year data and carry a
// verified flag: the 2025 Kennzahlen of Anlage N, Vorsorgeaufwand and KAP were checked against the
// official October 2025 Vordrucke (sheet_kz.go); 2026 ones are unverified until its forms are out. Only confirmed items count; suggestions are listed as pending.

// SheetLine is one field of one Anlage.
type SheetLine struct {
	Form       Form
	Person     *uuid.UUID
	Field      string
	Kz         string // "" = Kennzahl not on file for this year
	KzVerified bool
	Label      string // German, as on the form
	Unit       string // EUR | days | km | text
	Value      string
	Required   bool
	Sources    []Citation
}

// FormKey is an Anlage of one person (Person = uuid.Nil for the household).
type FormKey struct {
	Form   Form
	Person uuid.UUID
}

// SheetForm is one Anlage (per person or for the household) with its progress.
type SheetForm struct {
	Form    Form
	Person  *uuid.UUID
	Filled  int // required lines with a value
	Total   int // required lines
	Pending int // suggested items and open warnings for this Anlage
}

// Sheet is the filling sheet of a year in one viewer's scope.
type Sheet struct {
	Year       int
	Assessment Assessment
	Forms      []SheetForm
	Lines      []SheetLine
}

// field describes a sheet field: Anlage, key, Kennzahl of the year and the German label.
type field struct {
	form  Form
	key   string
	kz    string
	label string
	unit  string
	req   bool
}

// fieldsByYear holds the per-year field catalogue (Kennzahl of the Person A column). 2025 and 2026
// share the layout; kz2025 (sheet_kz.go) has the Person B column and what was verified.
var fieldsByYear = map[int][]field{2025: baseFields, 2026: baseFields}

var baseFields = []field{
	{FormMain, "veranlagungsart", "", "Veranlagungsart", "text", true},
	{FormMain, "religion", "", "Religionsschlüssel", "text", true},

	{FormN, "brutto", "110", "Bruttoarbeitslohn (LStB Zeile 3)", "EUR", true},
	{FormN, "lohnsteuer", "140", "Lohnsteuer (LStB Zeile 4)", "EUR", true},
	{FormN, "soli", "150", "Solidaritätszuschlag (LStB Zeile 5)", "EUR", true},
	{FormN, "kist", "142", "Kirchensteuer des Arbeitnehmers (LStB Zeile 6)", "EUR", false},
	{FormN, "arbeitstage", "110", "Erste Tätigkeitsstätte aufgesucht an Tagen (Zeile 29)", "days", false},
	{FormN, "entfernung_km", "111", "Einfache Entfernung in km (Zeile 30; davon mit eigenem PKW: Zeile 31 Kz 112, mit ÖPNV/Fahrrad/zu Fuß: Zeile 33)", "km", false},
	{FormN, "oepnv_kosten", "114", "Aufwendungen für öffentliche Verkehrsmittel (wenn höher als die Entfernungspauschale)", "EUR", false},
	{FormN, "ag_fahrtkosten", "290", "Steuerfreie Arbeitgeberleistungen für Fahrten (LStB Zeile 17)", "EUR", false},
	{FormN, "ag_fahrtkosten_pauschal", "295", "Pauschal besteuerte Arbeitgeberleistungen für Fahrten (LStB Zeile 18)", "EUR", false},
	{FormN, "homeoffice_tage", "335", "Tage mit Tagespauschale (Homeoffice; Kz 336, wenn dauerhaft kein anderer Arbeitsplatz zur Verfügung steht)", "days", false},
	{FormN, "gewerkschaft", "310", "Beiträge zu Berufsverbänden", "EUR", false},
	{FormN, "arbeitsmittel", "320", "Aufwendungen für Arbeitsmittel", "EUR", false},
	{FormN, "fortbildung", "330", "Fortbildungskosten", "EUR", false},
	{FormN, "weitere_wk", "380", "Weitere Werbungskosten", "EUR", false},

	{FormVorsorge, "rv_an", "300", "Arbeitnehmeranteil Rentenversicherung (LStB Zeile 23a)", "EUR", true},
	{FormVorsorge, "rv_ag", "304", "Arbeitgeberanteil Rentenversicherung (LStB Zeile 22a)", "EUR", true},
	{FormVorsorge, "kv_an", "320", "Beiträge zur gesetzlichen Krankenversicherung (LStB Zeile 25)", "EUR", true},
	{FormVorsorge, "pv_an", "323", "Beiträge zur sozialen Pflegeversicherung (LStB Zeile 26)", "EUR", true},
	{FormVorsorge, "kv_ag_zuschuss", "", "Steuerfreie Arbeitgeberzuschüsse zur Kranken- und Pflegeversicherung (LStB Zeile 24a–c)", "EUR", false},
	{FormVorsorge, "av_an", "370", "Beiträge zur Arbeitslosenversicherung (LStB Zeile 27)", "EUR", false},
	{FormVorsorge, "ruerup", "303", "Beiträge zu Basisrentenverträgen (Rürup)", "EUR", false},
	{FormVorsorge, "gkv_self", "326", "Gesetzliche Kranken- und Pflegeversicherung (nicht in der LStB; PV-Anteil gehört in Kz 329)", "EUR", false},
	{FormVorsorge, "gkv_self_refund", "330", "Erstattete Beiträge zur gesetzlichen KV/PV (nicht in der LStB)", "EUR", false},
	{FormVorsorge, "kv_zusatz", "338", "Wahl- und Zusatzleistungen (gesetzlich Versicherte)", "EUR", false},
	{FormVorsorge, "pkv_basis", "350", "Private Krankenversicherung (Basisabsicherung)", "EUR", false},
	{FormVorsorge, "ppv_basis", "351", "Private Pflege-Pflichtversicherung", "EUR", false},
	{FormVorsorge, "pkv_refund", "352", "Beitragsrückerstattungen (private KV/PV)", "EUR", false},
	{FormVorsorge, "pkv_zusatz", "354", "Zusatzversicherungen und Pflegezusatz (privat)", "EUR", false},
	{FormVorsorge, "bu", "501", "Berufs- und Erwerbsunfähigkeitsversicherungen", "EUR", false},
	{FormVorsorge, "weitere_vers", "502", "Unfall-, Haftpflicht- und Risikolebensversicherungen", "EUR", false},
	{FormVorsorge, "kapital_lv_alt", "503", "Kapitallebensversicherungen (Vertrag vor 2005)", "EUR", false},
	{FormVorsorge, "rente_alt", "504", "Rentenversicherungen ohne Kapitalwahlrecht (Vertrag vor 2005)", "EUR", false},

	{FormKAP, "guenstiger", "201", "Ich beantrage die Günstigerprüfung für sämtliche Kapitalerträge (Zeile 4, §32d Abs. 6; 1 = Ja)", "text", true},
	{FormKAP, "ueberpruefung", "202", "Ich beantrage eine Überprüfung des Steuereinbehalts für bestimmte Kapitalerträge (Zeile 5, §32d Abs. 4; 1 = Ja)", "text", false},
	{FormKAP, "ertraege_inland", "210", "Kapitalerträge, die dem inländischen Steuerabzug unterlegen haben (Zeile 7)", "EUR", false},
	{FormKAP, "aktiengewinne_inland", "212", "In Zeile 7 enthaltene Gewinne aus Aktienveräußerungen (Zeile 8)", "EUR", false},
	{FormKAP, "aktienverluste", "216", "Nicht ausgeglichene Verluste aus der Veräußerung von Aktien (Zeile 13, nur laut Verlustbescheinigung)", "EUR", false},
	{FormKAP, "ertraege_ausland", "234", "Ausländische Kapitalerträge ohne inländischen Steuerabzug (Zeile 19)", "EUR", false},
	{FormKAP, "aktiengewinne_ausland", "232", "In den Zeilen 18 und 19 enthaltene Gewinne aus Aktienveräußerungen (Zeile 20)", "EUR", false},
	{FormKAP, "aktienverluste_ausland", "236", "In den Zeilen 18 und 19 enthaltene Verluste aus der Veräußerung von Aktien (Zeile 23)", "EUR", false},
	{FormKAP, "sparer_genutzt", "217", "In Anspruch genommener Sparer-Pauschbetrag (Zeile 16)", "EUR", false},
	{FormKAP, "kapest", "280", "Kapitalertragsteuer (Zeile 37)", "EUR", false},
	{FormKAP, "soli_kap", "281", "Solidaritätszuschlag (Zeile 38)", "EUR", false},
	{FormKAP, "kist_kap", "282", "Kirchensteuer zur Kapitalertragsteuer (Zeile 39)", "EUR", false},
	{FormKAP, "auslaendische_steuer_angerechnet", "283", "Angerechnete ausländische Steuern (inländische Steuerbescheinigung)", "EUR", false},
	{FormKAP, "auslaendische_steuer", "284", "Anrechenbare noch nicht angerechnete ausländische Steuern", "EUR", false},

	{FormKAPINV, "fonds_ertraege", "", "Investmenterträge ausländischer Depots (vor Teilfreistellung)", "EUR", true},

	{FormSonder, "kirchensteuer", "", "Gezahlte Kirchensteuer", "EUR", false},
	{FormSonder, "spenden", "", "Zuwendungen (Spenden und Mitgliedsbeiträge)", "EUR", false},

	{FormHaushaltsnah, "haushaltsnah", "", "Haushaltsnahe Dienstleistungen (Arbeitskosten)", "EUR", false},
	{FormHaushaltsnah, "handwerker", "", "Handwerkerleistungen (Arbeitskosten)", "EUR", false},
	{FormHaushaltsnah, "minijob", "", "Geringfügige Beschäftigung im Haushalt", "EUR", false},

	{FormAV, "riester", "", "Riester-Vertrag: Daten übermittelt der Anbieter (Anlage AV ankreuzen)", "text", false},
}

type sheetBuilder struct {
	c      *RuleContext
	fields map[Form]map[string]field
	sheet  Sheet
}

// BuildSheet builds the filling sheet from a rule context (the calculation is already done) and
// the open findings per Anlage.
func BuildSheet(c *RuleContext, openFindings map[FormKey]int) Sheet {
	b := sheetBuilder{c: c, fields: map[Form]map[string]field{}}
	for _, f := range fieldsByYear[c.Year.Year] {
		if b.fields[f.form] == nil {
			b.fields[f.form] = map[string]field{}
		}
		b.fields[f.form][f.key] = f
	}
	choice := c.Result.Chosen(c.Choice()).Kind
	b.sheet = Sheet{Year: c.Year.Year, Assessment: choice}

	art := "Einzelveranlagung"
	if choice == AssessJoint {
		art = "Zusammenveranlagung"
	}
	b.add(FormMain, nil, "veranlagungsart", art, lawCite(srcEStG26))
	for _, p := range c.Persons {
		b.add(FormMain, uid(p.UserID), "religion", religionCode(p.Church))
	}

	guenstiger := len(ruleGuenstiger(c)) > 0
	for i, p := range c.Persons {
		pi := c.Input.Persons[i]
		r := c.Result.Persons[i]
		u := uid(p.UserID)
		wageCites := b.wageCites(p.UserID)
		if p.Employed || pi.Gross.IsPositive() {
			b.addEUR(FormN, u, "brutto", pi.Gross, wageCites...)
			b.addEUR(FormN, u, "lohnsteuer", pi.LohnsteuerPaid, wageCites...)
			b.addEUR(FormN, u, "soli", pi.SoliPaid, wageCites...)
			b.addEUR(FormN, u, "kist", pi.KiStPaid, wageCites...)
			wd := b.workdayCites(p.UserID)
			b.add(FormN, u, "arbeitstage", strconv.Itoa(pi.OfficeDays), wd...)
			b.add(FormN, u, "entfernung_km", pi.CommuteKm.Floor().String(), paramCite("Entfernungspauschale km 1–20", c.Params.EntfernungFirst20))
			if r.Transit { // §9 Abs. 2 S. 2 EStG: the year's pass costs beat the Pauschale (R010)
				b.addEUR(FormN, u, "oepnv_kosten", pi.TransitCost, lawCite(srcEStG9))
			}
			b.addEUR(FormN, u, "ag_fahrtkosten", pi.TaxFreeCommute, wageCites...)
			b.addEUR(FormN, u, "ag_fahrtkosten_pauschal", pi.FlatTaxedCommute, wageCites...)
			b.add(FormN, u, "homeoffice_tage", strconv.Itoa(r.HomeofficeDays), append(wd, paramCite("Homeoffice-Pauschale", c.Params.HomeofficePerDay))...)
			b.arbeitszimmer(u) // §9.74
			b.addItems(FormN, u, "gewerkschaft", CatGewerkschaft)
			b.addItems(FormN, u, "arbeitsmittel", CatArbeitsmittel)
			b.addItems(FormN, u, "fortbildung", CatFortbildung)
			b.addWhere(FormN, u, "weitere_wk", func(it Item) bool {
				return it.Category == CatWKOther && samePerson(it.PersonUserID, u) && !isTripLine(it)
			})
			b.tripLines(u)

			b.addEUR(FormVorsorge, u, "rv_an", pi.RVEmployee, wageCites...)
			b.addEUR(FormVorsorge, u, "rv_ag", pi.RVEmployer, wageCites...)
			b.addEUR(FormVorsorge, u, "kv_an", pi.KVEmployee, wageCites...)
			b.addEUR(FormVorsorge, u, "pv_an", pi.PVEmployee, wageCites...)
			// A Firmenzahler's lines 25/26 hold the whole contribution; the subsidy is set off (ownKVPV).
			if pi.KVSubsidy.IsPositive() {
				b.addEUR(FormVorsorge, u, "kv_ag_zuschuss", pi.KVSubsidy, wageCites...)
			}
			b.addEUR(FormVorsorge, u, "av_an", pi.AVEmployee, wageCites...)
		}
		if p.Employed || pi.Gross.IsPositive() || b.hasPersonItems(p.UserID, CatRuerup) {
			b.addItems(FormVorsorge, u, "ruerup", CatRuerup)
		}
		b.personVorsorge(u)
		b.capital(p, guenstiger)
	}
	var kist decimal.Decimal
	var wageCites []Citation
	for i, p := range c.Persons {
		kist = kist.Add(c.Input.Persons[i].KiStPaid)
		wageCites = append(wageCites, b.wageCites(p.UserID)...)
	}
	b.addEUR(FormSonder, nil, "kirchensteuer", kist, append(wageCites, lawCite(srcEStG10Abs1Nr4))...)
	b.householdVorsorge()
	b.addItems(FormSonder, nil, "spenden", CatSpende)
	if b.hasItems(CatHaushaltsnah, CatHandwerker, CatMinijob) {
		b.addItems(FormHaushaltsnah, nil, "haushaltsnah", CatHaushaltsnah)
		b.addItems(FormHaushaltsnah, nil, "handwerker", CatHandwerker)
		b.addItems(FormHaushaltsnah, nil, "minijob", CatMinijob)
	}
	b.unterhalt()
	b.medical()
	b.progress(openFindings)
	return b.sheet
}

// personVorsorge adds the per-person insurance lines that have items (A/B columns).
func (b *sheetBuilder) personVorsorge(u *uuid.UUID) {
	lines := []struct {
		key  string
		pred func(Item) bool
	}{
		{"gkv_self", func(it Item) bool { return it.Category == CatGKVBasisSelf }},
		{"gkv_self_refund", func(it Item) bool { return it.Category == CatKVRefund && it.Kz != kzPKVRefund }},
		{"kv_zusatz", func(it Item) bool { return it.Category == CatKVZusatz && it.Kz != kzPKVZusatz }},
		{"pkv_basis", func(it Item) bool { return it.Category == CatPKVBasis }},
		{"ppv_basis", func(it Item) bool { return it.Category == CatPPVBasis }},
		{"pkv_refund", func(it Item) bool { return it.Category == CatKVRefund && it.Kz == kzPKVRefund }},
		{"pkv_zusatz", func(it Item) bool {
			return it.Category == CatPflegeZusatz || it.Category == CatKVZusatz && it.Kz == kzPKVZusatz
		}},
	}
	for _, l := range lines {
		pred := func(it Item) bool { return samePerson(it.PersonUserID, u) && l.pred(it) }
		if b.hasWhere(pred) {
			b.addWhere(FormVorsorge, u, l.key, pred)
		}
	}
}

// householdVorsorge adds the H lines 501–504 (one household value) and the Riester note.
func (b *sheetBuilder) householdVorsorge() {
	for _, l := range []struct {
		key string
		cat Category
	}{{"bu", CatBU}, {"weitere_vers", CatVersicherung}, {"kapital_lv_alt", CatKapitalLVAlt}, {"rente_alt", CatRenteAlt}} {
		pred := func(it Item) bool { return it.Category == l.cat }
		if b.hasWhere(pred) {
			b.addWhere(FormVorsorge, nil, l.key, pred)
		}
	}
	for _, v := range b.c.Facts.Insurances {
		if v.Type == InsRiester && v.Status != InsuranceDismissed {
			b.add(FormAV, v.PolicyholderUserID, "riester", v.Insurer, evidenceCite(SubjectInsurance, v.ID, v.Name))
		}
	}
}

func (b *sheetBuilder) hasWhere(pred func(Item) bool) bool {
	for _, it := range b.c.Items {
		if it.Status != ItemRejected && pred(it) {
			return true
		}
	}
	return false
}

// counts reports a confirmed item the calculation counts: a duplicate of another item of the same
// payment (Snapshot.duplicateItems) is left out of the Input, so the sheet leaves it out too.
func (b *sheetBuilder) counts(it Item) bool {
	if it.Status != ItemConfirmed {
		return false
	}
	_, dup := b.c.dups[it.ID]
	return !dup
}

// addWhere sums the confirmed items matching pred and cites each.
func (b *sheetBuilder) addWhere(form Form, person *uuid.UUID, key string, pred func(Item) bool) {
	var sum decimal.Decimal
	var cites []Citation
	for _, it := range b.c.Items {
		if !b.counts(it) || !pred(it) {
			continue
		}
		sum = sum.Add(it.Deductible())
		cites = append(cites, evidenceCite(SubjectItem, it.ID, it.Description))
	}
	b.addEUR(form, person, key, sum, cites...)
}

func religionCode(c Church) string {
	switch c {
	case ChurchEv:
		return "EV"
	case ChurchRk:
		return "RK"
	case ChurchOther:
		return "andere"
	}
	return "VD (keine)"
}

func (b *sheetBuilder) add(form Form, person *uuid.UUID, key, value string, cites ...Citation) {
	f, ok := b.fields[form][key]
	if !ok {
		return
	}
	kz, verified := b.kennzahl(f, person)
	b.sheet.Lines = append(b.sheet.Lines, SheetLine{Form: form, Person: person, Field: key, Kz: kz, KzVerified: verified,
		Label: f.label, Unit: f.unit, Value: value, Required: f.req, Sources: cites})
}

func (b *sheetBuilder) addEUR(form Form, person *uuid.UUID, key string, v decimal.Decimal, cites ...Citation) {
	b.add(form, person, key, money(v), cites...)
}

func (b *sheetBuilder) hasItems(cats ...Category) bool {
	for _, it := range b.c.Items {
		for _, cat := range cats {
			if it.Category == cat && it.Status != ItemRejected {
				return true
			}
		}
	}
	return false
}

func (b *sheetBuilder) hasPersonItems(user uuid.UUID, cats ...Category) bool {
	for _, it := range b.c.Items {
		if it.PersonUserID != nil && *it.PersonUserID == user && it.Status != ItemRejected && slices.Contains(cats, it.Category) {
			return true
		}
	}
	return false
}

// addItems sums the confirmed items of a category (of a person, or household-level when person is
// nil — person-less donations plus everyone's) and cites each item.
func (b *sheetBuilder) addItems(form Form, person *uuid.UUID, key string, cat Category) {
	var sum decimal.Decimal
	var cites []Citation
	for _, it := range b.c.Items {
		if it.Category != cat || !b.counts(it) {
			continue
		}
		if person != nil && (it.PersonUserID == nil || *it.PersonUserID != *person) {
			continue
		}
		sum = sum.Add(it.Deductible())
		cites = append(cites, evidenceCite(SubjectItem, it.ID, it.Description))
	}
	b.addEUR(form, person, key, sum, cites...)
}

func (b *sheetBuilder) wageCites(user uuid.UUID) []Citation {
	var out []Citation
	for _, w := range b.c.Facts.Wages {
		if w.UserID != user {
			continue
		}
		for _, ev := range w.Evidence {
			out = append(out, evidenceCite(ev.Kind, ev.ID, w.Employer))
		}
	}
	return out
}

func (b *sheetBuilder) workdayCites(user uuid.UUID) []Citation {
	for _, w := range b.c.Facts.Workdays {
		if w.UserID == user {
			return []Citation{{Kind: "source", Label: "calendar"}}
		}
	}
	return nil
}

func (b *sheetBuilder) capital(p Person, guenstiger bool) {
	var inland, ausland, used, losses, kapest, soli, kist, foreign decimal.Decimal
	var gainsIn, gainsOut, lossesOut, credited decimal.Decimal
	var cites []Citation
	var funds []BrokerYear
	derived := false
	for _, by := range b.c.Facts.Capital {
		if by.UserID != p.UserID {
			continue
		}
		if by.Foreign {
			// No German paying agent: Zeile 19 (Kz 234) is the net result with the share losses in
			// it, the gains and losses it contains are Zeilen 20/23 (Kz 232/236); the foreign tax not
			// credited yet is Zeile 41 (Kz 284). Income keeps a share loss out (it only offsets
			// share gains, §20 Abs. 6 S. 4): the form wants it in.
			ausland = ausland.Add(by.Income).Sub(decimal.Max(decimal.Zero, by.StockLossesGross.Sub(by.StockGains)))
			if !by.FundIncome.IsZero() {
				funds = append(funds, by)
			}
			gainsOut, lossesOut = gainsOut.Add(by.StockGains), lossesOut.Add(by.StockLossesGross)
			foreign = foreign.Add(by.ForeignTax)
		} else {
			// Domestic brokers certify fund income after the Teilfreistellung, inside KAP.
			z7 := by.Income.Add(by.FundTaxable)
			inland = inland.Add(z7)
			// The Steuerbescheinigung: share gains in Zeile 8 (Kz 212) are part of Zeile 7 — after
			// the other losses were set off against them, so never above the broker's Zeile 7; the
			// Verlustbescheinigung's share losses in Zeile 13 (Kz 216), the foreign tax the bank
			// already credited in Zeile 40 (Kz 283).
			gainsIn = gainsIn.Add(decimal.Min(decimal.Max(decimal.Zero, by.StockGains), decimal.Max(decimal.Zero, z7)))
			losses = losses.Add(by.StockLosses)
			credited = credited.Add(by.ForeignTax)
		}
		used = used.Add(by.AllowanceUsed)
		kapest, soli, kist = kapest.Add(by.KapESt.Add(by.WithheldCombined)), soli.Add(by.Soli), kist.Add(by.KiSt)
		derived = derived || by.WithheldDerived
		for _, ev := range by.Evidence {
			cites = append(cites, evidenceCite(ev.Kind, ev.ID, by.Broker))
		}
	}
	withheld := kapest.Add(soli).Add(kist)
	if len(cites) == 0 && inland.IsZero() && ausland.IsZero() && len(funds) == 0 && withheld.IsZero() {
		return
	}
	u := uid(p.UserID)
	g := "nein"
	if guenstiger {
		g = "ja"
	}
	b.add(FormKAP, u, "guenstiger", g, lawCite(srcEStG32dAbs6))
	// The estimate refunds withholding (an unused Sparer-Pauschbetrag, losses set off across banks
	// or spouses): the Finanzamt re-assesses it only on request (§32d Abs. 4 EStG, Zeile 5). The
	// Günstigerprüfung of Zeile 4 includes that request.
	if pt, ok := b.personTax(p.UserID); ok && pt.CapitalReview && !guenstiger {
		b.add(FormKAP, u, "ueberpruefung", "ja", lawCite(srcEStG32dAbs4))
	}
	b.addEUR(FormKAP, u, "ertraege_inland", inland, cites...)
	if gainsIn.IsPositive() {
		b.addEUR(FormKAP, u, "aktiengewinne_inland", gainsIn, cites...)
	}
	b.addEUR(FormKAP, u, "aktienverluste", losses, cites...)
	b.addEUR(FormKAP, u, "ertraege_ausland", ausland, cites...)
	if gainsOut.IsPositive() {
		b.addEUR(FormKAP, u, "aktiengewinne_ausland", gainsOut, cites...)
	}
	if lossesOut.IsPositive() {
		b.addEUR(FormKAP, u, "aktienverluste_ausland", lossesOut, cites...)
	}
	b.addEUR(FormKAP, u, "sparer_genutzt", used, append(cites, paramCite("Sparer-Pauschbetrag", b.c.Params.SparerPauschbetrag))...)
	// A source that gave only the total: the three lines are split by the statutory rates
	// (SplitWithheld) until the Jahressteuerbescheinigung's figures replace them.
	// Each line cites the rate it was split by.
	rateCites := func(srcs ...Source) []Citation {
		out := append([]Citation(nil), cites...)
		if derived {
			for _, src := range srcs {
				out = append(out, lawCite(src))
			}
		}
		return out
	}
	b.addEUR(FormKAP, u, "kapest", kapest, rateCites(srcEStG43a1)...)
	b.addEUR(FormKAP, u, "soli_kap", soli, rateCites(srcSolZG4)...)
	b.addEUR(FormKAP, u, "kist_kap", kist, rateCites(srcEStG51a, srcKiSt)...)
	if credited.IsPositive() {
		b.addEUR(FormKAP, u, "auslaendische_steuer_angerechnet", credited, cites...)
	}
	b.addEUR(FormKAP, u, "auslaendische_steuer", foreign, cites...)
	for _, by := range funds {
		var fc []Citation
		for _, ev := range by.Evidence {
			fc = append(fc, evidenceCite(ev.Kind, ev.ID, by.Broker))
		}
		b.addEUR(FormKAPINV, u, "fonds_ertraege", by.FundIncome, fc...)
	}
}

// personTax is a person's figures in the chosen variant.
func (b *sheetBuilder) personTax(user uuid.UUID) (PersonTax, bool) {
	for _, pt := range b.c.Result.Chosen(b.c.Choice()).PerPerson {
		if pt.UserID == user {
			return pt, true
		}
	}
	return PersonTax{}, false
}

func samePerson(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// progress fills Forms: one entry per (Anlage, person) that has lines, with required lines that
// carry a non-zero value, plus suggestions and open findings still pending for it.
func (b *sheetBuilder) progress(openFindings map[FormKey]int) {
	for _, l := range b.sheet.Lines {
		idx := -1
		for i, f := range b.sheet.Forms {
			if f.Form == l.Form && samePerson(f.Person, l.Person) {
				idx = i
			}
		}
		// Main is one form for the household even though religion is per person.
		if l.Form == FormMain {
			for i, f := range b.sheet.Forms {
				if f.Form == FormMain {
					idx = i
				}
			}
		}
		if idx < 0 {
			sf := SheetForm{Form: l.Form, Person: l.Person}
			if l.Form == FormMain {
				sf.Person = nil
			}
			b.sheet.Forms = append(b.sheet.Forms, sf)
			idx = len(b.sheet.Forms) - 1
		}
		if !l.Required {
			continue
		}
		b.sheet.Forms[idx].Total++
		if filled(l.Value) {
			b.sheet.Forms[idx].Filled++
		}
	}
	for i, f := range b.sheet.Forms {
		pending := 0
		for _, it := range b.c.Items {
			if it.Status == ItemSuggested && it.Category.Form() == f.Form && (f.Person == nil || samePerson(f.Person, it.PersonUserID)) {
				pending++
			}
		}
		if f.Person != nil {
			pending += openFindings[FormKey{f.Form, *f.Person}]
		}
		if b.firstOfForm(i) {
			pending += openFindings[FormKey{Form: f.Form}]
		}
		b.sheet.Forms[i].Pending = pending
	}
}

// firstOfForm reports whether the i-th form entry is the first of its Anlage (findings without a
// person are counted once per Anlage, on its first entry).
func (b *sheetBuilder) firstOfForm(i int) bool {
	for j := range i {
		if b.sheet.Forms[j].Form == b.sheet.Forms[i].Form {
			return false
		}
	}
	return true
}

func filled(v string) bool {
	if v == "" {
		return false
	}
	if d, err := decimal.NewFromString(v); err == nil {
		return !d.IsZero()
	}
	return true
}

// personLabel is the display name of a sheet line's person ("" for household lines).
func personLabel(persons []Person, id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	for _, p := range persons {
		if p.UserID == *id {
			return p.DisplayName
		}
	}
	return ""
}
