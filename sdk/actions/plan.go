package actions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// OriginMCP is a plan an MCP client made with a write-enabled token (§9.67). Its origin_ref is
// MCPRef(token id): only that token can apply it, within PlanTTL.
const OriginMCP Origin = "mcp"

// PlanTTL is how long an MCP plan lives. After that it is withdrawn (rejected, error "expired")
// the next time the person's proposals are read, planned or approved, so a stale preview can no
// longer be applied over MCP nor approved in the app. Proposals of kinds that are not MCP-applicable
// (propose_* over MCP) are approved in the app and do not expire.
const PlanTTL = 30 * time.Minute

// MaxApply bounds one apply_changes call.
const MaxApply = 20

// MCPRef is the origin_ref of a plan made with an MCP token.
func MCPRef(tokenID string) string { return "mcp_token:" + tokenID }

// DryRunner marks actions whose Execute has no effect outside its transaction (only rows in the
// database and River jobs inserted with the same transaction), so a preview can run it and roll
// back. Actions without it are planned with a summary only.
type DryRunner interface{ DryRunSafe() }

// MCPApplicable marks actions an MCP client may apply itself (apply_changes). Everything else —
// mail, rules, calendar events, unlocks, bank syncs — needs the person's approval in the app.
type MCPApplicable interface{ MCPApplicable() }

// mailKindPrefixes are action kinds that touch mail (§9.11): never applied over MCP, whatever the
// action claims.
var mailKindPrefixes = []string{"gmail.", "mail."}

func isMailKind(kind string) bool {
	for _, p := range mailKindPrefixes {
		if strings.HasPrefix(kind, p) {
			return true
		}
	}
	return false
}

// Applicable reports whether an MCP client may apply proposals of kind.
func (r *Registry) Applicable(kind string) bool {
	if isMailKind(kind) {
		return false
	}
	a, ok := r.actions[kind]
	if !ok {
		return false
	}
	_, ok = a.(MCPApplicable)
	return ok
}

// applicableKinds lists the kinds an MCP client may apply.
func (r *Registry) applicableKinds() []string {
	out := []string{}
	for k := range r.actions {
		if r.Applicable(k) {
			out = append(out, k)
		}
	}
	return out
}

// expirePlans withdraws the owner's open plans past their expiry (expires_at, every origin): rejected
// with error "expired". Plans made before expires_at was stored keep the old rule: MCP plans of
// applicable kinds older than PlanTTL.
func (p *Proposals) expirePlans(ctx context.Context, tx pgx.Tx) error {
	if err := p.expireOwn(ctx, tx); err != nil {
		return err
	}
	// Expiry is lazy, so the other member's shared plans that ran out are expired here too: the
	// spouse must not see, object to, second-approve or veto a plan that is gone (it would run).
	var me, hh uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id(), current_setting('app.household_id')::uuid`).Scan(&me, &hh); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT owner_id FROM action_shared
		WHERE status = 'proposed' AND expires_at < now() AND owner_id <> lh_user_id()`)
	if err != nil {
		return err
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(others) == 0 {
		return err
	}
	for _, o := range others {
		if err := asMember(ctx, tx, scope.Scope{UserID: o, HouseholdID: hh}); err != nil {
			return err
		}
		if err := p.expireOwn(ctx, tx); err != nil {
			return err
		}
	}
	return asMember(ctx, tx, scope.Scope{UserID: me, HouseholdID: hh})
}

// expireOwn expires the scope's own open plans past their expiry.
func (p *Proposals) expireOwn(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'rejected', decided_at = now(), error = 'expired'
		WHERE owner_id = lh_user_id() AND status = 'proposed' AND (expires_at < now()
		  OR (expires_at IS NULL AND origin = 'mcp' AND created_at < now() - make_interval(secs => $1) AND action_kind = ANY($2)))`,
		PlanTTL.Seconds(), p.registry.applicableKinds())
	return err
}

// withdraw rejects one still-proposed plan with a reason (expired, stale_plan, discarded).
func withdraw(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'rejected', decided_at = now(), error = $2
		WHERE id = $1 AND owner_id = lh_user_id() AND origin = 'mcp' AND status = 'proposed'`, id, reason)
	return tag.RowsAffected() == 1, err
}

