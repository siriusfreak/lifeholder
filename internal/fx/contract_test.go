package fx

import (
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/fx/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/fx/v1/fxv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/fx and lifeholder.fx.v1.FxService (ARCH-V2 §7.2): the synced history
// of TestSyncStoresAndSkipsWhenCurrent through both APIs.
func TestContractFx(t *testing.T) {
	q, err := parseHistZip(zipped(t, "h.csv", histCSV))
	if err != nil {
		t.Fatal(err)
	}
	svc, d := newService(t, &fakeFetcher{q: q}, time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC))
	if _, err := svc.Sync(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	hh := d.SeedHousehold(t)
	who := hh.A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(svc).Register(s.Public) })
	rpctest.Same(t, h, "GetFxStatus", rpctest.Op{Method: "GET", Target: "/api/fx/status", Procedure: fxv1connect.FxServiceGetFxStatusProcedure,
		Req: &fxv1.GetFxStatusRequest{}, Resp: &fxv1.GetFxStatusResponse{}}, rpctest.Shape{})
	for _, cur := range []string{"USD", "usd", "CHF"} {
		got := rpctest.Same(t, h, "GetFxRates "+cur, rpctest.Op{Method: "GET", Target: "/api/fx/rates/" + cur + "?from=2026-11-01&to=2026-11-21",
			Procedure: fxv1connect.FxServiceGetFxRatesProcedure, Req: &fxv1.GetFxRatesRequest{Currency: cur, From: "2026-11-01", To: "2026-11-21"},
			Resp: &fxv1.GetFxRatesResponse{}}, rpctest.Shape{})
		if qs, _ := got.(map[string]any)["quotes"].([]any); cur != "CHF" && len(qs) != 2 {
			t.Errorf("GetFxRates %s: %v", cur, got)
		}
	}
	who = hh.B
	rpctest.Fails(t, h, "GetFxRates too long", "bad_request", rpctest.Op{Method: "GET", Target: "/api/fx/rates/USD?from=2020-01-01&to=2026-11-21",
		Procedure: fxv1connect.FxServiceGetFxRatesProcedure, Req: &fxv1.GetFxRatesRequest{Currency: "USD", From: "2020-01-01", To: "2026-11-21"},
		Resp: &fxv1.GetFxRatesResponse{}})
	for name, req := range map[string]proto.Message{
		"currency": &fxv1.GetFxRatesRequest{Currency: "US", From: "2026-11-01", To: "2026-11-21"},
		"from":     &fxv1.GetFxRatesRequest{Currency: "USD", To: "2026-11-21"},
	} {
		if rc, reason := rpctest.Call(t, h, fxv1connect.FxServiceGetFxRatesProcedure, req, &fxv1.GetFxRatesResponse{}); rc != http.StatusBadRequest ||
			reason != "invalid_argument" {
			t.Errorf("%s: %d %q", name, rc, reason)
		}
	}
}
