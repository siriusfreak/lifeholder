package tax

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	extrasport "github.com/siriusfreak/lifeholder/internal/taxextras/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Medical costs as außergewöhnliche Belastungen (roadmap #11, T15/T16, ARCHITECTURE.md §9.36):
// Krankheitskosten (§33 EStG) reduced by the zumutbare Belastung computed stepwise (BFH VI R
// 75/14) on the Gesamtbetrag der Einkünfte, the Pflege-Pauschbetrag (§33b Abs. 6) on a manual
// Pflegegrad confirmation, insurer reimbursements netted (H 33.1–33.4 EStH) and the Krankenkasse
// bonus (§10 Abs. 2b). Medical data is private per person: every detection runs in its owner's
// scope over the owner's own data and makes private findings and items; only the owner moves a
// total into the joint return (ShareMedical: one household item per person, no details).

// Item categories and the Anlage of the außergewöhnliche Belastungen.
const (
	CatKrankheit Category = "agb.krankheit" // Krankheitskosten (negative adjustments: reimbursements)
	CatPflege    Category = "agb.pflege"    // Pflege-Pauschbetrag §33b Abs. 6

	// FormAGB is the Anlage Außergewöhnliche Belastungen.
	FormAGB Form = "AgB"
)

// Rule ids of the medical track.
const (
	ruleMedicalSummary = "R090" // costs vs the zumutbare Belastung, the gap, bunching advice; line suggestions
	ruleMedicalRefund  = "R091" // insurer reimbursements → negative adjustments
	ruleMedicalShare   = "R092" // the owner's private costs are not (or no longer) in the joint return
	ruleMedicalCare    = "R093" // Pflege-Pauschbetrag
	ruleMedicalBonus   = "R094" // Krankenkasse bonus vs §10 Abs. 2b
)

// Origins of the items the track writes itself.
const (
	originMedicalTotal = "rule:" + ruleMedicalShare // household total per person (ShareMedical)
	originMedicalCare  = "rule:" + ruleMedicalCare  // the Pflege-Pauschbetrag of a care entry
)

func init() {
	Categories = append(Categories, CatKrankheit, CatPflege)
	Forms = append(Forms, FormAGB)
	for y, fs := range fieldsByYear {
		fieldsByYear[y] = slices.Concat(fs, medicalFields)
	}
}

// IsAGB reports an außergewöhnliche Belastung category.
func (c Category) IsAGB() bool { return strings.HasPrefix(string(c), "agb.") }

// medicalFields are the sheet lines of the Anlage Außergewöhnliche Belastungen (no Kennzahlen:
// the lines are typed by row, which changes every year).
var medicalFields = []field{
	{FormAGB, "krankheitskosten", "", "Krankheitskosten (Aufwendungen)", "EUR", false},
	{FormAGB, "krankheit_erstattung", "", "Erhaltene / zu erwartende Erstattungen (Versicherungsleistungen)", "EUR", false},
	{FormAGB, "zumutbare_belastung", "", "Zumutbare Belastung (berechnet das Finanzamt, §33 Abs. 3 EStG)", "EUR", false},
	{FormAGB, "pflege_pauschbetrag", "", "Pflege-Pauschbetrag (§33b Abs. 6 EStG)", "EUR", false},
}

// --- zumutbare Belastung ---

// ZumutbareBelastung is the stepwise zumutbare Belastung of §33 Abs. 3 for a couple or person
// without children (BFH VI R 75/14): each band's rate applies only to the part of the Gesamtbetrag
// der Einkünfte inside it. splitting selects the Splitting column (joint assessment).
func ZumutbareBelastung(mp MedicalParams, gde decimal.Decimal, splitting bool) decimal.Decimal {
	if !gde.IsPositive() {
		return decimal.Zero
	}
	rates := mp.RatesGrund
	if splitting {
		rates = mp.RatesSplit
	}
	b1, b2 := mp.Band1End.Value, mp.Band2End.Value
	parts := []decimal.Decimal{
		decimal.Min(gde, b1),
		decimal.Max(decimal.Zero, decimal.Min(gde, b2).Sub(b1)),
		decimal.Max(decimal.Zero, gde.Sub(b2)),
	}
	var out decimal.Decimal
	for i, part := range parts {
		out = out.Add(part.Mul(rates[i].Value))
	}
	return out.Round(2)
}