// Planned is a recorded plan.
type Planned struct {
	Proposal
	ExpiresAt time.Time
}

const maxSummary = 2000

// Plan records a proposal with its dry-run preview (§9.67): the action's Execute runs with the new
// proposal's id inside a savepoint of the inserting transaction, the result is kept, and the
// savepoint is rolled back, so nothing but the proposal row persists. An Execute error refuses the
// plan (nothing is stored). Actions that are not DryRunSafe are stored without a preview (their
// diff is what the params set). The server builds the plan's typed diff from the stored preview and
// computes its class from the diff and the session (AGENT-FIRST §1.2).
func (p *Proposals) Plan(ctx context.Context, s scope.Scope, in NewProposal) (Planned, error) {
	action, ok := p.registry.Get(in.Kind)
	if !ok {
		return Planned{}, fmt.Errorf("%w: %s", ErrUnknownKind, in.Kind)
	}
	if err := p.validate(&in); err != nil {
		return Planned{}, err
	}
	var out Planned
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		var err error
		out.Proposal, err = p.planTx(ctx, tx, s, action, in)
		return err
	})
	if err != nil {
		return Planned{}, err
	}
	out.ExpiresAt = out.CreatedAt.Add(p.ttl(in.Origin, in.Kind))
	if out.Proposal.ExpiresAt != nil {
		out.ExpiresAt = *out.Proposal.ExpiresAt
	}
	return out, nil
}

// planTx records a validated plan in tx: the dry run (DryRunSafe actions), the diff, the class.
func (p *Proposals) planTx(ctx context.Context, tx pgx.Tx, s scope.Scope, action Action, in NewProposal) (Proposal, error) {
	id := uuid.New()
	var preview json.RawMessage
	var digest []byte
	if _, safe := action.(DryRunner); safe {
		res, err := dryRun(ctx, tx, action, Run{ProposalID: id, Scope: s, Params: in.Params})
		if err != nil {
			return Proposal{}, err
		}
		preview = res
		if digest, err = Digest(res); err != nil {
			return Proposal{}, err
		}
	}
	d, err := p.prepare(ctx, tx, in, id, preview, digest)
	if err != nil {
		return Proposal{}, err
	}
	return p.insert(ctx, tx, s, d)
}

// dryRun executes action in a savepoint of tx and always rolls it back.
func dryRun(ctx context.Context, tx pgx.Tx, action Action, run Run) (json.RawMessage, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sp.Rollback(ctx) }()
	run.Tx = sp
	res, err := action.Execute(ctx, run)
	if err != nil {
		return nil, err
	}
	if len(res) == 0 {
		res = json.RawMessage(`{}`)
	}
	return res, sp.Rollback(ctx)
}

// Digest is the SHA-256 of the canonical JSON (object keys sorted) of a result's "changes" field,
// or of the whole result when it has none. Results must be deterministic for one proposal id (no
// fresh ids or timestamps), so a plan and its apply agree unless the data changed in between.
func Digest(result json.RawMessage) ([]byte, error) {
	var v any
	if err := json.Unmarshal(result, &v); err != nil {
		return nil, fmt.Errorf("actions: result is not JSON: %w", err)
	}
	if m, ok := v.(map[string]any); ok {
		if c, ok := m["changes"]; ok {
			v = c
		}
	}
	b, err := json.Marshal(v) // encoding/json sorts map keys
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}

