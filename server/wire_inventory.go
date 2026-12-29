package server

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/inventory"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireInventory builds the home inventory (backlog item 12, §9.33) from read-only adapters over the
// tax purchase register and insurance register, shipments orders (warranty dates), documents
// (receipts, policy and rent-contract text, files for the claim pack) and the contracts register;
// tasks opens and closes the Hausrat to-do. Every adapter reads in the caller's scope.
//
// Its component registers Module.EventHandler() with the dispatcher (shipment.purchase_updated/return_updated) and
// inventory.DocumentDerived{} with documents (attachment links follow a document's visibility).
func wireInventory(d wireDeps, taxSvc *tax.Service, bookings finport.Bookings, ship *shipments.Service,
	docs *documents.Service, subs *subscriptions.Service, tasks inventory.Tasks) (*inventory.Module, error) {
	return inventory.New(inventory.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tasks: tasks,
		Contents: regimes.FromPacks[contents.Check](d.Packs),
		Clock:    clockFunc(d.Now), Location: d.Loc, Logger: d.Logger,
		Sources: inventory.Sources{
			Purchases: inventoryPurchases{tax: taxSvc, bookings: bookings},
			Orders:    inventoryOrders{ship: ship},
			Receipts:  inventoryReceipts{docs: docs},
			Policies:  inventoryPolicies{tax: taxSvc, subs: subs},
			Texts:     inventoryTexts{docs: docs},
			Files:     inventoryFiles{docs: docs},
		}})
}

// inventoryPurchases is inventory.PurchaseSource over the tax purchase register; a purchase is
// SharedPayment when one of its payment bookings is on a shared account.
type inventoryPurchases struct {
	tax      *tax.Service
	bookings finport.Bookings
}

func (a inventoryPurchases) InventoryPurchases(ctx context.Context, s scope.Scope, fromYear int) ([]inventory.SourcePurchase, error) {
	ps, err := a.tax.InventoryPurchases(ctx, s, fromYear)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	shared := map[uuid.UUID]bool{}
	if a.bookings != nil {
		bs, err := a.bookings.Bookings(ctx, s, finport.BookingFilter{Since: time.Date(fromYear, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)})
		if err != nil {
			return nil, err
		}
		for _, b := range bs {
			if b.Shared {
				shared[b.ID] = true
			}
		}
	}
	out := make([]inventory.SourcePurchase, 0, len(ps))
	for _, p := range ps {
		day := p.PaidOn
		switch {
		case p.AcquiredOn != nil:
			day = *p.AcquiredOn
		case p.PurchasedOn != nil:
			day = *p.PurchasedOn
		}
		sp := inventory.SourcePurchase{PurchaseID: p.ID, OwnerID: p.OwnerID, Visibility: p.Visibility, Merchant: p.Merchant,
			Day: day, Status: string(p.Status)}
		for _, m := range p.Members {
			switch m.SubjectKind {
			case "document":
				if m.Role != "refund" && !slices.Contains(sp.DocumentIDs, m.SubjectID) {
					sp.DocumentIDs = append(sp.DocumentIDs, m.SubjectID)
				}
			case "mail_extraction":
				sp.OrderExtractionIDs = append(sp.OrderExtractionIDs, m.SubjectID)
			case "transaction":
				if m.Role == "payment" && shared[m.SubjectID] {
					sp.SharedPayment = true
				}
			}
		}
		for _, l := range p.Lines {
			sp.Lines = append(sp.Lines, inventory.SourceLine{LineID: l.ID, Description: l.Description, Qty: l.Qty,
				AmountEUR: l.AmountEUR, RefundedEUR: l.RefundedEUR, Category: string(l.Class.Category)})
		}
		out = append(out, sp)
	}
	return out, nil
}

// inventoryOrders is inventory.OrderSource over the shipments «Гарантии» list (goods orders, with
// the spouse's shared ones as shared, without their mail, invoice or returns).
type inventoryOrders struct{ ship *shipments.Service }

// orderReturn is what the caller's returns of one order are worth (known: every amount is known).
type orderReturn struct {
	sum   decimal.Decimal
	known bool
}

func (a inventoryOrders) InventoryOrders(ctx context.Context, s scope.Scope) ([]inventory.SourceOrder, error) {
	ps, err := a.ship.ListPurchases(ctx, s, shipments.PurchasesAll)
	if err != nil {
		return nil, err
	}
	rs, err := a.ship.ListReturns(ctx, s, shipments.ReturnsAll)
	if err != nil {
		return nil, err
	}
	returned := map[uuid.UUID]*orderReturn{}
	for _, r := range rs {
		if r.OrderID == nil || r.Status == shipments.ReturnDismissed || !r.Status.Valid() {
			continue
		}
		or := returned[*r.OrderID]
		if or == nil {
			or = &orderReturn{known: true}
			returned[*r.OrderID] = or
		}
		amt := r.RefundAmount
		if amt == nil {
			amt = r.ExpectedAmount
		}
		if amt == nil || (r.Currency != "" && r.Currency != "EUR") {
			or.known = false
			continue
		}
		or.sum = or.sum.Add(*amt)
	}
	out := make([]inventory.SourceOrder, 0, len(ps))
	for _, p := range ps {
		o := inventory.SourceOrder{OrderID: p.ID, OwnerID: p.OwnerID, Visibility: p.Visibility, Merchant: p.ShopName(),
			Items: p.Items, ExtractionID: p.ExtractionID, DocumentID: p.DocumentID}
		if p.Total != nil && (p.Currency == "" || p.Currency == "EUR") {
			t := *p.Total
			o.Total = &t
		}
		switch {
		case p.DeliveredOn != nil:
			o.Day = *p.DeliveredOn
		case p.OrderedOn != nil:
			o.Day = *p.OrderedOn
		}
		if p.Warranty != nil {
			w := p.Warranty.WarrantyUntil
			o.WarrantyUntil, o.GarantieUntil = &w, p.Warranty.GarantieUntil
		}
		if or := returned[p.ID]; or != nil && p.OwnerID == s.UserID {
			o.Returned = true
			if or.known {
				sum := or.sum
				o.ReturnedEUR = &sum
			}
		}
		out = append(out, o)
	}
	return out, nil
}

