package tax

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The insurance type table (spec §5.1): one row per ins_type with its Höchstbetrag pool, the item
// category and Kennzahl of its main part, and how the year amount splits. Kennzahlen are those of
// the person-A column (the B column is +100) or of the household H line, read from the 2025 forms
// (Anlage Vorsorgeaufwand, Anlage N); the 2026 forms are not out yet (forms note in the sheet).

// Höchstbetrag pools of an insurance type.
const (
	PoolBasis          = "basis"          // Basis KV/PV: always deductible in full
	PoolSonstige       = "sonstige"       // inside the 1,900/2,800 € cap (§10 Abs. 4)
	PoolAltersvorsorge = "altersvorsorge" // Rürup (§10 Abs. 3)
	PoolRiester        = "riester"        // Anlage AV, data from the provider
	PoolWK             = "wk"             // Werbungskosten (Anlage N)
	PoolNone           = "none"           // not deductible
	PoolPayroll        = "payroll"        // on the Lohnsteuerbescheinigung already
	PoolUnknown        = "unknown"        // type not known yet
)

// Insurance types (tax_insurances.ins_type).
const (
	InsUnknown         = "unknown"
	InsPKVBasis        = "kv_pkv_basis"
	InsPPV             = "pv_ppv"
	InsGKVVoluntary    = "kv_gkv_voluntary"
	InsKVZusatz        = "kv_zusatz"
	InsPflegeZusatz    = "pflege_zusatz"
	InsReiseKV         = "reise_kv"
	InsBU              = "bu"
	InsUnfall          = "unfall"
	InsHaftpflicht     = "haftpflicht"
	InsTierhalterHP    = "tierhalter_hp"
	InsHausGrundHP     = "haus_grund_hp"
	InsBerufsHP        = "berufshaftpflicht"
	InsKfz             = "kfz"
	InsRisikoLV        = "risiko_lv"
	InsKapitalLVAlt    = "kapital_lv_alt"
	InsRenteAltKapital = "rente_alt_kapitalwahl"
	InsRenteAlt        = "rente_alt"
	InsKapitalLVNeu    = "kapital_lv_neu"
	InsRuerup          = "ruerup"
	InsRiester         = "riester"
	InsBAV             = "bav"
	InsRechtsschutz    = "rechtsschutz"
	InsHausrat         = "hausrat"
	InsWohngebaeude    = "wohngebaeude"
	InsReise           = "reise"
	InsGeraete         = "geraete"
	InsGKVStatutory    = "gkv_statutory"
)

// InsuranceTypes lists every ins_type in display order (the API enum).
var InsuranceTypes = []string{InsUnknown, InsHaftpflicht, InsKfz, InsUnfall, InsBU, InsRechtsschutz, InsBerufsHP,
	InsTierhalterHP, InsHausGrundHP, InsRisikoLV, InsKVZusatz, InsPflegeZusatz, InsReiseKV, InsPKVBasis, InsPPV,
	InsGKVVoluntary, InsGKVStatutory, InsKapitalLVAlt, InsRenteAltKapital, InsRenteAlt, InsKapitalLVNeu, InsRuerup,
	InsRiester, InsBAV, InsHausrat, InsWohngebaeude, InsReise, InsGeraete}

// ValidInsuranceType reports whether t is a known ins_type.
func ValidInsuranceType(t string) bool {
	_, ok := insTypes[t]
	return ok
}

// InsType is one row of the type table.
type InsType struct {
	Pool     string
	Category Category // the main part's item category ("" = no item)
	Kz       string   // Kennzahl of the main part (A column or H line)
	// PerPerson: an A/B line of one person (Versicherungsnehmer needed); else a household H line.
	PerPerson bool
	Explain   string // explanation code for the UI
}

// Explanation codes (web i18n tax.insurances.explain.*).
const (
	ExplainBasis          = "basis"
	ExplainSonstige       = "sonstige"
	ExplainAltersvorsorge = "altersvorsorge"
	ExplainRiester        = "riester_provider"
	ExplainWK             = "werbungskosten"
	ExplainNotDeductible  = "not_deductible"
	ExplainPayroll        = "payroll"
	ExplainBAV            = "bav_payroll"
	ExplainUnknown        = "unknown_type"
	ExplainNotHolder      = "not_policyholder"
	ExplainNewLV          = "lv_after_2004"
	ExplainKfzPart        = "kfz_haftpflicht_part"
	ExplainUnfallSplit    = "unfall_split"
	ExplainRechtsschutz   = "rechtsschutz_work_part"
	ExplainPKVBasis       = "pkv_basis_part"
	ExplainLVAlt88        = "lv_alt_88"
)

