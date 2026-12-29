package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The purchase register («Покупки», R013) in chat and over MCP (the §9.67 plan/apply pattern): a
// read tool listing the year's lines with their tax view, totals and per-merchant counts, and a plan
// tool that decides lines (accept, reject, work share, class) by id, for every undecided line of the
// year except some, or for one merchant's undecided lines. Everything runs in the caller's scope with
// the page's use cases (PurchasesOverview, applyLinePatch — the core of UpdatePurchaseLine and
// BulkPurchases): RLS shows their own and the household's lines, never the spouse's private ones.

// ActionPurchaseDecide is the kind of the purchase line decision action.
const ActionPurchaseDecide = "tax.purchase_decide"

// Tool names.
const (
	ToolListPurchases = "list_tax_purchases"
	ToolPlanPurchases = "plan_tax_purchases"
)

// maxPurchaseLines bounds one plan; maxPurchaseList one list answer.
const (
	maxPurchaseLines = 300
	maxPurchaseList  = 200
)

// Skip reasons of a line the action leaves alone.
const (
	skipDecided        = "already_decided"  // a bulk line decided since the plan
	skipNeedsReview    = "needs_review"     // a bulk accept never takes it (duplicate, subscription, uncertain, no EUR amount, Klarna/cash §35a)
	skipConfirmWorkUse = "confirm_work_use" // ≥ 90 % work use needs an explicit work_share
	skipDuplicate      = "duplicate_payment"
	skipForbidden      = "forbidden" // a medical line of the spouse, an owner-only change
	skipNotDeductible  = "not_deductible"
	skipNeedsEUR       = "needs_eur"
	skipUnpaid         = "unpaid"
	skipRefunded       = "refunded"
	skipInvalid        = "invalid"
	// skipPossibleDuplicate: a bulk accept never takes a copy of another line's payment, nor the line kept
	// for a payment already accepted in a copy (§9.83).
	skipPossibleDuplicate = "possible_duplicate"
	// skipDuplicateOf: duplicate_of names no visible line of another purchase.
	skipDuplicateOf = "duplicate_of_invalid"
)

// PurchaseDecision is one line's change in the action's params; nil fields stay. Bulk marks a line
// a bulk mode chose: it is decided only while still undecided, and accepted only when a bulk accept
// may take it (BulkPurchases' rules).
type PurchaseDecision struct {
	ID          uuid.UUID `json:"id"`
	Decision    *string   `json:"decision,omitempty"`
	WorkShare   *string   `json:"work_share,omitempty"`
	Category    *string   `json:"category,omitempty"`
	Subcategory *string   `json:"subcategory,omitempty"`
	// PersonUserID: the household member who claims the line (§9.82: a household phone or internet
	// bill of the spouse who uses it for work).
	PersonUserID *uuid.UUID `json:"person_user_id,omitempty"`
	// AmountEUR is the line's price from the invoice (an estimated split or a foreign-currency
	// line, R019): the owner's amount, which the refresh keeps.
	AmountEUR *string `json:"amount_eur,omitempty"`
	Bulk      bool    `json:"bulk,omitempty"`
	// DuplicateOf marks the line a copy of that line's payment: it is rejected (§9.83).
	DuplicateOf *uuid.UUID `json:"duplicate_of,omitempty"`
}

// PurchaseDecideParams are the action's parameters.
type PurchaseDecideParams struct {
	Year  int                `json:"year"`
	Lines []PurchaseDecision `json:"lines"`
}

// purchaseLineClass is a line's full classification (Revert restores it).
type purchaseLineClass struct {
	Category    string  `json:"category"`
	Subcategory string  `json:"subcategory,omitempty"`
	Confidence  *string `json:"confidence,omitempty"`
	Classifier  string  `json:"classifier,omitempty"`
	Version     int     `json:"version"`
	Reason      string  `json:"reason,omitempty"`
}

// purchaseLineState is what the action changes, before or after, with the line's tax view.
type purchaseLineState struct {
	Decision      string            `json:"decision"`
	WorkShare     *string           `json:"work_share"` // the stored share; nil = the class default
	Class         purchaseLineClass `json:"class"`
	TaxYear       int               `json:"tax_year"`
	DeductibleEUR string            `json:"deductible_eur"`
	Person        *string           `json:"person,omitempty"` // the stored person; nil = the purchase's owner
	// The stored EUR amount (before refunds) and where it came from: the owner's (amount_user) or
	// an even split of the order total (amount_estimated). Revert restores them.
	AmountEUR       *string `json:"amount_eur,omitempty"`
	AmountUser      bool    `json:"amount_user,omitempty"`
	AmountEstimated bool    `json:"amount_estimated,omitempty"`
}

func lineStateOf(l PurchaseLine, lc LineCalc) purchaseLineState {
	st := purchaseLineState{Decision: string(l.Decision), TaxYear: lc.TaxYear, DeductibleEUR: money(lc.Deductible),
		Class: purchaseLineClass{Category: string(l.Class.Category), Subcategory: l.Class.Subcategory,
			Classifier: l.Class.Classifier, Version: l.Class.Version, Reason: l.Class.Reason}}
	if rejectLike(l.Decision) {
		st.DeductibleEUR = money(decimal.Zero)
	}
	if l.WorkShare != nil {
		st.WorkShare = ptr(l.WorkShare.StringFixed(4))
	}
	if l.PersonUserID != nil {
		st.Person = ptr(l.PersonUserID.String())
	}
	if l.AmountEUR != nil {
		st.AmountEUR = ptr(l.AmountEUR.StringFixed(2))
	}
	st.AmountUser, st.AmountEstimated = l.AmountUser, l.AmountEstimated
	if l.Class.Confidence != nil {
		st.Class.Confidence = ptr(l.Class.Confidence.StringFixed(4))
	}
	return st
}

