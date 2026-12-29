package utilities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// utilities_plan_reading (AGENT-FIRST §3.2, Этап 4): a meter's readings as a plan the person
// applies — a day's reading set (added, or corrected when the meter has one that day) or a wrong
// one removed. Each runs the page's own write (insertReading, then the meter's events and runs) in
// the plan's transaction. The change keeps the day's reading before and after; the revert sets the
// row from before back while the day's reading is still as the plan left it.

// ActionReading is the kind of the reading action.
const ActionReading = "utilities.reading"

// ToolPlanReading plans it.
const ToolPlanReading = "utilities_plan_reading"

// SubjectMeter is how a meter appears in refs (energy_status) and in a plan's diff.
const SubjectMeter = "utility_meter"

const maxPlanReadings = 20

// Reading operations.
const (
	ReadingOpSet    = "set"
	ReadingOpRemove = "remove"
)

// ReadingItem is one reading of the plan.
type ReadingItem struct {
	MeterID uuid.UUID `json:"meter_id"`
	Op      string    `json:"op"`
	ReadOn  string    `json:"read_on"`
	Value   string    `json:"value,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	Source  string    `json:"source,omitempty"`
}

// ReadingParams are the action's parameters.
type ReadingParams struct {
	Readings []ReadingItem `json:"readings"`
}

// ReadingChange is what happened to one day's reading of a meter. The values are decimal strings
// in the meter's unit; empty before means the day had no reading, empty after that it has none.
type ReadingChange struct {
	ID        uuid.UUID `json:"id"`
	MeterKind string    `json:"meter_kind"`
	// The meter number's last four characters (as energy_status shows them).
	MeterLast4 string `json:"meter_last4,omitempty"`
	Unit       string `json:"unit"`
	Visibility string `json:"visibility"`
	Op         string `json:"op"`
	ReadOn     string `json:"read_on"`
	// Outcome: changed, or unchanged when the day already was as planned.
	Outcome           string `json:"outcome"`
	BeforeValue       string `json:"before_value"`
	AfterValue        string `json:"after_value"`
	BeforeReadingKind string `json:"before_reading_kind"`
	AfterReadingKind  string `json:"after_reading_kind"`
	BeforeSource      string `json:"before_source"`
	AfterSource       string `json:"after_source"`
	// The meter's reading before the day, so the person sees the jump.
	PreviousOn    string `json:"previous_on,omitempty"`
	PreviousValue string `json:"previous_value,omitempty"`
}

// readingUndo is what a changed day's revert needs beyond its change: the row from before (who
// owns and entered it, its document and contract), kept beside the changes because the plan's
// digest is the changes alone.
type readingUndo struct {
	MeterID    uuid.UUID  `json:"meter_id"`
	ReadOn     string     `json:"read_on"`
	Had        bool       `json:"had"`
	OwnerID    uuid.UUID  `json:"owner_id,omitempty"`
	Visibility string     `json:"visibility,omitempty"`
	EnteredBy  uuid.UUID  `json:"entered_by,omitempty"`
	ContractID *uuid.UUID `json:"contract_id,omitempty"`
	DocumentID *uuid.UUID `json:"document_id,omitempty"`
}

// ReadingResult is the action's result.
type ReadingResult struct {
	Changes []ReadingChange `json:"changes"`
	Undo    []readingUndo   `json:"undo,omitempty"`
}

// ReadingAction sets or removes meter readings in the proposal owner's scope with the page's checks:
// a meter the caller sees (own, or shared), one reading per meter and day.
type ReadingAction struct{ svc *Service }

var (
	_ actions.Action        = ReadingAction{}
	_ actions.DryRunner     = ReadingAction{}
	_ actions.MCPApplicable = ReadingAction{}
	_ actions.EmptyRefuser  = ReadingAction{}
	_ actions.Differ        = ReadingAction{}
	_ actions.DiffSpecer    = ReadingAction{}
	_ actions.RiskClasser   = ReadingAction{}
)

// Kind implements actions.Action.
func (ReadingAction) Kind() string { return ActionReading }

// DryRunSafe implements actions.DryRunner: database rows, events and jobs only.
func (ReadingAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ReadingAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: readings already as planned are refused, not a card.
func (ReadingAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own meter; the server raises it for a
// shared meter and for many (utilities_plan_reading's option says the same).
func (ReadingAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer: the rows are meters, whose table says who sees them.
func (ReadingAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectMeter, Table: "utility_meters"}
}

// ParamsSchema implements actions.Action.
func (ReadingAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["readings"],"additionalProperties":false,
		"properties":{"readings":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"required":["meter_id","op","read_on"],"additionalProperties":false,"properties":{
		"meter_id":{"type":"string","format":"uuid"},"op":{"type":"string","enum":["set","remove"]},
		"read_on":{"type":"string","pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
		"value":{"type":"string","pattern":"^[0-9]{1,9}(\\.[0-9]{1,3})?$"},
		"kind":{"type":"string","enum":["actual","estimated","supplier_estimate"]},
		"source":{"type":"string","enum":["manual","photo","bill","letter","portal"]}}}}}}`, maxPlanReadings))
}