var insTypes = map[string]InsType{
	InsUnknown:         {Pool: PoolUnknown, Explain: ExplainUnknown},
	InsPKVBasis:        {Pool: PoolBasis, Category: CatPKVBasis, Kz: "350", PerPerson: true, Explain: ExplainPKVBasis},
	InsPPV:             {Pool: PoolBasis, Category: CatPPVBasis, Kz: "351", PerPerson: true, Explain: ExplainPKVBasis},
	InsGKVVoluntary:    {Pool: PoolBasis, Category: CatGKVBasisSelf, Kz: "326", PerPerson: true, Explain: ExplainBasis},
	InsKVZusatz:        {Pool: PoolSonstige, Category: CatKVZusatz, Kz: "338", PerPerson: true, Explain: ExplainSonstige},
	InsPflegeZusatz:    {Pool: PoolSonstige, Category: CatPflegeZusatz, Kz: "354", PerPerson: true, Explain: ExplainSonstige},
	InsReiseKV:         {Pool: PoolSonstige, Category: CatKVZusatz, Kz: "338", PerPerson: true, Explain: ExplainSonstige},
	InsBU:              {Pool: PoolSonstige, Category: CatBU, Kz: "501", Explain: ExplainSonstige},
	InsUnfall:          {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainUnfallSplit},
	InsHaftpflicht:     {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainSonstige},
	InsTierhalterHP:    {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainSonstige},
	InsHausGrundHP:     {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainSonstige},
	InsBerufsHP:        {Pool: PoolWK, Category: CatWKOther, Kz: "380", PerPerson: true, Explain: ExplainWK},
	InsKfz:             {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainKfzPart},
	InsRisikoLV:        {Pool: PoolSonstige, Category: CatVersicherung, Kz: "502", Explain: ExplainSonstige},
	InsKapitalLVAlt:    {Pool: PoolSonstige, Category: CatKapitalLVAlt, Kz: "503", Explain: ExplainLVAlt88},
	InsRenteAltKapital: {Pool: PoolSonstige, Category: CatKapitalLVAlt, Kz: "503", Explain: ExplainLVAlt88},
	InsRenteAlt:        {Pool: PoolSonstige, Category: CatRenteAlt, Kz: "504", Explain: ExplainSonstige},
	InsKapitalLVNeu:    {Pool: PoolNone, Explain: ExplainNewLV},
	InsRuerup:          {Pool: PoolAltersvorsorge, Category: CatRuerup, Kz: "303", PerPerson: true, Explain: ExplainAltersvorsorge},
	InsRiester:         {Pool: PoolRiester, Explain: ExplainRiester},
	InsBAV:             {Pool: PoolNone, Explain: ExplainBAV},
	InsRechtsschutz:    {Pool: PoolWK, Category: CatWKOther, Kz: "380", PerPerson: true, Explain: ExplainRechtsschutz},
	InsHausrat:         {Pool: PoolNone, Explain: ExplainNotDeductible},
	InsWohngebaeude:    {Pool: PoolNone, Explain: ExplainNotDeductible},
	InsReise:           {Pool: PoolNone, Explain: ExplainNotDeductible},
	InsGeraete:         {Pool: PoolNone, Explain: ExplainNotDeductible},
	InsGKVStatutory:    {Pool: PoolPayroll, Explain: ExplainPayroll},
}

// TypeOf returns the type table row (unknown for an unknown type).
func TypeOf(t string) InsType {
	if d, ok := insTypes[t]; ok {
		return d
	}
	return insTypes[InsUnknown]
}

// Kennzahlen of parts other than the main one.
const (
	kzWKOther    = "380" // Anlage N Z.61–63 weitere Werbungskosten
	kzPKVRefund  = "352" // Anlage Vorsorgeaufwand Z.25 Beitragsrückerstattungen PKV/PPV
	kzPKVZusatz  = "354" // Z.27 Zusatzversicherungen bei privater KV
	kfzEstimated = "0.6" // the Haftpflicht share shown while the split is unknown (never an item)
)

// lvCutoff: capital life and pension policies started before 2005 keep the old Sonderausgaben
// treatment (§10 Abs. 1 Nr. 3a, §52 Abs. 18 EStG).
var lvCutoff = time.Date(2005, time.January, 1, 0, 0, 0, 0, time.UTC)

