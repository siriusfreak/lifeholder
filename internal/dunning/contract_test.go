package dunning

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dunv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/dunning/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/dunning/v1/dunningv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/dunning and lifeholder.dunning.v1.DunningService (ARCH-V2 §7.2): the
// letters of the service tests (the scanned Inkasso letter paid long ago, with its invoice and the
// payment the receipt matching found; a mail case of a Mahnung and an Inkasso; a Mahnbescheid typed
// by hand; Boris's own reminder) through both APIs, as the owner and as the spouse, the answers in
// the REST shape (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractDunning(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	// The scanned Inkasso letter, its invoice and the payment the receipt matching linked to it.
	f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "Zahlungsaufforderung", Text: inkassoText, Issuer: "Musterinkasso GmbH",
		Received: dp("2026-11-05")}}
	invID := uuid.New()
	f.src.invoices[a.UserID] = []Invoice{{Kind: InvoiceDocument, ID: invID, Title: "Rechnung März", Issuer: "Fernsprech Nordwest GmbH",
		Date: dp("2023-03-15"), Total: dec("89.90"), Refs: []string{"4711-2023-99"}}}
	paid := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2023-03-28"), Amount: dec("-89.90"),
		Name: "FERNSPRECH NORDWEST", AccountName: "Girokonto", Currency: "EUR"}
	court := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2022-06-20"), Amount: dec("-300"), Name: "Shop Beispiel",
		Currency: "EUR", AccountName: "Girokonto", Purpose: "Bestellung 26-1234567"}
	f.src.bookings[a.UserID] = []finport.Booking{paid, court}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
			VALUES ($1, $2, 'private', 'document', $3, 'transaction', $4, 'payment')`, a.UserID, a.HouseholdID, invID, paid.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A mail case: the shop's Mahnung, then the Inkasso about the same invoice.
	f.src.mails[a.UserID] = []SourceText{
		{ID: uuid.New(), Subject: "1. Mahnung Rechnung RE-2026-0042", Issuer: "Shop Beispiel",
			Text: "Rechnungsdatum: 01.09.2026\nOffener Betrag: 49,99 EUR\nMahngebühr: 2,50 EUR", Received: dp("2026-10-15")},
		{ID: uuid.New(), Subject: "Inkasso: Rechnung RE-2026-0042", Issuer: "Musterinkasso GmbH",
			Text: "Im Auftrag von Shop Beispiel\nHauptforderung 49,99 €\nInkassokosten 60,00 €\nGesamtforderung 109,99 €", Received: dp("2026-11-08")},
	}
	f.check(t, a)
	// The Mahnbescheid typed by hand, and Boris's own reminder.
	mb, err := f.svc.Create(ctx, a, Input{Stage: StageCourtOrder, Creditor: "Shop Beispiel", Collector: "Amtsgericht Coburg",
		Reference: "26-1234567-0-1", LetterDate: dp("2026-11-18"), ReceivedOn: dp("2026-11-20"), ClaimDate: dp("2022-06-01"),
		Principal: decp("300"), Total: decp("380.50")})
	if err != nil {
		t.Fatal(err)
	}
	bv, err := f.svc.Create(ctx, b, Input{Stage: StageReminder, Creditor: "Muster GmbH", Total: decp("12.00")})
	if err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	f.check(t, b)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	letter := rpctest.Shape{Wrap: "letter"}
	m, bs := mb.ID.String(), bv.ID.String()

	var ids []string
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		all := rpctest.Same(t, h, n("ListDunning all"), op("GET", "/api/dunning?status=all", "",
			dunningv1connect.DunningServiceListDunningProcedure, &dunv1.ListDunningRequest{Status: dunv1.StatusGroup_STATUS_GROUP_ALL.Enum()},
			&dunv1.ListDunningResponse{}), plain)
		items, _ := all.(map[string]any)["items"].([]any)
		if as.name == "Anna" {
			if len(items) < 4 {
				t.Fatalf("Anna's letters: %d", len(items))
			}
			for _, it := range items {
				ids = append(ids, it.(map[string]any)["id"].(string))
			}
		} else if len(items) != 1 {
			t.Errorf("Boris sees %d letters", len(items))
		}
		for _, g := range []dunv1.StatusGroup{dunv1.StatusGroup_STATUS_GROUP_ACTIVE, dunv1.StatusGroup_STATUS_GROUP_CLOSED,
			dunv1.StatusGroup_STATUS_GROUP_STALE} {
			rpctest.Same(t, h, n("ListDunning "+g.String()), op("GET", "/api/dunning?status="+groupName(g), "",
				dunningv1connect.DunningServiceListDunningProcedure, &dunv1.ListDunningRequest{Status: g.Enum()}, &dunv1.ListDunningResponse{}), plain)
		}
		rpctest.Same(t, h, n("ListDunning"), op("GET", "/api/dunning", "", dunningv1connect.DunningServiceListDunningProcedure,
			&dunv1.ListDunningRequest{}, &dunv1.ListDunningResponse{}), plain)
		rpctest.Same(t, h, n("CheckDunning"), op("POST", "/api/dunning/check", "", dunningv1connect.DunningServiceCheckDunningProcedure,
			&dunv1.CheckDunningRequest{}, &dunv1.CheckDunningResponse{}), plain)
	}
	who = a
	for _, id := range ids {
		rpctest.Same(t, h, "GetDunning "+id, op("GET", "/api/dunning/"+id, "", dunningv1connect.DunningServiceGetDunningProcedure,
			&dunv1.GetDunningRequest{Id: id}, &dunv1.GetDunningResponse{}), letter)
		rpctest.Same(t, h, "BuildDunningReply "+id, op("POST", "/api/dunning/"+id+"/reply",
			`{"kind":"paid","sender_name":"Anna Muster","sender_address":"Musterstraße 1\n10115 Berlin","place":"Berlin"}`,
			dunningv1connect.DunningServiceBuildDunningReplyProcedure, &dunv1.BuildDunningReplyRequest{Id: id, Kind: dunv1.ReplyKind_REPLY_KIND_PAID,
				SenderName: proto.String("Anna Muster"), SenderAddress: proto.String("Musterstraße 1\n10115 Berlin"), Place: proto.String("Berlin")},
			&dunv1.BuildDunningReplyResponse{}), plain)
	}
	// The spouse sees none of Anna's letters; Anna none of Boris's.
	who = b
	for _, id := range ids[:2] {
		rpctest.Fails(t, h, "GetDunning as Boris", "not_found", op("GET", "/api/dunning/"+id, "", dunningv1connect.DunningServiceGetDunningProcedure,
			&dunv1.GetDunningRequest{Id: id}, &dunv1.GetDunningResponse{}))
		rpctest.Fails(t, h, "SetDunningStatus as Boris", "not_found", op("POST", "/api/dunning/"+id+"/status", `{"action":"resolve"}`,
			dunningv1connect.DunningServiceSetDunningStatusProcedure, &dunv1.SetDunningStatusRequest{Id: id,
				Action: dunv1.StatusAction_STATUS_ACTION_RESOLVE}, &dunv1.SetDunningStatusResponse{}))
	}
	rpctest.Same(t, h, "GetDunning own as Boris", op("GET", "/api/dunning/"+bs, "", dunningv1connect.DunningServiceGetDunningProcedure,
		&dunv1.GetDunningRequest{Id: bs}, &dunv1.GetDunningResponse{}), letter)
	who = a
	rpctest.Fails(t, h, "DeleteDunning Boris's", "not_found", op("DELETE", "/api/dunning/"+bs, "", dunningv1connect.DunningServiceDeleteDunningProcedure,
		&dunv1.DeleteDunningRequest{Id: bs}, &dunv1.DeleteDunningResponse{}))

	// The owner's writes on the Mahnbescheid.
	rpctest.Same(t, h, "UpdateDunning", op("PUT", "/api/dunning/"+m, `{"stage":"court_order","level":1,"creditor":"Shop Beispiel",
		"collector":"Amtsgericht Coburg","reference":"26-1234567-0-1","invoice_refs":["RE-2022-17"],"customer_refs":["K-88"],
		"letter_date":"2026-11-18","received_on":"2026-11-20","claim_date":"2022-06-01","principal":"300","interest":"12.40",
		"interest_rate":"5.12","collection_fees":"55","other_fees":"13.10","total":"380.50","flat_fee_40":true,"note":"Widerspruch prüfen"}`,
		dunningv1connect.DunningServiceUpdateDunningProcedure, &dunv1.UpdateDunningRequest{Id: m, Stage: dunv1.Stage_STAGE_COURT_ORDER,
			Level: proto.Int32(1), Creditor: proto.String("Shop Beispiel"), Collector: proto.String("Amtsgericht Coburg"),
			Reference: proto.String("26-1234567-0-1"), InvoiceRefs: []string{"RE-2022-17"}, CustomerRefs: []string{"K-88"},
			LetterDate: proto.String("2026-11-18"), ReceivedOn: proto.String("2026-11-20"), ClaimDate: proto.String("2022-06-01"),
			Principal: proto.String("300"), Interest: proto.String("12.40"), InterestRate: proto.String("5.12"), CollectionFees: proto.String("55"),
			OtherFees: proto.String("13.10"), Total: proto.String("380.50"), FlatFee_40: true, Note: proto.String("Widerspruch prüfen")},
		&dunv1.UpdateDunningResponse{}), letter)
	rpctest.Same(t, h, "ListDunningPaymentCandidates", op("GET", "/api/dunning/"+m+"/payment-candidates", "",
		dunningv1connect.DunningServiceListDunningPaymentCandidatesProcedure, &dunv1.ListDunningPaymentCandidatesRequest{Id: m},
		&dunv1.ListDunningPaymentCandidatesResponse{}), rpctest.Shape{Wrap: "items"})
	rpctest.Same(t, h, "SetDunningPayment", op("PUT", "/api/dunning/"+m+"/payment", `{"transaction_id":"`+court.ID.String()+`"}`,
		dunningv1connect.DunningServiceSetDunningPaymentProcedure, &dunv1.SetDunningPaymentRequest{Id: m, TransactionId: court.ID.String()},
		&dunv1.SetDunningPaymentResponse{}), letter)
	rpctest.Same(t, h, "BuildDunningReply time-barred", op("POST", "/api/dunning/"+m+"/reply", `{"kind":"time_barred"}`,
		dunningv1connect.DunningServiceBuildDunningReplyProcedure, &dunv1.BuildDunningReplyRequest{Id: m, Kind: dunv1.ReplyKind_REPLY_KIND_TIME_BARRED},
		&dunv1.BuildDunningReplyResponse{}), plain)
	rpctest.Same(t, h, "ClearDunningPayment", op("DELETE", "/api/dunning/"+m+"/payment", "",
		dunningv1connect.DunningServiceClearDunningPaymentProcedure, &dunv1.ClearDunningPaymentRequest{Id: m},
		&dunv1.ClearDunningPaymentResponse{}), letter)
	missing := uuid.NewString()
	rpctest.Fails(t, h, "SetDunningPayment unknown booking", "bad_request", op("PUT", "/api/dunning/"+m+"/payment",
		`{"transaction_id":"`+missing+`"}`, dunningv1connect.DunningServiceSetDunningPaymentProcedure,
		&dunv1.SetDunningPaymentRequest{Id: m, TransactionId: missing}, &dunv1.SetDunningPaymentResponse{}))
	rpctest.Same(t, h, "SetDunningStatus resolve", op("POST", "/api/dunning/"+m+"/status", `{"action":"resolve","on":"2026-11-21"}`,
		dunningv1connect.DunningServiceSetDunningStatusProcedure, &dunv1.SetDunningStatusRequest{Id: m,
			Action: dunv1.StatusAction_STATUS_ACTION_RESOLVE, On: proto.String("2026-11-21")}, &dunv1.SetDunningStatusResponse{}), letter)
	rpctest.Same(t, h, "SetDunningStatus reopen", op("POST", "/api/dunning/"+m+"/status", `{"action":"reopen"}`,
		dunningv1connect.DunningServiceSetDunningStatusProcedure, &dunv1.SetDunningStatusRequest{Id: m,
			Action: dunv1.StatusAction_STATUS_ACTION_REOPEN}, &dunv1.SetDunningStatusResponse{}), letter)

	// Creating and deleting: one letter through each API, the RPC's answer as REST reads it.
	if code, body := rpctest.Do(t, h, "POST", "/api/dunning", `{"stage":"mahnung","level":2,"creditor":"Muster GmbH","total":"45.00",
		"letter_date":"2026-11-10"}`); code != http.StatusCreated {
		t.Fatalf("create REST %d %s", code, body)
	}
	created := &dunv1.CreateDunningResponse{}
	if rc, reason := rpctest.Call(t, h, dunningv1connect.DunningServiceCreateDunningProcedure, &dunv1.CreateDunningRequest{
		Stage: dunv1.Stage_STAGE_INKASSO, Creditor: proto.String("Muster GmbH"), Collector: proto.String("Musterinkasso GmbH"),
		Principal: proto.String("45"), CollectionFees: proto.String("70.20"), Total: proto.String("115.20"), PayBy: proto.String("2026-12-01"),
		Iban: proto.String("DE89370400440532013000")}, created); rc != http.StatusOK {
		t.Fatalf("create RPC %d %q", rc, reason)
	}
	rpcID := created.GetLetter().GetId()
	code, body := rpctest.Do(t, h, "GET", "/api/dunning/"+rpcID, "")
	if code != http.StatusOK {
		t.Fatalf("read %d %s", code, body)
	}
	rpctest.Equal(t, "CreateDunning", rpctest.Normalize(rpctest.REST(t, body), nil),
		rpctest.Normalize(rpctest.RESTShape(t, created).(map[string]any)["letter"], nil))
	var restID string
	code, body = rpctest.Do(t, h, "GET", "/api/dunning?status=all", "")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		if l := it.(map[string]any); l["stage"] == "mahnung" && l["creditor"] == "Muster GmbH" {
			restID = l["id"].(string)
		}
	}
	if code, body := rpctest.Do(t, h, "DELETE", "/api/dunning/"+restID, ""); code != http.StatusNoContent {
		t.Fatalf("delete REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, dunningv1connect.DunningServiceDeleteDunningProcedure, &dunv1.DeleteDunningRequest{Id: rpcID},
		&dunv1.DeleteDunningResponse{}); rc != http.StatusOK {
		t.Fatalf("delete RPC %d %q", rc, reason)
	}
	for _, id := range []string{restID, rpcID} {
		rpctest.Fails(t, h, "GetDunning deleted", "not_found", op("GET", "/api/dunning/"+id, "", dunningv1connect.DunningServiceGetDunningProcedure,
			&dunv1.GetDunningRequest{Id: id}, &dunv1.GetDunningResponse{}))
	}
	rpctest.Same(t, h, "ListDunning after", op("GET", "/api/dunning?status=all", "", dunningv1connect.DunningServiceListDunningProcedure,
		&dunv1.ListDunningRequest{Status: dunv1.StatusGroup_STATUS_GROUP_ALL.Enum()}, &dunv1.ListDunningResponse{}), plain)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"stage":  {dunningv1connect.DunningServiceCreateDunningProcedure, &dunv1.CreateDunningRequest{}},
		"level":  {dunningv1connect.DunningServiceCreateDunningProcedure, &dunv1.CreateDunningRequest{Stage: dunv1.Stage_STAGE_REMINDER, Level: proto.Int32(10)}},
		"amount": {dunningv1connect.DunningServiceUpdateDunningProcedure, &dunv1.UpdateDunningRequest{Id: m, Stage: dunv1.Stage_STAGE_REMINDER, Total: proto.String("1,5")}},
		"refs":   {dunningv1connect.DunningServiceCreateDunningProcedure, &dunv1.CreateDunningRequest{Stage: dunv1.Stage_STAGE_REMINDER, InvoiceRefs: make([]string, 9)}},
		"reply":  {dunningv1connect.DunningServiceBuildDunningReplyProcedure, &dunv1.BuildDunningReplyRequest{Id: m}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &dunv1.ListDunningResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}

// groupName is the REST status filter of g.
func groupName(g dunv1.StatusGroup) string {
	return map[dunv1.StatusGroup]string{dunv1.StatusGroup_STATUS_GROUP_ACTIVE: "active", dunv1.StatusGroup_STATUS_GROUP_CLOSED: "closed",
		dunv1.StatusGroup_STATUS_GROUP_STALE: "stale"}[g]
}
