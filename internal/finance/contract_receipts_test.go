package finance

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/proto"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract of ReceiptService, LinkService and StoryService (S3.2), on the seed of
// contract_test.go: reads on the same rows as the owner and as the spouse, writes on twins.

// receiptItemMoney writes REST's receipt item amounts (a decimal string in the receipt's
// currency) as the RPC's Money, at any depth of a receipt answer.
func receiptItemMoney(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if items, ok := x["items"].([]any); ok {
			cur, _ := field(x, "total", "currency").(string)
			for _, it := range items {
				if m, ok := it.(map[string]any); ok {
					if a, ok := m["amount"].(string); ok {
						m["amount"] = map[string]any{"amount": a, "currency": cur}
					}
				}
			}
		}
		for _, y := range x {
			receiptItemMoney(y)
		}
	case []any:
		for _, y := range x {
			receiptItemMoney(y)
		}
	}
	return v
}

// count fails t unless the REST answer v (an array, or the array under key) holds at least min
// items: a comparison of two empty answers proves nothing.
func count(t *testing.T, name string, v any, key string, min int) {
	t.Helper()
	if key != "" {
		v = field(v, key)
	}
	if l, _ := v.([]any); len(l) < min {
		t.Errorf("%s: %d items, want at least %d: %v", name, len(l), min, v)
	}
}

