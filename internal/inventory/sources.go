package inventory

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Consumer-owned ports (§9.7): server adapts the tax purchase register, shipments orders,
// documents and the contracts register to them. Every read is in the caller's scope, so a source
// is only what the caller may see.

// SourceLine is one line of a register purchase.
type SourceLine struct {
	LineID      uuid.UUID
	Description string
	Qty         *decimal.Decimal
	AmountEUR   *decimal.Decimal // the whole line
	RefundedEUR decimal.Decimal
	// Category is the line's tax class (none, unclassified, wk.arbeitsmittel, …).
	Category string
}

// SourcePurchase is a purchase of the tax purchase register.
type SourcePurchase struct {
	PurchaseID  uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	Merchant    string
	Day         time.Time // delivery/order day, else the payment day
	Status      string    // paid | unpaid | cancelled | refunded | orphaned | possible_duplicate
	Lines       []SourceLine
	DocumentIDs []uuid.UUID // receipt/invoice documents among its members
	// OrderExtractionIDs are the order mails (mail extraction ids) among its members: they tie the
	// purchase to a shipments order.
	OrderExtractionIDs []uuid.UUID
	// SharedPayment: paid from a shared account.
	SharedPayment bool
}

// PurchaseSource lists the register's purchases paid in fromYear or later.
type PurchaseSource interface {
	InventoryPurchases(ctx context.Context, s scope.Scope, fromYear int) ([]SourcePurchase, error)
}

// SourceOrder is a goods order of the shipments module with its warranty dates.
type SourceOrder struct {
	OrderID       uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility
	Merchant      string
	Items         []string
	Total         *decimal.Decimal // EUR only (nil otherwise)
	Day           time.Time        // delivery day, else the order day
	WarrantyUntil *time.Time       // Gewährleistung
	GarantieUntil *time.Time
	ExtractionID  *uuid.UUID // the order mail (owner only)
	DocumentID    *uuid.UUID // the invoice PDF (owner only)
	// Returned: (part of) the order went back — a return awaits, is announced or refunded (owner
	// only). ReturnedEUR is what those returns are worth, nil when an amount is unknown (the whole
	// order is then taken as returned).
	Returned    bool
	ReturnedEUR *decimal.Decimal
}

// remaining is what is left of an order after its returns (nil: nothing, or no EUR total).
func (o SourceOrder) remaining() *decimal.Decimal {
	if o.Total == nil {
		return nil
	}
	if !o.Returned {
		return o.Total
	}
	if o.ReturnedEUR == nil {
		return nil
	}
	if r := o.Total.Sub(*o.ReturnedEUR); r.IsPositive() {
		return &r
	}
	return nil
}

// OrderSource lists the caller's visible goods orders.
type OrderSource interface {
	InventoryOrders(ctx context.Context, s scope.Scope) ([]SourceOrder, error)
}

// SourceReceipt is one of the caller's own receipt or invoice documents.
type SourceReceipt struct {
	DocumentID uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	Day        *time.Time
	Total      *decimal.Decimal // EUR only
	FirstItem  string
	Items      int
}

// ReceiptSource lists the caller's receipt and invoice documents since a day.
type ReceiptSource interface {
	InventoryReceipts(ctx context.Context, s scope.Scope, since time.Time) ([]SourceReceipt, error)
}

// Policy is a Hausrat policy the caller sees: a contract of the contracts register or a policy of
// the tax insurance register.
type Policy struct {
	ID          uuid.UUID
	Kind        string // contract | insurance
	Name        string
	Insurer     string
	Yearly      *decimal.Decimal
	NumberTail  string
	DocumentIDs []uuid.UUID
	// SubscriptionID ties a register policy to its contract (the same policy listed twice).
	SubscriptionID *uuid.UUID
}

// RentContract is a rent contract of the contracts register with its documents.
type RentContract struct {
	ID          uuid.UUID
	Name        string
	DocumentIDs []uuid.UUID
}

// PolicySource lists the Hausrat policies and the rent contracts the caller sees.
type PolicySource interface {
	HausratPolicies(ctx context.Context, s scope.Scope) ([]Policy, error)
	RentContracts(ctx context.Context, s scope.Scope) ([]RentContract, error)
}

// DocumentText returns the transcription of one of the caller's own extracted documents ("" or an
// error when it is not the caller's or not extracted).
type DocumentText interface {
	DocumentText(ctx context.Context, s scope.Scope, id uuid.UUID) (string, error)
}

// File is one document's file.
type File struct {
	Body     io.ReadCloser
	MIMEType string
	Filename string
	Size     int64
}

// DocumentFiles opens a document visible to the caller.
type DocumentFiles interface {
	OpenDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (File, error)
}

