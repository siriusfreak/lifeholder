package retention

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	retentionv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/retention/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/retention/v1/retentionv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/retention and lifeholder.retention.v1.RetentionService (ARCH-V2
// §7.2): Anna's private papers (an invoice that may go, a permit that never may, one without a
// copy), a shared invoice and Boris's private one, through both APIs as each of them, the answers
// in the REST shape and refusals by their code. A private paper is its owner's alone in either API.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractRetention(t *testing.T) {
	f := newFixture(t, "2026-01-01")
	a, b := f.hh.A, f.hh.B
	inv := f.add(t, a, scope.Private, "Ordner Haus", handwerker())
	noCopy := handwerker()
	noCopy.HasCopy = false
	nc := f.add(t, a, scope.Private, "Ordner Haus", noCopy)
	permit := f.add(t, a, scope.Private, "Mappe", Document{DocType: "other", Title: "Aufenthaltstitel", HasCopy: true})
	shared := f.add(t, a, scope.Household, "Ordner Haus", handwerker())
	invB := f.add(t, b, scope.Private, "Ordner Boris", handwerker())

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(f.svc)).Register(s.Public) })
	overview := op("GET", "/api/retention", "", retentionv1connect.RetentionServiceGetRetentionProcedure,
		&retentionv1.GetRetentionRequest{}, &retentionv1.GetRetentionResponse{})
	mark := func(id uuid.UUID) rpctest.Op {
		return op("PUT", "/api/retention/documents/"+id.String()+"/shredded", "", retentionv1connect.RetentionServiceMarkShreddedProcedure,
			&retentionv1.MarkShreddedRequest{Id: id.String()}, &retentionv1.MarkShreddedResponse{})
	}
	undo := func(id uuid.UUID) rpctest.Op {
		return op("DELETE", "/api/retention/documents/"+id.String()+"/shredded", "", retentionv1connect.RetentionServiceUndoShreddedProcedure,
			&retentionv1.UndoShreddedRequest{Id: id.String()}, &retentionv1.UndoShreddedResponse{})
	}
	call := func(o rpctest.Op) {
		t.Helper()
		if code, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK {
			t.Fatalf("%s: %d %s", o.Procedure, code, reason)
		}
	}

	rpctest.Same(t, h, "GetRetention as Anna", overview, rpctest.Shape{})
	who = b
	rpctest.Same(t, h, "GetRetention as Boris", overview, rpctest.Shape{})
	rpctest.Hidden(t, h, "GetRetention as Boris", overview, inv.String(), nc.String(), permit.String(), "Aufenthaltstitel")
	rpctest.Fails(t, h, "MarkShredded Anna's private as Boris", "not_found", mark(inv))
	rpctest.Fails(t, h, "UndoShredded Anna's private as Boris", "not_found", undo(inv))
	who = a
	rpctest.Hidden(t, h, "GetRetention as Anna", overview, invB.String(), "Ordner Boris")

	// What may never go, or has no copy, is refused alike.
	rpctest.Fails(t, h, "MarkShredded permit", "not_shreddable", mark(permit))
	rpctest.Fails(t, h, "MarkShredded without a copy", "not_shreddable", mark(nc))
	rpctest.Fails(t, h, "MarkShredded unknown", "not_found", mark(uuid.New()))

	// Anna shreds her invoice through the RPC: the record is hers, the location cleared.
	call(mark(inv))
	o := f.overview(t, a)
	if it, ok := ids(o.Shredded)[inv]; !ok || it.Shred.ByID != a.UserID || f.docs.cleared[inv] != a.UserID {
		t.Errorf("after the RPC shred: %+v", o.Shredded)
	}
	got := rpctest.Same(t, h, "GetRetention after the shred", overview, rpctest.Shape{}).(map[string]any)
	if len(got["shredded"].([]any)) != 1 {
		t.Errorf("shredded: %v", got["shredded"])
	}
	// Undo through the RPC: the shred record is gone (the cleared location stays cleared).
	call(undo(inv))
	if o := f.overview(t, a); len(o.Shredded) != 0 {
		t.Errorf("still shredded: %+v", o.Shredded)
	}

	// The shared invoice: Anna shreds it through REST, Boris undoes it through the RPC.
	if code, body := rpctest.Do(t, h, "PUT", "/api/retention/documents/"+shared.String()+"/shredded", ""); code != http.StatusNoContent {
		t.Fatalf("REST shred: %d %s", code, body)
	}
	who = b
	got = rpctest.Same(t, h, "GetRetention as Boris, shared shredded", overview, rpctest.Shape{}).(map[string]any)
	if len(got["shredded"].([]any)) != 1 {
		t.Errorf("Boris's shredded: %v", got["shredded"])
	}
	call(undo(shared))
	if o := f.overview(t, a); len(o.Shredded) != 0 {
		t.Errorf("the spouse's undo did not take: %+v", o.Shredded)
	}
}
