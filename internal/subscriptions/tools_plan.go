package subscriptions

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-write MCP (§9.67): confirming, ignoring and renaming subscriptions in bulk, as a plan the
// person applies. Merging stays in the app (its revert is not exact yet). Open alerts of an ignored
// subscription are resolved as on the page (their to-dos close with the next detection run); the
// change records their ids, and a revert opens those still resolved again.

// ActionChange is the kind of the subscription change.
const ActionChange = "subscriptions.change"

// ToolPlanChange plans it.
const ToolPlanChange = "plan_subscription_change"

const maxPlanSubs = 50

// Subscription operations.
const (
	OpConfirm = "confirm"
	OpIgnore  = "ignore"
	OpRename  = "rename"
)

// ChangeItem is one subscription's change.
type ChangeItem struct {
	ID   uuid.UUID `json:"id"`
	Op   string    `json:"op"`
	Name string    `json:"name,omitempty"`
}

// ChangeParams are the action's parameters.
type ChangeParams struct {
	Items []ChangeItem `json:"items"`
}

// ChangeRecord is what happened to one subscription; Revert reads it.
type ChangeRecord struct {
	ID              uuid.UUID `json:"id"`
	Op              string    `json:"op"`
	Outcome         string    `json:"outcome"` // changed, unchanged
	BeforeStatus    string    `json:"before_status"`
	AfterStatus     string    `json:"after_status"`
	BeforeName      string    `json:"before_name,omitempty"`
	BeforeManual    bool      `json:"before_name_manual,omitempty"`
	AfterName       string    `json:"after_name,omitempty"`
	BeforeCancelled string    `json:"before_cancelled_on,omitempty"`
	// ResolvedEvents are the open alerts the change resolved (ignore), sorted.
	ResolvedEvents []uuid.UUID `json:"resolved_events,omitempty"`
}

// ChangeResult is the action's result.
type ChangeResult struct {
	Changes []ChangeRecord `json:"changes"`
}

// ChangeAction changes subscriptions in the proposal owner's scope with the page's checks (own and
// shared ones; never the spouse's private ones).
type ChangeAction struct{ svc *Service }

var (
	_ actions.Action        = ChangeAction{}
	_ actions.DryRunner     = ChangeAction{}
	_ actions.MCPApplicable = ChangeAction{}
)

// Kind implements actions.Action.
func (ChangeAction) Kind() string { return ActionChange }

// DiffSpec implements actions.DiffSpecer.
func (ChangeAction) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: SubjectSubscription} }

