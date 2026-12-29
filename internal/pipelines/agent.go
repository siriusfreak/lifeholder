package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ActionCreateRule is the kind of the action behind the agent's propose_rule tool.
const ActionCreateRule = "pipeline.create_rule"

// RuleParams is a rule as the agent proposes it (and the create_rule action's params).
type RuleParams struct {
	Name        string      `json:"name" jsonschema:"short name in the user's language, e.g. 'Amazon receipts → label lh/receipt'"`
	TriggerKind string      `json:"trigger_kind" jsonschema:"event kind the rule reacts to, e.g. shipment.status_changed"`
	Condition   string      `json:"condition,omitempty" jsonschema:"expr-lang condition over event, payload, the subject's facts and today; empty = always"`
	Steps       []StepInput `json:"steps" jsonschema:"1 to 5 actions run in order"`
	Shared      bool        `json:"shared,omitempty" jsonschema:"household rule (sees only shared events, internal actions only)"`
}

// StepInput is one action of a proposed rule.
type StepInput struct {
	Action string         `json:"action" jsonschema:"registered action kind, e.g. task.create"`
	Params map[string]any `json:"params" jsonschema:"action params; a string starting with = is an expression"`
}

func (p RuleParams) draft() Draft {
	d := Draft{Name: p.Name, TriggerKind: p.TriggerKind, Condition: p.Condition, Visibility: scope.Private}
	if p.Shared {
		d.Visibility = scope.Household
	}
	for _, st := range p.Steps {
		d.Steps = append(d.Steps, Step{Action: st.Action, Params: st.Params})
	}
	return d
}

// CreateRuleAction stores an approved agent proposal as a disabled trial rule; the owner dry-runs
// and enables it in the Pipelines page. Steps never auto-approve: the agent cannot arm actions.
type CreateRuleAction struct{ svc *Service }

var _ actions.Action = (*CreateRuleAction)(nil)

// Kind implements actions.Action.
func (*CreateRuleAction) Kind() string { return ActionCreateRule }

// BaseRisk implements actions.RiskClasser: a rule acts on future records (C3, AGENT-FIRST §1.2).
func (*CreateRuleAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DiffSpec implements actions.DiffSpecer.
func (*CreateRuleAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "rule", Table: "pipeline_rules"}
}

// Diff implements actions.Differ: a new rule as the person reviews it, its name, trigger,
// condition and steps (the plan has no preview to read: the rule does not exist yet).
func (*CreateRuleAction) Diff(params, _ json.RawMessage) ([]actions.DiffRow, error) {
	var p RuleParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	base := actions.DiffRow{Entity: "rule", Label: p.Name, Shared: p.Shared, Reason: "create"}
	row := func(field, after string, free bool) actions.DiffRow {
		r := base
		r.Field, r.After, r.FreeText = field, after, free
		return r
	}
	cond := strings.TrimSpace(p.Condition)
	if cond == "" {
		cond = "always"
	}
	rows := []actions.DiffRow{row("name", p.Name, true), row("trigger", p.TriggerKind, false), row("condition", cond, true)}
	for i, st := range p.Steps {
		args, err := json.Marshal(st.Params)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row(fmt.Sprintf("step_%d", i+1), st.Action+" "+string(args), true))
	}
	if p.Shared {
		rows = append(rows, row("visibility", string(scope.Household), false))
	}
	return rows, nil
}

// External reports that the action changes nothing outside lifeholder.
func (*CreateRuleAction) External() bool { return false }

var createRuleSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["name", "trigger_kind", "steps"],
  "properties": {
    "name": {"type": "string", "minLength": 1, "maxLength": 200},
    "trigger_kind": {"type": "string", "pattern": "^[a-z][a-z0-9_]*(\\.[a-z][a-z0-9_]*)+$"},
    "condition": {"type": "string", "maxLength": 4000},
    "shared": {"type": "boolean"},
    "steps": {
      "type": "array", "minItems": 1, "maxItems": 5,
      "items": {
        "type": "object", "additionalProperties": false, "required": ["action", "params"],
        "properties": {"action": {"type": "string"}, "params": {"type": "object"}}
      }
    }
  }
}`)

// ParamsSchema implements actions.Action.
func (*CreateRuleAction) ParamsSchema() json.RawMessage { return createRuleSchema }

// CreateRuleResult is what Execute stores.
type CreateRuleResult struct {
	RuleID uuid.UUID `json:"rule_id"`
}

// Execute implements actions.Action. It runs in the executor's transaction, so the rule and the
// proposal's executed status commit together (a retry after commit is skipped by the executor).
func (a *CreateRuleAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p RuleParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	r, err := a.svc.CreateTrial(ctx, run.Tx, run.Scope, p.draft())
	if err != nil {
		return nil, err
	}
	return json.Marshal(CreateRuleResult{RuleID: r.ID})
}

// Revert implements actions.Action: removes the rule unless it was deleted already.
func (a *CreateRuleAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var res CreateRuleResult
	if err := json.Unmarshal(result, &res); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	r, err := getRule(ctx, run.Tx, res.RuleID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := deleteRule(ctx, run.Tx, r.ID); err != nil {
		return err
	}
	return a.svc.publish(ctx, run.Tx, run.Scope, r.ID, r.Visibility)
}

// proposer records agent proposals (agenttools.ProposalCreator) after validating them against the
// action registry, exactly as actions.Proposals.Propose does.
type proposer struct{ en *engine }

var _ agenttools.ProposalCreator = proposer{}

// Propose implements agenttools.ProposalCreator.
func (p proposer) Propose(ctx context.Context, s scope.Scope, in agenttools.Proposal) (uuid.UUID, error) {
	if err := p.en.ready(); err != nil {
		return uuid.Nil, err
	}
	if err := p.en.actions.ValidateParams(in.Kind, in.Params); err != nil {
		return uuid.Nil, err
	}
	id := uuid.New()
	err := p.en.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return insertProposal(ctx, tx, s, id, scope.Private, Rendered{Action: in.Kind, Params: in.Params}, actions.OriginAgent, "", false)
	})
	return id, err
}

// MailEventPrefix starts the kinds of every event the mail module publishes (mail.email_received,
// mail.receipt_extracted, …).
const MailEventPrefix = "mail."

// MailActionPrefix starts the mail module's actions (gmail.label, gmail.archive).
const MailActionPrefix = "gmail."

// ErrMailRuleNotAllowed answers propose_rule for a caller without mail whose rule reacts to mail
// events or acts on mail.
func ErrMailRuleNotAllowed() error {
	return &agenttools.ToolError{Code: agenttools.CodeForbiddenScope,
		Message: "this token has no access to mail; rules cannot react to mail events or act on mail"}
}

// touchesMail reports whether the rule reacts to mail events or runs mail actions: a caller
// without mail (an MCP token or a schedule without allow_mail) cannot reach mail through an
// automation (e.g. copy mail fields into a task it can then list).
func (p RuleParams) touchesMail() bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.TriggerKind)), MailEventPrefix) {
		return true
	}
	for _, st := range p.Steps {
		if a := strings.ToLower(strings.TrimSpace(st.Action)); strings.HasPrefix(a, MailActionPrefix) || strings.HasPrefix(a, MailEventPrefix) {
			return true
		}
	}
	return false
}

// newProposeTool builds propose_rule: the agent suggests a rule, the user approves the proposal,
// and the rule lands disabled for a dry run (§5.7, §9.3). A caller without mail cannot propose a
// rule that touches mail, on every surface.
func newProposeTool(svc *Service, creator agenttools.ProposalCreator) (agenttools.Tool, error) {
	return agenttools.NewProposing[RuleParams]("propose_rule",
		"Proposes an automation rule (when <event> and <condition>, then <actions>). The user approves it; it is then "+
			"created switched off so they can dry-run it first. Use task.create for reminders.",
		ActionCreateRule, creator,
		ruleSummary(svc))
}

// ruleSummary checks a proposed rule (mail first: a caller without mail gets forbidden_scope) and
// says what it does.
func ruleSummary(svc *Service) func(ctx context.Context, _ scope.Scope, in RuleParams) (string, error) {
	return func(ctx context.Context, _ scope.Scope, in RuleParams) (string, error) {
		if !agenttools.MailAllowed(ctx) && in.touchesMail() {
			return "", ErrMailRuleNotAllowed()
		}
		if err := svc.Check(in.draft()); err != nil {
			return "", err // the model sees what to fix
		}
		kinds := make([]string, len(in.Steps))
		for i, st := range in.Steps {
			kinds[i] = st.Action
		}
		cond := in.Condition
		if strings.TrimSpace(cond) == "" {
			cond = "always"
		}
		return fmt.Sprintf("%s: %s · %s → %s", in.Name, in.TriggerKind, cond, strings.Join(kinds, ", ")), nil
	}
}
