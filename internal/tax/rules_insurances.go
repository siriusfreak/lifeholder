package tax

import (
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules over the insurance register (spec §7): R033 Riester, R036 one item per policy part with its
// honest marginal effect, R037 the Höchstbetrag, R038 the questions a policy needs answered, R039
// warnings. Items are kept in step with the register (Sync); their status is the policy's
// (InsuranceStatus.itemStatus): a confirmed policy's parts are confirmed items, a detected one's
// suggestions, and a part the person rejected stays rejected.

// insEnv is what the type table needs from the snapshot.
func (c *RuleContext) insEnv() calcEnv {
	env := calcEnv{members: map[uuid.UUID]bool{}, pkv: map[uuid.UUID]bool{}, lstbKV: map[uuid.UUID]bool{}}
	for _, p := range c.Persons {
		env.members[p.UserID] = true
	}
	for _, w := range c.Facts.Wages {
		if w.KVEmployee.IsPositive() {
			env.lstbKV[w.UserID] = true
		}
	}
	for _, v := range c.Facts.Insurances {
		if v.Type == InsPKVBasis && v.Status != InsuranceDismissed {
			p := v.OwnerID
			if v.PolicyholderUserID != nil {
				p = *v.PolicyholderUserID
			}
			env.pkv[p] = true
		}
	}
	return env
}

// insuranceCalcs computes every visible policy of the year once.
func (c *RuleContext) insuranceCalcs() map[uuid.UUID]insuranceCalc {
	if c.insCalc != nil {
		return c.insCalc
	}
	env := c.insEnv()
	c.insCalc = map[uuid.UUID]insuranceCalc{}
	for _, v := range c.Facts.Insurances {
		c.insCalc[v.ID] = calcInsurance(v.Insurance, v.Year, env)
	}
	return c.insCalc
}

func insuranceKey(id uuid.UUID, part string) string { return "insurance:" + id.String() + ":" + part }

// addParts adds (sign 1) or removes (sign −1) parts of a policy to an input.
func addParts(in *Input, person *uuid.UUID, parts []insPart, sign int64) {
	index := map[uuid.UUID]int{}
	for i, p := range in.Persons {
		index[p.UserID] = i
	}
	for _, p := range parts {
		addItem(in, index, p.Category, person, p.Amount.Mul(decimal.NewFromInt(sign)))
	}
}

// insuranceEffect is the marginal effect of a policy (spec §5.5): the tax its confirmed parts save,
// or, while none is confirmed, what its pending parts would save. Never nil: 0 when the
// Höchstbetrag is used up.
func (c *RuleContext) insuranceEffect(id uuid.UUID, calc insuranceCalc) (decimal.Decimal, bool) {
	var confirmed, pending []insPart
	for _, p := range calc.Parts {
		st, ok := c.origin(insuranceKey(id, p.Key))
		switch {
		case ok && st == ItemConfirmed:
			confirmed = append(confirmed, p)
		case !ok || st == ItemSuggested:
			pending = append(pending, p)
		}
	}
	if len(confirmed) > 0 {
		return c.Worth(func(in *Input) { addParts(in, calc.Person, confirmed, -1) }), true
	}
	return c.Saving(func(in *Input) { addParts(in, calc.Person, pending, 1) }), false
}

// insuranceEvidence is a policy's evidence: its counted bookings, the mail and documents that prove
// them, the certificate and the subscription.
func insuranceEvidence(v InsuranceView) []EvidenceRef {
	var out []EvidenceRef
	seen := map[EvidenceKey]bool{}
	add := func(kind string, id uuid.UUID, role string) {
		k := EvidenceKey{Kind: kind, ID: id}
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, EvidenceRef{Kind: kind, ID: id, Role: role})
	}
	if v.Year != nil && v.Year.CertifiedDocumentID != nil {
		add(memberDocument, *v.Year.CertifiedDocumentID, "certificate")
	}
	if v.SubscriptionID != nil {
		add("subscription", *v.SubscriptionID, "contract")
	}
	for _, b := range v.Bookings {
		role := rolePayment
		switch {
		case b.SubjectKind == memberTransaction && b.AmountEUR.IsNegative():
			role = roleRefund
		case b.SubjectKind == memberExtraction:
			role = roleInvoice
		case b.SubjectKind == memberDocument:
			role = "evidence"
		}
		add(b.SubjectKind, b.SubjectID, role)
	}
	return out
}