// AGBBreakdown is the außergewöhnliche Belastungen of a variant (separate: summed over persons).
type AGBBreakdown struct {
	GdE       decimal.Decimal // the Gesamtbetrag der Einkünfte the threshold used
	Costs     decimal.Decimal // Krankheitskosten net of reimbursements (never below 0)
	Zumutbar  decimal.Decimal
	Krankheit decimal.Decimal // deductible part: Costs − Zumutbar, at least 0
	Pflege    decimal.Decimal // Pflege-Pauschbetrag (no zumutbare Belastung)
	Total     decimal.Decimal // what reduces the income
	// Gap is how much more Krankheitskosten reach the threshold (0 once above).
	Gap decimal.Decimal
	n   int // persons combined (addSeparate)
}

// addSeparate combines the persons of a separate assessment. Each spouse has their own threshold;
// the threshold figures (GdE, Zumutbar, Gap) shown are those of the persons with Krankheitskosten,
// or — while nobody has any — of the person whose threshold is lowest (where costs would count
// first). Costs, deductions and the Pflege-Pauschbetrag always add up.
func (a AGBBreakdown) addSeparate(b AGBBreakdown) AGBBreakdown {
	if a.n == 0 {
		b.n = 1
		return b
	}
	out := a
	out.n++
	out.Costs, out.Krankheit = a.Costs.Add(b.Costs), a.Krankheit.Add(b.Krankheit)
	out.Pflege, out.Total = a.Pflege.Add(b.Pflege), a.Total.Add(b.Total)
	aCosts, bCosts := a.Costs.IsPositive(), b.Costs.IsPositive()
	switch {
	case aCosts && bCosts:
		out.GdE, out.Zumutbar, out.Gap = a.GdE.Add(b.GdE), a.Zumutbar.Add(b.Zumutbar), a.Gap.Add(b.Gap)
	case bCosts || (!aCosts && b.Zumutbar.LessThan(a.Zumutbar)):
		out.GdE, out.Zumutbar, out.Gap = b.GdE, b.Zumutbar, b.Gap
	}
	return out
}

func agbOf(mp MedicalParams, costs, pflege, gde decimal.Decimal, splitting bool) AGBBreakdown {
	costs = decimal.Max(decimal.Zero, costs)
	zb := ZumutbareBelastung(mp, gde, splitting)
	ded := decimal.Max(decimal.Zero, costs.Sub(zb))
	return AGBBreakdown{GdE: gde, Costs: costs, Zumutbar: zb, Krankheit: ded, Pflege: pflege,
		Total: ded.Add(pflege), Gap: decimal.Max(decimal.Zero, zb.Sub(costs))}
}

// agbJoint is the joint assessment's außergewöhnliche Belastungen: all costs against the couple's
// Gesamtbetrag der Einkünfte with the Splitting rates.
func agbJoint(year int, in Input, gde decimal.Decimal) AGBBreakdown {
	mp, ok := MedicalParamsFor(year)
	if !ok {
		return AGBBreakdown{}
	}
	costs, pflege := in.Krankheit, decimal.Zero
	for _, pi := range in.Persons {
		costs, pflege = costs.Add(pi.Krankheit), pflege.Add(pi.Pflege)
	}
	return agbOf(mp, costs, pflege, gde, in.couple())
}

