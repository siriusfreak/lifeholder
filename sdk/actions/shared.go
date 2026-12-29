package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Plans on shared records (AGENT-FIRST §2.3, ag-agent-mcp-shared-approval, ag-agent-mcp-revert-shared):
// the author approves; the spouse sees the plan's shared rows (action_shared), may object before the
// decision, may revert the change afterwards, and for C3 gives the second approval (or vetoes): with
// more members, the approvals and vetoes the household's approval quorum asks of the other adults
// (quorum.go, ADR 0008 §2). The other members never see the agent's summary, the params, the
// author's private rows or the session, and a mail-tainted plan not at all until its author approved
// it (the table's RLS).
//
// The spouse's request runs in the spouse's scope; what must change the author's proposal row (only
// its author may) switches the transaction to the author's scope for that part (asMember), so the
// reaction and its effect commit together. An action's Revert of a spouse's revert runs in the
// spouse's scope: it can only touch records the spouse sees.

// Reactions of the spouse (action_reactions.kind).
const (
	ReactionObjection = "objection"
	ReactionApproval  = "approval"
	ReactionVeto      = "veto"
	ReactionRevert    = "revert"
)

// sharedView is an action_shared row: what the spouse sees of a plan.
type sharedView struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	HouseholdID      uuid.UUID
	Kind             string
	Origin           Origin
	Surface          string
	Risk             Risk
	NeedsSecond      bool
	MailTaint        bool
	OnlyShared       bool
	Diff             []DiffRow
	Status           Status
	Error            string
	DecidedBy        *uuid.UUID
	Consent          Consent
	AuthorApprovedAt *time.Time
	CreatedAt        time.Time
	DecidedAt        *time.Time
	ExecutedAt       *time.Time
	RevertedAt       *time.Time
	RevertedBy       *uuid.UUID
	ExpiresAt        *time.Time
	RevertReport     *RevertReport
	// The plan's approval quorum (Proposal.Approvers and the counts).
	Approvers       []uuid.UUID
	ApprovalsNeeded int
	VetoesNeeded    int
}

const sharedColumns = `id, owner_id, household_id, action_kind, origin, surface, COALESCE(risk_class, ''), approvals_needed > 0, mail_taint,
	only_shared, diff, status, COALESCE(error, ''), decided_by, COALESCE(consent, ''), author_approved_at, created_at, decided_at,
	executed_at, reverted_at, reverted_by, expires_at, revert_report, approvers, approvals_needed, vetoes_needed`

func scanShared(row pgx.Row) (sharedView, error) {
	var v sharedView
	var origin, risk, status, consent string
	var diff, report []byte
	var needed, vetoes int16
	err := row.Scan(&v.ID, &v.OwnerID, &v.HouseholdID, &v.Kind, &origin, &v.Surface, &risk, &v.NeedsSecond, &v.MailTaint,
		&v.OnlyShared, &diff, &status, &v.Error, &v.DecidedBy, &consent, &v.AuthorApprovedAt, &v.CreatedAt, &v.DecidedAt,
		&v.ExecutedAt, &v.RevertedAt, &v.RevertedBy, &v.ExpiresAt, &report, &v.Approvers, &needed, &vetoes)
	if errors.Is(err, pgx.ErrNoRows) {
		return sharedView{}, ErrNotFound
	}
	if err != nil {
		return sharedView{}, err
	}
	v.Origin, v.Risk, v.Status, v.Consent = Origin(origin), Risk(risk), Status(status), Consent(consent)
	v.ApprovalsNeeded, v.VetoesNeeded = int(needed), int(vetoes)
	if v.Approvers == nil {
		v.Approvers = []uuid.UUID{}
	}
	if err := json.Unmarshal(diff, &v.Diff); err != nil {
		return sharedView{}, err
	}
	if len(report) > 0 {
		var r RevertReport
		if err := json.Unmarshal(report, &r); err != nil {
			return sharedView{}, err
		}
		r = r.normalized()
		v.RevertReport = &r
	}
	return v, nil
}