func vorsorgeOf(c *RuleContext) VorsorgeBreakdown { return c.Result.Chosen(c.Choice()).Vorsorge }

// insuranceDesc is an item's description: the policy with the part's share.
func insuranceDesc(v InsuranceView, p insPart) string {
	desc := v.Name
	if !strings.Contains(strings.ToLower(desc), strings.ToLower(v.Insurer)) {
		desc += " (" + v.Insurer + ")"
	}
	switch {
	case p.Key == partRefund:
		desc += " — Beitragsrückerstattung"
	case p.Key == partWK:
		desc += " — beruflicher Anteil"
	case v.Type == InsKfz && v.KfzHaftpflichtShare != nil:
		desc += " — Haftpflicht-Anteil " + v.KfzHaftpflichtShare.Mul(hundred).Round(0).String() + " %"
	case v.Type == InsUnfall:
		desc += " — privater Anteil"
	}
	return truncate(desc, 300)
}

// --- R036: one item per policy part, finding with the marginal effect ---

func ruleInsurances(c *RuleContext) []Draft {
	var out []Draft
	calcs := c.insuranceCalcs()
	vors := vorsorgeOf(c)
	for _, v := range c.Facts.Insurances {
		calc := calcs[v.ID]
		if v.Status == InsuranceDismissed || len(calc.Parts) == 0 {
			continue
		}
		switch calc.Pool {
		case PoolNone, PoolPayroll, PoolUnknown, PoolRiester:
			continue
		}
		priv := v.Visibility != scope.Household
		ev := insuranceEvidence(v)
		var drafts []ItemDraft
		form := FormVorsorge
		for _, p := range calc.Parts {
			if p.Category.Form() != FormVorsorge && len(calc.Parts) == 1 {
				form = p.Category.Form()
			}
			drafts = append(drafts, ItemDraft{Person: calc.Person, Category: p.Category, Description: insuranceDesc(v, p),
				Amount: p.Amount, OriginKey: insuranceKey(v.ID, p.Key), Evidence: ev, Private: priv, InsuranceID: uid(v.ID),
				Kz: p.Kz, Status: insuranceItemStatus(v.Status), Sync: true})
		}
		effect, confirmed := c.insuranceEffect(v.ID, calc)
		// The sheet's Kz 501–504 and Kz 303 (Rürup) lines sum confirmed items only: a policy whose
		// parts are still suggestions is not on it yet, and its finding says so rather than naming
		// the Kz as filled.
		variant := ""
		cite := srcEStG10Abs4
		switch {
		case calc.Pool == PoolSonstige && vors.Absorbed && effect.IsZero():
			variant = "absorbed"
		case calc.Pool == PoolWK:
			variant = "werbungskosten"
		case calc.Pool == PoolBasis:
			variant = "basis"
		case calc.Pool == PoolAltersvorsorge:
			variant, cite = "altersvorsorge", srcEStG10Abs3
		}
		if (calc.Pool == PoolSonstige || calc.Pool == PoolAltersvorsorge) && !confirmed {
			variant = strings.TrimPrefix(variant+"_suggested", "_")
		}
		sev := SevHint
		if confirmed {
			sev = SevInfo
		}
		params := map[string]string{"name": truncate(v.Name, 80), "insurer": truncate(v.Insurer, 80),
			"amount_eur": money(calc.Deductible()), "paid_eur": money(calc.Amount), "kz": calc.Kz, "pool": calc.Pool,
			"explain": calc.Explain, "cap_eur": money(vors.Cap), "basis_eur": money(vors.Basis),
			"av_cap_eur": money(c.Params.AltersvorsorgeCap.Value)}
		if p, ok := c.Person(*calc.Person); ok {
			params["person"] = p.DisplayName
		}
		out = append(out, Draft{Key: v.ID.String(), Variant: variant, Severity: sev, Form: form, Person: calc.Person,
			Effect: ptr(effect), Private: priv || !c.shared, Params: params,
			Cites:   []Citation{evidenceCite(SubjectInsurance, v.ID, truncate(v.Name, 80)), lawCite(cite)},
			Suggest: drafts})
	}
	return out
}

