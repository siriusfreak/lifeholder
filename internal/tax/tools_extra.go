package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// tax_plan_extra (AGENT-FIRST §3.3, Этап 7): what a person does on «Расходы → Медицина»,
// «Unterhalt» and «Nebenkosten» and the plan_tax_* tools do not reach, as one plan the person
// applies — a Krankheitskosten bill accepted, rejected or reopened; a Pflege-Pauschbetrag moved into
// the joint return or kept private; an Unterhalt transfer's channel set or the transfer left out; a
// Nebenkosten statement's allocation over the years. Each runs the page's own write in the plan's
// transaction. The change keeps every record's state before and after; the revert sets the state
// from before back while the record is still as the plan left it.
//
// The class is the server's: a bill of a household purchase, a statement the spouse sees, or a care
// entry whose Pauschbetrag enters or leaves the joint return touches what the spouse sees, so the
// plan is at least C2; an Unterhalt transfer is always private.

// ActionExtra is the kind of the action.
const ActionExtra = "tax.extra"

// ToolPlanExtra plans it.
const ToolPlanExtra = "tax_plan_extra"

// The record kinds of the plan's changes (refs and diff rows).
const (
	SubjectCare             = "tax_care"
	SubjectUnterhaltPayment = "tax_unterhalt_payment"
	SubjectNebenkosten      = "tax_nebenkosten"
)

// The operations.
const (
	ExtraMedicalLine      = "medical_line"
	ExtraCareShare        = "care_share"
	ExtraUnterhaltPayment = "unterhalt_payment"
	ExtraNKAllocation     = "nebenkosten_allocation"
)

const maxExtraChanges = 50

// Skip reasons of a change the page would refuse.
const (
	skipNotMedical     = "not_medical"
	skipOtherYear      = "other_year"
	skipNotOwner       = "not_owner"
	skipItemsConfirmed = "items_confirmed"
)

var extraDecisions = map[string]LineDecision{"accept": DecisionAccepted, "reject": DecisionRejected, "pending": DecisionPending}

// ExtraChangeParam is one record's change in the action's params.
type ExtraChangeParam struct {
	Op         string    `json:"op"`
	ID         uuid.UUID `json:"id"`
	Decision   string    `json:"decision,omitempty"`
	Share      *bool     `json:"share,omitempty"`
	Channel    string    `json:"channel,omitempty"`
	Excluded   *bool     `json:"excluded,omitempty"`
	Allocation string    `json:"allocation,omitempty"`
}

// ExtraPlanParams are the action's parameters.
type ExtraPlanParams struct {
	Year    int                `json:"year"`
	Changes []ExtraChangeParam `json:"changes"`
}

func (p ExtraPlanParams) check() error {
	if p.Year < 2020 || p.Year > 2100 {
		return fmt.Errorf("%w: year", ErrInvalid)
	}
	if len(p.Changes) == 0 || len(p.Changes) > maxExtraChanges {
		return fmt.Errorf("%w: 1..%d changes", ErrInvalid, maxExtraChanges)
	}
	seen := map[string]bool{}
	for _, c := range p.Changes {
		if c.ID == uuid.Nil {
			return fmt.Errorf("%w: id", ErrInvalid)
		}
		k := c.Op + "|" + c.ID.String()
		if seen[k] {
			return fmt.Errorf("%w: one change per record", ErrInvalid)
		}
		seen[k] = true
		switch c.Op {
		case ExtraMedicalLine:
			if _, ok := extraDecisions[c.Decision]; !ok {
				return fmt.Errorf("%w: medical_line needs decision accept, reject or pending", ErrInvalid)
			}
		case ExtraCareShare:
			if c.Share == nil {
				return fmt.Errorf("%w: care_share needs share", ErrInvalid)
			}
		case ExtraUnterhaltPayment:
			if c.Channel == "" && c.Excluded == nil {
				return fmt.Errorf("%w: unterhalt_payment needs channel or excluded", ErrInvalid)
			}
			if c.Channel != "" && !validChannel(c.Channel) {
				return fmt.Errorf("%w: channel", ErrInvalid)
			}
		case ExtraNKAllocation:
			if c.Allocation != string(NKAllocAbrechnung) && c.Allocation != string(NKAllocVorauszahlung) {
				return fmt.Errorf("%w: allocation abrechnung or vorauszahlung", ErrInvalid)
			}
		default:
			return fmt.Errorf("%w: op", ErrInvalid)
		}
	}
	return nil
}

