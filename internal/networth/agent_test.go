package networth

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool/toolconfirmation"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1/networthv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// networth_status through the generated tool over the real AgentServer: each spouse reads what their
// «Капитал» shows for the scope they ask, and the other's private items never.

type agentToolCtx struct {
	agent.ToolContext
	ctx context.Context
}

func (c agentToolCtx) Deadline() (time.Time, bool)                        { return c.ctx.Deadline() }
func (c agentToolCtx) Done() <-chan struct{}                              { return c.ctx.Done() }
func (c agentToolCtx) Err() error                                         { return c.ctx.Err() }
func (c agentToolCtx) Value(k any) any                                    { return c.ctx.Value(k) }
func (agentToolCtx) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

func statusTool(t *testing.T, f *fixture) func(s scope.Scope, args map[string]any) map[string]any {
	t.Helper()
	srvs, err := rpc.New(rpc.Config{Logger: discard, AgentScopes: lhtools.ScopesFor})
	if err != nil {
		t.Fatal(err)
	}
	networthv1connect.RegisterNetWorthAgentServiceHandler(srvs.Agent, &AgentServer{uc: f.svc})
	built, err := lhtools.Tools(srvs.AgentClient())
	if err != nil {
		t.Fatal(err)
	}
	var tl agenttools.Tool
	for _, x := range built {
		if x.Name() == "networth_status" {
			tl = x
		}
	}
	return func(s scope.Scope, args map[string]any) map[string]any {
		t.Helper()
		run, ok := tl.Build(s).(interface {
			Run(ctx agent.ToolContext, args any) (map[string]any, error)
		})
		if !ok {
			t.Fatal("networth_status is not an ADK function tool")
		}
		ctx := agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok"})
		out, err := run.Run(agentToolCtx{ctx: ctx}, args)
		if err != nil {
			t.Fatalf("networth_status: %v", err)
		}
		return out
	}
}

func itemNames(out map[string]any) map[string]map[string]any {
	names := map[string]map[string]any{}
	for _, x := range out["items"].([]any) {
		it := x.(map[string]any)
		names[it["name"].(string)] = it
	}
	return names
}

func TestNetWorthStatusFollowsTheScope(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, _, _ := household(f)
	a, b := f.hh.A, f.hh.B
	if err := f.svc.SetShares(ctx, a, ItemKey{ItemBank, joint.ID}, []Share{{a.UserID, m("70")}, {b.UserID, m("30")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateAsset(ctx, a, Asset{Kind: AssetValuables, Name: "Uhr", Value: m("3000"), Note: "Erbstück"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateAsset(ctx, b, Asset{Kind: AssetCar, Name: "VW Golf", Value: m("12000"), Shared: true}); err != nil {
		t.Fatal(err)
	}
	bSavings := f.fin.add(finport.AccountBalance{OwnerID: b.UserID, Name: "B Tagesgeld", Kind: "savings", Currency: "EUR",
		Balance: mp("5000.00"), BalanceAt: balAt("2026-11-20")})
	if err := f.svc.SetOptIn(ctx, b, ItemKey{ItemBank, bSavings.ID}, true); err != nil {
		t.Fatal(err)
	}
	status := statusTool(t, f)

	// Anna's own view: her private items and her 70 % of the joint account.
	mine := status(a, map[string]any{"whose": "mine"})
	if mine["view"] != "mine" {
		t.Fatalf("view = %v", mine["view"])
	}
	items := itemNames(mine)
	if items["Uhr"] == nil || items["Joint"] == nil || items["B Giro"] != nil || items["B Tagesgeld"] != nil {
		t.Fatalf("Anna mine items = %v", items)
	}
	if j := items["Joint"]; j["my_pct"] != "70.00" || j["my_value"].(map[string]any)["amount"] != "700.00" || j["shared"] != true ||
		j["url"] != "/plan/networth?item=bank:"+joint.ID.String() {
		t.Fatalf("joint = %v", j)
	}

	// The default (all) is the caller's own view, private items included, as «Капитал» shows «Все».
	if all := status(a, map[string]any{}); all["view"] != "mine" || itemNames(all)["Uhr"] == nil {
		t.Fatalf("Anna all = %v", all)
	}

	// Boris, household: the shared items and his opted-in savings; never Anna's watch or giro, in
	// items, members or anywhere else in the answer.
	hh := status(b, map[string]any{"whose": "household"})
	if hh["view"] != "household" {
		t.Fatalf("view = %v", hh["view"])
	}
	items = itemNames(hh)
	if items["Joint"] == nil || items["VW Golf"] == nil || items["B Tagesgeld"] == nil {
		t.Fatalf("Boris household items = %v", items)
	}
	raw, _ := json.Marshal(hh)
	for _, private := range []string{"Uhr", "A Giro", "Erbstück", "3000"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("Boris sees Anna's private %q: %s", private, raw)
		}
	}
	if len(hh["members"].([]any)) != 2 {
		t.Fatalf("members = %v", hh["members"])
	}
	// The names are text from a bank or a person: the envelope marks them as data.
	_, env := agenttools.Sealer{Sources: agenttools.SourceTable{"networth_status": {
		Untrusted: []string{agenttools.SourceStatement, agenttools.SourceUser}}}}.Seal("networth_status", hh, b.UserID)
	for _, p := range []string{"items[].name", "members[].name"} {
		if env.Untrusted[p].Source != agenttools.SourceStatement {
			t.Errorf("envelope %s = %+v", p, env.Untrusted)
		}
	}
	raw, _ = json.Marshal(status(b, map[string]any{"whose": "mine"}))
	if strings.Contains(string(raw), "Uhr") || strings.Contains(string(raw), "A Giro") {
		t.Fatalf("Boris mine sees Anna's private items: %s", raw)
	}
}
