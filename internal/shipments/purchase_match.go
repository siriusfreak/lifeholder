package shipments

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// mailOrderGroup is one order as several mails of it describe it (confirmation, shipping,
// delivery): the same order number, merged.
type mailOrderGroup struct {
	// id tells the groups apart; key is the order number's comparison key (refKey).
	id            string
	key           string
	ref           string
	merchant      string
	extractionIDs []uuid.UUID
	emailIDs      []uuid.UUID
	items         []mailport.PayableItem
	total         *decimal.Decimal
	currency      string
	orderedOn     time.Time
	documentID    *uuid.UUID
	garantie      int
}

// maxOrderItems bounds the items kept per order.
const maxOrderItems = 50

// shortRefLen: order numbers shorter than this (keys of 5–7 characters) may repeat across shops,
// so they merge only within one merchant.
const shortRefLen = 8

// sameMerchant reports whether two merchant spellings name one shop («Aladin Online GmbH» and
// «Aladin Shisha Shop»); an unknown merchant matches any.
func sameMerchant(a, b string) bool {
	wa, wb := merchantWords(a), merchantWords(b)
	return len(wa) == 0 || len(wb) == 0 || sharesWord(wa, wb)
}

// groupMailOrders merges the extractions of one order (oldest mail first: its date, extraction and
// merchant win; items, total and the invoice fill in from later mails).
func groupMailOrders(orders []mailport.MailOrder) []*mailOrderGroup {
	byKey := map[string][]*mailOrderGroup{}
	var out []*mailOrderGroup
	for _, o := range orders {
		key := refKey(o.OrderRef)
		ref := strings.TrimSpace(o.OrderRef)
		if key == "" || len(ref) > 64 {
			continue
		}
		var g *mailOrderGroup
		for _, c := range byKey[key] {
			if len(key) >= shortRefLen || sameMerchant(c.merchant, o.Merchant) {
				g = c
				break
			}
		}
		if g == nil {
			g = &mailOrderGroup{id: fmt.Sprintf("%s#%d", key, len(byKey[key])), key: key, ref: ref, orderedOn: o.OrderedOn,
				currency: o.Currency}
			byKey[key] = append(byKey[key], g)
			out = append(out, g)
		}
		g.extractionIDs = append(g.extractionIDs, o.ExtractionID)
		if o.EmailID != uuid.Nil {
			g.emailIDs = append(g.emailIDs, o.EmailID)
		}
		if g.merchant == "" {
			g.merchant = strings.TrimSpace(o.Merchant)
		}
		if o.OrderedOn.Before(g.orderedOn) {
			g.orderedOn = o.OrderedOn
		}
		for _, it := range o.Items {
			desc := strings.TrimSpace(it.Desc)
			if desc == "" || len(g.items) >= maxOrderItems || containsItem(g.items, desc) {
				continue
			}
			g.items = append(g.items, mailport.PayableItem{Desc: truncateRunes(desc, 200), Qty: it.Qty, Amount: it.Amount})
		}
		if g.total == nil && o.Total != nil {
			g.total, g.currency = o.Total, o.Currency
		}
		if g.documentID == nil && o.DocumentID != nil {
			g.documentID = o.DocumentID
		}
		g.garantie = max(g.garantie, o.GuaranteeMonths)
	}
	return out
}

func containsItem(items []mailport.PayableItem, desc string) bool {
	for _, it := range items {
		if strings.EqualFold(it.Desc, desc) {
			return true
		}
	}
	return false
}

// orderInfo is one of the caller's orders as the return and refund matching sees it.
type orderInfo struct {
	ID        uuid.UUID
	Shop      string
	Merchant  string
	Ref       string
	Total     *decimal.Decimal
	Currency  string
	OrderedOn *time.Time
	Items     []mailport.PayableItem
	// ExtractionIDs are the order's mail extractions (finance may have linked their refund).
	ExtractionIDs []uuid.UUID
}

func (o orderInfo) words() []string { return merchantWords(o.Merchant, ShopDisplayName(o.Shop)) }

// matchOrderForSignal finds the order a return mail is about: by its order number, else by the
// merchant and the article within 120 days before the mail (only a single best match).
func matchOrderForSignal(sig mailport.ReturnSignal, orders []*orderInfo) *orderInfo {
	if k := refKey(sig.OrderRef); k != "" {
		for _, o := range orders {
			if refKey(o.Ref) == k && (len(k) >= shortRefLen || sameMerchant(sig.Merchant, o.Merchant+" "+ShopDisplayName(o.Shop))) {
				return o
			}
		}
	}
	if sig.Item == "" {
		return nil
	}
	sw := merchantWords(sig.Merchant, sig.SenderDomain)
	var best *orderInfo
	bestScore, tie := 0, false
	for _, o := range orders {
		if o.OrderedOn == nil || o.OrderedOn.After(sig.ReceivedAt) || sig.ReceivedAt.Sub(*o.OrderedOn) > 120*24*time.Hour {
			continue
		}
		if !sharesWord(sw, o.words()) {
			continue
		}
		score := 0
		for _, it := range o.Items {
			score = max(score, itemOverlap(sig.Item, it.Desc))
		}
		if score < 2 && !(score == 1 && len(wordRe.FindAllString(sig.Item, -1)) == 1) {
			continue
		}
		switch {
		case score > bestScore:
			best, bestScore, tie = o, score, false
		case score == bestScore:
			tie = true
		}
	}
	if tie {
		return nil
	}
	return best
}

