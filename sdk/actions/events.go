package actions

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds of the decision queue (AGENT-FIRST §2.2): the web app refreshes the queue, the badge
// and the activity feed on them. Payloads carry ids and enums only.
const (
	KindProposed = "actions.proposed"
	KindDecided  = "actions.decided"
	KindExecuted = "actions.executed"
	KindReverted = "actions.reverted"
	KindObjected = "actions.objected"
)

// SubjectProposal is the subject kind of the actions.* events.
const SubjectProposal = "proposal"

// KindSpecs are the actions.* kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindProposed, SubjectKind: SubjectProposal, Description: "an agent, a rule or a person proposed a change"},
		{Kind: KindDecided, SubjectKind: SubjectProposal, Description: "a proposal was approved or rejected"},
		{Kind: KindExecuted, SubjectKind: SubjectProposal, Description: "an approved proposal was applied"},
		{Kind: KindReverted, SubjectKind: SubjectProposal, Description: "an applied proposal was reverted"},
		{Kind: KindObjected, SubjectKind: SubjectProposal, Description: "the spouse reacted to a proposal on shared records"},
	}
}

type eventPayload struct {
	Status      string `json:"status"`
	Kind        string `json:"action_kind"`
	RiskClass   string `json:"risk_class,omitempty"`
	AwaitSecond bool   `json:"awaiting_second,omitempty"`
}

// publish emits kind for pr in tx (the author's scope). The event is household-visible only when
// the spouse may see the plan (shared, and not a mail-tainted one the author has not approved), so
// even the fact that a tainted plan exists stays the author's.
func (p *Proposals) publish(ctx context.Context, tx pgx.Tx, pr Proposal, kind, origin string) error {
	if p.pub == nil {
		return nil
	}
	vis := scope.Private
	if pr.Shared && (!pr.Provenance.MailTaint || pr.AuthorApprovedAt != nil) {
		vis = scope.Household
	}
	payload, err := json.Marshal(eventPayload{Status: string(pr.Status), Kind: pr.Kind, RiskClass: string(pr.Risk),
		AwaitSecond: pr.NeedsSecond && pr.Status == StatusProposed && pr.AuthorApprovedAt != nil})
	if err != nil {
		return err
	}
	return p.pub.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectProposal, SubjectID: pr.ID,
		OwnerID: pr.OwnerID, HouseholdID: pr.HouseholdID, Visibility: vis, Payload: payload, Origin: origin})
}

// publishReaction emits actions.objected for the spouse's reaction (in the spouse's scope).
func (p *Proposals) publishReaction(ctx context.Context, tx pgx.Tx, s scope.Scope, sh sharedView, reaction string) error {
	if p.pub == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"reaction": reaction, "action_kind": sh.Kind})
	if err != nil {
		return err
	}
	return p.pub.Publish(ctx, tx, events.Event{Kind: KindObjected, SubjectKind: SubjectProposal, SubjectID: sh.ID,
		OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: scope.Household, Payload: payload, Origin: "user"})
}