// Sources are the module's optional readers (nil: that part is left out).
type Sources struct {
	Purchases PurchaseSource
	Orders    OrderSource
	Receipts  ReceiptSource
	Policies  PolicySource
	Texts     DocumentText
	Files     DocumentFiles
}

// ---- candidates ----

// Candidate is a purchase that may become an item.
type Candidate struct {
	Key           string // tax_line:<id> | order:<id> | document:<id>
	Kind          string
	SourceID      uuid.UUID
	OwnerID       uuid.UUID
	Name          string
	Merchant      string
	Day           *time.Time
	Price         *decimal.Decimal // per piece
	Quantity      int
	Visibility    scope.Visibility
	SharedPayment bool
	WarrantyUntil *time.Time
	GarantieUntil *time.Time
	OrderID       *uuid.UUID
	OrderMailID   *uuid.UUID // an order candidate's mail (owner only)
	Category      Category
	DocumentIDs   []uuid.UUID
}

// Tax classes of lines that are no thing in the flat (services, donations, insurance, fees).
var notGoods = []string{"sa.spende", "insurance", "wk.fortbildung", "wk.gewerkschaft", "35a.haushaltsnah",
	"35a.handwerker", "agb.krankheit"}

func key(kind string, id uuid.UUID) string { return kind + ":" + id.String() }

// buildCandidates merges the sources into candidates: a register purchase wins over the shop order
// and the receipt document it already contains (one candidate per line, with the order's warranty
// and the purchase's documents); orders and receipts outside the register follow. Sources already
// in the inventory (have: the items' source keys, plus via:<key> for the orders and receipts items
// carry) and anything below min per piece are left out; so is a register purchase whose order or
// receipt is itself an item (imported before the payment built the purchase).
// Orders that went back whole are left out; a partly returned one is offered at what is left.
func buildCandidates(purchases []SourcePurchase, orders []SourceOrder, receipts []SourceReceipt, have map[string]bool,
	min decimal.Decimal) []Candidate {
	byExtraction := map[uuid.UUID]*SourceOrder{}
	for i := range orders {
		if orders[i].ExtractionID != nil {
			byExtraction[*orders[i].ExtractionID] = &orders[i]
		}
	}
	usedOrders := map[uuid.UUID]bool{}
	usedDocs := map[uuid.UUID]bool{}
	var out []Candidate
	for _, p := range purchases {
		var order *SourceOrder
		for _, x := range p.OrderExtractionIDs {
			if o := byExtraction[x]; o != nil {
				order = o
				break
			}
		}
		if order != nil {
			usedOrders[order.OrderID] = true
			if order.DocumentID != nil {
				usedDocs[*order.DocumentID] = true
			}
		}
		for _, d := range p.DocumentIDs {
			usedDocs[d] = true
		}
		if p.Status != "paid" && p.Status != "unpaid" {
			continue
		}
		docs := slices.Clone(p.DocumentIDs)
		if order != nil && order.DocumentID != nil && !slices.Contains(docs, *order.DocumentID) {
			docs = append(docs, *order.DocumentID)
		}
		if order != nil && have[key(SourceKindOrder, order.OrderID)] ||
			slices.ContainsFunc(p.OrderExtractionIDs, func(x uuid.UUID) bool { return have["order_mail:"+x.String()] }) ||
			slices.ContainsFunc(docs, func(d uuid.UUID) bool { return have[key(SourceDocument, d)] }) {
			continue
		}
		day := p.Day
		for _, l := range p.Lines {
			if l.AmountEUR == nil || slices.Contains(notGoods, l.Category) {
				continue
			}
			amount := l.AmountEUR.Sub(l.RefundedEUR)
			qty := 1
			if l.Qty != nil && l.Qty.IsInteger() && l.Qty.GreaterThan(decimal.NewFromInt(1)) && l.Qty.LessThan(decimal.NewFromInt(1000)) {
				qty = int(l.Qty.IntPart())
			}
			price := amount.Div(decimal.NewFromInt(int64(qty))).Round(2)
			k := key(SourceTaxLine, l.LineID)
			if have[k] || !price.IsPositive() || price.LessThan(min) {
				continue
			}
			name := strings.TrimSpace(l.Description)
			if name == "" {
				name = p.Merchant
			}
			c := Candidate{Key: k, Kind: SourceTaxLine, SourceID: l.LineID, OwnerID: p.OwnerID, Name: name, Merchant: p.Merchant,
				Day: &day, Price: &price, Quantity: qty, Visibility: p.Visibility, SharedPayment: p.SharedPayment,
				Category: GuessCategory(name), DocumentIDs: docs}
			if order != nil {
				c.OrderID = &order.OrderID
				c.WarrantyUntil, c.GarantieUntil = order.WarrantyUntil, order.GarantieUntil
			}
			out = append(out, c)
		}
	}
	for _, o := range orders {
		k := key(SourceKindOrder, o.OrderID)
		if o.DocumentID != nil {
			// A returned order's invoice is no separate purchase either.
			usedDocs[*o.DocumentID] = true
		}
		total := o.remaining()
		if usedOrders[o.OrderID] || have[k] || have["via:"+k] || total == nil || total.LessThan(min) || !total.IsPositive() {
			continue
		}
		name := o.Merchant
		if len(o.Items) > 0 && strings.TrimSpace(o.Items[0]) != "" {
			name = strings.TrimSpace(o.Items[0])
			if len(o.Items) > 1 {
				name += " …"
			}
		}
		day, price, id := o.Day, *total, o.OrderID
		c := Candidate{Key: k, Kind: SourceKindOrder, SourceID: o.OrderID, OwnerID: o.OwnerID, Name: name, Merchant: o.Merchant,
			Day: &day, Price: &price, Quantity: 1, Visibility: o.Visibility, WarrantyUntil: o.WarrantyUntil,
			GarantieUntil: o.GarantieUntil, OrderID: &id, OrderMailID: o.ExtractionID, Category: GuessCategory(name)}
		if o.DocumentID != nil {
			c.DocumentIDs = []uuid.UUID{*o.DocumentID}
		}
		out = append(out, c)
	}
	for _, r := range receipts {
		k := key(SourceDocument, r.DocumentID)
		if usedDocs[r.DocumentID] || have[k] || have["via:"+k] || r.Total == nil || !r.Total.IsPositive() || r.Total.LessThan(min) {
			continue
		}
		name := strings.TrimSpace(r.FirstItem)
		if name == "" || r.Items > 1 {
			name = strings.TrimSpace(r.Title)
		}
		if name == "" {
			name = r.Issuer
		}
		if name == "" {
			continue
		}
		total := *r.Total
		out = append(out, Candidate{Key: k, Kind: SourceDocument, SourceID: r.DocumentID, OwnerID: r.OwnerID, Name: name,
			Merchant: r.Issuer, Day: r.Day, Price: &total, Quantity: 1, Visibility: r.Visibility, Category: GuessCategory(name),
			DocumentIDs: []uuid.UUID{r.DocumentID}})
	}
	slices.SortStableFunc(out, func(a, b Candidate) int {
		switch {
		case a.Day == nil && b.Day == nil:
			return 0
		case a.Day == nil:
			return 1
		case b.Day == nil:
			return -1
		}
		return b.Day.Compare(*a.Day)
	})
	return out
}

