package prices

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SourceLine is one line of a receipt document.
type SourceLine struct {
	Desc   string
	Qty    *float64
	Amount *decimal.Decimal
	// Net: the amount is net (an e-invoice line); VATRate (percent) turns it gross.
	Net     bool
	VATRate *decimal.Decimal
}

// SourceDocument is a visible receipt or invoice document with line items.
type SourceDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Issuer     string
	Day        time.Time
	Currency   string
	Lines      []SourceLine
}

// Documents reads the documents module (consumer-owned port, adapted in main).
type Documents interface {
	ItemDocuments(ctx context.Context, s scope.Scope, since time.Time) ([]SourceDocument, error)
}

// Source kinds of an observation.
const (
	KindMail     = "mail_extraction"
	KindDocument = "document"
)

// Observation is one purchase of a product.
type Observation struct {
	Day        time.Time
	Merchant   string // as the receipt names it
	Shop       Shop   // the chain it collapses to («REWE Markt GmbH» → REWE)
	Desc       string
	Qty        decimal.Decimal
	UnitPrice  decimal.Decimal // per piece (or per qty unit the receipt printed)
	BasePrice  *decimal.Decimal
	BaseUnit   Unit
	LineTotal  decimal.Decimal
	SourceKind string
	SourceID   uuid.UUID
	Visibility scope.Visibility
	Mine       bool
	// Basket is GroupEveryday or GroupOther (basketOf: the payment's category, else the chain).
	Basket string
	// OrderRef is the order number the mail states ("" for documents and receipts without one).
	OrderRef string
	// till: a till receipt — a mail receipt (a shop sends one per purchase; an order's several
	// mails are orders, invoices and shipping notes), or a document of the everyday basket: two of
	// them are two shopping trips, never one purchase seen twice (dedupe).
	till bool
}

// Product groups: the two baskets of goods with a shelf price, and services.
const (
	GroupEveryday = "everyday" // groceries, drugstore, household (basket.go): the page's default
	GroupOther    = "other"    // every other product with a shelf price: «Прочее», apart
	GroupServices = "services" // subscriptions and digital services (§9.44: kept apart, never in the summary)
)

// Product is a product's history as the caller sees it.
type Product struct {
	Key       string
	Name      string // the last line's text, sentence case when printed in capitals
	Group     string
	Purchases int
	Shops     []string // the chains, in order of first purchase
	Last      Observation
	// Previous is the purchase before Last at the same shop (else at any shop); nil when Last is
	// the only one.
	Previous *Observation
	// ChangePct: how much dearer (positive) or cheaper Last is than Previous, per base unit when both
	// state a pack size, else per piece; nil without a previous purchase.
	ChangePct *decimal.Decimal
	// First is the purchase the period change is measured from: the first one in the period at
	// Last's shop, else the first at all (a price at another chain says little about this one).
	FirstPrice decimal.Decimal
	FirstDay   time.Time
	// PeriodChange: Last against First, percent, like ChangePct; nil with one purchase.
	PeriodChange *decimal.Decimal
	// Spend is what the caller paid for it in the period; YearlySpend that per twelve months.
	Spend       decimal.Decimal
	YearlySpend decimal.Decimal
	// Impact is PeriodChange applied to YearlySpend: about how many euros a year the change costs
	// (negative = saves); nil without a change.
	Impact       *decimal.Decimal
	Private      bool // every purchase is private (the caller's own unshared receipts)
	Observations []Observation
}

// Service computes the history.
type Service struct {
	mail  mailport.Payables
	docs  Documents
	pay   finport.PaymentCategories
	clock clock.Clock
}

// ErrInvalid is returned for bad input.
var ErrInvalid = errors.New("prices: invalid input")

// DefaultMonths is how far back the history reads by default.
const DefaultMonths = 24

// Filter narrows the product list.
type Filter struct {
	Query string
	// MinPurchases: products bought at least this often (default 2: repeated purchases).
	MinPurchases int
	Months       int
}