// --- R037: the Höchstbetrag, honestly ---

func ruleVorsorgeCap(c *RuleContext) []Draft {
	// The finding says a policy exists: private when one of them is (its amounts are the shared
	// Basis and items only, but its existence would tell the spouse about a private policy).
	found, priv := false, !c.shared
	for _, v := range c.Facts.Insurances {
		if v.Status != InsuranceDismissed {
			found = true
			if v.Visibility != scope.Household {
				priv = true
			}
		}
	}
	if !found {
		return nil
	}
	vors := vorsorgeOf(c)
	// other_eur is every sonstige Vorsorgeaufwand the cap is shared with (§10 Abs. 1 Nr. 3a, Abs. 4):
	// the payslips' Arbeitslosenversicherung (Kz 370/470), Zusatz-KV and the confirmed policies
	// (Kz 501–504). The texts name each part, so the sum is never read as the policies alone;
	// pending_eur is what the suggested policy items would add once confirmed.
	var av, zusatz, policies decimal.Decimal
	for _, pi := range c.Input.Persons {
		av, zusatz, policies = av.Add(pi.AVEmployee), zusatz.Add(pi.KVZusatz), policies.Add(pi.OtherInsurance)
	}
	params := map[string]string{"cap_eur": money(vors.Cap), "basis_eur": money(vors.Basis),
		"other_eur": money(vors.Other), "headroom_eur": money(vors.Headroom), "deductible_eur": money(vors.Deductible),
		"av_eur": money(av), "zusatz_eur": money(zusatz), "policies_eur": money(policies),
		"pending_eur": money(c.pendingSonstige())}
	d := Draft{Key: "household", Variant: "headroom", Severity: SevInfo, Form: FormVorsorge, Private: priv,
		Params: params, Cites: []Citation{lawCite(srcEStG10Abs4), paramCite("Höchstbetrag sonstige Vorsorge", c.Params.SonstigeVorsorgeCap)}}
	if vors.Absorbed {
		d.Variant, d.Effect = "absorbed", ptr(decimal.Zero)
	}
	// The Basis comes from payslips whose KV/PV is incomplete (R131): neither the headroom nor the
	// policies' effects (R036) can be trusted until they are fixed.
	var persons []string
	for _, g := range c.SVGaps() {
		if !g.basisAffected() {
			continue
		}
		if p, ok := c.Person(g.Wage.UserID); ok && !slices.Contains(persons, p.DisplayName) {
			persons = append(persons, p.DisplayName)
		}
		d.Private = d.Private || private(g.Wage.Visibility)
	}
	if len(persons) > 0 {
		d.Variant, d.Severity, d.Effect = "unreliable", SevWarn, nil
		params["persons"] = strings.Join(persons, ", ")
	}
	return []Draft{d}
}

// pendingSonstige sums the Vorsorgeaufwand parts of the year's sonstige-pool policies not yet
// confirmed: suggested items, and parts no item holds yet. Rejected parts are left out.
func (c *RuleContext) pendingSonstige() decimal.Decimal {
	var sum decimal.Decimal
	calcs := c.insuranceCalcs()
	for _, v := range c.Facts.Insurances {
		calc := calcs[v.ID]
		if v.Status == InsuranceDismissed || calc.Pool != PoolSonstige {
			continue
		}
		for _, p := range calc.Parts {
			if st, ok := c.origin(insuranceKey(v.ID, p.Key)); p.Category.Form() == FormVorsorge && (!ok || st == ItemSuggested) {
				amt := p.Amount
				if p.Category == CatKapitalLVAlt { // counted at 88 % as a confirmed item is (build.go)
					amt = amt.Mul(lvAltShare).Round(2)
				}
				sum = sum.Add(amt)
			}
		}
	}
	return sum
}