// sameDecision compares what a person decides: decision, share, class and an amount they entered.
func (st purchaseLineState) sameDecision(o purchaseLineState) bool {
	eq := func(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return st.Decision == o.Decision && eq(st.WorkShare, o.WorkShare) && st.Class.Category == o.Class.Category &&
		st.Class.Subcategory == o.Class.Subcategory && eq(st.Person, o.Person) && st.AmountUser == o.AmountUser &&
		(!st.AmountUser || eq(st.AmountEUR, o.AmountEUR))
}

// PurchaseDecideChange is one line's outcome.
type PurchaseDecideChange struct {
	ID           uuid.UUID          `json:"id"`
	MerchantText string             `json:"merchant_text,omitempty"`
	Description  string             `json:"description_text,omitempty"`
	AmountEUR    string             `json:"amount_eur,omitempty"`
	Outcome      string             `json:"outcome"` // changed, unchanged, skipped, not_found
	Reason       string             `json:"reason,omitempty"`
	DuplicateOf  string             `json:"duplicate_of,omitempty"`
	From         *purchaseLineState `json:"from,omitempty"`
	To           *purchaseLineState `json:"to,omitempty"`
}

// PurchaseDecideResult is what the action did; Revert reads it.
type PurchaseDecideResult struct {
	Year      int                    `json:"year"`
	Changes   []PurchaseDecideChange `json:"changes"`
	Changed   int                    `json:"changed"`
	Unchanged int                    `json:"unchanged"`
	Skipped   int                    `json:"skipped"`
	NotFound  int                    `json:"not_found"`
}

// PurchaseDecideAction decides purchase lines in the proposal owner's scope, line by line through
// the page's applyLinePatch (item, asset and the household index follow, as on the page).
type PurchaseDecideAction struct{ svc *Service }

// NewPurchaseDecideAction builds the action.
func NewPurchaseDecideAction(s *Service) PurchaseDecideAction { return PurchaseDecideAction{svc: s} }

var (
	_ actions.Action        = PurchaseDecideAction{}
	_ actions.DryRunner     = PurchaseDecideAction{}
	_ actions.MCPApplicable = PurchaseDecideAction{}
)

// Kind implements actions.Action.
func (PurchaseDecideAction) Kind() string { return ActionPurchaseDecide }

// DiffSpec implements actions.DiffSpecer.
func (PurchaseDecideAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectPurchaseLine, Table: "tax_purchase_lines"}
}