func (s *Service) since(months int) time.Time {
	if months <= 0 {
		months = DefaultMonths
	}
	n := s.clock.Now()
	return time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -months, 0)
}

// observations reads every line the caller sees since a day.
func (s *Service) observations(ctx context.Context, sc scope.Scope, since time.Time) ([]Observation, error) {
	var out []Observation
	attached := map[uuid.UUID]bool{}
	if s.mail != nil {
		ps, err := s.mail.Payables(ctx, sc, mailport.PayableFilter{Kinds: []string{mailport.PayableReceipt, mailport.PayableOrder,
			mailport.PayableInvoice}, IncludeNoTotal: true, From: since})
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			if p.Currency != "" && !strings.EqualFold(p.Currency, "EUR") {
				continue
			}
			day := p.Date()
			if day == nil {
				day = &p.CreatedAt
			}
			n := 0
			shop := shopOf(p.Merchant)
			for _, it := range p.Items {
				if o, ok := observe(it.Desc, it.Qty, it.Amount); ok {
					n++ // a line left out below is still this receipt's: its attachment is the same purchase
					if notRepeatable(shop, it.Desc) {
						continue
					}
					o.Day, o.Merchant, o.Shop, o.SourceKind, o.SourceID = *day, p.Merchant, shop, KindMail, p.ID
					o.Visibility, o.Mine = p.Visibility, p.OwnerID == sc.UserID
					o.OrderRef, o.till = strings.TrimSpace(p.OrderRef), p.Kind == mailport.PayableReceipt
					out = append(out, o)
				}
			}
			if n > 0 {
				// The attachment of a receipt mail is the same purchase: counted once, from the mail.
				for _, d := range p.Documents {
					attached[d.ID] = true
				}
			}
		}
	}
	if s.docs != nil {
		ds, err := s.docs.ItemDocuments(ctx, sc, since)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			if attached[d.ID] || (d.Currency != "" && !strings.EqualFold(d.Currency, "EUR")) {
				continue
			}
			shop := shopOf(d.Issuer)
			for _, l := range d.Lines {
				if notRepeatable(shop, l.Desc) {
					continue
				}
				amt := l.Amount
				if amt != nil && l.Net && l.VATRate != nil {
					g := amt.Mul(decimal.NewFromInt(100).Add(*l.VATRate)).Div(decimal.NewFromInt(100)).Round(2)
					amt = &g
				}
				if o, ok := observe(l.Desc, l.Qty, amt); ok {
					o.Day, o.Merchant, o.Shop, o.SourceKind, o.SourceID = d.Day, d.Issuer, shop, KindDocument, d.ID
					o.Visibility, o.Mine, o.till = d.Visibility, d.OwnerID == sc.UserID, shop.Everyday
					out = append(out, o)
				}
			}
		}
	}
	if err := s.baskets(ctx, sc, out); err != nil {
		return nil, err
	}
	return dedupe(out), nil
}

// baskets sorts each line into the everyday basket or «Прочее» (basketOf): by the category of the
// booking finance linked to its receipt as the payment, as the caller sees it, else by the chain.
func (s *Service) baskets(ctx context.Context, sc scope.Scope, obs []Observation) error {
	cats := map[uuid.UUID]string{}
	if s.pay != nil && len(obs) > 0 {
		seen := map[uuid.UUID]bool{}
		var ids []uuid.UUID
		for _, o := range obs {
			if !seen[o.SourceID] {
				seen[o.SourceID] = true
				ids = append(ids, o.SourceID)
			}
		}
		var err error
		if cats, err = s.pay.PaymentCategories(ctx, sc, ids); err != nil {
			return err
		}
	}
	for i := range obs {
		obs[i].Basket = basketOf(cats[obs[i].SourceID], obs[i].Shop)
		// A paper receipt paid as groceries (a bakery, a market stall) is a shopping trip too.
		if obs[i].SourceKind == KindDocument && obs[i].Basket == GroupEveryday {
			obs[i].till = true
		}
	}
	return nil
}

