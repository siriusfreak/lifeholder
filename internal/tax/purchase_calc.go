package tax

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The tax view of the purchase register (spec §3.3, §7), pure: what a stored line deducts and in
// which year, which hints it carries, and how it becomes a tax item.

// Line flags shown in the Purchases view (API enum).
const (
	LineFlagNeedsFX           = "needs_fx"
	LineFlagEstimated         = "estimated"
	LineFlagRefunded          = "refunded"
	LineFlagUnpaid            = "unpaid"
	LineFlagKlarnaCheck       = "klarna_check"
	LineFlagLowConfidence     = "low_confidence"
	LineFlagNoPaymentProof    = "no_payment_proof"
	LineFlagPaymentMismatch   = "payment_mismatch"
	LineFlagYearBoundary      = "year_boundary"
	LineFlagPossibleDuplicate = "possible_duplicate"
	LineFlagInSubscription    = "in_subscription"
	// LineFlagCashPaid: a §35a line paid in cash, which never counts (§35a Abs. 5 S. 3); it can
	// still be accepted by hand (when the matcher is wrong), never in bulk or automatically.
	LineFlagCashPaid = "cash_paid"
)

// FlagLateRefund marks a purchase whose refund was booked in a later year than the payment: the
// paid year keeps the full amount and R018 corrects the refund year (§11 EStG).
const FlagLateRefund = "late_refund"

// lowConfidence is the classifier confidence below which a line is only listed as «uncertain».
var lowConfidence = decimal.RequireFromString("0.5")

// lineItemCategory maps a line category to the tax item category ("" = not deductible here).
func lineItemCategory(c LineCategory) Category {
	switch c {
	case LineArbeitsmittel:
		return CatArbeitsmittel
	case LineFortbildung:
		return CatFortbildung
	case LineGewerkschaft:
		return CatGewerkschaft
	case LineWKOther:
		return CatWKOther
	case LineSpende:
		return CatSpende
	case LineHaushaltsnah:
		return CatHaushaltsnah
	case LineHandwerker:
		return CatHandwerker
	case LineKrankheit:
		return CatKrankheit
	}
	return ""
}

// IsWK reports a Werbungskosten category (Anlage N).
func (c Category) IsWK() bool {
	return c == CatArbeitsmittel || c == CatFortbildung || c == CatGewerkschaft || c == CatWKOther
}

// categoryKz is the Kennzahl of the person-A column of an item category made from a register
// line, read with the category's form (spec §2.3).
var categoryKz = map[Category]string{
	CatArbeitsmittel: "320",
	CatFortbildung:   "330",
	CatGewerkschaft:  "310",
	CatWKOther:       "380",
}

// LineCalc is what one stored line means for the return.
type LineCalc struct {
	Category Category // "" = nothing to deduct (none, unclassified, insurance)
	// Base is the line's EUR amount after refunds (zero while the EUR amount is unknown).
	Base           decimal.Decimal
	KnownAmount    bool
	Method         string // depreciation method of a wk.* line ("" otherwise)
	Life           int    // months (linear only)
	Share          decimal.Decimal
	ShareDefault   bool // Share is the classifier's default, not the user's
	ConfirmWorkUse bool // the default 100 % needs the «≥ 90 % for work» confirmation
	PaidOn         time.Time
	AcquiredOn     time.Time
	TaxYear        int
	// Deductible is what the line deducts in TaxYear (the first AfA instalment for linear; the
	// labour cost for §35a).
	Deductible decimal.Decimal
	Labour     *decimal.Decimal
	Flags      []string
	// LateRefund is the refund booked a year after TaxYear (R018).
	LateRefund decimal.Decimal
	// The class rules over several lines (applyClassRules): FlatTelecom — a telekommunikation_20
	// line at the flat 20 %, CapCut what the 20 € monthly cap (all contracts of the person's month
	// together) took off it; TelecomItemised — a higher share the person set, which needs itemised
	// records and is not capped. AdviceYear is the person's steuerberatung total of the tax year
	// that decides between «in full» (≤ 100 €) and the 50 % default.
	FlatTelecom     bool
	CapCut          decimal.Decimal
	TelecomItemised bool
	AdviceYear      decimal.Decimal
	// CapFrom and CapMonths are the months a flat telecom bill covers (purchase_telecom.go: a
	// quarterly bill 3, an annual one 12; the paid month and 1 when the text says nothing); the
	// monthly cap applies to each of them. CapDraws is what the line took from each month's cap
	// (applyClassRules), so a subscription marked for Werbungskosten (R014) gets only the rest.
	CapFrom   time.Time
	CapMonths int
	CapDraws  []capDraw
}