// insertShared stores the spouse's view of a new plan on shared records: its shared rows only.
func insertShared(ctx context.Context, tx pgx.Tx, pr Proposal, onlyShared bool, surface string) error {
	rows := []DiffRow{}
	for _, r := range pr.Diff {
		if !r.Shared {
			continue
		}
		if r.SpouseLabel != "" {
			r.Label, r.Name, r.Date, r.Amount, r.Currency = r.SpouseLabel, "", "", "", ""
		}
		r.SpouseLabel = ""
		rows = append(rows, r)
	}
	diff, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	approvers := pr.Approvers
	if approvers == nil {
		approvers = []uuid.UUID{}
	}
	_, err = tx.Exec(ctx, `INSERT INTO action_shared (id, owner_id, household_id, action_kind, origin, surface, risk_class,
		mail_taint, only_shared, diff, status, expires_at, created_at, approvers, approvals_needed, vetoes_needed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		pr.ID, pr.OwnerID, pr.HouseholdID, pr.Kind, string(pr.Origin), surface, string(pr.Risk),
		pr.Provenance.MailTaint, onlyShared, diff, string(pr.Status), pr.ExpiresAt, pr.CreatedAt, approvers,
		pr.ApprovalsNeeded, pr.VetoesNeeded)
	return err
}

// sharedReport is the part of a revert report the spouse may see: skipped records of the shared
// rows only (counts stay, they reveal nothing beyond the shared diff).
func sharedReport(rep RevertReport, rows []DiffRow) RevertReport {
	shared := map[string]bool{}
	for _, r := range rows {
		if r.Shared && r.Ref() != "" {
			shared[r.Ref()] = true
		}
	}
	out := RevertReport{Reverted: rep.Reverted, NotUndone: rep.NotUndone, Skipped: []Skipped{}}
	for _, sk := range rep.Skipped {
		if shared[sk.Ref] {
			out.Skipped = append(out.Skipped, sk)
		}
	}
	return out.normalized()
}

// getShared reads the shared view of id visible to the caller. It is not locked (a row lock needs
// the UPDATE policy, which only the author passes): what changes the plan locks the proposal row
// in the author's scope and checks its state again.
func getShared(ctx context.Context, tx pgx.Tx, id uuid.UUID) (sharedView, error) {
	return scanShared(tx.QueryRow(ctx, `SELECT `+sharedColumns+` FROM action_shared WHERE id = $1`, id))
}

// asMember switches tx to another member's RLS scope (the change-history actor and run stay).
func asMember(ctx context.Context, tx pgx.Tx, s scope.Scope) error {
	if err := s.Validate(); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SELECT set_config('app.user_id', $1, true), set_config('app.household_id', $2, true)`,
		s.UserID.String(), s.HouseholdID.String())
	return err
}

func react(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID, kind, note string) error {
	_, err := tx.Exec(ctx, `INSERT INTO action_reactions (proposal_id, owner_id, household_id, kind, note)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (proposal_id, owner_id, kind) DO UPDATE SET note = EXCLUDED.note`,
		id, s.UserID, s.HouseholdID, kind, note)
	return err
}

// spouseView is the shared plan id as the caller (not its author) sees it.
func spouseView(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID) (sharedView, error) {
	sh, err := getShared(ctx, tx, id)
	if err != nil {
		return sharedView{}, err
	}
	if sh.OwnerID == s.UserID {
		return sharedView{}, fmt.Errorf("%w: the author decides their own plan", ErrForbidden)
	}
	return sh, nil
}

// Object records the spouse's objection to a shared plan still waiting for its author's decision;
// the author sees it on the card (and it keeps the plan out of batch approval).
func (p *Proposals) Object(ctx context.Context, s scope.Scope, id uuid.UUID, note string) error {
	note, err := cleanNote(note)
	if err != nil {
		return err
	}
	return p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		sh, err := spouseView(ctx, tx, s, id)
		if err != nil {
			return err
		}
		if sh.Status != StatusProposed {
			return ErrConflict
		}
		if err := react(ctx, tx, s, id, ReactionObjection, note); err != nil {
			return err
		}
		return p.publishReaction(ctx, tx, s, sh, ReactionObjection)
	})
}