func TestContractReceipts(t *testing.T) {
	s := newSeed(t)
	A, B := s.A, s.B
	src := &fakePayables{}
	// Two twin receipts of A's for the twin REWE bookings, one shared with the household, and a
	// private one of B's.
	withItems := func(p mailport.Payable) mailport.Payable {
		bread, qty := decimal.RequireFromString("3.49"), 2.0
		p.Items = []mailport.PayableItem{{Desc: "Brot", Qty: &qty, Amount: &bread}, {Desc: "Pfand"}}
		return p
	}
	r1 := src.add(withItems(payable(A, "receipt", "REWE", "45.99", "2026-11-03")))
	r2 := src.add(withItems(payable(A, "receipt", "REWE", "45.99", "2026-11-03")))
	inv := src.add(payable(A, "invoice", "Stadtwerke", "60.00", "2026-11-01"))
	src.share(inv.ID, scope.Household)
	priv := src.add(payable(B, "receipt", "Rossmann", "9.99", "2026-11-08"))
	rcpt := s.f.receipts(src, nil)
	mustMatch(t, rcpt, A)
	mustMatch(t, rcpt, B)
	s.srv.receipts = rcpt
	c := newContract(t, s.srv, A)
	rewe, rewe2 := s.f.find(t, A, s.giro.ID, "-45.99"), s.f.find(t, A, s.twin.ID, "-45.99")
	sh := shape{rest: receiptItemMoney}

	for _, who := range []scope.Scope{A, B} {
		c.who = who
		for _, q := range []struct {
			query string
			req   *financev1.ListReceiptsRequest
		}{
			{"", &financev1.ListReceiptsRequest{}},
			{"?scope=mine&status=unmatched", &financev1.ListReceiptsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE,
				Status: financev1.ReceiptStatus_RECEIPT_STATUS_UNMATCHED.Enum()}},
			{"?kind=invoice&source=mail&from=2026-11-01&to=2026-11-30&q=stadt", &financev1.ListReceiptsRequest{
				Kind: financev1.ReceiptKind_RECEIPT_KIND_INVOICE.Enum(), Source: financev1.ReceiptSource_RECEIPT_SOURCE_MAIL.Enum(),
				From: proto.String("2026-11-01"), To: proto.String("2026-11-30"), Q: proto.String("stadt")}},
			{"?ids=" + r1.ID.String() + "," + priv.ID.String(), &financev1.ListReceiptsRequest{Ids: []string{r1.ID.String(), priv.ID.String()}}},
		} {
			got := c.same("ListReceipts"+q.query, rest{"GET", "/api/finance/receipts" + q.query, ""},
				financev1connect.ReceiptServiceListReceiptsProcedure, q.req, &financev1.ListReceiptsResponse{}, sh)
			if q.query == "" {
				count(t, "ListReceipts", got, "items", 2)
			}
		}
		c.same("GetReceipt shared", rest{"GET", path("/api/finance/receipts/%s", inv.ID), ""}, financev1connect.ReceiptServiceGetReceiptProcedure,
			&financev1.GetReceiptRequest{Id: inv.ID.String()}, &financev1.GetReceiptResponse{}, shape{pick: "receipt", rest: receiptItemMoney})
		strom := s.f.find(t, B, s.shared.ID, "-60.00")
		c.same("ListTransactionReceipts shared", rest{"GET", path("/api/finance/transactions/%s/receipts", strom.ID), ""},
			financev1connect.ReceiptServiceListTransactionReceiptsProcedure, &financev1.ListTransactionReceiptsRequest{Id: strom.ID.String()},
			&financev1.ListTransactionReceiptsResponse{}, shape{wrap: "receipts", rest: receiptItemMoney})
	}
	c.who = A
	c.same("ListTransactionReceipts", rest{"GET", path("/api/finance/transactions/%s/receipts", rewe.ID), ""},
		financev1connect.ReceiptServiceListTransactionReceiptsProcedure, &financev1.ListTransactionReceiptsRequest{Id: rewe.ID.String()},
		&financev1.ListTransactionReceiptsResponse{}, shape{wrap: "receipts", rest: receiptItemMoney})
	c.who = B
	c.either("ListTransactionReceipts hidden", rest{"GET", path("/api/finance/transactions/%s/receipts", rewe.ID), ""},
		financev1connect.ReceiptServiceListTransactionReceiptsProcedure, &financev1.ListTransactionReceiptsRequest{Id: rewe.ID.String()},
		&financev1.ListTransactionReceiptsResponse{}, shape{wrap: "receipts"})
	c.who = A
	c.same("GetReceipt", rest{"GET", path("/api/finance/receipts/%s", r1.ID), ""}, financev1connect.ReceiptServiceGetReceiptProcedure,
		&financev1.GetReceiptRequest{Id: r1.ID.String()}, &financev1.GetReceiptResponse{}, shape{pick: "receipt", rest: receiptItemMoney})
	c.fails("GetReceipt hidden", "not_found", rest{"GET", path("/api/finance/receipts/%s", priv.ID), ""},
		financev1connect.ReceiptServiceGetReceiptProcedure, &financev1.GetReceiptRequest{Id: priv.ID.String()}, &financev1.GetReceiptResponse{})
	c.same("ListReceiptCandidates", rest{"GET", path("/api/finance/receipts/%s/candidates", r1.ID), ""},
		financev1connect.ReceiptServiceListReceiptCandidatesProcedure, &financev1.ListReceiptCandidatesRequest{Id: r1.ID.String()},
		&financev1.ListReceiptCandidatesResponse{}, shape{wrap: "candidates"})

	// Twins: REST on r1, RPC on r2.
	twin := func(name string, r rest, procedure string, req, resp proto.Message) {
		t.Helper()
		c.sameTwin(name, r, procedure, req, resp, shape{pick: "receipt", rest: receiptItemMoney, ignore: []string{"email_id", "email_subject"}})
	}
	twin("MarkReceiptPaidOther", rest{"POST", path("/api/finance/receipts/%s/paid-other", r1.ID), `{"method":"cash"}`},
		financev1connect.ReceiptServiceMarkReceiptPaidOtherProcedure, &financev1.MarkReceiptPaidOtherRequest{Id: r2.ID.String(),
			Method: financev1.PaidMethod_PAID_METHOD_CASH}, &financev1.MarkReceiptPaidOtherResponse{})
	twin("UnlinkReceipt back to automatic", rest{"POST", path("/api/finance/receipts/%s/unlink", r1.ID), ""},
		financev1connect.ReceiptServiceUnlinkReceiptProcedure, &financev1.UnlinkReceiptRequest{Id: r2.ID.String()}, &financev1.UnlinkReceiptResponse{})
	twin("MatchReceipt", rest{"POST", path("/api/finance/receipts/%s/match", r1.ID), `{"transaction_ids":["` + rewe.ID.String() + `"]}`},
		financev1connect.ReceiptServiceMatchReceiptProcedure, &financev1.MatchReceiptRequest{Id: r2.ID.String(),
			TransactionIds: []string{rewe2.ID.String()}}, &financev1.MatchReceiptResponse{})
	twin("UnlinkReceipt", rest{"POST", path("/api/finance/receipts/%s/unlink", r1.ID), ""},
		financev1connect.ReceiptServiceUnlinkReceiptProcedure, &financev1.UnlinkReceiptRequest{Id: r2.ID.String()}, &financev1.UnlinkReceiptResponse{})
	c.who = B
	c.fails("MarkReceiptPaidOther not owner", "not_owner", rest{"POST", path("/api/finance/receipts/%s/paid-other", inv.ID), `{"method":"card"}`},
		financev1connect.ReceiptServiceMarkReceiptPaidOtherProcedure, &financev1.MarkReceiptPaidOtherRequest{Id: inv.ID.String(),
			Method: financev1.PaidMethod_PAID_METHOD_CARD}, &financev1.MarkReceiptPaidOtherResponse{})
	c.fails("UnlinkReceipt not owner", "not_owner", rest{"POST", path("/api/finance/receipts/%s/unlink", inv.ID), ""},
		financev1connect.ReceiptServiceUnlinkReceiptProcedure, &financev1.UnlinkReceiptRequest{Id: inv.ID.String()}, &financev1.UnlinkReceiptResponse{})
	c.fails("MatchReceipt hidden booking", "not_found", rest{"POST", path("/api/finance/receipts/%s/match", priv.ID),
		`{"transaction_ids":["` + rewe.ID.String() + `"]}`}, financev1connect.ReceiptServiceMatchReceiptProcedure,
		&financev1.MatchReceiptRequest{Id: priv.ID.String(), TransactionIds: []string{rewe.ID.String()}}, &financev1.MatchReceiptResponse{})

	// Not wired: both 404.
	s.srv.receipts = nil
	c.fails("ListReceipts not wired", "not_found", rest{"GET", "/api/finance/receipts", ""}, financev1connect.ReceiptServiceListReceiptsProcedure,
		&financev1.ListReceiptsRequest{}, &financev1.ListReceiptsResponse{})
}