// --- R038: what a policy needs before it counts ---

func ruleInsuranceQuestions(c *RuleContext) []Draft {
	var out []Draft
	calcs := c.insuranceCalcs()
	for _, v := range c.Facts.Insurances {
		if v.Status == InsuranceDismissed || v.Status == InsuranceEnded && v.Year == nil {
			continue
		}
		calc := calcs[v.ID]
		missing := calc.Missing
		if len(missing) == 0 && calc.Def.PerPerson && v.PolicyholderUserID == nil && len(c.Persons) > 1 {
			missing = []string{"policyholder"}
		}
		if len(missing) == 0 {
			continue
		}
		params := map[string]string{"name": truncate(v.Name, 80), "insurer": truncate(v.Insurer, 80),
			"paid_eur": money(calc.Amount)}
		if calc.Estimate != nil {
			params["estimate_eur"] = money(*calc.Estimate)
		}
		out = append(out, Draft{Key: v.ID.String(), Variant: missing[0], Severity: SevAction, Form: FormVorsorge,
			Private: v.Visibility != scope.Household, Params: params,
			Cites: []Citation{evidenceCite(SubjectInsurance, v.ID, truncate(v.Name, 80))}})
	}
	return out
}

// --- R039: warnings ---

func ruleInsuranceWarnings(c *RuleContext) []Draft {
	var out []Draft
	calcs := c.insuranceCalcs()
	bySub := map[uuid.UUID]InsuranceView{}
	byID := map[uuid.UUID]InsuranceView{}
	for _, v := range c.Facts.Insurances {
		byID[v.ID] = v
		if v.SubscriptionID != nil {
			bySub[*v.SubscriptionID] = v
		}
	}
	notDeductible := func(pool string) bool { return pool == PoolNone || pool == PoolPayroll }
	for _, x := range c.Facts.Subscriptions {
		v, ok := bySub[x.ID]
		if x.Kind != "vorsorge" || !ok || !notDeductible(calcs[v.ID].Pool) {
			continue
		}
		variant := "marked_not_deductible"
		if calcs[v.ID].Pool == PoolPayroll {
			variant = "gkv_marked"
		}
		out = append(out, Draft{Key: "sub:" + x.ID.String(), Variant: variant, Severity: SevWarn, Form: FormVorsorge,
			Private: x.Visibility != scope.Household, Params: map[string]string{"name": truncate(x.Name, 80)},
			Cites: []Citation{evidenceCite("subscription", x.ID, truncate(x.Name, 80))}})
	}
	for _, it := range c.Items {
		if it.Status != ItemConfirmed || it.InsuranceID == nil {
			continue
		}
		v, ok := byID[*it.InsuranceID]
		if !ok || !notDeductible(calcs[v.ID].Pool) {
			continue
		}
		out = append(out, Draft{Key: "item:" + it.ID.String(), Variant: "not_deductible", Severity: SevWarn,
			Form: FormVorsorge, Private: it.Visibility != scope.Household,
			Params: map[string]string{"name": truncate(v.Name, 80), "item": it.Description, "amount_eur": money(it.Amount)},
			Cites:  []Citation{evidenceCite(SubjectItem, it.ID, it.Description)}})
	}
	for _, v := range c.Facts.Insurances {
		y := v.Year
		priv := v.Visibility != scope.Household
		cite := []Citation{evidenceCite(SubjectInsurance, v.ID, truncate(v.Name, 80))}
		if y != nil && y.CertifiedEUR != nil && y.PaidBookingsEUR != nil && y.CertifiedEUR.IsPositive() {
			diff := y.CertifiedEUR.Sub(*y.PaidBookingsEUR).Abs()
			if diff.GreaterThan(y.CertifiedEUR.Mul(dec("0.05"))) {
				out = append(out, Draft{Key: "mismatch:" + v.ID.String(), Variant: "mismatch", Severity: SevWarn,
					Form: FormVorsorge, Private: priv, Cites: cite,
					Params: map[string]string{"name": truncate(v.Name, 80), "certified_eur": money(*y.CertifiedEUR),
						"paid_eur": money(*y.PaidBookingsEUR)}})
			}
		}
		// The caller's private-account debits on a household policy are kept as proof only (they
		// would reach the spouse): say so, to the caller alone.
		if v.Visibility == scope.Household && v.Status != InsuranceDismissed {
			n, sum := 0, decimal.Zero
			for _, b := range v.Bookings {
				if b.SubjectKind == memberTransaction && b.EvidenceOnly && b.Visibility != scope.Household &&
					b.OwnerID == c.Viewer && b.AmountEUR.IsPositive() {
					n, sum = n+1, sum.Add(b.AmountEUR)
				}
			}
			if n > 0 {
				out = append(out, Draft{Key: "private:" + v.ID.String(), Variant: "private_bookings", Severity: SevWarn,
					Form: FormVorsorge, Private: true, Cites: cite,
					Params: map[string]string{"name": truncate(v.Name, 80), "count": strconv.Itoa(n), "paid_eur": money(sum)}})
			}
		}
		if v.Status == InsuranceDismissed && y != nil && y.BookingsCount > 0 {
			out = append(out, Draft{Key: "dismissed:" + v.ID.String(), Variant: "dismissed_bookings", Severity: SevWarn,
				Form: FormVorsorge, Private: priv, Cites: cite,
				Params: map[string]string{"name": truncate(v.Name, 80), "paid_eur": money(derefDec(y.PaidBookingsEUR))}})
		}
	}
	return append(out, subsidyMissing(c)...)
}

