package home

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	homev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/home/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/home/v1/homev1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type noteAction struct{}

func (noteAction) Kind() string                  { return "test.note" }
func (noteAction) ParamsSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (noteAction) MCPApplicable()                {}
func (noteAction) Execute(context.Context, actions.Run) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (noteAction) Revert(context.Context, actions.Run, json.RawMessage) error { return nil }

type fakeMoney struct {
	mu    sync.Mutex
	whose Whose
	calls [][2]time.Time
}

func (f *fakeMoney) Totals(_ context.Context, _ scope.Scope, whose Whose, from, to time.Time) (MonthTotals, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whose = whose
	f.calls = append(f.calls, [2]time.Time{from, to})
	if from.Day() == 1 && from.Month() == time.November {
		return MonthTotals{Income: decimal.RequireFromString("6400"), Spending: decimal.RequireFromString("2840")}, nil
	}
	return MonthTotals{Income: decimal.RequireFromString("6300"), Spending: decimal.RequireFromString("3090")}, nil
}

type fakeForecast struct{ fail, unknown bool }

func day(s string) time.Time {
	t, _ := time.Parse(time.DateOnly, s)
	return t
}

func (f fakeForecast) Balance(context.Context, scope.Scope, Whose, int) (Series, error) {
	if f.fail {
		return Series{}, errors.New("forecast down")
	}
	if f.unknown {
		return Series{Points: []Point{{day("2026-11-28"), decimal.Zero}, {day("2026-11-30"), decimal.Zero}}, Excluded: 3}, nil
	}
	return Series{Points: []Point{{day("2026-11-28"), decimal.RequireFromString("8420")}, {day("2026-11-30"), decimal.RequireFromString("1260")},
		{day("2026-12-24"), decimal.RequireFromString("-150")}, {day("2027-01-27"), decimal.RequireFromString("9780")}}, Accounts: 2, Excluded: 1,
		// A charge of 117 € is expected today: the line has it from today on, «now» does not.
		Now: new(decimal.RequireFromString("8537")), DueOut: decimal.RequireFromString("-117"),
		// A card account whose feed drifts is not in the line: the card names it.
		Unreliable: []string{"Kreditkarte"}}, nil
}

func (f fakeForecast) NetWorth(context.Context, scope.Scope, Whose) (Series, error) {
	if f.unknown {
		return Series{Points: []Point{{day("2026-11-28"), decimal.Zero}}, Excluded: 3}, nil
	}
	return Series{Points: []Point{{day("2026-09-30"), decimal.RequireFromString("47000")}, {day("2026-10-31"), decimal.RequireFromString("48034")},
		{day("2026-11-28"), decimal.RequireFromString("48900")}}, Accounts: 3, Excluded: 1}, nil
}

type fakeSources struct{}

func (fakeSources) Sources(context.Context, scope.Scope) ([]Source, error) {
	at := day("2026-11-27")
	return []Source{{Key: "bank:beispielbank", Status: "stale", LastSuccessAt: &at}, {Key: "gmail", Status: "ok"}, {Key: "drive", Status: "idle"}}, nil
}

