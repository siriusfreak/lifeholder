package tax

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules over the purchase register (spec §7): R013 Werbungskosten, R015 AfA, R016 Pauschbetrag,
// R018 late refunds, R019 register hints, R032 donations and the §35a part of R040. They read the
// register's tax view (purchase_calc.go); items made from lines are kept in step with them (Sync).

// Origins of the register rules whose suggestions are pruned when their source is gone.
var registerOrigins = []string{"rule:R013", "rule:R015", "rule:R018", "rule:R032", "rule:R036", "rule:R040"}

// duplicateItems maps the viewer's confirmed private items that back the same payment as another
// item of the same category family to the item kept (I7, §6.4 late duplicates): a household item
// wins, else the oldest. Items of one purchase (its lines) never duplicate each other.
func (s Snapshot) duplicateItems() map[uuid.UUID]uuid.UUID {
	linePurchase := map[uuid.UUID]*Purchase{}
	for i := range s.Facts.Purchases {
		for _, l := range s.Facts.Purchases[i].Lines {
			linePurchase[l.ID] = &s.Facts.Purchases[i]
		}
	}
	// §9.34: an R080 item (no payment key) is the statement's labour; a §35a line of a purchase
	// backed by the same statement document is the same payment.
	nkDocs := map[uuid.UUID]bool{}
	for _, st := range s.Facts.Nebenkosten {
		nkDocs[st.DocumentID] = true
	}
	nkDoc := func(it Item) (uuid.UUID, bool) {
		if it.Origin != "rule:R080" {
			return uuid.Nil, false
		}
		rest, ok := strings.CutPrefix(it.OriginKey, "nk:")
		if !ok {
			return uuid.Nil, false
		}
		id, _, _ := strings.Cut(rest, ":")
		d, err := uuid.Parse(id)
		return d, err == nil
	}
	source := func(it Item) string {
		if d, ok := nkDoc(it); ok {
			return "nk:" + d.String()
		}
		if it.PurchaseLineID != nil {
			if p, ok := linePurchase[*it.PurchaseLineID]; ok {
				return "purchase:" + p.ID.String()
			}
			return "line:" + it.PurchaseLineID.String()
		}
		return "item:" + it.ID.String()
	}
	// An item answers to its own key and, when it comes from a visible purchase, to every payment
	// of that purchase (a stale key, a split order): items sharing any key in a family group.
	keys := func(it Item) []string {
		if d, ok := nkDoc(it); ok {
			return []string{"35a-nk|" + d.String()}
		}
		fam := CategoryFamily(it.Category) + "|"
		out := []string{fam + DedupePrefix(it.DedupeKey)}
		if it.PurchaseLineID != nil {
			if p, ok := linePurchase[*it.PurchaseLineID]; ok {
				for _, k := range paymentPrefixes(*p) {
					if k = fam + k; !slices.Contains(out, k) {
						out = append(out, k)
					}
				}
				if it.Category.Is35a() {
					for _, m := range p.Members {
						if m.SubjectKind == memberDocument && nkDocs[m.SubjectID] {
							out = append(out, "35a-nk|"+m.SubjectID.String())
						}
					}
				}
			}
		}
		return out
	}
	var items []Item
	for _, it := range s.Items {
		if _, nk := nkDoc(it); it.Status == ItemConfirmed && (it.DedupeKey != "" || nk) {
			items = append(items, it)
		}
	}
	parent := make([]int, len(items))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	owner := map[string]int{}
	for i, it := range items {
		for _, k := range keys(it) {
			if j, ok := owner[k]; ok {
				parent[find(i)] = find(j)
			} else {
				owner[k] = i
			}
		}
	}
	groups := map[int][]Item{}
	var order []int
	for i, it := range items {
		r := find(i)
		if _, ok := groups[r]; !ok {
			order = append(order, r)
		}
		groups[r] = append(groups[r], it)
	}
	out := map[uuid.UUID]uuid.UUID{}
	for _, k := range order {
		g := groups[k]
		sources := map[string]bool{}
		for _, it := range g {
			sources[source(it)] = true
		}
		if len(sources) < 2 {
			continue
		}
		slices.SortStableFunc(g, func(a, b Item) int {
			ah, bh := a.Visibility == scope.Household, b.Visibility == scope.Household
			switch {
			case ah && !bh:
				return -1
			case bh && !ah:
				return 1
			}
			return a.CreatedAt.Compare(b.CreatedAt)
		})
		keep := source(g[0])
		for _, it := range g[1:] {
			if source(it) != keep && it.Visibility == scope.Private && it.OwnerID == s.Viewer {
				out[it.ID] = g[0].ID
			}
		}
	}
	return out
}

// lineItems returns the items made from a line in this year (the snapshot's items).
func (c *RuleContext) lineItems(lineID uuid.UUID) []Item {
	var out []Item
	for _, it := range c.Items {
		if it.PurchaseLineID != nil && *it.PurchaseLineID == lineID {
			out = append(out, it)
		}
	}
	return out
}