// subsidyMissing warns when the LStB shows no employer subsidy (Nr. 24) although the person pays
// PKV or voluntary GKV directly: the Basis then rests on an assumed subsidy (vorsorgeInputs).
func subsidyMissing(c *RuleContext) []Draft {
	var out []Draft
	for i, pi := range c.Input.Persons {
		if i >= len(c.Result.Persons) || !c.Result.Persons[i].KVSubsidyEstimate.IsPositive() {
			continue
		}
		priv := !c.shared
		for _, it := range c.Items {
			if it.Status == ItemConfirmed && it.PersonUserID != nil && *it.PersonUserID == pi.UserID &&
				(it.Category == CatPKVBasis || it.Category == CatPPVBasis || it.Category == CatGKVBasisSelf) &&
				it.Visibility != scope.Household {
				priv = true
			}
		}
		out = append(out, Draft{Key: "subsidy:" + pi.UserID.String(), Variant: "subsidy_missing", Severity: SevWarn,
			Form: FormVorsorge, Person: uid(pi.UserID), Private: priv,
			Params: map[string]string{"person": c.Persons[i].DisplayName,
				"estimate_eur": money(c.Result.Persons[i].KVSubsidyEstimate)},
			Cites: []Citation{lawCite(srcEStG10Abs4)}})
	}
	return out
}

func derefDec(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

// --- R033: Riester → Anlage AV (info only, no estimate) ---

func ruleRiester(c *RuleContext) []Draft {
	var out []Draft
	for _, v := range c.Facts.Insurances {
		if v.Type != InsRiester || v.Status == InsuranceDismissed {
			continue
		}
		out = append(out, Draft{Key: v.ID.String(), Severity: SevInfo, Form: FormAV, Person: v.PolicyholderUserID,
			Private: v.Visibility != scope.Household,
			Params:  map[string]string{"name": truncate(v.Name, 80), "insurer": truncate(v.Insurer, 80)},
			Cites:   []Citation{evidenceCite(SubjectInsurance, v.ID, truncate(v.Name, 80))}})
	}
	return out
}