// ExtraChange is what happened to one record. Before and after are the fields the change sets,
// as strings ("accepted", "true", "bank"); Label names the record for the person.
type ExtraChange struct {
	Op     string            `json:"op"`
	Entity string            `json:"entity"`
	ID     uuid.UUID         `json:"id"`
	Label  string            `json:"label"`
	Date   string            `json:"date,omitempty"`
	Amount string            `json:"amount,omitempty"`
	Before map[string]string `json:"before,omitempty"`
	After  map[string]string `json:"after,omitempty"`
	// Joint: the change moves an amount into the joint return or out of it (the spouse sees it).
	Joint bool `json:"joint,omitempty"`
	// Visibility of the record itself.
	Visibility string `json:"visibility,omitempty"`
	// Outcome: changed, unchanged (already so), skipped (the page refuses it: Reason) or not_found.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// ExtraResult is the action's result; Revert reads it.
type ExtraResult struct {
	Year    int           `json:"year"`
	Changes []ExtraChange `json:"changes"`
}

// ExtraAction runs tax_plan_extra's changes in the proposal owner's scope with the pages' writes.
type ExtraAction struct{ svc *Service }

// NewExtraAction builds the action.
func NewExtraAction(s *Service) ExtraAction { return ExtraAction{svc: s} }

var (
	_ actions.Action        = ExtraAction{}
	_ actions.DryRunner     = ExtraAction{}
	_ actions.MCPApplicable = ExtraAction{}
	_ actions.EmptyRefuser  = ExtraAction{}
	_ actions.Differ        = ExtraAction{}
	_ actions.DiffSpecser   = ExtraAction{}
	_ actions.RiskClasser   = ExtraAction{}
)

// Kind implements actions.Action.
func (ExtraAction) Kind() string { return ActionExtra }

// DryRunSafe implements actions.DryRunner: database rows, outbox events and queued jobs only.
func (ExtraAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ExtraAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: records already as planned are refused, not a card.
func (ExtraAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the caller's own records; the server raises it
// for what the spouse sees (tax_plan_extra's option says the same).
func (ExtraAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpecs implements actions.DiffSpecser: the tables that say who sees each kind of record. Care
// entries and Unterhalt transfers are private by their tables' checks; a care change that moves
// the Pauschbetrag into the joint return marks its row shared itself.
func (ExtraAction) DiffSpecs() []actions.DiffSpec {
	return []actions.DiffSpec{
		{Entity: SubjectPurchaseLine, Table: "tax_purchase_lines"},
		{Entity: SubjectCare, Private: true},
		{Entity: SubjectUnterhaltPayment, Private: true},
		{Entity: SubjectNebenkosten, Table: "tax_nebenkosten"},
	}
}

// ParamsSchema implements actions.Action.
func (ExtraAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["year","changes"],"additionalProperties":false,
		"properties":{"year":{"type":"integer","minimum":2020,"maximum":2100},
		"changes":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","required":["op","id"],
		"additionalProperties":false,"properties":{
		"op":{"type":"string","enum":["medical_line","care_share","unterhalt_payment","nebenkosten_allocation"]},
		"id":{"type":"string","format":"uuid"},
		"decision":{"type":"string","enum":["accept","reject","pending"]},
		"share":{"type":"boolean"},
		"channel":{"type":"string","enum":["bank","remittance","cash","ewallet"]},
		"excluded":{"type":"boolean"},
		"allocation":{"type":"string","enum":["abrechnung","vorauszahlung"]}}}}}}`, maxExtraChanges))
}

// extraRun is one Execute or Revert: the years whose evaluation follows at the end.
type extraRun struct {
	a     ExtraAction
	run   actions.Run
	years map[int]bool
}

// Execute implements actions.Action; idempotent (a second run finds every record as planned).
func (a ExtraAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ExtraPlanParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	x := &extraRun{a: a, run: run, years: map[int]bool{}}
	res := ExtraResult{Year: p.Year, Changes: []ExtraChange{}}
	for _, c := range p.Changes {
		var ch ExtraChange
		var err error
		switch c.Op {
		case ExtraMedicalLine:
			ch, err = x.medicalLine(ctx, p.Year, c)
		case ExtraCareShare:
			ch, err = x.careShare(ctx, c)
		case ExtraUnterhaltPayment:
			ch, err = x.payment(ctx, p.Year, c)
		case ExtraNKAllocation:
			ch, err = x.allocation(ctx, c)
		}
		if err != nil {
			return nil, err
		}
		res.Changes = append(res.Changes, ch)
	}
	if err := a.svc.queueEvaluateSet(ctx, run.Tx, run.Scope, x.years); err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func boolStr(b bool) string { return strconv.FormatBool(b) }

// medicalLine decides a Krankheitskosten bill as «Медицина» does (UpdatePurchaseLine's write).
func (x *extraRun) medicalLine(ctx context.Context, year int, c ExtraChangeParam) (ExtraChange, error) {
	ch := ExtraChange{Op: c.Op, Entity: SubjectPurchaseLine, ID: c.ID, Outcome: "not_found"}
	p, l, err := x.a.svc.loadLine(ctx, x.run.Tx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return ch, nil
	}
	if err != nil {
		return ch, err
	}
	ch.Label, ch.Date = truncate(p.Merchant+" · "+l.Description, 120), date(p.PaidOn)
	ch.Visibility = string(p.Visibility)
	if string(l.Class.Category) != string(LineKrankheit) {
		ch.Outcome, ch.Reason = "skipped", skipNotMedical
		return ch, nil
	}
	// The plan is of one year (its summary, its evaluation): a bill of another year is that
	// year's plan.
	if p.Year != year {
		ch.Outcome, ch.Reason = "skipped", skipOtherYear
		return ch, nil
	}
	to := extraDecisions[c.Decision]
	ch.Before, ch.After = map[string]string{"decision": string(l.Decision)}, map[string]string{"decision": string(to)}
	ch.Outcome = "unchanged"
	if l.Decision == to {
		return ch, nil
	}
	if _, _, err := x.a.svc.applyLinePatchSavepoint(ctx, x.run.Tx, x.run.Scope, c.ID, LinePatch{Decision: &to}); err != nil {
		reason, ok := skipReason(err)
		if !ok {
			return ch, err
		}
		ch.Outcome, ch.Reason, ch.After = "skipped", reason, nil
		return ch, nil
	}
	ch.Outcome = "changed"
	x.years[year] = true
	p, l, err = x.a.svc.loadLine(ctx, x.run.Tx, c.ID)
	if err != nil {
		return ch, err
	}
	return ch, x.a.svc.addLineYears(ctx, x.run.Tx, x.years, p, l, x.a.svc.clock.Now())
}

// careShare moves a Pflege-Pauschbetrag into the joint return or back (UpdateCare's write).
func (x *extraRun) careShare(ctx context.Context, c ExtraChangeParam) (ExtraChange, error) {
	ch := ExtraChange{Op: c.Op, Entity: SubjectCare, ID: c.ID, Outcome: "not_found", Visibility: string(scope.Private)}
	if x.a.svc.extras == nil {
		return ch, nil
	}
	e, err := x.a.svc.getCare(ctx, x.run.Tx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return ch, nil
	}
	if err != nil {
		return ch, err
	}
	ch.Label, ch.Amount = truncate("Pflege-Pauschbetrag PG "+e.pgLabel()+": "+e.CaredName, 120), money(e.PflegePauschbetrag(e.Year))
	ch.Before, ch.After = map[string]string{"joint_return": boolStr(e.Shared)}, map[string]string{"joint_return": boolStr(*c.Share)}
	// The Pauschbetrag enters or leaves the joint return: the spouse sees it either way.
	ch.Joint = e.Shared || *c.Share
	ch.Outcome = "unchanged"
	if e.Shared == *c.Share {
		return ch, nil
	}
	if err := x.a.svc.setCareShared(ctx, x.run.Tx, x.run.Scope, e, *c.Share); err != nil {
		return ch, err
	}
	ch.Outcome = "changed"
	x.years[e.Year] = true
	return ch, nil
}

// setCareShared stores the entry's sharing and keeps its item in step (UpdateCare's write).
func (s *Service) setCareShared(ctx context.Context, tx pgx.Tx, sc scope.Scope, e CareEntry, shared bool) error {
	in := CareInput{CaredName: e.CaredName, Pflegegrad: e.Pflegegrad, Helpless: e.Helpless, Carers: e.Carers, AtHome: true,
		Unpaid: true, DocumentID: e.DocumentID, Shared: shared}
	if err := s.extras.UpdateCare(ctx, tx, e.ID, in.row()); err != nil {
		return err
	}
	next, err := s.getCare(ctx, tx, e.ID)
	if err != nil {
		return err
	}
	return s.syncCareItem(ctx, tx, sc, next)
}

// paymentState is a transfer's fields the change sets.
func paymentState(p UnterhaltPayment) map[string]string {
	return map[string]string{"channel": p.Channel, "excluded": boolStr(p.Excluded)}
}

// payment sets an Unterhalt transfer's channel or leaves it out (UpdateUnterhaltPayment's write).
func (x *extraRun) payment(ctx context.Context, year int, c ExtraChangeParam) (ExtraChange, error) {
	ch := ExtraChange{Op: c.Op, Entity: SubjectUnterhaltPayment, ID: c.ID, Outcome: "not_found", Visibility: string(scope.Private)}
	if x.a.svc.unterhalt == nil {
		return ch, nil
	}
	pay, err := x.a.svc.unterhalt.GetPayment(ctx, x.run.Tx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return ch, nil
	}
	if err != nil {
		return ch, err
	}
	ch.Label, ch.Date, ch.Amount = "Unterhalt "+pay.BookingDate.Format(time.DateOnly), pay.BookingDate.Format(time.DateOnly), money(pay.AmountEUR)
	ch.Before = paymentState(pay)
	if c.Channel != "" {
		pay.Channel = c.Channel
	}
	if c.Excluded != nil {
		pay.Excluded = *c.Excluded
	}
	ch.After = paymentState(pay)
	ch.Outcome = "unchanged"
	if ch.Before["channel"] == ch.After["channel"] && ch.Before["excluded"] == ch.After["excluded"] {
		return ch, nil
	}
	if err := x.a.svc.unterhalt.UpdatePayment(ctx, x.run.Tx, pay); err != nil {
		return ch, err
	}
	ch.Outcome = "changed"
	x.years[year] = true
	if y := pay.BookingDate.Year(); y != year {
		x.years[y] = true
	}
	return ch, nil
}

// allocation sets how a statement's §35a amounts spread over the years (UpdateNebenkosten's write
// and its refusals: only the owner, never once the statement's items are confirmed).
func (x *extraRun) allocation(ctx context.Context, c ExtraChangeParam) (ExtraChange, error) {
	ch := ExtraChange{Op: c.Op, Entity: SubjectNebenkosten, ID: c.ID, Outcome: "not_found"}
	if x.a.svc.extras == nil {
		return ch, nil
	}
	cur, err := x.a.svc.getNKStatement(ctx, x.run.Tx, c.ID)
	if errors.Is(err, ErrNotFound) {
		return ch, nil
	}
	if err != nil {
		return ch, err
	}
	ch.Label, ch.Visibility = truncate(cur.Title, 120), string(cur.Visibility)
	if cur.IssuedOn != nil {
		ch.Date = cur.IssuedOn.Format(time.DateOnly)
	}
	to := NKAllocation(c.Allocation)
	ch.Before, ch.After = map[string]string{"allocation": string(cur.Allocation)}, map[string]string{"allocation": string(to)}
	ch.Outcome = "unchanged"
	if cur.Allocation == to {
		return ch, nil
	}
	if cur.OwnerID != x.run.Scope.UserID {
		ch.Outcome, ch.Reason, ch.After = "skipped", skipNotOwner, nil
		return ch, nil
	}
	ok, err := x.a.svc.setNKAllocation(ctx, x.run.Tx, x.run.Scope, cur, to)
	if err != nil {
		return ch, err
	}
	if !ok {
		ch.Outcome, ch.Reason, ch.After = "skipped", skipItemsConfirmed, nil
		return ch, nil
	}
	ch.Outcome = "changed"
	return ch, nil
}

// setNKAllocation stores a statement's allocation and queues the years before and after; false
// when the items would move to other years after one was confirmed (UpdateNebenkosten's rule).
func (s *Service) setNKAllocation(ctx context.Context, tx pgx.Tx, sc scope.Scope, cur NKStatement, to NKAllocation) (bool, error) {
	next := cur
	next.Allocation = to
	if !slices.Equal(cur.Years(), next.Years()) {
		confirmed, err := hasConfirmedNKItem(ctx, tx, cur.DocumentID)
		if err != nil {
			return false, err
		}
		if confirmed {
			return false, nil
		}
	}
	if err := s.extras.SetAllocation(ctx, tx, cur.ID, to, cur.ReceivedManual); err != nil {
		return false, err
	}
	years := append(cur.Years(), next.Years()...)
	years = append(years, cur.IssueYear())
	slices.Sort(years)
	for _, y := range slices.Compact(years) {
		if err := s.queueEvaluate(ctx, tx, sc, y); err != nil {
			return false, err
		}
	}
	return true, nil
}

// Revert implements actions.Action: a record still as the plan left it gets its state from before
// back; one changed since, or gone, is left alone and reported.
func (a ExtraAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ExtraResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	x := &extraRun{a: a, run: run, years: map[int]bool{}}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		ref := ch.Entity + ":" + ch.ID.String()
		skip, err := x.revert(ctx, r.Year, ch)
		if err != nil {
			return err
		}
		if skip != "" {
			run.Skip(ref, skip)
		}
	}
	return a.svc.queueEvaluateSet(ctx, run.Tx, run.Scope, x.years)
}

// revert sets one record back; the skip reason when it cannot ("" when done).
func (x *extraRun) revert(ctx context.Context, year int, ch ExtraChange) (string, error) {
	gone := func(err error) (string, error) {
		if errors.Is(err, ErrNotFound) {
			return actions.SkipDeleted, nil
		}
		return "", err
	}
	switch ch.Op {
	case ExtraMedicalLine:
		_, l, err := x.a.svc.loadLine(ctx, x.run.Tx, ch.ID)
		if err != nil {
			return gone(err)
		}
		if string(l.Decision) != ch.After["decision"] {
			return actions.SkipChangedSince, nil
		}
		back := LineDecision(ch.Before["decision"])
		if _, _, err := x.a.svc.applyLinePatchSavepoint(ctx, x.run.Tx, x.run.Scope, ch.ID, LinePatch{Decision: &back}); err != nil {
			if _, ok := skipReason(err); ok {
				return actions.SkipChangedSince, nil
			}
			return "", err
		}
		x.years[year] = true
		// Every year the line counts in, as apply queues them (a late refund, an asset's AfA).
		p, l, err := x.a.svc.loadLine(ctx, x.run.Tx, ch.ID)
		if err != nil {
			return "", err
		}
		if err := x.a.svc.addLineYears(ctx, x.run.Tx, x.years, p, l, x.a.svc.clock.Now()); err != nil {
			return "", err
		}
	case ExtraCareShare:
		if x.a.svc.extras == nil {
			return actions.SkipDeleted, nil
		}
		e, err := x.a.svc.getCare(ctx, x.run.Tx, ch.ID)
		if err != nil {
			return gone(err)
		}
		if boolStr(e.Shared) != ch.After["joint_return"] {
			return actions.SkipChangedSince, nil
		}
		if err := x.a.svc.setCareShared(ctx, x.run.Tx, x.run.Scope, e, ch.Before["joint_return"] == "true"); err != nil {
			return "", err
		}
		x.years[e.Year] = true
	case ExtraUnterhaltPayment:
		if x.a.svc.unterhalt == nil {
			return actions.SkipDeleted, nil
		}
		pay, err := x.a.svc.unterhalt.GetPayment(ctx, x.run.Tx, ch.ID)
		if err != nil {
			return gone(err)
		}
		now := paymentState(pay)
		if now["channel"] != ch.After["channel"] || now["excluded"] != ch.After["excluded"] {
			return actions.SkipChangedSince, nil
		}
		pay.Channel, pay.Excluded = ch.Before["channel"], ch.Before["excluded"] == "true"
		if err := x.a.svc.unterhalt.UpdatePayment(ctx, x.run.Tx, pay); err != nil {
			return "", err
		}
		x.years[year] = true
	case ExtraNKAllocation:
		cur, err := x.a.svc.getNKStatement(ctx, x.run.Tx, ch.ID)
		if err != nil {
			return gone(err)
		}
		if string(cur.Allocation) != ch.After["allocation"] {
			return actions.SkipChangedSince, nil
		}
		ok, err := x.a.svc.setNKAllocation(ctx, x.run.Tx, x.run.Scope, cur, NKAllocation(ch.Before["allocation"]))
		if err != nil {
			return "", err
		}
		if !ok {
			return actions.SkipChangedSince, nil
		}
	}
	return "", nil
}

// Diff implements actions.Differ: one row per field a changed record gets, labelled with the
// record; a care change that moves an amount into the joint return or out of it is shared.
func (ExtraAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r ExtraResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		keys := make([]string, 0, len(ch.After))
		for k := range ch.After {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if ch.Before[k] == ch.After[k] {
				continue
			}
			row := actions.DiffRow{Entity: ch.Entity, ID: ch.ID.String(), Label: ch.Label, Field: k,
				Before: ch.Before[k], After: ch.After[k], Reason: ch.Op, Date: ch.Date, Amount: ch.Amount,
				Currency: currencyOf(ch.Amount), Shared: ch.Joint || ch.Visibility == string(scope.Household)}
			if ch.Op == ExtraCareShare {
				// The entry is the author's private record until the plan is applied: the spouse
				// learns only that a Pflege-Pauschbetrag moves, not for whom nor at which Pflegegrad
				// (the amount tells the grade).
				row.SpouseLabel = "Pflege-Pauschbetrag"
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func currencyOf(amount string) string {
	if amount == "" {
		return ""
	}
	return "EUR"
}

// extraSummary is the plan's server-written summary: the operations and how many records each.
func extraSummary(p ExtraPlanParams) string {
	counts := map[string]int{}
	for _, c := range p.Changes {
		counts[c.Op]++
	}
	var parts []string
	for _, op := range []string{ExtraMedicalLine, ExtraCareShare, ExtraUnterhaltPayment, ExtraNKAllocation} {
		if counts[op] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
		}
	}
	return fmt.Sprintf("Tax %d: %s", p.Year, strings.Join(parts, ", "))
}

// ToolExtras is tax_summary's list of the records tax_plan_extra changes: the caller's care
// entries, Unterhalt transfers and the Nebenkosten statements they see, each with its id. The
// Krankheitskosten bills are list_tax_purchases' lines of category agb.krankheit.
type ToolExtras struct {
	Care              []ToolCare             `json:"care,omitempty"`
	UnterhaltPayments []ToolUnterhaltPayment `json:"unterhalt_payments,omitempty"`
	Nebenkosten       []ToolNebenkosten      `json:"nebenkosten,omitempty"`
	Note              string                 `json:"note"`
}

// ToolCare is a Pflege-Pauschbetrag entry.
type ToolCare struct {
	ID         string `json:"id"`
	CaredName  string `json:"cared_name"`
	Pflegegrad int    `json:"pflegegrad"`
	AmountEUR  string `json:"pauschbetrag_eur"`
	Joint      bool   `json:"in_joint_return"`
}

// ToolUnterhaltPayment is an Unterhalt transfer of the year.
type ToolUnterhaltPayment struct {
	ID          string `json:"id"`
	RecipientID string `json:"recipient_id"`
	BookingDate string `json:"booking_date"`
	AmountEUR   string `json:"amount_eur"`
	Channel     string `json:"channel"`
	Excluded    bool   `json:"excluded"`
}

// ToolNebenkosten is a Nebenkosten statement.
type ToolNebenkosten struct {
	ID         string `json:"id"`
	IssuedOn   string `json:"issued_on,omitempty"`
	PeriodFrom string `json:"period_from,omitempty"`
	PeriodTo   string `json:"period_to,omitempty"`
	Allocation string `json:"allocation"`
	Mine       bool   `json:"mine"`
	Shared     bool   `json:"shared"`
}

// maxToolTransfers bounds the transfers tax_summary lists (the newest first).
const maxToolTransfers = 60

const extrasNote = "Change these with tax_plan_extra; Krankheitskosten bills are list_tax_purchases lines of category agb.krankheit."

// AgentExtras lists the year's records tax_plan_extra changes, as the caller sees them.
func (s *Service) AgentExtras(ctx context.Context, sc scope.Scope, year int) (ToolExtras, error) {
	out := ToolExtras{Note: extrasNote}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if s.extras != nil {
			care, err := s.listCare(ctx, tx, year)
			if err != nil {
				return err
			}
			for _, e := range care {
				out.Care = append(out.Care, ToolCare{ID: e.ID.String(), CaredName: e.CaredName, Pflegegrad: e.Pflegegrad,
					AmountEUR: money(e.PflegePauschbetrag(year)), Joint: e.Shared})
			}
			sts, err := s.listNKStatements(ctx, tx)
			if err != nil {
				return err
			}
			for _, st := range sts {
				if !slices.Contains(st.Years(), year) && st.IssueYear() != year {
					continue
				}
				out.Nebenkosten = append(out.Nebenkosten, ToolNebenkosten{ID: st.ID.String(), IssuedOn: dayOpt(st.IssuedOn),
					PeriodFrom: dayOpt(st.PeriodFrom), PeriodTo: dayOpt(st.PeriodTo), Allocation: string(st.Allocation),
					Mine: st.OwnerID == sc.UserID, Shared: st.Visibility == scope.Household})
			}
		}
		if s.unterhalt != nil {
			from := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
			pays, err := s.unterhalt.ListPayments(ctx, tx, from, from.AddDate(1, 0, -1))
			if err != nil {
				return err
			}
			slices.SortStableFunc(pays, func(a, b UnterhaltPayment) int { return b.BookingDate.Compare(a.BookingDate) })
			for i, p := range pays {
				if i == maxToolTransfers {
					break
				}
				out.UnterhaltPayments = append(out.UnterhaltPayments, ToolUnterhaltPayment{ID: p.ID.String(),
					RecipientID: p.RecipientID.String(), BookingDate: p.BookingDate.Format(time.DateOnly),
					AmountEUR: money(p.AmountEUR), Channel: p.Channel, Excluded: p.Excluded})
			}
		}
		return nil
	})
	return out, err
}