// legacyCovered reports a purchase whose payment already has an item of the bank-transaction
// rules that came before the register ("transaction:<id>" keys of R013/R032/R040): that item
// stands, the register does not suggest the payment again.
func (c *RuleContext) legacyCovered(p *Purchase) bool {
	for _, m := range p.Members {
		if m.SubjectKind != memberTransaction {
			continue
		}
		if _, ok := c.origin("transaction:" + m.SubjectID.String()); ok {
			return true
		}
	}
	return false
}

// pendingLine reports a line rules may suggest in this year: not decided, deductible, suggestable,
// in the evaluated year and without a decided item.
func (c *RuleContext) pendingLine(rl RegLine, klarnaOK bool) bool {
	if rl.L.Decision != DecisionPending || rl.C.TaxYear != c.Year.Year || !rl.C.Suggestable(klarnaOK) ||
		c.legacyCovered(rl.P) {
		return false
	}
	for _, it := range c.lineItems(rl.L.ID) {
		if it.Status != ItemSuggested {
			return false
		}
	}
	return true
}

// regLineDraft is the item draft of a register line.
func regLineDraft(rl RegLine) ItemDraft {
	it := lineItem(*rl.P, rl.L, rl.C)
	return ItemDraft{Person: it.PersonUserID, Category: it.Category, Description: it.Description, Amount: it.Amount,
		PaidOn: it.PaidOn, OriginKey: it.OriginKey, Evidence: purchaseEvidence(*rl.P), Private: rl.L.Visibility != scope.Household,
		PurchaseLineID: it.PurchaseLineID, Kz: it.Kz, DedupeKey: it.DedupeKey, Labour: it.LabourAmount, Sync: true}
}

func purchaseCite(p *Purchase) []Citation {
	var out []Citation
	for _, m := range p.Members {
		if m.Role == roleRefund {
			continue
		}
		out = append(out, evidenceCite(m.SubjectKind, m.SubjectID, truncate(p.Merchant, 80)))
	}
	return out
}

// --- R013: work-related purchases → suggested items, one finding per person ---

func ruleWorkExpenses(c *RuleContext) []Draft {
	type acc struct {
		items   []ItemDraft
		sum     decimal.Decimal
		overGWG int
		assets  int
		priv    bool
		cites   []Citation
	}
	per := map[uuid.UUID]*acc{}
	var order []uuid.UUID
	for _, rl := range c.lines {
		if !rl.C.Category.IsWK() || !c.pendingLine(rl, false) {
			continue
		}
		d := regLineDraft(rl)
		if d.Person == nil || c.personIndex(*d.Person) < 0 {
			continue
		}
		u := *d.Person
		a := per[u]
		if a == nil {
			a = &acc{}
			per[u] = a
			order = append(order, u)
		}
		a.items = append(a.items, d)
		a.sum = a.sum.Add(d.Amount)
		a.priv = a.priv || d.Private
		if rl.C.Method == DeprLinear {
			a.assets++
		}
		if rl.C.Category == CatArbeitsmittel && rl.C.Method != DeprImmediate && rl.C.Method != DeprGWG {
			a.overGWG++
		}
		if len(a.cites) < 20 {
			a.cites = append(a.cites, purchaseCite(rl.P)...)
		}
	}
	var out []Draft
	for _, u := range order {
		a := per[u]
		i := c.personIndex(u)
		effect := c.Saving(func(in *Input) {
			for _, it := range a.items {
				if it.Category == CatGewerkschaft {
					in.Persons[i].UnionFees = in.Persons[i].UnionFees.Add(it.Amount)
				} else {
					in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(it.Amount)
				}
			}
		})
		out = append(out, Draft{Key: u.String(), Severity: SevHint, Form: FormN, Person: uid(u), Effect: positive(effect),
			Private: a.priv || !c.shared, Suggest: a.items,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "count": strconv.Itoa(len(a.items)),
				"amount_eur": money(a.sum), "over_gwg": strconv.Itoa(a.overGWG), "assets": strconv.Itoa(a.assets)},
			Cites: append([]Citation{paramCite("GWG-Grenze (netto)", c.Params.ArbeitsmittelSofort), lawCite(srcEStG9)}, a.cites...)})
	}
	return append(out, c.classNotes()...)
}

// classStats is one person's lines of a class rule in the evaluated year.
type classStats struct {
	lines, pending, itemised int
	shared                   int // lines of household-visible purchases (a shared account's bill)
	months                   map[string]bool
	deductible, cut, total   decimal.Decimal
	priv                     bool
	cites                    []Citation
}

func (st *classStats) add(c *RuleContext, rl RegLine) {
	st.lines++
	if c.pendingLine(rl, false) {
		st.pending++
	}
	if rl.C.TelecomItemised {
		st.itemised++
	} else if st.months != nil {
		for _, m := range rl.C.TelecomMonths() {
			st.months[m] = true
		}
	}
	st.deductible = st.deductible.Add(rl.C.Deductible)
	st.cut = st.cut.Add(rl.C.CapCut)
	st.total = st.total.Add(rl.C.Base)
	st.priv = st.priv || rl.L.Visibility != scope.Household
	if rl.L.Visibility == scope.Household {
		st.shared++
	}
	if len(st.cites) < 12 {
		st.cites = append(st.cites, purchaseCite(rl.P)...)
	}
}

