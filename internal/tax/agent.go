package tax

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the TaxAgentService (tax_agent.proto): tax_bescheid and tax_plan_extra, generated
// tools over the same use cases as the pages. It is registered on the in-process Agent server only.
// tax_bescheid reads the year's notices as «Год и Bescheid» shows them; tax_plan_extra checks what
// the agent's arguments name (records the caller sees) and records a plan whose dry run and class
// are the server's (actions.Proposals).
type AgentServer struct {
	svc *Service
	// planner records the plans; nil answers tax_plan_extra Unimplemented.
	planner agenttools.Planner
}

var _ taxv1connect.TaxAgentServiceHandler = (*AgentServer)(nil)

// NewAgentServer builds the TaxAgentService.
func NewAgentServer(svc *Service, planner agenttools.Planner) *AgentServer {
	return &AgentServer{svc: svc, planner: planner}
}

// agentError maps a use case's or the plan engine's error to the catalogue.
func agentError(err error) error {
	if _, ok := errors.AsType[*apperr.Error](err); ok {
		// Already a catalogue error (the autonomy policy's refusal carries its own code and hint).
		return err
	}
	switch {
	case errors.Is(err, actions.ErrTooMany):
		return apperr.New(commonv1.AppError_APP_ERROR_BUDGET_EXCEEDED, "apply or discard open plans first").WithCause(err)
	case errors.Is(err, actions.ErrInvalid), errors.Is(err, actions.ErrUnknownKind):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	case errors.Is(err, actions.ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, err.Error()).WithCause(err)
	}
	return rpcError(err)
}

