package actions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The «Решения» queue (AGENT-FIRST §5а, fe-proposals_inbox): one list of what waits for the
// caller's decision and what was decided, built from the caller's own proposals (everything) and
// the spouse's plans on shared records (their shared view only). Every item says what the caller
// may do with it, so the UI never decides permissions itself.

// Whose narrows the queue by author.
type Whose string

const (
	WhoseAll    Whose = ""
	WhoseMine   Whose = "mine"
	WhoseSpouse Whose = "spouse"
)

// QueueFilter narrows ListDecisions.
type QueueFilter struct {
	Statuses  []Status // empty: open (proposed)
	Risks     []Risk
	Origins   []Origin
	Kinds     []string
	SessionID uuid.UUID
	Whose     Whose
	// Decided lists decided ones (newest first) instead of the open ones (expiring first) when
	// Statuses is empty.
	Decided bool
	Limit   int // default 50, max 200
	Offset  int
}

// Reaction is one spouse reaction as the caller sees it.
type Reaction struct {
	Kind string
	Note string
	Mine bool
	By   uuid.UUID // the member who reacted
	At   time.Time
}

// Abilities are what the caller may do with a decision now.
type Abilities struct {
	Approve, Reject, Edit, Object, SecondApprove, Veto, Revert bool
}

// Decision is one queue item from the caller's side. For the spouse it holds only the shared view:
// no summary, params, cites, session or private rows, and a mail-tainted plan's provenance is
// "private source" only.
type Decision struct {
	ID       uuid.UUID
	Kind     string
	Status   Status
	Origin   Origin
	Surface  string
	Mine     bool
	AuthorID uuid.UUID
	Summary  string
	Params   json.RawMessage
	// ParamsSchema is the kind's params schema, for the edit form's typed fields (own open plans).
	ParamsSchema json.RawMessage
	Diff         []DiffRow
	DiffRecords  int
	Risk         Risk
	Reasons      []string
	Approval     Approval
	NeedsSecond  bool
	Shared       bool
	OnlyShared   bool
	Provenance   Provenance
	// PrivateSource: the plan rests on the author's mail; the spouse sees only that.
	PrivateSource    bool
	Cites            []string
	SessionID        *uuid.UUID
	ClientLabel      string
	DecidedBy        *uuid.UUID
	Consent          Consent
	DecisionNote     string
	Error            string
	AuthorApprovedAt *time.Time
	SpouseApproved   bool // ApprovalsGiven > 0 (filled for one release, ADR 0008 §7)
	CreatedAt        time.Time
	DecidedAt        *time.Time
	ExecutedAt       *time.Time
	RevertedAt       *time.Time
	RevertedBy       *uuid.UUID
	ExpiresAt        *time.Time
	RevertReport     *RevertReport
	Reactions        []Reaction
	Can              Abilities
	// BatchBlock says why the plan is not part of a batch approval ("" when it can be).
	BatchBlock string
	// The approval quorum (ADR 0008 §2): the approvals of other members the plan needs, those
	// given (by members it asks who did not veto it) and by whom.
	ApprovalsNeeded int
	ApprovalsGiven  int
	ApprovedBy      []uuid.UUID
	// qc are the stored quorum columns, resolved by decisions().
	qc quorumCols
}

// quorumCols are a plan's stored quorum columns (storedQuorum reads them).
type quorumCols struct {
	approvers      []uuid.UUID
	needed, vetoes int
}

// GroupKey selects how ListDecisions groups the page's items.
type GroupKey string

const (
	GroupNone    GroupKey = ""
	GroupSession GroupKey = "session"
	GroupKind    GroupKey = "kind"
	GroupRisk    GroupKey = "risk"
)

// Group is one group of the filtered queue (over all matches, not just the page).
type Group struct {
	Key       string // session id, action kind or class; "" = no session / the spouse's
	Count     int
	ByRisk    map[Risk]int
	Batchable int
	Surface   string // session groups: the session's surface
	Label     string // session groups: the client label
	Mine      bool
}

// Queue is a page of decisions.
type Queue struct {
	Items   []Decision
	Total   int
	ByRisk  map[Risk]int
	Groups  []Group
	HasMore bool
}