// classNotes are R013's explanations of the two class rules over several lines, one per person and
// class while a line of it waits for a decision: the tax advice split (BMF 21.12.2007) and the
// telecom flat rate with its monthly cap (R 9.1 Abs. 5 LStR), plus the warnings that the same
// bills may count elsewhere (a subscription marked for Werbungskosten, R014) or were reimbursed by
// the employer (§3 Nr. 50 EStG). The amounts are already in R013's suggestions; these add none.
func (c *RuleContext) classNotes() []Draft {
	wp := wkClassParamsNear(c.Year.Year)
	advice := map[uuid.UUID]*classStats{}
	telecom := map[uuid.UUID]*classStats{}
	var order []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, rl := range c.lines {
		if !classGroupClass(rl.L) || !classCounts(rl) || rl.C.TaxYear != c.Year.Year {
			continue
		}
		p := linePerson(*rl.P, rl.L, rl.C)
		if p == nil || c.personIndex(*p) < 0 {
			continue
		}
		u := *p
		if !seen[u] {
			seen[u] = true
			order = append(order, u)
		}
		isTelecom := rl.L.Class.Subcategory == subTelecom
		m := advice
		if isTelecom {
			m = telecom
		}
		st := m[u]
		if st == nil {
			st = &classStats{}
			if isTelecom {
				st.months = map[string]bool{}
			}
			m[u] = st
		}
		st.add(c, rl)
	}
	var out []Draft
	for _, u := range order {
		i := c.personIndex(u)
		name := c.Persons[i].DisplayName
		if st := advice[u]; st != nil && st.pending > 0 {
			variant, share := "steuerberatung_full", "100"
			if st.total.GreaterThan(wp.AdviceSimplifyLimit.Value) {
				variant, share = "steuerberatung_split", wp.AdviceMixedShare.Value.Mul(hundred).Round(0).String()
			}
			out = append(out, Draft{Key: "steuerberatung:" + u.String(), Variant: variant, Severity: SevInfo, Form: FormN,
				Person: uid(u), Private: st.priv || !c.shared,
				Params: map[string]string{"person": name, "total_eur": money(st.total), "amount_eur": money(st.deductible),
					"limit_eur": money(wp.AdviceSimplifyLimit.Value), "share": share, "count": strconv.Itoa(st.lines)},
				Cites: append([]Citation{paramCite("Vereinfachungsgrenze", wp.AdviceSimplifyLimit),
					paramCite("Anteil Werbungskosten", wp.AdviceMixedShare)}, st.cites...)})
		}
		st := telecom[u]
		if st == nil {
			continue
		}
		cites := append([]Citation{paramCite("Telekommunikation pauschal", wp.TelecomFlatShare),
			paramCite("Höchstbetrag je Monat", wp.TelecomMonthlyCap)}, st.cites...)
		if st.pending > 0 {
			out = append(out, Draft{Key: "telecom:" + u.String(), Variant: "telekommunikation", Severity: SevInfo, Form: FormN,
				Person: uid(u), Private: st.priv || !c.shared,
				Params: map[string]string{"person": name, "amount_eur": money(st.deductible), "cut_eur": money(st.cut),
					"months": strconv.Itoa(len(st.months)), "max_eur": money(wp.TelecomMonthlyCap.Value.Mul(decimal.NewFromInt(int64(len(st.months))))),
					"count": strconv.Itoa(st.lines), "itemised": strconv.Itoa(st.itemised)},
				Cites: cites})
		}
		if d, ok := c.telecomPersonNote(i, st, cites); ok {
			out = append(out, d)
		}
		// A subscription marked for Werbungskosten counts its own bills (R014, in_subscription);
		// another phone or internet subscription of the person shares the same 20 € a month. R014
		// suggests only what the bills here leave of each month; the warning says so when that
		// took something off (or an item already in the return may now exceed the cap together
		// with these bills), and always for an itemised share, which the flat cap cannot settle.
		used := c.telecomCapUsed(u)
		for _, x := range c.Facts.Subscriptions {
			if x.Kind != "werbungskosten" || x.Category != "telecom" || x.UserID != u || !x.Deductible.IsPositive() ||
				c.decidedRejected("subscription:"+x.ID.String()) {
				continue
			}
			if x.Share.LessThanOrEqual(telecomFlatShare) &&
				!telecomFlatWithin(x, c.Year.Year, used).LessThan(telecomFlatWithin(x, c.Year.Year, nil)) {
				continue
			}
			out = append(out, Draft{Key: "telecom_subscription:" + x.ID.String(), Variant: "telekommunikation_subscription",
				Severity: SevWarn, Form: FormN, Person: uid(u), Private: st.priv || x.Visibility != scope.Household || !c.shared,
				Params: map[string]string{"person": name, "name": truncate(x.Name, 80), "amount_eur": money(st.deductible),
					"max_eur": money(wp.TelecomMonthlyCap.Value)},
				Cites: append([]Citation{evidenceCite("subscription", x.ID, truncate(x.Name, 80))}, cites...)})
		}
		if u == c.Viewer && c.Facts.Medical.CreditsLoaded {
			sum := decimal.Zero
			var ev []Citation
			for _, o := range c.Facts.Medical.Credits {
				if o.BookingDate.Year() != c.Year.Year || !telecomReimbursement(o) {
					continue
				}
				sum = sum.Add(o.Amount)
				ev = append(ev, evidenceCite(memberTransaction, o.ID, truncate(firstNonEmpty(o.MerchantName, o.Name, o.Purpose), 80)))
			}
			if sum.IsPositive() {
				out = append(out, Draft{Key: "telecom_reimbursed:" + u.String(), Variant: "telecom_reimbursed", Severity: SevWarn,
					Form: FormN, Person: uid(u), Private: true,
					Params: map[string]string{"person": name, "amount_eur": money(sum), "count": strconv.Itoa(len(ev)),
						"claim_eur": money(st.deductible)},
					Cites: append(append([]Citation{lawCite(srcEStG3Nr50), lawCite(srcEStG40Nr5)}, ev...), st.cites...)})
			}
		}
	}
	return out
}

