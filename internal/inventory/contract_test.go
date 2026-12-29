package inventory

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	invv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/inventory/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/inventory/v1/inventoryv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/inventory and lifeholder.inventory.v1.InventoryService (ARCH-V2
// §7.2): the household of the service tests (Anna's laptop with her private receipt and Boris's
// photo, the imported television from a household purchase with its order's warranty, Anna's
// private necklace, Boris's watch, the Hausrat policy and the rent contract the suggestions come
// from) through both APIs, as each spouse, the answers in the REST shape (Money as its amount) and
// refusals by their code. The claim pack is a REST download only.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// listed is the item REST lists with this id (gone ones included); nil when there is none.
func listed(t *testing.T, h http.Handler, id string) any {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", "/api/inventory/items?disposed=true", "")
	if code != http.StatusOK {
		t.Fatalf("list %d %s", code, body)
	}
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		if m := it.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

func TestContractInventory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	laptop, err := f.svc.Create(ctx, a, ItemInput{Name: "Laptop", Room: "Arbeitszimmer", Category: "computer", PurchasePrice: decp("1500"),
		ReplacementValue: decp("1399.90"), Brand: "Muster", Model: "M1", SerialNo: "SN-123", PurchasedOn: dayp("2025-03-02"),
		WarrantyUntil: dayp("2027-03-02")})
	if err != nil {
		t.Fatal(err)
	}
	privDoc := f.document(t, a, scope.Private, "Rechnung Laptop")
	photo := f.document(t, b, scope.Household, "Foto Laptop")
	if _, err := f.svc.AddAttachment(ctx, a, laptop.ID, privDoc, "receipt"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddAttachment(ctx, b, laptop.ID, photo, "photo"); err != nil {
		t.Fatal(err)
	}
	// The television from a household purchase with its order, and Anna's private necklace.
	tv, chain, orderID, ext := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	receipt := f.document(t, a, scope.Household, "Rechnung MediaMarkt")
	w := day("2028-03-02")
	purchase := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household, Merchant: "MediaMarkt",
		Day: day("2026-03-02"), Status: "paid", SharedPayment: true, DocumentIDs: []uuid.UUID{receipt}, OrderExtractionIDs: []uuid.UUID{ext},
		Lines: []SourceLine{{LineID: tv, Description: "Samsung OLED TV", AmountEUR: decp("1299"), Category: "none"}}}
	jewel := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private, Merchant: "Juwelier",
		Day: day("2026-02-14"), Status: "paid", Lines: []SourceLine{{LineID: chain, Description: "Goldkette", AmountEUR: decp("800"), Category: "none"}}}
	f.src.purchases[a.UserID] = []SourcePurchase{purchase, jewel}
	f.src.orders[a.UserID] = []SourceOrder{{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Private, Merchant: "MediaMarkt",
		Items: []string{"Samsung OLED TV"}, Total: decp("1299"), Day: day("2026-03-02"), WarrantyUntil: &w, ExtractionID: &ext}}
	f.src.purchases[b.UserID] = []SourcePurchase{purchase}
	if _, _, err := f.svc.Import(ctx, a, []ImportChoice{{Key: "tax_line:" + tv.String(), Room: "Wohnzimmer"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, b, ItemInput{Name: "Uhr", Category: "watch", PurchasePrice: decp("8000"), Room: "Schlafzimmer"}); err != nil {
		t.Fatal(err)
	}
	old, err := f.svc.Create(ctx, a, ItemInput{Name: "Alter Fernseher", Category: "electronics", Quantity: 2, PurchasePrice: decp("400"),
		DisposedOn: dayp("2026-04-01")})
	if err != nil {
		t.Fatal(err)
	}
	// The Hausrat policy and the rent contract the suggestions come from.
	policyDoc, rentDoc, contract := f.document(t, a, scope.Household, "Versicherungsschein"), uuid.New(), uuid.New()
	f.src.policies[a.UserID] = []Policy{{ID: contract, Kind: "contract", Name: "Hausrat Komfort", Insurer: "Muster Versicherung",
		Yearly: decp("96"), NumberTail: "4711", DocumentIDs: []uuid.UUID{policyDoc}}}
	f.src.rents[a.UserID] = []RentContract{{ID: uuid.New(), Name: "Miete", DocumentIDs: []uuid.UUID{rentDoc}}}
	f.src.texts[policyDoc] = "Versicherungsschein\nVersicherungssumme: 38.500,00 EUR\nWohnfläche 75 m²"
	f.src.texts[rentDoc] = "Mietvertrag … Wohnfläche ca. 74,5 m²"

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	item := rpctest.Shape{Wrap: "item"}
	hausrat := rpctest.Shape{Wrap: "hausrat"}
	lp := laptop.ID.String()

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		rpctest.Same(t, h, n("ListInventoryItems"), op("GET", "/api/inventory/items", "", inventoryv1connect.InventoryServiceListInventoryItemsProcedure,
			&invv1.ListInventoryItemsRequest{}, &invv1.ListInventoryItemsResponse{}), plain)
		all := rpctest.Same(t, h, n("ListInventoryItems disposed"), op("GET", "/api/inventory/items?disposed=true", "",
			inventoryv1connect.InventoryServiceListInventoryItemsProcedure, &invv1.ListInventoryItemsRequest{Disposed: true},
			&invv1.ListInventoryItemsResponse{}), plain).(map[string]any)
		if items := all["items"].([]any); len(items) != 4 {
			t.Errorf("%s sees %d items", as.name, len(items))
		}
		cands := rpctest.Same(t, h, n("ListInventoryCandidates"), op("GET", "/api/inventory/candidates?min=0", "",
			inventoryv1connect.InventoryServiceListInventoryCandidatesProcedure, &invv1.ListInventoryCandidatesRequest{Min: proto.Int32(0)},
			&invv1.ListInventoryCandidatesResponse{}), plain).(map[string]any)
		if as.name == "Anna" && len(cands["items"].([]any)) == 0 {
			t.Error("Anna is offered nothing")
		}
		rpctest.Same(t, h, n("ListInventoryCandidates default"), op("GET", "/api/inventory/candidates", "",
			inventoryv1connect.InventoryServiceListInventoryCandidatesProcedure, &invv1.ListInventoryCandidatesRequest{},
			&invv1.ListInventoryCandidatesResponse{}), plain)
		rpctest.Same(t, h, n("GetInventoryHausrat"), op("GET", "/api/inventory/hausrat", "", inventoryv1connect.InventoryServiceGetInventoryHausratProcedure,
			&invv1.GetInventoryHausratRequest{}, &invv1.GetInventoryHausratResponse{}), hausrat)
	}
	// Boris co-edits the household laptop; he may not unshare or delete it, nor unlink Anna's receipt.
	who = b
	rpctest.Same(t, h, "UpdateInventoryItem as Boris", op("PUT", "/api/inventory/items/"+lp, `{"name":"Laptop 14\"","room":"Arbeitszimmer",
		"category":"computer","valuable":false,"quantity":1,"merchant":"Muster Markt","brand":"Muster","model":"M1","serial_no":"SN-123",
		"purchased_on":"2025-03-02","purchase_price":"1500","replacement_value":"1450","warranty_until":"2027-03-02","garantie_until":"2028-03-02",
		"notes":"mit Netzteil"}`, inventoryv1connect.InventoryServiceUpdateInventoryItemProcedure, &invv1.UpdateInventoryItemRequest{Id: lp,
		Item: &invv1.ItemFields{Name: "Laptop 14\"", Room: proto.String("Arbeitszimmer"), Category: invv1.Category_CATEGORY_COMPUTER.Enum(),
			Valuable: proto.Bool(false), Quantity: proto.Int32(1), Merchant: proto.String("Muster Markt"), Brand: proto.String("Muster"),
			Model: proto.String("M1"), SerialNo: proto.String("SN-123"), PurchasedOn: proto.String("2025-03-02"), PurchasePrice: proto.String("1500"),
			ReplacementValue: proto.String("1450"), WarrantyUntil: proto.String("2027-03-02"), GarantieUntil: proto.String("2028-03-02"),
			Notes: proto.String("mit Netzteil")}}, &invv1.UpdateInventoryItemResponse{}), item)
	rpctest.Fails(t, h, "SetInventoryItemVisibility as Boris", "forbidden", op("PUT", "/api/inventory/items/"+lp+"/visibility",
		`{"visibility":"private"}`, inventoryv1connect.InventoryServiceSetInventoryItemVisibilityProcedure,
		&invv1.SetInventoryItemVisibilityRequest{Id: lp, Visibility: commonv1.Visibility_VISIBILITY_PRIVATE},
		&invv1.SetInventoryItemVisibilityResponse{}))
	rpctest.Fails(t, h, "DeleteInventoryItem as Boris", "forbidden", op("DELETE", "/api/inventory/items/"+lp, "",
		inventoryv1connect.InventoryServiceDeleteInventoryItemProcedure, &invv1.DeleteInventoryItemRequest{Id: lp}, &invv1.DeleteInventoryItemResponse{}))
	rpctest.Fails(t, h, "AddInventoryAttachment Anna's private document as Boris", "not_found", op("POST", "/api/inventory/items/"+lp+"/attachments",
		`{"document_id":"`+privDoc.String()+`","role":"receipt"}`, inventoryv1connect.InventoryServiceAddInventoryAttachmentProcedure,
		&invv1.AddInventoryAttachmentRequest{Id: lp, DocumentId: privDoc.String(), Role: invv1.AttachmentRole_ATTACHMENT_ROLE_RECEIPT},
		&invv1.AddInventoryAttachmentResponse{}))
	who = a
	var bLink string
	for _, x := range listed(t, h, lp).(map[string]any)["attachments"].([]any) {
		if m := x.(map[string]any); m["document_id"] == photo.String() {
			bLink = m["id"].(string)
		}
	}
	rpctest.Fails(t, h, "DeleteInventoryAttachment Boris's link as Anna", "forbidden", op("DELETE", "/api/inventory/items/"+lp+"/attachments/"+bLink, "",
		inventoryv1connect.InventoryServiceDeleteInventoryAttachmentProcedure, &invv1.DeleteInventoryAttachmentRequest{Id: lp, AttachmentId: bLink},
		&invv1.DeleteInventoryAttachmentResponse{}))
	rpctest.Fails(t, h, "AddInventoryAttachment unknown document", "not_found", op("POST", "/api/inventory/items/"+lp+"/attachments",
		`{"document_id":"`+uuid.NewString()+`","role":"other"}`, inventoryv1connect.InventoryServiceAddInventoryAttachmentProcedure,
		&invv1.AddInventoryAttachmentRequest{Id: lp, DocumentId: uuid.NewString(), Role: invv1.AttachmentRole_ATTACHMENT_ROLE_OTHER},
		&invv1.AddInventoryAttachmentResponse{}))
	unknown := uuid.NewString()
	rpctest.Fails(t, h, "UpdateInventoryItem unknown", "not_found", op("PUT", "/api/inventory/items/"+unknown, `{"name":"x"}`,
		inventoryv1connect.InventoryServiceUpdateInventoryItemProcedure, &invv1.UpdateInventoryItemRequest{Id: unknown,
			Item: &invv1.ItemFields{Name: "x"}}, &invv1.UpdateInventoryItemResponse{}))

	// Anna's settings and share; each write answers with the check.
	rpctest.Same(t, h, "SaveInventoryHausrat", op("PUT", "/api/inventory/hausrat", `{"insured_sum":"38500","sum_document_id":"`+policyDoc.String()+`",
		"living_area_m2":"75","per_m2":"650","verzicht":true,"valuables_cap_pct":"20","contract_id":"`+contract.String()+`"}`,
		inventoryv1connect.InventoryServiceSaveInventoryHausratProcedure, &invv1.SaveInventoryHausratRequest{InsuredSum: proto.String("38500"),
			SumDocumentId: proto.String(policyDoc.String()), LivingAreaM2: proto.String("75"), PerM2: proto.String("650"), Verzicht: true,
			ValuablesCapPct: proto.String("20"), ContractId: proto.String(contract.String())}, &invv1.SaveInventoryHausratResponse{}), hausrat)
	rpctest.Same(t, h, "SetInventoryPrivateShare on", op("PUT", "/api/inventory/private-share", `{"share":true}`,
		inventoryv1connect.InventoryServiceSetInventoryPrivateShareProcedure, &invv1.SetInventoryPrivateShareRequest{Share: true},
		&invv1.SetInventoryPrivateShareResponse{}), hausrat)
	who = b
	rpctest.Same(t, h, "GetInventoryHausrat with Anna's share as Boris", op("GET", "/api/inventory/hausrat", "",
		inventoryv1connect.InventoryServiceGetInventoryHausratProcedure, &invv1.GetInventoryHausratRequest{}, &invv1.GetInventoryHausratResponse{}), hausrat)
	who = a
	rpctest.Same(t, h, "SetInventoryPrivateShare off", op("PUT", "/api/inventory/private-share", `{"share":false}`,
		inventoryv1connect.InventoryServiceSetInventoryPrivateShareProcedure, &invv1.SetInventoryPrivateShareRequest{},
		&invv1.SetInventoryPrivateShareResponse{}), hausrat)
	// Visibility there and back through both APIs.
	o := old.ID.String()
	for _, v := range []commonv1.Visibility{commonv1.Visibility_VISIBILITY_PRIVATE, commonv1.Visibility_VISIBILITY_HOUSEHOLD} {
		rpctest.Same(t, h, "SetInventoryItemVisibility "+v.String(), op("PUT", "/api/inventory/items/"+o+"/visibility",
			`{"visibility":"`+map[commonv1.Visibility]string{commonv1.Visibility_VISIBILITY_PRIVATE: "private",
				commonv1.Visibility_VISIBILITY_HOUSEHOLD: "household"}[v]+`"}`, inventoryv1connect.InventoryServiceSetInventoryItemVisibilityProcedure,
			&invv1.SetInventoryItemVisibilityRequest{Id: o, Visibility: v}, &invv1.SetInventoryItemVisibilityResponse{}), item)
	}

	// The writes that cannot run twice: one through each API, the RPC's answer as REST lists it.
	rpcCall := func(what, procedure string, req, resp proto.Message) {
		t.Helper()
		if rc, reason := rpctest.Call(t, h, procedure, req, resp); rc != http.StatusOK {
			t.Fatalf("%s RPC %d %q", what, rc, reason)
		}
	}
	sameAsListed := func(name string, got *invv1.Item, id string) {
		t.Helper()
		rpctest.Equal(t, name, rpctest.Normalize(listed(t, h, id), nil), rpctest.Normalize(rpctest.RESTShape(t, got), nil))
	}
	code, body := rpctest.Do(t, h, "POST", "/api/inventory/items", `{"name":"Fahrrad","category":"bike","purchase_price":"900"}`)
	if code != http.StatusCreated {
		t.Fatalf("create REST %d %s", code, body)
	}
	restItem := rpctest.REST(t, body).(map[string]any)["id"].(string)
	created := &invv1.CreateInventoryItemResponse{}
	rpcCall("CreateInventoryItem", inventoryv1connect.InventoryServiceCreateInventoryItemProcedure, &invv1.CreateInventoryItemRequest{
		Item: &invv1.ItemFields{Name: "Ring", Category: invv1.Category_CATEGORY_JEWELLERY.Enum(), Quantity: proto.Int32(2),
			ReplacementValue: proto.String("350.50"), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE.Enum(), Room: proto.String("Flur")}}, created)
	rpcItem := created.GetItem().GetId()
	sameAsListed("CreateInventoryItem", created.GetItem(), rpcItem)

	if code, body := rpctest.Do(t, h, "POST", "/api/inventory/items/"+restItem+"/attachments",
		`{"document_id":"`+receipt.String()+`","role":"receipt"}`); code != http.StatusCreated {
		t.Fatalf("attach REST %d %s", code, body)
	}
	attached := &invv1.AddInventoryAttachmentResponse{}
	rpcCall("AddInventoryAttachment", inventoryv1connect.InventoryServiceAddInventoryAttachmentProcedure, &invv1.AddInventoryAttachmentRequest{
		Id: rpcItem, DocumentId: privDoc.String(), Role: invv1.AttachmentRole_ATTACHMENT_ROLE_MANUAL}, attached)
	sameAsListed("AddInventoryAttachment", attached.GetItem(), rpcItem)
	attachment := func(id string) string {
		return listed(t, h, id).(map[string]any)["attachments"].([]any)[0].(map[string]any)["id"].(string)
	}
	restAtt, rpcAtt := attachment(restItem), attachment(rpcItem)
	if code, body := rpctest.Do(t, h, "DELETE", "/api/inventory/items/"+restItem+"/attachments/"+restAtt, ""); code != http.StatusNoContent {
		t.Fatalf("detach REST %d %s", code, body)
	}
	rpcCall("DeleteInventoryAttachment", inventoryv1connect.InventoryServiceDeleteInventoryAttachmentProcedure,
		&invv1.DeleteInventoryAttachmentRequest{Id: rpcItem, AttachmentId: rpcAtt}, &invv1.DeleteInventoryAttachmentResponse{})
	for id, att := range map[string]string{restItem: restAtt, rpcItem: rpcAtt} {
		if l := listed(t, h, id).(map[string]any)["attachments"]; l != nil && len(l.([]any)) != 0 {
			t.Errorf("item %s keeps %v", id, l)
		}
		rpctest.Fails(t, h, "DeleteInventoryAttachment again", "not_found", op("DELETE", "/api/inventory/items/"+id+"/attachments/"+att, "",
			inventoryv1connect.InventoryServiceDeleteInventoryAttachmentProcedure, &invv1.DeleteInventoryAttachmentRequest{Id: id, AttachmentId: att},
			&invv1.DeleteInventoryAttachmentResponse{}))
	}

	if code, body := rpctest.Do(t, h, "POST", "/api/inventory/import", `{"items":[{"key":"tax_line:`+chain.String()+`","room":"Schlafzimmer"}]}`); code != http.StatusOK ||
		rpctest.REST(t, body).(map[string]any)["created"] != float64(1) {
		t.Fatalf("import REST %d %s", code, body)
	}
	imported := &invv1.ImportInventoryCandidatesResponse{}
	rpcCall("ImportInventoryCandidates", inventoryv1connect.InventoryServiceImportInventoryCandidatesProcedure,
		&invv1.ImportInventoryCandidatesRequest{Items: []*invv1.ImportChoice{{Key: "tax_line:" + chain.String()},
			{Key: "order:" + uuid.NewString(), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}}}, imported)
	if imported.GetCreated() != 0 || imported.GetSkipped() != 2 {
		t.Errorf("RPC import again %+v", imported)
	}
	rpctest.Same(t, h, "ImportInventoryCandidates repeated", op("POST", "/api/inventory/import", `{"items":[{"key":"tax_line:`+chain.String()+`"}]}`,
		inventoryv1connect.InventoryServiceImportInventoryCandidatesProcedure, &invv1.ImportInventoryCandidatesRequest{
			Items: []*invv1.ImportChoice{{Key: "tax_line:" + chain.String()}}}, &invv1.ImportInventoryCandidatesResponse{}), plain)

	if code, body := rpctest.Do(t, h, "DELETE", "/api/inventory/items/"+restItem, ""); code != http.StatusNoContent {
		t.Fatalf("delete REST %d %s", code, body)
	}
	rpcCall("DeleteInventoryItem", inventoryv1connect.InventoryServiceDeleteInventoryItemProcedure, &invv1.DeleteInventoryItemRequest{Id: rpcItem},
		&invv1.DeleteInventoryItemResponse{})
	for _, id := range []string{restItem, rpcItem} {
		if listed(t, h, id) != nil {
			t.Errorf("item %s still listed", id)
		}
		rpctest.Fails(t, h, "DeleteInventoryItem again", "not_found", op("DELETE", "/api/inventory/items/"+id, "",
			inventoryv1connect.InventoryServiceDeleteInventoryItemProcedure, &invv1.DeleteInventoryItemRequest{Id: id}, &invv1.DeleteInventoryItemResponse{}))
	}
	rpctest.Same(t, h, "ListInventoryItems after", op("GET", "/api/inventory/items?disposed=true", "",
		inventoryv1connect.InventoryServiceListInventoryItemsProcedure, &invv1.ListInventoryItemsRequest{Disposed: true},
		&invv1.ListInventoryItemsResponse{}), plain)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"item":     {inventoryv1connect.InventoryServiceCreateInventoryItemProcedure, &invv1.CreateInventoryItemRequest{}},
		"name":     {inventoryv1connect.InventoryServiceCreateInventoryItemProcedure, &invv1.CreateInventoryItemRequest{Item: &invv1.ItemFields{}}},
		"quantity": {inventoryv1connect.InventoryServiceCreateInventoryItemProcedure, &invv1.CreateInventoryItemRequest{Item: &invv1.ItemFields{Name: "x", Quantity: proto.Int32(0)}}},
		"price":    {inventoryv1connect.InventoryServiceCreateInventoryItemProcedure, &invv1.CreateInventoryItemRequest{Item: &invv1.ItemFields{Name: "x", PurchasePrice: proto.String("1,5")}}},
		"import":   {inventoryv1connect.InventoryServiceImportInventoryCandidatesProcedure, &invv1.ImportInventoryCandidatesRequest{}},
		"role":     {inventoryv1connect.InventoryServiceAddInventoryAttachmentProcedure, &invv1.AddInventoryAttachmentRequest{Id: lp, DocumentId: photo.String()}},
		"min":      {inventoryv1connect.InventoryServiceListInventoryCandidatesProcedure, &invv1.ListInventoryCandidatesRequest{Min: proto.Int32(-1)}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &invv1.ListInventoryItemsResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
