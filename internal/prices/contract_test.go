package prices

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	pricesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/prices/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/prices/v1/pricesv1connect"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/prices and lifeholder.prices.v1.PriceService (ARCH-V2 §7.2): the
// receipts of TestPriceHistory's kind through both APIs, as the owner and as the spouse, answers in
// the REST shape (Money as its amount).
func TestContractPrices(t *testing.T) {
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: owner.HouseholdID}
	mail := fakeMail{ps: []mailport.Payable{
		{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "REWE",
			OccurredOn: ptr(day("2026-01-10")), Currency: "EUR",
			Items: []mailport.PayableItem{{Desc: "Weihenstephan Butter 250g", Qty: f64(2), Amount: dec("3.98")}, {Desc: "Brot", Amount: dec("2.49")}}},
		{ID: uuid.New(), OwnerID: owner.UserID, Visibility: scope.Household, Kind: "receipt", Merchant: "REWE Markt GmbH",
			OccurredOn: ptr(day("2026-03-10")), Currency: "EUR",
			Items: []mailport.PayableItem{{Desc: "WEIHENSTEPHAN BUTTER 250 G", Amount: dec("2.29")}, {Desc: "Brot", Amount: dec("2.59")}}},
	}}
	docs := fakeDocs{ds: []SourceDocument{
		{ID: uuid.New(), OwnerID: spouse.UserID, Visibility: scope.Household, Issuer: "Lidl", Day: day("2026-02-15"),
			Lines: []SourceLine{{Desc: "Weihenstephan Butter 250g", Amount: dec("2.00"), Net: true, VATRate: dec("7")}}},
	}}
	m, err := New(Deps{Mail: mail, Documents: docs, Clock: clock.NewFake(day("2026-11-21")), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	who := owner
	h := rpctest.Mount(t, &who, m.Routes, m.RPC)
	op := func(target, procedure string, req, resp proto.Message) rpctest.Op {
		return rpctest.Op{Method: "GET", Target: target, Procedure: procedure, Req: req, Resp: resp}
	}
	for _, s := range []scope.Scope{owner, spouse} {
		who = s
		for _, q := range []struct {
			query string
			req   *pricesv1.ListPriceProductsRequest
		}{
			{"", &pricesv1.ListPriceProductsRequest{}},
			{"?min_purchases=1&months=24&q=butter", &pricesv1.ListPriceProductsRequest{MinPurchases: proto.Int32(1), Months: proto.Int32(24),
				Q: proto.String("butter")}},
			{"?min_purchases=1", &pricesv1.ListPriceProductsRequest{MinPurchases: proto.Int32(1)}},
		} {
			got := rpctest.Same(t, h, "ListPriceProducts"+q.query, op("/api/prices/products"+q.query,
				pricesv1connect.PriceServiceListPriceProductsProcedure, q.req, &pricesv1.ListPriceProductsResponse{}), rpctest.Shape{})
			if items, _ := got.(map[string]any)["items"].([]any); len(items) == 0 && q.query == "?min_purchases=1" {
				t.Errorf("ListPriceProducts%s: no products", q.query)
			}
		}
		rpctest.Same(t, h, "GetPriceProduct", op("/api/prices/product?key="+url.QueryEscape("weihenstephan butter")+"&months=12",
			pricesv1connect.PriceServiceGetPriceProductProcedure, &pricesv1.GetPriceProductRequest{Key: "weihenstephan butter",
				Months: proto.Int32(12)}, &pricesv1.GetPriceProductResponse{}), rpctest.Shape{Wrap: "product"})
	}
	who = owner
	rpctest.Fails(t, h, "GetPriceProduct unknown", "not_found", op("/api/prices/product?key=kaviar",
		pricesv1connect.PriceServiceGetPriceProductProcedure, &pricesv1.GetPriceProductRequest{Key: "kaviar"}, &pricesv1.GetPriceProductResponse{}))
	if rc, reason := rpctest.Call(t, h, pricesv1connect.PriceServiceListPriceProductsProcedure,
		&pricesv1.ListPriceProductsRequest{Months: proto.Int32(121)}, &pricesv1.ListPriceProductsResponse{}); rc != http.StatusBadRequest ||
		reason != "invalid_argument" {
		t.Errorf("months: %d %q", rc, reason)
	}
}