const maxQueueScan = 1000

// ListDecisions lists the queue for s. The caller's expired plans are withdrawn first.
func (p *Proposals) ListDecisions(ctx context.Context, s scope.Scope, f QueueFilter, group GroupKey) (Queue, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	statuses := f.Statuses
	if len(statuses) == 0 {
		if f.Decided {
			statuses = []Status{StatusApproved, StatusRejected, StatusExecuted, StatusReverted, StatusFailed, StatusSuperseded}
		} else {
			statuses = []Status{StatusProposed}
		}
	}
	for _, st := range statuses {
		if st == "" || !validStatus(st) {
			return Queue{}, fmt.Errorf("%w: status %q", ErrInvalid, st)
		}
	}
	var all []Decision
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		var err error
		all, err = p.decisions(ctx, tx, s, f, statuses, uuid.Nil)
		return err
	})
	if err != nil {
		return Queue{}, err
	}
	open := !f.Decided && len(f.Statuses) == 0
	slices.SortStableFunc(all, func(a, b Decision) int {
		if open {
			return cmp.Or(cmpTime(a.ExpiresAt, b.ExpiresAt), b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.ID.String(), b.ID.String()))
		}
		return cmp.Or(lastChange(b).Compare(lastChange(a)), strings.Compare(a.ID.String(), b.ID.String()))
	})
	q := Queue{Total: len(all), ByRisk: map[Risk]int{}, Groups: groups(all, group)}
	for _, d := range all {
		q.ByRisk[d.Risk]++
	}
	if f.Offset < len(all) {
		end := min(len(all), f.Offset+limit)
		q.Items = all[f.Offset:end]
		q.HasMore = end < len(all)
	}
	if q.Items == nil {
		q.Items = []Decision{}
	}
	return q, nil
}

// GetDecision is one decision visible to s.
func (p *Proposals) GetDecision(ctx context.Context, s scope.Scope, id uuid.UUID) (Decision, error) {
	var out []Decision
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = p.decisions(ctx, tx, s, QueueFilter{}, nil, id)
		return err
	})
	if err != nil {
		return Decision{}, err
	}
	if len(out) == 0 {
		return Decision{}, ErrNotFound
	}
	return out[0], nil
}

func cmpTime(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return a.Compare(*b)
}

func lastChange(d Decision) time.Time {
	t := d.CreatedAt
	for _, x := range []*time.Time{d.DecidedAt, d.ExecutedAt, d.RevertedAt} {
		if x != nil && x.After(t) {
			t = *x
		}
	}
	return t
}

