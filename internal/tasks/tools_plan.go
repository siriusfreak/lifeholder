package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-write MCP (§9.67): ticking off, dismissing, snoozing and unsnoozing to-dos in bulk, as a plan
// the person applies. Recurring to-dos are done, skipped or dismissed in the app: done and skip
// create the next occurrence, which a revert could not take back exactly, and a dismiss would end
// the series silently.

// ActionUpdate is the kind of the bulk to-do update.
const ActionUpdate = "tasks.update"

// ToolPlanUpdate plans it.
const ToolPlanUpdate = "plan_task_update"

const maxPlanTasks = 50

// Task operations.
const (
	OpDone     = "done"
	OpDismiss  = "dismiss"
	OpSnooze   = "snooze"
	OpUnsnooze = "unsnooze"
)

// UpdateItem is one to-do's change.
type UpdateItem struct {
	ID    uuid.UUID `json:"id"`
	Op    string    `json:"op"`
	Until string    `json:"until,omitempty"` // YYYY-MM-DD, snooze only
}

// UpdateParams are the action's parameters.
type UpdateParams struct {
	Items []UpdateItem `json:"items"`
}

// UpdateChange is what happened to one to-do; Revert reads it.
type UpdateChange struct {
	ID           uuid.UUID `json:"id"`
	Op           string    `json:"op"`
	Outcome      string    `json:"outcome"` // changed, unchanged
	BeforeStatus string    `json:"before_status"`
	BeforeSnooze string    `json:"before_snooze,omitempty"`
	AfterStatus  string    `json:"after_status"`
	AfterSnooze  string    `json:"after_snooze,omitempty"`
}

// UpdateResult is the action's result.
type UpdateResult struct {
	Changes []UpdateChange `json:"changes"`
}

// UpdateAction changes to-dos in the proposal owner's scope, with the same checks as the page.
type UpdateAction struct{ svc *Service }

var (
	_ actions.Action        = UpdateAction{}
	_ actions.DryRunner     = UpdateAction{}
	_ actions.MCPApplicable = UpdateAction{}
)

// Kind implements actions.Action.
func (UpdateAction) Kind() string { return ActionUpdate }

// DryRunSafe implements actions.DryRunner: database rows and events only.
func (UpdateAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (UpdateAction) MCPApplicable() {}

// DiffSpec implements actions.DiffSpecer: the changes are to-dos.
func (UpdateAction) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: SubjectKind} }

