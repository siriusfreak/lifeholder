package utilities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// utilities_plan_switch: supplier switches as a plan the person applies — a new switch, or which
// contracts an existing one links (from, via, to), its dates and channel, closing or reopening it,
// taking a suggested one over, and the person's marks on its steps. Each runs the page's own write
// (createSwitchTx, updateSwitchTx, the step marks, the switch's events and runs) in the plan's
// transaction; a new switch's id comes from the plan's id. The change keeps the switch's fields
// before and after as the person reads them; the undo keeps the whole marks and the closing time
// from before for the revert, which sets them back while the switch is still as the plan left it
// (a new one is deleted).

// ActionSwitch is the kind of the switch action.
const ActionSwitch = "utilities.switch"

// ToolPlanSwitch plans it.
const ToolPlanSwitch = "utilities_plan_switch"

const (
	maxPlanSwitches = 10
	maxPlanMarks    = 20
)

// Switch operations (the change's op) and step marks.
const (
	SwitchOpCreate = "create"
	SwitchOpEdit   = "edit"

	MarkDone    = "done"
	MarkDismiss = "dismiss"
	MarkUnmark  = "unmark"
)

// switchFields are the fields of a switch a plan sets, in the diff's order; marks follow as
// "step.<name>". Links are contract ids, dates YYYY-MM-DD; "" clears.
var switchFields = []string{"from_contract", "via_contract", "to_contract", "requested_on", "expected_start", "channel", "closed",
	"suggested"}

var switchSettable = []string{"from_contract", "via_contract", "to_contract", "requested_on", "expected_start", "channel"}

// StepItem is one mark of the plan.
type StepItem struct {
	Step   string `json:"step"`
	Op     string `json:"op"`
	DoneOn string `json:"done_on,omitempty"`
}

// SwitchItem is one switch of the plan: SwitchID nil makes a new one.
type SwitchItem struct {
	SwitchID *uuid.UUID        `json:"switch_id,omitempty"`
	Set      map[string]string `json:"set,omitempty"`
	Closed   *bool             `json:"closed,omitempty"`
	Confirm  bool              `json:"confirm,omitempty"`
	Steps    []StepItem        `json:"steps,omitempty"`
}

// SwitchParams are the action's parameters.
type SwitchParams struct {
	Switches []SwitchItem `json:"switches"`
}

// SwitchChange is what happened to one switch: the fields and marks that differ, as the person
// reads them (a contract by its supplier and supply period).
type SwitchChange struct {
	ID         uuid.UUID         `json:"id"`
	Op         string            `json:"op"`
	Visibility string            `json:"visibility"`
	Outcome    string            `json:"outcome"`
	Before     map[string]string `json:"before"`
	After      map[string]string `json:"after"`
}

// switchUndo is what a changed switch's revert needs: its whole fields before and after, when it was
// closed, and the marks from before of the steps the plan marked.
type switchUndo struct {
	ID       uuid.UUID            `json:"id"`
	Before   map[string]string    `json:"before,omitempty"`
	After    map[string]string    `json:"after"`
	ClosedAt *time.Time           `json:"closed_at,omitempty"`
	Marks    map[string]*StepMark `json:"marks,omitempty"`
	Stepped  []string             `json:"stepped,omitempty"`
}

// SwitchResult is the action's result.
type SwitchResult struct {
	Changes []SwitchChange `json:"changes"`
	Undo    []switchUndo   `json:"undo,omitempty"`
}

// SwitchAction creates and edits switches in the proposal owner's scope with the page's checks:
// contracts the caller sees, all on one meter; only the owner takes a shared switch private.
type SwitchAction struct{ svc *Service }

var (
	_ actions.Action        = SwitchAction{}
	_ actions.DryRunner     = SwitchAction{}
	_ actions.MCPApplicable = SwitchAction{}
	_ actions.EmptyRefuser  = SwitchAction{}
	_ actions.Differ        = SwitchAction{}
	_ actions.DiffSpecer    = SwitchAction{}
	_ actions.RiskClasser   = SwitchAction{}
)

// Kind implements actions.Action.
func (SwitchAction) Kind() string { return ActionSwitch }

