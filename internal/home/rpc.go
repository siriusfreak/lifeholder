package home

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	homev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/home/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/home/v1/homev1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is the HomeService of the web app.
type RPCServer struct{ svc *Service }

var _ homev1connect.HomeServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(svc *Service) *RPCServer { return &RPCServer{svc: svc} }

func rpcError(err error) error {
	if errors.Is(err, scope.ErrMissing) {
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	}
	return err
}

func eur(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return money.ToProto(money.New(*d, "EUR"))
}

func point(p Point) *homev1.ForecastPoint {
	v := p.Amount
	return &homev1.ForecastPoint{Date: p.Date.Format(time.DateOnly), Balance: eur(&v)}
}

func riskToProto(r actions.Risk) homev1.RiskClass {
	v, _ := protoconv.Enum[homev1.RiskClass](strings.ToLower(string(r)))
	return v
}

func surfaceToProto(s string) homev1.Surface {
	v, _ := protoconv.Enum[homev1.Surface](s)
	return v
}

// partOf maps the request's parts to the service's.
var partOf = map[homev1.BriefPart]Part{
	homev1.BriefPart_BRIEF_PART_DECISIONS: PartDecisions,
	homev1.BriefPart_BRIEF_PART_ACTIVITY:  PartActivity,
	homev1.BriefPart_BRIEF_PART_MONEY:     PartMoney,
	homev1.BriefPart_BRIEF_PART_FORECAST:  PartForecast,
	homev1.BriefPart_BRIEF_PART_NET_WORTH: PartNetWorth,
	homev1.BriefPart_BRIEF_PART_SOURCES:   PartSources,
}

// GetBrief implements homev1connect.HomeServiceHandler.
func (h *RPCServer) GetBrief(ctx context.Context, req *homev1.GetBriefRequest) (*homev1.GetBriefResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	whose, err := scope.ListScopeFromProto(req.GetScope())
	if err != nil {
		return nil, apperr.Under("scope", err)
	}
	var parts Part
	for _, p := range req.GetParts() {
		parts |= partOf[p]
	}
	if parts == 0 {
		parts = AllParts
	}
	b, err := h.svc.BriefParts(ctx, sc, Whose(whose), int(req.GetDays()), parts)
	if err != nil {
		return nil, rpcError(err)
	}
	return briefToProto(b, parts), nil
}

// briefToProto is the brief of parts as GetBrief answers it.
func briefToProto(b Brief, parts Part) *homev1.GetBriefResponse {
	// spouse_shared_changes is the previous releases' name of others_shared_changes: both are filled
	// for one release (ADR 0008 §7).
	out := &homev1.GetBriefResponse{Today: b.Today.Format(time.DateOnly), OthersSharedChanges: int32(b.OthersChanges),
		SpouseSharedChanges: int32(b.OthersChanges)}
	if parts&PartDecisions != 0 {
		out.Decisions = &homev1.Decisions{Total: int32(b.Decisions.Total), SecondApprovals: int32(b.Decisions.Spouse)}
		for _, r := range []actions.Risk{actions.RiskR, actions.RiskP, actions.RiskC1, actions.RiskC2, actions.RiskC3, actions.RiskX} {
			if n := b.Decisions.ByRisk[r]; n > 0 {
				out.Decisions.ByRisk = append(out.Decisions.ByRisk, &homev1.RiskCount{RiskClass: riskToProto(r), Count: int32(n)})
			}
		}
	}
	k := b.Kpis
	if k.Spending != nil {
		out.Kpis = append(out.Kpis, &homev1.Kpi{Key: homev1.KpiKey_KPI_KEY_SPENDING, Value: eur(k.Spending), Previous: eur(k.PrevSpending)})
	}
	if k.Income != nil {
		out.Kpis = append(out.Kpis, &homev1.Kpi{Key: homev1.KpiKey_KPI_KEY_INCOME, Value: eur(k.Income)})
	}
	if k.FreeUntilMonthEnd != nil {
		out.Kpis = append(out.Kpis, &homev1.Kpi{Key: homev1.KpiKey_KPI_KEY_FREE_UNTIL_MONTH_END, Value: eur(k.FreeUntilMonthEnd)})
	}
	if k.NetWorth != nil {
		out.Kpis = append(out.Kpis, &homev1.Kpi{Key: homev1.KpiKey_KPI_KEY_NET_WORTH, Value: eur(k.NetWorth), Previous: eur(k.PrevNetWorth),
			Count: int32(k.NetWorthExcluded)})
	}
	if f := b.Forecast; f != nil {
		pf := &homev1.Forecast{Now: point(f.Now), Low: point(f.Low), End: point(f.End), Days: int32(len(f.Points)),
			ExcludedAccounts: int32(f.Excluded), DueIn: eur(&f.DueIn), DueOut: eur(&f.DueOut),
			UnreliableAccounts: f.Unreliable}
		for _, p := range f.Points {
			pf.Points = append(pf.Points, point(p))
		}
		out.Forecast = pf
	}
	if b.Sources != nil {
		src := &homev1.Sources{Total: int32(len(b.Sources))}
		for _, s := range b.Sources {
			// Counted as «Источники» counts them: ok of all; failing and stale are the issues, an
			// idle source (nothing ran yet) is neither.
			switch s.Status {
			case "ok":
				src.Ok++
			case "idle":
			default:
				iss := &homev1.SourceIssue{Source: s.Key, Status: s.Status}
				if s.LastSuccessAt != nil {
					iss.LastSuccessAt = timestamppb.New(*s.LastSuccessAt)
				}
				src.Issues = append(src.Issues, iss)
			}
		}
		out.Sources = src
	}
	for _, a := range b.Activity {
		out.AgentActivity = append(out.AgentActivity, sessionToProto(a))
	}
	return out
}