// agbSeparate is person i's außergewöhnliche Belastungen under Einzelveranlagung: their own costs
// plus share of the person-less ones (§26a Abs. 2), against their own Gesamtbetrag der Einkünfte
// with the Grundtarif rates.
func agbSeparate(year int, in Input, i int, gde, share decimal.Decimal) AGBBreakdown {
	mp, ok := MedicalParamsFor(year)
	if !ok {
		return AGBBreakdown{}
	}
	return agbOf(mp, separateCosts(in, share)[i], in.Persons[i].Pflege, gde, false)
}

// separateCosts are each person's Krankheitskosten under Einzelveranlagung: their own plus their
// share of the person-less ones. A person whose reimbursements exceed their costs (a credit booked
// to the payer of the other spouse's treatment) passes the excess to the other: a reimbursement
// always nets against the costs it repaid (H 33.1–33.4 EStH), it is never lost below zero.
func separateCosts(in Input, share decimal.Decimal) []decimal.Decimal {
	out := make([]decimal.Decimal, len(in.Persons))
	var carry decimal.Decimal
	for i, pi := range in.Persons {
		out[i] = pi.Krankheit.Add(in.Krankheit.Mul(share))
		if out[i].IsNegative() {
			carry, out[i] = carry.Add(out[i].Neg()), decimal.Zero
		}
	}
	for i := range out {
		take := decimal.Min(carry, out[i])
		out[i], carry = out[i].Sub(take), carry.Sub(take)
	}
	return out
}

// --- the snapshot's medical facts and items ---

// MedicalFacts is what the medical track reads beyond the purchase register: the caller's care
// entries, insurer credits on the caller's own accounts and the caller's Krankenkasse bonus
// payouts. Always the caller's own (private by construction).
type MedicalFacts struct {
	Care    []CareEntry
	Credits []Outflow // credits of the year (and their window) on the caller's own accounts
	Bonus   []BonusPayout
	// Loaded reports that the sources answered (refund and bonus findings only then).
	CreditsLoaded bool
	BonusLoaded   bool
}

// BonusPayout is one Krankenkasse bonus programme payout (health/port.BonusPayout).
type BonusPayout struct {
	ProgrammeYear  int
	Amount         decimal.Decimal
	PaidOn         time.Time
	TransactionIDs []uuid.UUID
	Manual         bool
}

// CareEntry is a confirmed Pflege-Pauschbetrag claim (tax_medical_care row, always private;
// taxextras/port).
type CareEntry extrasport.CareEntry

// PflegePauschbetrag is the entry's share of the Pauschbetrag of year (zero for PG 1 or unknown
// parameters). The highest grade of the year counts (§33b Abs. 6 S. 5); the entry stores it.
func (e CareEntry) PflegePauschbetrag(year int) decimal.Decimal {
	xp, ok := ExtraParamsFor(year)
	if !ok {
		return decimal.Zero
	}
	var full decimal.Decimal
	switch {
	case e.Helpless || e.Pflegegrad >= 4:
		full = xp.PflegePG4_5.Value
	case e.Pflegegrad == 3:
		full = xp.PflegePG3.Value
	case e.Pflegegrad == 2:
		full = xp.PflegePG2.Value
	default:
		return decimal.Zero
	}
	n := max(e.Carers, 1)
	return full.Div(decimal.NewFromInt(int64(n))).Round(2)
}

// addMedicalItem adds an agb item to the calculation input; it reports whether c was one.
func addMedicalItem(in *Input, index map[uuid.UUID]int, c Category, person *uuid.UUID, amount decimal.Decimal) bool {
	if !c.IsAGB() {
		return false
	}
	var pi *PersonInput
	if person != nil {
		if i, ok := index[*person]; ok {
			pi = &in.Persons[i]
		}
	}
	switch {
	case c == CatKrankheit && pi != nil:
		pi.Krankheit = pi.Krankheit.Add(amount)
	case c == CatKrankheit:
		in.Krankheit = in.Krankheit.Add(amount)
	case c == CatPflege && pi != nil:
		pi.Pflege = pi.Pflege.Add(amount)
	}
	return true
}

