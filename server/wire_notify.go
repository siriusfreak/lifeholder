package server

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireNotify builds the notifications module (backlog #2): pushes, the weekly digest and calendar
// feeds. It reads the deadlines list of tasks (which merges subscriptions' and tax's upcoming
// deadlines) and the subjects of the allowlisted events, always in the recipient's scope: each
// subject kind is read by the unit that owns it (notify.SubjectSource, bound in the notify
// component). The push channels are plugins (plugins/ntfy, plugins/webhook, linked by
// plugin_ntfy.go and plugin_webhook.go) contributing a notify.ChannelDriver; NOTIFY_ALLOWED_HOSTS,
// notify's own, lists the webhook hosts and own ntfy servers they may reach through notify's
// client.
func wireNotify(d wireDeps, taskSvc *tasks.Service, proposer *lateProposer) (*notify.Module, error) {
	return notify.New(notify.Deps{DB: d.Pools.ForModule(), Jobs: d.Jobs, Sealer: d.Sealer,
		HTTPClient: d.HTTPClient(15 * time.Second), AllowedHosts: d.Getenv("NOTIFY_ALLOWED_HOSTS"),
		Deadlines:    notifyDeadlines{tasks: taskSvc},
		Agents:       notifyAgents{proposals: proposer.get},
		PublicOrigin: d.Cfg.PublicOrigin, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}

// bindNotify is the notify component's Bind: the subject sources of the allowlisted events, each
// contributed by the unit that owns the kind, and the push channels the enabled channel plugins
// contribute (a disabled plugin's channels stay stored and send nothing).
func bindNotify(h *hostImpl) error {
	m := need[*notify.Module](h)
	if err := m.UseSubjects(host.All[notify.SubjectSource](h)...); err != nil {
		return err
	}
	return m.UseChannels(host.All[notify.ChannelDriver](h)...)
}

// notifyDeadlines is notify.DeadlineSource over tasks' merged deadlines list.
type notifyDeadlines struct{ tasks *tasks.Service }

func (a notifyDeadlines) Deadlines(ctx context.Context, s scope.Scope, horizonDays int) ([]notify.Deadline, time.Time, error) {
	return a.convert(a.tasks.Deadlines(ctx, s, min(max(horizonDays, 1), tasks.MaxHorizonDays)))
}

func (a notifyDeadlines) HouseholdDeadlines(ctx context.Context, s scope.Scope, horizonDays int) ([]notify.Deadline, time.Time, error) {
	return a.convert(a.tasks.HouseholdDeadlines(ctx, s, min(max(horizonDays, 1), tasks.MaxHorizonDays)))
}

func (notifyDeadlines) convert(items []tasks.DeadlineItem, today time.Time, err error) ([]notify.Deadline, time.Time, error) {
	if err != nil {
		return nil, today, err
	}
	out := make([]notify.Deadline, 0, len(items))
	for _, it := range items {
		d := notify.Deadline{Key: it.Key, Category: string(it.Category), Kind: it.Kind, Label: it.Label, Due: it.Due,
			Year: it.Year}
		switch {
		case it.Task != nil:
			d.TaskID, d.OwnerID, d.Visibility = it.Task.ID, it.Task.OwnerID, it.Task.Visibility
			d.Snoozed = it.Task.Snoozed(today)
			d.High = it.Task.Priority == tasks.PriorityHigh
			d.AssigneeID = it.Task.AssigneeID
			d.CauseKey = notify.DeadlineCause(it.Task.SourceKind, it.Task.SourceID)
		case it.Upcoming != nil:
			d.OwnerID, d.Visibility = it.Upcoming.OwnerID, it.Upcoming.Visibility
			d.CauseKey = notify.DeadlineCause(it.Upcoming.SourceKind, it.Upcoming.SourceID)
		}
		if !d.Visibility.Valid() {
			d.Visibility = scope.Private
		}
		out = append(out, d)
	}
	return out, today, nil
}

// The subject sources of the allowlisted events (notify.SubjectSource), each read through its module
// in the recipient's scope (a not-found is «cannot see it»).

// notifyTasks reads to-dos (tasks.SubjectKind).
type notifyTasks struct{ tasks *tasks.Service }

func (a notifyTasks) Subject(ctx context.Context, s scope.Scope, _ string, id uuid.UUID) (notify.Subject, bool, error) {
	t, err := a.tasks.Get(ctx, s, id)
	if errors.Is(err, tasks.ErrNotFound) {
		return notify.Subject{}, false, nil
	}
	if err != nil {
		return notify.Subject{}, false, err
	}
	return notify.Subject{Label: t.Title, Due: t.Due, Open: t.Status == tasks.StatusOpen, SourceKind: t.SourceKind,
		SourceID: t.SourceID, AssigneeID: t.AssigneeID, Dismissed: t.Status == tasks.StatusDismissed,
		ClosedBy: closedBy(t),
		High:     t.Priority == tasks.PriorityHigh, Topic: notify.TaskTopic(t.DedupeKey, t.SourceKind, string(t.Origin))}, true, nil
}

// notifySubscriptions reads subscriptions and contracts (subscriptions.SubjectSubscription).
type notifySubscriptions struct{ subs *subscriptions.Service }

func (a notifySubscriptions) Subject(ctx context.Context, s scope.Scope, _ string, id uuid.UUID) (notify.Subject, bool, error) {
	x, err := a.subs.Get(ctx, s, id)
	if errors.Is(err, subscriptions.ErrNotFound) {
		return notify.Subject{}, false, nil
	}
	if err != nil {
		return notify.Subject{}, false, err
	}
	return notify.Subject{Label: x.Name, Due: x.CancelBy, Open: x.Status != subscriptions.StatusCancelled &&
		x.Status != subscriptions.StatusIgnored}, true, nil
}

// notifyTaxYears reads tax years (tax.SubjectYear).
type notifyTaxYears struct{ tax *tax.Service }

func (a notifyTaxYears) Subject(ctx context.Context, s scope.Scope, _ string, id uuid.UUID) (notify.Subject, bool, error) {
	years, err := a.tax.ListYears(ctx, s)
	if err != nil {
		return notify.Subject{}, false, err
	}
	for _, y := range years {
		if y.ID == id {
			return notify.Subject{Year: y.Year, Open: y.Status == tax.StatusOpen}, true, nil
		}
	}
	return notify.Subject{}, false, nil
}

// notifyConnections reads bank connections (finance.SubjectConnection) through the member's accounts.
type notifyConnections struct{ finance *finance.Service }

func (a notifyConnections) Subject(ctx context.Context, s scope.Scope, _ string, id uuid.UUID) (notify.Subject, bool, error) {
	accts, err := a.finance.ListAccounts(ctx, s, finance.ListMine)
	if err != nil {
		return notify.Subject{}, false, err
	}
	for _, ac := range accts {
		if ac.ConnectionID != nil && *ac.ConnectionID == id {
			return notify.Subject{Label: ac.BankName, Due: ac.ConsentUntil, Open: true}, true, nil
		}
	}
	return notify.Subject{}, false, nil
}

// notifyProposals reads the decision engine's proposals (actions.SubjectProposal).
type notifyProposals struct {
	// proposals is the late-bound decision engine.
	proposals func() (*actions.Proposals, error)
}

func (a notifyProposals) Subject(ctx context.Context, s scope.Scope, _ string, id uuid.UUID) (notify.Subject, bool, error) {
	return a.proposal(ctx, s, id)
}

// proposal is an agent's plan as a push subject: open only while it waits and when a background
// run (a schedule) made it, since in a conversation the person sees it there; the push counts the
// member's waiting decisions and never carries the plan's text.
func (a notifyProposals) proposal(ctx context.Context, s scope.Scope, id uuid.UUID) (notify.Subject, bool, error) {
	if a.proposals == nil {
		return notify.Subject{}, false, nil
	}
	p, err := a.proposals()
	if err != nil {
		return notify.Subject{}, false, err
	}
	pr, err := p.Get(ctx, s, id)
	if errors.Is(err, actions.ErrNotFound) {
		return notify.Subject{}, false, nil
	}
	if err != nil {
		return notify.Subject{}, false, err
	}
	sub := notify.Subject{ByAgent: agentOrigin(pr.Origin), Open: pr.Open() && pr.Origin == actions.OriginSchedule}
	if sub.Open {
		q, err := p.ListDecisions(ctx, s, actions.QueueFilter{Whose: actions.WhoseMine, Limit: 1}, actions.GroupNone)
		if err != nil {
			return notify.Subject{}, false, err
		}
		sub.Count = q.Total
	}
	return sub, true, nil
}

// agentOrigin: the assistant, an MCP client or a schedule made the proposal (not a rule or a
// person's own edit).
func agentOrigin(o actions.Origin) bool {
	switch o {
	case actions.OriginChat, actions.OriginAgent, actions.OriginMCP, actions.OriginSchedule:
		return true
	}
	return false
}

// notifyAgents is notify.AgentRuns over the decision engine: an executed plan's origin.
type notifyAgents struct {
	proposals func() (*actions.Proposals, error)
}

func (a notifyAgents) AgentMade(ctx context.Context, s scope.Scope, id uuid.UUID) (bool, error) {
	p, err := a.proposals()
	if err != nil {
		return false, err
	}
	pr, err := p.Get(ctx, s, id)
	if errors.Is(err, actions.ErrNotFound) {
		// Not the member's plan (the spouse's run on a shared record): treat it as an agent's,
		// so the push quotes nothing it cannot tell apart.
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return agentOrigin(pr.Origin), nil
}

var (
	_ notify.DeadlineSource = notifyDeadlines{}
	_ notify.SubjectReader  = notifyTasks{}
	_ notify.SubjectReader  = notifySubscriptions{}
	_ notify.SubjectReader  = notifyTaxYears{}
	_ notify.SubjectReader  = notifyConnections{}
	_ notify.SubjectReader  = notifyProposals{}
	_ notify.AgentRuns      = notifyAgents{}
)

// closedBy is who dismissed a dismissed to-do (uuid.Nil: a module closed it).
func closedBy(t tasks.Task) uuid.UUID {
	if t.Status != tasks.StatusDismissed {
		return uuid.Nil
	}
	return t.CompletedBy
}