func checkOrigin(o Origin, ref string) error {
	switch o {
	case OriginChat, OriginRule, OriginAgent, OriginSchedule, OriginUser:
	case OriginMCP:
		if !strings.HasPrefix(ref, "mcp_token:") {
			return fmt.Errorf("%w: an MCP proposal needs its token", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: origin %q", ErrInvalid, o)
	}
	return nil
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// Apply outcomes.
const (
	ApplyExecuted       = "executed"
	ApplyAlreadyApplied = "already_applied"
	ApplyStale          = "stale_plan"
	ApplyRefused        = "refused"
	ApplyFailed         = "failed"
	// ApplyNeedsApproval: the plan's class (shared or many records, free text of an untrusted
	// session, mail on shared records) needs the person's approval in the app (a refusal reason).
	ApplyNeedsApproval = "needs_approval"
	// ApplyError: a transient problem (the call was cancelled, a deadlock or serialization
	// failure, the database unreachable); nothing changed and the plan is still open.
	ApplyError = "error"
)

// ApplyResult is one id's outcome of ApplyNow.
type ApplyResult struct {
	ID         uuid.UUID       `json:"id"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result,omitempty"`
	Preview    json.RawMessage `json:"preview,omitempty"` // the fresh preview of a stale plan
	ErrorClass string          `json:"error_class,omitempty"`
	// DecideURL is where the person approves a plan refused with needs_approval (or one only the
	// app approves) in the app: built by the server (AGENT-FIRST §3.5 URL elicitation).
	DecideURL string `json:"decide_url,omitempty"`
}

// ApplyForbidden: the autonomy policy forbids agents the plan's kind now (a refusal reason).
const ApplyForbidden = "forbidden_by_policy"

// errStale carries the fresh result of a plan whose data changed since it was made.
type errStale struct{ fresh json.RawMessage }

func (errStale) Error() string { return "actions: the plan is stale" }

// ApplyNow applies MCP plans synchronously, each in its own owner-scoped transaction (§9.67). A
// plan qualifies only if it is still proposed, was made by this token (ref), is younger than
// PlanTTL and its kind is MCP-applicable; the row is locked FOR UPDATE, so a double call applies it
// once (the second sees it executed). Execute is the same core the actions job runs. When the fresh
// result differs from the plan's preview the transaction rolls back and the fresh preview is
// returned and the stale plan is withdrawn (rejected, error stale_plan). A domain failure marks the
// plan failed with the redacted error class; a transient one (cancellation, 40001/40P01, the
// database) leaves the plan proposed and is reported per id as ApplyError, and the remaining ids
// are still tried (all of them reported), unless the call itself was cancelled.
func (p *Proposals) ApplyNow(ctx context.Context, s scope.Scope, ids []uuid.UUID, ref string) ([]ApplyResult, error) {
	if len(ids) == 0 || len(ids) > MaxApply {
		return nil, fmt.Errorf("%w: 1..%d proposal ids", ErrInvalid, MaxApply)
	}
	if !strings.HasPrefix(ref, "mcp_token:") {
		return nil, fmt.Errorf("%w: apply needs an MCP token", ErrInvalid)
	}
	out := make([]ApplyResult, 0, len(ids))
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		r, err := p.applyOne(ctx, s, id, ref)
		if err != nil {
			r = ApplyResult{ID: id, Status: ApplyError, ErrorClass: jobs.Redact(err).Error()}
		}
		out = append(out, r)
		if ctx.Err() != nil {
			break
		}
	}
	return out, nil
}

// transient reports whether an Execute error says nothing about the plan: the call was cancelled
// or timed out, or Postgres asks for a retry (serialization failure, deadlock).
func transient(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

func (p *Proposals) applyOne(ctx context.Context, s scope.Scope, id uuid.UUID, ref string) (ApplyResult, error) {
	res := ApplyResult{ID: id}
	// The kind names the history run's label; a stale read here only mislabels a run that the
	// locked checks below refuse anyway.
	head, err := p.Get(ctx, s, id)
	if errors.Is(err, ErrNotFound) {
		res.Status, res.ErrorClass = ApplyRefused, "not_found"
		return res, nil
	}
	if err != nil {
		return res, err
	}
	hctx := history.With(ctx, history.New(history.MCPClient, id, "mcp:"+head.Kind))
	var refusal string
	var execErr error
	err = p.db.InScope(hctx, s, func(tx pgx.Tx) error {
		pr, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions
			WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
		if errors.Is(err, ErrNotFound) {
			refusal = "not_found"
			return nil
		}
		if err != nil {
			return err
		}
		if refusal = p.applyRefusal(pr, ref); refusal != "" {
			switch refusal {
			case ApplyAlreadyApplied:
				res.Result = pr.Result
			case "expired":
				_, err := withdraw(ctx, tx, id, "expired")
				return err
			}
			return nil
		}
		// The class is assessed again with what the session read since and with the autonomy
		// policy as it is now: a plan that now needs the person's approval in the app is not applied
		// in the conversation, one the policy forbids not at all.
		var v policyVerdict
		if pr, v, err = p.reassessPolicy(ctx, tx, pr); err != nil {
			return err
		}
		if v.mode == ModeForbidden {
			refusal = ApplyForbidden
			return nil
		}
		if pr.Approval == ApprovalApp {
			refusal = ApplyNeedsApproval
			return nil
		}
		pr, err = scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'approved', decided_at = now(), decided_by = $2,
			consent = 'conversation', author_approved_at = now() WHERE id = $1 RETURNING `+columns, id, s.UserID))
		if err != nil {
			return err
		}
		if err := p.publish(ctx, tx, pr, KindDecided, "user"); err != nil {
			return err
		}
		result, err := p.registry.exec(ctx, tx, pr)
		if err != nil {
			execErr = err
			return err
		}
		if len(pr.PreviewDigest) > 0 {
			d, err := Digest(result)
			if err != nil {
				return err
			}
			if !bytes.Equal(d, pr.PreviewDigest) {
				return errStale{fresh: result}
			}
		}
		if err := p.markExecuted(ctx, tx, pr, result); err != nil {
			return err
		}
		res.Result = result
		return nil
	})
	var stale errStale
	switch {
	case errors.As(err, &stale):
		// The plan the person agreed to no longer describes the change: withdraw it, so it can
		// be neither applied nor approved in the app; the client plans again.
		res.Status, res.Preview = ApplyStale, stale.fresh
		werr := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := withdraw(ctx, tx, id, ApplyStale)
			return err
		})
		return res, werr
	case execErr != nil && transient(execErr):
		return res, execErr
	case execErr != nil:
		class := jobs.Redact(execErr).Error()
		res.Status, res.ErrorClass = ApplyFailed, class
		ferr := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'failed', error = $2
				WHERE id = $1 AND owner_id = lh_user_id() AND status = 'proposed'`, id, class)
			return err
		})
		return res, ferr
	case err != nil:
		return res, err
	case refusal == ApplyAlreadyApplied:
		res.Status = ApplyAlreadyApplied
	case refusal != "":
		res.Status, res.ErrorClass = ApplyRefused, refusal
		switch refusal {
		case ApplyNeedsApproval, "approve_in_app", "mail_never_applicable":
			res.DecideURL = p.DecideURL(id)
		}
	default:
		res.Status = ApplyExecuted
	}
	return res, nil
}

// applyRefusal says why pr cannot be applied by the token ref ("" when it can).
func (p *Proposals) applyRefusal(pr Proposal, ref string) string {
	switch {
	case pr.Origin != OriginMCP || pr.OriginRef != ref:
		// Chat, rule and agent proposals, and another token's plans, are approved in the app.
		return "not_this_tokens_plan"
	case pr.Status == StatusExecuted:
		return ApplyAlreadyApplied
	case pr.Status != StatusProposed:
		return "status_" + string(pr.Status)
	case isMailKind(pr.Kind):
		return "mail_never_applicable"
	case !p.registry.Applicable(pr.Kind):
		return "approve_in_app"
	case pr.ExpiresAt != nil && time.Now().After(*pr.ExpiresAt):
		return "expired"
	case pr.ExpiresAt == nil && time.Since(pr.CreatedAt) > PlanTTL:
		return "expired"
	case pr.Approval == ApprovalApp:
		return ApplyNeedsApproval
	}
	return ""
}

// RevertNow reverts an executed MCP change of the person (made with any of their tokens)
// synchronously, through the one revert path (revertLocked: the action's Revert, the report).
func (p *Proposals) RevertNow(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error) {
	head, err := p.Get(ctx, s, id)
	if err != nil {
		return Proposal{}, err
	}
	hctx := history.With(ctx, history.New(history.MCPClient, newRun(), "mcp:revert:"+head.Kind))
	var out Proposal
	err = p.db.InScope(hctx, s, func(tx pgx.Tx) error {
		pr, err := lockOwn(ctx, tx, id)
		if err != nil {
			return err
		}
		if pr.Origin != OriginMCP {
			return fmt.Errorf("%w: only changes made over MCP are reverted here; revert others in the app", ErrConflict)
		}
		if pr.Status != StatusExecuted {
			return ErrConflict
		}
		// Only kinds an MCP client may apply are reverted over MCP: a calendar event proposed over
		// MCP and approved in the app is reverted there too (its revert calls Google).
		if isMailKind(pr.Kind) || !p.registry.Applicable(pr.Kind) {
			return fmt.Errorf("%w: revert_in_app: this kind of change is reverted in the app", ErrConflict)
		}
		out, _, err = p.revertLocked(ctx, tx, pr, s, s.UserID)
		return err
	})
	return out, err
}

func newRun() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}
	return id
}