// telecomCapUsed is what the person's flat phone and internet bills in the register take from
// each month's 20 € cap ("2006-01" → amount; R 9.1 Abs. 5 LStR), for R014.
func (c *RuleContext) telecomCapUsed(person uuid.UUID) map[string]decimal.Decimal {
	out := map[string]decimal.Decimal{}
	for _, rl := range c.lines {
		if rl.L.Class.Subcategory != subTelecom || !rl.C.FlatTelecom || !classCounts(rl) {
			continue
		}
		if p := linePerson(*rl.P, rl.L, rl.C); p == nil || *p != person {
			continue
		}
		for _, d := range rl.C.CapDraws {
			out[d.Month] = out[d.Month].Add(d.Got)
		}
	}
	return out
}

// telecomPersonNote asks who uses a shared account's phone or internet bill for work (§9.82). The
// register counts a line for the purchase's owner (the account holder) unless a person is set:
//   - the owner has no wages but the spouse does: the bills count for nobody — a warning to move
//     them to the spouse (plan_tax_purchases with person);
//   - both have wages: the owner by default, and a question whether the spouse is the one who uses
//     the line for work (the flat 20 % ≤ 20 € a month is per person and contract month, R 9.1
//     Abs. 5 LStR, so a couple cannot claim one contract twice).
//
// Only while a line of the person waits for a decision.
func (c *RuleContext) telecomPersonNote(i int, st *classStats, cites []Citation) (Draft, bool) {
	if st.pending == 0 || st.shared == 0 {
		return Draft{}, false
	}
	var others []string
	for j, pj := range c.Input.Persons {
		if j != i && pj.Gross.IsPositive() {
			others = append(others, c.Persons[j].DisplayName)
		}
	}
	if len(others) == 0 {
		return Draft{}, false
	}
	u := c.Persons[i].UserID
	d := Draft{Key: "telecom_person:" + u.String(), Variant: "telekommunikation_person", Severity: SevHint, Form: FormN,
		Person: uid(u), Private: st.priv || !c.shared, Cites: cites,
		Params: map[string]string{"person": c.Persons[i].DisplayName, "other": strings.Join(others, ", "),
			"count": strconv.Itoa(st.shared), "amount_eur": money(st.deductible)}}
	if !c.Input.Persons[i].Gross.IsPositive() {
		d.Variant, d.Severity = "telekommunikation_no_wages", SevWarn
	}
	return d, true
}

// decidedRejected reports a source record whose item the person rejected.
func (c *RuleContext) decidedRejected(key string) bool {
	st, ok := c.origin(key)
	return ok && st == ItemRejected
}

// Words of an employer's reimbursement of phone or internet costs on a credit.
var (
	telecomCostWords = regexp.MustCompile(`internet|telefon|handy|mobilfunk|\bdsl\b|festnetz|smartphone|\bphone\b|broadband|` +
		`breitband|telekommunikation|glasfaser|wlan|wifi`)
	reimburseWords = regexp.MustCompile(`erstattung|auslagen|reimburs|expense|zuschuss|pauschale|spesen|kostenersatz|allowance`)
)

// telecomReimbursement reports a credit that looks like an employer's (or an expense tool's)
// reimbursement of phone or internet costs: tax free under §3 Nr. 50 EStG it reduces the
// Werbungskosten (§3c EStG). A credit a finance story already nets against a bill (StoryOf) is in
// that bill's refund; a provider's own credit note is a refund of the bill, not a reimbursement.
func telecomReimbursement(o Outflow) bool {
	if !o.Amount.IsPositive() || o.IsTransfer || o.StoryOf != uuid.Nil {
		return false
	}
	for _, n := range []string{o.MerchantKey, o.MerchantName, o.Name} {
		if strings.TrimSpace(n) != "" && telecomProviders.MatchString(normMerchant(n)) {
			return false
		}
	}
	t := normText(o.Purpose + " " + o.Name + " " + o.MerchantName)
	if !telecomCostWords.MatchString(t) {
		return false
	}
	return reimburseWords.MatchString(t) || categoryIn(o.CategoryKey, []string{"income.reimbursement", "income.salary"})
}