// DryRunSafe implements actions.DryRunner.
func (SwitchAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (SwitchAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser.
func (SwitchAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own switch; the server raises it for
// a shared one.
func (SwitchAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer.
func (SwitchAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectSwitch, Table: "utility_switches"}
}

// ParamsSchema implements actions.Action.
func (SwitchAction) ParamsSchema() json.RawMessage {
	keys := make([]string, len(switchSettable))
	for i, f := range switchSettable {
		keys[i] = strconv.Quote(f)
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["switches"],"additionalProperties":false,
		"properties":{"switches":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"additionalProperties":false,"properties":{
		"switch_id":{"type":"string","format":"uuid"},
		"set":{"type":"object","propertyNames":{"enum":[%s]},"additionalProperties":{"type":"string","maxLength":64}},
		"closed":{"type":"boolean"},"confirm":{"type":"boolean"},
		"steps":{"type":"array","maxItems":%d,"items":{"type":"object","required":["step","op"],"additionalProperties":false,
		"properties":{"step":{"type":"string","pattern":"^[a-z][a-z0-9_]{0,39}$"},"op":{"type":"string","enum":["done","dismiss","unmark"]},
		"done_on":{"type":"string","pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"}}}}}}}}}`,
		maxPlanSwitches, strings.Join(keys, ","), maxPlanMarks))
}

func optID(s string) (*uuid.UUID, error) {
	if s == "" {
		return nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func idStr(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// setSwitchField sets one field of in from its plan value.
func setSwitchField(in *SwitchInput, key, v string) error {
	var err error
	switch key {
	case "from_contract":
		in.FromID, err = optID(v)
	case "via_contract":
		in.ViaID, err = optID(v)
	case "to_contract":
		in.ToID, err = optID(v)
	case "requested_on":
		in.RequestedOn, err = optDay(v)
	case "expected_start":
		in.ExpectedStart, err = optDay(v)
	case "channel":
		in.Channel = v
	default:
		return fmt.Errorf("%w: unknown field %s", ErrInvalid, key)
	}
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInvalid, key)
	}
	return nil
}

func inputOfSwitch(sw Switch) SwitchInput {
	return SwitchInput{FromID: sw.FromID, ViaID: sw.ViaID, ToID: sw.ToID, RequestedOn: sw.RequestedOn, Channel: sw.Channel,
		ExpectedStart: sw.ExpectedStart}
}

func markStr(m *StepMark) string {
	switch {
	case m == nil:
		return ""
	case m.Dismissed:
		return "dismissed"
	}
	return "done " + dstr(m.DoneOn)
}

// readMarks are the switch's marks the caller sees, by step.
func readMarks(ctx context.Context, tx pgx.Tx, id uuid.UUID) (map[string]*StepMark, error) {
	rows, err := tx.Query(ctx, `SELECT switch_id, step, done_on, dismissed, note, document_id, entered_by FROM utility_switch_steps
		WHERE switch_id = $1`, id)
	if err != nil {
		return nil, err
	}
	ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (StepMark, error) {
		var m StepMark
		err := r.Scan(&m.SwitchID, &m.Step, &m.DoneOn, &m.Dismissed, &m.Note, &m.DocumentID, &m.EnteredBy)
		return m, err
	})
	out := map[string]*StepMark{}
	for i := range ms {
		out[ms[i].Step] = &ms[i]
	}
	return out, err
}

// switchFieldsOf is a switch's fields and marks as a plan names them, whole.
func switchFieldsOf(sw Switch, marks map[string]*StepMark) map[string]string {
	f := map[string]string{"from_contract": idStr(sw.FromID), "via_contract": idStr(sw.ViaID), "to_contract": idStr(sw.ToID),
		"requested_on": dstr(sw.RequestedOn), "expected_start": dstr(sw.ExpectedStart), "channel": sw.Channel,
		"closed": flag(sw.ClosedAt != nil), "suggested": flag(sw.Suggested)}
	for step, m := range marks {
		f["step."+step] = markStr(m)
	}
	return f
}

// contractShown names a linked contract as the diff shows it: «Neustrom AG · 2026-10-01…».
func contractShown(ctx context.Context, tx pgx.Tx, v string) (string, error) {
	id, err := uuid.Parse(v)
	if err != nil {
		return v, nil
	}
	c, err := getContract(ctx, tx, id, false)
	if errors.Is(err, ErrNotFound) {
		return SubjectContract + ":" + v, nil
	}
	if err != nil {
		return "", err
	}
	return c.Provider + " · " + dstr(c.SupplyFrom) + "…" + dstr(c.SupplyTo), nil
}

// switchKeys are the keys of f in the diff's order: the fields, then the marks by name.
func switchKeys(fs ...map[string]string) []string {
	out := slices.Clone(switchFields)
	var steps []string
	for _, f := range fs {
		for k := range f {
			if strings.HasPrefix(k, "step.") && !slices.Contains(steps, k) {
				steps = append(steps, k)
			}
		}
	}
	slices.Sort(steps)
	return append(out, steps...)
}

func switchChangeOf(ctx context.Context, tx pgx.Tx, before, after map[string]string) (map[string]string, map[string]string, error) {
	b, a := map[string]string{}, map[string]string{}
	for _, k := range switchKeys(before, after) {
		if before[k] == after[k] {
			continue
		}
		b[k], a[k] = before[k], after[k]
		if strings.HasSuffix(k, "_contract") {
			for _, m := range []map[string]string{b, a} {
				if m[k] == "" {
					continue
				}
				s, err := contractShown(ctx, tx, m[k])
				if err != nil {
					return nil, nil, err
				}
				m[k] = s
			}
		}
	}
	return b, a, nil
}

func (p SwitchParams) check() error {
	if len(p.Switches) == 0 || len(p.Switches) > maxPlanSwitches {
		return fmt.Errorf("%w: 1..%d switches", ErrInvalid, maxPlanSwitches)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range p.Switches {
		for k, v := range it.Set {
			if err := setSwitchField(&SwitchInput{}, k, v); err != nil {
				return err
			}
		}
		if len(it.Steps) > maxPlanMarks {
			return fmt.Errorf("%w: at most %d steps", ErrInvalid, maxPlanMarks)
		}
		steps := map[string]bool{}
		for _, st := range it.Steps {
			if !slices.Contains(stepNames, st.Step) || !slices.Contains([]string{MarkDone, MarkDismiss, MarkUnmark}, st.Op) {
				return fmt.Errorf("%w: step %s", ErrInvalid, st.Step)
			}
			if _, err := optDay(st.DoneOn); err != nil || (st.DoneOn != "" && st.Op != MarkDone) {
				return fmt.Errorf("%w: done_on of %s", ErrInvalid, st.Step)
			}
			if steps[st.Step] {
				return fmt.Errorf("%w: one mark per step", ErrInvalid)
			}
			steps[st.Step] = true
		}
		if it.SwitchID == nil {
			if it.Set["from_contract"] == "" && it.Set["via_contract"] == "" && it.Set["to_contract"] == "" {
				return fmt.Errorf("%w: a switch links at least one contract", ErrInvalid)
			}
			continue
		}
		if seen[*it.SwitchID] {
			return fmt.Errorf("%w: one change per switch", ErrInvalid)
		}
		seen[*it.SwitchID] = true
		if len(it.Set) == 0 && it.Closed == nil && !it.Confirm && len(it.Steps) == 0 {
			return fmt.Errorf("%w: nothing to change", ErrInvalid)
		}
	}
	return nil
}

func newSwitchID(proposal uuid.UUID, i int) uuid.UUID {
	return uuid.NewSHA1(proposal, []byte(SubjectSwitch+":"+strconv.Itoa(i)))
}

// Execute implements actions.Action.
func (a SwitchAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p SwitchParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	res := SwitchResult{Changes: []SwitchChange{}}
	for i, it := range p.Switches {
		ch, u, err := a.one(ctx, run, it, newSwitchID(run.ProposalID, i))
		if err != nil {
			return nil, err
		}
		res.Changes = append(res.Changes, ch)
		if ch.Outcome == "changed" {
			res.Undo = append(res.Undo, u)
		}
	}
	return json.Marshal(res)
}

func (a SwitchAction) one(ctx context.Context, run actions.Run, it SwitchItem, newID uuid.UUID) (SwitchChange, switchUndo, error) {
	tx, sc := run.Tx, run.Scope
	op := SwitchOpEdit
	var cur Switch
	var err error
	before := map[string]string{}
	var marks map[string]*StepMark
	u := switchUndo{}
	if it.SwitchID == nil {
		op = SwitchOpCreate
		if cur, err = getSwitch(ctx, tx, newID, true); errors.Is(err, ErrNotFound) {
			in := SwitchInput{}
			for k, v := range it.Set {
				if err := setSwitchField(&in, k, v); err != nil {
					return SwitchChange{}, u, err
				}
			}
			if err := in.normalize(); err != nil {
				return SwitchChange{}, u, err
			}
			if cur, err = a.svc.createSwitchTx(ctx, tx, sc, in, &newID); err != nil {
				return SwitchChange{}, u, err
			}
		} else if err != nil {
			return SwitchChange{}, u, err
		}
		if marks, err = readMarks(ctx, tx, cur.ID); err != nil {
			return SwitchChange{}, u, err
		}
	} else {
		if cur, err = getSwitch(ctx, tx, *it.SwitchID, true); err != nil {
			return SwitchChange{}, u, err
		}
		if marks, err = readMarks(ctx, tx, cur.ID); err != nil {
			return SwitchChange{}, u, err
		}
		before = switchFieldsOf(cur, marks)
		u.ClosedAt = cur.ClosedAt
		in := inputOfSwitch(cur)
		for k, v := range it.Set {
			if err := setSwitchField(&in, k, v); err != nil {
				return SwitchChange{}, u, err
			}
		}
		if err := in.normalize(); err != nil {
			return SwitchChange{}, u, err
		}
		if !maps.Equal(switchFieldsOf(Switch{FromID: in.FromID, ViaID: in.ViaID, ToID: in.ToID, RequestedOn: in.RequestedOn,
			ExpectedStart: in.ExpectedStart, Channel: in.Channel, ClosedAt: cur.ClosedAt, Suggested: cur.Suggested}, nil),
			switchFieldsOf(cur, nil)) {
			if cur, err = a.svc.updateSwitchTx(ctx, tx, sc, cur.ID, in); err != nil {
				return SwitchChange{}, u, err
			}
		}
	}
	u.ID = cur.ID
	u.Marks = map[string]*StepMark{}
	if err := a.extras(ctx, run, cur, it, marks, &u); err != nil {
		return SwitchChange{}, u, err
	}
	if cur, err = getSwitch(ctx, tx, cur.ID, false); err != nil {
		return SwitchChange{}, u, err
	}
	if marks, err = readMarks(ctx, tx, cur.ID); err != nil {
		return SwitchChange{}, u, err
	}
	after := switchFieldsOf(cur, marks)
	ch := SwitchChange{ID: cur.ID, Op: op, Visibility: string(cur.Visibility), Outcome: "unchanged", Before: map[string]string{},
		After: map[string]string{}}
	if op == SwitchOpEdit && maps.Equal(before, after) {
		return ch, switchUndo{}, nil
	}
	if ch.Before, ch.After, err = switchChangeOf(ctx, tx, before, after); err != nil {
		return SwitchChange{}, u, err
	}
	ch.Outcome = "changed"
	u.Before, u.After = before, after
	if op == SwitchOpCreate {
		u.Before = nil
	}
	return ch, u, nil
}

// extras closes, reopens or confirms the switch and writes its marks, keeping what each replaces.
func (a SwitchAction) extras(ctx context.Context, run actions.Run, sw Switch, it SwitchItem, marks map[string]*StepMark,
	u *switchUndo) error {
	tx, sc := run.Tx, run.Scope
	touched := false
	if it.Closed != nil && *it.Closed != (sw.ClosedAt != nil) {
		if _, err := tx.Exec(ctx, `UPDATE utility_switches SET closed_at = CASE WHEN $2 THEN now() END WHERE id = $1`, sw.ID,
			*it.Closed); err != nil {
			return err
		}
		touched = true
	}
	if it.Confirm && sw.Suggested {
		if _, err := tx.Exec(ctx, `UPDATE utility_switches SET suggested = false WHERE id = $1`, sw.ID); err != nil {
			return err
		}
		if err := a.svc.announceSwitchClaims(ctx, tx, sc, sw); err != nil {
			return err
		}
		touched = true
	}
	for _, st := range it.Steps {
		u.Marks[st.Step] = marks[st.Step]
		u.Stepped = append(u.Stepped, st.Step)
		var err error
		switch st.Op {
		case MarkUnmark:
			_, err = tx.Exec(ctx, `DELETE FROM utility_switch_steps WHERE switch_id = $1 AND step = $2`, sw.ID, st.Step)
		default:
			var done *time.Time
			if st.Op == MarkDone {
				t := a.svc.today()
				done = &t
				if d, _ := optDay(st.DoneOn); d != nil {
					done = d
				}
			}
			// The page's mark, keeping a note or document the step already had.
			_, err = tx.Exec(ctx, `INSERT INTO utility_switch_steps (owner_id, household_id, visibility, switch_id, step, done_on,
					dismissed, entered_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT (switch_id, step) DO UPDATE SET done_on = EXCLUDED.done_on, dismissed = EXCLUDED.dismissed,
					entered_by = EXCLUDED.entered_by`,
				sw.OwnerID, sc.HouseholdID, string(sw.Visibility), sw.ID, st.Step, done, st.Op == MarkDismiss, sc.UserID)
		}
		if err != nil {
			return err
		}
		touched = true
	}
	if !touched {
		return nil
	}
	return a.svc.afterChange(ctx, tx, sc, Contract{ID: sw.ID, OwnerID: sw.OwnerID, Visibility: sw.Visibility})
}

// Revert implements actions.Action: a switch still as the plan left it gets its links, dates,
// closing, suggestion and marks from before back (a new one is deleted); one changed since, or
// gone, is left alone and reported.
func (a SwitchAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r SwitchResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	undo := map[uuid.UUID]switchUndo{}
	for _, u := range r.Undo {
		undo[u.ID] = u
	}
	var closeKeys []string
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		ref := SubjectSwitch + ":" + ch.ID.String()
		u, ok := undo[ch.ID]
		if !ok {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		sw, err := getSwitch(ctx, run.Tx, ch.ID, true)
		if errors.Is(err, ErrNotFound) {
			run.Skip(ref, actions.SkipDeleted)
			continue
		} else if err != nil {
			return err
		}
		marks, err := readMarks(ctx, run.Tx, sw.ID)
		if err != nil {
			return err
		}
		if !maps.Equal(switchFieldsOf(sw, marks), u.After) {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		if ch.Op == SwitchOpCreate {
			tag, err := run.Tx.Exec(ctx, `DELETE FROM utility_switches WHERE id = $1 AND owner_id = lh_user_id()`, sw.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				run.Skip(ref, actions.SkipChangedSince)
				continue
			}
			closeKeys = append(closeKeys, sw.TaskKeys...)
			if err := queueRun(ctx, a.svc.jobs, run.Tx, run.Scope, nil); err != nil {
				return err
			}
			if err := a.svc.publish(ctx, run.Tx, run.Scope, sw.ID, sw.Visibility); err != nil {
				return err
			}
			continue
		}
		if err := a.revertEdit(ctx, run, sw, u); err != nil {
			return err
		}
	}
	for _, k := range closeKeys {
		a.svc.closeTask(ctx, run.Scope, k)
	}
	return nil
}

func (a SwitchAction) revertEdit(ctx context.Context, run actions.Run, sw Switch, u switchUndo) error {
	tx, sc := run.Tx, run.Scope
	in := inputOfSwitch(sw)
	for _, k := range switchSettable {
		if err := setSwitchField(&in, k, u.Before[k]); err != nil {
			return err
		}
	}
	if err := in.normalize(); err != nil {
		return err
	}
	if _, err := a.svc.updateSwitchTx(ctx, tx, sc, sw.ID, in); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE utility_switches SET closed_at = $2, suggested = $3 WHERE id = $1`, sw.ID, u.ClosedAt,
		u.Before["suggested"] == "true"); err != nil {
		return err
	}
	if u.Before["suggested"] == "true" && !sw.Suggested {
		if err := a.svc.announceSwitchClaims(ctx, tx, sc, sw); err != nil {
			return err
		}
	}
	for _, step := range u.Stepped {
		m := u.Marks[step]
		var err error
		if m == nil {
			_, err = tx.Exec(ctx, `DELETE FROM utility_switch_steps WHERE switch_id = $1 AND step = $2`, sw.ID, step)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO utility_switch_steps (owner_id, household_id, visibility, switch_id, step, done_on,
					dismissed, note, document_id, entered_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
				ON CONFLICT (switch_id, step) DO UPDATE SET done_on = EXCLUDED.done_on, dismissed = EXCLUDED.dismissed,
					note = EXCLUDED.note, document_id = EXCLUDED.document_id, entered_by = EXCLUDED.entered_by`,
				sw.OwnerID, sc.HouseholdID, string(sw.Visibility), sw.ID, step, m.DoneOn, m.Dismissed, m.Note, m.DocumentID, m.EnteredBy)
		}
		if err != nil {
			return err
		}
	}
	return a.svc.afterChange(ctx, tx, sc, Contract{ID: sw.ID, OwnerID: sw.OwnerID, Visibility: scope.Household})
}

// Diff implements actions.Differ: one row per changed field or mark of each switch. A linked
// contract shows its supplier's name (free text).
func (SwitchAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r SwitchResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		base := actions.DiffRow{Entity: SubjectSwitch, ID: ch.ID.String(), Reason: ch.Op,
			Shared: ch.Op == SwitchOpCreate && ch.Visibility == string(scope.Household)}
		for _, k := range switchKeys(ch.Before, ch.After) {
			b, okB := ch.Before[k]
			af, okA := ch.After[k]
			if (!okB && !okA) || b == af {
				continue
			}
			row := base
			row.Field, row.Before, row.After = k, b, af
			row.FreeText = strings.HasSuffix(k, "_contract")
			rows = append(rows, row)
		}
	}
	return rows, nil
}