func sessionToProto(a actions.SessionSummary) *homev1.SessionActivity {
	out := &homev1.SessionActivity{SessionId: a.ID.String(),
		Surface: surfaceToProto(a.Surface), ClientLabel: a.ClientLabel, State: a.State,
		StartedAt: timestamppb.New(a.StartedAt), LastActivityAt: timestamppb.New(a.LastActivityAt), Calls: int32(a.Calls),
		Plans: int32(a.Plans), Waiting: int32(a.Waiting), Applied: int32(a.Applied), Reverted: int32(a.Reverted),
		Failed: int32(a.Failed), ReadUntrusted: a.Provenance.ReadUntrusted, MailTaint: a.Provenance.MailTaint}
	if a.ConversationID != nil {
		out.ConversationId = a.ConversationID.String()
	}
	return out
}

// DefaultSessionDays is how far back ListSessions reaches without days.
const DefaultSessionDays = 7

// ListSessions implements homev1connect.HomeServiceHandler.
func (h *RPCServer) ListSessions(ctx context.Context, req *homev1.ListSessionsRequest) (*homev1.ListSessionsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	days := int(req.GetDays())
	if days <= 0 {
		days = DefaultSessionDays
	}
	f := actions.SessionFilter{Since: h.svc.d.Now().AddDate(0, 0, -days), Limit: page.Size(req.GetPageSize())}
	if c := req.GetConversationId(); c != "" {
		id, err := uuid.Parse(c)
		if err != nil {
			return nil, apperr.Field("conversation_id", "string.uuid", "must be a UUID")
		}
		f.ConversationID = &id
	}
	items, err := h.svc.d.Sessions.List(ctx, sc, f)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &homev1.ListSessionsResponse{}
	for _, a := range items {
		out.Items = append(out.Items, sessionToProto(a))
	}
	return out, nil
}

// The feed token is the last change's (at, id, event), so polling with it returns only newer ones.
func feedToken(c actions.FeedCursor) string {
	raw := c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID.String() + "|" + c.Event
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func parseFeedToken(tok string) (actions.FeedCursor, error) {
	bad := apperr.Field("page_token", "lifeholder.page_token", "must be a page token from a previous response")
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return actions.FeedCursor{}, bad
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 3 {
		return actions.FeedCursor{}, bad
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return actions.FeedCursor{}, bad
	}
	id := uuid.Nil
	if parts[1] != uuid.Nil.String() {
		if id, err = uuid.Parse(parts[1]); err != nil {
			return actions.FeedCursor{}, bad
		}
	}
	return actions.FeedCursor{At: at, ID: id, Event: parts[2]}, nil
}

// ListChangesSince implements homev1connect.HomeServiceHandler.
func (h *RPCServer) ListChangesSince(ctx context.Context, req *homev1.ListChangesSinceRequest) (*homev1.ListChangesSinceResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var cur actions.FeedCursor
	switch {
	case req.GetPageToken() != "":
		if cur, err = parseFeedToken(req.GetPageToken()); err != nil {
			return nil, err
		}
	case req.GetSince() != nil:
		cur.At = req.GetSince().AsTime()
	}
	q := actions.FeedQuery{Cursor: cur, Limit: page.Size(req.GetPageSize()), NewestFirst: req.GetNewestFirst()}
	for _, ev := range req.GetEvents() {
		if name := protoconv.Short(ev); name != "" {
			q.Events = append(q.Events, name)
		}
	}
	items, more, err := h.svc.Changes(ctx, sc, q)
	if err != nil {
		return nil, rpcError(err)
	}
	if cur.At.IsZero() {
		cur.At = h.svc.d.Now().Add(-FeedWindow)
	}
	out := &homev1.ListChangesSinceResponse{HasMore: more}
	newest := cur
	for _, c := range items {
		ev, _ := protoconv.Enum[homev1.ChangeEvent](c.Event)
		pc := &homev1.Change{DecisionId: c.ID.String(), Event: ev, At: timestamppb.New(c.At), Kind: c.Kind,
			RiskClass: riskToProto(c.Risk), IsMine: c.Mine, Surface: surfaceToProto(c.Surface), ClientLabel: c.ClientLabel,
			Records: int32(c.Records), Shared: c.Shared, PrivateSource: c.Private, Status: string(c.Status),
			DecidedByMe: c.DecidedByMe, RevertedByMe: c.RevertedByMe, Reverted: int32(c.Reverted), Skipped: int32(c.Skipped)}
		if c.SessionID != nil {
			pc.SessionId = c.SessionID.String()
		}
		out.Items = append(out.Items, pc)
		if next := (actions.FeedCursor{At: c.At, ID: c.ID, Event: c.Event}); c.At.After(newest.At) || !q.NewestFirst {
			newest = next
		}
	}
	// An entry is dated by its transaction's start (now()), not its commit: a change that commits
	// after a later one would fall behind a cursor already past it. The last page's cursor stays
	// FeedSettle back, so the next poll sees such a change (and again the few after it).
	if settle := h.svc.d.Now().Add(-FeedSettle); !more && newest.At.After(settle) {
		newest = actions.FeedCursor{At: settle}
		if settle.Before(cur.At) {
			newest = cur
		}
	}
	out.NextPageToken = feedToken(newest)
	return out, nil
}
