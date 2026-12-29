package forecast

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/proto"

	forecastv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/forecast/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/forecast/v1/forecastv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/forecast and lifeholder.forecast.v1.ForecastService (ARCH-V2 R0.6):
// the same fixtures through both, the same use-case inputs, the same answers in the REST API's
// shape (Money as its amount), the same error codes.

type contractUseCases struct {
	f        Forecast
	nw       NetWorth
	err      error
	ls       ListScope
	horizon  int
	account  uuid.UUID
	low      *decimal.Decimal
	setCalls int
}

func (c *contractUseCases) Forecast(_ context.Context, _ scope.Scope, ls ListScope, horizon int) (Forecast, error) {
	c.ls, c.horizon = ls, horizon
	return c.f, c.err
}

func (c *contractUseCases) NetWorth(_ context.Context, _ scope.Scope, ls ListScope) (NetWorth, error) {
	c.ls = ls
	return c.nw, c.err
}

func (c *contractUseCases) SetThreshold(_ context.Context, _ scope.Scope, id uuid.UUID, low *decimal.Decimal) error {
	c.account, c.low = id, low
	c.setCalls++
	return c.err
}

var viewer = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func contractApp(t *testing.T, uc UseCases) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), viewer)))
		})
	}
	chain := httpx.Chain{withScope, httpx.CSRF(rpctest.Origin)}
	Mount(mux, chain, NewServer(uc), discard)
	srvs, err := rpc.New(rpc.Config{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	forecastv1connect.RegisterForecastServiceHandler(srvs.Public, NewRPCServer(uc))
	if err := srvs.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	return mux
}

func contractForecast() Forecast {
	acc, card, sub := uuid.New(), uuid.New(), uuid.New()
	pts := []Point{{Date: d("2026-11-20"), Balance: dec("1200.5")}, {Date: d("2026-11-21"), Balance: dec("-30.126")}}
	return Forecast{Today: d("2026-11-20"), Until: d("2027-02-18"), In: dec("3100"), Out: dec("-2750.335"),
		Accounts: []AccountForecast{
			{ID: acc, OwnerID: viewer.UserID, Name: "Giro", BankName: "Beispielbank", IBANTail: "1234", Kind: "checking", Currency: "EUR",
				Shared: true, Balance: decp("1200.50"), BalanceAt: dp("2026-11-19"), Threshold: decp("0"), ThresholdSet: true,
				End: dec("950.1"), Min: dec("-30.13"), MinOn: d("2026-11-21"), Points: pts},
			{ID: card, OwnerID: uuid.New(), Name: "USD card", Kind: "card", Currency: "usd", FeedHealth: "stale",
				Balance: decp("10"), End: dec("10"), Min: dec("10"), Points: nil},
			{ID: uuid.New(), OwnerID: viewer.UserID, Name: "Leer", Kind: "savings", Currency: "", End: dec("0"), Min: dec("0")},
		},
		Total: pts,
		Items: []Item{
			{Date: d("2026-11-28"), AccountID: &acc, Amount: dec("3100"), Kind: KindSalary, Label: "ACME", SourceKind: "payslip",
				SourceID: uuid.New(), OwnerID: viewer.UserID, Estimated: true},
			{Date: d("2026-11-20"), Amount: dec("-45.999"), Kind: "invoice", Label: "Stadtwerke", Shared: true, Overdue: true,
				AmountUnknown: false, OwnerID: uuid.New()},
			{Date: d("2026-12-10"), AccountID: &card, Amount: dec("0"), Kind: "tax_prepayment", Label: "ESt", AmountUnknown: true},
		},
		Warnings: []Warning{{AccountID: acc, Name: "Giro", Date: d("2026-11-21"), Balance: dec("-30.126"), Threshold: dec("0"),
			Min: dec("-30.13"), MinOn: d("2026-11-21")}},
		Yearly: Yearly{Monthly: dec("41.67"), Needed: dec("83.333"), Items: []YearlyPayment{
			{SubscriptionID: sub, OwnerID: viewer.UserID, Name: "Haftpflicht", Category: "insurance", Cadence: "yearly", AccountID: &acc,
				Amount: dec("80"), PerYear: dec("80"), Monthly: dec("6.666"), NextCharge: dp("2027-03-01"), MonthsLeft: 4, Needed: dec("20")},
			{SubscriptionID: uuid.New(), OwnerID: uuid.New(), Name: "KFZ", Category: "car", Cadence: "halfyearly", Shared: true,
				Amount: dec("300"), PerYear: dec("600"), Monthly: dec("50"), MonthsLeft: 1, Needed: dec("300")},
		}},
	}
}

func same(t *testing.T, what string, restCode int, restBody []byte, rpcCode int, reason string, msg proto.Message) {
	t.Helper()
	if restCode/100 != 2 || rpcCode != http.StatusOK {
		t.Fatalf("%s: REST %d %s, RPC %d %s", what, restCode, restBody, rpcCode, reason)
	}
	if len(restBody) == 0 {
		return
	}
	rpctest.Equal(t, what, rpctest.REST(t, restBody), rpctest.RESTShape(t, msg))
}

func TestContractForecast(t *testing.T) {
	uc := &contractUseCases{f: contractForecast(), nw: NetWorth{BankAccounts: 2, BrokerAccounts: 1, Estimated: true,
		Points: []NetWorthPoint{{Date: d("2026-10-31"), Bank: dec("1000"), Broker: dec("2500.555"), Total: dec("3500.555")},
			{Date: d("2026-11-20"), Bank: dec("-1"), Broker: dec("0"), Total: dec("-1")}}}}
	h := contractApp(t, uc)
	for _, tc := range []struct {
		query string
		req   *forecastv1.GetForecastRequest
	}{
		{"", &forecastv1.GetForecastRequest{}},
		{"?scope=household&days=30", &forecastv1.GetForecastRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, Days: proto.Int32(30)}},
		{"?scope=mine", &forecastv1.GetForecastRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE}},
	} {
		code, body := rpctest.Do(t, h, "GET", "/api/forecast"+tc.query, "")
		ls, horizon := uc.ls, uc.horizon
		var got forecastv1.GetForecastResponse
		rc, reason := rpctest.Call(t, h, forecastv1connect.ForecastServiceGetForecastProcedure, tc.req, &got)
		same(t, "GetForecast "+tc.query, code, body, rc, reason, &got)
		if ls != uc.ls || horizon != uc.horizon {
			t.Errorf("GetForecast %q: REST %s %d, RPC %s %d", tc.query, ls, horizon, uc.ls, uc.horizon)
		}
	}
	// The account's figures carry its currency, everything else euros.
	var got forecastv1.GetForecastResponse
	rpctest.Call(t, h, forecastv1connect.ForecastServiceGetForecastProcedure, &forecastv1.GetForecastRequest{}, &got)
	if c := got.GetAccounts()[1].GetBalance().GetCurrency(); c != "USD" {
		t.Errorf("card balance currency %q", c)
	}
	if c := got.GetAccounts()[2].GetEnd().GetCurrency(); c != "EUR" {
		t.Errorf("account without a currency: %q", c)
	}
	if c := got.GetItems()[2].GetAmount().GetCurrency(); c != "EUR" {
		t.Errorf("item currency %q", c)
	}

	for _, q := range []string{"", "?scope=household"} {
		code, body := rpctest.Do(t, h, "GET", "/api/forecast/networth"+q, "")
		ls := uc.ls
		req := &forecastv1.GetNetWorthRequest{}
		if q != "" {
			req.Scope = commonv1.ListScope_LIST_SCOPE_HOUSEHOLD
		}
		var nw forecastv1.GetNetWorthResponse
		rc, reason := rpctest.Call(t, h, forecastv1connect.ForecastServiceGetNetWorthProcedure, req, &nw)
		same(t, "GetNetWorth "+q, code, body, rc, reason, &nw)
		if ls != uc.ls {
			t.Errorf("GetNetWorth %q: REST %s, RPC %s", q, ls, uc.ls)
		}
	}

	acc := uuid.New()
	for _, tc := range []struct {
		rest string
		low  *commonv1.Money
	}{
		{`{"low_balance":"250.5"}`, &commonv1.Money{Amount: "250.5", Currency: "EUR"}},
		{`{"low_balance":null}`, nil},
		{`{"low_balance":"-100"}`, &commonv1.Money{Amount: "-100", Currency: "EUR"}},
	} {
		code, body := rpctest.Do(t, h, "PUT", "/api/forecast/accounts/"+acc.String()+"/threshold", tc.rest)
		restAcc, restLow := uc.account, uc.low
		rc, reason := rpctest.Call(t, h, forecastv1connect.ForecastServiceSetThresholdProcedure,
			&forecastv1.SetThresholdRequest{AccountId: acc.String(), LowBalance: tc.low}, &forecastv1.SetThresholdResponse{})
		same(t, "SetThreshold "+tc.rest, code, body, rc, reason, nil)
		if restAcc != uc.account || (restLow == nil) != (uc.low == nil) || (restLow != nil && !restLow.Equal(*uc.low)) {
			t.Errorf("SetThreshold %s: REST %v %v, RPC %v %v", tc.rest, restAcc, restLow, uc.account, uc.low)
		}
	}
}