func TestContractLinks(t *testing.T) {
	s := newSeed(t)
	A, B := s.A, s.B
	// Two movements between A's accounts the pairing cannot prove (no IBAN, no reference): «possible
	// transfer» twice, and B's shared booking of the same amount on another day.
	s.f.ingest(t, A, s.giro, raw("2026-11-10", "-100.00", "", "Umbuchung"), raw("2026-11-12", "-200.00", "", "Umbuchung"))
	s.f.ingest(t, A, s.twin, raw("2026-11-10", "100.00", "", "Umbuchung"), raw("2026-11-12", "200.00", "", "Umbuchung"))
	c := newContract(t, s.srv, A)
	list := func(name string) any {
		t.Helper()
		return c.same(name, rest{"GET", "/api/finance/links/suggestions", ""}, financev1connect.LinkServiceListLinkSuggestionsProcedure,
			&financev1.ListLinkSuggestionsRequest{}, &financev1.ListLinkSuggestionsResponse{}, shape{wrap: "suggestions"})
	}
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		list("ListLinkSuggestions")
	}
	c.who = A
	count(t, "ListLinkSuggestions", list("ListLinkSuggestions"), "", 2)
	c.who = A
	out1, in1 := s.f.find(t, A, s.giro.ID, "-100.00"), s.f.find(t, A, s.twin.ID, "100.00")
	out2, in2 := s.f.find(t, A, s.giro.ID, "-200.00"), s.f.find(t, A, s.twin.ID, "200.00")
	decide := func(name, restPath, procedure string, kind financev1.LinkKind, restKind string, a1, b1, a2, b2 uuid.UUID, req func(k financev1.LinkKind, a, b string) proto.Message, resp proto.Message) {
		t.Helper()
		code, body := rpctest.Do(t, c.h, "POST", restPath, `{"kind":"`+restKind+`","a_id":"`+a1.String()+`","b_id":"`+b1.String()+`"}`)
		rc, reason := rpctest.Call(t, c.h, procedure, req(kind, a2.String(), b2.String()), resp)
		if code != http.StatusNoContent || rc != http.StatusOK {
			t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
		}
	}
	confirm := func(k financev1.LinkKind, a, b string) proto.Message {
		return &financev1.ConfirmLinkRequest{Kind: k, AId: a, BId: b}
	}
	reject := func(k financev1.LinkKind, a, b string) proto.Message {
		return &financev1.RejectLinkRequest{Kind: k, AId: a, BId: b}
	}
	decide("ConfirmLink", "/api/finance/links/confirm", financev1connect.LinkServiceConfirmLinkProcedure, financev1.LinkKind_LINK_KIND_PAIR,
		"pair", out1.ID, in1.ID, out2.ID, in2.ID, confirm, &financev1.ConfirmLinkResponse{})
	list("ListLinkSuggestions after confirm")
	// A booking paired already: both refuse the same way (or accept the same pair again alike).
	c.either("ConfirmLink again", rest{"POST", "/api/finance/links/confirm", `{"kind":"pair","a_id":"` + out1.ID.String() + `","b_id":"` +
		in2.ID.String() + `"}`}, financev1connect.LinkServiceConfirmLinkProcedure, confirm(financev1.LinkKind_LINK_KIND_PAIR,
		out1.ID.String(), in2.ID.String()), &financev1.ConfirmLinkResponse{}, shape{})
	decide("RejectLink", "/api/finance/links/reject", financev1connect.LinkServiceRejectLinkProcedure, financev1.LinkKind_LINK_KIND_PAIR,
		"pair", out1.ID, in1.ID, out2.ID, in2.ID, reject, &financev1.RejectLinkResponse{})
	list("ListLinkSuggestions after reject")
	strom, drogerie := s.f.find(t, B, s.shared.ID, "-60.00"), s.f.find(t, B, s.spouse.ID, "-9.99")
	c.fails("ConfirmLink hidden", "not_found", rest{"POST", "/api/finance/links/confirm", `{"kind":"duplicate","a_id":"` +
		drogerie.ID.String() + `","b_id":"` + out1.ID.String() + `"}`}, financev1connect.LinkServiceConfirmLinkProcedure,
		confirm(financev1.LinkKind_LINK_KIND_DUPLICATE, drogerie.ID.String(), out1.ID.String()), &financev1.ConfirmLinkResponse{})
	c.either("ConfirmLink duplicate not owner", rest{"POST", "/api/finance/links/confirm", `{"kind":"duplicate","a_id":"` +
		strom.ID.String() + `","b_id":"` + out1.ID.String() + `"}`}, financev1connect.LinkServiceConfirmLinkProcedure,
		confirm(financev1.LinkKind_LINK_KIND_DUPLICATE, strom.ID.String(), out1.ID.String()), &financev1.ConfirmLinkResponse{}, shape{})
}