// observe turns one line into an observation (ok=false for fees, totals, refunds, unusable names).
func observe(desc string, qty *float64, amount *decimal.Decimal) (Observation, bool) {
	if amount == nil || !amount.IsPositive() || !isProduct(desc) {
		return Observation{}, false
	}
	if Normalize(desc) == "" {
		return Observation{}, false
	}
	q := decimal.NewFromInt(1)
	if qty != nil && *qty > 0 && *qty < 10000 {
		q = decimal.NewFromFloat(*qty)
	}
	o := Observation{Desc: strings.TrimSpace(desc), Qty: q, LineTotal: *amount, UnitPrice: amount.Div(q).Round(4)}
	if sz := parseSize(desc); sz != nil {
		bp := o.UnitPrice.Div(sz.Amount).Round(4)
		o.BasePrice, o.BaseUnit = &bp, sz.Unit
	}
	return o, true
}

// dupWindow is how far apart two sightings of one purchase may be: an order confirmation, the
// shipping mail and the invoice of one order arrive within days.
const dupWindow = 7 * 24 * time.Hour

// dedupe counts one purchase seen in several sources once, the earliest sighting. Another source
// (a mail and its document copy, the order, shipping and invoice mails of one order) is the same
// purchase when it names the same product at the same chain and
//   - states the same order number, or
//   - the same day and line total (a mail receipt and its scan), or
//   - the same unit price within dupWindow — unless both are till receipts (mail receipts, or
//     documents of the everyday basket: two shopping trips in a week buy the same milk at the same
//     price twice) or both state an order number and they differ (two orders).
//
// Two lines of one source are two purchases (a receipt may list a product twice).
func dedupe(obs []Observation) []Observation {
	sort.SliceStable(obs, func(i, j int) bool { return obs[i].Day.Before(obs[j].Day) })
	kept := map[string][]Observation{}
	out := obs[:0]
	for _, o := range obs {
		k := o.Shop.Key + "|" + Normalize(o.Desc)
		dup := false
		for _, e := range kept[k] {
			if sameSighting(e, o) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		kept[k] = append(kept[k], o)
		out = append(out, o)
	}
	return out
}

// sameSighting says whether b (not earlier than a, same chain and product) is a's purchase again.
func sameSighting(a, b Observation) bool {
	if a.SourceID == b.SourceID {
		return false
	}
	if a.OrderRef != "" && b.OrderRef != "" {
		return strings.EqualFold(a.OrderRef, b.OrderRef)
	}
	if a.Day.Equal(b.Day) && a.LineTotal.Equal(b.LineTotal) {
		return true
	}
	if a.till && b.till {
		return false
	}
	return b.Day.Sub(a.Day) <= dupWindow && a.UnitPrice.Round(2).Equal(b.UnitPrice.Round(2))
}

// comparable is the price two purchases compare on: per base unit when both state a size of the
// same unit, else per piece.
func comparable(a, b Observation) (decimal.Decimal, decimal.Decimal) {
	if a.BasePrice != nil && b.BasePrice != nil && a.BaseUnit == b.BaseUnit {
		return *a.BasePrice, *b.BasePrice
	}
	return a.UnitPrice, b.UnitPrice
}

func pct(now, before decimal.Decimal) *decimal.Decimal {
	if !before.IsPositive() {
		return nil
	}
	v := now.Sub(before).Div(before).Mul(decimal.NewFromInt(100)).Round(1)
	return &v
}

// window is the period a list covers: from the first day of the month `months` back to today.
type window struct {
	from, to time.Time
	months   int
}

func (s *Service) window(months int) window {
	if months <= 0 {
		months = DefaultMonths
	}
	return window{from: s.since(months), to: s.clock.Now(), months: months}
}

// products groups observations by product key, oldest purchase first in each.
func products(obs []Observation, w window) []Product {
	by := map[string][]Observation{}
	for _, o := range obs {
		k := Normalize(o.Desc)
		by[k] = append(by[k], o)
	}
	out := make([]Product, 0, len(by))
	for k, os := range by {
		sort.SliceStable(os, func(i, j int) bool { return os[i].Day.Before(os[j].Day) })
		p := Product{Key: k, Purchases: len(os), Observations: os, Private: true, Group: GroupOther}
		shops := map[string]bool{}
		everyday := 0
		for _, o := range os {
			if o.Basket == GroupEveryday {
				everyday++
			}
			if o.Visibility == scope.Household {
				p.Private = false
			}
			if !shops[o.Shop.Key] {
				shops[o.Shop.Key] = true
				p.Shops = append(p.Shops, o.Shop.Name)
			}
			p.Spend = p.Spend.Add(o.LineTotal)
		}
		p.Last = os[len(os)-1]
		p.Name = displayName(p.Last.Desc)
		// A product is in the basket most of its purchases are (ties: everyday — milk bought at a
		// supermarket and once at a kiosk is still groceries).
		switch {
		case isService(p.Last.Shop, p.Last.Desc):
			p.Group = GroupServices
		case everyday*2 >= len(os):
			p.Group = GroupEveryday
		}
		first := 0
		for i, o := range os {
			if o.Shop.Key == p.Last.Shop.Key {
				first = i
				break
			}
		}
		if first == len(os)-1 {
			first = 0 // bought there only once: measured from the first purchase anywhere
		}
		p.FirstPrice, p.FirstDay = os[first].UnitPrice, os[first].Day
		// What the period's spend comes to per year (the window, not the product's own history:
		// a product first bought last month is not bought twelve times as often).
		months := decimal.NewFromInt(int64(w.months))
		p.YearlySpend = p.Spend.Mul(decimal.NewFromInt(12)).Div(months).Round(2)
		if len(os) > 1 {
			prev := -1
			for i := len(os) - 2; i >= 0; i-- {
				if os[i].Shop.Key == p.Last.Shop.Key {
					prev = i
					break
				}
			}
			if prev < 0 {
				prev = len(os) - 2
			}
			pv := os[prev]
			p.Previous = &pv
			a, b := comparable(p.Last, pv)
			p.ChangePct = pct(a, b)
			a, b = comparable(p.Last, os[first])
			p.PeriodChange = pct(a, b)
			if p.PeriodChange != nil {
				v := p.YearlySpend.Mul(*p.PeriodChange).Div(decimal.NewFromInt(100)).Round(2)
				p.Impact = &v
			}
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Last.Day.Equal(out[j].Last.Day) {
			return out[i].Last.Day.After(out[j].Last.Day)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Movement is how a product's price moved over the period: beyond ±Threshold percent it rose or
// fell, within it it held (a rounding cent on a 1 € item is no price change).
const (
	MovedUp   = "up"
	MovedDown = "down"
	MovedSame = "same"
)

// Threshold is the percent a price must move to count as a change (the web's grey chip agrees).
var Threshold = decimal.NewFromInt(1)

// Moved classifies a product's period change.
func (p Product) Moved() string {
	switch {
	case p.PeriodChange == nil:
		return MovedSame
	case p.PeriodChange.GreaterThan(Threshold):
		return MovedUp
	case p.PeriodChange.LessThan(Threshold.Neg()):
		return MovedDown
	}
	return MovedSame
}

// MinBasket is how many everyday products the inflation needs: with fewer, one product's price
// moves it, and the page says «мало данных» with the count instead.
const MinBasket = 10

// Summary is the period at a glance for one group of goods (everyday or other), over its products
// bought more than once (services and one-off purchases have no price to compare).
type Summary struct {
	From time.Time
	Up   int
	Down int
	Same int
	// Inflation is the personal basket inflation, for the everyday group only: the spend-weighted
	// median of the period change of the basket — everyday goods bought both in the first and in
	// the last third of the span the receipts cover (From to now), so the change spans most of it. Weighted by what the caller
	// spent on each in the period: half of that money went to goods whose price rose at most this
	// much. A median, so a misread line (a pack size the receipt omitted: +300 %) cannot carry it.
	// nil for «Прочее» and with fewer than MinBasket products in the basket.
	Inflation *decimal.Decimal
	// Basket is how many goods it covers, BasketSpend what they cost in the period.
	Basket      int
	BasketSpend decimal.Decimal
}

func summarize(ps []Product, w window, group string) Summary {
	// The thirds span the receipts there are, not the whole chosen period: with two years chosen
	// and receipts from the last eight months only, nothing was bought «in the first third» and
	// the basket would always be empty. From is where the group's receipts start.
	start := w.to
	for _, p := range ps {
		if p.Group == group && p.Purchases >= 2 && p.FirstDay.Before(start) {
			start = p.FirstDay
		}
	}
	if start.Before(w.from) {
		start = w.from
	}
	sm := Summary{From: start}
	third := w.to.Sub(start) / 3
	early, late := start.Add(third), w.to.Add(-third)
	type pt struct{ change, weight decimal.Decimal }
	var basket []pt
	for _, p := range ps {
		if p.Group != group || p.Purchases < 2 {
			continue
		}
		switch p.Moved() {
		case MovedUp:
			sm.Up++
		case MovedDown:
			sm.Down++
		default:
			sm.Same++
		}
		if group == GroupEveryday && p.PeriodChange != nil && p.FirstDay.Before(early) && !p.Last.Day.Before(late) {
			basket = append(basket, pt{*p.PeriodChange, p.Spend})
			sm.BasketSpend = sm.BasketSpend.Add(p.Spend)
		}
	}
	sm.Basket = len(basket)
	if len(basket) < MinBasket || !sm.BasketSpend.IsPositive() {
		return sm
	}
	sort.SliceStable(basket, func(i, j int) bool { return basket[i].change.LessThan(basket[j].change) })
	half, acc := sm.BasketSpend.Div(decimal.NewFromInt(2)), decimal.Zero
	for _, b := range basket {
		acc = acc.Add(b.weight)
		if acc.GreaterThanOrEqual(half) {
			v := b.change
			sm.Inflation = &v
			break
		}
	}
	return sm
}

// maxProducts bounds the list.
const maxProducts = 1000

// List is the product list with the period's summary per group of goods.
type List struct {
	Items    []Product
	Everyday Summary
	Other    Summary
}

// Products lists the caller's products (repeated purchases by default), most recent first, and
// sums up the period over every repeated product (the search narrows the list, not the summary).
func (s *Service) Products(ctx context.Context, sc scope.Scope, f Filter) (List, error) {
	if f.MinPurchases <= 0 {
		f.MinPurchases = 2
	}
	if f.Months < 0 || f.Months > 120 || len(f.Query) > 100 {
		return List{}, ErrInvalid
	}
	w := s.window(f.Months)
	obs, err := s.observations(ctx, sc, w.from)
	if err != nil {
		return List{}, err
	}
	all := products(obs, w)
	out := List{Everyday: summarize(all, w, GroupEveryday), Other: summarize(all, w, GroupOther)}
	q := Normalize(f.Query)
	text := strings.ToLower(strings.TrimSpace(f.Query))
	for _, p := range all {
		if p.Purchases < f.MinPurchases {
			continue
		}
		if f.Query != "" && !strings.Contains(p.Key, q) && !strings.Contains(strings.ToLower(p.Name), text) {
			continue
		}
		out.Items = append(out.Items, p)
		if len(out.Items) == maxProducts {
			break
		}
	}
	return out, nil
}

// Product returns one product's history (every purchase), or ErrNotFound.
func (s *Service) Product(ctx context.Context, sc scope.Scope, key string, months int) (Product, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 || months < 0 || months > 120 {
		return Product{}, ErrInvalid
	}
	w := s.window(months)
	obs, err := s.observations(ctx, sc, w.from)
	if err != nil {
		return Product{}, err
	}
	ps := products(obs, w)
	i := slices.IndexFunc(ps, func(p Product) bool { return p.Key == key })
	if i < 0 {
		return Product{}, ErrNotFound
	}
	return ps[i], nil
}

// ErrNotFound is returned for an unknown product.
var ErrNotFound = errors.New("prices: not found")