// decisions reads the matching decisions in tx: the caller's proposals and the spouse's shared
// plans (only = one id, statuses ignored).
func (p *Proposals) decisions(ctx context.Context, tx pgx.Tx, s scope.Scope, f QueueFilter, statuses []Status, only uuid.UUID) ([]Decision, error) {
	st := make([]string, len(statuses))
	for i, x := range statuses {
		st[i] = string(x)
	}
	risks := make([]string, len(f.Risks))
	for i, x := range f.Risks {
		risks[i] = string(x)
	}
	origins := make([]string, len(f.Origins))
	for i, x := range f.Origins {
		origins[i] = string(x)
	}
	kinds := append([]string{}, f.Kinds...)
	var sid *uuid.UUID
	if f.SessionID != uuid.Nil {
		sid = &f.SessionID
	}
	var oid *uuid.UUID
	if only != uuid.Nil {
		oid = &only
	}
	var out []Decision
	if f.Whose != WhoseSpouse {
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM proposed_actions
			WHERE owner_id = lh_user_id()
			  AND ($1::uuid IS NOT NULL AND id = $1 OR $1::uuid IS NULL AND status = ANY($2))
			  AND (COALESCE(cardinality($3::text[]), 0) = 0 OR risk_class = ANY($3))
			  AND (COALESCE(cardinality($4::text[]), 0) = 0 OR origin = ANY($4))
			  AND (COALESCE(cardinality($5::text[]), 0) = 0 OR action_kind = ANY($5))
			  AND ($6::uuid IS NULL OR session_id = $6)
			ORDER BY created_at DESC, id LIMIT $7`, oid, st, risks, origins, kinds, sid, maxQueueScan)
		if err != nil {
			return nil, err
		}
		own, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) { return scan(r) })
		if err != nil {
			return nil, err
		}
		labels, err := sessionLabels(ctx, tx, own)
		if err != nil {
			return nil, err
		}
		for _, pr := range own {
			d := p.ownDecision(pr)
			if info, ok := labels[*sessionKey(pr)]; ok {
				d.ClientLabel, d.Surface = info.label, info.surface
			}
			out = append(out, d)
		}
	}
	if f.Whose != WhoseMine && sid == nil {
		rows, err := tx.Query(ctx, `SELECT `+sharedColumns+` FROM action_shared
			WHERE owner_id <> lh_user_id()
			  AND ($1::uuid IS NOT NULL AND id = $1 OR $1::uuid IS NULL AND status = ANY($2))
			  AND (COALESCE(cardinality($3::text[]), 0) = 0 OR risk_class = ANY($3))
			  AND (COALESCE(cardinality($4::text[]), 0) = 0 OR origin = ANY($4))
			  AND (COALESCE(cardinality($5::text[]), 0) = 0 OR action_kind = ANY($5))
			ORDER BY created_at DESC, id LIMIT $6`, oid, st, risks, origins, kinds, maxQueueScan)
		if err != nil {
			return nil, err
		}
		theirs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sharedView, error) { return scanShared(r) })
		if err != nil {
			return nil, err
		}
		for _, sh := range theirs {
			out = append(out, spouseDecision(sh))
		}
	}
	if err := attachReactions(ctx, tx, s, out); err != nil {
		return nil, err
	}
	for i := range out {
		d := &out[i]
		q := storedQuorum(d.qc.needed, d.qc.vetoes, d.qc.approvers)
		finishAbilities(d, s.UserID, q)
		if p.registry.fixed(d.Kind) {
			d.Can.Revert, d.Can.Edit = false, false
		}
	}
	return out, nil
}

type sessionInfo struct{ label, surface string }

// sessionKey is pr's session id, or uuid.Nil (never a session).
func sessionKey(pr Proposal) *uuid.UUID {
	if pr.SessionID == nil {
		return &uuid.Nil
	}
	return pr.SessionID
}

// sessionLabels are the client labels and surfaces of the proposals' sessions (the caller's own).
func sessionLabels(ctx context.Context, tx pgx.Tx, prs []Proposal) (map[uuid.UUID]sessionInfo, error) {
	ids := []uuid.UUID{}
	for _, pr := range prs {
		if pr.SessionID != nil && !slices.Contains(ids, *pr.SessionID) {
			ids = append(ids, *pr.SessionID)
		}
	}
	out := map[uuid.UUID]sessionInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, client_label, surface FROM agent_sessions WHERE id = ANY($1) AND owner_id = lh_user_id()`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var info sessionInfo
		if err := rows.Scan(&id, &info.label, &info.surface); err != nil {
			return nil, err
		}
		out[id] = info
	}
	return out, rows.Err()
}