// DryRunSafe implements actions.DryRunner: database rows and events only.
func (ChangeAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ChangeAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (ChangeAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["items"],"additionalProperties":false,
		"properties":{"items":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","required":["id","op"],
		"additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},
		"op":{"type":"string","enum":["confirm","ignore","rename"]},"name":{"type":"string","maxLength":120}}}}}}`, maxPlanSubs))
}

func (it ChangeItem) patch() (Patch, error) {
	switch it.Op {
	case OpConfirm:
		st := StatusActive
		return Patch{Status: &st}, nil
	case OpIgnore:
		st := StatusIgnored
		return Patch{Status: &st}, nil
	case OpRename:
		n := clean(it.Name)
		if n == "" {
			return Patch{}, fmt.Errorf("%w: rename needs a name", ErrInvalid)
		}
		return Patch{Name: &n}, nil
	}
	return Patch{}, fmt.Errorf("%w: op", ErrInvalid)
}

func dateStr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// Execute implements actions.Action; idempotent (a second run finds each at its target).
func (a ChangeAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ChangeParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	res := ChangeResult{Changes: []ChangeRecord{}}
	for _, it := range p.Items {
		patch, err := it.patch()
		if err != nil {
			return nil, err
		}
		cur, err := getSub(ctx, run.Tx, it.ID, false)
		if err != nil {
			return nil, err
		}
		if cur.OwnerID != run.Scope.UserID && cur.Visibility != scope.Household {
			return nil, ErrNotFound
		}
		rec := ChangeRecord{ID: it.ID, Op: it.Op, BeforeStatus: string(cur.Status), AfterStatus: string(cur.Status),
			BeforeName: cur.Name, BeforeManual: cur.NameManual, AfterName: cur.Name, BeforeCancelled: dateStr(cur.CancelledOn),
			Outcome: "unchanged"}
		if (patch.Status != nil && *patch.Status == cur.Status) || (patch.Name != nil && *patch.Name == cur.Name) {
			res.Changes = append(res.Changes, rec)
			continue
		}
		if patch.Status != nil && !patch.Status.Counts() {
			if rec.ResolvedEvents, err = openEventIDs(ctx, run.Tx, it.ID); err != nil {
				return nil, err
			}
		}
		out, _, err := a.svc.updateTx(ctx, run.Tx, run.Scope, it.ID, patch)
		if err != nil {
			return nil, err
		}
		rec.Outcome, rec.AfterStatus, rec.AfterName = "changed", string(out.Status), out.Name
		res.Changes = append(res.Changes, rec)
	}
	return json.Marshal(res)
}

// openEventIDs are the alerts resolveOpenEvents would resolve, sorted (the result stays
// deterministic for the preview's digest).
func openEventIDs(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM subscription_events
		WHERE subscription_id = $1 AND status = 'open' AND owner_id = lh_user_id() AND kind <> 'charged_after_cancel'
		ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// Revert implements actions.Action: a subscription still as the action left it gets its status
// (and cancellation day) or name back, and the alerts an ignore resolved are open again (those
// still resolved); one changed since is left alone. Each restored subscription publishes
// subscriptions.updated, as the page's edit does.
func (a ChangeAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ChangeResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		var tag pgconn.CommandTag
		var err error
		if ch.Op == OpRename {
			tag, err = run.Tx.Exec(ctx, `UPDATE subscriptions SET name = $2, name_manual = $3 WHERE id = $1 AND name = $4`,
				ch.ID, ch.BeforeName, ch.BeforeManual, ch.AfterName)
		} else {
			var cancelled any
			if ch.BeforeCancelled != "" {
				cancelled = ch.BeforeCancelled
			}
			tag, err = run.Tx.Exec(ctx, `UPDATE subscriptions SET status = $2, cancelled_on = $3::date WHERE id = $1 AND status = $4`,
				ch.ID, ch.BeforeStatus, cancelled, ch.AfterStatus)
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			run.Skip(SubjectSubscription+":"+ch.ID.String(), actions.SkipChangedSince)
			continue
		}
		if len(ch.ResolvedEvents) > 0 {
			if _, err := run.Tx.Exec(ctx, `UPDATE subscription_events SET status = 'open'
				WHERE id = ANY($1) AND subscription_id = $2 AND status = 'resolved' AND owner_id = lh_user_id()`,
				ch.ResolvedEvents, ch.ID); err != nil {
				return err
			}
		}
		cur, err := getSub(ctx, run.Tx, ch.ID, false)
		if err != nil {
			return err
		}
		if err := a.svc.publish(ctx, run.Tx, KindUpdated, SubjectSubscription, ch.ID, run.Scope, cur.Visibility, "user",
			map[string]string{"change": "edited"}); err != nil {
			return err
		}
	}
	return nil
}

// PlanSubItem is one entry of plan_subscription_change.
type PlanSubItem struct {
	ID   string `json:"id" jsonschema:"subscription id or its ref (subscription:<id>) from list_subscriptions"`
	Op   string `json:"op" jsonschema:"confirm (a suggestion is a real subscription), ignore (it is not one) or rename"`
	Name string `json:"name,omitempty" jsonschema:"the new name, for rename"`
}

// PlanSubInput is plan_subscription_change's input.
type PlanSubInput struct {
	Items []PlanSubItem `json:"items" jsonschema:"1..50 subscriptions"`
}

// NewPlanTool builds plan_subscription_change.
func NewPlanTool(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanChange,
		"Plans confirming, ignoring or renaming subscriptions (from list_subscriptions; duplicates_only finds likely "+
			"duplicates: compare both sides, then ignore the extra one if they really are one service). Ignore means "+
			"'not a subscription'. Merging (which keeps the charge history) is done in the app. Returns a plan with a preview; nothing changes "+
			"until it is applied.",
		ActionChange, planner,
		func(ctx context.Context, sc scope.Scope, in PlanSubInput) (any, string, error) {
			if len(in.Items) == 0 || len(in.Items) > maxPlanSubs {
				return nil, "", fmt.Errorf("%w: 1..%d subscriptions", ErrInvalid, maxPlanSubs)
			}
			var p ChangeParams
			counts := map[string]int{}
			err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				for _, it := range in.Items {
					id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(it.ID), SubjectSubscription+":"))
					if err != nil {
						return fmt.Errorf("%w: subscription id", ErrInvalid)
					}
					ci := ChangeItem{ID: id, Op: it.Op, Name: clean(it.Name)}
					if _, err := ci.patch(); err != nil {
						return err
					}
					cur, err := getSub(ctx, tx, id, false)
					if err != nil {
						return err
					}
					if cur.OwnerID != sc.UserID && cur.Visibility != scope.Household {
						return ErrNotFound
					}
					p.Items = append(p.Items, ci)
					counts[it.Op]++
				}
				return nil
			})
			if err != nil {
				return nil, "", err
			}
			var parts []string
			for _, op := range []string{OpConfirm, OpIgnore, OpRename} {
				if counts[op] > 0 {
					parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
				}
			}
			return p, "Subscriptions: " + strings.Join(parts, ", "), nil
		})
}

// DuplicateSide is one subscription of a duplicate pair, with what tells two services at the same
// price apart. name_text and merchant_text come from bank data (untrusted free text).
type DuplicateSide struct {
	Ref          string `json:"ref"`
	NameText     string `json:"name_text"`
	MerchantText string `json:"merchant_text,omitempty"`
	Status       string `json:"status"`
	Amount       string `json:"amount"`
	Cadence      string `json:"cadence"`
	NextCharge   string `json:"next_charge,omitempty"`
}

// DuplicatePair is two subscriptions that look like one. Extra is the one the fix hint ignores.
type DuplicatePair struct {
	Refs   []string        `json:"refs"`
	Sides  []DuplicateSide `json:"subscriptions"`
	Extra  string          `json:"extra"`
	Reason string          `json:"reason"`
	Fix    map[string]any  `json:"fix"`
}

// duplicateWindow: next charges this close count as the same charge.
const duplicateWindow = 5 * 24 * time.Hour

// duplicateNote tells the model what following the hint does.
const duplicateNote = "check both sides first: ignoring marks the extra one as not a subscription (revert_change " +
	"undoes it); merging them in the app instead keeps its charge history"

// nameStop are words that say nothing about which service a booking is for.
var nameStop = map[string]bool{"paypal": true, "gmbh": true, "sepa": true, "lastschrift": true, "www": true,
	"com": true, "europe": true, "payment": true, "payments": true, "services": true, "service": true, "online": true,
	"abo": true, "subscription": true, "ltd": true, "inc": true, "sarl": true, "eur": true}

// nameWords are the distinctive words (4+ letters or digits) of a subscription's names and merchant.
func nameWords(x Subscription) map[string]bool {
	out := map[string]bool{}
	for _, s := range []string{x.Name, x.Merchant, x.Display} {
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}) {
			if len([]rune(w)) >= 4 && !nameStop[w] {
				out[w] = true
			}
		}
	}
	return out
}

// sameService: the two share a distinctive word of their names or merchants, so two unrelated
// services at the same price are not called duplicates.
func sameService(a, b Subscription) bool {
	wa, wb := nameWords(a), nameWords(b)
	for w := range wa {
		if wb[w] {
			return true
		}
	}
	return false
}

func sideOf(x Subscription) DuplicateSide {
	name := x.Display
	if name == "" {
		name = x.Name
	}
	return DuplicateSide{Ref: refs.Key{Kind: SubjectSubscription, ID: x.ID}.String(), NameText: name,
		MerchantText: x.Merchant, Status: string(x.Status), Amount: x.Amount.StringFixed(2), Cadence: string(x.Cadence),
		NextCharge: dateStr(x.NextCharge)}
}

// extraOf picks the side to ignore: the suggestion when only one is, else the newer one (created
// later; the larger id on a tie), so the hint is the same on every call.
func extraOf(a, b Subscription) Subscription {
	switch {
	case a.Status == StatusSuggested && b.Status != StatusSuggested:
		return a
	case b.Status == StatusSuggested && a.Status != StatusSuggested:
		return b
	case a.CreatedAt.After(b.CreatedAt):
		return a
	case b.CreatedAt.After(a.CreatedAt):
		return b
	case strings.Compare(a.ID.String(), b.ID.String()) > 0:
		return a
	}
	return b
}

// duplicates finds candidate pairs among running subscriptions: the same amount and cadence with
// next charges at most five days apart, and a distinctive word of name or merchant in common.
func duplicates(subs []Subscription) []DuplicatePair {
	var running []Subscription
	for _, x := range subs {
		if x.Status.Counts() && x.MergedInto == nil {
			running = append(running, x)
		}
	}
	slices.SortFunc(running, func(a, b Subscription) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	out := []DuplicatePair{}
	for i := range running {
		for j := i + 1; j < len(running); j++ {
			a, b := running[i], running[j]
			if !a.Amount.Equal(b.Amount) || a.Cadence != b.Cadence || a.NextCharge == nil || b.NextCharge == nil {
				continue
			}
			d := a.NextCharge.Sub(*b.NextCharge)
			if d < 0 {
				d = -d
			}
			if d > duplicateWindow || !sameService(a, b) {
				continue
			}
			sa, sb := sideOf(a), sideOf(b)
			extra := refs.Key{Kind: SubjectSubscription, ID: extraOf(a, b).ID}.String()
			out = append(out, DuplicatePair{Refs: []string{sa.Ref, sb.Ref}, Sides: []DuplicateSide{sa, sb}, Extra: extra,
				Reason: fmt.Sprintf("same amount and cadence (%s), next charges %d days apart, similar name or merchant",
					a.Cadence, int(d.Hours()/24)),
				Fix: map[string]any{"tool": ToolPlanChange, "args": map[string]any{
					"items": []map[string]any{{"id": extra, "op": OpIgnore}}}, "note": duplicateNote}})
		}
	}
	return out
}
