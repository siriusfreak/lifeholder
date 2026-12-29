package settle

import (
	"context"

	"github.com/google/uuid"

	settlev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1/settlev1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the SettleAgentService (settle_agent.proto): settle_balance, the page's overview as
// an agent reads it, on the in-process Agent server only. It reads through the same use case as
// «Расчёты между нами»: the household's costs and transfers, never a member's income (the income
// split shows as shares only).
type AgentServer struct{ uc UseCases }

var _ settlev1connect.SettleAgentServiceHandler = (*AgentServer)(nil)

// SubjectEntry is how a transfer or adjustment appears in settle_balance.
const SubjectEntry = "settle_entry"

const (
	defaultAgentMonths  = 6
	defaultAgentEntries = 10
)

// whoIs names a member from the caller's side.
func whoIs(sc scope.Scope, id uuid.UUID) string {
	switch id {
	case uuid.Nil:
		return ""
	case sc.UserID:
		return "me"
	}
	return "partner"
}

// SettleBalance implements settlev1connect.SettleAgentServiceHandler: settle_balance.
func (a *AgentServer) SettleBalance(ctx context.Context, req *settlev1.SettleAgentServiceSettleBalanceRequest) (*settlev1.SettleAgentServiceSettleBalanceResponse, error) {
	return call(ctx, func(sc scope.Scope) (*settlev1.SettleAgentServiceSettleBalanceResponse, error) {
		o, err := a.uc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		st := o.Settings
		out := &settlev1.SettleAgentServiceSettleBalanceResponse{Settled: o.Balance.Settled(), Balance: eur(o.Balance.Amount),
			Months: []*settlev1.AgentSettleMonth{}, Entries: []*settlev1.AgentSettleEntry{}, Url: "/plan/settle",
			Split: &settlev1.AgentSettleSplit{Mode: protoconv.Of[settlev1.SplitMode](st.Mode),
				Reason: protoconv.Of[settlev1.ShareReason](o.ShareReason), Threshold: eur(st.Threshold),
				StartMonth: st.EffectiveStart.Format("2006-01"), Categories: append([]string{}, st.CountedCategories...),
				Configured: st.Configured, Members: []*settlev1.AgentSettleMember{}}}
		if !out.Settled {
			out.Debtor = whoIs(sc, o.Balance.DebtorID)
		}
		if p := o.Proposal; p != nil {
			out.Proposal = &settlev1.AgentSettleProposal{Payer: whoIs(sc, p.DebtorID), Amount: eur(p.Amount)}
			if p.JointAccountID != uuid.Nil {
				out.Proposal.JointAccount = &settlev1.AgentSettleAccount{Name: p.JointAccountName}
				out.Proposal.JointAmount = eur(p.JointAmount)
			}
		}
		for _, m := range o.Members {
			out.Split.Members = append(out.Split.Members, &settlev1.AgentSettleMember{Name: m.Name, Me: m.ID == sc.UserID,
				SharePct: m.SharePct.StringFixed(2), IncomeKnown: m.IncomeKnown})
		}
		months := int(req.GetMonths())
		if months == 0 {
			months = defaultAgentMonths
		}
		for i, m := range o.Months {
			if i == months {
				break
			}
			am := &settlev1.AgentSettleMonth{Month: m.Month.Format("2006-01"), Total: eur(m.Total)}
			for _, mm := range m.Members {
				fig := &settlev1.AgentSettleMemberMonth{Costs: eur(mm.Costs), Deposits: eur(mm.Deposits), Paid: eur(mm.Paid),
					Share: eur(mm.Share), Delta: eur(mm.Delta)}
				if mm.MemberID == sc.UserID {
					am.Me = fig
				} else {
					am.Partner = fig
				}
			}
			out.Months = append(out.Months, am)
		}
		entries := int(req.GetEntries())
		if entries == 0 {
			entries = defaultAgentEntries
		}
		for i, e := range o.Entries {
			if i == entries {
				break
			}
			out.Entries = append(out.Entries, &settlev1.AgentSettleEntry{Ref: SubjectEntry + ":" + e.ID.String(),
				Kind: protoconv.Of[settlev1.EntryKind](e.Kind), Source: protoconv.Of[settlev1.EntrySource](e.Source),
				Day: clock.FormatDate(e.Day), Amount: eur(e.Amount), Payer: whoIs(sc, e.PayerID), NoteText: e.Note, Counted: e.Counted})
		}
		return out, nil
	})
}