// medicalTotalKey is the origin key of the owner's household total for a person.
func medicalTotalKey(owner, person uuid.UUID) string {
	return "medical_total:" + owner.String() + ":" + person.String()
}

// isMedicalTotal reports the household total item the owner moved into the joint return.
func isMedicalTotal(it Item) bool {
	return it.Origin == originMedicalTotal && it.Category == CatKrankheit && strings.HasPrefix(it.OriginKey, "medical_total:")
}

// medicalNoProof reports the track's own items whose proof is not an evidence link: a shared total
// (its proof is the owner's private items, never linked from a household row) and a Pflege-
// Pauschbetrag (a lump sum on the person's confirmation; the Bescheid is linked when given).
func medicalNoProof(it Item) bool {
	return isMedicalTotal(it) || it.Origin == originMedicalCare
}

// medicalSuperseded are the viewer's own private Krankheitskosten items a household total of the
// viewer stands for: the total counts, they do not (else the owner's view would count twice). Once
// the viewer shares any total, all of the viewer's private Krankheitskosten items give way: the
// totals are netted sums (a reimbursement on one person comes off another's), so the persons
// without a total count by their netted sum (medicalUnshared), not by their items, else a
// reimbursement already inside a shared total would come off a second time.
func (s Snapshot) medicalSuperseded() map[uuid.UUID]bool {
	totals := map[string]bool{}
	sharing := map[uuid.UUID]bool{}
	for _, it := range s.Items {
		if isMedicalTotal(it) && it.Visibility == scope.Household && it.Status != ItemRejected && it.PersonUserID != nil {
			totals[it.OwnerID.String()+"|"+it.PersonUserID.String()] = true
			sharing[it.OwnerID] = true
		}
	}
	out := map[uuid.UUID]bool{}
	if len(totals) == 0 {
		return out
	}
	for _, it := range s.Items {
		if it.Category != CatKrankheit || it.Visibility != scope.Private || isMedicalTotal(it) || it.PersonUserID == nil {
			continue
		}
		if totals[it.OwnerID.String()+"|"+it.PersonUserID.String()] || (it.OwnerID == s.Viewer && sharing[it.OwnerID]) {
			out[it.ID] = true
		}
	}
	return out
}

// medicalUnshared are the viewer's netted private Krankheitskosten (medicalPrivateSums) of the
// persons without a household total, once the viewer shares a total for another person: they
// stand in for the private items medicalSuperseded then leaves out. Empty when nothing is shared.
func (s Snapshot) medicalUnshared() map[uuid.UUID]decimal.Decimal {
	shared := map[uuid.UUID]bool{}
	for _, it := range s.Items {
		if isMedicalTotal(it) && it.Visibility == scope.Household && it.Status != ItemRejected && it.PersonUserID != nil &&
			it.OwnerID == s.Viewer {
			shared[*it.PersonUserID] = true
		}
	}
	out := map[uuid.UUID]decimal.Decimal{}
	if len(shared) == 0 {
		return out
	}
	for p, v := range s.medicalPrivateSums() {
		if !shared[p] && v.IsPositive() {
			out[p] = v
		}
	}
	return out
}