// DryRunSafe implements actions.DryRunner: database rows and outbox events in the transaction; the
// result carries no fresh ids or times.
func (PurchaseDecideAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (PurchaseDecideAction) MCPApplicable() {}

// purchaseDecisions maps the tool's verbs to line decisions.
var purchaseDecisions = map[string]LineDecision{"accept": DecisionAccepted, "reject": DecisionRejected,
	"private": DecisionPrivate, "reimbursed": DecisionReimbursed, "undecided": DecisionPending}

// ParamsSchema implements actions.Action.
func (PurchaseDecideAction) ParamsSchema() json.RawMessage {
	cats := make([]string, 0, len(groupOrder))
	for _, c := range groupOrder {
		if c != LineUnclassified {
			cats = append(cats, string(c))
		}
	}
	catJSON, _ := json.Marshal(cats)
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["year","lines"],"additionalProperties":false,
		"properties":{"year":{"type":"integer","minimum":2000,"maximum":2100},
		"lines":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","required":["id"],"additionalProperties":false,
		"properties":{"id":{"type":"string","format":"uuid"},
		"decision":{"type":"string","enum":["accept","reject","private","reimbursed","undecided"]},
		"work_share":%s,"category":{"type":"string","enum":%s},
		"subcategory":{"type":"string","pattern":"^[a-z_]{0,40}$"},"person_user_id":{"type":"string","format":"uuid"},
		"amount_eur":{"type":"string","pattern":"^[0-9]{1,7}(\\.[0-9]{1,2})?$"},"bulk":{"type":"boolean"},"duplicate_of":{"type":"string","format":"uuid"}}}}}}`,
		maxPurchaseLines, shareSchema, catJSON))
}

// patch turns a decision into the page's LinePatch.
func (d PurchaseDecision) patch() (LinePatch, error) {
	var pt LinePatch
	if d.Decision != nil {
		dec, ok := purchaseDecisions[*d.Decision]
		if !ok {
			return pt, fmt.Errorf("%w: decision", ErrInvalid)
		}
		pt.Decision = &dec
	}
	if d.DuplicateOf != nil {
		// A copy of another line's payment counts once: this one is rejected.
		if pt.Decision != nil && *pt.Decision != DecisionRejected {
			return pt, fmt.Errorf("%w: duplicate_of rejects the line (decision must be empty or reject)", ErrInvalid)
		}
		if *d.DuplicateOf == d.ID {
			return pt, fmt.Errorf("%w: a line is no duplicate of itself", ErrInvalid)
		}
		pt.Decision = ptr(DecisionRejected)
	}
	share, err := parseShare(d.WorkShare)
	if err != nil {
		return pt, err
	}
	pt.WorkShare = share
	if d.Category != nil {
		pt.Category = ptr(LineCategory(*d.Category))
	}
	pt.Subcategory = d.Subcategory
	pt.PersonUserID = d.PersonUserID
	if d.AmountEUR != nil {
		a, err := decimal.NewFromString(strings.TrimSpace(*d.AmountEUR))
		if err != nil || a.Exponent() < -2 {
			return pt, fmt.Errorf("%w: amount_eur is a EUR amount like 129.99", ErrInvalid)
		}
		pt.AmountEUR = &a
	}
	if pt.Decision == nil && pt.WorkShare == nil && pt.Category == nil && pt.Subcategory == nil && pt.PersonUserID == nil &&
		pt.AmountEUR == nil {
		return pt, fmt.Errorf("%w: nothing to change", ErrInvalid)
	}
	return pt, pt.validate()
}

// skipReason names why applyLinePatch refused a line; ok is false for an error that must abort.
func skipReason(err error) (string, bool) {
	var dup *DuplicateError
	switch {
	case errors.As(err, &dup) || errors.Is(err, ErrAlreadyInReturn):
		return skipDuplicate, true
	case errors.Is(err, ErrForbidden):
		return skipForbidden, true
	case errors.Is(err, ErrLineNotDeductible):
		return skipNotDeductible, true
	case errors.Is(err, ErrLineNeedsEUR):
		return skipNeedsEUR, true
	case errors.Is(err, ErrLineUnpaid):
		return skipUnpaid, true
	case errors.Is(err, ErrLineRefunded):
		return skipRefunded, true
	case errors.Is(err, ErrLineConfirmWorkUse):
		return skipConfirmWorkUse, true
	case errors.Is(err, ErrInvalid):
		return skipInvalid, true
	}
	return "", false
}

// Execute implements actions.Action; idempotent (a second run finds every line at its target).
func (a PurchaseDecideAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p PurchaseDecideParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	res := PurchaseDecideResult{Year: p.Year, Changes: []PurchaseDecideChange{}}
	seen := map[uuid.UUID]bool{}
	var groups map[uuid.UUID]*dupGroup // the copies of one payment (§9.83), read once for a bulk accept
	years := map[int]bool{}            // the years the changed lines reach, evaluated at the end (§9.88)
	for _, d := range p.Lines {
		if seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		if d.Bulk && groups == nil {
			ps, err := a.svc.purchases.ListPurchases(ctx, run.Tx, PurchaseQuery{FromYear: p.Year - 1, ToYear: p.Year + 1, WithDetail: true})
			if err != nil {
				return nil, err
			}
			groups = duplicateGroups(ps)
		}
		ch, err := a.decide(ctx, run, p.Year, d, groups, years)
		if err != nil {
			return nil, err
		}
		switch ch.Outcome {
		case "changed":
			res.Changed++
		case "unchanged":
			res.Unchanged++
		case "skipped":
			res.Skipped++
		default:
			res.NotFound++
		}
		res.Changes = append(res.Changes, ch)
	}
	if err := a.svc.queueEvaluateSet(ctx, run.Tx, run.Scope, years); err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// decide applies one decision; a line it changed adds the years it reaches to years.
func (a PurchaseDecideAction) decide(ctx context.Context, run actions.Run, year int, d PurchaseDecision,
	groups map[uuid.UUID]*dupGroup, years map[int]bool) (PurchaseDecideChange, error) {
	ch := PurchaseDecideChange{ID: d.ID, Outcome: "not_found"}
	pt, err := d.patch()
	if err != nil {
		return ch, err
	}
	p, l, err := a.svc.loadLine(ctx, run.Tx, d.ID)
	if errors.Is(err, ErrNotFound) {
		return ch, nil
	}
	if err != nil {
		return ch, err
	}
	lc, err := a.svc.lineCalcTx(ctx, run.Tx, p, l)
	if err != nil {
		return ch, err
	}
	from := lineStateOf(l, lc)
	ch.MerchantText, ch.Description, ch.From = truncate(p.Merchant, 60), truncate(l.Description, 80), &from
	if lc.KnownAmount {
		ch.AmountEUR = money(lc.Base)
	}
	skip := func(reason string) (PurchaseDecideChange, error) {
		ch.Outcome, ch.Reason = "skipped", reason
		return ch, nil
	}
	if d.DuplicateOf != nil {
		// The line kept must be one the proposal owner sees, of another purchase.
		ch.DuplicateOf = d.DuplicateOf.String()
		// Read only, never locked: FOR UPDATE would need the update policy on a line the owner
		// only sees, and the plan's check (getPurchaseLine without a lock) would pass while this failed.
		kept, err := a.svc.purchases.GetPurchaseLine(ctx, run.Tx, *d.DuplicateOf, false)
		if errors.Is(err, ErrNotFound) {
			return skip(skipDuplicateOf)
		}
		if err != nil {
			return ch, err
		}
		if kept.PurchaseID == l.PurchaseID {
			return skip(skipDuplicateOf)
		}
	}
	accept := pt.Decision != nil && *pt.Decision == DecisionAccepted
	switch {
	case d.Bulk && l.Decision != DecisionPending:
		return skip(skipDecided)
	case d.Bulk && accept && dupBulkBlocked(groups, p):
		return skip(skipPossibleDuplicate)
	case d.Bulk && accept:
		// BulkPurchases' rule: only what a bulk accept may take, and the ≥ 90 % confirmation only
		// with an explicit share.
		bc := lc
		if pt.Category != nil {
			bl := l
			bl.Class = LineClass{Category: *pt.Category, Classifier: classifierUser, Confidence: conf("1")}
			if pt.Subcategory != nil {
				bl.Class.Subcategory = *pt.Subcategory
			}
			bc = calcLine(p, bl, false, paramsNear(year))
		}
		if !bc.Suggestable(false) {
			return skip(skipNeedsReview)
		}
		if bc.ConfirmWorkUse && pt.WorkShare == nil {
			return skip(skipConfirmWorkUse)
		}
	case accept && pt.WorkShare == nil && l.Decision != DecisionAccepted && l.WorkShare == nil && lc.ConfirmWorkUse:
		return skip(skipConfirmWorkUse) // UpdatePurchaseLine's rule
	}
	if _, _, err := a.svc.applyLinePatchSavepoint(ctx, run.Tx, run.Scope, d.ID, pt); err != nil {
		if reason, ok := skipReason(err); ok {
			return skip(reason)
		}
		return ch, err
	}
	p, l, err = a.svc.loadLine(ctx, run.Tx, d.ID)
	if err != nil {
		return ch, err
	}
	if lc, err = a.svc.lineCalcTx(ctx, run.Tx, p, l); err != nil {
		return ch, err
	}
	to := lineStateOf(l, lc)
	ch.To, ch.Outcome = &to, "unchanged"
	if !from.sameDecision(to) {
		ch.Outcome = "changed"
	}
	// Any applied patch may move the figures (an amount, a class), not only a changed decision.
	years[year] = true
	return ch, a.svc.addLineYears(ctx, run.Tx, years, p, l, a.svc.clock.Now())
}

// Revert implements actions.Action: a changed line still at its target gets its decision, share
// and class back and its item follows; a line decided again since is left alone. A class the
// classifier had set comes back as the person's (a person's class is never overwritten by a
// classifier, so the restore keeps the category and subcategory under the person's name).
func (a PurchaseDecideAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r PurchaseDecideResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	years := map[int]bool{} // the years the restored lines reach, evaluated at the end (§9.88)
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" || ch.From == nil || ch.To == nil {
			continue
		}
		p, l, err := a.svc.loadLine(ctx, run.Tx, ch.ID)
		if errors.Is(err, ErrNotFound) {
			run.Skip(SubjectPurchaseLine+":"+ch.ID.String(), actions.SkipDeleted)
			continue
		}
		if err != nil {
			return err
		}
		lc, err := a.svc.lineCalcTx(ctx, run.Tx, p, l)
		if err != nil {
			return err
		}
		if !lineStateOf(l, lc).sameDecision(*ch.To) {
			run.Skip(SubjectPurchaseLine+":"+ch.ID.String(), actions.SkipChangedSince)
			continue
		}
		f := ch.From
		if ch.To.AmountUser && !sameAmount(*f, *ch.To) {
			if err := a.restoreLineAmount(ctx, run.Tx, l.ID, *f); err != nil {
				return err
			}
		}
		if f.Class.Category != string(l.Class.Category) || f.Class.Subcategory != l.Class.Subcategory {
			c := LineClass{Category: LineCategory(f.Class.Category), Subcategory: f.Class.Subcategory,
				Classifier: f.Class.Classifier, Version: f.Class.Version, Reason: f.Class.Reason}
			if f.Class.Confidence != nil {
				c.Confidence = conf(*f.Class.Confidence)
			}
			ok, err := a.svc.purchases.SetLineClass(ctx, run.Tx, l.ID, c)
			if err != nil {
				return err
			}
			if !ok {
				c.Classifier, c.Confidence, c.Version, c.Reason = classifierUser, conf("1"), classVersion, ""
				if _, err := a.svc.purchases.SetLineClass(ctx, run.Tx, l.ID, c); err != nil {
					return err
				}
			}
		}
		person := l.PersonUserID
		if !eqPtr(f.Person, ch.To.Person) { // the plan moved the line to another person: back
			person = nil
			if f.Person != nil {
				id, err := uuid.Parse(*f.Person)
				if err != nil {
					return fmt.Errorf("%w: result", ErrInvalid)
				}
				person = &id
			}
		}
		v := LineVerdict{Decision: LineDecision(f.Decision), PersonUserID: person, WorkShare: nil,
			Depreciation: l.Depreciation, UsefulLifeMonths: l.UsefulLifeMonth, LabourEUR: l.LabourEUR}
		if f.WorkShare != nil {
			d, err := decimal.NewFromString(*f.WorkShare)
			if err != nil {
				return fmt.Errorf("%w: result", ErrInvalid)
			}
			v.WorkShare = &d
		}
		if err := a.svc.purchases.SetLineVerdict(ctx, run.Tx, l.ID, run.Scope.UserID, a.svc.clock.Now(), v); err != nil {
			return err
		}
		if p, l, err = a.svc.loadLine(ctx, run.Tx, ch.ID); err != nil {
			return err
		}
		if _, err := a.svc.syncLineItem(ctx, run.Tx, run.Scope, p, l, syncOpts{}); err != nil {
			return err
		}
		if err := a.svc.addLineYears(ctx, run.Tx, years, p, l, a.svc.clock.Now()); err != nil {
			return err
		}
	}
	return a.svc.queueEvaluateSet(ctx, run.Tx, run.Scope, years)
}

// sameAmount compares the stored amount and its origin.
func sameAmount(a, b purchaseLineState) bool {
	eq := func(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }
	return a.AmountUser == b.AmountUser && a.AmountEstimated == b.AmountEstimated && eq(a.AmountEUR, b.AmountEUR)
}

// restoreLineAmount writes a line's EUR amount back as the plan found it: the person's, or
// the owner's (an estimate or a converted amount) from its source.
func (a PurchaseDecideAction) restoreLineAmount(ctx context.Context, tx pgx.Tx, id uuid.UUID, st purchaseLineState) error {
	var amount *decimal.Decimal
	if st.AmountEUR != nil {
		d, err := decimal.NewFromString(*st.AmountEUR)
		if err != nil {
			return fmt.Errorf("%w: result", ErrInvalid)
		}
		amount = &d
	}
	return a.svc.purchases.RestoreLineAmount(ctx, tx, id, amount, st.AmountUser, st.AmountEstimated)
}

// PlanPurchaseLine is one line's decision in plan_tax_purchases.
type PlanPurchaseLine struct {
	ID          string  `json:"id" jsonschema:"line id from list_tax_purchases"`
	Decision    string  `json:"decision,omitempty" jsonschema:"accept, reject, private (private use: works as reject), reimbursed (the employer paid it back: works as reject) or undecided (back to pending); empty keeps the decision"`
	WorkShare   *string `json:"work_share,omitempty" jsonschema:"work share 0..1, e.g. 0.5; accepting a computer, phone or furniture at the default 100 % needs work_share 1 (the person confirms at least 90 % work use)"`
	Category    *string `json:"category,omitempty" jsonschema:"new class, e.g. wk.arbeitsmittel, wk.fortbildung, wk.other, wk.gewerkschaft, sa.spende, 35a.handwerker, 35a.haushaltsnah, agb.krankheit, insurance, none"`
	Subcategory *string `json:"subcategory,omitempty" jsonschema:"subcategory of the class, e.g. computer, furniture, books, software_cloud"`
	Person      *string `json:"person,omitempty" jsonschema:"who claims the line: owner, spouse or a person's name from tax_summary — e.g. a household phone or internet bill (telekommunikation_20) of the spouse who uses it for work"`
	DuplicateOf string  `json:"duplicate_of,omitempty" jsonschema:"line id of the copy kept: this line is the same payment (an invoice and its receipt, a PDF and its mail, a PayPal or bank copy) and is rejected; see duplicate_of in list_tax_purchases"`
	AmountEUR   *string `json:"amount_eur,omitempty" jsonschema:"the line's real price in EUR from the invoice, e.g. 129.99: replaces an estimate (flag estimated: the order total split evenly over its items, R019) or fills a foreign-currency line (needs_fx); only on your own lines, kept by later refreshes"`
}

// PlanPurchasesInput is plan_tax_purchases' input.
type PlanPurchasesInput struct {
	Year  int                `json:"year" jsonschema:"tax year, e.g. 2025"`
	Lines []PlanPurchaseLine `json:"lines,omitempty" jsonschema:"decisions on single lines"`
	// AcceptAllUndecided accepts every undecided deductible line of the year except Except and the
	// lines given in Lines.
	AcceptAllUndecided bool     `json:"accept_all_undecided,omitempty" jsonschema:"accept every undecided deductible line of the year (those a bulk accept may take; the others are shown as skipped) except the ids in except and those in lines"`
	Except             []string `json:"except,omitempty" jsonschema:"line ids the bulk modes leave alone"`
	// Merchant decides one merchant's undecided lines of the year.
	Merchant       string  `json:"merchant,omitempty" jsonschema:"merchant_norm from list_tax_purchases: decide this merchant's undecided lines of the year"`
	MerchantAction string  `json:"merchant_action,omitempty" jsonschema:"accept or reject (with merchant)"`
	BulkWorkShare  *string `json:"bulk_work_share,omitempty" jsonschema:"work share 0..1 for the lines a bulk mode accepts"`
	BulkCategory   *string `json:"bulk_category,omitempty" jsonschema:"class for the lines a merchant accept takes, e.g. wk.arbeitsmittel"`
	BulkSubcat     *string `json:"bulk_subcategory,omitempty" jsonschema:"subcategory with bulk_category"`
}

// newPlanPurchases builds plan_tax_purchases.
func newPlanPurchases(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanPurchases,
		"Plans decisions on the tax purchase register (Werbungskosten, §35a, donations from receipts): accept, reject, "+
			"private or reimbursed, a work share, a new class or the real price (amount_eur, for an estimated split or a "+
			"foreign-currency line) per line id; accept_all_undecided accepts every "+
			"undecided deductible line of the year except the given ids; merchant + merchant_action decides one "+
			"merchant's undecided lines; lines[].duplicate_of rejects a line as a copy of another line's payment (a bulk accept never takes a possible duplicate). Ids and merchants come from list_tax_purchases. Returns a plan whose preview "+
			"lists each line's outcome (changed, unchanged, skipped with the reason, not_found); nothing changes until "+
			"it is applied.",
		ActionPurchaseDecide, planner,
		func(ctx context.Context, sc scope.Scope, in PlanPurchasesInput) (any, string, error) {
			return planPurchases(ctx, s, sc, in)
		})
}

func parseLineIDs(raw []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(raw))
	for _, r := range raw {
		id, err := uuid.Parse(strings.TrimSpace(r))
		if err != nil {
			return nil, fmt.Errorf("%w: line id %q", ErrInvalid, truncate(r, 40))
		}
		out = append(out, id)
	}
	return out, nil
}

func planPurchases(ctx context.Context, s *Service, sc scope.Scope, in PlanPurchasesInput) (any, string, error) {
	if _, err := s.system(in.Year); err != nil {
		return nil, "", err
	}
	bulkMerchant := strings.TrimSpace(in.Merchant)
	if bulkMerchant != "" {
		if !merchantNormRe.MatchString(bulkMerchant) {
			return nil, "", fmt.Errorf("%w: merchant is a merchant_norm from list_tax_purchases", ErrInvalid)
		}
		if in.MerchantAction != "accept" && in.MerchantAction != "reject" {
			return nil, "", fmt.Errorf("%w: merchant_action must be accept or reject", ErrInvalid)
		}
	} else if in.MerchantAction != "" {
		return nil, "", fmt.Errorf("%w: merchant_action needs merchant", ErrInvalid)
	}
	if in.AcceptAllUndecided && bulkMerchant != "" {
		return nil, "", fmt.Errorf("%w: accept_all_undecided or merchant, not both", ErrInvalid)
	}
	if (in.BulkCategory != nil || in.BulkSubcat != nil) && bulkMerchant == "" {
		return nil, "", fmt.Errorf("%w: bulk_category goes with merchant", ErrInvalid)
	}
	except, err := parseLineIDs(in.Except)
	if err != nil {
		return nil, "", err
	}
	params := PurchaseDecideParams{Year: in.Year, Lines: []PurchaseDecision{}}
	explicit := map[uuid.UUID]bool{}
	dupOf := map[uuid.UUID]bool{} // the lines kept that duplicate_of names
	verbs := map[string]int{}
	for _, pl := range in.Lines {
		ids, err := parseLineIDs([]string{pl.ID})
		if err != nil {
			return nil, "", err
		}
		d := PurchaseDecision{ID: ids[0], WorkShare: pl.WorkShare, Category: pl.Category, Subcategory: pl.Subcategory,
			AmountEUR: pl.AmountEUR}
		if pl.Decision != "" {
			d.Decision = ptr(pl.Decision)
		}
		if pl.Person != nil {
			if d.PersonUserID, err = resolvePerson(ctx, s, sc, *pl.Person); err != nil {
				return nil, "", err
			}
		}
		if pl.DuplicateOf != "" {
			of, err := parseLineIDs([]string{pl.DuplicateOf})
			if err != nil {
				return nil, "", err
			}
			d.DuplicateOf = &of[0]
			dupOf[of[0]] = true
		}
		if _, err := d.patch(); err != nil {
			return nil, "", err
		}
		if explicit[d.ID] {
			return nil, "", fmt.Errorf("%w: line %s is given twice", ErrInvalid, d.ID)
		}
		explicit[d.ID] = true
		params.Lines = append(params.Lines, d)
		switch {
		case pl.DuplicateOf != "":
			verbs["reject as duplicate"]++
		case pl.Decision != "":
			verbs[pl.Decision]++
		case pl.Category != nil:
			verbs["reclassify"]++
		case pl.AmountEUR != nil:
			verbs["set amount"]++
		case pl.Person != nil && pl.WorkShare == nil:
			verbs["person"]++
		default:
			verbs["work share"]++
		}
	}
	// Every explicit line must be visible to the caller (RLS: own and household lines).
	if len(explicit) > 0 {
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			for id := range explicit {
				if _, err := s.purchases.GetPurchaseLine(ctx, tx, id, false); err != nil {
					if errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%w: purchase line %s", ErrNotFound, id)
					}
					return err
				}
			}
			for id := range dupOf {
				if _, err := s.purchases.GetPurchaseLine(ctx, tx, id, false); err != nil {
					if errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%w: duplicate_of line %s", ErrNotFound, id)
					}
					return err
				}
			}
			return nil
		}); err != nil {
			return nil, "", err
		}
	}
	bulkN := 0
	if in.AcceptAllUndecided || bulkMerchant != "" {
		share, err := parseShare(in.BulkWorkShare)
		if err != nil {
			return nil, "", err
		}
		ov, err := s.PurchasesOverview(ctx, sc, in.Year, PurchaseFilter{Merchant: bulkMerchant,
			IncludeNone: bulkMerchant != "" && in.MerchantAction == "reject"})
		if err != nil {
			return nil, "", err
		}
		verb := "accept"
		if bulkMerchant != "" {
			verb = in.MerchantAction
		}
		for _, v := range ov.Lines {
			id := v.Line.ID
			if v.Line.Decision != DecisionPending || explicit[id] || slices.Contains(except, id) {
				continue
			}
			// A line of no deductible class can never be accepted (the merchant mode with a class
			// gives it one).
			if verb == "accept" && v.Calc.Category == "" && in.BulkCategory == nil {
				continue
			}
			d := PurchaseDecision{ID: id, Decision: ptr(verb), Bulk: true}
			if verb == "accept" {
				if share != nil {
					d.WorkShare = ptr(share.StringFixed(4))
				}
				d.Category, d.Subcategory = in.BulkCategory, in.BulkSubcat
			}
			params.Lines = append(params.Lines, d)
			bulkN++
		}
		if bulkN > 0 {
			verbs[verb+" (bulk)"] += bulkN
		}
	}
	if len(params.Lines) == 0 {
		return nil, "", fmt.Errorf("%w: no line to decide (no undecided line matches)", ErrInvalid)
	}
	if len(params.Lines) > maxPurchaseLines {
		return nil, "", fmt.Errorf("%w: %d lines, at most %d per plan: plan by merchant or with except", ErrInvalid,
			len(params.Lines), maxPurchaseLines)
	}
	names := make([]string, 0, len(verbs))
	for v, n := range verbs {
		names = append(names, fmt.Sprintf("%s ×%d", v, n))
	}
	slices.Sort(names)
	summary := fmt.Sprintf("Tax purchases %d: %d lines (%s)", in.Year, len(params.Lines), strings.Join(names, ", "))
	if bulkMerchant != "" {
		summary += " of merchant " + bulkMerchant
	}
	if len(except) > 0 {
		summary += fmt.Sprintf(", %d left out", len(except))
	}
	return params, summary, nil
}

// ListPurchasesInput is list_tax_purchases' input.
type ListPurchasesInput struct {
	Year        int    `json:"year" jsonschema:"tax year, e.g. 2025"`
	Status      string `json:"status,omitempty" jsonschema:"undecided, accepted, rejected or all (default)"`
	Merchant    string `json:"merchant,omitempty" jsonschema:"only this merchant_norm"`
	IncludeNone bool   `json:"include_none,omitempty" jsonschema:"also lines classed as not deductible (none) and parts of subscriptions"`
	Offset      int    `json:"offset,omitempty" jsonschema:"skip this many lines (paging, 200 per answer)"`
}

// PurchaseLineOut is one line for the model. Free text from receipts and bank data is in *_text.
type PurchaseLineOut struct {
	ID             string   `json:"id"`
	PaidOn         string   `json:"paid_on"`
	AcquiredOn     string   `json:"acquired_on,omitempty" jsonschema:"delivery date when it differs from the payment (decides the year and GWG/AfA)"`
	MerchantText   string   `json:"merchant_text"`
	MerchantNorm   string   `json:"merchant_norm"`
	Description    string   `json:"description_text"`
	AmountEUR      string   `json:"amount_eur,omitempty" jsonschema:"empty: no EUR amount yet (needs_fx)"`
	AmountOrig     string   `json:"amount_orig,omitempty"`
	Currency       string   `json:"currency,omitempty"`
	Category       string   `json:"category"`
	Subcategory    string   `json:"subcategory,omitempty"`
	Confidence     string   `json:"confidence,omitempty"`
	Decision       string   `json:"decision" jsonschema:"pending (undecided), accepted, rejected, private or reimbursed"`
	WorkShare      string   `json:"work_share"`
	ShareDefault   bool     `json:"work_share_default" jsonschema:"the class default, not the person's"`
	ConfirmWorkUse bool     `json:"confirm_work_use" jsonschema:"accepting needs an explicit work_share (at least 90 % work use)"`
	TaxYear        int      `json:"tax_year" jsonschema:"the year it counts in (delivery year; AfA: first instalment year)"`
	Depreciation   string   `json:"depreciation,omitempty" jsonschema:"immediate, gwg (up to 800 EUR net), one_year or linear (AfA)"`
	UsefulLife     int      `json:"useful_life_months,omitempty"`
	UnitNetEUR     string   `json:"unit_net_eur,omitempty" jsonschema:"net price per unit, against the GWG limit"`
	Deductible     string   `json:"deductible_this_year_eur" jsonschema:"what the line deducts in the listed year (AfA: this year's instalment; §35a: the labour cost)"`
	BulkAcceptable bool     `json:"bulk_acceptable" jsonschema:"accept_all_undecided / merchant accept would take it"`
	DuplicateOf    string   `json:"duplicate_of,omitempty" jsonschema:"possible copy of this line (the same payment as an invoice, receipt, PDF, PayPal or bank copy): never taken by a bulk accept; reject it with plan_tax_purchases lines[{id, duplicate_of}] unless it is a payment of its own"`
	Duplicates     []string `json:"duplicates,omitempty" jsonschema:"lines that look like copies of this payment (kept here: the best-documented one)"`
	Flags          []string `json:"flags,omitempty"`
	Mine           bool     `json:"mine"`
	Visibility     string   `json:"visibility"`
}

// PurchaseMerchantOut counts one merchant's lines of the year.
type PurchaseMerchantOut struct {
	MerchantNorm  string   `json:"merchant_norm"`
	MerchantText  string   `json:"merchant_text"`
	Undecided     int      `json:"undecided"`
	Accepted      int      `json:"accepted"`
	Rejected      int      `json:"rejected"`
	UndecidedEUR  string   `json:"undecided_eur"`
	DeductibleEUR string   `json:"accepted_deductible_eur"`
	Fix           *FixHint `json:"fix,omitempty"`
}

// PurchaseTotals sums the year's lines (all of them, whatever the filter).
type PurchaseTotals struct {
	Lines               int    `json:"lines"`
	Undecided           int    `json:"undecided"`
	Accepted            int    `json:"accepted"`
	Rejected            int    `json:"rejected"`
	GrossEUR            string `json:"gross_eur"`
	AcceptedDeductible  string `json:"accepted_deductible_eur"`
	UndecidedDeductible string `json:"undecided_deductible_eur" jsonschema:"what the undecided lines would deduct this year if accepted"`
}

// PurchasePersonOut compares a person's Werbungskosten with the Pauschbetrag.
type PurchasePersonOut struct {
	Person         string `json:"person" jsonschema:"me or spouse"`
	ConfirmedEUR   string `json:"wk_confirmed_eur"`
	SuggestedEUR   string `json:"wk_suggested_eur"`
	CommuteEUR     string `json:"commute_eur"`
	HomeofficeEUR  string `json:"homeoffice_eur"`
	PauschbetragEU string `json:"pauschbetrag_eur"`
	ItemizingBeats string `json:"itemizing_beats" jsonschema:"none, if_accepted or yes: whether itemising beats the lump sum"`
	GainEUR        string `json:"gain_eur"`
	GainIfAccepted string `json:"gain_if_accepted_eur"`
}

// ListPurchasesOutput is list_tax_purchases' answer.
type ListPurchasesOutput struct {
	Year       int                   `json:"year"`
	Lines      []PurchaseLineOut     `json:"lines"`
	LinesTotal int                   `json:"lines_total" jsonschema:"lines matching the filter (the answer holds up to 200 from offset)"`
	Totals     PurchaseTotals        `json:"totals"`
	Merchants  []PurchaseMerchantOut `json:"merchants" jsonschema:"per merchant, most undecided first"`
	Persons    []PurchasePersonOut   `json:"persons"`
	Backfill   string                `json:"backfill" jsonschema:"none (the caller's register holds no purchase of the year yet), pending (it does, but its unclassified lines wait for the owner to confirm the backfill estimate in the app), classifying (the confirmed LLM classification is running) or ready (nothing waits)"`
	FixHint    string                `json:"fix_hint"`
}

// newListPurchases builds list_tax_purchases.
func newListPurchases(s *Service) (agenttools.Tool, error) {
	return agenttools.NewFunc(ToolListPurchases,
		"Lists the tax purchase register of a year (receipt and order lines that may be Werbungskosten such as "+
			"Arbeitsmittel, Fortbildung, §35a services or donations; own and shared lines, never the spouse's private "+
			"ones): date, merchant, description, EUR amount, class, work share, the year the line counts in "+
			"(delivery year, AfA), GWG/AfA method, decision and what it deducts; with totals, per-merchant counts and "+
			"the Pauschbetrag comparison. status filters undecided, accepted or rejected. Decide with plan_tax_purchases.",
		func(ctx context.Context, sc scope.Scope, in ListPurchasesInput) (ListPurchasesOutput, error) {
			return listPurchasesForAgent(ctx, s, sc, in)
		})
}

func bulkAcceptable(v PurchaseLineView) bool {
	return v.Line.Decision == DecisionPending && v.Calc.Suggestable(false) && !v.Calc.ConfirmWorkUse && !v.Dup.Blocked
}

func listPurchasesForAgent(ctx context.Context, s *Service, sc scope.Scope, in ListPurchasesInput) (ListPurchasesOutput, error) {
	match := map[string]func(LineDecision) bool{
		"":          func(LineDecision) bool { return true },
		"all":       func(LineDecision) bool { return true },
		"undecided": func(d LineDecision) bool { return d == DecisionPending },
		"accepted":  func(d LineDecision) bool { return d == DecisionAccepted },
		"rejected":  rejectLike,
	}[in.Status]
	if match == nil {
		return ListPurchasesOutput{}, fmt.Errorf("%w: status must be undecided, accepted, rejected or all", ErrInvalid)
	}
	if in.Merchant != "" && !merchantNormRe.MatchString(in.Merchant) {
		return ListPurchasesOutput{}, fmt.Errorf("%w: merchant is a merchant_norm", ErrInvalid)
	}
	if in.Offset < 0 {
		in.Offset = 0
	}
	ov, err := s.PurchasesOverview(ctx, sc, in.Year, PurchaseFilter{Merchant: in.Merchant, IncludeNone: in.IncludeNone})
	if err != nil {
		return ListPurchasesOutput{}, err
	}
	out := ListPurchasesOutput{Year: in.Year, Lines: []PurchaseLineOut{}, Merchants: []PurchaseMerchantOut{},
		Persons: []PurchasePersonOut{}, Backfill: ov.Backfill.State,
		FixHint: "plan_tax_purchases{year, lines?: [{id, decision?, work_share?, category?, subcategory?, person?, amount_eur?, duplicate_of?}], " +
			"accept_all_undecided?, except?, merchant?, merchant_action?, bulk_work_share?, bulk_category?}"}
	gross, accDed, undDed := decimal.Zero, decimal.Zero, decimal.Zero
	type merchantSums struct {
		out      PurchaseMerchantOut
		und, ded decimal.Decimal
	}
	byMerchant := map[string]*merchantSums{}
	var order []string
	for _, v := range ov.Lines {
		l, lc := v.Line, v.Calc
		ded := decimal.Zero
		if lc.TaxYear == in.Year {
			ded = lc.Deductible
		}
		m := byMerchant[v.Purchase.MerchantNorm]
		if m == nil {
			m = &merchantSums{out: PurchaseMerchantOut{MerchantNorm: v.Purchase.MerchantNorm,
				MerchantText: truncate(v.Purchase.Merchant, 80)}}
			byMerchant[v.Purchase.MerchantNorm] = m
			order = append(order, v.Purchase.MerchantNorm)
		}
		out.Totals.Lines++
		gross = gross.Add(lc.Base)
		switch {
		case l.Decision == DecisionPending:
			out.Totals.Undecided++
			m.out.Undecided++
			m.und = m.und.Add(lc.Base)
			if lc.Category != "" {
				undDed = undDed.Add(ded)
			}
		case l.Decision == DecisionAccepted:
			out.Totals.Accepted++
			m.out.Accepted++
			accDed = accDed.Add(ded)
			m.ded = m.ded.Add(ded)
		default:
			out.Totals.Rejected++
			m.out.Rejected++
		}
		if !match(l.Decision) {
			continue
		}
		out.LinesTotal++
		if out.LinesTotal <= in.Offset || len(out.Lines) >= maxPurchaseList {
			continue
		}
		out.Lines = append(out.Lines, purchaseLineOut(v, sc, in.Year))
	}
	out.Totals.GrossEUR, out.Totals.AcceptedDeductible, out.Totals.UndecidedDeductible = money(gross), money(accDed), money(undDed)
	for _, k := range order {
		m := byMerchant[k]
		m.out.UndecidedEUR, m.out.DeductibleEUR = money(m.und), money(m.ded)
		if m.out.Undecided > 0 {
			m.out.Fix = &FixHint{Tool: ToolPlanPurchases, Args: map[string]any{"year": in.Year, "merchant": k,
				"merchant_action": "accept"}}
		}
		out.Merchants = append(out.Merchants, m.out)
	}
	slices.SortStableFunc(out.Merchants, func(a, b PurchaseMerchantOut) int { return b.Undecided - a.Undecided })
	for _, p := range ov.Persons {
		who := "spouse"
		if p.UserID == sc.UserID {
			who = "me"
		}
		out.Persons = append(out.Persons, PurchasePersonOut{Person: who, ConfirmedEUR: money(p.Confirmed),
			SuggestedEUR: money(p.Suggested), CommuteEUR: money(p.Commute), HomeofficeEUR: money(p.Homeoffice),
			PauschbetragEU: money(p.Pauschbetrag), ItemizingBeats: p.Beats, GainEUR: money(p.Gain),
			GainIfAccepted: money(p.GainIfAccepted)})
	}
	return out, nil
}

func purchaseLineOut(v PurchaseLineView, sc scope.Scope, year int) PurchaseLineOut {
	p, l, lc := v.Purchase, v.Line, v.Calc
	o := PurchaseLineOut{ID: l.ID.String(), PaidOn: date(lc.PaidOn), MerchantText: truncate(p.Merchant, 80),
		MerchantNorm: p.MerchantNorm, Description: truncate(l.Description, 160), Category: string(l.Class.Category),
		Subcategory: l.Class.Subcategory, Decision: string(l.Decision), WorkShare: lc.Share.StringFixed(4),
		ShareDefault: lc.ShareDefault, ConfirmWorkUse: lc.ConfirmWorkUse, TaxYear: lc.TaxYear, Depreciation: lc.Method,
		UsefulLife: lc.Life, Deductible: money(decimal.Zero), BulkAcceptable: bulkAcceptable(v), Flags: lc.Flags,
		Mine: l.OwnerID == sc.UserID, Visibility: string(l.Visibility)}
	if !lc.AcquiredOn.Equal(lc.PaidOn) {
		o.AcquiredOn = date(lc.AcquiredOn)
	}
	if v.Dup.Of != nil {
		o.DuplicateOf = v.Dup.Of.String()
	}
	for _, id := range v.Dup.Copies {
		o.Duplicates = append(o.Duplicates, id.String())
	}
	if lc.KnownAmount {
		o.AmountEUR = money(lc.Base)
	}
	if p.Currency != "" && p.Currency != "EUR" && l.AmountOrig != nil {
		o.AmountOrig, o.Currency = money(*l.AmountOrig), p.Currency
	}
	if l.Class.Confidence != nil {
		o.Confidence = l.Class.Confidence.StringFixed(2)
	}
	if lc.TaxYear == year && !rejectLike(l.Decision) {
		o.Deductible = money(lc.Deductible)
	}
	if lc.Method != "" {
		in := DeprInput{Subcategory: l.Class.Subcategory, AmountEUR: lc.Base, Qty: l.Qty, VATRate: l.VATRate}
		o.UnitNetEUR = money(in.UnitNet())
	}
	return o
}

func eqPtr(x, y *string) bool { return x == nil && y == nil || x != nil && y != nil && *x == *y }

// resolvePerson finds a household member by role (owner, spouse) or display name (§9.82).
func resolvePerson(ctx context.Context, s *Service, sc scope.Scope, who string) (*uuid.UUID, error) {
	who = strings.TrimSpace(who)
	var out *uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		members, err := listMembers(ctx, tx)
		if err != nil {
			return err
		}
		for _, m := range members {
			role := string(RoleSpouse) // the household's member is the tax return's spouse
			if m.Role == string(RoleOwner) {
				role = string(RoleOwner)
			}
			if strings.EqualFold(role, who) || strings.EqualFold(m.DisplayName, who) {
				if out != nil && *out != m.ID {
					return fmt.Errorf("%w: person %q is ambiguous: use owner or spouse", ErrInvalid, truncate(who, 40))
				}
				out = ptr(m.ID)
			}
		}
		return nil
	})
	if err == nil && out == nil {
		err = fmt.Errorf("%w: person %q is no household member (owner, spouse or a name)", ErrInvalid, truncate(who, 40))
	}
	return out, err
}