// --- R015: yearly AfA of the asset register ---

func ruleAssets(c *RuleContext) []Draft {
	var out []Draft
	lineOf := map[uuid.UUID]RegLine{}
	for _, rl := range c.lines {
		lineOf[rl.L.ID] = rl
	}
	for _, a := range c.Facts.Assets {
		if c.personIndex(a.PersonUserID) < 0 {
			continue
		}
		sched := AfASchedule(a.CostEUR, a.WorkShare, a.AcquiredOn, a.UsefulLifeMonths, a.DisposedOn)
		amt, ok := sched[c.Year.Year]
		if !ok || !amt.IsPositive() {
			continue
		}
		base := a.CostEUR.Mul(a.WorkShare).Round(2)
		booked := decimal.Zero
		for y, v := range sched {
			if y <= c.Year.Year {
				booked = booked.Add(v)
			}
		}
		priv := a.Visibility != scope.Household
		d := Draft{Key: a.ID.String(), Severity: SevInfo, Form: FormN, Person: uid(a.PersonUserID), Private: priv,
			Params: map[string]string{"person": c.Persons[c.personIndex(a.PersonUserID)].DisplayName,
				"asset": truncate(a.Description, 80), "amount_eur": money(amt), "rest_eur": money(base.Sub(booked)),
				"life": strconv.Itoa(a.UsefulLifeMonths / 12)},
			Cites: []Citation{lawCite(srcEStG9)}}
		// The acquisition year of a line's asset is the line's own item (R013, accepted with it).
		firstOfLine := a.LineID != nil && a.AcquiredOn.Year() == c.Year.Year
		if !firstOfLine {
			var ev []EvidenceRef
			if a.LineID != nil {
				if rl, ok := lineOf[*a.LineID]; ok {
					ev = purchaseEvidence(*rl.P)
				}
			}
			d.Suggest = []ItemDraft{{Person: uid(a.PersonUserID), Category: CatArbeitsmittel,
				Description: truncate("AfA "+strconv.Itoa(c.Year.Year)+": "+a.Description, 300), Amount: amt,
				OriginKey: "asset:" + a.ID.String() + ":" + strconv.Itoa(c.Year.Year), Evidence: ev, Private: priv,
				AssetID: uid(a.ID), Kz: categoryKz[CatArbeitsmittel], Status: ItemConfirmed, Sync: true}}
		}
		out = append(out, d)
	}
	return out
}

// --- R016: own Werbungskosten against the Arbeitnehmer-Pauschbetrag ---

// suggestedWK is what the person's suggested Werbungskosten add when accepted: suggested items
// visible to the caller plus register lines that will be suggested. Union fees outside the lump sum
// (2026 on) are returned apart in onTop; priv reports a private item or line among them.
func (c *RuleContext) suggestedWK(person uuid.UUID) (inside, onTop decimal.Decimal, priv bool) {
	seen := map[uuid.UUID]bool{}
	add := func(cat Category, amount decimal.Decimal, vis scope.Visibility) {
		if cat == CatGewerkschaft && c.Params.UnionFeesOnTop {
			onTop = onTop.Add(amount)
		} else {
			inside = inside.Add(amount)
		}
		if vis != scope.Household {
			priv = true
		}
	}
	for _, it := range c.Items {
		if it.Status != ItemSuggested || !it.Category.IsWK() || it.PersonUserID == nil || *it.PersonUserID != person {
			continue
		}
		add(it.Category, it.Deductible(), it.Visibility)
		if it.PurchaseLineID != nil {
			seen[*it.PurchaseLineID] = true
		}
	}
	for _, rl := range c.lines {
		if !rl.C.Category.IsWK() || seen[rl.L.ID] || !c.pendingLine(rl, false) {
			continue
		}
		if p := linePerson(*rl.P, rl.L, rl.C); p != nil && *p == person {
			add(rl.C.Category, rl.C.Deductible, rl.L.Visibility)
		}
	}
	// New suggestions of this evaluation (late rules only, see Evaluate): stored as suggested items
	// once the run commits. Register lines are counted above; an existing item of the key is in
	// c.Items already (counted above when suggested, decided otherwise).
	for _, d := range c.drafted {
		for _, it := range d.Suggest {
			if (it.Status != "" && it.Status != ItemSuggested) || !it.Category.IsWK() || it.PurchaseLineID != nil ||
				it.Person == nil || *it.Person != person {
				continue
			}
			if _, ok := c.origin(it.OriginKey); ok {
				continue
			}
			vis := scope.Household
			if it.Private {
				vis = scope.Private
			}
			add(it.Category, it.Amount, vis)
		}
	}
	return inside, onTop, priv
}