// medicalPrivateSums are the viewer's own confirmed private Krankheitskosten per person: what a
// household total stands for (reimbursements included, never below zero).
func (s Snapshot) medicalPrivateSums() map[uuid.UUID]decimal.Decimal {
	out := map[uuid.UUID]decimal.Decimal{}
	for _, it := range s.Items {
		if it.Category != CatKrankheit || it.Visibility != scope.Private || it.Status != ItemConfirmed ||
			it.OwnerID != s.Viewer || it.PersonUserID == nil || isMedicalTotal(it) {
			continue
		}
		out[*it.PersonUserID] = out[*it.PersonUserID].Add(it.Deductible())
	}
	// A reimbursement booked to another person than the costs (a hand-entered item) still nets:
	// what a person's sum falls below zero comes off the others' (H 33.1–33.4 EStH), in a stable
	// order, so the shared totals never claim more than the owner's net costs.
	keys := make([]uuid.UUID, 0, len(out))
	var carry decimal.Decimal
	for k, v := range out {
		keys = append(keys, k)
		if v.IsNegative() {
			carry, out[k] = carry.Add(v.Neg()), decimal.Zero
		}
	}
	slices.SortFunc(keys, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	for _, k := range keys {
		if !carry.IsPositive() {
			break
		}
		take := decimal.Min(carry, out[k])
		out[k], carry = out[k].Sub(take), carry.Sub(take)
	}
	return out
}

// --- register lines ---

// medicalLines are the viewer's own Krankheitskosten lines of the register that are not rejected.
// Lines of the spouse never count here, even on a joint account (their medical data is theirs).
func (c *RuleContext) medicalLines() []RegLine {
	var out []RegLine
	for _, rl := range c.lines {
		if rl.L.Class.Category != LineKrankheit || rejectLike(rl.L.Decision) || rl.P.OwnerID != c.Viewer {
			continue
		}
		out = append(out, rl)
	}
	return out
}

// medicalCostsIn sums the viewer's accepted Krankheitskosten lines paid in year (the purchase's
// own refunds already off), for the bunching advice over the neighbouring years. Pending lines
// are not established costs (OTC medicine without a prescription, §64 EStDV) and do not count.
func (c *RuleContext) medicalCostsIn(year int) decimal.Decimal {
	var sum decimal.Decimal
	for _, rl := range c.medicalLines() {
		if rl.C.TaxYear != year || !rl.C.KnownAmount || excludedStatus(*rl.P) || rl.L.Decision != DecisionAccepted {
			continue
		}
		sum = sum.Add(rl.C.Base)
	}
	return sum
}

// --- insurer reimbursements ---

// healthOnlyRe names payers that are health insurers or Beihilfe offices and nothing else: their
// reimbursement credits need no further health context.
var healthOnlyRe = regexp.MustCompile(`(?i)\b(aok|techniker krankenkasse|barmer|dak(-gesundheit| gesundheit)?|bkk[a-z0-9 -]*|ikk[a-z0-9 -]*|hkk|kkh|` +
	`knappschaft|krankenkasse|krankenversicherung|kranken-versicherung|ottonova|central kranken|axa kranken|gothaer kranken|` +
	`inter kranken|allianz private kranken|beihilfe|beihilfestelle|landesamt f(ü|ue)r besoldung|bundesverwaltungsamt)\b`)

// multiLineInsurerRe names insurers (or abbreviations) that also sell car, home, liability or legal
// cover, or share a short token with retailers (TK Maxx, DKV Mobility): a credit of theirs is a
// medical reimbursement only with a health context in its texts.
var multiLineInsurerRe = regexp.MustCompile(`(?i)\b(tk|dkv|debeka|signal iduna|huk[- ]?coburg|continentale|barmenia|hallesche|` +
	`universa|lkh|muenchener verein|münchener verein|allianz|gothaer|axa|inter|ergo|r\+v|provinzial|vgh|wgv|sdk|nürnberger|nuernberger)\b`)

// healthContextRe is the health context a multi-line insurer's credit needs.
var healthContextRe = regexp.MustCompile(`(?i)(kranken|leistungsabrechnung|leistungsmitteilung|arztrechnung|(ae|ä)rztlich|zahnarzt|` +
	`zahnersatz|heilbehandlung|heilmittel|hilfsmittel|krankheitskosten|rezept|medikament|arznei|klinik|krankenhaus|beihilfe)`)

// nonMedicalRe are credits of an insurer that reimburse no Krankheitskosten: other lines of cover
// (Kfz, Hausrat, Haftpflicht, Rechtsschutz, Wohngebäude, Unfall, Leben, Tier), claims settlements
// (Schaden) and retail returns or toll refunds (TK Maxx, DKV Mobility).
var nonMedicalRe = regexp.MustCompile(`(?i)(kfz|kasko|fahrzeug|schaden|hausrat|haftpflicht|rechtsschutz|wohngeb|geb(ae|ä)ude|` +
	`unfall|lebensvers|rentenvers|\btier|retoure|r(ue|ü)cksendung|mobility|\bmaut|\btoll\b|maxx)`)

// refundWordsRe are the purpose words of a reimbursement of medical costs.
var refundWordsRe = regexp.MustCompile(`(?i)(erstattung|leistungsabrechnung|kostenerstattung|rechnungserstattung|` +
	`leistungsmitteilung|erstattungsbetrag|zuzahlungsbefreiung|belastungsgrenze|beihilfe|arztrechnung|rezept|heilmittel|hilfsmittel)`)

// notMedicalRefundRe are insurer credits that are no reimbursement of costs: income replacement
// (Krankengeld, Mutterschaftsgeld), contribution refunds (Vorsorgeaufwand, §10 Abs. 2a) and bonus
// payouts (R094 through the health module).
var notMedicalRefundRe = regexp.MustCompile(`(?i)(krankengeld|kinderkrankengeld|mutterschaftsgeld|verletztengeld|` +
	`(ue|ü)bergangsgeld|beitragsr(ue|ü)ck|beitragserstattung|beitrags-?erstattung|bre\b|pr(ae|ä)mienzahlung|bonus|` +
	`guthaben|wahltarif|selbstbehalt)`)

// isMedicalReimbursement reports a credit that a health insurer or Beihilfe office paid to
// reimburse Krankheitskosten (H 33.1–33.4 EStH «Ersatz von dritter Seite»). A multi-line insurer
// needs a health context; other lines of cover, claims, retail returns (the insurance register's
// negatives) and contribution refunds, Krankengeld or bonus payouts never are one. The insurance
// register leaves these credits out (they are no Beitragsrückerstattung, §10 Abs. 4b).
func isMedicalReimbursement(o Outflow) bool {
	if !o.Amount.IsPositive() || o.IsTransfer {
		return false
	}
	who := strings.TrimSpace(o.MerchantName + " " + o.Name)
	all := who + " " + o.Purpose
	if isInsurerNegative(o.MerchantName, o.Name) || nonMedicalRe.MatchString(all) {
		return false
	}
	switch {
	case healthOnlyRe.MatchString(who) || healthOnlyRe.MatchString(o.Purpose):
	case (multiLineInsurerRe.MatchString(who) || multiLineInsurerRe.MatchString(o.Purpose)) && healthContextRe.MatchString(all):
	default:
		return false
	}
	text := o.Purpose + " " + o.Name
	return !notMedicalRefundRe.MatchString(text) && refundWordsRe.MatchString(text)
}

// medicalRefund is an insurer credit that reimburses Krankheitskosten.
type medicalRefund struct {
	TxID   uuid.UUID
	On     time.Time
	Amount decimal.Decimal
	Payer  string
}

// medicalRefunds picks the credits of the viewer's own bookings booked in year that a health
// insurer or Beihilfe office paid as a reimbursement (H 33.1–33.4 EStH). Reimbursements of a later
// year belong to the costs' year in law; the app keeps the booking year (the owner moves one by
// hand when it matters) so a credit is never counted in two years. A credit already netted
// elsewhere is skipped (skip: a refund member of a register purchase, a booking on an insurance
// policy), and so is a finance story's refund (StoryOf): it nets against its purchase there.
func medicalRefunds(credits []Outflow, viewer uuid.UUID, year int, skip map[uuid.UUID]bool) []medicalRefund {
	var out []medicalRefund
	for _, o := range credits {
		if o.OwnerID != viewer || o.BookingDate.Year() != year || (o.Currency != "" && o.Currency != "EUR") ||
			o.StoryOf != uuid.Nil || skip[o.ID] || !isMedicalReimbursement(o) {
			continue
		}
		payer := o.MerchantName
		if payer == "" {
			payer = o.Name
		}
		out = append(out, medicalRefund{TxID: o.ID, On: o.BookingDate, Amount: o.Amount, Payer: truncate(payer, 80)})
	}
	slices.SortFunc(out, func(a, b medicalRefund) int {
		if c := a.On.Compare(b.On); c != 0 {
			return c
		}
		return strings.Compare(a.TxID.String(), b.TxID.String())
	})
	return out
}

// medicalRefunds are the year's reimbursements of the viewer not netted elsewhere: a credit that
// is a member of a register purchase (its refund already lowers the line's Base) or a booking on
// an insurance policy (counted there) is not suggested again.
func (c *RuleContext) medicalRefunds() []medicalRefund {
	skip := map[uuid.UUID]bool{}
	for _, p := range c.Facts.Purchases {
		for _, m := range p.Members {
			if m.SubjectKind == memberTransaction {
				skip[m.SubjectID] = true
			}
		}
	}
	for _, iv := range c.Facts.Insurances {
		for _, b := range iv.Bookings {
			if b.SubjectKind == memberTransaction && !b.EvidenceOnly {
				skip[b.SubjectID] = true
			}
		}
	}
	return medicalRefunds(c.Facts.Medical.Credits, c.Viewer, c.Year.Year, skip)
}

// --- Pflegegrad documents ---

var pflegeDocRe = regexp.MustCompile(`(?i)(pflegegrad|pflegekasse|pflegebescheid|pflegebed(ue|ü)rftig|pflegegutachten|medizinischer dienst)`)

// pflegeDocuments are the viewer's own documents that look like a Pflegegrad decision.
func pflegeDocuments(docs []TaxDocument, viewer uuid.UUID) []TaxDocument {
	var out []TaxDocument
	for _, d := range docs {
		if d.UserID == viewer && pflegeDocRe.MatchString(d.Title+" "+d.DocType) {
			out = append(out, d)
		}
	}
	return out
}

// --- the medical overview of a year (the «Медицина» view) ---

// MedicalRefundView is a detected reimbursement with its item.
type MedicalRefundView struct {
	TxID   uuid.UUID
	On     time.Time
	Amount decimal.Decimal
	Payer  string
	ItemID *uuid.UUID
	Status ItemStatus
	// Evidence is the booking, resolved for the API (title, link).
	Evidence []EvidenceLink
}

// MedicalPerson is one person's private sum and whether it is in the joint return.
type MedicalPerson struct {
	UserID    uuid.UUID
	Name      string
	Private   decimal.Decimal // the viewer's confirmed private Krankheitskosten for this person
	Shared    *decimal.Decimal
	SharedID  *uuid.UUID
	Stale     bool // the shared total differs from the private sum
	Household decimal.Decimal
}

// MedicalOverview is the medical view of a year in the caller's scope.
type MedicalOverview struct {
	Year     int
	Joint    bool
	AGB      AGBBreakdown // of the chosen variant
	Pending  decimal.Decimal
	Saving   decimal.Decimal // tax saved by the agB in the chosen variant
	Persons  []MedicalPerson
	Lines    []PurchaseLineView // the caller's own Krankheitskosten lines of the year with their items
	Refunds  []MedicalRefundView
	Care     []CareEntry
	CareDocs []TaxDocument
	// CareEvidence are CareDocs as resolved evidence (the service fills it).
	CareEvidence []EvidenceLink
	Bonus        []BonusPayout
	Params       MedicalParams
}

// BuildMedicalOverview computes the view from a rule context.
func BuildMedicalOverview(c *RuleContext) MedicalOverview {
	mp, _ := MedicalParamsFor(c.Year.Year)
	v := c.Result.Chosen(c.Choice())
	ov := MedicalOverview{Year: c.Year.Year, Joint: v.Kind == AssessJoint, AGB: v.AGB, Params: mp,
		Care: c.Facts.Medical.Care, Bonus: c.Facts.Medical.Bonus,
		CareDocs: pflegeDocuments(c.Facts.Documents, c.Viewer)}
	if v.AGB.Total.IsPositive() {
		ov.Saving = c.Worth(func(in *Input) { clearAGB(in) })
	}
	byLine := map[uuid.UUID]Item{}
	byKey := map[string]Item{}
	for _, it := range c.Items {
		if it.Category != CatKrankheit {
			continue
		}
		if it.PurchaseLineID != nil {
			if prev, ok := byLine[*it.PurchaseLineID]; !ok || prev.Status == ItemRejected {
				byLine[*it.PurchaseLineID] = it
			}
		}
		if it.OriginKey != "" {
			byKey[it.Origin+"|"+it.OriginKey] = it
		}
	}
	for _, rl := range c.medicalLines() {
		if rl.C.TaxYear != c.Year.Year {
			continue
		}
		v := PurchaseLineView{Purchase: *rl.P, Line: rl.L, Calc: rl.C}
		if it, ok := byLine[rl.L.ID]; ok {
			v.Item = &it
		}
		if (v.Item == nil || v.Item.Status == ItemSuggested) && rl.C.KnownAmount && !excludedStatus(*rl.P) {
			ov.Pending = ov.Pending.Add(rl.C.Base)
		}
		ov.Lines = append(ov.Lines, v)
	}
	for _, r := range c.medicalRefunds() {
		rv := MedicalRefundView{TxID: r.TxID, On: r.On, Amount: r.Amount, Payer: r.Payer,
			Evidence: []EvidenceLink{{OwnerID: c.Viewer, Kind: "transaction", ToID: r.TxID, Role: roleRefund}}}
		if it, ok := byKey["rule:"+ruleMedicalRefund+"|"+refundKey(r.TxID)]; ok {
			rv.ItemID, rv.Status = uid(it.ID), it.Status
		}
		ov.Refunds = append(ov.Refunds, rv)
	}
	sums := c.medicalPrivateSums()
	for _, p := range c.Persons {
		mp := MedicalPerson{UserID: p.UserID, Name: p.DisplayName, Private: sums[p.UserID]}
		for _, it := range c.Items {
			if it.Category != CatKrankheit || it.Status != ItemConfirmed || it.PersonUserID == nil || *it.PersonUserID != p.UserID {
				continue
			}
			switch {
			case isMedicalTotal(it) && it.OwnerID == c.Viewer && it.Visibility == scope.Household:
				mp.Shared, mp.SharedID = ptr(it.Amount), uid(it.ID)
				mp.Stale = !it.Amount.Equal(mp.Private)
			case it.Visibility == scope.Household:
				mp.Household = mp.Household.Add(it.Deductible())
			}
		}
		ov.Persons = append(ov.Persons, mp)
	}
	return ov
}

// clearAGB removes every außergewöhnliche Belastung from an input.
func clearAGB(in *Input) {
	in.Krankheit = decimal.Zero
	for i := range in.Persons {
		in.Persons[i].Krankheit, in.Persons[i].Pflege = decimal.Zero, decimal.Zero
	}
}

// refundKey is the origin key of a reimbursement's adjustment item.
func refundKey(tx uuid.UUID) string { return "refund:" + tx.String() }

// careKey is the origin key of a care entry's Pauschbetrag item.
func careKey(id uuid.UUID) string { return "care:" + id.String() }

// pgLabel is the care grade as text ("H" for Merkzeichen H).
func (e CareEntry) pgLabel() string {
	if e.Helpless {
		return "H"
	}
	return strconv.Itoa(e.Pflegegrad)
}
