package tax

import (
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules of the medical track (R090–R094, ARCHITECTURE.md §9.36). Every finding here is private:
// it is built from the viewer's own medical data (register lines of their mail, documents and
// bookings, their insurer credits, their care entries and bonus payouts), so the spouse never sees,
// counts or infers it. The spouse sees only the totals the owner moved into the joint return.

func medicalRules() []Rule {
	return []Rule{
		{ruleMedicalSummary, ruleMedicalCosts},
		{ruleMedicalRefund, ruleMedicalRefunds},
		{ruleMedicalShare, ruleMedicalShareCheck},
		{ruleMedicalCare, ruleMedicalCareCheck},
		{ruleMedicalBonus, ruleMedicalBonusCheck},
	}
}

// medicalRuleVariants lists every variant the rules above produce (TestTextsComplete).
var medicalRuleVariants = map[string][]string{
	ruleMedicalSummary: {"below", "above", "above_if_accepted", "bunch"},
	ruleMedicalRefund:  {""},
	ruleMedicalShare:   {"not_shared", "stale"},
	ruleMedicalCare:    {"confirmed", "pg1", "candidate"},
	ruleMedicalBonus:   {"within", "excess"},
}

func init() {
	// R090 keeps its line suggestions in step with the register and prunes those whose line is gone.
	registerOrigins = append(registerOrigins, "rule:"+ruleMedicalSummary)
}

// medicalCites are the legal sources of the threshold.
func medicalCites(mp MedicalParams, joint bool) []Citation {
	rates := mp.RatesGrund
	if joint {
		rates = mp.RatesSplit
	}
	return []Citation{lawCite(srcEStG33), lawCite(srcBFHVIR7514), paramCite("Stufe 1 bis", mp.Band1End),
		paramCite("Stufe 2 bis", mp.Band2End), paramCite("Satz Stufe 1", rates[0]), paramCite("Satz Stufe 2", rates[1]),
		paramCite("Satz Stufe 3", rates[2]), lawCite(srcEStG2Abs5b), lawCite(srcEStG26aAbs2), lawCite(srcEStDV64)}
}

func ratesLabel(mp MedicalParams, joint bool) string {
	rates := mp.RatesGrund
	if joint {
		rates = mp.RatesSplit
	}
	parts := make([]string, 3)
	for i, r := range rates {
		parts[i] = r.Value.Mul(hundred).Round(0).String()
	}
	return strings.Join(parts, "/")
}

// --- R090: Krankheitskosten against the zumutbare Belastung (T15) ---

// ruleMedicalCosts sums the viewer's Krankheitskosten (confirmed items, and the register lines
// still pending, which it suggests as private items), compares them with the stepwise zumutbare
// Belastung on the Gesamtbetrag der Einkünfte of the chosen assessment and tells the gap to the
// threshold, the tax saved above it, and — in a year still open for planning — how bunching
// expensive treatment into one year would have paid.
func ruleMedicalCosts(c *RuleContext) []Draft {
	mp, ok := MedicalParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	var suggest []ItemDraft
	var pending decimal.Decimal
	var evidence []Citation
	for _, rl := range c.medicalLines() {
		if rl.C.TaxYear != c.Year.Year {
			continue
		}
		if len(evidence) < 12 {
			evidence = append(evidence, purchaseCite(rl.P)...)
		}
		if !c.pendingLine(rl, false) {
			continue
		}
		d := regLineDraft(rl)
		d.Private = true // medical: never a household suggestion
		suggest = append(suggest, d)
		pending = pending.Add(d.Amount)
	}
	v := c.Result.Chosen(c.Choice())
	agb := v.AGB
	if !agb.Costs.IsPositive() && !pending.IsPositive() {
		return nil
	}
	joint := v.Kind == AssessJoint
	cites := append(medicalCites(mp, joint), evidence...)
	params := map[string]string{"costs_eur": money(agb.Costs), "pending_eur": money(pending),
		"zumutbar_eur": money(agb.Zumutbar), "gde_eur": money(agb.GdE), "deductible_eur": money(agb.Krankheit),
		"rates": ratesLabel(mp, joint), "year": strconv.Itoa(c.Year.Year)}
	d := Draft{Key: "summary", Severity: SevInfo, Form: FormAGB, Private: true, Params: params, Cites: cites,
		Suggest: suggest}
	withPending := agb.Costs.Add(pending)
	gap := decimal.Max(decimal.Zero, agb.Zumutbar.Sub(withPending))
	params["gap_eur"] = money(gap)
	switch {
	case agb.Krankheit.IsPositive():
		d.Variant, d.Severity = "above", SevHint
		d.Effect = positive(c.Worth(func(in *Input) {
			in.Krankheit = decimal.Zero
			for i := range in.Persons {
				in.Persons[i].Krankheit = decimal.Zero
			}
		}))
	case withPending.GreaterThan(agb.Zumutbar):
		d.Variant, d.Severity = "above_if_accepted", SevHint
		d.Effect = positive(c.Saving(func(in *Input) { in.Krankheit = in.Krankheit.Add(pending) }))
	default:
		d.Variant = "below"
	}
	out := []Draft{d}
	if b, ok := c.medicalBunch(mp, withPending, gap); ok {
		out = append(out, b)
	}
	return out
}

// medicalBunch is the planning advice of a year that is still running (or next year): below the
// threshold now, while last year's Krankheitskosten together with this year's would have crossed
// it — expensive treatment paid in one year counts, spread over two it is lost under the
// threshold twice. The effect is what this year would save with last year's costs in it.
func (c *RuleContext) medicalBunch(mp MedicalParams, withPending, gap decimal.Decimal) (Draft, bool) {
	if c.Year.Year < c.Today.Year() || !gap.IsPositive() {
		return Draft{}, false
	}
	prev := c.medicalCostsIn(c.Year.Year - 1)
	v := c.Result.Chosen(c.Choice())
	// Only what last year lost under its threshold is gained by bunching: above it, last year
	// deducted the excess already. Last year's threshold is estimated by this year's (same
	// household, similar income): moving the costs gains min(prev, Z) + this year's − Z.
	unused := decimal.Min(prev, v.AGB.Zumutbar)
	if !unused.IsPositive() || withPending.Add(unused).LessThanOrEqual(v.AGB.Zumutbar) {
		return Draft{}, false
	}
	saving := c.Saving(func(in *Input) { in.Krankheit = in.Krankheit.Add(withPending.Sub(v.AGB.Costs)).Add(unused) })
	if !saving.IsPositive() {
		return Draft{}, false
	}
	return Draft{Key: "bunch", Variant: "bunch", Severity: SevHint, Form: FormAGB, Private: true, Effect: &saving,
		Params: map[string]string{"gap_eur": money(gap), "prev_eur": money(prev), "prev_year": strconv.Itoa(c.Year.Year - 1),
			"year": strconv.Itoa(c.Year.Year), "zumutbar_eur": money(v.AGB.Zumutbar)},
		Cites: medicalCites(mp, v.Kind == AssessJoint)}, true
}

// --- R091: reimbursements by the health insurer or Beihilfe ---

// ruleMedicalRefunds suggests a negative Krankheitskosten adjustment for every insurer credit of
// the year that reimburses costs (H 33.1–33.4 EStH), when the viewer has Krankheitskosten at all.
// The finding lists the undecided ones with what they change.
func ruleMedicalRefunds(c *RuleContext) []Draft {
	if !c.Facts.Medical.CreditsLoaded {
		return nil
	}
	refunds := c.medicalRefunds()
	if len(refunds) == 0 || !c.hasMedicalCosts() {
		return nil
	}
	var open []ItemDraft
	var sum decimal.Decimal
	var cites []Citation
	for _, r := range refunds {
		key := refundKey(r.TxID)
		if st, ok := c.originOf("rule:"+ruleMedicalRefund, key); ok && st != ItemSuggested {
			continue // decided: confirmed counts, rejected was no reimbursement
		}
		open = append(open, ItemDraft{Person: uid(c.Viewer), Category: CatKrankheit,
			Description: truncate("Erstattung: "+r.Payer+" "+date(r.On), 300), Amount: r.Amount.Neg(),
			PaidOn: ptr(r.On), OriginKey: key, Private: true, Adjustment: true,
			DedupeKey: "transaction:" + r.TxID.String(),
			Evidence:  []EvidenceRef{{Kind: "transaction", ID: r.TxID, Role: roleRefund}}})
		sum = sum.Add(r.Amount)
		cites = append(cites, evidenceCite("transaction", r.TxID, r.Payer))
	}
	if len(open) == 0 {
		return nil
	}
	d := Draft{Key: "refunds", Severity: SevWarn, Form: FormAGB, Person: uid(c.Viewer), Private: true, Suggest: open,
		Params: map[string]string{"n": strconv.Itoa(len(open)), "amount_eur": money(sum)},
		Cites:  append([]Citation{lawCite(srcEStHErsatz)}, cites...)}
	d.Effect = positive(c.Saving(func(in *Input) { in.Krankheit = in.Krankheit.Sub(sum) }).Neg())
	return []Draft{d}
}

// hasMedicalCosts reports Krankheitskosten of the viewer in the year: a register line or an item.
func (c *RuleContext) hasMedicalCosts() bool {
	for _, rl := range c.medicalLines() {
		if rl.C.TaxYear == c.Year.Year {
			return true
		}
	}
	return slices.ContainsFunc(c.Items, func(it Item) bool {
		return it.Category == CatKrankheit && it.Status != ItemRejected && it.Amount.IsPositive()
	})
}

// originOf is the status of the snapshot's item with an origin and key.
func (c *RuleContext) originOf(origin, key string) (ItemStatus, bool) {
	for _, it := range c.Items {
		if it.Origin == origin && it.OriginKey == key {
			return it.Status, true
		}
	}
	return "", false
}

// --- R092: the owner's private Krankheitskosten and the joint return ---

// ruleMedicalShareCheck asks the owner to move a person's confirmed private Krankheitskosten into
// the joint return as one total (ShareMedical), or to update a total that no longer matches.
// Without it the spouse's view of the return misses them.
func ruleMedicalShareCheck(c *RuleContext) []Draft {
	if !c.couple() {
		return nil
	}
	sums := c.medicalPrivateSums()
	var out []Draft
	for _, p := range c.Persons {
		priv := sums[p.UserID]
		var shared *Item
		for i, it := range c.Items {
			if isMedicalTotal(it) && it.OwnerID == c.Viewer && it.Visibility == scope.Household && it.PersonUserID != nil &&
				*it.PersonUserID == p.UserID && it.Status != ItemRejected {
				shared = &c.Items[i]
			}
		}
		params := map[string]string{"person": p.DisplayName, "amount_eur": money(priv)}
		cites := []Citation{lawCite(srcEStG33), lawCite(srcEStG26aAbs2)}
		switch {
		case shared == nil && priv.IsPositive():
			out = append(out, Draft{Key: p.UserID.String(), Variant: "not_shared", Severity: SevHint, Form: FormAGB,
				Person: uid(p.UserID), Private: true, Params: params, Cites: cites})
		case shared != nil && !shared.Amount.Equal(priv):
			params["shared_eur"] = money(shared.Amount)
			out = append(out, Draft{Key: p.UserID.String(), Variant: "stale", Severity: SevWarn, Form: FormAGB,
				Person: uid(p.UserID), Private: true, Params: params,
				Cites: append(cites, evidenceCite(SubjectItem, shared.ID, shared.Description))})
		}
	}
	return out
}

// --- R093: Pflege-Pauschbetrag (T16) ---

// ruleMedicalCareCheck reports the viewer's confirmed care entries with their Pauschbetrag (its
// item is written by the care use cases), a Pflegegrad 1 entry (no Pauschbetrag since 2021) and a
// Pflegegrad decision among the viewer's documents without any entry.
func ruleMedicalCareCheck(c *RuleContext) []Draft {
	xp, ok := ExtraParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	cites := []Citation{lawCite(srcEStG33b6), paramCite("Pflege-Pauschbetrag PG 2", xp.PflegePG2),
		paramCite("Pflege-Pauschbetrag PG 3", xp.PflegePG3), paramCite("Pflege-Pauschbetrag PG 4/5", xp.PflegePG4_5)}
	var out []Draft
	usedDocs := map[uuid.UUID]bool{}
	for _, e := range c.Facts.Medical.Care {
		if e.OwnerID != c.Viewer || e.Year != c.Year.Year {
			continue
		}
		ec := slices.Clone(cites)
		if e.DocumentID != nil {
			usedDocs[*e.DocumentID] = true
			ec = append(ec, evidenceCite("document", *e.DocumentID, "Pflegegrad"))
		}
		params := map[string]string{"name": e.CaredName, "pg": e.pgLabel(), "carers": strconv.Itoa(max(e.Carers, 1))}
		amount := e.PflegePauschbetrag(c.Year.Year)
		if !amount.IsPositive() {
			out = append(out, Draft{Key: "care:" + e.ID.String(), Variant: "pg1", Severity: SevInfo, Form: FormAGB,
				Person: uid(c.Viewer), Private: true, Params: params, Cites: ec})
			continue
		}
		params["amount_eur"] = money(amount)
		shared := "no"
		if e.Shared {
			shared = "yes"
		}
		params["shared"] = shared
		d := Draft{Key: "care:" + e.ID.String(), Variant: "confirmed", Severity: SevInfo, Form: FormAGB,
			Person: uid(c.Viewer), Private: true, Params: params, Cites: ec}
		d.Effect = positive(c.Worth(func(in *Input) {
			if i := c.personIndex(c.Viewer); i >= 0 {
				in.Persons[i].Pflege = decimal.Max(decimal.Zero, in.Persons[i].Pflege.Sub(amount))
			}
		}))
		out = append(out, d)
	}
	hasEntry := slices.ContainsFunc(c.Facts.Medical.Care, func(e CareEntry) bool { return e.Year == c.Year.Year })
	for _, doc := range pflegeDocuments(c.Facts.Documents, c.Viewer) {
		if usedDocs[doc.ID] || hasEntry {
			continue
		}
		out = append(out, Draft{Key: "candidate:" + doc.ID.String(), Variant: "candidate", Severity: SevHint, Form: FormAGB,
			Person: uid(c.Viewer), Private: true,
			Params: map[string]string{"title": truncate(doc.Title, 80), "pg2_eur": money(xp.PflegePG2.Value),
				"pg3_eur": money(xp.PflegePG3.Value), "pg45_eur": money(xp.PflegePG4_5.Value)},
			Cites: append(slices.Clone(cites), evidenceCite("document", doc.ID, truncate(doc.Title, 80)))})
	}
	return out
}

// --- R094: Krankenkasse bonus and the Vorsorgeaufwand (§10 Abs. 2b S. 2, 3) ---

// ruleMedicalBonusCheck reads the viewer's bonus payouts of the year (health module, matched or
// entered by hand). Up to 150 € per insured person and Beitragsjahr a §65a SGB V bonus is no
// Beitragserstattung; the excess is and reduces the Basis-KV (a suggested vors.kv_refund item)
// unless the owner can prove it reimbursed costs (then they reject the item). A flat bonus is
// no reimbursement of particular Krankheitskosten and leaves §33 alone.
func ruleMedicalBonusCheck(c *RuleContext) []Draft {
	mp, ok := MedicalParamsFor(c.Year.Year)
	if !ok || !c.Facts.Medical.BonusLoaded || len(c.Facts.Medical.Bonus) == 0 {
		return nil
	}
	type acc struct {
		sum   decimal.Decimal
		ev    []EvidenceRef
		cites []Citation
		last  BonusPayout
	}
	by := map[int]*acc{}
	var years []int
	for _, b := range c.Facts.Medical.Bonus {
		if b.PaidOn.Year() != c.Year.Year {
			continue
		}
		a := by[b.ProgrammeYear]
		if a == nil {
			a = &acc{}
			by[b.ProgrammeYear] = a
			years = append(years, b.ProgrammeYear)
		}
		a.sum, a.last = a.sum.Add(b.Amount), b
		for _, tx := range b.TransactionIDs {
			a.ev = append(a.ev, EvidenceRef{Kind: "transaction", ID: tx, Role: roleRefund})
			a.cites = append(a.cites, evidenceCite("transaction", tx, "Bonus "+strconv.Itoa(b.ProgrammeYear)))
		}
	}
	slices.Sort(years)
	var out []Draft
	for _, py := range years {
		a := by[py]
		free := mp.BonusFree.Value
		params := map[string]string{"programme_year": strconv.Itoa(py), "amount_eur": money(a.sum), "free_eur": money(free)}
		cites := append([]Citation{lawCite(srcEStG10Abs2b), paramCite("Bonus ohne Beitragserstattung", mp.BonusFree)}, a.cites...)
		key := "bonus:" + strconv.Itoa(py)
		excess := a.sum.Sub(free)
		if !excess.IsPositive() {
			out = append(out, Draft{Key: key, Variant: "within", Severity: SevInfo, Form: FormVorsorge, Person: uid(c.Viewer),
				Private: true, Params: params, Cites: cites})
			continue
		}
		params["excess_eur"] = money(excess)
		d := Draft{Key: key, Variant: "excess", Severity: SevWarn, Form: FormVorsorge, Person: uid(c.Viewer), Private: true,
			Params: params, Cites: cites,
			Suggest: []ItemDraft{{Person: uid(c.Viewer), Category: CatKVRefund,
				Description: "Bonus Krankenkasse " + strconv.Itoa(py) + " über " + free.StringFixed(0) + " €",
				Amount:      excess, PaidOn: ptr(a.last.PaidOn), OriginKey: key, Private: true, Evidence: a.ev}}}
		if i := c.personIndex(c.Viewer); i >= 0 {
			d.Effect = positive(c.Saving(func(in *Input) { in.Persons[i].KVRefund = in.Persons[i].KVRefund.Add(excess) }).Neg())
		}
		out = append(out, d)
	}
	return out
}