// SecondApprove is another member's approval of a plan the approval quorum governs (C3 on shared
// records), as one of the approvers fixed when the plan was made. Once the approvals reach the
// quorum and the author approved too, the plan is approved and its execution enqueued (in the
// author's scope); whoever comes last finishes it.
func (p *Proposals) SecondApprove(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	return p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := lockDecision(ctx, tx, id); err != nil {
			return err
		}
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		sh, err := spouseView(ctx, tx, s, id)
		if err != nil {
			return err
		}
		q, err := quorumOfShared(ctx, tx, sh)
		if err != nil {
			return err
		}
		if q.needed == 0 {
			return fmt.Errorf("%w: only its author approves this plan", ErrForbidden)
		}
		if !q.approver(s.UserID) {
			return fmt.Errorf("%w: not one of the members this plan asks (fixed when it was made)", ErrForbidden)
		}
		if sh.Status != StatusProposed {
			return ErrConflict
		}
		vetoed, err := reactedWith(ctx, tx, id, s.UserID, ReactionVeto)
		if err != nil {
			return err
		}
		if vetoed {
			return fmt.Errorf("%w: a member who vetoed a plan does not approve it", ErrConflict)
		}
		if err := react(ctx, tx, s, id, ReactionApproval, ""); err != nil {
			return err
		}
		if err := p.publishReaction(ctx, tx, s, sh, ReactionApproval); err != nil {
			return err
		}
		if sh.AuthorApprovedAt == nil {
			return nil // the author's approval will finish it
		}
		rs, err := reactionsOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if !q.met(q.count(rs)) {
			return nil // more approvals to come
		}
		author := scope.Scope{UserID: sh.OwnerID, HouseholdID: sh.HouseholdID}
		if err := asMember(ctx, tx, author); err != nil {
			return err
		}
		pr, err := lockOwn(ctx, tx, id)
		if err != nil {
			return err
		}
		if pr.Status != StatusProposed {
			return ErrConflict
		}
		if _, err := p.finishApproval(ctx, tx, pr, sh.OwnerID); err != nil {
			return err
		}
		return asMember(ctx, tx, s)
	})
}

// Veto is an approver's rejection of a plan the approval quorum governs, while it is open: once the
// vetoes reach the veto rule fixed with the plan (any one of them by default), or leave too few
// approvers for the quorum, the plan is rejected (error rejected_by_other) with the last veto's note
// for the author and the agent. Under the veto rule none nobody vetoes (an objection still works).
func (p *Proposals) Veto(ctx context.Context, s scope.Scope, id uuid.UUID, note string) error {
	note, err := cleanNote(note)
	if err != nil {
		return err
	}
	return p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := lockDecision(ctx, tx, id); err != nil {
			return err
		}
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		sh, err := spouseView(ctx, tx, s, id)
		if err != nil {
			return err
		}
		q, err := quorumOfShared(ctx, tx, sh)
		if err != nil {
			return err
		}
		if q.vetoes == 0 || !q.approver(s.UserID) {
			return fmt.Errorf("%w: object instead; only its author rejects this plan", ErrForbidden)
		}
		if sh.Status != StatusProposed {
			return ErrConflict
		}
		if err := react(ctx, tx, s, id, ReactionVeto, note); err != nil {
			return err
		}
		if err := p.publishReaction(ctx, tx, s, sh, ReactionVeto); err != nil {
			return err
		}
		rs, err := reactionsOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if !q.stopped(q.count(rs)) {
			return nil // a minority's veto: the plan waits for the others
		}
		if err := asMember(ctx, tx, scope.Scope{UserID: sh.OwnerID, HouseholdID: sh.HouseholdID}); err != nil {
			return err
		}
		out, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'rejected', decided_at = now(), decided_by = $2,
			consent = 'app', error = 'rejected_by_other', decision_note = NULLIF($3, '')
			WHERE id = $1 AND status = 'proposed' RETURNING `+columns, id, s.UserID, note))
		if errors.Is(err, ErrNotFound) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err := p.publish(ctx, tx, out, KindDecided, "user"); err != nil {
			return err
		}
		return asMember(ctx, tx, s)
	})
}

// reactedWith reports whether member reacted to plan id with kind.
func reactedWith(ctx context.Context, tx pgx.Tx, id, member uuid.UUID, kind string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_reactions WHERE proposal_id = $1 AND owner_id = $2 AND kind = $3)`,
		id, member, kind).Scan(&ok)
	return ok, err
}

