package tax

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Grouping of source records into purchases (spec §1.1–§1.4), pure: the refresh loads the
// providers and the links, this file decides what is one purchase, its canonical fields and lines.

// Subject kinds of purchase members.
const (
	memberExtraction  = "mail_extraction"
	memberDocument    = "document"
	memberTransaction = "transaction"
)

// Member roles.
const (
	roleReceipt  = "receipt"
	roleOrder    = "order"
	roleInvoice  = "invoice"
	roleDocument = "document"
	rolePayment  = "payment"
	roleRefund   = "refund"
)

// Line sources.
const (
	lineSourceDocument    = "document"
	lineSourceOrder       = "order"
	lineSourceReceipt     = "receipt"
	lineSourceInvoice     = "invoice"
	lineSourceTransaction = "transaction"
	lineSourceWhole       = "whole"
)

// Payment channels.
const (
	channelBank      = "bank"
	channelCard      = "card"
	channelKlarna    = "klarna"
	channelPayPal    = "paypal"
	channelAmazonPay = "amazon_pay"
	channelApplePay  = "apple_pay"
	channelCash      = "cash"
	channelUnknown   = "unknown"
)

// Flags beyond the stored ones.
const (
	FlagPossibleDuplicate = "possible_duplicate"
	FlagInSubscription    = "in_subscription"
)

// paymentLink is one evidence_links row mail_extraction → transaction (role payment|refund), or
// document → transaction, visible in the caller's scope.
type paymentLink struct {
	FromKind   string // mail_extraction | document
	FromID     uuid.UUID
	TxID       uuid.UUID
	Role       string // payment | refund
	Visibility scope.Visibility
}

// groupInput is everything the grouping reads, all in the owner's scope.
type groupInput struct {
	Owner uuid.UUID
	Mail  []MailPurchase
	Docs  []DocumentPurchase
	// Outflows are the owner's bookings in the window plus linked bookings fetched by id.
	Outflows []Outflow
	Links    []paymentLink
	Matches  map[uuid.UUID]ReceiptMatch
	// Subs are subscriptions marked for Werbungskosten (§6.4): their charges are not purchases.
	Subs  []SubscriptionTax
	Prefs map[string]PurchasePref
	// FX holds the ECB fixings that convert a foreign total when no EUR booking gives the EUR
	// amount (§9.72); an empty table converts nothing.
	FX fxport.Table
}

// purchaseDraft is one purchase as the grouping derives it.
type purchaseDraft struct {
	Purchase Purchase
	Members  []PurchaseMember
	Lines    []lineDraft
	// Keys are the member subjects ("kind:id"), for the stable identity.
	Keys []EvidenceKey
	// refs are the extractions' order numbers (copies of one payment share them, §9.83).
	refs []string
}

// lineDraft is a line with the deterministic layer's input.
type lineDraft struct {
	Line PurchaseLine
	Rule ruleInput
}

type node struct {
	key  EvidenceKey
	mail *MailPurchase
	doc  *DocumentPurchase
	tx   *Outflow
	// storyNet: a booking a finance story nets against the purchase it joined (StoryOf); a
	// negative one is money handed back out of a reimbursement, no payment.
	storyNet bool
}

type unionFind struct{ parent []int }

func newUnionFind(n int) *unionFind {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	return &unionFind{parent: p}
}

func (u *unionFind) find(i int) int {
	for u.parent[i] != i {
		u.parent[i] = u.parent[u.parent[i]]
		i = u.parent[i]
	}
	return i
}

func (u *unionFind) union(a, b int) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[max(ra, rb)] = min(ra, rb)
	}
}

// strongOrderRef matches order references unique on their own (Amazon 123-1234567-1234567): they
// join across merchant spellings ("Amazon.de" vs "Amazon EU S.à r.l.").
var strongOrderRef = regexp.MustCompile(`^\d{3}-\d{7}-\d{7}$`)

var refundWords = regexp.MustCompile(`erstattung|gutschrift|storno|rueckerstattung|refund`)
var cancelWords = regexp.MustCompile(`stornierung|storniert|cancelled|canceled|cancellation`)

func normOrderRef(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(strings.TrimSpace(s)), ""))
}

// purchaseDocument reports whether a document may stand for a purchase: a receipt or invoice, or
// marked tax relevant in a purchase category. Insurance papers belong to the insurance register.
func purchaseDocument(d DocumentPurchase) bool {
	switch d.TaxCategory {
	case "Vorsorge", "Kapitalertraege":
		return false
	}
	switch d.DocType {
	case "receipt", "invoice":
		return true
	case "insurance", "contract", "payslip", "tax_notice", "broker_statement", "bank_letter":
		return false
	}
	switch d.TaxCategory {
	case "Werbungskosten", "Handwerkerleistung_35a", "haushaltsnahe_DL_35a", "Sonderausgaben", "Krankheitskosten":
		return true
	}
	return false
}

// excludedOutflow reports bookings that are never purchase members (§1.1 step 5): transfers,
// non-purchase categories, insurance premiums and intermediary settlements. A settlement a receipt
// is linked to is the exception (see the member loop in groupPurchases).
func excludedOutflow(o Outflow, linked bool) bool {
	if o.StoryNone || (o.StoryOf != uuid.Nil && o.Amount.IsNegative()) {
		return true // a loan, or money paid back for a purchase: no purchase of its own
	}
	if o.IsTransfer || categoryIn(o.CategoryKey, ignoredFinanceCategories) || isInsuranceCategory(o.CategoryKey) ||
		o.TaxTag == "vorsorge" || o.TaxTag == "kapital" || o.TaxTag == "kirchensteuer" {
		return true
	}
	if isInsurer(o.MerchantName, o.Name) {
		return true
	}
	// A debit naming only the intermediary (Amazon Payments, PayPal, a card issuer) is no purchase
	// of its own; once a receipt is linked to it, the link says which shop it paid and it is that
	// purchase's payment evidence (the amount stays the receipt's total).
	return !linked && o.Amount.IsNegative() && isIntermediarySettlement(o)
}

