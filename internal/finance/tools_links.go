package finance

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// finance_plan_links (AGENT-FIRST §3.2, Этап 3): the review queue's decisions as a plan the person
// applies — a link suggestion confirmed or rejected (a transfer pair, a duplicate, a bank ↔ broker
// transfer, a story link) and a receipt's match confirmed or rejected. Each decision runs the same
// code as the page's button, in the plan's transaction. The revert needs what the page never had
// to keep: each link decision stores the caller's rows it may touch (their pairs, broker and
// story links, «not linked» decisions and «never pair» marks on the two records) before and after,
// and sets the rows from before back when they are still as the decision left them; the pairing
// then runs again and repairs whatever it derives from them (categories, the link mirror). Receipt
// decisions keep plan_receipt_resolution's undo.

// ActionLinks is the kind of the review decisions action.
const ActionLinks = "finance.links"

// ToolPlanLinks plans it.
const ToolPlanLinks = "finance_plan_links"

const maxPlanLinks = 20

// LinkDecision is one link suggestion's decision.
type LinkDecision struct {
	Kind    LinkKind  `json:"kind"`
	A       uuid.UUID `json:"a_id"`
	B       uuid.UUID `json:"b_id"`
	Confirm bool      `json:"confirm"`
}

// LinksParams are the action's parameters: receipts are plan_receipt_resolution's match and unlink.
type LinksParams struct {
	Links    []LinkDecision       `json:"links,omitempty"`
	Receipts []ReceiptResolveItem `json:"receipts,omitempty"`
}

// linkSnapshot are the caller's rows a link decision on two records may touch, as stored (rows) and
// as compared (sig: what the revert checks is unchanged).
type linkSnapshot struct {
	Pairs      []json.RawMessage `json:"pairs,omitempty"`
	Links      []json.RawMessage `json:"links,omitempty"`
	Rejections []json.RawMessage `json:"rejections,omitempty"`
	Overrides  map[string]string `json:"overrides,omitempty"`
	Sig        []string          `json:"sig"`
}

// LinkChange is one link decision's change; Revert reads Before and After.
type LinkChange struct {
	Kind    LinkKind  `json:"link_kind"`
	A       uuid.UUID `json:"a_id"`
	B       uuid.UUID `json:"b_id"`
	Confirm bool      `json:"confirm"`
	// Outcome: changed, or unchanged when the two were already as decided.
	Outcome string `json:"outcome"`
	// What the two are to each other before and after: none, pair, duplicate, broker, story or
	// rejected.
	BeforeState string `json:"before_state"`
	AfterState  string `json:"after_state"`
	// Shared: the link (or the «no») is household-visible before or after.
	Shared bool `json:"shared,omitempty"`
}

// LinkUndo is what a changed link decision's revert needs. It is kept beside the changes, not in
// them: the rows carry ids and times a dry run and the apply make anew, and the changes are the
// plan's digest.
type LinkUndo struct {
	Kind   LinkKind     `json:"link_kind"`
	A      uuid.UUID    `json:"a_id"`
	B      uuid.UUID    `json:"b_id"`
	Before linkSnapshot `json:"before"`
	After  linkSnapshot `json:"after"`
}

// LinksChange is one decision of the plan.
type LinksChange struct {
	Link    *LinkChange           `json:"link,omitempty"`
	Receipt *ReceiptResolveChange `json:"receipt,omitempty"`
}

// LinksResult is the action's result. Owner is the author's scope (a spouse's revert queues the
// author's pairing run rather than running it as the spouse).
type LinksResult struct {
	Owner   scope.Scope   `json:"owner"`
	Changes []LinksChange `json:"changes"`
	Undo    []LinkUndo    `json:"undo,omitempty"`
}

// LinksAction makes review decisions in the proposal owner's scope and transaction.
type LinksAction struct {
	svc  *Service
	rcpt *ReceiptService
}