func TestContractStories(t *testing.T) {
	s := newSeed(t)
	A, B := s.A, s.B
	s.f.ingest(t, A, s.giro, p2p("2026-11-09", "-20.00", "", colleagueIBAN, "Kino"))
	s.f.ingest(t, A, s.twin, p2p("2026-11-09", "-20.00", "", colleagueIBAN, "Kino"))
	c := newContract(t, s.srv, A)
	ikea, ikea2 := s.f.find(t, A, s.giro.ID, "-80.00"), s.f.find(t, A, s.twin.ID, "-80.00")
	kino, kino2 := s.f.find(t, A, s.giro.ID, "-20.00"), s.f.find(t, A, s.twin.ID, "-20.00")
	strom, drogerie := s.f.find(t, B, s.shared.ID, "-60.00"), s.f.find(t, B, s.spouse.ID, "-9.99")
	ids := append([]string{"from_id", "to_id", "anchor_id"}, twins...)
	twin := func(name string, r rest, procedure string, req, resp proto.Message) {
		t.Helper()
		c.same(name, r, procedure, req, resp, shape{pick: "story", ignore: ids})
	}
	stories := func(name string) {
		t.Helper()
		for _, q := range []struct {
			query string
			req   *financev1.ListStoriesRequest
		}{{"", &financev1.ListStoriesRequest{}}, {"?status=open", &financev1.ListStoriesRequest{Status: financev1.StoryStatus_STORY_STATUS_OPEN.Enum()}},
			{"?status=closed", &financev1.ListStoriesRequest{Status: financev1.StoryStatus_STORY_STATUS_CLOSED.Enum()}}} {
			got := c.same(name+q.query, rest{"GET", "/api/finance/stories" + q.query, ""}, financev1connect.StoryServiceListStoriesProcedure,
				q.req, &financev1.ListStoriesResponse{}, shape{wrap: "stories"})
			if q.query == "" && c.who == A && name == "ListStories" {
				count(t, name, got, "", 2)
			}
		}
	}
	getStory := func(name string, id uuid.UUID) {
		t.Helper()
		c.same(name, rest{"GET", path("/api/finance/transactions/%s/story", id), ""}, financev1connect.StoryServiceGetTransactionStoryProcedure,
			&financev1.GetTransactionStoryRequest{Id: id.String()}, &financev1.GetTransactionStoryResponse{}, shape{pick: "story"})
	}

	twin("LinkStory", rest{"POST", "/api/finance/stories/link", `{"a_id":"` + ikea.ID.String() + `","b_id":"` + kino.ID.String() + `"}`},
		financev1connect.StoryServiceLinkStoryProcedure, &financev1.LinkStoryRequest{AId: ikea2.ID.String(), BId: kino2.ID.String()},
		&financev1.LinkStoryResponse{})
	twin("SetStoryExpectation", rest{"PUT", path("/api/finance/transactions/%s/story/expectation", ikea.ID),
		`{"kind":"owed","amount":"12,50","counterparty":"Anna","note":"Kino"}`}, financev1connect.StoryServiceSetStoryExpectationProcedure,
		&financev1.SetStoryExpectationRequest{Id: ikea2.ID.String(), Kind: financev1.ExpectationKind_EXPECTATION_KIND_OWED,
			Amount: proto.String("12,50"), Counterparty: proto.String("Anna"), Note: proto.String("Kino")}, &financev1.SetStoryExpectationResponse{})
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		stories("ListStories")
		getStory("GetTransactionStory shared", strom.ID)
	}
	c.who = A
	getStory("GetTransactionStory", ikea.ID)
	c.fails("GetTransactionStory hidden", "not_found", rest{"GET", path("/api/finance/transactions/%s/story", drogerie.ID), ""},
		financev1connect.StoryServiceGetTransactionStoryProcedure, &financev1.GetTransactionStoryRequest{Id: drogerie.ID.String()},
		&financev1.GetTransactionStoryResponse{})
	c.fails("SetStoryExpectation bad amount", "bad_request", rest{"PUT", path("/api/finance/transactions/%s/story/expectation", ikea.ID),
		`{"kind":"refund","amount":"0"}`}, financev1connect.StoryServiceSetStoryExpectationProcedure,
		&financev1.SetStoryExpectationRequest{Id: ikea2.ID.String(), Kind: financev1.ExpectationKind_EXPECTATION_KIND_REFUND,
			Amount: proto.String("0")}, &financev1.SetStoryExpectationResponse{})
	twin("ClearStoryExpectation", rest{"DELETE", path("/api/finance/transactions/%s/story/expectation?kind=owed", ikea.ID), ""},
		financev1connect.StoryServiceClearStoryExpectationProcedure, &financev1.ClearStoryExpectationRequest{Id: ikea2.ID.String(),
			Kind: financev1.ExpectationKind_EXPECTATION_KIND_OWED}, &financev1.ClearStoryExpectationResponse{})
	twin("CloseStory", rest{"PUT", path("/api/finance/transactions/%s/story/closed", ikea.ID), `{"closed":true}`},
		financev1connect.StoryServiceCloseStoryProcedure, &financev1.CloseStoryRequest{Id: ikea2.ID.String(), Closed: true},
		&financev1.CloseStoryResponse{})
	stories("ListStories after close")
	twin("CloseStory reopen", rest{"PUT", path("/api/finance/transactions/%s/story/closed", ikea.ID), `{"closed":false}`},
		financev1connect.StoryServiceCloseStoryProcedure, &financev1.CloseStoryRequest{Id: ikea2.ID.String()}, &financev1.CloseStoryResponse{})

	// NamePerson is idempotent: the same name twice on the same booking.
	c.same("NamePerson", rest{"PUT", "/api/finance/people", `{"tx_id":"` + kino.ID.String() + `","name":"Kollegin Anna"}`},
		financev1connect.StoryServiceNamePersonProcedure, &financev1.NamePersonRequest{TxId: kino.ID.String(), Name: "Kollegin Anna"},
		&financev1.NamePersonResponse{}, shape{})
	getStory("GetTransactionStory named", kino.ID)
	c.either("NamePerson no person", rest{"PUT", "/api/finance/people", `{"tx_id":"` + ikea.ID.String() + `","name":"Boris"}`},
		financev1connect.StoryServiceNamePersonProcedure, &financev1.NamePersonRequest{TxId: ikea.ID.String(), Name: "Boris"},
		&financev1.NamePersonResponse{}, shape{})

	code, body := rpctest.Do(t, c.h, "POST", "/api/finance/stories/remove", `{"tx_id":"`+kino.ID.String()+`"}`)
	rc, reason := rpctest.Call(t, c.h, financev1connect.StoryServiceRemoveFromStoryProcedure,
		&financev1.RemoveFromStoryRequest{TxId: kino2.ID.String()}, &financev1.RemoveFromStoryResponse{})
	if code != http.StatusNoContent || rc != http.StatusOK {
		t.Errorf("RemoveFromStory: REST %d %s, RPC %d %q", code, body, rc, reason)
	}
	getStory("GetTransactionStory removed", ikea.ID)
	stories("ListStories after remove")

	c.fails("LinkStory not owner", "not_owner", rest{"POST", "/api/finance/stories/link", `{"a_id":"` + strom.ID.String() + `","b_id":"` +
		ikea.ID.String() + `"}`}, financev1connect.StoryServiceLinkStoryProcedure, &financev1.LinkStoryRequest{AId: strom.ID.String(),
		BId: ikea.ID.String()}, &financev1.LinkStoryResponse{})
	c.who = B
	c.either("CloseStory not owner", rest{"PUT", path("/api/finance/transactions/%s/story/closed", ikea.ID), `{"closed":true}`},
		financev1connect.StoryServiceCloseStoryProcedure, &financev1.CloseStoryRequest{Id: ikea.ID.String(), Closed: true},
		&financev1.CloseStoryResponse{}, shape{})
	c.either("RemoveFromStory not owner", rest{"POST", "/api/finance/stories/remove", `{"tx_id":"` + ikea.ID.String() + `"}`},
		financev1connect.StoryServiceRemoveFromStoryProcedure, &financev1.RemoveFromStoryRequest{TxId: ikea.ID.String()},
		&financev1.RemoveFromStoryResponse{}, shape{})
}