// groupPurchases builds the purchases of the input. Drafts come back sorted by paid_on, then by
// their first member, so the result is deterministic.
func groupPurchases(in groupInput) []purchaseDraft {
	var nodes []node
	index := map[EvidenceKey]int{}
	add := func(n node) {
		if _, ok := index[n.key]; ok {
			return
		}
		index[n.key] = len(nodes)
		nodes = append(nodes, n)
	}
	for i := range in.Mail {
		m := &in.Mail[i]
		if isInsurer(m.Merchant) {
			continue
		}
		add(node{key: EvidenceKey{Kind: memberExtraction, ID: m.ID}, mail: m})
	}
	for i := range in.Docs {
		d := &in.Docs[i]
		if !purchaseDocument(*d) || isInsurer(d.IssuerName) {
			continue
		}
		add(node{key: EvidenceKey{Kind: memberDocument, ID: d.ID}, doc: d})
	}
	// Payment links decide which bookings belong: a linked booking is a member even when it is
	// on the spouse's shared account (fetched by id); refund links attach refunds.
	linked := map[uuid.UUID]bool{}
	refundOf := map[uuid.UUID][]uuid.UUID{} // tx → extractions it refunds
	for _, l := range in.Links {
		linked[l.TxID] = true
		if l.Role == roleRefund {
			refundOf[l.TxID] = append(refundOf[l.TxID], l.FromID)
		}
	}
	// A refund or reimbursement a finance story nets against a purchase (StoryOf) joins that
	// purchase as its refund, whatever its category (income.reimbursement, transfers.people): the
	// money came back, so it is not deducted (§3c, §11 EStG). Money handed back out of such a
	// reimbursement (a negative StoryOf booking) joins it too and lowers the refund, as finance
	// nets it «with its sign». It counts once: a booking is one node, also when a receipt's refund
	// link names it too. When the story's purchase is no register purchase, the booking takes the
	// ordinary path (a receipt's refund link still attaches it).
	ordinary := func(o *Outflow) {
		if excludedOutflow(*o, linked[o.ID]) {
			return
		}
		if !o.Amount.IsNegative() && len(refundOf[o.ID]) == 0 {
			return // inflows count only as linked refunds
		}
		if !linked[o.ID] && o.OwnerID != in.Owner {
			return // a spouse's booking only through one of the owner's links
		}
		add(node{key: EvidenceKey{Kind: memberTransaction, ID: o.ID}, tx: o})
	}
	var storyRefunds []*Outflow
	for i := range in.Outflows {
		o := &in.Outflows[i]
		if o.StoryOf != uuid.Nil && !o.Amount.IsZero() && !o.IsTransfer && o.OwnerID == in.Owner {
			storyRefunds = append(storyRefunds, o)
			continue
		}
		ordinary(o)
	}
	var storyEdges [][2]int
	for _, o := range storyRefunds {
		anchor, ok := index[EvidenceKey{Kind: memberTransaction, ID: o.StoryOf}]
		if !ok || !nodes[anchor].tx.Amount.IsNegative() {
			ordinary(o) // the purchase is no register purchase (or outside the scan): nothing to net
			continue
		}
		add(node{key: EvidenceKey{Kind: memberTransaction, ID: o.ID}, tx: o, storyNet: true})
		storyEdges = append(storyEdges, [2]int{index[EvidenceKey{Kind: memberTransaction, ID: o.ID}], anchor})
	}

	uf := newUnionFind(len(nodes))
	for _, e := range storyEdges {
		uf.union(e[0], e[1])
	}
	linkVis := map[[2]uuid.UUID]scope.Visibility{}
	for _, l := range in.Links {
		a, okA := index[EvidenceKey{Kind: l.FromKind, ID: l.FromID}]
		b, okB := index[EvidenceKey{Kind: memberTransaction, ID: l.TxID}]
		if !okA || !okB {
			continue
		}
		linkVis[[2]uuid.UUID{l.FromID, l.TxID}] = l.Visibility
		if l.Role == rolePayment || l.Role == roleRefund {
			uf.union(a, b)
		}
	}
	byRef := map[string]int{}
	for i, n := range nodes {
		if n.mail == nil {
			continue
		}
		for _, d := range n.mail.DocumentIDs {
			if j, ok := index[EvidenceKey{Kind: memberDocument, ID: d}]; ok {
				uf.union(i, j)
			}
		}
		ref := normOrderRef(n.mail.OrderRef)
		if ref == "" {
			continue
		}
		key := brandKey(normMerchant(n.mail.Merchant)) + "|" + ref
		if strongOrderRef.MatchString(ref) {
			key = "|" + ref
		}
		if j, ok := byRef[key]; ok {
			uf.union(i, j)
		} else {
			byRef[key] = i
		}
	}

	comps := map[int][]int{}
	for i := range nodes {
		r := uf.find(i)
		comps[r] = append(comps[r], i)
	}
	unlinkedSources := unlinkedSourceIndex(nodes, comps)
	var out []purchaseDraft
	for _, idx := range comps {
		ns := make([]node, len(idx))
		for k, i := range idx {
			ns[k] = nodes[i]
		}
		d, ok := buildDraft(in, ns, linkVis, unlinkedSources)
		if ok {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b purchaseDraft) int {
		if c := a.Purchase.PaidOn.Compare(b.Purchase.PaidOn); c != 0 {
			return c
		}
		return strings.Compare(a.Keys[0].Kind+a.Keys[0].ID.String(), b.Keys[0].Kind+b.Keys[0].ID.String())
	})
	markCrossDuplicates(out)
	return out
}

// unlinkedSource is an extraction or document without a payment (the unlinked-duplicate guard).
type unlinkedSource struct {
	brand    string
	amount   decimal.Decimal
	currency string // the mail's or document's own currency ("" = EUR)
	date     time.Time
}

func unlinkedSourceIndex(nodes []node, comps map[int][]int) []unlinkedSource {
	var out []unlinkedSource
	for _, idx := range comps {
		hasTx := false
		for _, i := range idx {
			if nodes[i].tx != nil {
				hasTx = true
			}
		}
		if hasTx {
			continue
		}
		for _, i := range idx {
			n := nodes[i]
			switch {
			case n.mail != nil && n.mail.Total != nil && n.mail.Date != nil:
				out = append(out, unlinkedSource{brand: brandKey(normMerchant(n.mail.Merchant)), amount: n.mail.Total.Abs(),
					currency: n.mail.Currency, date: *n.mail.Date})
			case n.doc != nil && n.doc.Total != nil && n.doc.IssuedOn != nil:
				out = append(out, unlinkedSource{brand: brandKey(normMerchant(n.doc.IssuerName)), amount: n.doc.Total.Abs(),
					currency: n.doc.Currency, date: *n.doc.IssuedOn})
			}
		}
	}
	return out
}

// unit is one order (or a single receipt/invoice/document) inside a purchase, with its best total
// and line source.
type unit struct {
	ref      string
	mails    []*MailPurchase
	docs     []*DocumentPurchase
	total    *decimal.Decimal
	currency string
	source   string
	items    []PurchaseItem
	refs     []itemRef // where each item comes from (parallel to items)
	docVAT   *decimal.Decimal
}

// itemRef is a receipt line's origin: the mail extraction or document and the line's index there.
type itemRef struct {
	src uuid.UUID
	idx int
}

func refsOf(src uuid.UUID, n int) []itemRef {
	out := make([]itemRef, n)
	for i := range out {
		out[i] = itemRef{src: src, idx: i}
	}
	return out
}

func roleOfMail(kind string) string {
	switch kind {
	case "order":
		return roleOrder
	case "invoice":
		return roleInvoice
	}
	return roleReceipt
}