var (
	_ actions.Action        = LinksAction{}
	_ actions.DryRunner     = LinksAction{}
	_ actions.MCPApplicable = LinksAction{}
	_ actions.EmptyRefuser  = LinksAction{}
	_ actions.Differ        = LinksAction{}
	_ actions.RiskClasser   = LinksAction{}
)

// Kind implements actions.Action.
func (LinksAction) Kind() string { return ActionLinks }

// DryRunSafe implements actions.DryRunner: database rows, events and jobs only (the broker's
// movements and the receipts are read through other modules' readers, which only read).
func (LinksAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (LinksAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: decisions already made are refused, not a card.
func (LinksAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own records; the server raises it
// for shared ones and for many (finance_plan_links' option says the same).
func (LinksAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// ParamsSchema implements actions.Action.
func (LinksAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","additionalProperties":false,"properties":{
		"links":{"type":"array","maxItems":%[1]d,"items":{"type":"object","required":["kind","a_id","b_id","confirm"],
			"additionalProperties":false,"properties":{"kind":{"type":"string","enum":["pair","duplicate","broker","story"]},
			"a_id":{"type":"string","format":"uuid"},"b_id":{"type":"string","format":"uuid"},"confirm":{"type":"boolean"}}}},
		"receipts":{"type":"array","maxItems":%[1]d,"items":{"type":"object","required":["receipt_id","action"],
			"additionalProperties":false,"properties":{"receipt_id":{"type":"string","format":"uuid"},
			"action":{"type":"string","enum":["match","unlink"]},
			"tx_ids":{"type":"array","maxItems":5,"items":{"type":"string","format":"uuid"}}}}}}}`, maxPlanLinks))
}

func (p LinksParams) check() error {
	if len(p.Links)+len(p.Receipts) == 0 {
		return fmt.Errorf("%w: give links or receipts to decide", ErrInvalid)
	}
	if len(p.Links) > maxPlanLinks || len(p.Receipts) > maxPlanLinks {
		return fmt.Errorf("%w: at most %d links and %d receipts", ErrInvalid, maxPlanLinks, maxPlanLinks)
	}
	for _, l := range p.Links {
		if !l.Kind.Valid() || l.A == uuid.Nil || l.B == uuid.Nil || l.A == l.B {
			return fmt.Errorf("%w: link", ErrInvalid)
		}
	}
	for _, it := range p.Receipts {
		if it.Action != ResolveMatch && it.Action != ResolveUnlink {
			return fmt.Errorf("%w: a receipt is confirmed (match) or rejected (unlink)", ErrInvalid)
		}
		if err := it.check(); err != nil {
			return err
		}
	}
	return nil
}

// Execute implements actions.Action; a second run finds each decision made (unchanged).
func (a LinksAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p LinksParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	res := LinksResult{Owner: run.Scope, Changes: []LinksChange{}}
	if len(p.Links) > 0 {
		moves, err := a.svc.brokerMoves(ctx, run.Scope)
		if err != nil {
			return nil, err
		}
		for _, d := range p.Links {
			ch, undo, err := a.decideLink(ctx, run.Tx, run.Scope, moves, d)
			if err != nil {
				return nil, err
			}
			res.Changes = append(res.Changes, LinksChange{Link: &ch})
			if ch.Outcome == "changed" {
				res.Undo = append(res.Undo, undo)
			}
		}
	}
	if len(p.Receipts) > 0 {
		changes, err := a.rcpt.resolveTx(ctx, run, p.Receipts)
		if err != nil {
			return nil, err
		}
		for i := range changes {
			ch := changes[i]
			if ch.Before.same(ch.After) {
				continue // already so: nothing to show or undo
			}
			res.Changes = append(res.Changes, LinksChange{Receipt: &ch})
		}
	}
	return json.Marshal(res)
}

func (a LinksAction) decideLink(ctx context.Context, tx pgx.Tx, sc scope.Scope, moves *brokerMoves, d LinkDecision) (LinkChange, LinkUndo, error) {
	ch := LinkChange{Kind: d.Kind, A: d.A, B: d.B, Confirm: d.Confirm}
	undo := LinkUndo{Kind: d.Kind, A: d.A, B: d.B}
	before, err := readLinkRows(ctx, tx, d.A, d.B)
	if err != nil {
		return ch, undo, err
	}
	undo.Before, ch.BeforeState = before, linkState(before, d.A, d.B)
	want := string(d.Kind)
	if !d.Confirm {
		want = "rejected"
	}
	if ch.BeforeState == want {
		ch.Outcome, ch.AfterState = "unchanged", want
		return ch, undo, nil
	}
	switch {
	case d.Kind == LinkStory && d.Confirm:
		role, err := suggestedStoryRole(ctx, tx, sc, d.A, d.B)
		if err != nil {
			return ch, undo, err
		}
		err = linkStoryTx(ctx, tx, sc, d.A, d.B, role)
		if err == nil {
			err = a.queueStories(ctx, tx, sc)
		}
		if err != nil {
			return ch, undo, err
		}
	case d.Kind == LinkStory:
		if err := rejectStoryTx(ctx, tx, sc, d.A, d.B); err != nil {
			return ch, undo, err
		}
		if err := a.queueStories(ctx, tx, sc); err != nil {
			return ch, undo, err
		}
	case d.Confirm:
		if err := a.svc.confirmLinkTx(ctx, tx, sc, moves, d.Kind, d.A, d.B); err != nil {
			return ch, undo, err
		}
	default:
		if err := a.svc.rejectLinkTx(ctx, tx, sc, moves, d.Kind, d.A, d.B); err != nil {
			return ch, undo, err
		}
	}
	after, err := readLinkRows(ctx, tx, d.A, d.B)
	if err != nil {
		return ch, undo, err
	}
	undo.After, ch.AfterState, ch.Outcome = after, linkState(after, d.A, d.B), "changed"
	ch.Shared = before.shared() || after.shared()
	return ch, undo, nil
}

func (a LinksAction) queueStories(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	_, err := a.svc.jobs.InsertTx(ctx, tx, StoryArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
	return err
}

// readLinkRows reads the caller's rows a decision on a and b may touch (b may be a broker event).
func readLinkRows(ctx context.Context, tx pgx.Tx, a, b uuid.UUID) (linkSnapshot, error) {
	ids := []uuid.UUID{a, b}
	out := linkSnapshot{Overrides: map[string]string{}, Sig: []string{}}
	read := func(dst *[]json.RawMessage, q string, args ...any) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row json.RawMessage
			var sig string
			if err := rows.Scan(&row, &sig); err != nil {
				return err
			}
			*dst = append(*dst, row)
			out.Sig = append(out.Sig, sig)
		}
		return rows.Err()
	}
	if err := read(&out.Pairs, `SELECT to_jsonb(p), 'pair:' || p.kind || ':' || p.a_tx_id || ':' || p.b_tx_id || ':' || p.manual
		FROM finance_tx_pairs p WHERE p.owner_id = lh_user_id() AND (p.a_tx_id = ANY($1) OR p.b_tx_id = ANY($1)) ORDER BY 2`, ids); err != nil {
		return out, err
	}
	if err := read(&out.Links, `SELECT to_jsonb(l), 'link:' || l.role || ':' || l.from_id || ':' || l.to_id || ':' || l.manual
		FROM evidence_links l WHERE l.owner_id = lh_user_id() AND l.from_kind = 'transaction' AND l.from_id = ANY($1)
		  AND ((l.to_kind = 'broker_event' AND l.role = 'transfer_pair')
		    OR (l.to_kind = 'transaction' AND l.to_id = ANY($1) AND l.role = ANY($2)))
		ORDER BY 2`, ids, storyRoles); err != nil {
		return out, err
	}
	if err := read(&out.Rejections, `SELECT to_jsonb(r), 'rejected:' || r.kind || ':' || r.a_id || ':' || r.b_id || ':' || r.visibility
		FROM finance_link_rejections r WHERE r.owner_id = lh_user_id() AND r.a_id = ANY($1) AND r.b_id = ANY($1) ORDER BY 2`, ids); err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, `SELECT id::text, COALESCE(pair_override, '') FROM transactions
		WHERE id = ANY($1) AND owner_id = lh_user_id() ORDER BY 1`, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, v string
		if err := rows.Scan(&id, &v); err != nil {
			return out, err
		}
		out.Overrides[id] = v
		out.Sig = append(out.Sig, "override:"+id+":"+v)
	}
	return out, rows.Err()
}

// shared reports whether any of the rows is household-visible.
func (r linkSnapshot) shared() bool {
	for _, set := range [][]json.RawMessage{r.Pairs, r.Links, r.Rejections} {
		for _, row := range set {
			var v struct {
				Visibility string `json:"visibility"`
			}
			if json.Unmarshal(row, &v) == nil && v.Visibility == string(scope.Household) {
				return true
			}
		}
	}
	return false
}

// linkState says what a and b are to each other in rows.
func linkState(r linkSnapshot, a, b uuid.UUID) string {
	ends := func(x, y string) bool {
		return (x == a.String() && y == b.String()) || (x == b.String() && y == a.String())
	}
	state := "none"
	for _, s := range r.Sig {
		f := strings.Split(s, ":")
		switch {
		case f[0] == "pair" && len(f) == 5 && ends(f[2], f[3]):
			if f[1] == string(PairDuplicate) {
				return "duplicate"
			}
			return "pair"
		case f[0] == "link" && len(f) == 5 && ends(f[2], f[3]):
			if f[1] == RoleTransferPair {
				return "broker"
			}
			return "story"
		case f[0] == "rejected" && len(f) == 5 && ends(f[2], f[3]):
			state = "rejected"
		}
	}
	return state
}

// Diff implements actions.Differ: one row per booking a decision changed (field link, before and
// after the state of the two, or field receipt, linked or not), the link's own visibility marking
// it shared; the server adds each booking's.
func (LinksAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var res LinksResult
	if err := json.Unmarshal(preview, &res); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, c := range res.Changes {
		switch {
		case c.Link != nil && c.Link.Outcome == "changed":
			l := c.Link
			ends := []uuid.UUID{l.A}
			if l.Kind != LinkBroker {
				ends = append(ends, l.B)
			}
			for _, id := range ends {
				rows = append(rows, actions.DiffRow{Entity: SubjectTransaction, ID: id.String(), Field: "link",
					Before: l.BeforeState, After: l.AfterState, Reason: string(l.Kind), Shared: l.Shared})
			}
		case c.Receipt != nil:
			r := c.Receipt
			linked := func(st receiptState) map[uuid.UUID]receiptLink {
				m := map[uuid.UUID]receiptLink{}
				for _, l := range st.Links {
					m[l.TxID] = l
				}
				return m
			}
			before, after := linked(r.Before), linked(r.After)
			var ids []uuid.UUID
			for id := range before {
				ids = append(ids, id)
			}
			for id := range after {
				if _, ok := before[id]; !ok {
					ids = append(ids, id)
				}
			}
			slices.SortFunc(ids, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
			state := func(m map[uuid.UUID]receiptLink, id uuid.UUID) (string, bool) {
				l, ok := m[id]
				if !ok {
					return "none", false
				}
				return "linked", l.Visibility == string(scope.Household)
			}
			for _, id := range ids {
				b, bs := state(before, id)
				af, as := state(after, id)
				if b == af {
					continue
				}
				rows = append(rows, actions.DiffRow{Entity: SubjectTransaction, ID: id.String(), Field: "receipt",
					Before: b, After: af, Reason: r.Action, Shared: bs || as})
			}
		}
	}
	return rows, nil
}

// Revert implements actions.Action: receipts first (they were decided last), then each link
// decision whose rows are still as it left them gets the rows from before back; one changed since
// is left alone. The pairing (and the stories) run again after.
func (a LinksAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var res LinksResult
	if err := json.Unmarshal(result, &res); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	var receipts []ReceiptResolveChange
	for _, c := range res.Changes {
		if c.Receipt != nil {
			receipts = append(receipts, *c.Receipt)
		}
	}
	links := res.Undo
	if len(receipts) > 0 {
		if err := a.rcpt.revertResolveTx(ctx, run, receipts); err != nil {
			return err
		}
	}
	if len(links) == 0 {
		return nil
	}
	reverted, stories := 0, false
	// The rows are the author's: read and set back in the author's scope (a spouse's revert).
	err := run.AsAuthor(ctx, func() error {
		for _, l := range slices.Backward(links) {
			now, err := readLinkRows(ctx, run.Tx, l.A, l.B)
			if err != nil {
				return err
			}
			if !slices.Equal(now.Sig, l.After.Sig) {
				run.Skip(SubjectTransaction+":"+l.A.String(), actions.SkipChangedSince)
				continue
			}
			if err := restoreLinkRows(ctx, run.Tx, l.A, l.B, l.Before); err != nil {
				return err
			}
			reverted++
			stories = stories || l.Kind == LinkStory
		}
		return nil
	})
	if err != nil {
		return err
	}
	run.Reverted(reverted)
	if reverted == 0 {
		return nil
	}
	owner := res.Owner
	if owner.UserID == uuid.Nil {
		owner = run.Scope
	}
	if stories {
		if _, err := a.svc.jobs.InsertTx(ctx, run.Tx, StoryArgs{ScopedArgs: jobs.Scoped(owner)}, nil); err != nil {
			return err
		}
	}
	if owner.UserID != run.Scope.UserID {
		return queuePair(ctx, a.svc.jobs, run.Tx, owner, pairOpts(a.svc.clock.Now()))
	}
	moves, err := a.svc.brokerMoves(ctx, run.Scope)
	if err != nil {
		return err
	}
	others := map[uuid.UUID]bool{}
	for _, l := range links {
		for _, id := range []uuid.UUID{l.A, l.B} {
			var o uuid.UUID
			if err := run.Tx.QueryRow(ctx, `SELECT owner_id FROM transactions WHERE id = $1`, id).Scan(&o); err == nil && o != run.Scope.UserID {
				others[o] = true
			}
		}
	}
	return a.svc.afterDecision(ctx, run.Tx, run.Scope, moves, others)
}

// restoreLinkRows replaces the caller's rows of a and b with rows (the pairing's mirror of pairs
// in evidence_links is its own to repair).
func restoreLinkRows(ctx context.Context, tx pgx.Tx, a, b uuid.UUID, rows linkSnapshot) error {
	ids := []uuid.UUID{a, b}
	for _, q := range []string{
		`DELETE FROM finance_tx_pairs WHERE owner_id = lh_user_id() AND (a_tx_id = ANY($1) OR b_tx_id = ANY($1))`,
		`DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'transaction' AND from_id = ANY($1)
			AND ((to_kind = 'broker_event' AND role = 'transfer_pair') OR (to_kind = 'transaction' AND to_id = ANY($1) AND role = ANY($2)))`,
		`DELETE FROM finance_link_rejections WHERE owner_id = lh_user_id() AND a_id = ANY($1) AND b_id = ANY($1)`,
	} {
		args := []any{ids}
		if strings.Contains(q, "$2") {
			args = append(args, storyRoles)
		}
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			return err
		}
	}
	for _, set := range []struct {
		table string
		rows  []json.RawMessage
	}{{"finance_tx_pairs", rows.Pairs}, {"evidence_links", rows.Links}, {"finance_link_rejections", rows.Rejections}} {
		for _, row := range set.rows {
			if _, err := tx.Exec(ctx, `INSERT INTO `+set.table+` SELECT * FROM jsonb_populate_record(NULL::`+set.table+`, $1::jsonb)
				ON CONFLICT DO NOTHING`, row); err != nil {
				return err
			}
		}
	}
	for id, v := range rows.Overrides {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET pair_override = NULLIF($2, '')
			WHERE id = $1::uuid AND owner_id = lh_user_id() AND COALESCE(pair_override, '') <> $2`, id, v); err != nil {
			return err
		}
	}
	return nil
}