func TestBriefAndFeed(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(noteAction{})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(d, reg, client)
	sessions := actions.NewSessions(d, nil)
	sid, err := sessions.Track(ctx, h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: uuid.New(), ClientLabel: "Ноутбук Анны"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := props.Plan(ctx, h.A, actions.NewProposal{Kind: "test.note", Origin: actions.OriginChat, SessionID: sid}); err != nil {
			t.Fatal(err)
		}
	}
	money := &fakeMoney{}
	loc := time.FixedZone("CET", 3600)
	now := func() time.Time { return time.Date(2026, 11, 28, 9, 41, 0, 0, loc) }
	svc, err := NewService(Deps{Proposals: props, Sessions: sessions, Money: money, Forecast: fakeForecast{}, Sources: fakeSources{}, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.Brief(ctx, h.A, "household", 0)
	if err != nil {
		t.Fatal(err)
	}
	if b.Decisions.Total != 2 || b.Decisions.ByRisk[actions.RiskC1] != 2 || money.whose != "household" {
		t.Fatalf("decisions = %+v (whose %q)", b.Decisions, money.whose)
	}
	if len(money.calls) != 2 || !money.calls[0][0].Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, loc)) &&
		!money.calls[1][0].Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, loc)) {
		t.Fatalf("periods = %v", money.calls)
	}
	k := b.Kpis
	if k.Spending.String() != "2840" || k.PrevSpending.String() != "3090" || k.Income.String() != "6400" ||
		k.FreeUntilMonthEnd.String() != "1260" || k.NetWorth.String() != "48900" || k.PrevNetWorth.String() != "48034" {
		t.Fatalf("kpis = %v %v %v %v %v %v", k.Spending, k.PrevSpending, k.Income, k.FreeUntilMonthEnd, k.NetWorth, k.PrevNetWorth)
	}
	if b.Forecast == nil || b.Forecast.Low.Amount.String() != "-150" || b.Forecast.End.Amount.String() != "9780" ||
		b.Forecast.Now.Amount.String() != "8537" || !b.Forecast.Now.Date.Equal(day("2026-11-28")) ||
		b.Forecast.DueOut.String() != "-117" || !b.Forecast.DueIn.IsZero() || len(b.Forecast.Unreliable) != 1 {
		t.Fatalf("forecast = %+v", b.Forecast)
	}
	if len(b.Activity) != 1 || b.Activity[0].ID != sid || b.Activity[0].Plans != 2 || b.Activity[0].Waiting != 2 {
		t.Fatalf("activity = %+v", b.Activity)
	}
	// The other member: none of the author's sessions or private plans.
	sb, err := svc.Brief(ctx, h.B, "", 0)
	if err != nil || sb.Decisions.Total != 0 || len(sb.Activity) != 0 || sb.OthersChanges != 0 {
		t.Fatalf("other member's brief = %+v %v", sb, err)
	}
	// A failing figure leaves it out; Home still answers.
	broken, _ := NewService(Deps{Proposals: props, Sessions: sessions, Forecast: fakeForecast{fail: true}, Now: now})
	if bb, err := broken.Brief(ctx, h.A, "", 0); err != nil || bb.Forecast != nil || bb.Kpis.FreeUntilMonthEnd != nil ||
		bb.Kpis.Spending != nil || bb.Kpis.NetWorth == nil {
		t.Fatalf("broken brief = %+v %v", bb, err)
	}
	// No account with a balance: the figures are unknown, not 0 €, and are left out.
	unknown, _ := NewService(Deps{Proposals: props, Sessions: sessions, Forecast: fakeForecast{unknown: true}, Now: now})
	if ub, err := unknown.Brief(ctx, h.A, "", 0); err != nil || ub.Forecast != nil || ub.Kpis.NetWorth != nil || ub.Kpis.FreeUntilMonthEnd != nil {
		t.Fatalf("brief without balances = %+v %v", ub, err)
	}
	if b.Kpis.NetWorthExcluded != 1 || b.Forecast == nil || b.Forecast.Excluded != 1 {
		t.Fatalf("excluded accounts = %d %+v", b.Kpis.NetWorthExcluded, b.Forecast)
	}
	if _, err := NewService(Deps{}); err == nil {
		t.Fatal("a service without the queue")
	}

	// Over Connect.
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), h.A)))
		})
	}
	srvs, err := rpc.New(rpc.Config{})
	if err != nil {
		t.Fatal(err)
	}
	homev1connect.RegisterHomeServiceHandler(srvs.Public, NewRPCServer(svc))
	if err := srvs.Mount(mux, httpx.Chain{withScope, httpx.CSRF(rpctest.Origin)}); err != nil {
		t.Fatal(err)
	}
	path := "/" + homev1connect.HomeServiceName + "/"
	var br homev1.GetBriefResponse
	if code, reason := rpctest.Call(t, mux, path+"GetBrief", &homev1.GetBriefRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}, &br); code != http.StatusOK {
		t.Fatalf("GetBrief = %d %s", code, reason)
	}
	if br.GetToday() != "2026-11-28" || br.GetDecisions().GetTotal() != 2 || len(br.GetKpis()) != 4 ||
		br.GetKpis()[0].GetKey() != homev1.KpiKey_KPI_KEY_SPENDING || br.GetKpis()[0].GetValue().GetAmount() != "2840.00" ||
		br.GetKpis()[0].GetPrevious().GetAmount() != "3090.00" || br.GetForecast().GetLow().GetDate() != "2026-12-24" ||
		len(br.GetForecast().GetPoints()) != 4 || br.GetForecast().GetNow().GetBalance().GetAmount() != "8537.00" ||
		br.GetForecast().GetDueOut().GetAmount() != "-117.00" || br.GetForecast().GetDueIn().GetAmount() != "0.00" ||
		len(br.GetForecast().GetUnreliableAccounts()) != 1 || br.GetForecast().GetUnreliableAccounts()[0] != "Kreditkarte" || br.GetSources().GetOk() != 1 || br.GetSources().GetTotal() != 3 ||
		len(br.GetSources().GetIssues()) != 1 || br.GetSources().GetIssues()[0].GetSource() != "bank:beispielbank" ||
		len(br.GetAgentActivity()) != 1 || br.GetAgentActivity()[0].GetSurface() != homev1.Surface_SURFACE_MCP ||
		br.GetAgentActivity()[0].GetClientLabel() != "Ноутбук Анны" {
		t.Fatalf("brief = %v", &br)
	}
	// A part on its own: only its fields; the others are left out as unknown.
	var mb homev1.GetBriefResponse
	if code, reason := rpctest.Call(t, mux, path+"GetBrief", &homev1.GetBriefRequest{Parts: []homev1.BriefPart{homev1.BriefPart_BRIEF_PART_MONEY}}, &mb); code != http.StatusOK {
		t.Fatalf("money part = %d %s", code, reason)
	}
	if mb.GetToday() != "2026-11-28" || len(mb.GetKpis()) != 2 || mb.GetKpis()[0].GetKey() != homev1.KpiKey_KPI_KEY_SPENDING ||
		mb.GetKpis()[1].GetKey() != homev1.KpiKey_KPI_KEY_INCOME || mb.GetForecast() != nil || mb.GetSources() != nil ||
		mb.GetDecisions() != nil || len(mb.GetAgentActivity()) != 0 {
		t.Fatalf("money part = %v", &mb)
	}
	var fb homev1.GetBriefResponse
	if code, reason := rpctest.Call(t, mux, path+"GetBrief", &homev1.GetBriefRequest{Parts: []homev1.BriefPart{
		homev1.BriefPart_BRIEF_PART_FORECAST, homev1.BriefPart_BRIEF_PART_ACTIVITY}}, &fb); code != http.StatusOK {
		t.Fatalf("forecast part = %d %s", code, reason)
	}
	if len(fb.GetKpis()) != 1 || fb.GetKpis()[0].GetKey() != homev1.KpiKey_KPI_KEY_FREE_UNTIL_MONTH_END ||
		len(fb.GetForecast().GetPoints()) != 4 || fb.GetDecisions() != nil || len(fb.GetAgentActivity()) != 1 {
		t.Fatalf("forecast and activity parts = %v", &fb)
	}
	if code, _ := rpctest.Call(t, mux, path+"GetBrief", &homev1.GetBriefRequest{Parts: []homev1.BriefPart{homev1.BriefPart_BRIEF_PART_UNSPECIFIED}}, &fb); code != http.StatusBadRequest {
		t.Fatalf("unspecified part = %d", code)
	}

	var feed homev1.ListChangesSinceResponse
	since := time.Now().Add(-time.Hour)
	if code, reason := rpctest.Call(t, mux, path+"ListChangesSince", &homev1.ListChangesSinceRequest{Since: tsOf(since)}, &feed); code != http.StatusOK {
		t.Fatalf("feed = %d %s", code, reason)
	}
	if len(feed.GetItems()) != 2 || feed.GetItems()[0].GetEvent() != homev1.ChangeEvent_CHANGE_EVENT_PROPOSED ||
		feed.GetItems()[0].GetSessionId() != sid.String() || feed.GetNextPageToken() == "" {
		t.Fatalf("feed = %v", &feed)
	}
	var again homev1.ListChangesSinceResponse
	// The last page's cursor stays FeedSettle back: a change whose transaction commits late is not
	// skipped, and the client dedupes the few entries it sees again.
	if code, _ := rpctest.Call(t, mux, path+"ListChangesSince", &homev1.ListChangesSinceRequest{PageToken: feed.GetNextPageToken()}, &again); code != http.StatusOK ||
		len(again.GetItems()) != 2 || again.GetItems()[1].GetDecisionId() != feed.GetItems()[1].GetDecisionId() || again.GetHasMore() {
		t.Fatalf("feed after its cursor = %d %v", code, &again)
	}
	var latest homev1.ListChangesSinceResponse
	if code, reason := rpctest.Call(t, mux, path+"ListChangesSince", &homev1.ListChangesSinceRequest{PageSize: 1, NewestFirst: true,
		Events: []homev1.ChangeEvent{homev1.ChangeEvent_CHANGE_EVENT_PROPOSED}}, &latest); code != http.StatusOK ||
		len(latest.GetItems()) != 1 || !latest.GetHasMore() || latest.GetItems()[0].GetDecisionId() != feed.GetItems()[1].GetDecisionId() {
		t.Fatalf("newest first = %d %s %v", code, reason, &latest)
	}
	if code, _ := rpctest.Call(t, mux, path+"ListChangesSince", &homev1.ListChangesSinceRequest{PageToken: "bm9wZQ"}, &again); code != http.StatusBadRequest {
		t.Fatalf("bad token = %d", code)
	}

	// The sessions of the week, and one conversation's (none: the session is an MCP one).
	var ss homev1.ListSessionsResponse
	if code, reason := rpctest.Call(t, mux, path+"ListSessions", &homev1.ListSessionsRequest{Days: new(int32(30))}, &ss); code != http.StatusOK ||
		len(ss.GetItems()) != 1 || ss.GetItems()[0].GetSessionId() != sid.String() || ss.GetItems()[0].GetWaiting() != 2 ||
		ss.GetItems()[0].GetConversationId() != "" {
		t.Fatalf("sessions = %d %s %v", code, reason, &ss)
	}
	var conv homev1.ListSessionsResponse
	if code, _ := rpctest.Call(t, mux, path+"ListSessions", &homev1.ListSessionsRequest{ConversationId: uuid.NewString()}, &conv); code != http.StatusOK ||
		len(conv.GetItems()) != 0 {
		t.Fatalf("conversation's sessions = %d %v", code, &conv)
	}
	if code, _ := rpctest.Call(t, mux, path+"ListSessions", &homev1.ListSessionsRequest{ConversationId: "nope"}, &conv); code != http.StatusBadRequest {
		t.Fatalf("bad conversation id = %d", code)
	}
}