// isRefundMail reports a later extraction that refunds an order (a negative total or refund words).
func isRefundMail(m *MailPurchase) bool {
	if m.Total != nil && m.Total.IsNegative() {
		return true
	}
	t := fold(m.Merchant)
	for _, it := range m.Items {
		t += " " + fold(it.Desc)
	}
	return refundWords.MatchString(t)
}

func isCancelMail(m *MailPurchase) bool {
	t := fold(m.Merchant)
	for _, it := range m.Items {
		t += " " + fold(it.Desc)
	}
	return cancelWords.MatchString(t)
}

func earliest(ts ...*time.Time) *time.Time {
	var out *time.Time
	for _, t := range ts {
		if t != nil && (out == nil || t.Before(*out)) {
			v := *t
			out = &v
		}
	}
	return out
}

func dayOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// buildDraft derives one purchase from a component; ok is false when it is no purchase (a lone
// refund, a bank booking that is no candidate, nothing dated).
func buildDraft(in groupInput, ns []node, linkVis map[[2]uuid.UUID]scope.Visibility, unlinked []unlinkedSource) (purchaseDraft, bool) {
	var mails []*MailPurchase
	var docs []*DocumentPurchase
	var payments, refunds, givenBack []*Outflow
	var refundMails []*MailPurchase
	cancelled := false
	for _, n := range ns {
		switch {
		case n.mail != nil:
			switch {
			case isRefundMail(n.mail):
				refundMails = append(refundMails, n.mail)
			case isCancelMail(n.mail) && n.mail.Kind != "invoice":
				cancelled = true
				refundMails = append(refundMails, n.mail)
			default:
				mails = append(mails, n.mail)
			}
		case n.doc != nil:
			docs = append(docs, n.doc)
		case n.tx != nil:
			if n.storyNet && n.tx.Amount.IsNegative() {
				givenBack = append(givenBack, n.tx)
			} else if n.tx.Amount.IsNegative() {
				payments = append(payments, n.tx)
			} else {
				refunds = append(refunds, n.tx)
			}
		}
	}
	if len(mails) == 0 && len(docs) == 0 && len(payments) == 0 {
		return purchaseDraft{}, false
	}
	bankOnly := len(mails) == 0 && len(docs) == 0
	var p Purchase
	p.Status = PurchasePaid

	// Units: one per order ref (or per extraction/document without a ref).
	units := dropCopyUnits(buildUnits(mails, docs), in.Links, payments)

	// Merchant.
	merchant := ""
	for _, d := range docs {
		if merchant == "" {
			merchant = d.IssuerName
		}
	}
	for _, m := range mails {
		if merchant == "" {
			merchant = m.Merchant
		}
	}
	for _, o := range payments {
		if merchant == "" {
			merchant = firstNonEmpty(o.MerchantName, o.Name)
		}
	}
	merchant = clipRunes(firstNonEmpty(merchant, "?"), maxMerchantRunes)
	p.Merchant, p.MerchantNorm = merchant, normMerchant(merchant)

	// Dates.
	var srcDates, orderDates, delivered []*time.Time
	for _, m := range mails {
		srcDates = append(srcDates, m.Date)
		if m.Kind == "order" || m.Kind == "invoice" {
			orderDates = append(orderDates, m.Date)
		}
		delivered = append(delivered, m.DeliveredOn)
	}
	for _, d := range docs {
		srcDates = append(srcDates, d.IssuedOn)
		orderDates = append(orderDates, d.IssuedOn)
	}
	var payDates []*time.Time
	paymentsEUR := decimal.Zero
	allEUR := true
	for _, o := range payments {
		t := dayOnly(o.BookingDate)
		payDates = append(payDates, &t)
		paymentsEUR = paymentsEUR.Add(o.Amount.Abs())
		if o.Currency != "" && o.Currency != "EUR" {
			allEUR = false
		}
	}
	paid := earliest(payDates...)
	if paid == nil {
		paid = earliest(srcDates...)
	}
	if paid == nil {
		return purchaseDraft{}, false
	}
	p.PaidOn = dayOnly(*paid)
	p.PurchasedOn = earliest(srcDates...)
	var deliveredOn *time.Time
	for _, t := range delivered {
		if t != nil && (deliveredOn == nil || t.After(*deliveredOn)) {
			v := *t
			deliveredOn = &v
		}
	}
	acquired := deliveredOn
	if acquired == nil {
		acquired = earliest(orderDates...)
	}
	if acquired == nil {
		v := p.PaidOn
		acquired = &v
	}
	acq := dayOnly(*acquired)
	p.AcquiredOn = &acq
	if p.PurchasedOn != nil {
		v := dayOnly(*p.PurchasedOn)
		p.PurchasedOn = &v
	}
	p.Year = p.PaidOn.Year()
	// Items in another currency than their unit's total (a USD price list on an EUR charge, §9.83)
	// take their share of the total.
	for _, u := range units {
		foreignItemsFixed(in.FX, u, p.PaidOn)
	}

	// Amount.
	total := decimal.Zero
	currency := ""
	haveTotal := false
	for _, u := range units {
		if u.total == nil {
			continue
		}
		total = total.Add(u.total.Abs())
		haveTotal = true
		if currency == "" {
			currency = u.currency
		}
	}
	if !haveTotal {
		if len(payments) == 0 {
			return purchaseDraft{}, false // an order without a total or a payment: nothing to count
		}
		total, currency = paymentsEUR, firstNonEmpty(payments[0].Currency, "EUR")
	}
	currency = strings.ToUpper(firstNonEmpty(currency, "EUR"))
	if len(currency) != 3 {
		currency = "EUR"
	}
	p.AmountOrig, p.Currency = total.Round(2), currency

	// EUR (§1.4).
	switch {
	case currency == "EUR":
		v := p.AmountOrig
		p.AmountEUR = &v
	case len(payments) > 0 && allEUR:
		v := paymentsEUR.Round(2)
		p.AmountEUR, p.FXSource = &v, "booking"
	default:
		if v, q, ok := convertECB(in.FX, p.AmountOrig, currency, p.PaidOn); ok {
			day := q.Day
			p.AmountEUR, p.FXSource, p.FXRate, p.FXRateDay = &v, fxSourceECB, q.PerEUR, &day
		}
	}
	if p.AmountEUR == nil {
		p.Flags = append(p.Flags, FlagNeedsFX)
	} else {
		// Refunds. A refund mail counts in EUR: a foreign total converts (refundMailEUR); one that
		// cannot is left out rather than subtracted as euros.
		refunded := decimal.Zero
		for _, o := range refunds {
			refunded = refunded.Add(o.Amount.Abs())
		}
		for _, m := range refundMails {
			if m.Total != nil && len(refunds) == 0 && !cancelled {
				if v, ok := refundMailEUR(in.FX, p, m); ok {
					refunded = refunded.Add(v)
				}
			}
		}
		for _, o := range givenBack {
			refunded = refunded.Sub(o.Amount.Abs())
		}
		if refunded.IsNegative() {
			refunded = decimal.Zero
		}
		if refunded.GreaterThan(*p.AmountEUR) {
			refunded = *p.AmountEUR
		}
		p.RefundedEUR = refunded.Round(2)
	}

	// Payment status (§1.3) and channel.
	p.PaymentChannel = channelUnknown
	for _, o := range payments {
		switch o.AccountKind {
		case AccountCash:
			// A cash entry (§9.48): never a §35a payment (LineFlagCashPaid, R040 «cash»).
			if p.PaymentChannel != channelKlarna {
				p.PaymentChannel = channelCash
			}
		case AccountKlarna:
			p.PaymentChannel = channelKlarna
		case AccountCard:
			if p.PaymentChannel != channelKlarna {
				p.PaymentChannel = channelCard
			}
		default:
			if p.PaymentChannel == channelUnknown {
				p.PaymentChannel = channelBank
			}
		}
	}
	hint := ""
	for _, m := range mails {
		if m.PaymentHint != "" && hint == "" {
			hint = m.PaymentHint
		}
	}
	if c := channelOfHint(hint); c != "" && (p.PaymentChannel == channelUnknown || p.PaymentChannel == channelBank && c != channelBank) {
		p.PaymentChannel = c
	}
	if len(payments) == 0 && !bankOnly {
		status, method := matcherVerdict(in.Matches, mails)
		switch status {
		case MatchAwaiting:
			p.Status = PurchaseUnpaid
		case MatchPaidOther:
			switch method {
			case "cash":
				p.PaymentChannel = channelCash
			case "card":
				p.PaymentChannel = channelCard
			}
		default:
			p.Flags = append(p.Flags, FlagNoPaymentProof)
		}
		if cancelled {
			p.Status = PurchaseCancelled
		}
	}
	if len(payments) > 0 && p.AmountEUR != nil && currency == "EUR" && haveTotal {
		one := decimal.NewFromInt(1)
		if paymentsEUR.Sub(*p.AmountEUR).Abs().GreaterThan(one) &&
			paymentsEUR.Sub(p.AmountEUR.Sub(p.RefundedEUR)).Abs().GreaterThan(one) {
			p.Flags = append(p.Flags, FlagPaymentMismatch)
		}
	}
	// A refund booked in a later year than the payment reduces that later year (§11 EStG, R018):
	// the paid year keeps the full amount.
	lateRefund := false
	if p.RefundedEUR.IsPositive() {
		latest := time.Time{}
		for _, o := range refunds {
			if o.BookingDate.After(latest) {
				latest = o.BookingDate
			}
		}
		for _, m := range refundMails {
			if m.Date != nil && m.Date.After(latest) {
				latest = *m.Date
			}
		}
		if !latest.IsZero() && latest.Year() > p.PaidOn.Year() && latest.Year() > acq.Year() {
			lateRefund = true
			p.Flags = append(p.Flags, FlagLateRefund)
		}
	}
	if p.AmountEUR != nil && p.RefundedEUR.GreaterThanOrEqual(*p.AmountEUR) && p.AmountEUR.Sign() > 0 && !lateRefund {
		p.Status = PurchaseRefunded
	}
	if YearBoundary(p.PaidOn, acq) {
		p.Flags = append(p.Flags, FlagYearBoundary)
	}

	// Tags, finance categories and subscription coverage of the members.
	var tags []string
	inSub, union := false, false
	for _, o := range payments {
		if o.TaxTag != "" {
			tags = append(tags, o.TaxTag)
		}
		union = union || unionPayment(o)
	}
	for _, s := range in.Subs {
		if s.Kind != "werbungskosten" {
			continue
		}
		if subscriptionCovers(s, mails, payments, p) {
			inSub = true
			break
		}
	}
	if inSub {
		p.Flags = append(p.Flags, FlagInSubscription)
	}

	// Bank-only candidates (§1.2) and the unlinked-duplicate guard.
	if bankOnly {
		o := payments[0]
		if !bankCandidate(*o, p.MerchantNorm) && !inSub {
			return purchaseDraft{}, false
		}
		p.LineSource = lineSourceTransaction
		for _, u := range unlinked {
			if u.brand == brandKey(p.MerchantNorm) && unlinkedAmountMatches(in.FX, u, paymentsEUR) &&
				absDays(u.date, p.PaidOn) <= 10 {
				p.Status = PurchasePossibleDuplicate
				p.Flags = append(p.Flags, FlagPossibleDuplicate)
				break
			}
		}
	}

	// Members (sorted, with the visibility rule of §2.1).
	var members []PurchaseMember
	vis := scope.Household
	addMember := func(kind string, id uuid.UUID, role string, v scope.Visibility) {
		members = append(members, PurchaseMember{SubjectKind: kind, SubjectID: id, Role: role, Visibility: v})
		if v != scope.Household {
			vis = scope.Private
		}
	}
	for _, m := range mails {
		addMember(memberExtraction, m.ID, roleOfMail(m.Kind), m.Visibility)
	}
	for _, m := range refundMails {
		addMember(memberExtraction, m.ID, roleRefund, m.Visibility)
	}
	for _, d := range docs {
		addMember(memberDocument, d.ID, roleDocument, d.Visibility)
	}
	txVis := func(o *Outflow) scope.Visibility {
		if !o.Shared {
			return scope.Private
		}
		for k, lv := range linkVis {
			if k[1] == o.ID && lv != scope.Household {
				return scope.Private
			}
		}
		return scope.Household
	}
	for _, o := range payments {
		addMember(memberTransaction, o.ID, rolePayment, txVis(o))
	}
	for _, o := range refunds {
		addMember(memberTransaction, o.ID, roleRefund, txVis(o))
	}
	for _, o := range givenBack { // part of the refund (it lowers it)
		addMember(memberTransaction, o.ID, roleRefund, txVis(o))
	}
	slices.SortFunc(members, func(a, b PurchaseMember) int {
		return cmp.Or(strings.Compare(a.SubjectKind, b.SubjectKind), strings.Compare(a.Role, b.Role),
			strings.Compare(a.SubjectID.String(), b.SubjectID.String()))
	})
	p.Visibility = vis

	// Lines. A bank-only purchase paid by one split booking (finance §9.47) gets a line per part; on
	// a receipt's lines the split's tax tags reach the line the part was taken from.
	lines, refs, source := buildLines(p, units, payments, bankOnly)
	var lineTags map[int][]string
	if bankOnly && len(payments) == 1 && len(payments[0].Parts) > 0 && source == lineSourceTransaction {
		lines, lineTags = splitLines(p, payments[0])
	} else {
		lineTags = splitLineTags(lines, refs, payments)
	}
	p.LineSource = source
	var pref *PurchasePref
	if pr, ok := in.Prefs[p.MerchantNorm]; ok {
		pref = &pr
	}
	// Finance's categories of the payments (a split booking's line: its part's), for the telecom
	// class of a bill from a provider the merchant table does not know.
	var finCats []string
	for _, o := range payments {
		if o.CategoryKey != "" && !slices.Contains(finCats, o.CategoryKey) {
			finCats = append(finCats, o.CategoryKey)
		}
	}
	split := bankOnly && len(payments) == 1 && len(payments[0].Parts) == len(lines) && source == lineSourceTransaction
	drafts := make([]lineDraft, len(lines))
	for i, l := range lines {
		l.Visibility = vis
		lt := tags
		if extra := lineTags[i]; len(extra) > 0 {
			lt = append(slices.Clone(tags), extra...)
		}
		fc := finCats
		if split && len(payments[0].Parts) > 0 {
			fc = []string{payments[0].Parts[i].CategoryKey}
		}
		drafts[i] = lineDraft{Line: l, Rule: ruleInput{Pref: pref, TaxTags: lt, MerchantNorm: p.MerchantNorm,
			Desc: l.Description, LineNo: l.LineNo, InSubscription: inSub, Union: union, FinCategories: fc}}
	}
	slices.Sort(p.Flags)
	p.Flags = slices.Compact(p.Flags)

	keys := make([]EvidenceKey, len(members))
	for i, m := range members {
		keys[i] = EvidenceKey{Kind: m.SubjectKind, ID: m.SubjectID}
	}
	d := purchaseDraft{Purchase: p, Members: members, Lines: drafts, Keys: keys}
	for _, m := range mails {
		if r := normOrderRef(m.OrderRef); r != "" && !slices.Contains(d.refs, r) {
			d.refs = append(d.refs, r)
		}
	}
	d.Purchase.Fingerprint = fingerprint(d)
	return d, true
}