// PauschbetragView is one person's comparison of itemised Werbungskosten with the lump sum.
type PauschbetragView struct {
	UserID         uuid.UUID
	Confirmed      decimal.Decimal // confirmed WK items (union fees included while they are inside)
	Suggested      decimal.Decimal
	Commute        decimal.Decimal
	Homeoffice     decimal.Decimal
	Pauschbetrag   decimal.Decimal
	Beats          string // none | if_accepted | yes
	Gain           decimal.Decimal
	GainIfAccepted decimal.Decimal
	// UnionOnTop: suggested union fees outside the lump sum (2026 on), in GainIfAccepted only.
	UnionOnTop decimal.Decimal
	// Private: a private suggested item or line is counted (the finding is then private).
	Private bool
}

// Pauschbetrag compares each employed person's own Werbungskosten with the lump sum, now and with
// the suggestions accepted.
func (c *RuleContext) Pauschbetrag() []PauschbetragView {
	var out []PauschbetragView
	lump := c.Params.ArbeitnehmerPauschbetrag.Value
	for i, pi := range c.Input.Persons {
		r := c.Result.Persons[i]
		v := PauschbetragView{UserID: pi.UserID, Commute: r.Entfernung, Homeoffice: r.Homeoffice, Pauschbetrag: lump,
			Confirmed: r.WKActual.Sub(r.Entfernung).Sub(r.Homeoffice), Beats: "none"}
		v.Suggested, v.UnionOnTop, v.Private = c.suggestedWK(pi.UserID)
		switch {
		case r.WKActual.GreaterThan(lump):
			v.Beats = "yes"
		case r.WKActual.Add(v.Suggested).GreaterThan(lump):
			v.Beats = "if_accepted"
		}
		if pi.Gross.IsPositive() {
			if v.Beats == "yes" {
				v.Gain = decimal.Max(decimal.Zero, c.Worth(c.withoutItemisedWK(i)))
			}
			if v.Suggested.IsPositive() || v.UnionOnTop.IsPositive() {
				add, union := v.Suggested, v.UnionOnTop
				v.GainIfAccepted = decimal.Max(decimal.Zero, c.Saving(func(in *Input) {
					in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(add)
					in.Persons[i].UnionFees = in.Persons[i].UnionFees.Add(union)
				}))
			}
		}
		out = append(out, v)
	}
	return out
}

func rulePauschbetrag(c *RuleContext) []Draft {
	var out []Draft
	views := c.Pauschbetrag()
	for i, v := range views {
		pi := c.Input.Persons[i]
		if !pi.Gross.IsPositive() || (!v.Suggested.IsPositive() && !v.UnionOnTop.IsPositive() && !c.hasRegisterWK(pi.UserID)) {
			continue
		}
		actual := v.Confirmed.Add(v.Commute).Add(v.Homeoffice)
		variant := "below"
		switch v.Beats {
		case "yes":
			variant = "beats"
		case "if_accepted":
			variant = "beats_if_accepted"
		}
		// The tax effect of itemising is R012's and of the suggestions R013's: R016 explains, it
		// does not count the same euros a third time.
		out = append(out, Draft{Key: pi.UserID.String(), Variant: variant, Severity: SevInfo, Form: FormN,
			Person: uid(pi.UserID), Private: !c.shared || v.Private || c.privateRegisterWK(pi.UserID),
			Params: map[string]string{"person": c.Persons[i].DisplayName, "actual_eur": money(actual),
				"lump_eur": money(v.Pauschbetrag), "gap_eur": money(decimal.Max(decimal.Zero, v.Pauschbetrag.Sub(actual))),
				"suggested_eur": money(v.Suggested), "gain_eur": money(v.Gain), "gain_if_eur": money(v.GainIfAccepted)},
			Cites: []Citation{paramCite("Arbeitnehmer-Pauschbetrag", c.Params.ArbeitnehmerPauschbetrag)}})
	}
	return out
}

// privateRegisterWK reports a confirmed private register WK item of the person (its amount is in
// the "actual" sum the finding shows). Snapshot.Shared already covers it; kept explicit here.
func (c *RuleContext) privateRegisterWK(person uuid.UUID) bool {
	for _, it := range c.Items {
		if it.Category.IsWK() && it.Status == ItemConfirmed && it.PersonUserID != nil && *it.PersonUserID == person &&
			it.Visibility != scope.Household {
			return true
		}
	}
	return false
}

func (c *RuleContext) hasRegisterWK(person uuid.UUID) bool {
	for _, it := range c.Items {
		if it.PurchaseLineID != nil && it.Category.IsWK() && it.Status == ItemConfirmed && it.PersonUserID != nil &&
			*it.PersonUserID == person {
			return true
		}
	}
	return false
}

// --- R019: register hints (currency, estimates, orphans, unpaid, duplicates, year boundary) ---