// categoryWords guess a category from an item's name (German and English shop wording).
var categoryWords = []struct {
	cat   Category
	words []string
}{
	{"phone", []string{"iphone", "smartphone", "galaxy s", "pixel ", "handy"}},
	{"computer", []string{"macbook", "laptop", "notebook", "thinkpad", "ipad", "tablet", "monitor", "pc ", "imac", "drucker", "printer"}},
	{"bike", []string{"fahrrad", "e-bike", "ebike", "bike", "rad "}},
	{"watch", []string{"armbanduhr", "chronograph", "automatikuhr"}},
	{"jewellery", []string{"ehering", "verlobungsring", "halskette", "goldkette", "schmuck", "ohrring", "ohrstecker"}},
	{"appliance", []string{"waschmaschine", "trockner", "kühlschrank", "geschirrspüler", "staubsauger", "dyson", "miele",
		"backofen", "herd", "mikrowelle", "saugroboter"}},
	{"kitchen", []string{"kaffeemaschine", "kaffeevollautomat", "thermomix", "mixer", "pfanne", "topf", "messer", "wasserkocher"}},
	{"electronics", []string{"smartwatch", "apple watch", "fernseher", "tv", "oled", "kamera", "camera", "kopfhörer", "headphones", "airpods", "lautsprecher",
		"speaker", "sonos", "playstation", "xbox", "nintendo", "konsole"}},
	{"furniture", []string{"sofa", "couch", "tisch", "stuhl", "schrank", "bett", "regal", "kommode", "matratze", "ikea"}},
	{"music", []string{"gitarre", "klavier", "piano", "keyboard"}},
	{"tools", []string{"bohrmaschine", "akkuschrauber", "werkzeug", "bosch professional", "makita"}},
	{"clothing", []string{"jacke", "mantel", "schuhe", "sneaker", "kleid", "hose", "pullover"}},
	{"baby", []string{"kinderwagen", "babyschale", "kindersitz"}},
	{"sports", []string{"ski", "snowboard", "laufband", "hantel", "zelt"}},
}

// GuessCategory guesses a category from a name; "other" when nothing fits.
func GuessCategory(name string) Category {
	n := " " + strings.ToLower(name) + " "
	for _, cw := range categoryWords {
		for _, w := range cw.words {
			if strings.Contains(n, w) {
				return cw.cat
			}
		}
	}
	return "other"
}