// input is a set item's reading, checked as the page checks it.
func (it ReadingItem) input(today time.Time) (ReadingInput, error) {
	day, err := time.Parse(time.DateOnly, it.ReadOn)
	if err != nil {
		return ReadingInput{}, fmt.Errorf("%w: read_on", ErrInvalid)
	}
	in := ReadingInput{ReadOn: day, Source: it.Source, Kind: it.Kind}
	if it.Op == ReadingOpSet {
		if in.Value, err = decimal.NewFromString(it.Value); err != nil {
			return ReadingInput{}, fmt.Errorf("%w: set needs a value", ErrInvalid)
		}
	}
	if err := in.normalize(today); err != nil {
		return ReadingInput{}, err
	}
	return in, nil
}

func (p ReadingParams) check(today time.Time) error {
	if len(p.Readings) == 0 || len(p.Readings) > maxPlanReadings {
		return fmt.Errorf("%w: 1..%d readings", ErrInvalid, maxPlanReadings)
	}
	seen := map[string]bool{}
	for _, it := range p.Readings {
		if it.MeterID == uuid.Nil || (it.Op != ReadingOpSet && it.Op != ReadingOpRemove) {
			return fmt.Errorf("%w: reading", ErrInvalid)
		}
		if _, err := it.input(today); err != nil {
			return err
		}
		k := it.MeterID.String() + "|" + it.ReadOn
		if seen[k] {
			return fmt.Errorf("%w: one reading per meter and day", ErrInvalid)
		}
		seen[k] = true
	}
	return nil
}

// storedReading is a day's reading row as the revert needs it.
type storedReading struct {
	Reading
	OwnerID    uuid.UUID
	Visibility string
}