func (p *Proposals) ownDecision(pr Proposal) Decision {
	var schema json.RawMessage
	if a, ok := p.registry.Get(pr.Kind); ok && pr.Status == StatusProposed {
		schema = a.ParamsSchema()
	}
	d := Decision{ID: pr.ID, Kind: pr.Kind, Status: pr.Status, Origin: pr.Origin, Surface: surfaceOf(pr.Origin), Mine: true,
		ParamsSchema: schema,
		AuthorID:     pr.OwnerID, Summary: pr.Summary, Params: pr.Params, Diff: pr.Diff, DiffRecords: recordCount(pr.Diff),
		Risk: pr.Risk, Reasons: pr.RiskReasons, Approval: pr.Approval, NeedsSecond: pr.NeedsSecond, Shared: pr.Shared,
		Provenance: pr.Provenance, Cites: pr.Cites, SessionID: pr.SessionID, DecidedBy: pr.DecidedBy, Consent: pr.Consent,
		DecisionNote: pr.DecisionNote, Error: pr.Error, AuthorApprovedAt: pr.AuthorApprovedAt, CreatedAt: pr.CreatedAt,
		DecidedAt: pr.DecidedAt, ExecutedAt: pr.ExecutedAt, RevertedAt: pr.RevertedAt, RevertedBy: pr.RevertedBy,
		ExpiresAt: pr.ExpiresAt, RevertReport: pr.RevertReport,
		qc: quorumCols{approvers: pr.Approvers, needed: pr.ApprovalsNeeded, vetoes: pr.VetoesNeeded}}
	if d.Diff == nil {
		d.Diff = []DiffRow{}
	}
	if !d.Risk.Valid() {
		// Made before classes were stored: the kind's base class.
		d.Risk = p.registry.BaseRisk(pr.Kind)
	}
	d.OnlyShared = d.Shared
	for _, r := range d.Diff {
		if !r.Shared {
			d.OnlyShared = false
		}
	}
	open := pr.Status == StatusProposed
	d.Can = Abilities{
		Approve: open && pr.AuthorApprovedAt == nil,
		Reject:  open,
		Edit:    open && !isMailKind(pr.Kind),
		Revert:  pr.Status == StatusExecuted,
	}
	if !d.Can.Approve {
		d.BatchBlock = "not_open"
	} else if d.BatchBlock = batchable(d.Risk, d.Reasons); d.BatchBlock == "" && len(pr.Diff) == 0 {
		d.BatchBlock = ReasonNoDiff
	}
	return d
}

func spouseDecision(sh sharedView) Decision {
	d := Decision{ID: sh.ID, Kind: sh.Kind, Status: sh.Status, Origin: sh.Origin, Surface: sh.Surface, AuthorID: sh.OwnerID,
		Diff: sh.Diff, DiffRecords: recordCount(sh.Diff), Risk: sh.Risk, Reasons: []string{}, Approval: ApprovalApp,
		NeedsSecond: sh.NeedsSecond, Shared: true, OnlyShared: sh.OnlyShared, PrivateSource: sh.MailTaint, Cites: []string{},
		Provenance: Provenance{Sources: []string{}}, DecidedBy: sh.DecidedBy, Consent: sh.Consent, Error: sh.Error,
		AuthorApprovedAt: sh.AuthorApprovedAt, CreatedAt: sh.CreatedAt, DecidedAt: sh.DecidedAt, ExecutedAt: sh.ExecutedAt,
		RevertedAt: sh.RevertedAt, RevertedBy: sh.RevertedBy, ExpiresAt: sh.ExpiresAt, RevertReport: sh.RevertReport,
		BatchBlock: "not_yours",
		qc:         quorumCols{approvers: sh.Approvers, needed: sh.ApprovalsNeeded, vetoes: sh.VetoesNeeded}}
	if d.Diff == nil {
		d.Diff = []DiffRow{}
	}
	open := sh.Status == StatusProposed
	// SecondApprove and Veto follow the plan's quorum and the caller (finishAbilities).
	d.Can = Abilities{
		Object: open,
		Revert: sh.Status == StatusExecuted && sh.OnlyShared,
	}
	return d
}