// buildUnits splits the extractions and documents into orders.
func buildUnits(mails []*MailPurchase, docs []*DocumentPurchase) []*unit {
	var units []*unit
	byRef := map[string]*unit{}
	for _, m := range mails {
		ref := normOrderRef(m.OrderRef)
		if ref != "" {
			if u, ok := byRef[ref]; ok {
				u.mails = append(u.mails, m)
				continue
			}
		}
		u := &unit{ref: ref, mails: []*MailPurchase{m}}
		units = append(units, u)
		if ref != "" {
			byRef[ref] = u
		}
	}
	for _, d := range docs {
		// A document joined through an email attachment belongs to that email's unit.
		var home *unit
		for _, u := range units {
			for _, m := range u.mails {
				if slices.Contains(m.DocumentIDs, d.ID) {
					home = u
				}
			}
		}
		if home == nil {
			home = &unit{}
			units = append(units, home)
		}
		home.docs = append(home.docs, d)
	}
	for _, u := range units {
		pickUnitSource(u)
	}
	return units
}

// dropCopyUnits keeps one unit of copies of the same purchase: units with the same total that are
// linked to the same payment bookings, those bookings adding up to that one total (a scan of a
// mailed receipt, an order and a shipping mail without an order number, a mail order and its
// invoice document — finance's duplicate pass shares the twin's booking). Their sum would count
// the purchase twice. The copies stay members; the unit with items (a document first) gives the
// total and the lines. Separate orders paid by one booking (it adds up to their sum) or by their
// own bookings stay apart.
func dropCopyUnits(units []*unit, links []paymentLink, payments []*Outflow) []*unit {
	if len(units) < 2 || len(payments) == 0 {
		return units
	}
	paid := map[uuid.UUID]*Outflow{}
	for _, o := range payments {
		paid[o.ID] = o
	}
	bySource := map[uuid.UUID][]uuid.UUID{}
	for _, l := range links {
		if l.Role == rolePayment && paid[l.TxID] != nil && !slices.Contains(bySource[l.FromID], l.TxID) {
			bySource[l.FromID] = append(bySource[l.FromID], l.TxID)
		}
	}
	bookings := func(u *unit) []uuid.UUID {
		var out []uuid.UUID
		add := func(id uuid.UUID) {
			for _, tx := range bySource[id] {
				if !slices.Contains(out, tx) {
					out = append(out, tx)
				}
			}
		}
		for _, m := range u.mails {
			add(m.ID)
		}
		for _, d := range u.docs {
			add(d.ID)
		}
		slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		return out
	}
	one := decimal.NewFromInt(1)
	richer := func(a, b *unit) bool { // a gives the purchase better lines than b
		ra := len(a.docs) > 0 && len(a.items) > 0
		rb := len(b.docs) > 0 && len(b.items) > 0
		if ra != rb {
			return ra
		}
		return len(a.items) > len(b.items)
	}
	keep := make([]*unit, 0, len(units))
	keys := make([][]uuid.UUID, 0, len(units))
	for _, u := range units {
		bs := bookings(u)
		dup := -1
		if u.total != nil && len(bs) > 0 {
			sum, sameCur := decimal.Zero, true
			for _, id := range bs {
				sum = sum.Add(paid[id].Amount.Abs())
				sameCur = sameCur && strings.EqualFold(firstNonEmpty(paid[id].Currency, "EUR"), firstNonEmpty(u.currency, "EUR"))
			}
			if sameCur && sum.Sub(*u.total).Abs().LessThanOrEqual(one) {
				for i, k := range keep {
					if k.total != nil && k.total.Sub(*u.total).Abs().LessThanOrEqual(one) &&
						strings.EqualFold(k.currency, u.currency) && slices.Equal(keys[i], bs) {
						dup = i
						break
					}
				}
			}
		}
		if dup < 0 {
			keep, keys = append(keep, u), append(keys, bs)
			continue
		}
		if richer(u, keep[dup]) {
			keep[dup] = u
		}
	}
	return keep
}