// readingOn is the meter's reading of day, if the caller sees one.
func readingOn(ctx context.Context, tx pgx.Tx, meterID uuid.UUID, day time.Time) (storedReading, bool, error) {
	var r storedReading
	err := tx.QueryRow(ctx, `SELECT id, meter_id, contract_id, entered_by, read_on, value, source, kind, document_id, owner_id,
		visibility FROM utility_readings WHERE meter_id = $1 AND read_on = $2`, meterID, day).Scan(&r.ID, &r.MeterID,
		&r.ContractID, &r.EnteredBy, &r.ReadOn, &r.Value, &r.Source, &r.Kind, &r.DocumentID, &r.OwnerID, &r.Visibility)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// previousReading is the meter's newest reading before day.
func previousReading(ctx context.Context, tx pgx.Tx, meterID uuid.UUID, day time.Time) (time.Time, decimal.Decimal, bool, error) {
	var on time.Time
	var v decimal.Decimal
	err := tx.QueryRow(ctx, `SELECT read_on, value FROM utility_readings WHERE meter_id = $1 AND read_on < $2
		ORDER BY read_on DESC LIMIT 1`, meterID, day).Scan(&on, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return on, v, false, nil
	}
	return on, v, err == nil, err
}

// Execute implements actions.Action; idempotent (a second run finds each day as planned).
func (a ReadingAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ReadingParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	today := a.svc.today()
	if err := p.check(today); err != nil {
		return nil, err
	}
	res := ReadingResult{Changes: []ReadingChange{}}
	touched := map[uuid.UUID]bool{}
	for _, it := range p.Readings {
		in, _ := it.input(today)
		m, err := getMeter(ctx, run.Tx, it.MeterID, false)
		if err != nil {
			return nil, err
		}
		cur, had, err := readingOn(ctx, run.Tx, m.ID, in.ReadOn)
		if err != nil {
			return nil, err
		}
		ch := ReadingChange{ID: m.ID, MeterKind: m.Kind, MeterLast4: last4(m.MeterNumber), Unit: m.Unit, Visibility: string(m.Visibility), Op: it.Op,
			ReadOn: it.ReadOn, Outcome: "unchanged"}
		if prevOn, prev, ok, err := previousReading(ctx, run.Tx, m.ID, in.ReadOn); err != nil {
			return nil, err
		} else if ok {
			ch.PreviousOn, ch.PreviousValue = prevOn.Format(time.DateOnly), prev.String()
		}
		if had {
			ch.BeforeValue, ch.BeforeReadingKind, ch.BeforeSource = cur.Value.String(), cur.Kind, cur.Source
		}
		ch.AfterValue, ch.AfterReadingKind, ch.AfterSource = ch.BeforeValue, ch.BeforeReadingKind, ch.BeforeSource
		switch {
		case it.Op == ReadingOpSet && had && cur.Value.Equal(in.Value) && cur.Kind == in.Kind && cur.Source == in.Source:
		case it.Op == ReadingOpSet:
			out, err := insertReading(ctx, run.Tx, run.Scope, m.ID, nil, in, true, nil)
			if err != nil {
				return nil, err
			}
			ch.Outcome, ch.AfterValue, ch.AfterReadingKind, ch.AfterSource = "changed", out.Value.String(), out.Kind, out.Source
		case had:
			if _, err := run.Tx.Exec(ctx, `DELETE FROM utility_readings WHERE id = $1`, cur.ID); err != nil {
				return nil, err
			}
			ch.Outcome, ch.AfterValue, ch.AfterReadingKind, ch.AfterSource = "changed", "", "", ""
		}
		res.Changes = append(res.Changes, ch)
		if ch.Outcome != "changed" {
			continue
		}
		u := readingUndo{MeterID: m.ID, ReadOn: it.ReadOn, Had: had}
		if had {
			u.OwnerID, u.Visibility, u.EnteredBy, u.ContractID, u.DocumentID = cur.OwnerID, cur.Visibility, cur.EnteredBy,
				cur.ContractID, cur.DocumentID
		}
		res.Undo = append(res.Undo, u)
		touched[m.ID] = true
	}
	if err := a.afterMeters(ctx, run.Tx, run.Scope, touched); err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// afterMeters publishes and queues the runs once per meter, in a stable order.
func (a ReadingAction) afterMeters(ctx context.Context, tx pgx.Tx, sc scope.Scope, ids map[uuid.UUID]bool) error {
	keys := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	slices.SortFunc(keys, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	for _, id := range keys {
		if err := a.svc.afterMeterChange(ctx, tx, sc, id); err != nil {
			return err
		}
	}
	return nil
}

// Revert implements actions.Action: a day whose reading is still as the plan left it gets its
// reading from before back (none, or the row as it was); a day changed since, or a meter gone, is
// left alone and reported.
func (a ReadingAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ReadingResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	undo := map[string]readingUndo{}
	for _, u := range r.Undo {
		undo[u.MeterID.String()+"|"+u.ReadOn] = u
	}
	touched := map[uuid.UUID]bool{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		ref := SubjectMeter + ":" + ch.ID.String()
		u, ok := undo[ch.ID.String()+"|"+ch.ReadOn]
		if !ok {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		day, err := time.Parse(time.DateOnly, ch.ReadOn)
		if err != nil {
			return fmt.Errorf("%w: result", ErrInvalid)
		}
		if _, err := getMeter(ctx, run.Tx, ch.ID, false); errors.Is(err, ErrNotFound) {
			run.Skip(ref, actions.SkipDeleted)
			continue
		} else if err != nil {
			return err
		}
		done, err := revertReading(ctx, run, ch, u, day)
		if err != nil {
			return err
		}
		if !done {
			run.Skip(ref, actions.SkipChangedSince)
			continue
		}
		touched[ch.ID] = true
	}
	return a.afterMeters(ctx, run.Tx, run.Scope, touched)
}

// revertReading sets one day back; false when the day is no longer as the plan left it.
func revertReading(ctx context.Context, run actions.Run, ch ReadingChange, u readingUndo, day time.Time) (bool, error) {
	cur, has, err := readingOn(ctx, run.Tx, ch.ID, day)
	if err != nil {
		return false, err
	}
	asLeft := has == (ch.AfterValue != "")
	if has && asLeft {
		after, err := decimal.NewFromString(ch.AfterValue)
		asLeft = err == nil && cur.Value.Equal(after) && cur.Kind == ch.AfterReadingKind && cur.Source == ch.AfterSource
	}
	if !asLeft {
		return false, nil
	}
	if !u.Had {
		_, err := run.Tx.Exec(ctx, `DELETE FROM utility_readings WHERE id = $1`, cur.ID)
		return err == nil, err
	}
	before, err := decimal.NewFromString(ch.BeforeValue)
	if err != nil {
		return false, fmt.Errorf("%w: result", ErrInvalid)
	}
	if has {
		_, err = run.Tx.Exec(ctx, `UPDATE utility_readings SET value = $2, kind = $3, source = $4, entered_by = $5,
			contract_id = $6, document_id = $7 WHERE id = $1`, cur.ID, before, ch.BeforeReadingKind, ch.BeforeSource,
			u.EnteredBy, u.ContractID, u.DocumentID)
		return err == nil, err
	}
	_, err = run.Tx.Exec(ctx, `INSERT INTO utility_readings (owner_id, household_id, visibility, meter_id, contract_id,
		entered_by, read_on, value, source, kind, document_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		u.OwnerID, run.Scope.HouseholdID, u.Visibility, ch.ID, u.ContractID, u.EnteredBy, day, before, ch.BeforeSource,
		ch.BeforeReadingKind, u.DocumentID)
	return err == nil, err
}

// Diff implements actions.Differ: one row per changed field of each changed day, labelled with the
// meter and the day («Strom …3456 · 28.11.2026»; no resolver names a meter).
func (ReadingAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r ReadingResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		base := actions.DiffRow{Entity: SubjectMeter, ID: ch.ID.String(), Label: readingLabel(ch), Reason: ch.Op,
			Shared: ch.Visibility == string(scope.Household), Date: ch.ReadOn}
		for _, f := range [][3]string{{"value", ch.BeforeValue, ch.AfterValue},
			{"reading_kind", ch.BeforeReadingKind, ch.AfterReadingKind}, {"source", ch.BeforeSource, ch.AfterSource}} {
			if f[1] == f[2] {
				continue
			}
			row := base
			row.Field, row.Before, row.After = f[0], f[1], f[2]
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// readingLabel names a changed day: the meter's kind as the page writes it, its number's end and the
// day.
func readingLabel(ch ReadingChange) string {
	name := kindTitle[ch.MeterKind]
	if name == "" {
		name = ch.MeterKind
	}
	if ch.MeterLast4 != "" {
		name += " …" + ch.MeterLast4
	}
	if d, err := time.Parse(time.DateOnly, ch.ReadOn); err == nil {
		return name + " · " + d.Format("02.01.2006")
	}
	return name
}
