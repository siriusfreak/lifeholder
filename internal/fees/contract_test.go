package fees

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	feesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/fees/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/fees/v1/feesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/fees and lifeholder.fees.v1.FeeService (ARCH-V2 §7.2): the audited
// seed of TestAuditAcceptance through both APIs, as the owner and as the spouse, the answers in
// the REST shape (Money as its amount) and refusals by their code.
func TestContractFees(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	a, b := f.hh.A, f.hh.B
	f.seed(a)
	f.audit(t, a)
	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	op := func(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
		return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
	}
	get := func(name string) map[string]any {
		t.Helper()
		got, _ := rpctest.Same(t, h, name, op("GET", "/api/fees", "", feesv1connect.FeeServiceGetFeesProcedure, &feesv1.GetFeesRequest{},
			&feesv1.GetFeesResponse{}), rpctest.Shape{}).(map[string]any)
		return got
	}
	o := get("GetFees")
	items, _ := o["items"].([]any)
	hints, _ := o["hints"].([]any)
	if len(items) < 3 || len(hints) == 0 {
		t.Fatalf("overview: %d items, %d hints", len(items), len(hints))
	}
	who = b
	get("GetFees as spouse")
	who = a

	var private string
	for _, it := range items {
		m := it.(map[string]any)
		if m["shared"] == false {
			private = m["id"].(string)
		}
	}
	hint := hints[0].(map[string]any)["id"].(string)
	// Idempotent: the same mark twice on the same row.
	for _, dismissed := range []bool{true, false} {
		body := `{"dismissed":false}`
		if dismissed {
			body = `{"dismissed":true}`
		}
		rpctest.Same(t, h, "SetFeeItemDismissed", op("PUT", "/api/fees/items/"+private+"/dismissed", body,
			feesv1connect.FeeServiceSetFeeItemDismissedProcedure, &feesv1.SetFeeItemDismissedRequest{Id: private, Dismissed: dismissed},
			&feesv1.SetFeeItemDismissedResponse{}), rpctest.Shape{})
		rpctest.Same(t, h, "SetFeeHintDismissed", op("PUT", "/api/fees/hints/"+hint+"/dismissed", body,
			feesv1connect.FeeServiceSetFeeHintDismissedProcedure, &feesv1.SetFeeHintDismissedRequest{Id: hint, Dismissed: dismissed},
			&feesv1.SetFeeHintDismissedResponse{}), rpctest.Shape{})
		get("GetFees after marks")
	}
	who = b
	rpctest.Fails(t, h, "SetFeeItemDismissed as spouse", "not_found", op("PUT", "/api/fees/items/"+private+"/dismissed",
		`{"dismissed":true}`, feesv1connect.FeeServiceSetFeeItemDismissedProcedure,
		&feesv1.SetFeeItemDismissedRequest{Id: private, Dismissed: true}, &feesv1.SetFeeItemDismissedResponse{}))
	missing := uuid.NewString()
	rpctest.Fails(t, h, "SetFeeHintDismissed missing", "not_found", op("PUT", "/api/fees/hints/"+missing+"/dismissed",
		`{"dismissed":true}`, feesv1connect.FeeServiceSetFeeHintDismissedProcedure,
		&feesv1.SetFeeHintDismissedRequest{Id: missing, Dismissed: true}, &feesv1.SetFeeHintDismissedResponse{}))
	who = a
	before := len(f.jobs.args)
	rpctest.Same(t, h, "CheckFees", op("POST", "/api/fees/check", "", feesv1connect.FeeServiceCheckFeesProcedure, &feesv1.CheckFeesRequest{},
		&feesv1.CheckFeesResponse{}), rpctest.Shape{})
	if len(f.jobs.args) <= before {
		t.Error("CheckFees queued no run")
	}
	if rc, reason := rpctest.Call(t, h, feesv1connect.FeeServiceSetFeeItemDismissedProcedure, &feesv1.SetFeeItemDismissedRequest{Id: "x"},
		&feesv1.SetFeeItemDismissedResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
		t.Errorf("bad id: %d %q", rc, reason)
	}
}