// revertLocked is the one revert path (AGENT-FIRST §1.3): pr is locked FOR UPDATE in tx, which is in
// its author's scope. The action's Revert runs in runScope (the author's; the spouse's for a
// spouse's revert of shared records), leaves records changed since alone and reports them; the plan
// becomes reverted with the report and who reverted it, and actions.reverted is published.
func (p *Proposals) revertLocked(ctx context.Context, tx pgx.Tx, pr Proposal, runScope scope.Scope, by uuid.UUID) (Proposal, RevertReport, error) {
	action, ok := p.registry.Get(pr.Kind)
	if !ok {
		return Proposal{}, RevertReport{}, fmt.Errorf("%w: %s", ErrUnknownKind, pr.Kind)
	}
	author := scope.Scope{UserID: pr.OwnerID, HouseholdID: pr.HouseholdID}
	other := runScope.UserID != author.UserID
	if other {
		if err := asMember(ctx, tx, runScope); err != nil {
			return Proposal{}, RevertReport{}, err
		}
	}
	sink := &reportSink{}
	run := runOf(pr, tx)
	run.Scope, run.report = runScope, sink
	if other {
		run.author = author
	}
	if err := action.Revert(ctx, run, pr.Result); err != nil {
		return Proposal{}, RevertReport{}, err
	}
	var notUndone []string
	if n, ok := action.(NotUndoer); ok {
		notUndone = n.NotUndone()
	}
	rep := sink.report(pr.Diff, notUndone)
	if other {
		if err := asMember(ctx, tx, author); err != nil {
			return Proposal{}, RevertReport{}, err
		}
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return Proposal{}, RevertReport{}, err
	}
	out, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'reverted', reverted_at = now(), reverted_by = $2,
		revert_report = $3 WHERE id = $1 RETURNING `+columns, pr.ID, by, raw))
	if err != nil {
		return Proposal{}, RevertReport{}, err
	}
	if out.Shared {
		sraw, err := json.Marshal(sharedReport(rep, pr.Diff))
		if err != nil {
			return Proposal{}, RevertReport{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE action_shared SET revert_report = $2 WHERE id = $1`, pr.ID, sraw); err != nil {
			return Proposal{}, RevertReport{}, err
		}
	}
	if err := p.publish(ctx, tx, out, KindReverted, "user"); err != nil {
		return Proposal{}, RevertReport{}, err
	}
	if other {
		if err := asMember(ctx, tx, runScope); err != nil {
			return Proposal{}, RevertReport{}, err
		}
	}
	return out, rep, nil
}

// Revert reverts an executed plan now, for any origin: the author's own, or (ag-agent-mcp-revert-shared)
// the spouse's revert of a change that touched shared records only. The report says what was set
// back, left alone and cannot be undone; the spouse's report covers the shared rows only.
func (p *Proposals) Revert(ctx context.Context, s scope.Scope, id uuid.UUID) (RevertReport, error) {
	hctx := history.With(ctx, history.New(history.User, newRun(), "actions:revert"))
	var rep RevertReport
	err := p.db.InScope(hctx, s, func(tx pgx.Tx) error {
		pr, err := lockOwn(ctx, tx, id)
		if err == nil {
			if pr.Status != StatusExecuted {
				return ErrConflict
			}
			_, rep, err = p.revertLocked(ctx, tx, pr, s, s.UserID)
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		sh, err := spouseView(ctx, tx, s, id)
		if err != nil {
			return err
		}
		if sh.Status != StatusExecuted {
			return ErrConflict
		}
		if !sh.OnlyShared {
			return fmt.Errorf("%w: the change also touched the author's own records; ask them to revert it", ErrForbidden)
		}
		if err := react(ctx, tx, s, id, ReactionRevert, ""); err != nil {
			return err
		}
		if err := asMember(ctx, tx, scope.Scope{UserID: sh.OwnerID, HouseholdID: sh.HouseholdID}); err != nil {
			return err
		}
		pr, err = lockOwn(ctx, tx, id)
		if err != nil {
			return err
		}
		if pr.Status != StatusExecuted {
			return ErrConflict
		}
		_, full, err := p.revertLocked(ctx, tx, pr, s, s.UserID)
		if err != nil {
			return err
		}
		rep = sharedReport(full, pr.Diff)
		return asMember(ctx, tx, s)
	})
	return rep, err
}

// SessionRevert is one plan's outcome of RevertSession.
type SessionRevert struct {
	ID     uuid.UUID
	Report RevertReport
	Error  string // the redacted class of a plan that could not be reverted
}

// RevertSession reverts every applied plan of one of the caller's sessions, the last applied
// first, each in its own transaction, and sums the reports ("revert the whole session").
func (p *Proposals) RevertSession(ctx context.Context, s scope.Scope, sessionID uuid.UUID) (RevertReport, []SessionRevert, error) {
	var ids []uuid.UUID
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT owner_id FROM agent_sessions WHERE id = $1`, sessionID).Scan(&owner); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM proposed_actions WHERE session_id = $1 AND owner_id = lh_user_id()
			AND status = 'executed' ORDER BY executed_at DESC, id`, sessionID)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		return RevertReport{}, nil, err
	}
	total := RevertReport{}.normalized()
	out := make([]SessionRevert, 0, len(ids))
	for _, id := range ids {
		rep, err := p.Revert(ctx, s, id)
		r := SessionRevert{ID: id, Report: rep.normalized()}
		if err != nil {
			if ctx.Err() != nil {
				return total, out, ctx.Err()
			}
			r.Error = safeErr(err).Error()
		} else {
			total.add(rep)
		}
		out = append(out, r)
	}
	return total.normalized(), out, nil
}