// inventoryReceipts is inventory.ReceiptSource over the caller's own receipt and invoice documents
// (extracted fields only).
type inventoryReceipts struct{ docs *documents.Service }

func (a inventoryReceipts) InventoryReceipts(ctx context.Context, s scope.Scope, since time.Time) ([]inventory.SourceReceipt, error) {
	ds, err := a.docs.PurchaseDocuments(ctx, s, since, time.Time{}, nil)
	if err != nil {
		return nil, err
	}
	var out []inventory.SourceReceipt
	for _, d := range ds {
		if d.DocType != "receipt" && d.DocType != "invoice" {
			continue
		}
		r := inventory.SourceReceipt{DocumentID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Title: d.Title,
			Issuer: d.IssuerName, Day: d.IssuedOn, Items: len(d.Items)}
		if d.Total != nil && (d.Currency == "" || strings.EqualFold(d.Currency, "EUR")) {
			t := *d.Total
			r.Total = &t
		}
		if len(d.Items) > 0 {
			r.FirstItem = d.Items[0].Desc
		}
		out = append(out, r)
	}
	return out, nil
}

// inventoryPolicies is inventory.PolicySource over the contracts register (insurance contracts
// naming Hausrat, or tied to a Hausrat policy of the tax register; rent contracts) and the tax
// insurance register's Hausrat policies.
type inventoryPolicies struct {
	tax  *tax.Service
	subs *subscriptions.Service
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4 {
		return s[len(s)-4:]
	}
	return s
}

func (a inventoryPolicies) HausratPolicies(ctx context.Context, s scope.Scope) ([]inventory.Policy, error) {
	ins, err := a.tax.HausratInsurances(ctx, s)
	if err != nil {
		return nil, err
	}
	bySub := map[uuid.UUID]bool{}
	for _, i := range ins {
		if i.SubscriptionID != nil {
			bySub[*i.SubscriptionID] = true
		}
	}
	cs, err := a.subs.InsuranceContracts(ctx, s)
	if err != nil {
		return nil, err
	}
	var out []inventory.Policy
	for _, c := range cs {
		if c.Status == "cancelled" || (!bySub[c.ID] && !inventory.IsHausrat(c.Name, c.Insurer)) {
			continue
		}
		y := c.Yearly
		out = append(out, inventory.Policy{ID: c.ID, Kind: "contract", Name: c.Name, Insurer: c.Insurer, Yearly: &y,
			NumberTail: tail(c.ContractNumber), DocumentIDs: c.DocumentIDs})
	}
	for _, i := range ins {
		out = append(out, inventory.Policy{ID: i.ID, Kind: "insurance", Name: i.Name, Insurer: i.Insurer,
			NumberTail: i.PolicyRefTail, SubscriptionID: i.SubscriptionID})
	}
	return out, nil
}

func (a inventoryPolicies) RentContracts(ctx context.Context, s scope.Scope) ([]inventory.RentContract, error) {
	l, err := a.subs.Contracts(ctx, s, subscriptions.ContractFilter{Category: "rent"})
	if err != nil {
		return nil, err
	}
	var out []inventory.RentContract
	for _, x := range l.Items {
		if x.TermsDocID == nil {
			continue
		}
		name := x.Display
		if name == "" {
			name = x.Name
		}
		out = append(out, inventory.RentContract{ID: x.ID, Name: name, DocumentIDs: []uuid.UUID{*x.TermsDocID}})
	}
	return out, nil
}

// inventoryTexts is inventory.DocumentText over the caller's own extracted documents.
type inventoryTexts struct{ docs *documents.Service }

func (a inventoryTexts) DocumentText(ctx context.Context, s scope.Scope, id uuid.UUID) (string, error) {
	return a.docs.InsuranceText(ctx, s, id)
}

// inventoryFiles is inventory.DocumentFiles over documents.Open (a visible document's file).
type inventoryFiles struct{ docs *documents.Service }

func (a inventoryFiles) OpenDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (inventory.File, error) {
	c, err := a.docs.Open(ctx, s, id)
	if err != nil {
		return inventory.File{}, err
	}
	return inventory.File{Body: c.Body, MIMEType: c.MIMEType, Filename: c.Filename, Size: c.Size}, nil
}

var (
	_ inventory.PurchaseSource = inventoryPurchases{}
	_ inventory.OrderSource    = inventoryOrders{}
	_ inventory.ReceiptSource  = inventoryReceipts{}
	_ inventory.PolicySource   = inventoryPolicies{}
	_ inventory.DocumentText   = inventoryTexts{}
	_ inventory.DocumentFiles  = inventoryFiles{}
)
