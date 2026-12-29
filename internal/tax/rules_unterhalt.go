package tax

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules R085–R089 (roadmap #6 / T14 Unterhalt §33a Abs. 1, T17 Spenden; ARCHITECTURE.md §9.35):
//
//	R085 Unterhalt candidates: regular transfers to a private person abroad on the owner's accounts.
//	R086 Unterhalt result per supported household: the deductible amount, what blocks it, cash.
//	R087 Unterhalt checklist: Unterhaltserklärung, bank proof, Bedürftigkeit, Erwerbsobliegenheit.
//	R088 Spenden: donations found on the owner's accounts that are not in the return yet.
//	R089 Spenden above 300 € without a Zuwendungsbestätigung (§50 Abs. 4 EStDV).
//
// R085–R087 read only the viewer's own Unterhalt register (private rows; the spouse's snapshot has
// none) and are always private. The household return gets the amount only when the owner accepts
// it (AcceptUnterhalt). R088/R089 are private unless the booking is on a shared account.

func unterhaltRules() []Rule {
	return []Rule{
		{"R085", ruleUnterhaltCandidates},
		{"R086", ruleUnterhaltResult},
		{"R087", ruleUnterhaltChecklist},
		{"R088", ruleDonationsDetected},
		{"R089", ruleDonationReceipts},
	}
}

func init() {
	// R088 suggestions follow their bookings like the register's (pruned when no longer drafted).
	registerOrigins = append(registerOrigins, "rule:R088")
	for _, y := range []int{2025, 2026} {
		fieldsByYear[y] = append(slices.Clip(fieldsByYear[y]),
			field{FormUnterhalt, "unterhalt", "", "Abziehbare Unterhaltsaufwendungen (§33a Abs. 1, nach Höchstbetrag und Opfergrenze)", "EUR", false})
	}
}

// unterhalt adds the Anlage Unterhalt line per supporting person with an accepted amount.
func (b *sheetBuilder) unterhalt() {
	for _, p := range b.c.Persons {
		if b.hasPersonItems(p.UserID, CatUnterhalt) {
			b.addItems(FormUnterhalt, uid(p.UserID), "unterhalt", CatUnterhalt)
		}
	}
	if slices.ContainsFunc(b.c.Items, func(it Item) bool {
		return it.Category == CatUnterhalt && it.PersonUserID == nil && it.Status != ItemRejected
	}) {
		b.addItems(FormUnterhalt, nil, "unterhalt", CatUnterhalt)
	}
}

// unterhaltInput builds the calculation input from the viewer's register (ok = false without
// parameters for the year).
func (c *RuleContext) unterhaltInput(assume bool) (UnterhaltInput, bool) {
	up, ok := UnterhaltParamsFor(c.Year.Year)
	if !ok {
		return UnterhaltInput{}, false
	}
	f := c.Facts.Unterhalt
	in := UnterhaltInput{Year: c.Year.Year, Params: up, ANP: c.Params.ArbeitnehmerPauschbetrag.Value,
		Recipients: f.Recipients, Payments: f.Payments, Years: map[uuid.UUID]UnterhaltYear{},
		Married: c.couple(), Children: f.Settings.Children, Assume: assume}
	for _, y := range f.Years {
		in.Years[y.RecipientID] = y
	}
	in.NetIncome = c.unterhaltNet()
	return in, true
}

// unterhaltNet is the viewer's net income for the Opfergrenze: the owner's figure, else from the
// viewer's own wage data (nil when there is none).
func (c *RuleContext) unterhaltNet() *decimal.Decimal {
	if n := c.Facts.Unterhalt.Settings.NetIncomeEUR; n != nil {
		return n
	}
	i := c.personIndex(c.Viewer)
	if i < 0 || !c.Input.Persons[i].Gross.IsPositive() {
		return nil
	}
	net := unterhaltNetIncome(c.Input.Persons[i], c.Result.Persons[i])
	return &net
}

// UnterhaltResult is the viewer's §33a calculation (the amounts that may be moved into the return).
func (c *RuleContext) UnterhaltResult() (UnterhaltResult, bool) {
	in, ok := c.unterhaltInput(false)
	if !ok {
		return UnterhaltResult{}, false
	}
	return ComputeUnterhalt(in), true
}

// unterhaltSaving is the tax effect of deducting amount for the viewer.
func (c *RuleContext) unterhaltSaving(amount decimal.Decimal) decimal.Decimal {
	i := c.personIndex(c.Viewer)
	return c.Saving(func(in *Input) {
		if i >= 0 {
			in.Persons[i].Unterhalt = in.Persons[i].Unterhalt.Add(amount)
		} else {
			in.Unterhalt = in.Unterhalt.Add(amount)
		}
	})
}

// acceptedUnterhalt is the household item a group was moved into (nil = none). It is found through
// the members' year rows (accepted_item_id), not through the group's lead id: a person joining the
// household later must not make the same amount look unaccepted (a second item, double deduction).
func (c *RuleContext) acceptedUnterhalt(g UnterhaltGroup) *Item {
	for _, id := range c.unterhaltItemIDs(g) {
		for i, it := range c.Items {
			if it.ID == id && it.OwnerID == c.Viewer && it.Status != ItemRejected {
				return &c.Items[i]
			}
		}
	}
	return nil
}

// unterhaltItemIDs are the accepted items the group's year rows point at, in member order.
func (c *RuleContext) unterhaltItemIDs(g UnterhaltGroup) []uuid.UUID {
	var out []uuid.UUID
	for _, p := range g.Persons {
		for _, y := range c.Facts.Unterhalt.Years {
			if y.RecipientID == p.ID && y.AcceptedItemID != nil && !slices.Contains(out, *y.AcceptedItemID) {
				out = append(out, *y.AcceptedItemID)
			}
		}
	}
	return out
}

// unterhaltOriginKey is a fresh origin key of an accepted item (the item is tied to the group via the
// year rows, so the key only has to be unique).
func unterhaltOriginKey() string { return "unterhalt:" + uuid.NewString() }

func (c *RuleContext) viewerPtr() *uuid.UUID {
	if c.Viewer == uuid.Nil {
		return nil
	}
	return uid(c.Viewer)
}

func unterhaltCites(up UnterhaltParams, txs []uuid.UUID, label string) []Citation {
	cites := []Citation{lawCite(srcEStG33aAbs1), lawCite(srcBMFUnterhaltAusland), paramCite("Höchstbetrag", up.Hoechstbetrag)}
	for i, id := range txs {
		if i == 5 {
			break
		}
		cites = append(cites, evidenceCite(memberTransaction, id, label))
	}
	return cites
}

// --- R085: transfers to a private person abroad that may be Unterhalt ---

func ruleUnterhaltCandidates(c *RuleContext) []Draft {
	up, ok := UnterhaltParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	f := c.Facts.Unterhalt
	var out []Draft
	for _, r := range f.Recipients {
		if r.Status != RecipientCandidate {
			continue
		}
		var sum decimal.Decimal
		var txs []uuid.UUID
		n := 0
		for _, p := range f.Payments {
			if p.RecipientID == r.ID && p.BookingDate.Year() == c.Year.Year && !p.Excluded {
				sum, n = sum.Add(p.AmountEUR), n+1
				if p.TransactionID != nil {
					txs = append(txs, *p.TransactionID)
				}
			}
		}
		if n == 0 {
			continue
		}
		// Potential effect: the person as a parent who need not work, without own income or
		// assets, in the IBAN's country (½ when the country is unknown).
		hypo := r
		hypo.Status, hypo.Relation, hypo.Exemption = RecipientConfirmed, RelParent, ExemptDisability
		hypo.AssetsOK = ptr(true)
		hypo.HouseholdGroup, hypo.HouseholdSize = "", 0
		if hypo.Country == "" {
			hypo.Country = r.IBANCountry
		}
		if up.Laendergruppe(hypo.Country) == 0 && hypo.Laendergruppe == 0 {
			hypo.Laendergruppe = 3
		}
		in, _ := c.unterhaltInput(true)
		in.Recipients = []UnterhaltRecipient{hypo}
		in.NetIncome = c.unterhaltNet()
		est := ComputeUnterhalt(in).Total
		params := map[string]string{"label": r.Label, "n": strconv.Itoa(n), "amount_eur": money(sum),
			"where": recipientWhere(r), "potential_eur": money(est)}
		out = append(out, Draft{Key: "rcpt:" + r.ID.String(), Severity: SevHint, Form: FormUnterhalt, Person: c.viewerPtr(),
			Effect: positive(c.unterhaltSaving(est)), Private: true, Params: params,
			Cites: append(unterhaltCites(up, txs, r.Label), paramCite("Ländergruppe", Param{decimal.NewFromInt(int64(up.Laendergruppe(hypo.Country))),
				"group", up.LaendergruppenSource}))})
	}
	return out
}

// recipientWhere describes how the money went: "IBAN TR…1234" or the payment service.
func recipientWhere(r UnterhaltRecipient) string {
	if r.IBANCountry != "" {
		return "IBAN " + r.IBANCountry + "…" + r.IBANTail
	}
	if r.Service != "" {
		return serviceName(r.Service)
	}
	return "—"
}

func serviceName(key string) string {
	switch key {
	case "wise":
		return "Wise"
	case "western_union":
		return "Western Union"
	case "moneygram":
		return "MoneyGram"
	case "worldremit":
		return "WorldRemit"
	case "taptap_send":
		return "Taptap Send"
	case "korona":
		return "Korona Pay"
	}
	if key == "" {
		return ""
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

// --- R086: the §33a result per supported household ---

func ruleUnterhaltResult(c *RuleContext) []Draft {
	in, ok := c.unterhaltInput(false)
	if !ok {
		return nil
	}
	up := in.Params
	res := ComputeUnterhalt(in)
	assumeIn := in
	assumeIn.Assume = true
	potential := ComputeUnterhalt(assumeIn)
	names := map[uuid.UUID]string{}
	for _, r := range in.Recipients {
		names[r.ID] = r.Label
	}
	var out []Draft
	referenced := map[uuid.UUID]bool{}
	for _, g := range res.Groups {
		key := "group:" + g.Key.String()
		var labels []string
		for _, p := range g.Persons {
			labels = append(labels, names[p.ID])
		}
		params := map[string]string{"label": strings.Join(labels, ", "), "paid_eur": money(g.Paid),
			"lg": strconv.Itoa(g.Laendergruppe), "hoechst_eur": money(g.Hoechst), "amount_eur": money(g.Final)}
		cites := append(unterhaltCites(up, g.Transactions, params["label"]), lawCite(srcEStG33aAbs3),
			lawCite(up.LaendergruppenSource))
		base := Draft{Key: key, Form: FormUnterhalt, Person: c.viewerPtr(), Private: true, Params: params, Cites: cites}

		if g.Excluded.IsPositive() {
			d := base
			d.Key, d.Variant, d.Severity = key+":cash", "cash", SevWarn
			d.Params = map[string]string{"label": params["label"], "amount_eur": money(g.Excluded)}
			d.Cites = []Citation{lawCite(up.CashSource), lawCite(srcBMFUnterhaltAusland)}
			out = append(out, d)
		}
		blocked, pending := unterhaltReasons(g)
		acc := c.acceptedUnterhalt(g)
		if acc != nil {
			referenced[acc.ID] = true
		}
		switch {
		case g.Final.IsPositive() && (!g.Pending || acc != nil):
			if res.OpferCapped && res.OpferCap != nil {
				params["opfer_eur"], params["opfer_pct"] = money(*res.OpferCap), res.OpferPct.String()
				base.Cites = append(base.Cites, lawCite(srcBMFUnterhaltAllg))
			}
			if g.Pending {
				params["missing_ru"], params["missing_en"] = pendingNames(pending)
			}
			d := base
			switch {
			case acc != nil && acc.Amount.Equal(g.Final):
				d.Variant, d.Severity = "accepted", SevInfo
			case acc != nil:
				d.Variant, d.Severity = "changed", SevAction
				params["accepted_eur"] = money(acc.Amount)
				d.Effect = positive(c.unterhaltSaving(g.Final.Sub(acc.Amount)))
			default:
				d.Severity = SevHint
				if res.OpferCapped {
					d.Variant = "capped"
				}
				d.Effect = positive(c.unterhaltSaving(g.Final))
			}
			out = append(out, d)
		case g.Pending:
			pg, _ := potential.Group(g.Key)
			d := base
			d.Variant, d.Severity = "pending", SevWarn
			params["missing_ru"], params["missing_en"] = pendingNames(pending)
			params["potential_eur"] = money(pg.Final)
			d.Effect = positive(c.unterhaltSaving(pg.Final))
			out = append(out, d)
		case len(blocked) > 0:
			d := base
			d.Variant, d.Severity = "blocked_"+blocked[0], SevInfo
			if blocked[0] == "erwerb" {
				d.Severity = SevWarn
			}
			out = append(out, d)
		}
	}
	// An accepted amount no current household stands behind (the person was dismissed, removed or
	// moved to another household): it still sits in the joint return.
	var own, spouse bool
	for _, it := range c.Items {
		if it.Category != CatUnterhalt || it.Status == ItemRejected {
			continue
		}
		if it.OwnerID != c.Viewer {
			spouse = true
			continue
		}
		own = true
		if it.Origin != "rule:R086" || referenced[it.ID] {
			continue
		}
		out = append(out, Draft{Key: "item:" + it.ID.String(), Variant: "orphan", Severity: SevAction, Form: FormUnterhalt,
			Person: c.viewerPtr(), Private: true, Params: map[string]string{"amount_eur": money(it.Amount)},
			Cites: []Citation{lawCite(srcEStG33aAbs1)}})
	}
	// Both spouses moved an Unterhalt amount into the joint return: if they support the same person,
	// the Höchstbetrag applies once per person (§33a Abs. 1 S. 1; split only between taxpayers
	// assessed separately, S. 7). Only the amounts are visible to the viewer, never the spouse's
	// recipients, so this is a reminder to enter the spouse's payments as co-payments.
	if spouse && (own || res.Total.IsPositive()) {
		out = append(out, Draft{Key: "spouse", Variant: "spouse", Severity: SevHint, Form: FormUnterhalt,
			Person: c.viewerPtr(), Private: true, Params: map[string]string{},
			Cites: []Citation{lawCite(srcEStG33aAbs1), lawCite(srcBMFUnterhaltAllg)}})
	}
	return out
}

// unterhaltReasons lists why a group's persons are blocked and what is still missing.
func unterhaltReasons(g UnterhaltGroup) (blocked, pending []string) {
	for _, p := range g.Persons {
		switch p.State {
		case RecipBlocked:
			if !slices.Contains(blocked, p.Reason) {
				blocked = append(blocked, p.Reason)
			}
		case RecipPending:
			if !slices.Contains(pending, p.Reason) {
				pending = append(pending, p.Reason)
			}
		}
	}
	if g.NetMissing {
		pending = append(pending, "net_income")
	}
	return blocked, pending
}

// pendingNames are the missing answers in both languages.
func pendingNames(codes []string) (ru, en string) {
	names := map[string][2]string{
		"relation":   {"кем приходится получатель", "how the recipient is related"},
		"assets":     {"имущество получателя не больше 15 500 €?", "whether the recipient's assets are at most €15,500"},
		"country":    {"страна проживания (Ländergruppe)", "country of residence (Ländergruppe)"},
		"birth_year": {"год рождения или причина, почему получатель не работает", "year of birth or why the recipient does not work"},
		"net_income": {"ваш нетто-доход для Opfergrenze", "your net income for the Opfergrenze"},
	}
	var r, e []string
	for _, c := range codes {
		if n, ok := names[c]; ok {
			r, e = append(r, n[0]), append(e, n[1])
		}
	}
	return strings.Join(r, "; "), strings.Join(e, "; ")
}

// --- R087: the Unterhalt checklist (BMF Ausland Rn. 6–8, 12, 14) ---

// checklistItem is one proof the Finanzamt may ask for.
type checklistItem struct {
	key    string
	ru, en string
}

var unterhaltChecklist = []checklistItem{
	{"erklaerung", "двуязычная Unterhaltserklärung, подтверждённая Heimatbehörde (на каждого человека)",
		"bilingual Unterhaltserklärung confirmed by the Heimatbehörde (one per person)"},
	{"proof", "выписки/Buchungsbestätigungen с получателем — переводы только на его счёт",
		"bank statements naming the recipient — transfers to the recipient's own account only"},
	{"beduerftig", "доказательства Bedürftigkeit: доходы (Rentenbescheid и т. п.) и имущество ≤ 15 500 € с переводом на немецкий",
		"proof of need: income (Rentenbescheid etc.) and assets ≤ €15,500, with a German translation"},
	{"erwerb", "справка врача или иной документ, почему получатель не может работать (Erwerbsobliegenheit)",
		"a doctor's certificate or other proof why the recipient cannot work (Erwerbsobliegenheit)"},
}

// missingChecklist is what a recipient's year still lacks.
func missingChecklist(r UnterhaltRecipient, y UnterhaltYear) []checklistItem {
	var out []checklistItem
	for _, it := range unterhaltChecklist {
		switch it.key {
		case "erklaerung":
			if y.Erklaerung || y.ErklaerungDoc != nil {
				continue
			}
		case "proof":
			if y.Proof {
				continue
			}
		case "beduerftig":
			if y.Beduerftig {
				continue
			}
		case "erwerb":
			// Only when the person is below the Regelaltersgrenze and a reason was given.
			if y.ErwerbProof || r.Exemption == ExemptNone || r.Country == "DE" {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func ruleUnterhaltChecklist(c *RuleContext) []Draft {
	in, ok := c.unterhaltInput(false)
	if !ok {
		return nil
	}
	res := ComputeUnterhalt(in)
	byID := map[uuid.UUID]UnterhaltRecipient{}
	for _, r := range in.Recipients {
		byID[r.ID] = r
	}
	var out []Draft
	for _, g := range res.Groups {
		for _, p := range g.Persons {
			if p.State != RecipEligible || p.Months == 0 {
				continue
			}
			r := byID[p.ID]
			miss := missingChecklist(r, in.Years[p.ID])
			if len(miss) == 0 {
				continue
			}
			var ru, en []string
			for _, m := range miss {
				ru, en = append(ru, m.ru), append(en, m.en)
			}
			out = append(out, Draft{Key: "rcpt:" + p.ID.String(), Severity: SevWarn, Form: FormUnterhalt, Person: c.viewerPtr(),
				Private: true, Params: map[string]string{"label": r.Label, "n": strconv.Itoa(len(miss)),
					"missing_ru": strings.Join(ru, "; "), "missing_en": strings.Join(en, "; ")},
				Cites: []Citation{lawCite(srcBMFUnterhaltAusland), lawCite(srcEStR33a1)}})
		}
	}
	return out
}

// --- R088: donations on the owner's accounts not yet in the return ---

// donationCovered reports whether a booking is already in the return or the purchase register.
func (c *RuleContext) donationCovered(tx uuid.UUID) bool {
	for _, p := range c.Facts.Purchases {
		for _, m := range p.Members {
			if m.SubjectKind == memberTransaction && m.SubjectID == tx {
				return true
			}
		}
	}
	key := "transaction:" + tx.String()
	for _, it := range c.Items {
		if it.Origin != "rule:R088" && (it.DedupeKey == key || strings.HasPrefix(it.DedupeKey, key+"#")) {
			return true
		}
	}
	return false
}

func ruleDonationsDetected(c *RuleContext) []Draft {
	limit := c.Params.SpendenNachweisGrenze.Value
	var out []Draft
	for _, d := range c.Facts.Unterhalt.Donations {
		if d.Status != DonationDetected || d.BookingDate.Year() != c.Year.Year || c.donationCovered(d.TransactionID) {
			continue
		}
		priv := d.Visibility != scope.Household
		key := "transaction:" + d.TransactionID.String()
		variant := ""
		if d.AmountEUR.GreaterThan(limit) {
			variant = "large"
		}
		var person *uuid.UUID
		if priv {
			person = uid(d.OwnerID)
		}
		item := ItemDraft{Person: person, Category: CatSpende, Description: clipRunes("Spende: "+d.Payee, 300),
			Amount: d.AmountEUR, PaidOn: ptr(d.BookingDate), OriginKey: key, DedupeKey: key, Private: priv, Sync: true,
			Evidence: []EvidenceRef{{Kind: memberTransaction, ID: d.TransactionID, Role: rolePayment}}}
		effect := c.Saving(func(in *Input) { in.Donations = in.Donations.Add(d.AmountEUR) })
		out = append(out, Draft{Key: key, Variant: variant, Severity: SevHint, Form: FormSonder, Person: person,
			Effect: positive(effect), Private: priv || !c.shared,
			Params: map[string]string{"payee": truncate(d.Payee, 80), "amount_eur": money(d.AmountEUR), "date": date(d.BookingDate)},
			Cites: []Citation{lawCite(srcEStG10b), lawCite(srcEStDV50Nr2), paramCite("Nachweisgrenze", c.Params.SpendenNachweisGrenze),
				evidenceCite(memberTransaction, d.TransactionID, d.Payee)},
			Suggest: []ItemDraft{item}})
	}
	return out
}

// --- R089: a donation above 300 € needs the Zuwendungsbestätigung ---

// donationReceipt reports a Zuwendungsbestätigung document of the donation's amount (documents
// module). A donation from a shared account is answered only by a household document: the spouse's
// evaluation of the same household finding must see the same receipts, or the finding would flip
// and tell the spouse that the owner holds a private receipt.
func (c *RuleContext) donationReceipt(don Donation) bool {
	for _, d := range c.Facts.Documents {
		if d.DocType != "spende" || d.Amount == nil || d.Amount.Sub(don.AmountEUR).Abs().GreaterThan(dec("0.01")) {
			continue
		}
		if don.Visibility == scope.Household && d.Visibility != scope.Household {
			continue
		}
		return true
	}
	return false
}

// inPurchaseRegister reports a booking that is a member of a purchase (R032 handles its receipt).
func (c *RuleContext) inPurchaseRegister(tx uuid.UUID) bool {
	return slices.ContainsFunc(c.Facts.Purchases, func(p Purchase) bool {
		return slices.ContainsFunc(p.Members, func(m PurchaseMember) bool {
			return m.SubjectKind == memberTransaction && m.SubjectID == tx
		})
	})
}

// donationNeedsReceipt: a detected donation of the year above 300 € (§50 Abs. 4 S. 1 Nr. 2 EStDV)
// without a Zuwendungsbestätigung, not handled by the purchase register's R032. R089 and the to-do
// both use it, so a to-do never exists without its finding.
func (c *RuleContext) donationNeedsReceipt(d Donation) bool {
	return d.Status == DonationDetected && d.BookingDate.Year() == c.Year.Year &&
		d.AmountEUR.GreaterThan(c.Params.SpendenNachweisGrenze.Value) && !c.donationReceipt(d) &&
		!c.inPurchaseRegister(d.TransactionID)
}

func ruleDonationReceipts(c *RuleContext) []Draft {
	var out []Draft
	for _, d := range c.Facts.Unterhalt.Donations {
		if !c.donationNeedsReceipt(d) {
			continue
		}
		out = append(out, Draft{Key: "transaction:" + d.TransactionID.String(), Severity: SevWarn, Form: FormSonder,
			Person: uid(d.OwnerID), Private: d.Visibility != scope.Household,
			Params: map[string]string{"payee": truncate(d.Payee, 80), "amount_eur": money(d.AmountEUR), "date": date(d.BookingDate)},
			Cites:  []Citation{lawCite(srcEStDV50Nr2), lawCite(srcEStG10b), evidenceCite(memberTransaction, d.TransactionID, d.Payee)}})
	}
	return out
}

// unterhaltTaskDue is when the checklist and receipt to-dos are due: the year's filing deadline
// under the household's deadline rules, or nil once it has passed.
func unterhaltTaskDue(year int, today time.Time, rules region.DeadlineRules) *time.Time {
	for _, d := range DeadlinesWith(year, rules) {
		if d.Kind == DeadlineFiling && d.Due.After(today) {
			return ptr(d.Due)
		}
	}
	return nil
}