// pickUnitSource chooses the unit's total (document > invoice > receipt > order) and its line
// source (document items > order items > receipt/invoice items).
func pickUnitSource(u *unit) {
	byKind := func(kind string) []*MailPurchase {
		var out []*MailPurchase
		for _, m := range u.mails {
			if m.Kind == kind {
				out = append(out, m)
			}
		}
		return out
	}
	setTotal := func(t *decimal.Decimal, cur string) bool {
		if t == nil || u.total != nil {
			return u.total != nil
		}
		v := t.Abs()
		u.total, u.currency = &v, cur
		return true
	}
	// The same payment's invoice and receipt PDFs attached to one mail count once (§9.83).
	docs := distinctDocs(u)
	// Several documents (one invoice per marketplace seller): their sum is the total.
	if len(docs) > 1 {
		sum, ok := decimal.Zero, true
		for _, d := range docs {
			if d.Total == nil {
				ok = false
				break
			}
			sum = sum.Add(d.Total.Abs())
		}
		if ok {
			setTotal(&sum, docs[0].Currency)
		}
	} else if len(docs) == 1 {
		setTotal(docs[0].Total, docs[0].Currency)
	}
	for _, kind := range []string{"invoice", "receipt", "order"} {
		for _, m := range byKind(kind) {
			setTotal(m.Total, m.Currency)
		}
	}
	// Line source.
	var docItems []PurchaseItem
	var docRefs []itemRef
	for _, d := range docs {
		g := grossItems(d)
		docItems = append(docItems, g...)
		docRefs = append(docRefs, refsOf(d.ID, len(g))...)
	}
	if len(docItems) > 0 && (u.total == nil || len(docs) == 1 || itemsSum(docItems, u.total)) {
		u.items, u.refs, u.source = docItems, docRefs, lineSourceDocument
		if len(docs) == 1 && len(docs[0].VAT) == 1 {
			r := docs[0].VAT[0].Rate
			if r.GreaterThan(decimal.NewFromInt(1)) {
				r = r.Div(decimal.NewFromInt(100))
			}
			u.docVAT = &r
		}
		return
	}
	for _, kind := range []string{"order", "receipt", "invoice"} {
		for _, m := range byKind(kind) {
			if len(m.Items) > 0 {
				u.items, u.refs, u.source = m.Items, refsOf(m.ID, len(m.Items)), kind
				return
			}
		}
	}
	u.source = lineSourceWhole
}