func sharesWord(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || (len(x) >= 5 && strings.HasPrefix(y, x)) || (len(y) >= 5 && strings.HasPrefix(x, y)) {
				return true
			}
		}
	}
	return false
}

// expectedRefund is what a return should bring back: the amount a mail states, else the returned
// article's price on the order, else the order's total when it has a single article.
func expectedRefund(stated *decimal.Decimal, item string, o *orderInfo) *decimal.Decimal {
	if stated != nil && stated.IsPositive() {
		return stated
	}
	if o == nil {
		return nil
	}
	if item != "" {
		var best *decimal.Decimal
		bestScore := 0
		for _, it := range o.Items {
			if it.Amount == nil || !it.Amount.IsPositive() {
				continue
			}
			if s := itemOverlap(item, it.Desc); s > bestScore {
				a := *it.Amount
				if it.Qty != nil && *it.Qty > 1 {
					a = a.Div(decimal.NewFromFloat(*it.Qty)).Round(2) // one of several
				}
				best, bestScore = &a, s
			}
		}
		if best != nil {
			return best
		}
	}
	if len(o.Items) <= 1 {
		if len(o.Items) == 1 && o.Items[0].Amount != nil && o.Items[0].Amount.IsPositive() {
			return o.Items[0].Amount
		}
		if o.Total != nil && o.Total.IsPositive() {
			return o.Total
		}
	}
	return nil
}

// refundPick is a credit chosen as a return's refund.
type refundPick struct {
	booking    finport.Booking
	confidence float64
}

// pickRefund looks for the credit that refunds a return on the caller's accounts (bank, PayPal,
// cards): a credit (not a transfer between own accounts) from the start of the return (3 days
// grace) to 30 days after it or after the refund mail, naming the order number (strong), or the
// merchant with the expected amount. Without an expected amount the merchant must be named and
// the credit may not exceed the order's total, and only a single such credit counts. used are
// credits other returns already took.
func pickRefund(r Return, o *orderInfo, credits []finport.Booking, used map[uuid.UUID]bool) (refundPick, bool) {
	anchor := region.Day(r.StartedOn)
	if r.RefundAnnouncedOn != nil && r.RefundAnnouncedOn.After(anchor) {
		anchor = region.Day(*r.RefundAnnouncedOn)
	}
	from := region.Day(r.StartedOn).AddDate(0, 0, -3)
	to := anchor.AddDate(0, 0, refundWindowDays)
	words := merchantWords(r.Merchant)
	ref := refKey(r.OrderRef)
	if o != nil {
		words = append(words, o.words()...)
		if ref == "" {
			ref = refKey(o.Ref)
		}
	}
	var total *decimal.Decimal
	if o != nil {
		total = o.Total
	}
	type cand struct {
		b      finport.Booking
		strong bool
		exact  bool
		dist   time.Duration
	}
	var cands []cand
	for _, b := range credits {
		day := region.Day(b.BookingDate)
		if !b.Amount.IsPositive() || b.IsTransfer || used[b.ID] || day.Before(from) || day.After(to) {
			continue
		}
		if b.Currency != "" && r.Currency != "" && b.Currency != r.Currency {
			continue
		}
		text := strings.ToLower(b.Name + " " + b.MerchantName + " " + b.MerchantKey + " " + b.Purpose)
		strong := ref != "" && strings.Contains(alnum(text), ref)
		named := sharesWord(words, merchantWords(text))
		exact := r.ExpectedAmount != nil && b.Amount.Sub(*r.ExpectedAmount).Abs().LessThanOrEqual(decimal.New(1, -2))
		switch {
		case strong:
		case named && exact:
		case named && r.ExpectedAmount == nil && (total == nil || b.Amount.LessThanOrEqual(total.Add(decimal.New(1, -2)))):
		default:
			continue
		}
		dist := day.Sub(anchor)
		if dist < 0 {
			dist = -dist
		}
		cands = append(cands, cand{b: b, strong: strong, exact: exact, dist: dist})
	}
	if len(cands) == 0 {
		return refundPick{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].strong != cands[j].strong {
			return cands[i].strong
		}
		if cands[i].exact != cands[j].exact {
			return cands[i].exact
		}
		return cands[i].dist < cands[j].dist
	})
	c := cands[0]
	if !c.strong && !c.exact {
		// Only the merchant: a single candidate, or it is a guess.
		if len(cands) > 1 {
			return refundPick{}, false
		}
		return refundPick{booking: c.b, confidence: 0.6}, true
	}
	if c.strong {
		return refundPick{booking: c.b, confidence: 0.95}, true
	}
	return refundPick{booking: c.b, confidence: 0.8}, true
}