func ruleRegisterHints(c *RuleContext) []Draft {
	var out []Draft
	year := c.Year.Year
	seenPurchase := map[string]bool{}
	add := func(key, variant string, p *Purchase, l *PurchaseLine, priv bool, extra map[string]string) {
		params := map[string]string{"merchant": truncate(p.Merchant, 80), "date": date(p.PaidOn)}
		if p.AmountEUR != nil {
			params["amount_eur"] = money(*p.AmountEUR)
		} else {
			params["amount"] = p.AmountOrig.StringFixed(2) + " " + p.Currency
		}
		if l != nil {
			params["line"] = truncate(l.Description, 80)
		}
		for k, v := range extra {
			params[k] = v
		}
		out = append(out, Draft{Key: key, Variant: variant, Severity: SevHint, Form: FormN, Private: priv, Params: params,
			Cites: purchaseCite(p)})
	}
	// Estimated lines per purchase: the order total less the priced items, split evenly over the
	// items without a price (buildLines) — the count and the split sum R019 names.
	items, split := map[uuid.UUID]int{}, map[uuid.UUID]decimal.Decimal{}
	for _, rl := range c.lines {
		if rl.L.AmountEstimated && !rl.L.AmountUser && rl.L.AmountEUR != nil {
			items[rl.P.ID]++
			split[rl.P.ID] = split[rl.P.ID].Add(*rl.L.AmountEUR)
		}
	}
	for _, rl := range c.lines {
		p, l, lc := rl.P, rl.L, rl.C
		// Only a line with a tax category needs its EUR amount: an unclassified one (classification
		// runs only for years the owner confirmed) is a dish, a hosting cent or a business
		// invoice as often as not (audit 2026-11: 119 of 127 hints were such noise).
		relevant := lc.Category != ""
		priv := l.Visibility != scope.Household
		if relevant && !rejectLike(l.Decision) && lc.Has(LineFlagNeedsFX) && p.Year == year {
			add("fx:"+l.ID.String(), "fx", p, &l, priv, nil)
		}
		if lc.Category == "" || rejectLike(l.Decision) {
			continue
		}
		if l.Decision == DecisionAccepted && lc.Has(LineFlagEstimated) && lc.TaxYear == year {
			// The receipt prints only the order total: the even split is an estimate, not the price
			// paid. The owner enters the invoice's price (Purchases, or plan_tax_purchases amount_eur).
			est := lc.Base
			if l.AmountEUR != nil {
				est = *l.AmountEUR // the split itself, before a refund
			}
			total := split[p.ID]
			if p.AmountEUR != nil {
				total = *p.AmountEUR
			}
			add("estimated:"+l.ID.String(), "estimated", p, &l, priv,
				map[string]string{"line_eur": money(est), "items": strconv.Itoa(max(items[p.ID], 1)),
					"total_eur": money(total), "split_eur": money(split[p.ID])})
		}
		if l.Decision == DecisionAccepted && lc.Has(LineFlagRefunded) && lc.TaxYear == year {
			add("refunded:"+l.ID.String(), "refunded_after_accept", p, &l, priv, nil)
		}
		if lc.Category.IsWK() && lc.Has(LineFlagYearBoundary) && lc.TaxYear == year && !lc.Has(LineFlagRefunded) {
			add("boundary:"+l.ID.String(), "year_boundary", p, &l, priv,
				map[string]string{"paid_year": strconv.Itoa(lc.PaidOn.Year()), "tax_year": strconv.Itoa(lc.TaxYear)})
		}
		if p.Year != year {
			continue
		}
		purchaseHint := func(variant string) {
			k := variant + ":" + p.ID.String()
			if !seenPurchase[k] {
				seenPurchase[k] = true
				add(k, variant, p, nil, p.Visibility != scope.Household, nil)
			}
		}
		switch p.Status {
		case PurchaseOrphaned:
			if l.Decision == DecisionAccepted {
				purchaseHint("orphaned")
			}
		case PurchaseUnpaid:
			purchaseHint("unpaid")
		case PurchasePossibleDuplicate:
			purchaseHint("possible_duplicate")
		}
		if lc.Has(LineFlagPaymentMismatch) {
			purchaseHint("payment_mismatch")
		}
	}
	out = append(out, acceptedDuplicates(c)...)
	for dup, kept := range c.dups {
		var it Item
		for _, x := range c.Items {
			if x.ID == dup {
				it = x
			}
		}
		out = append(out, Draft{Key: "duplicate:" + dup.String(), Variant: "duplicate_item", Severity: SevHint,
			Form: it.Category.Form(), Person: it.PersonUserID, Private: true,
			Params: map[string]string{"item": truncate(it.Description, 80), "amount_eur": money(it.Amount)},
			Cites: []Citation{evidenceCite(SubjectItem, dup, truncate(it.Description, 80)),
				evidenceCite(SubjectItem, kept, truncate(it.Description, 80))}})
	}
	slices.SortStableFunc(out, func(a, b Draft) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// --- R018: a refund booked a year after the purchase's tax year → negative adjustment ---

func ruleLateRefunds(c *RuleContext) []Draft {
	var out []Draft
	for _, rl := range c.lines {
		p, l, lc := rl.P, rl.L, rl.C
		if !lc.LateRefund.IsPositive() || l.Decision != DecisionAccepted || lc.TaxYear+1 != c.Year.Year ||
			lc.Category == "" || lc.Category.Is35a() {
			continue
		}
		// A linear asset is disposed or written down instead (§1.3), never corrected by an item.
		if lc.Method == DeprLinear {
			continue
		}
		amount := lc.LateRefund
		if lc.Category.IsWK() {
			amount = amount.Mul(lc.Share).Round(2)
		}
		if !amount.IsPositive() {
			continue
		}
		person := linePerson(*p, l, lc)
		if person != nil && c.personIndex(*person) < 0 {
			continue
		}
		priv := l.Visibility != scope.Household
		key := "refund:" + p.ID.String() + ":" + strconv.Itoa(l.LineNo)
		var ev []EvidenceRef
		for _, e := range purchaseEvidence(*p) {
			if e.Role == roleRefund {
				ev = append(ev, e)
			}
		}
		out = append(out, Draft{Key: key, Severity: SevHint, Form: lc.Category.Form(), Person: person, Private: priv,
			Params: map[string]string{"merchant": truncate(p.Merchant, 80), "line": truncate(l.Description, 80),
				"amount_eur": money(amount), "year": strconv.Itoa(lc.TaxYear)},
			Cites: purchaseCite(p),
			Suggest: []ItemDraft{{Person: person, Category: lc.Category, Description: truncate("Erstattung: "+lineDescription(*p, l, lc), 300),
				Amount: amount.Neg(), OriginKey: key, Evidence: ev, Private: priv, PurchaseLineID: uid(l.ID),
				Kz: categoryKz[lc.Category], Adjustment: true, Sync: true}}})
	}
	return out
}

// --- R032: donations from the register; above €300 a Zuwendungsbestätigung is needed ---

func ruleDonations(c *RuleContext) []Draft {
	var out []Draft
	limit := c.Params.SpendenNachweisGrenze.Value
	for _, rl := range c.lines {
		p, l, lc := rl.P, rl.L, rl.C
		if lc.Category != CatSpende || lc.TaxYear != c.Year.Year || rejectLike(l.Decision) || !lc.Suggestable(true) {
			continue
		}
		key := lineOriginKey(*p, l)
		priv := l.Visibility != scope.Household
		params := map[string]string{"payee": truncate(p.Merchant, 80), "amount_eur": money(lc.Base)}
		cites := append(purchaseCite(p), paramCite("Nachweisgrenze", c.Params.SpendenNachweisGrenze), lawCite(srcEStG10b))
		if lc.Base.GreaterThan(limit) && !hasDonationReceipt(c, p, lc.Base) {
			out = append(out, Draft{Key: key + ":receipt", Variant: "needs_receipt", Severity: SevWarn, Form: FormSonder,
				Person: linePerson(*p, l, lc), Private: priv, Params: params, Cites: cites})
		}
		if !c.pendingLine(rl, true) {
			continue
		}
		d := regLineDraft(rl)
		effect := c.Saving(func(in *Input) { in.Donations = in.Donations.Add(lc.Base) })
		out = append(out, Draft{Key: key, Severity: SevHint, Form: FormSonder, Person: d.Person, Effect: positive(effect),
			Private: priv || !c.shared, Params: params, Cites: cites, Suggest: []ItemDraft{d}})
	}
	return out
}

// hasDonationReceipt: a document member of the purchase, or a Zuwendungsbestätigung of the amount.
func hasDonationReceipt(c *RuleContext, p *Purchase, amount decimal.Decimal) bool {
	for _, m := range p.Members {
		if m.SubjectKind == memberDocument {
			return true
		}
	}
	for _, d := range c.Facts.Documents {
		if d.DocType == "spende" && d.Amount != nil && d.Amount.Equal(amount) {
			return true
		}
	}
	return false
}

// --- R040 (register part): §35a service lines; cash never counts, intermediaries need a check ---

func (c *RuleContext) register35a() []Draft {
	var out []Draft
	for _, rl := range c.lines {
		p, l, lc := rl.P, rl.L, rl.C
		if !lc.Category.Is35a() || lc.TaxYear != c.Year.Year || rejectLike(l.Decision) || !lc.Suggestable(true) ||
			c.nkCoversPurchase(p) { // a parsed Nebenkostenabrechnung: R080 (§9.34)
			continue
		}
		key := lineOriginKey(*p, l)
		priv := l.Visibility != scope.Household
		params := map[string]string{"payee": truncate(p.Merchant, 80), "amount_eur": money(lc.Base)}
		cites := append(purchaseCite(p), lawCite(srcEStG35aAbs5))
		if p.PaymentChannel == channelCash {
			out = append(out, Draft{Key: key, Variant: "cash", Severity: SevWarn, Form: FormHaushaltsnah,
				Private: priv, Params: params, Cites: cites})
			continue
		}
		if !c.pendingLine(rl, true) {
			continue
		}
		variant := "suggest"
		if lc.Has(LineFlagKlarnaCheck) {
			variant = "needs_check"
		}
		out = append(out, Draft{Key: key, Variant: variant, Severity: SevHint, Form: FormHaushaltsnah, Private: priv,
			Params: params, Cites: cites, Suggest: []ItemDraft{regLineDraft(rl)}})
	}
	return out
}