// lvAltShare is the 88 % of an old capital policy's premium that counts (§10 Abs. 1 Nr. 2 b bb a.F.).
var lvAltShare = dec("0.88")

// insPart is one item an insurance year yields: the main Vorsorge part, the Werbungskosten part
// (Unfall, Rechtsschutz, Berufshaftpflicht) or the KV refund of a Basis policy.
type insPart struct {
	Key      string // main | wk | refund
	Category Category
	Kz       string
	Amount   decimal.Decimal
}

// Missing data an insurance needs before it can be an item (R038 variants).
const (
	MissingType          = "unknown_type"
	MissingKfzSplit      = "kfz_split"
	MissingRechtsschutz  = "rechtsschutz_split"
	MissingPKVBasis      = "pkv_basis"
	MissingContractStart = "contract_start"
	MissingGKVCheck      = "gkv_voluntary"
)

// insuranceCalc is what an insurance yields in a year.
type insuranceCalc struct {
	Type    string // effective type (an old LV without a start date or after 2004 → kapital_lv_neu)
	Def     InsType
	Pool    string
	Kz      string
	Explain string
	Amount  decimal.Decimal // the year amount used (refunds already off for sonstige policies)
	Parts   []insPart
	Missing []string
	// Estimate is shown while a split is unknown (Kfz at 60 %); never an item.
	Estimate *decimal.Decimal
	Person   *uuid.UUID // Versicherungsnehmer (else the owner)
}

// Deductible sums the parts (the refund part subtracts).
func (c insuranceCalc) Deductible() decimal.Decimal {
	var sum decimal.Decimal
	for _, p := range c.Parts {
		if p.Key == partRefund {
			sum = sum.Sub(p.Amount)
			continue
		}
		sum = sum.Add(p.Amount)
	}
	return sum
}

// Part keys (origin key suffix insurance:<id>:<part>).
const (
	partMain   = "main"
	partWK     = "wk"
	partRefund = "refund"
)

// calcEnv is what an insurance's calculation needs from the snapshot.
type calcEnv struct {
	members map[uuid.UUID]bool // household members (a policy of anyone else is not deductible)
	pkv     map[uuid.UUID]bool // persons with a private Basis KV (Zusatz goes to Kz 354)
	lstbKV  map[uuid.UUID]bool // persons whose wage data carry statutory KV (LStB Nr. 25 > 0)
}