// grossItems is the document's items with every net e-invoice line grossed up at its own VAT rate
// (or the document's only rate): the register, the §35a labour part and the Werbungskosten base
// are gross. A net line whose rate is unknown stays net and the difference line takes the VAT.
func grossItems(d *DocumentPurchase) []PurchaseItem {
	var docRate *decimal.Decimal
	if len(d.VAT) == 1 {
		r := d.VAT[0].Rate
		if r.GreaterThan(decimal.NewFromInt(1)) {
			r = r.Div(decimal.NewFromInt(100))
		}
		docRate = &r
	}
	netList := netPriceList(d, docRate)
	out := make([]PurchaseItem, len(d.Items))
	for i, it := range d.Items {
		out[i] = it
		if !(it.Net || netList) || it.Amount == nil {
			continue
		}
		rate := it.VATRate
		if rate == nil {
			rate = docRate
		}
		if rate == nil {
			continue
		}
		g := it.Amount.Mul(decimal.NewFromInt(1).Add(*rate)).Round(2)
		out[i].Amount, out[i].VATRate, out[i].Net = &g, rate, false
	}
	return out
}

// netPriceList reports a document of one VAT rate whose item amounts, none marked net, add up to
// its net amount (total less the VAT it states) and not to its total: a vendor invoice listing net
// prices with the VAT below them (§9.83). Its items are grossed up like marked net lines, so an
// employee's line carries the gross amount paid (Arbeitsmittel including VAT, R 9.12 LStR).
func netPriceList(d *DocumentPurchase, rate *decimal.Decimal) bool {
	if rate == nil || !rate.IsPositive() || d.Total == nil || len(d.Items) == 0 || !d.VAT[0].Amount.IsPositive() {
		return false
	}
	sum := decimal.Zero
	for _, it := range d.Items {
		if it.Amount == nil || it.Net || it.VATRate != nil && !it.VATRate.Equal(*rate) {
			return false
		}
		sum = sum.Add(*it.Amount)
	}
	two := decimal.RequireFromString("0.02")
	total := d.Total.Abs()
	return sum.Add(d.VAT[0].Amount.Abs()).Sub(total).Abs().LessThanOrEqual(two) && sum.Sub(total).Abs().GreaterThan(two)
}

// itemsSum reports whether the stated item amounts add up to total within 1 €.
func itemsSum(items []PurchaseItem, total *decimal.Decimal) bool {
	sum := decimal.Zero
	for _, it := range items {
		if it.Amount == nil {
			return false
		}
		sum = sum.Add(*it.Amount)
	}
	return sum.Sub(total.Abs()).Abs().LessThanOrEqual(decimal.NewFromInt(1))
}

// buildLines makes the purchase's lines: the units' items (line_no 1..n), the even split of a
// remainder over items without amounts, a difference line 999, or one whole-purchase line 0.
func buildLines(p Purchase, units []*unit, payments []*Outflow, bankOnly bool) ([]PurchaseLine, []itemRef, string) {
	type item struct {
		PurchaseItem
		vat *decimal.Decimal
		ref itemRef
	}
	var items []item
	source := ""
	for _, u := range units {
		for k, it := range u.items {
			if strings.TrimSpace(it.Desc) == "" {
				continue
			}
			v := it.VATRate
			if v == nil {
				v = u.docVAT
			}
			var ref itemRef
			if k < len(u.refs) {
				ref = u.refs[k]
			}
			items = append(items, item{PurchaseItem: it, vat: v, ref: ref})
		}
		if len(u.items) > 0 && source == "" {
			source = u.source
		}
	}
	if len(items) > maxItemLines {
		items = items[:maxItemLines]
	}
	eur := func(orig decimal.Decimal) *decimal.Decimal {
		if p.AmountEUR == nil {
			return nil
		}
		if p.Currency == "EUR" || p.AmountOrig.IsZero() {
			v := orig.Round(2)
			return &v
		}
		v := orig.Mul(*p.AmountEUR).Div(p.AmountOrig).Round(2)
		return &v
	}
	refundShare := func(lineEUR *decimal.Decimal) decimal.Decimal {
		if lineEUR == nil || p.AmountEUR == nil || p.AmountEUR.IsZero() || p.RefundedEUR.IsZero() || lineEUR.Sign() <= 0 {
			return decimal.Zero
		}
		return p.RefundedEUR.Mul(*lineEUR).Div(*p.AmountEUR).Round(2)
	}
	if len(items) == 0 {
		desc := p.Merchant
		switch {
		case bankOnly && len(payments) > 0:
			source = lineSourceTransaction
			desc = firstNonEmpty(payments[0].Purpose, payments[0].Name, p.Merchant)
		case len(units) > 0 && len(units[0].docs) > 0 && units[0].docs[0].Title != "":
			desc = units[0].docs[0].Title
			source = lineSourceWhole
		default:
			source = lineSourceWhole
		}
		desc = clipRunes(firstNonEmpty(desc, "?"), maxDescriptionRunes)
		amt := p.AmountOrig
		l := PurchaseLine{LineNo: 0, Description: desc, AmountOrig: &amt, AmountEUR: eur(amt),
			TextHash: lineTextHash(p.MerchantNorm, desc)}
		l.RefundedEUR = refundShare(l.AmountEUR)
		return []PurchaseLine{l}, nil, source
	}
	known, unknown := decimal.Zero, 0
	for _, it := range items {
		if it.Amount != nil {
			known = known.Add(*it.Amount)
		} else {
			unknown++
		}
	}
	var split decimal.Decimal
	if unknown > 0 {
		rest := p.AmountOrig.Sub(known)
		if rest.IsNegative() {
			rest = decimal.Zero
		}
		split = rest.Div(decimal.NewFromInt(int64(unknown))).Round(2)
	}
	out := make([]PurchaseLine, 0, len(items)+1)
	refs := make([]itemRef, len(items))
	sum := decimal.Zero
	for i, it := range items {
		refs[i] = it.ref
		desc := clipRunes(it.Desc, maxDescriptionRunes)
		l := PurchaseLine{LineNo: i + 1, Description: desc, TextHash: lineTextHash(p.MerchantNorm, desc), VATRate: it.vat}
		if it.vat != nil && (it.vat.IsNegative() || it.vat.GreaterThan(decimal.RequireFromString("0.27"))) {
			l.VATRate = nil
		}
		if it.Qty != nil && *it.Qty > 0 {
			q := decimal.NewFromFloat(*it.Qty).Round(3)
			if q.Sign() > 0 {
				l.Qty = &q
			}
		}
		amt := split
		if it.Amount != nil {
			amt = it.Amount.Round(2)
		} else {
			l.AmountEstimated = true
		}
		sum = sum.Add(amt)
		l.AmountOrig = &amt
		l.AmountEUR = eur(amt)
		l.RefundedEUR = refundShare(l.AmountEUR)
		// An e-invoice says which lines are work time: their (grossed-up) amount is the §35a labour part, a
		// material line has none (the classifier only fills a labour part still unknown, and the
		// owner's own figure survives the refresh).
		if it.Labour != nil && l.AmountEUR != nil {
			lab := decimal.Zero
			if *it.Labour {
				lab = *l.AmountEUR
			}
			l.LabourEUR = &lab
		}
		out = append(out, l)
	}
	if diff := p.AmountOrig.Sub(sum); diff.Abs().GreaterThan(decimal.NewFromInt(1)) {
		d := diff.Round(2)
		out = append(out, PurchaseLine{LineNo: differenceLineNo, Description: differenceDescription, AmountOrig: &d,
			AmountEUR: eur(d), TextHash: lineTextHash(p.MerchantNorm, differenceDescription)})
	}
	return out, refs, source
}