// ParamsSchema implements actions.Action.
func (UpdateAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["items"],"additionalProperties":false,
		"properties":{"items":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","required":["id","op"],
		"additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},
		"op":{"type":"string","enum":["done","dismiss","snooze","unsnooze"]},"until":{"type":"string"}}}}}}`, maxPlanTasks))
}

func isoDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// closes reports whether the item closes the to-do (done or dismiss).
func (it UpdateItem) closes() bool { return it.Op == OpDone || it.Op == OpDismiss }

func (it UpdateItem) patch() (Patch, error) {
	switch it.Op {
	case OpDone:
		st := StatusDone
		return Patch{Status: &st}, nil
	case OpDismiss:
		st := StatusDismissed
		return Patch{Status: &st}, nil
	case OpSnooze:
		until, err := time.Parse(time.DateOnly, it.Until)
		if err != nil {
			return Patch{}, fmt.Errorf("%w: snooze needs until (YYYY-MM-DD)", ErrInvalid)
		}
		return Patch{SnoozedUntil: &until}, nil
	case OpUnsnooze:
		return Patch{ClearSnooze: true}, nil
	}
	return Patch{}, fmt.Errorf("%w: op", ErrInvalid)
}

// Execute implements actions.Action; idempotent (a second run finds each to-do at its target).
func (a UpdateAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p UpdateParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	res := UpdateResult{Changes: []UpdateChange{}}
	for _, it := range p.Items {
		before, err := getTask(ctx, run.Tx, it.ID)
		if err != nil {
			return nil, err
		}
		if before.Recurrence != RecurNone && it.closes() {
			return nil, fmt.Errorf("%w: a recurring to-do is closed in the app", ErrInvalid)
		}
		patch, err := it.patch()
		if err != nil {
			return nil, err
		}
		ch := UpdateChange{ID: it.ID, Op: it.Op, BeforeStatus: string(before.Status), BeforeSnooze: isoDay(before.SnoozedUntil)}
		target := ch.BeforeSnooze
		if patch.SnoozedUntil != nil {
			target = isoDay(patch.SnoozedUntil)
		} else if patch.ClearSnooze {
			target = ""
		}
		if (patch.Status != nil && before.Status == *patch.Status) || (patch.Status == nil && target == ch.BeforeSnooze) {
			ch.Outcome, ch.AfterStatus, ch.AfterSnooze = "unchanged", ch.BeforeStatus, ch.BeforeSnooze
			res.Changes = append(res.Changes, ch)
			continue
		}
		after, err := a.svc.updateTx(ctx, run.Tx, run.Scope, it.ID, patch)
		if err != nil {
			return nil, err
		}
		ch.Outcome, ch.AfterStatus, ch.AfterSnooze = "changed", string(after.Status), isoDay(after.SnoozedUntil)
		res.Changes = append(res.Changes, ch)
	}
	return json.Marshal(res)
}

// Revert implements actions.Action: a to-do still as the action left it gets its status and snooze
// back; one changed since is left alone.
func (a UpdateAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r UpdateResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		t, err := getTask(ctx, run.Tx, ch.ID)
		if errors.Is(err, ErrNotFound) {
			run.Skip(SubjectKind+":"+ch.ID.String(), actions.SkipDeleted)
			continue
		}
		if err != nil {
			return err
		}
		if string(t.Status) != ch.AfterStatus || isoDay(t.SnoozedUntil) != ch.AfterSnooze {
			run.Skip(SubjectKind+":"+ch.ID.String(), actions.SkipChangedSince)
			continue
		}
		var p Patch
		if ch.BeforeStatus != ch.AfterStatus {
			st := Status(ch.BeforeStatus)
			p.Status = &st
		}
		if ch.BeforeSnooze != ch.AfterSnooze {
			if ch.BeforeSnooze == "" {
				p.ClearSnooze = true
			} else {
				until, err := time.Parse(time.DateOnly, ch.BeforeSnooze)
				if err != nil {
					return err
				}
				p.SnoozedUntil = &until
			}
		}
		if _, err := a.svc.updateTx(ctx, run.Tx, run.Scope, ch.ID, p); err != nil {
			return err
		}
	}
	return nil
}

// PlanTaskItem is one entry of plan_task_update (tasksv1.AgentTaskUpdate).
type PlanTaskItem struct {
	ID    string
	Op    string
	Until string
}

// planUpdate turns plan_task_update's items into the action's params and the summary the person
// reads, checked in the caller's scope: each to-do exists, the caller may change it and a
// recurring one is not closed.
func planUpdate(ctx context.Context, s *Service, sc scope.Scope, in []PlanTaskItem) (UpdateParams, string, error) {
	if len(in) == 0 || len(in) > maxPlanTasks {
		return UpdateParams{}, "", fmt.Errorf("%w: 1..%d to-dos", ErrInvalid, maxPlanTasks)
	}
	var p UpdateParams
	counts := map[string]int{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range in {
			id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(it.ID), SubjectKind+":"))
			if err != nil {
				return fmt.Errorf("%w: to-do id", ErrInvalid)
			}
			ui := UpdateItem{ID: id, Op: it.Op, Until: it.Until}
			if _, err := ui.patch(); err != nil {
				return err
			}
			t, err := getTask(ctx, tx, id)
			if err != nil {
				return err
			}
			if t.OwnerID != sc.UserID && t.Visibility != scope.Household {
				return ErrForbidden
			}
			// The id, never the title: tool errors are logged, and a title is free text.
			if t.Recurrence != RecurNone && ui.closes() {
				return fmt.Errorf("%w: to-do %s recurs; close it in the app", ErrInvalid, id)
			}
			p.Items = append(p.Items, ui)
			counts[it.Op]++
		}
		return nil
	})
	if err != nil {
		return UpdateParams{}, "", err
	}
	var parts []string
	for _, op := range []string{OpDone, OpDismiss, OpSnooze, OpUnsnooze} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	return p, "To-dos: " + strings.Join(parts, ", "), nil
}