func TestFeedToken(t *testing.T) {
	c := actions.FeedCursor{At: time.Date(2026, 11, 28, 9, 41, 0, 123456789, time.UTC), ID: uuid.New(), Event: actions.EventDecided}
	got, err := parseFeedToken(feedToken(c))
	if err != nil || !got.At.Equal(c.At) || got.ID != c.ID || got.Event != c.Event {
		t.Fatalf("round trip = %+v %v", got, err)
	}
	for _, bad := range []string{"!!", "YQ", feedToken(c)[:5]} {
		if _, err := parseFeedToken(bad); err == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
}

func tsOf(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

// The brief's count of the other members' agents' changes goes out under both names for one
// release: others_shared_changes and the previous releases' spouse_shared_changes.
func TestBriefFillsBothChangeCounts(t *testing.T) {
	out := briefToProto(Brief{OthersChanges: 3}, PartActivity)
	if out.GetOthersSharedChanges() != 3 || out.GetSpouseSharedChanges() != 3 {
		t.Fatalf("brief = %v", out)
	}
	b, err := rpc.Codec().MarshalOptions.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"others_shared_changes":3`, `"spouse_shared_changes":3`} {
		if !strings.Contains(strings.ReplaceAll(string(b), " ", ""), want) {
			t.Errorf("brief JSON %s lacks %s", b, want)
		}
	}
	var back homev1.GetBriefResponse
	if err := rpc.Codec().UnmarshalOptions.Unmarshal(b, &back); err != nil || back.GetOthersSharedChanges() != 3 {
		t.Fatalf("round trip = %v %v", &back, err)
	}
}