// splitLines makes a bank-only purchase's lines from its split booking's parts: the part's item name
// when it may appear on the purchase (the purchase is private, or the name is shared), else the
// booking's text and the part's category; the parts' tax tags go to their lines.
func splitLines(p Purchase, o *Outflow) ([]PurchaseLine, map[int][]string) {
	tags := map[int][]string{}
	out := make([]PurchaseLine, 0, len(o.Parts))
	for i, pt := range o.Parts {
		amt := pt.Amount.Neg().Round(2)
		desc := ""
		if pt.Label != "" && (p.Visibility != scope.Household || pt.LabelShared) {
			desc = pt.Label
		} else {
			desc = firstNonEmpty(o.Purpose, o.Name, p.Merchant, "?") + " · " + pt.CategoryKey
		}
		desc = clipRunes(desc, maxDescriptionRunes)
		l := PurchaseLine{LineNo: i + 1, Description: desc, AmountOrig: &amt, TextHash: lineTextHash(p.MerchantNorm, desc)}
		if p.AmountEUR != nil {
			if p.Currency == "EUR" || p.AmountOrig.IsZero() {
				l.AmountEUR = &amt
			} else {
				v := amt.Mul(*p.AmountEUR).Div(p.AmountOrig).Round(2)
				l.AmountEUR = &v
			}
		}
		if pt.TaxTag != "" {
			tags[i] = []string{pt.TaxTag}
		}
		out = append(out, l)
	}
	return out, tags
}

// splitLineTags gives each receipt line the tax tag of the split part taken from it (finance
// §9.47), so an Arbeitsmittel line of a mixed order is a Werbungskosten line and the rest of the
// order is not. A part names its line by the receipt and line index (refs: each line's origin),
// else (split by hand, or the purchase's lines come from another source of the same order) by its
// item name: the same text, or the line's start when the name was clipped («…»).
func splitLineTags(lines []PurchaseLine, refs []itemRef, payments []*Outflow) map[int][]string {
	byRef := map[itemRef]string{}
	byDesc := map[string]string{}
	var clipped []struct{ prefix, tag string }
	for _, o := range payments {
		for _, pt := range o.Parts {
			if pt.TaxTag == "" || pt.Remainder {
				continue
			}
			if pt.SourceID != uuid.Nil && pt.ItemIndex >= 0 {
				byRef[itemRef{src: pt.SourceID, idx: pt.ItemIndex}] = pt.TaxTag
			}
			d := normDesc(pt.Label)
			if d == "" {
				continue
			}
			if p, ok := strings.CutSuffix(d, "…"); ok && strings.TrimSpace(p) != "" {
				clipped = append(clipped, struct{ prefix, tag string }{strings.TrimSpace(p), pt.TaxTag})
				continue
			}
			byDesc[d] = pt.TaxTag
		}
	}
	if len(byRef) == 0 && len(byDesc) == 0 && len(clipped) == 0 {
		return nil
	}
	out := map[int][]string{}
	for i, l := range lines {
		if i < len(refs) && refs[i].src != uuid.Nil {
			if t, ok := byRef[refs[i]]; ok {
				out[i] = []string{t}
				continue
			}
		}
		d := normDesc(l.Description)
		if t, ok := byDesc[d]; ok {
			out[i] = []string{t}
			continue
		}
		for _, c := range clipped {
			if strings.HasPrefix(d, c.prefix) {
				out[i] = []string{c.tag}
				break
			}
		}
	}
	return out
}