func TestContractForecastErrors(t *testing.T) {
	acc := uuid.NewString()
	for _, err := range []error{ErrNotFound, fmt.Errorf("%w: scope or days", ErrInvalid), errors.Join(ErrInvalid, errors.New("x"))} {
		uc := &contractUseCases{f: contractForecast(), err: err}
		h := contractApp(t, uc)
		for _, c := range []struct {
			method, target, body string
			procedure            string
			req, resp            proto.Message
		}{
			{"GET", "/api/forecast", "", forecastv1connect.ForecastServiceGetForecastProcedure, &forecastv1.GetForecastRequest{}, &forecastv1.GetForecastResponse{}},
			{"GET", "/api/forecast/networth", "", forecastv1connect.ForecastServiceGetNetWorthProcedure, &forecastv1.GetNetWorthRequest{}, &forecastv1.GetNetWorthResponse{}},
			{"PUT", "/api/forecast/accounts/" + acc + "/threshold", `{"low_balance":"1"}`, forecastv1connect.ForecastServiceSetThresholdProcedure,
				&forecastv1.SetThresholdRequest{AccountId: acc, LowBalance: &commonv1.Money{Amount: "1", Currency: "EUR"}}, &forecastv1.SetThresholdResponse{}},
		} {
			code, body := rpctest.Do(t, h, c.method, c.target, c.body)
			rc, reason := rpctest.Call(t, h, c.procedure, c.req, c.resp)
			if code != rc || rpctest.Problem(t, body) != reason {
				t.Errorf("%v %s %s: REST %d %s, RPC %d %s", err, c.method, c.target, code, body, rc, reason)
			}
		}
	}
	// What REST leaves to the use case, RPC refuses before it, as a field violation.
	uc := &contractUseCases{f: contractForecast()}
	h := contractApp(t, uc)
	for _, req := range []struct {
		procedure string
		msg       proto.Message
	}{
		{forecastv1connect.ForecastServiceGetForecastProcedure, &forecastv1.GetForecastRequest{Days: proto.Int32(3)}},
		{forecastv1connect.ForecastServiceGetForecastProcedure, &forecastv1.GetForecastRequest{Scope: 9}},
		{forecastv1connect.ForecastServiceSetThresholdProcedure, &forecastv1.SetThresholdRequest{AccountId: "x"}},
		{forecastv1connect.ForecastServiceSetThresholdProcedure, &forecastv1.SetThresholdRequest{AccountId: acc,
			LowBalance: &commonv1.Money{Amount: "1e5", Currency: "EUR"}}},
	} {
		if code, reason := rpctest.Call(t, h, req.procedure, req.msg, &forecastv1.GetForecastResponse{}); code != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%v: %d %s", req.msg, code, reason)
		}
	}
	if uc.setCalls != 0 {
		t.Errorf("an invalid threshold reached the use case")
	}
}