func attachReactions(ctx context.Context, tx pgx.Tx, s scope.Scope, ds []Decision) error {
	ids := []uuid.UUID{}
	for _, d := range ds {
		if d.Shared {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT proposal_id, owner_id, kind, note, created_at FROM action_reactions
		WHERE proposal_id = ANY($1) ORDER BY created_at, id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := map[uuid.UUID][]Reaction{}
	for rows.Next() {
		var id, owner uuid.UUID
		var r Reaction
		if err := rows.Scan(&id, &owner, &r.Kind, &r.Note, &r.At); err != nil {
			return err
		}
		r.Mine, r.By = owner == s.UserID, owner
		byID[id] = append(byID[id], r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range ds {
		ds[i].Reactions = byID[ds[i].ID]
	}
	return nil
}

// finishAbilities fills what the reactions and the plan's quorum q say for the caller me: the
// approvals counted, and for another member's plan whether me may still approve or veto it.
func finishAbilities(d *Decision, me uuid.UUID, q quorum) {
	if d.Reactions == nil {
		d.Reactions = []Reaction{}
	}
	var counted []reactionRow
	for _, r := range d.Reactions {
		switch r.Kind {
		case ReactionApproval, ReactionVeto:
			counted = append(counted, reactionRow{by: r.By, kind: r.Kind})
		case ReactionObjection:
			if d.Mine && d.BatchBlock == "" {
				d.BatchBlock = "objected"
			}
		}
	}
	t := q.count(counted)
	d.NeedsSecond = q.needed > 0
	d.ApprovalsNeeded, d.ApprovalsGiven = q.needed, len(t.approvedBy)
	d.ApprovedBy = append([]uuid.UUID{}, t.approvedBy...)
	d.SpouseApproved = d.ApprovalsGiven > 0
	if !d.Mine {
		open := d.Status == StatusProposed
		approved, vetoed := slices.Contains(t.approvedBy, me), slices.Contains(t.vetoedBy, me)
		d.Can.SecondApprove = open && q.needed > 0 && q.approver(me) && !approved && !vetoed
		d.Can.Veto = open && q.vetoes > 0 && q.approver(me) && !vetoed
	}
	if d.Mine && d.NeedsSecond && d.AuthorApprovedAt != nil && d.Status == StatusProposed {
		d.BatchBlock = "awaiting_second"
	}
}

func groups(all []Decision, by GroupKey) []Group {
	if by == GroupNone {
		return []Group{}
	}
	index := map[string]int{}
	var out []Group
	for _, d := range all {
		key := ""
		g := Group{ByRisk: map[Risk]int{}}
		switch by {
		case GroupSession:
			if d.Mine && d.SessionID != nil {
				key = d.SessionID.String()
			} else if !d.Mine {
				key = "spouse"
			}
			g.Surface, g.Label, g.Mine = d.Surface, d.ClientLabel, d.Mine
		case GroupKind:
			key = d.Kind
		case GroupRisk:
			key = string(d.Risk)
		}
		i, ok := index[key]
		if !ok {
			g.Key = key
			out = append(out, g)
			i = len(out) - 1
			index[key] = i
		}
		out[i].Count++
		out[i].ByRisk[d.Risk]++
		if d.BatchBlock == "" {
			out[i].Batchable++
		}
	}
	return out
}

// MaxBatch bounds one batch approval.
const MaxBatch = 50

// BatchResult is one id's outcome of BatchApprove.
type BatchResult struct {
	ID     uuid.UUID
	Status Status
	Error  string // why it was not approved: a batch block, conflict, not_found
}

// BatchApprove approves several of the caller's plans, each in its own transaction. Only plans the
// queue marks batchable qualify (C1 and C2; never free text of an untrusted session, mail on shared
// records, a second approval or an objection); every other id is reported, not approved.
func (p *Proposals) BatchApprove(ctx context.Context, s scope.Scope, ids []uuid.UUID) ([]BatchResult, error) {
	if len(ids) == 0 || len(ids) > MaxBatch {
		return nil, fmt.Errorf("%w: 1..%d plans", ErrInvalid, MaxBatch)
	}
	out := make([]BatchResult, 0, len(ids))
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		r := BatchResult{ID: id}
		err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
			ds, err := p.decisions(ctx, tx, s, QueueFilter{Whose: WhoseMine}, nil, id)
			if err != nil {
				return err
			}
			if len(ds) == 0 {
				r.Error = "not_found"
				return nil
			}
			if b := ds[0].BatchBlock; b != "" {
				r.Status, r.Error = ds[0].Status, b
				return nil
			}
			pr, err := p.approveTx(ctx, tx, s, id)
			if err != nil {
				return err
			}
			r.Status = pr.Status
			// The class was assessed again on approval: a plan raised past the batch limit is not
			// approved with the others.
			if b := batchable(pr.Risk, pr.RiskReasons); b != "" {
				return errBatchRaised{reason: b}
			}
			return nil
		})
		var raised errBatchRaised
		switch {
		case errors.As(err, &raised):
			r.Status, r.Error = StatusProposed, raised.reason
		case errors.Is(err, ErrConflict):
			r.Error = "conflict"
		case errors.Is(err, ErrNotFound):
			r.Error = "not_found"
		case err != nil:
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			r.Error = safeErr(err).Error()
		}
		out = append(out, r)
	}
	return out, nil
}

type errBatchRaised struct{ reason string }

func (e errBatchRaised) Error() string { return "actions: raised past the batch limit: " + e.reason }

// EditParams replaces the caller's open plan with their own edit of it (AGENT-FIRST §5а
// «Изменить»): a new plan of the same kind with the person's params, origin user, previewed and
// classed again (it keeps the original's session, so what that session read still counts), and
// the original superseded (error "edited"), in one transaction. The new plan waits for approval.
func (p *Proposals) EditParams(ctx context.Context, s scope.Scope, id uuid.UUID, params json.RawMessage) (Proposal, error) {
	var out Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		old, err := lockOwn(ctx, tx, id)
		if err != nil {
			return err
		}
		if old.Status != StatusProposed || old.AuthorApprovedAt != nil {
			return ErrConflict
		}
		if isMailKind(old.Kind) {
			return fmt.Errorf("%w: mail changes are not edited", ErrInvalid)
		}
		if p.registry.fixed(old.Kind) {
			return fmt.Errorf("%w: this change is not edited; propose another one", ErrInvalid)
		}
		action, ok := p.registry.Get(old.Kind)
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnknownKind, old.Kind)
		}
		in := NewProposal{Kind: old.Kind, Params: params, Origin: OriginUser, Visibility: old.Visibility, Cites: old.Cites,
			PlanGroup: old.PlanGroup}
		if old.SessionID != nil {
			in.SessionID = *old.SessionID
		}
		if err := p.validate(&in); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'superseded', decided_at = now(), decided_by = $2,
			consent = 'app', error = 'edited' WHERE id = $1`, id, s.UserID); err != nil {
			return err
		}
		in.PlanGroup = "" // superseding by group would hit the original again
		out, err = p.planTx(ctx, tx, s, action, in)
		if err != nil {
			return err
		}
		// What the original's session read stays with the edit.
		prov := out.Provenance.merge(old.Provenance)
		if prov.MailTaint != out.Provenance.MailTaint || prov.ReadUntrusted != out.Provenance.ReadUntrusted {
			raw, err := json.Marshal(prov)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE proposed_actions SET provenance = $2 WHERE id = $1`, out.ID, raw); err != nil {
				return err
			}
			out.Provenance = prov
			if out, err = p.reassess(ctx, tx, out); err != nil {
				return err
			}
		}
		if old.PlanGroup != "" {
			if _, err := tx.Exec(ctx, `UPDATE proposed_actions SET plan_group = $2 WHERE id = $1`, out.ID, old.PlanGroup); err != nil {
				return err
			}
			out.PlanGroup = old.PlanGroup
		}
		return nil
	})
	return out, err
}

// Counts are the open decisions of the caller: the badge and the queue's class filter.
type Counts struct {
	Total  int
	ByRisk map[Risk]int
	Spouse int // the spouse's shared plans waiting for the caller (second approvals)
}

// CountOpen counts what waits for the caller's decision: their own open plans (not yet approved
// by them) and the spouse's plans waiting for the caller's second approval.
func (p *Proposals) CountOpen(ctx context.Context, s scope.Scope) (Counts, error) {
	c := Counts{ByRisk: map[Risk]int{}}
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		all, err := p.decisions(ctx, tx, s, QueueFilter{}, []Status{StatusProposed}, uuid.Nil)
		if err != nil {
			return err
		}
		for _, d := range all {
			switch {
			case d.Mine && d.Can.Approve:
				c.Total++
				c.ByRisk[d.Risk]++
			case !d.Mine && d.Can.SecondApprove:
				c.Total++
				c.Spouse++
				c.ByRisk[d.Risk]++
			}
		}
		return nil
	})
	return c, err
}