func normDesc(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func channelOfHint(h string) string {
	switch h {
	case "paypal":
		return channelPayPal
	case "klarna":
		return channelKlarna
	case "amazon_pay":
		return channelAmazonPay
	case "apple_pay":
		return channelApplePay
	case "card":
		return channelCard
	case "cash":
		return channelCash
	case "direct_debit", "transfer":
		return channelBank
	}
	return ""
}

// matcherVerdict combines the verdicts of a purchase's extractions: paid somehow beats awaiting.
func matcherVerdict(ms map[uuid.UUID]ReceiptMatch, mails []*MailPurchase) (string, string) {
	status, method := "", ""
	for _, m := range mails {
		v, ok := ms[m.ID]
		if !ok {
			continue
		}
		switch v.Status {
		case MatchMatched:
			return MatchMatched, ""
		case MatchPaidOther:
			status, method = MatchPaidOther, v.PaidMethod
		case MatchUnmatched:
			if status != MatchPaidOther {
				status = MatchUnmatched
			}
		case MatchAwaiting:
			if status == "" {
				status = MatchAwaiting
			}
		}
	}
	return status, method
}

// subscriptionCovers reports whether a Werbungskosten subscription already counts this purchase:
// one of its charges is a member, or the merchant is the subscription's and the date in its year.
func subscriptionCovers(s SubscriptionTax, mails []*MailPurchase, payments []*Outflow, p Purchase) bool {
	for _, e := range s.Evidence {
		if e.Kind != memberTransaction {
			continue
		}
		for _, o := range payments {
			if o.ID == e.ID {
				return true
			}
		}
	}
	for _, id := range s.ExtractionIDs {
		for _, m := range mails {
			if m.ID == id {
				return true
			}
		}
	}
	// A same-brand receipt or invoice is the subscription's bill only when it is a telecom bill or
	// for one of the subscription's own amounts: a brand alone ("Amazon Web Services" vs an
	// Amazon.de laptop, Microsoft 365 vs a Surface) is not.
	if s.UserID == uuid.Nil || s.Name == "" || brandKey(normMerchant(s.Name)) != brandKey(p.MerchantNorm) {
		return false
	}
	if s.LastPaid != nil && p.PaidOn.Year() != s.LastPaid.Year() && p.PaidOn.After(s.LastPaid.AddDate(0, 0, 45)) {
		return false
	}
	if s.Category == "telecom" {
		return true
	}
	if p.AmountEUR == nil {
		return false
	}
	near := func(a decimal.Decimal) bool {
		return a.IsPositive() && p.AmountEUR.Sub(a).Abs().LessThanOrEqual(a.Mul(decimal.RequireFromString("0.02")))
	}
	if s.Monthly.IsPositive() && near(s.Monthly.Mul(decimal.NewFromInt(int64(max(s.PeriodMonths, 1))))) {
		return true
	}
	for _, c := range s.ChargeList {
		if near(c.Amount) {
			return true
		}
	}
	return false
}

// unionPayment reports a union fee booking: finance's work.union category, or a known union as
// the creditor of an uncategorised or work booking.
func unionPayment(o *Outflow) bool {
	if o.CategoryKey == "work.union" {
		return true
	}
	if o.CategoryKey != "" && o.CategoryKey != "uncategorized" && !categoryIn(o.CategoryKey, []string{"work"}) {
		return false
	}
	return UnionName(o.MerchantName) != "" || UnionName(o.Name) != ""
}

// bankCandidate reports whether a bare booking may be a purchase (§1.2). A phone or internet bill
// is one (class telekommunikation_20, R 9.1 Abs. 5 LStR); when its subscription is marked for
// Werbungskosten the bill is that subscription's (R014) and its line in_subscription.
func bankCandidate(o Outflow, merchantNorm string) bool {
	// A split booking (finance §9.47) is a candidate when one of its parts is.
	for _, pt := range o.Parts {
		if pt.CategoryKey != "" && bankCandidate(Outflow{CategoryKey: pt.CategoryKey, TaxTag: pt.TaxTag}, "") {
			return true
		}
	}
	if categoryIn(o.CategoryKey, telecomFinanceCategories) || categoryIn(o.CategoryKey, candidateFinanceCategories) || o.CategoryKey == "" || o.CategoryKey == "uncategorized" {
		return true
	}
	switch o.TaxTag {
	case "werbungskosten", "spende", "handwerker_35a", "haushaltsnah_35a", "krankheitskosten", "kinderbetreuung":
		return true
	}
	return merchantTableCandidate(merchantNorm)
}

// telecomFinanceCategories are finance's phone and internet keys (housing.internet is the one finance
// assigns to Telekom, Vodafone, O2, 1&1 and Congstar).
var telecomFinanceCategories = []string{"housing.internet", "telecom", "subscriptions.telecom"}

// unlinkedAmountMatches: an unlinked mail or document totals the bank-only booking's EUR amount —
// within 1 % in EUR; a foreign total converted at the ECB fixing of its day within 3 % (a card's
// FX markup is 1-2 %), so a USD invoice next to its EUR card charge is the same purchase.
func unlinkedAmountMatches(t fxport.Table, u unlinkedSource, paymentsEUR decimal.Decimal) bool {
	if fxport.IsEUR(u.currency) {
		return withinPct(u.amount, paymentsEUR, "0.01")
	}
	v, _, ok := convertECB(t, u.amount, u.currency, u.date)
	return ok && withinPct(v, paymentsEUR, "0.03")
}

// refundMailEUR is a refund mail's total in EUR: as is in EUR; a foreign total at the ECB fixing of
// the mail's day (the purchase's paid day without one), else at the purchase's own rate when it is
// in the purchase's currency; not ok otherwise.
func refundMailEUR(t fxport.Table, p Purchase, m *MailPurchase) (decimal.Decimal, bool) {
	total := m.Total.Abs()
	if fxport.IsEUR(m.Currency) {
		return total, true
	}
	on := p.PaidOn
	if m.Date != nil {
		on = *m.Date
	}
	if v, _, ok := convertECB(t, total, m.Currency, on); ok {
		return v, true
	}
	if p.AmountEUR != nil && !p.AmountOrig.IsZero() && fxport.Normalize(m.Currency) == p.Currency {
		return total.Mul(*p.AmountEUR).Div(p.AmountOrig).Round(2), true
	}
	return decimal.Zero, false
}

func withinPct(a, b decimal.Decimal, pct string) bool {
	if b.IsZero() {
		return a.IsZero()
	}
	return a.Sub(b).Abs().Div(b.Abs()).LessThanOrEqual(decimal.RequireFromString(pct))
}

func absDays(a, b time.Time) int {
	d := dayOnly(a).Sub(dayOnly(b)).Hours() / 24
	if d < 0 {
		d = -d
	}
	return int(d)
}

// fingerprint hashes what the refresh writes, so an unchanged purchase is skipped (T-IDEMP).
func fingerprint(d purchaseDraft) string {
	h := sha256.New()
	p := d.Purchase
	eur := "-"
	if p.AmountEUR != nil {
		eur = p.AmountEUR.String()
	}
	fmt.Fprintf(h, "v1|%s|%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s\n", p.Visibility, p.Year, p.Merchant,
		p.MerchantNorm, dateStr(p.PurchasedOn), dateStr(p.AcquiredOn), p.PaidOn.Format(time.DateOnly),
		p.AmountOrig.String(), p.Currency, eur, p.FXSource+fxStampKey(p), p.RefundedEUR.String(), p.PaymentChannel, p.Status,
		strings.Join(p.Flags, ","), p.LineSource)
	for _, m := range d.Members {
		fmt.Fprintf(h, "m|%s|%s|%s|%s\n", m.SubjectKind, m.SubjectID, m.Role, m.Visibility)
	}
	for _, l := range d.Lines {
		x := l.Line
		fmt.Fprintf(h, "l|%d|%s|%s|%s|%s|%t|%s|%s|%s|%s\n", x.LineNo, x.Description, decStr(x.Qty), decStr(x.AmountOrig),
			decStr(x.AmountEUR), x.AmountEstimated, decStr(x.VATRate), x.RefundedEUR.String(), x.TextHash, x.Visibility)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func dateStr(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Format(time.DateOnly)
}

func decStr(d *decimal.Decimal) string {
	if d == nil {
		return "-"
	}
	return d.String()
}