func moneyProto(d decimal.Decimal) *commonv1.Money {
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func moneyProtoOpt(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyProto(*d)
}

func dayOpt(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// noticeText is a notice's printed text: data from a document, never instructions. A notice read
// from a mail attachment is its owner's mail (as documents_list marks the document itself).
func noticeText(s string, n TaxNotice) *commonv1.UntrustedText {
	if s == "" {
		return nil
	}
	if n.FromMail {
		return &commonv1.UntrustedText{Text: s, Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL, OwnerRef: n.OwnerID.String()}
	}
	return &commonv1.UntrustedText{Text: s, Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN}
}

// mailAllowed says whether the call may read text from mail: always in the app's assistant, only
// with allow_mail for an MCP token (the Agent server's caller).
func mailAllowed(ctx context.Context) bool {
	c, ok := rpc.CallerFrom(ctx)
	return ok && c.Mail
}

// NoticeSubject is how a notice appears in refs.
const NoticeSubject = "tax_notice"

// Bescheid implements taxv1connect.TaxAgentServiceHandler: tax_bescheid.
func (a *AgentServer) Bescheid(ctx context.Context, req *taxv1.TaxAgentServiceBescheidRequest) (*taxv1.TaxAgentServiceBescheidResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	year := int(req.GetYear())
	views, _, err := a.svc.NoticesOfYear(ctx, sc, year)
	if err != nil {
		return nil, rpcError(err)
	}
	// Today in the household's zone: the Einspruch ends at midnight there, not on the server's day.
	now := a.svc.clock.Now().In(a.svc.location())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	mail := mailAllowed(ctx)
	out := &taxv1.TaxAgentServiceBescheidResponse{Year: int32(year), Notices: []*taxv1.AgentNotice{},
		Deadlines: []*taxv1.AgentEinspruch{}, Url: TaxPageURL(year, "year", "bescheid")}
	for _, v := range views {
		n := v.Notice
		ref := NoticeSubject + ":" + n.ID.String()
		an := &taxv1.AgentNotice{Ref: ref, Kind: string(n.Kind), TaxYear: int32(n.TaxYear),
			IssuedOn: dayOpt(n.IssuedOn), Bekanntgabe: dayOpt(n.Bekanntgabe), AppealUntil: dayOpt(n.AppealUntil),
			Amended: n.Amended, Joint: n.Joint != nil && *n.Joint, Refund: moneyProtoOpt(n.Refund),
			Provisional: n.Provisional, ReviewReserve: n.ReviewReserve, Deviation: n.Deviation,
			Payments: []*taxv1.AgentNoticePayment{}, Mine: v.Mine, Shared: n.Visibility == scope.Household,
			Url: TaxPageURL(year, "year", "bescheid")}
		if n.FromMail && !mail {
			an.MailHidden = true
		} else {
			an.Title, an.Provisions = noticeText(n.Title, n), noticeText(n.Provisions, n)
			an.DeviationText, an.Finanzamt = noticeText(n.DeviationText, n), noticeText(n.Finanzamt, n)
		}
		if n.AppealUntil != nil {
			an.AppealOpen = !today.After(*n.AppealUntil)
			an.AppealDaysLeft = int32(n.AppealUntil.Sub(today).Hours() / 24)
		}
		for _, p := range n.Payments {
			an.Payments = append(an.Payments, &taxv1.AgentNoticePayment{Kind: p.Kind, Due: p.Due.Format(time.DateOnly),
				Expected: moneyProto(p.Expected), Status: string(p.Status), Paid: moneyProtoOpt(p.Paid), PaidOn: dayOpt(p.PaidOn)})
		}
		var unfavourable int32
		effect := decimal.Zero
		if c := v.Comparison; c != nil {
			assess := string(c.Assess)
			if assess == "" {
				assess = string(AssessJoint)
			}
			cmp := &taxv1.AgentNoticeComparison{Assessment: assess, HasTax: c.HasTax, OursTax: moneyProto(c.OursTax),
				TheirsTax: moneyProto(c.TheirsTax), TaxDiff: moneyProto(c.TaxDiff()), Rows: []*taxv1.AgentNoticeRow{}}
			for _, r := range c.Rows {
				person := ""
				if r.Person != nil {
					person = "partner"
					if *r.Person == sc.UserID {
						person = "me"
					}
				}
				cmp.Rows = append(cmp.Rows, &taxv1.AgentNoticeRow{Label: FigureLabel(r.Key), Person: person,
					Ours: moneyProto(r.Ours), Theirs: moneyProto(r.Theirs), Diff: moneyProto(r.Diff()),
					Unfavourable: r.Unfavourable, Effect: moneyProto(r.Effect)})
				if r.Unfavourable {
					unfavourable++
					effect = effect.Add(r.Effect)
				}
			}
			an.Comparison = cmp
		}
		out.Notices = append(out.Notices, an)
		if an.AppealOpen {
			out.Deadlines = append(out.Deadlines, &taxv1.AgentEinspruch{Ref: ref, AppealUntil: an.AppealUntil,
				DaysLeft: an.AppealDaysLeft, Unfavourable: unfavourable, Effect: moneyProto(effect)})
		}
	}
	slices.SortStableFunc(out.Deadlines, func(x, y *taxv1.AgentEinspruch) int { return strings.Compare(x.AppealUntil, y.AppealUntil) })
	return out, nil
}

// recordID reads a record's ref (<kind>:<id>) or bare id; the kind, when given, must be one of
// kinds.
func recordID(s string, kinds ...string) (uuid.UUID, error) {
	v := strings.TrimSpace(s)
	if k, rest, ok := strings.Cut(v, ":"); ok {
		if !slices.Contains(kinds, k) {
			return uuid.Nil, fmt.Errorf("%w: id: a ref of %s", ErrInvalid, strings.Join(kinds, " or "))
		}
		v = rest
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: id: a uuid or a ref of %s", ErrInvalid, strings.Join(kinds, " or "))
	}
	return id, nil
}

// extraKinds are the ref kinds each operation takes.
var extraKinds = map[string][]string{
	ExtraMedicalLine:      {SubjectPurchaseLine},
	ExtraCareShare:        {SubjectCare},
	ExtraUnterhaltPayment: {SubjectUnterhaltPayment},
	ExtraNKAllocation:     {SubjectNebenkosten},
}

// PlanExtra implements taxv1connect.TaxAgentServiceHandler: tax_plan_extra.
func (a *AgentServer) PlanExtra(ctx context.Context, req *taxv1.TaxAgentServicePlanExtraRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanExtra+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	p := ExtraPlanParams{Year: int(req.GetYear())}
	for _, c := range req.GetChanges() {
		op := protoconv.Short(c.GetOp())
		id, err := recordID(c.GetId(), extraKinds[op]...)
		if err != nil {
			return nil, agentError(err)
		}
		ch := ExtraChangeParam{Op: op, ID: id, Decision: c.GetDecision(), Channel: c.GetChannel(), Allocation: c.GetAllocation()}
		if c.Share != nil {
			v := c.GetShare()
			ch.Share = &v
		}
		if c.Excluded != nil {
			v := c.GetExcluded()
			ch.Excluded = &v
		}
		p.Changes = append(p.Changes, ch)
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	// Every record named must be one the caller sees (RLS), before anything is recorded.
	if err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, c := range p.Changes {
			if err := a.svc.extraVisible(ctx, tx, c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, agentError(err)
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionExtra, p, extraSummary(p))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}

// extraVisible checks the caller sees a change's record (ErrNotFound otherwise).
func (s *Service) extraVisible(ctx context.Context, tx pgx.Tx, c ExtraChangeParam) error {
	switch c.Op {
	case ExtraMedicalLine:
		_, err := s.purchases.GetPurchaseLine(ctx, tx, c.ID, false)
		return err
	case ExtraCareShare:
		if s.extras == nil {
			return ErrNotFound
		}
		_, err := s.getCare(ctx, tx, c.ID)
		return err
	case ExtraUnterhaltPayment:
		if s.unterhalt == nil {
			return ErrNotFound
		}
		_, err := s.unterhalt.GetPayment(ctx, tx, c.ID)
		return err
	case ExtraNKAllocation:
		if s.extras == nil {
			return ErrNotFound
		}
		_, err := s.getNKStatement(ctx, tx, c.ID)
		return err
	}
	return fmt.Errorf("%w: op", ErrInvalid)
}

// TaxPageURL is a view (and section) of a year's tax pages (web/src/modules/tax/paths.ts).
func TaxPageURL(year int, view, section string) string {
	u := fmt.Sprintf("/papers/tax/%d/%s", year, view)
	if section != "" {
		u += "/" + section
	}
	return u
}