// OriginFilter narrows ListByOrigin.
type OriginFilter struct {
	Origin Origin
	Status Status    // "" = any
	Since  time.Time // zero = any
	Limit  int       // default 50, max 200
}

// ListByOrigin returns the caller's own proposals of one origin, newest first (the MCP change log).
func (p *Proposals) ListByOrigin(ctx context.Context, s scope.Scope, f OriginFilter) ([]Proposal, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var since *time.Time
	if !f.Since.IsZero() {
		since = &f.Since
	}
	var out []Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM proposed_actions
			WHERE owner_id = lh_user_id() AND origin = $1 AND ($2 = '' OR status = $2)
			  AND ($3::timestamptz IS NULL OR created_at >= $3)
			ORDER BY created_at DESC, id LIMIT $4`, string(f.Origin), string(f.Status), since, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) { return scan(r) })
		return err
	})
	return out, err
}

// Discard outcomes.
const (
	DiscardDone     = "discarded"
	DiscardNotFound = "not_found"
)

// DiscardResult is one id's outcome of DiscardNow.
type DiscardResult struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
}

// DiscardNow withdraws plans this token made that are still proposed (the person declined them):
// rejected with error "discarded", so they leave the app's approval inbox too. Anything else (another
// token's, the app's, applied or decided already) is not_found.
func (p *Proposals) DiscardNow(ctx context.Context, s scope.Scope, ids []uuid.UUID, ref string) ([]DiscardResult, error) {
	if len(ids) == 0 || len(ids) > MaxApply {
		return nil, fmt.Errorf("%w: 1..%d proposal ids", ErrInvalid, MaxApply)
	}
	if !strings.HasPrefix(ref, "mcp_token:") {
		return nil, fmt.Errorf("%w: discard needs an MCP token", ErrInvalid)
	}
	out := make([]DiscardResult, 0, len(ids))
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		seen := map[uuid.UUID]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			tag, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'rejected', decided_at = now(), error = 'discarded'
				WHERE id = $1 AND owner_id = lh_user_id() AND origin = 'mcp' AND origin_ref = $2 AND status = 'proposed'`, id, ref)
			if err != nil {
				return err
			}
			st := DiscardDone
			if tag.RowsAffected() == 0 {
				st = DiscardNotFound
			}
			out = append(out, DiscardResult{ID: id, Status: st})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