// TelecomMonths are the "2006-01" keys of the months a flat telecom line covers.
func (c LineCalc) TelecomMonths() []string {
	from := c.CapFrom
	if from.IsZero() {
		from = time.Date(c.PaidOn.Year(), c.PaidOn.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return telecomMonthKeys(from, max(c.CapMonths, 1))
}

// Has reports a flag.
func (c LineCalc) Has(flag string) bool { return slices.Contains(c.Flags, flag) }

// excludedStatus reports a purchase that is not a deduction now (not paid, cancelled, refunded,
// or a bank-only candidate that may duplicate a receipt).
func excludedStatus(p Purchase) bool {
	switch p.Status {
	case PurchasePaid, PurchaseOrphaned:
		return false
	}
	return true
}

// calcLine computes a line's tax view. recurring: the merchant charges regularly (a SaaS plan:
// running costs in the payment year, never the 1-year rule).
func calcLine(p Purchase, l PurchaseLine, recurring bool, params Params) LineCalc {
	c := LineCalc{Category: lineItemCategory(l.Class.Category), Share: decimal.NewFromInt(1), PaidOn: p.PaidOn}
	c.AcquiredOn = p.PaidOn
	if p.AcquiredOn != nil && !p.AcquiredOn.IsZero() {
		c.AcquiredOn = *p.AcquiredOn
	}
	flag := func(f string) {
		if !slices.Contains(c.Flags, f) {
			c.Flags = append(c.Flags, f)
		}
	}
	late := slices.Contains(p.Flags, FlagLateRefund)
	if l.AmountEUR == nil {
		flag(LineFlagNeedsFX)
	} else {
		c.KnownAmount = true
		c.Base = *l.AmountEUR
		if !late {
			c.Base = c.Base.Sub(l.RefundedEUR)
		} else {
			c.LateRefund = l.RefundedEUR
		}
		if c.Base.Sign() <= 0 && l.AmountEUR.Sign() > 0 {
			flag(LineFlagRefunded)
			c.Base = decimal.Zero
		}
	}
	switch p.Status {
	case PurchaseRefunded:
		flag(LineFlagRefunded)
	case PurchaseUnpaid, PurchaseCancelled:
		flag(LineFlagUnpaid)
	case PurchasePossibleDuplicate:
		flag(LineFlagPossibleDuplicate)
	}
	if l.AmountEstimated && !l.AmountUser {
		flag(LineFlagEstimated)
	}
	for _, f := range p.Flags {
		switch f {
		case FlagNoPaymentProof:
			flag(LineFlagNoPaymentProof)
		case FlagPaymentMismatch:
			flag(LineFlagPaymentMismatch)
		case FlagPossibleDuplicate:
			flag(LineFlagPossibleDuplicate)
		}
	}
	if l.Class.Classifier == ruleSubscription {
		flag(LineFlagInSubscription)
	}
	if l.Class.Confidence != nil && l.Class.Classifier != classifierUser && l.Class.Confidence.LessThan(lowConfidence) &&
		c.Category != "" {
		flag(LineFlagLowConfidence)
	}
	c.TaxYear = c.PaidOn.Year()
	switch {
	case c.Category.IsWK():
		wp := wkClassParamsNear(c.PaidOn.Year())
		c.Share, c.ShareDefault, c.ConfirmWorkUse = defaultShare(l, c.Base, wp)
		if l.WorkShare != nil {
			c.Share, c.ShareDefault, c.ConfirmWorkUse = EffectiveWorkShare(*l.WorkShare), false, false
		}
		if l.Class.Subcategory == subTelecom && c.Category == CatWKOther {
			// At most the flat 20 % without records; a higher share is the person's itemised claim.
			c.FlatTelecom = c.Share.LessThanOrEqual(wp.TelecomFlatShare.Value)
			c.TelecomItemised = !c.FlatTelecom
			if c.FlatTelecom {
				c.CapFrom, c.CapMonths = billTelecomPeriod(p, l, c.PaidOn)
			}
		}
		in := DeprInput{Category: l.Class.Category, Subcategory: l.Class.Subcategory, AmountEUR: c.Base, Qty: l.Qty,
			VATRate: l.VATRate, Recurring: recurring, Override: l.Depreciation, UsefulLife: l.UsefulLifeMonth,
			PaidOn: c.PaidOn, AcquiredOn: c.AcquiredOn, WorkShare: c.Share}
		c.Method, c.Life = DepreciationMethod(in, params.ArbeitsmittelSofort.Value)
		c.TaxYear = LineTaxYear(c.Method, c.PaidOn, c.AcquiredOn)
		c.Deductible = DeductibleInYear(in, c.Method, c.Life, c.TaxYear)
		if c.FlatTelecom { // one bill alone never exceeds the cap of the months it covers
			c.Deductible, c.CapCut = capAt(c.Deductible, wp.TelecomMonthlyCap.Value.Mul(decimal.NewFromInt(int64(max(c.CapMonths, 1)))))
		}
		if c.Method != DeprImmediate && YearBoundary(c.PaidOn, c.AcquiredOn) {
			flag(LineFlagYearBoundary)
		}
	case c.Category.Is35a():
		if p.PaymentChannel == channelCash {
			flag(LineFlagCashPaid)
		}
		if p.PaymentChannel == channelKlarna || p.PaymentChannel == channelPayPal || p.PaymentChannel == channelAmazonPay ||
			slices.Contains(p.Flags, FlagNoPaymentProof) {
			flag(LineFlagKlarnaCheck)
		}
		if l.LabourEUR != nil {
			lab := decimal.Min(*l.LabourEUR, c.Base)
			c.Labour, c.Deductible = &lab, lab
		}
	case c.Category == CatSpende, c.Category == CatKrankheit:
		c.Deductible = c.Base
	}
	return c
}

// defaultShare is the work share pre-selected for a wk.* line (spec §3.3): tax advice in full up
// to 100 € (the year's total decides, applyClassRules) and half above, phone and internet at the
// flat 20 %, Arbeitsmittel by subcategory, the rest in full.
func defaultShare(l PurchaseLine, base decimal.Decimal, wp WKClassParams) (decimal.Decimal, bool, bool) {
	switch {
	case isSteuerberatung(l.Class.Subcategory):
		return adviceShare(base, wp), true, false
	case l.Class.Subcategory == subTelecom && l.Class.Category == LineWKOther:
		return wp.TelecomFlatShare.Value, true, false
	case l.Class.Category == LineArbeitsmittel:
		s, confirm := DefaultWorkShare(l.Class.Subcategory)
		return s, true, confirm
	}
	return decimal.NewFromInt(1), true, false
}

// adviceShare is the default share of mixed tax advice costs whose year total is total: in full up
// to the simplification limit, the mixed share above it (BMF 21.12.2007).
func adviceShare(total decimal.Decimal, wp WKClassParams) decimal.Decimal {
	if total.LessThanOrEqual(wp.AdviceSimplifyLimit.Value) {
		return decimal.NewFromInt(1)
	}
	return wp.AdviceMixedShare.Value
}

// capAt returns min(v, limit) and what the limit took off.
func capAt(v, limit decimal.Decimal) (decimal.Decimal, decimal.Decimal) {
	if v.GreaterThan(limit) {
		return limit, v.Sub(limit)
	}
	return v, decimal.Zero
}

// classCounts reports a line that takes part in a class rule over several lines: a known, paid,
// positive wk.other line that is not rejected, a duplicate, part of a subscription or refunded.
func classCounts(rl RegLine) bool {
	c := rl.C
	if c.Category != CatWKOther || !c.KnownAmount || !c.Base.IsPositive() || rejectLike(rl.L.Decision) {
		return false
	}
	for _, f := range []string{LineFlagNeedsFX, LineFlagRefunded, LineFlagUnpaid, LineFlagPossibleDuplicate, LineFlagInSubscription} {
		// A possible copy the person accepted is in the return: it shares the month's cap (§9.83).
		if c.Has(f) && !(f == LineFlagPossibleDuplicate && rl.L.Decision == DecisionAccepted) {
			return false
		}
	}
	return true
}

// classGroupClass reports whether a line's class is decided over several lines.
func classGroupClass(l PurchaseLine) bool {
	return l.Class.Category == LineWKOther && (l.Class.Subcategory == subTelecom || isSteuerberatung(l.Class.Subcategory))
}

// applyClassRules applies the class rules that look at more than one line, in place:
//   - telekommunikation_20: 20 % of each bill, at most 20 € a month for all of a person's contracts
//     of the calendar month together (R 9.1 Abs. 5 LStR; two overlapping contracts share the cap).
//     A bill covering several months (quarterly, annual) spreads its 20 % evenly over them and
//     draws on each month's cap. Accepted lines keep their part first (in the order they were
//     accepted), the pending ones follow by payment day, so accepting another bill never moves an
//     item already in the return.
//   - steuerberatung: the person's total of the tax year decides the default share — in full up to
//     100 €, 50 % above (BMF 21.12.2007); a share the person set stays.
//
// One pass over the lines plus a sort of the telecom ones: O(n log n).
func applyClassRules(rls []RegLine) {
	type key struct {
		person uuid.UUID
		period string
	}
	var telecom []int
	persons := map[int]uuid.UUID{}
	advice := map[key][]int{}
	var aOrder []key
	for i, rl := range rls {
		if !classGroupClass(rl.L) || !classCounts(rl) {
			continue
		}
		person := uuid.Nil
		if p := linePerson(*rl.P, rl.L, rl.C); p != nil {
			person = *p
		}
		switch {
		case rl.L.Class.Subcategory == subTelecom && rl.C.FlatTelecom:
			telecom = append(telecom, i)
			persons[i] = person
		case isSteuerberatung(rl.L.Class.Subcategory):
			k := key{person, strconv.Itoa(rl.C.TaxYear)}
			if _, ok := advice[k]; !ok {
				aOrder = append(aOrder, k)
			}
			advice[k] = append(advice[k], i)
		}
	}
	slices.SortStableFunc(telecom, func(a, b int) int { return compareCapOrder(rls[a], rls[b]) })
	left := map[key]decimal.Decimal{}
	for _, i := range telecom {
		c := &rls[i].C
		limit := wkClassParamsNear(c.PaidOn.Year()).TelecomMonthlyCap.Value
		want := c.Base.Mul(c.Share).Round(2)
		months := c.TelecomMonths()
		portion := want.Div(decimal.NewFromInt(int64(len(months)))).Round(2)
		rest, got := want, decimal.Zero
		c.CapDraws = make([]capDraw, 0, len(months))
		for j, m := range months {
			part := portion
			if j == len(months)-1 || part.GreaterThan(rest) {
				part = rest
			}
			rest = rest.Sub(part)
			k := key{persons[i], m}
			l, ok := left[k]
			if !ok {
				l = limit
			}
			g := decimal.Min(part, l)
			left[k] = l.Sub(g)
			got = got.Add(g)
			c.CapDraws = append(c.CapDraws, capDraw{Month: m, Got: g})
		}
		c.Deductible, c.CapCut = got, want.Sub(got)
	}
	for _, k := range aOrder {
		idx := advice[k]
		total := decimal.Zero
		for _, i := range idx {
			total = total.Add(rls[i].C.Base)
		}
		for _, i := range idx {
			c := &rls[i].C
			c.AdviceYear = total
			if !c.ShareDefault {
				continue
			}
			c.Share = adviceShare(total, wkClassParamsNear(c.TaxYear))
			c.Deductible = c.Base.Mul(c.Share).Round(2)
		}
	}
}

// compareCapOrder orders the lines sharing a monthly cap: accepted ones first by when they were
// accepted, then by payment day and id.
func compareCapOrder(a, b RegLine) int {
	aa, ba := a.L.Decision == DecisionAccepted, b.L.Decision == DecisionAccepted
	switch {
	case aa && !ba:
		return -1
	case ba && !aa:
		return 1
	case aa && ba:
		ad, bd := a.L.DecidedAt, b.L.DecidedAt
		switch {
		case ad != nil && bd == nil:
			return -1
		case ad == nil && bd != nil:
			return 1
		case ad != nil && !ad.Equal(*bd):
			return ad.Compare(*bd)
		}
	}
	if c := a.C.PaidOn.Compare(b.C.PaidOn); c != 0 {
		return c
	}
	return strings.Compare(a.L.ID.String(), b.L.ID.String())
}

// Suggestable reports a line rules may suggest and a bulk or automatic accept may take: a known,
// paid, positive amount of a deductible category that is not a duplicate, part of a subscription,
// uncertain or waiting for an EUR amount. klarnaOK lets §35a lines paid through an intermediary
// pass (a suggestion, never an automatic accept); a §35a line paid in cash passes only then too,
// so R040 can warn about it, and is never suggested.
func (c LineCalc) Suggestable(klarnaOK bool) bool {
	if c.Category == "" || !c.KnownAmount || !c.Base.IsPositive() {
		return false
	}
	// A §35a line whose labour part is known to be zero (the material of a craftsman's invoice)
	// earns no credit: nothing to suggest or accept in bulk.
	if c.Category.Is35a() && c.Labour != nil && !c.Labour.IsPositive() {
		return false
	}
	for _, f := range []string{LineFlagNeedsFX, LineFlagRefunded, LineFlagUnpaid, LineFlagPossibleDuplicate,
		LineFlagInSubscription, LineFlagLowConfidence} {
		if c.Has(f) {
			return false
		}
	}
	return klarnaOK || (!c.Has(LineFlagKlarnaCheck) && !c.Has(LineFlagCashPaid))
}

// rejectLike reports decisions that work as a reject.
func rejectLike(d LineDecision) bool {
	return d == DecisionRejected || d == DecisionPrivate || d == DecisionReimbursed
}

// paymentPrefix is the dedupe prefix of a purchase (I7): its earliest payment booking, else its
// primary receipt/invoice/order extraction, else its document.
func paymentPrefix(p Purchase) string {
	var tx, ext, doc string
	rank := map[string]int{roleReceipt: 0, roleInvoice: 1, roleOrder: 2}
	extRank := 99
	for _, m := range p.Members {
		switch {
		case m.SubjectKind == memberTransaction && m.Role == rolePayment:
			if tx == "" || m.SubjectID.String() < tx[len("transaction:"):] {
				tx = "transaction:" + m.SubjectID.String()
			}
		case m.SubjectKind == memberExtraction:
			if r, ok := rank[m.Role]; ok && r < extRank {
				ext, extRank = "extraction:"+m.SubjectID.String(), r
			}
		case m.SubjectKind == memberDocument && doc == "":
			doc = "document:" + m.SubjectID.String()
		}
	}
	switch {
	case tx != "":
		return tx
	case ext != "":
		return ext
	case doc != "":
		return doc
	}
	return "purchase:" + p.ID.String()
}

// paymentPrefixes are every payment key a purchase answers to: its dedupe prefix plus each payment
// booking, receipt and document (a split order paid by two debits, an item keyed before the bank
// match). The I7 checks compare these, not only the canonical prefix.
func paymentPrefixes(p Purchase) []string {
	out := []string{paymentPrefix(p)}
	add := func(k string) {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	for _, m := range p.Members {
		switch {
		case m.SubjectKind == memberTransaction && m.Role == rolePayment:
			add("transaction:" + m.SubjectID.String())
		case m.SubjectKind == memberExtraction, m.SubjectKind == memberDocument:
			add(m.SubjectKind + ":" + m.SubjectID.String())
		}
	}
	return out
}

// lineDedupeKey is the payment key of a line-level item.
func lineDedupeKey(p Purchase, l PurchaseLine) string {
	return paymentPrefix(p) + "#" + strconv.Itoa(l.LineNo)
}

// lineOriginKey is the rule source key of a line's item.
func lineOriginKey(p Purchase, l PurchaseLine) string {
	return "purchase:" + p.ID.String() + ":" + strconv.Itoa(l.LineNo)
}

// purchaseEvidence lists a purchase's members as evidence with their roles (spec §7 R013): mail
// receipts, orders and invoices, documents as invoice, bookings as payment or refund.
func purchaseEvidence(p Purchase) []EvidenceRef {
	out := make([]EvidenceRef, 0, len(p.Members))
	for _, m := range p.Members {
		role := m.Role
		switch m.SubjectKind {
		case memberDocument:
			role = roleInvoice
		case memberTransaction:
			if role != roleRefund {
				role = rolePayment
			}
		}
		out = append(out, EvidenceRef{Kind: m.SubjectKind, ID: m.SubjectID, Role: role})
	}
	return out
}

// lineDescription is an item's description: merchant, line text and the share when it is partial.
func lineDescription(p Purchase, l PurchaseLine, c LineCalc) string {
	desc := p.Merchant
	if l.Description != "" && l.Description != p.Merchant {
		desc += ": " + l.Description
	}
	if c.Category.IsWK() && c.Share.LessThan(decimal.NewFromInt(1)) {
		desc += " (" + c.Share.Mul(hundred).Round(0).String() + " %)"
	}
	return truncate(desc, 300)
}

// linePerson is whose return a line belongs to: the person chosen on the line, else the owner;
// household categories (donations of a shared line, §35a) have none.
func linePerson(p Purchase, l PurchaseLine, c LineCalc) *uuid.UUID {
	if c.Category.Is35a() || (c.Category == CatSpende && l.Visibility == scope.Household) {
		return nil
	}
	if c.Category == CatKrankheit {
		// §26a Abs. 2 S. 1 EStG: an außergewöhnliche Belastung belongs to the spouse who bore it
		// economically, the payer (the purchase's owner), not the patient chosen on the line.
		return uid(p.OwnerID)
	}
	if l.PersonUserID != nil {
		return l.PersonUserID
	}
	return uid(p.OwnerID)
}

// lineItem is the item a line makes in its tax year.
func lineItem(p Purchase, l PurchaseLine, c LineCalc) Item {
	it := Item{Category: c.Category, Description: lineDescription(p, l, c), DeductibleShare: decimal.NewFromInt(1),
		PaidOn: ptr(c.PaidOn), Origin: "rule:R013", OriginKey: lineOriginKey(p, l), PurchaseLineID: uid(l.ID),
		Kz: categoryKz[c.Category], DedupeKey: lineDedupeKey(p, l), Visibility: l.Visibility,
		PersonUserID: linePerson(p, l, c)}
	switch {
	case c.Category.IsWK():
		it.Amount = c.Deductible
		if c.Method != DeprImmediate {
			it.PaidOn = ptr(c.AcquiredOn)
		}
	case c.Category.Is35a():
		it.Origin, it.Amount, it.LabourAmount = "rule:R040", c.Base, c.Labour
	case c.Category == CatSpende:
		it.Origin, it.Amount = "rule:R032", c.Base
	case c.Category == CatKrankheit:
		// Medical data is private per person: a line's item never enters the household return by
		// itself; the owner moves a total (ShareMedical, §9.36).
		it.Origin, it.Amount, it.Visibility = "rule:"+ruleMedicalSummary, c.Base, scope.Private
	}
	return it
}

// purchaseRecurring returns the merchants with purchases in at least two different months: their
// cloud lines are running costs (§3.3).
func purchaseRecurring(ps []Purchase) map[string]bool {
	months := map[string]map[string]bool{}
	for _, p := range ps {
		if months[p.MerchantNorm] == nil {
			months[p.MerchantNorm] = map[string]bool{}
		}
		months[p.MerchantNorm][p.PaidOn.Format("2006-01")] = true
	}
	out := map[string]bool{}
	for m, set := range months {
		out[m] = len(set) >= 2
	}
	return out
}

// coveredPurchases are the purchases hidden in the viewer's scope because a richer purchase of the
// viewer holds the same booking (§6.4): a bank-only purchase of the spouse.
func coveredPurchases(ps []Purchase, viewer uuid.UUID) map[uuid.UUID]bool {
	own := map[uuid.UUID]bool{}
	for _, p := range ps {
		if p.OwnerID != viewer {
			continue
		}
		for _, m := range p.Members {
			if m.SubjectKind == memberTransaction {
				own[m.SubjectID] = true
			}
		}
	}
	out := map[uuid.UUID]bool{}
	for _, p := range ps {
		if p.OwnerID == viewer || p.LineSource != lineSourceTransaction {
			continue
		}
		for _, m := range p.Members {
			if m.SubjectKind == memberTransaction && own[m.SubjectID] {
				out[p.ID] = true
			}
		}
	}
	return out
}

// RegLine is a visible line of the register with its purchase and tax view.
type RegLine struct {
	P *Purchase
	L PurchaseLine
	C LineCalc
}

// registerLines computes the tax view of every visible line, skipping covered purchases.
func registerLines(ps []Purchase, viewer uuid.UUID, params Params) []RegLine {
	rec := purchaseRecurring(ps)
	covered := coveredPurchases(ps, viewer)
	var out []RegLine
	for i := range ps {
		p := &ps[i]
		if covered[p.ID] {
			continue
		}
		for _, l := range p.Lines {
			out = append(out, RegLine{P: p, L: l, C: calcLine(*p, l, rec[p.MerchantNorm], params)})
		}
	}
	applyClassRules(out)
	return out
}