// calcInsurance splits an insurance's year into items (spec §5.1).
func calcInsurance(in Insurance, y *InsuranceYear, env calcEnv) insuranceCalc {
	typ := in.Type
	var missing []string
	if typ == InsKapitalLVAlt || typ == InsRenteAltKapital || typ == InsRenteAlt {
		switch {
		case in.ContractStart == nil:
			missing = append(missing, MissingContractStart)
			typ = InsKapitalLVNeu
		case !in.ContractStart.Before(lvCutoff):
			typ = InsKapitalLVNeu
		}
	}
	def := TypeOf(typ)
	person := in.PolicyholderUserID
	if person == nil {
		person = &in.OwnerID
	}
	c := insuranceCalc{Type: typ, Def: def, Pool: def.Pool, Kz: def.Kz, Explain: def.Explain, Person: person,
		Missing: missing}
	if typ == InsUnknown {
		c.Missing = append(c.Missing, MissingType)
	}
	if in.PolicyholderUserID != nil && env.members != nil && !env.members[*in.PolicyholderUserID] {
		c.Pool, c.Explain, c.Kz = PoolNone, ExplainNotHolder, ""
		return c
	}
	var amount, refund decimal.Decimal
	if y != nil {
		amount, refund = y.AmountEUR, y.RefundEUR
	}
	if def.Pool != PoolBasis && y != nil && y.AmountSource == "bookings" {
		amount = decimal.Max(decimal.Zero, amount.Sub(refund))
	}
	c.Amount = amount
	if typ == InsGKVStatutory && !env.lstbKV[*person] {
		// GKV double-count guard (§5.1): with KV on the LStB a Kasse debit is never an item; without
		// it the holder may be a voluntary self-payer, which R038 asks about.
		c.Missing = append(c.Missing, MissingGKVCheck)
	}
	if def.Category == "" || !amount.IsPositive() && !(def.Pool == PoolBasis && refund.IsPositive()) {
		return c
	}
	main := func(cat Category, kz string, v decimal.Decimal) {
		if v.IsPositive() {
			c.Parts = append(c.Parts, insPart{Key: partMain, Category: cat, Kz: kz, Amount: v.Round(2)})
		}
	}
	switch typ {
	case InsPKVBasis, InsPPV:
		switch {
		case y != nil && y.CertifiedBasisEUR != nil:
			main(def.Category, def.Kz, *y.CertifiedBasisEUR)
		case in.PKVBasisShare != nil:
			main(def.Category, def.Kz, amount.Mul(*in.PKVBasisShare))
		default:
			c.Missing = append(c.Missing, MissingPKVBasis)
		}
		if refund.IsPositive() {
			c.Parts = append(c.Parts, insPart{Key: partRefund, Category: CatKVRefund, Kz: kzPKVRefund, Amount: refund.Round(2)})
		}
	case InsGKVVoluntary:
		// A person with KV on the LStB (Nr. 25) has it there: a Firmenzahler's Nr. 25/26 hold the
		// whole contribution (ownKVPV sets the subsidy off), a compulsory member's his share. A
		// certificate, manual or estimated year of the policy is then the same money a second time;
		// only debits the person paid to the Kasse himself (bookings) are his own on top.
		if env.lstbKV[*person] && (y == nil || y.AmountSource != "bookings") {
			c.Explain = ExplainPayroll
			if !refund.IsPositive() {
				c.Pool = PoolPayroll
			}
		} else {
			main(def.Category, def.Kz, amount)
		}
		if refund.IsPositive() {
			c.Parts = append(c.Parts, insPart{Key: partRefund, Category: CatKVRefund, Amount: refund.Round(2)})
		}
	case InsKVZusatz:
		kz := def.Kz
		if env.pkv[*person] {
			kz = kzPKVZusatz
		}
		c.Kz = kz
		main(def.Category, kz, amount)
	case InsKfz:
		if in.KfzHaftpflichtShare == nil {
			c.Missing = append(c.Missing, MissingKfzSplit)
			est := amount.Mul(dec(kfzEstimated)).Round(2)
			c.Estimate = &est
			return c
		}
		main(def.Category, def.Kz, amount.Mul(*in.KfzHaftpflichtShare))
	case InsUnfall:
		share := half
		if in.UnfallWorkShare != nil {
			share = *in.UnfallWorkShare
		}
		work := amount.Mul(share).Round(2)
		main(def.Category, def.Kz, amount.Sub(work))
		if work.IsPositive() {
			c.Parts = append(c.Parts, insPart{Key: partWK, Category: CatWKOther, Kz: kzWKOther, Amount: work})
		}
	case InsRechtsschutz:
		if in.RechtsschutzWorkShare == nil {
			c.Missing = append(c.Missing, MissingRechtsschutz)
			return c
		}
		if v := amount.Mul(*in.RechtsschutzWorkShare).Round(2); v.IsPositive() {
			c.Parts = append(c.Parts, insPart{Key: partWK, Category: CatWKOther, Kz: kzWKOther, Amount: v})
		}
	case InsBerufsHP:
		c.Parts = append(c.Parts, insPart{Key: partWK, Category: CatWKOther, Kz: kzWKOther, Amount: amount.Round(2)})
	default:
		main(def.Category, def.Kz, amount)
	}
	return c
}

// formLines are the 2025 form lines of the Kennzahlen the register writes (display only; the
// Kennzahl is the stable key, line numbers move every year).
var formLines = map[string]string{
	"303": "Vorsorgeaufwand Z.8", "324": "Vorsorgeaufwand Z.14", "326": "Vorsorgeaufwand Z.16",
	"338": "Vorsorgeaufwand Z.22", "350": "Vorsorgeaufwand Z.23", "351": "Vorsorgeaufwand Z.24",
	"352": "Vorsorgeaufwand Z.25", "354": "Vorsorgeaufwand Z.27", "501": "Vorsorgeaufwand Z.45",
	"502": "Vorsorgeaufwand Z.46", "503": "Vorsorgeaufwand Z.47", "504": "Vorsorgeaufwand Z.48",
	"380": "Anlage N Z.61–63",
}

// formLine renders the form line of a Kennzahl for a person column (B = +100 for A/B lines).
func formLine(kz string, perPerson, personB bool) string {
	if kz == "" {
		return ""
	}
	line := formLines[kz]
	if perPerson && personB && kz != kzWKOther {
		if n, err := decimal.NewFromString(kz); err == nil {
			kz = n.Add(hundred).String()
		}
	}
	if line == "" {
		return "Kz " + kz
	}
	return line + " · Kz " + kz
}
