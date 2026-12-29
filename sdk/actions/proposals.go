package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ScopedDB is the part of db.DB the service needs.
type ScopedDB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter is satisfied by *river.Client[pgx.Tx].
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// RefResolver labels the records of a diff and tells which ones the household sees (refs.Registry).
type RefResolver interface {
	Kinds() []string
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Proposals is the use-case service over proposed_actions. All methods run in the caller's scope,
// so RLS limits every read and the UPDATE policy limits decisions to the owner (the author). The
// spouse's part (objection, second approval, veto, revert of shared records) is in shared.go.
type Proposals struct {
	db       ScopedDB
	registry *Registry
	jobs     Inserter
	pub      events.Publisher
	refs     RefResolver
	// decideBase is the app's public origin, the base of a plan's decide URL.
	decideBase string
}

// NewProposals builds the service.
func NewProposals(db ScopedDB, registry *Registry, jobs Inserter) *Proposals {
	return &Proposals{db: db, registry: registry, jobs: jobs}
}

// UsePublisher makes the service publish actions.* events (the queue's live updates).
func (p *Proposals) UsePublisher(pub events.Publisher) { p.pub = pub }

// UseRefs makes diffs carry labels and the records' visibility (shared rows raise the class).
func (p *Proposals) UseRefs(r RefResolver) { p.refs = r }

// UseDecideBase sets the app's public origin (PUBLIC_ORIGIN) that decide URLs start with.
func (p *Proposals) UseDecideBase(origin string) { p.decideBase = strings.TrimRight(origin, "/") }

// DecideURL is the page where the person decides plan id in the app (/decide/<id>, AGENT-FIRST
// §3.5): built by the server from its own origin and the id, never from anything an agent sent.
func (p *Proposals) DecideURL(id uuid.UUID) string { return p.decideBase + "/decide/" + id.String() }

// Registry is the action registry the service runs.
func (p *Proposals) Registry() *Registry { return p.registry }

// NewProposal is the input to Propose and Plan.
type NewProposal struct {
	Kind       string
	Params     json.RawMessage // JSON object
	Origin     Origin
	OriginRef  string
	Summary    string           // the agent's explanation, kept with the proposal (not the diff)
	Visibility scope.Visibility // default private
	// SessionID is the agent session that asks (agenttools.Caller.Session); its server-computed
	// marks become the plan's provenance.
	SessionID uuid.UUID
	// PlanGroup is a scenario key: a newer open plan of the same group supersedes the older one.
	PlanGroup string
	// Cites are instruction_id@version or rule ids the plan is based on; a rule id is stored and
	// read with its namespace ("de:R010", canonicalCites).
	Cites []string
	// Marks are what the caller itself read to make the plan when no agent session did (a
	// deterministic job over the owner's mail): merged into the session's provenance, so such a
	// plan is mail-tainted like one an agent made after reading the same mail.
	Marks Provenance
}

// QueueTTL is how long a plan of chat, rules, schedules and the app waits for a decision, and an
// MCP proposal of a kind only the app approves (ag-agent-mcp-expiry).
const QueueTTL = 7 * 24 * time.Hour

// MaxScheduleOpen bounds the open plans one run of a schedule leaves (ag-agent-mcp-expiry).
const MaxScheduleOpen = 50

const columns = `id, owner_id, household_id, visibility, action_kind, params, origin, COALESCE(origin_ref, ''),
	COALESCE(summary, ''), preview, preview_digest,
	status, result, COALESCE(error, ''), created_at, updated_at, decided_at, executed_at, reverted_at,
	session_id, COALESCE(plan_group, ''), diff, COALESCE(risk_class, ''), risk_reasons, COALESCE(approval, ''),
	approvals_needed > 0, shared, provenance, cites, decided_by, COALESCE(consent, ''), COALESCE(decision_note, ''),
	author_approved_at, expires_at, revert_report, reverted_by, approvers, approvals_needed, vetoes_needed`

func scan(row pgx.Row) (Proposal, error) {
	var p Proposal
	var vis, origin, status, risk, approval, consent string
	var diff, prov, report []byte
	var needed, vetoes int16
	err := row.Scan(&p.ID, &p.OwnerID, &p.HouseholdID, &vis, &p.Kind, &p.Params, &origin, &p.OriginRef,
		&p.Summary, &p.Preview, &p.PreviewDigest, &status, &p.Result, &p.Error, &p.CreatedAt, &p.UpdatedAt, &p.DecidedAt,
		&p.ExecutedAt, &p.RevertedAt, &p.SessionID, &p.PlanGroup, &diff, &risk, &p.RiskReasons, &approval,
		&p.NeedsSecond, &p.Shared, &prov, &p.Cites, &p.DecidedBy, &consent, &p.DecisionNote, &p.AuthorApprovedAt,
		&p.ExpiresAt, &report, &p.RevertedBy, &p.Approvers, &needed, &vetoes)
	if errors.Is(err, pgx.ErrNoRows) {
		return Proposal{}, ErrNotFound
	}
	if err != nil {
		return Proposal{}, quorumGuardErr(err)
	}
	p.Visibility, p.Origin, p.Status = scope.Visibility(vis), Origin(origin), Status(status)
	p.Risk, p.Approval, p.Consent = Risk(risk), Approval(approval), Consent(consent)
	p.ApprovalsNeeded, p.VetoesNeeded = int(needed), int(vetoes)
	if p.Approvers == nil {
		p.Approvers = []uuid.UUID{}
	}
	if len(diff) > 0 {
		if err := json.Unmarshal(diff, &p.Diff); err != nil {
			return Proposal{}, fmt.Errorf("actions: stored diff: %w", err)
		}
	}
	if len(prov) > 0 {
		if err := json.Unmarshal(prov, &p.Provenance); err != nil {
			return Proposal{}, fmt.Errorf("actions: stored provenance: %w", err)
		}
	}
	if len(report) > 0 {
		var r RevertReport
		if err := json.Unmarshal(report, &r); err != nil {
			return Proposal{}, fmt.Errorf("actions: stored revert report: %w", err)
		}
		r = r.normalized()
		p.RevertReport = &r
	}
	if p.RiskReasons == nil {
		p.RiskReasons = []string{}
	}
	p.Cites = canonicalCites(p.Cites)
	if p.Provenance.Sources == nil {
		p.Provenance.Sources = []string{}
	}
	return p, nil
}

// draft is a proposal ready to insert: what the server computed about it.
type draft struct {
	id         uuid.UUID
	in         NewProposal
	params     json.RawMessage
	summary    string
	preview    json.RawMessage
	digest     []byte
	rows       []DiffRow
	prov       Provenance
	assessment Assessment
	quorum     quorum
	ttl        time.Duration
}

// prepare validates in and computes the plan's diff, provenance, class and expiry in tx.
func (p *Proposals) prepare(ctx context.Context, tx pgx.Tx, in NewProposal, id uuid.UUID, preview json.RawMessage, digest []byte) (draft, error) {
	d := draft{id: id, in: in, params: in.Params, summary: truncate(in.Summary, maxSummary), preview: preview, digest: digest}
	rows, readable := p.registry.diff(in.Kind, in.Params, preview)
	if readable && len(rows) == 0 && len(preview) > 0 {
		if a, ok := p.registry.Get(in.Kind); ok {
			if _, refuse := a.(EmptyRefuser); refuse {
				return draft{}, fmt.Errorf("%w: nothing to change: every record already is as planned", ErrInvalid)
			}
		}
	}
	if err := p.resolveRows(ctx, tx, rows); err != nil {
		return draft{}, err
	}
	var sid *uuid.UUID
	if in.SessionID != uuid.Nil {
		sid = &in.SessionID
	}
	prov, err := sessionProvenance(ctx, tx, sid)
	if err != nil {
		return draft{}, err
	}
	if in.Marks.MailTaint || in.Marks.ReadUntrusted || len(in.Marks.Sources) > 0 {
		prov = prov.merge(in.Marks)
		if prov.MailTaint && !slices.Contains(prov.Sources, "mail") {
			prov.Sources = append(prov.Sources, "mail")
		}
		prov.ReadUntrusted = prov.ReadUntrusted || prov.MailTaint
	}
	d.rows, d.prov = rows, prov
	d.assessment = assess(p.registry.BaseRisk(in.Kind), p.registry.Applicable(in.Kind), rows, prov)
	if !readable {
		// The server cannot show what the plan does: nobody applies it unseen, nobody batches it.
		d.assessment.Approval = ApprovalApp
		d.assessment.Reasons = append(d.assessment.Reasons, ReasonNoDiff)
	}
	// The autonomy policy (ARCH-V2 §4.6): forbidden records nothing, human_in_app sends the plan
	// to the app whatever its class would allow.
	v, err := p.policyFor(ctx, tx, policyPlan{kind: in.Kind, class: d.assessment.Class, origin: in.Origin,
		originRef: in.OriginRef, rows: rows, others: touchesOthers(d.assessment, rows)})
	if err != nil {
		return draft{}, err
	}
	if v.mode == ModeForbidden {
		return draft{}, policyForbidden(ctx, tx)
	}
	d.assessment = d.assessment.applyPolicy(v)
	if d.assessment, d.quorum, err = applyQuorum(ctx, tx, d.assessment); err != nil {
		return draft{}, err
	}
	d.ttl = p.ttl(in.Origin, in.Kind)
	return d, nil
}

// applyQuorum takes the approval quorum of a plan it governs (C3 on shared records) in tx, the
// author's scope: which other adults approve it, how many approvals complete it and how many
// vetoes stop it (ADR 0008 §2). NeedsSecond and the reason follow: a one-member household (or the
// policy none) asks nobody, so the author's approval completes the plan.
func applyQuorum(ctx context.Context, tx pgx.Tx, a Assessment) (Assessment, quorum, error) {
	if !a.Quorum {
		return a, quorum{}, nil
	}
	q, err := newQuorum(ctx, tx)
	if err != nil {
		return a, quorum{}, err
	}
	a.NeedsSecond = q.needed > 0
	if a.NeedsSecond && !slices.Contains(a.Reasons, ReasonSecond) {
		a.Reasons = append(a.Reasons, ReasonSecond)
	}
	return a, q, nil
}

// ttl is how long a new plan of origin and kind waits for a decision.
func (p *Proposals) ttl(origin Origin, kind string) time.Duration {
	if origin == OriginMCP && p.registry.Applicable(kind) {
		return PlanTTL
	}
	return QueueTTL
}

// resolveRows labels rows by their records in the caller's scope and marks the rows of records the
// household sees as shared. A record of a kind no resolver knows is read from the table its
// DiffSpec names; a kind declared private needs no lookup. Whatever is still unknown (no resolver,
// table or id, or a record the caller cannot see) is marked unverified: the plan fails closed
// (AGENT-FIRST §1.2), it is never treated as private. Without refs (unit tests of other modules)
// rows keep what the preview said.
func (p *Proposals) resolveRows(ctx context.Context, tx pgx.Tx, rows []DiffRow) error {
	if p.refs == nil || len(rows) == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, k := range p.refs.Kinds() {
		known[k] = true
	}
	entities := p.registry.entities()
	var keys []refs.Key
	byTable := map[string][]uuid.UUID{}
	for _, r := range rows {
		if r.ID == "" {
			continue
		}
		id, err := uuid.Parse(r.ID)
		if err != nil {
			continue
		}
		switch {
		case known[r.Entity]:
			keys = append(keys, refs.Key{Kind: r.Entity, ID: id})
		case entities[r.Entity].Table != "":
			byTable[r.Entity] = append(byTable[r.Entity], id)
		}
	}
	resolved := map[string]bool{}
	if len(keys) > 0 {
		out, err := p.refs.Resolve(ctx, tx, keys)
		if err != nil {
			return err
		}
		byKey := map[string]refs.Ref{}
		for _, r := range out {
			byKey[r.Key().String()] = r
		}
		for i := range rows {
			r, ok := byKey[rows[i].Ref()]
			if !ok {
				continue
			}
			resolved[rows[i].Ref()] = true
			if rows[i].Label == "" {
				rows[i].Label = r.Title
			}
			rows[i].Name, rows[i].Date, rows[i].Amount, rows[i].Currency = r.Name, r.Date, r.Amount, r.Currency
			if r.Visibility == scope.Household {
				rows[i].Shared = true
			}
		}
	}
	for entity, ids := range byTable {
		q, err := tx.Query(ctx, `SELECT id, visibility FROM `+entities[entity].Table+` WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		vis := map[string]string{}
		for q.Next() {
			var id uuid.UUID
			var v string
			if err := q.Scan(&id, &v); err != nil {
				q.Close()
				return err
			}
			vis[entity+":"+id.String()] = v
		}
		q.Close()
		if err := q.Err(); err != nil {
			return err
		}
		for i := range rows {
			v, ok := vis[rows[i].Ref()]
			if !ok {
				continue
			}
			resolved[rows[i].Ref()] = true
			if v == string(scope.Household) {
				rows[i].Shared = true
			}
		}
	}
	for i := range rows {
		if rows[i].Shared || resolved[rows[i].Ref()] || entities[rows[i].Entity].Private {
			continue
		}
		rows[i].Unverified = true
	}
	return nil
}

// insert stores d and, for a plan on shared records, its spouse view; it publishes
// actions.proposed.
func (p *Proposals) insert(ctx context.Context, tx pgx.Tx, s scope.Scope, d draft) (Proposal, error) {
	in := d.in
	var ref, group *string
	if in.OriginRef != "" {
		ref = &in.OriginRef
	}
	if in.PlanGroup != "" {
		g := truncate(in.PlanGroup, 120)
		group = &g
	}
	var sid *uuid.UUID
	if in.SessionID != uuid.Nil {
		sid = &in.SessionID
	}
	if group != nil {
		// A newer plan of the same scenario replaces the older open ones, but not one its author
		// approved already or the spouse gave the second approval to (it waits for the other one):
		// that decision is not dropped behind their backs. Open tabs refetch on actions.decided.
		rows, err := tx.Query(ctx, `UPDATE proposed_actions pa SET status = 'superseded', decided_at = now(), error = 'superseded'
			WHERE owner_id = lh_user_id() AND status = 'proposed' AND plan_group = $1 AND author_approved_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM action_reactions r WHERE r.proposal_id = pa.id AND r.kind = 'approval')
			RETURNING `+columns, *group)
		if err != nil {
			return Proposal{}, err
		}
		var old []Proposal
		for rows.Next() {
			pr, err := scan(rows)
			if err != nil {
				rows.Close()
				return Proposal{}, err
			}
			old = append(old, pr)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return Proposal{}, err
		}
		for _, pr := range old {
			if err := p.publish(ctx, tx, pr, KindDecided, "system"); err != nil {
				return Proposal{}, err
			}
		}
	}
	if in.Origin == OriginSchedule {
		// The cap holds for one run (its session): the open plans of the schedule's earlier runs
		// do not count, since the run replaces them when it ends well (SupersedeSchedule);
		// counting them made a full queue refuse every plan of the next run, so the queue
		// alternated between full and empty.
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM proposed_actions
			WHERE owner_id = lh_user_id() AND origin = 'schedule' AND status = 'proposed' AND COALESCE(origin_ref, '') = $1
			  AND ($2::uuid IS NULL OR session_id = $2)`,
			in.OriginRef, sid).Scan(&open); err != nil {
			return Proposal{}, err
		}
		if open >= MaxScheduleOpen {
			return Proposal{}, fmt.Errorf("%w: at most %d open plans per schedule", ErrTooMany, MaxScheduleOpen)
		}
	}
	diff, err := json.Marshal(d.rows)
	if err != nil {
		return Proposal{}, err
	}
	prov, err := json.Marshal(d.prov)
	if err != nil {
		return Proposal{}, err
	}
	a, q := d.assessment, d.quorum
	cites := canonicalCites(in.Cites)
	approvers := q.approvers
	if approvers == nil {
		approvers = []uuid.UUID{}
	}
	out, err := scan(tx.QueryRow(ctx, `INSERT INTO proposed_actions
		(id, owner_id, household_id, visibility, action_kind, params, origin, origin_ref, summary, preview, preview_digest,
		 session_id, plan_group, diff, risk_class, risk_reasons, approval, shared, provenance, cites, expires_at,
		 approvers, approvals_needed, vetoes_needed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
		        now() + make_interval(secs => $21), $22, $23, $24)
		RETURNING `+columns,
		d.id, s.UserID, s.HouseholdID, string(in.Visibility), in.Kind, d.params, string(in.Origin), ref, d.summary, d.preview, d.digest,
		sid, group, diff, string(a.Class), a.Reasons, string(a.Approval), a.Shared, prov, cites, d.ttl.Seconds(),
		approvers, q.needed, q.vetoes))
	if err != nil {
		return Proposal{}, err
	}
	if a.Shared {
		if err := insertShared(ctx, tx, out, a.OnlyShared, surfaceOf(out.Origin)); err != nil {
			return Proposal{}, err
		}
	}
	return out, p.publish(ctx, tx, out, KindProposed, "system")
}

// surfaceOf is the session surface an origin stands for on the spouse's template line.
func surfaceOf(o Origin) string {
	switch o {
	case OriginMCP:
		return SurfaceMCP
	case OriginChat, OriginAgent:
		return SurfaceChat
	case OriginSchedule:
		return SurfaceSchedule
	case OriginRule:
		return SurfaceRule
	}
	return ""
}

func (p *Proposals) validate(in *NewProposal) error {
	if _, ok := p.registry.Get(in.Kind); !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKind, in.Kind)
	}
	if err := checkOrigin(in.Origin, in.OriginRef); err != nil {
		return err
	}
	if in.Visibility == "" {
		in.Visibility = scope.Private
	}
	if !in.Visibility.Valid() {
		return fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if len(in.Params) == 0 {
		in.Params = json.RawMessage(`{}`)
	}
	return p.registry.ValidateParams(in.Kind, in.Params)
}

// Propose records a proposal of an action that cannot be previewed: its diff is what the params
// set. Nothing runs until the owner approves it.
func (p *Proposals) Propose(ctx context.Context, s scope.Scope, in NewProposal) (Proposal, error) {
	if err := p.validate(&in); err != nil {
		return Proposal{}, err
	}
	var out Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		d, err := p.prepare(ctx, tx, in, uuid.New(), nil, nil)
		if err != nil {
			return err
		}
		out, err = p.insert(ctx, tx, s, d)
		return err
	})
	return out, err
}

// Approve approves the caller's own proposal in the app (consent app). Use ApproveNote for a note.
func (p *Proposals) Approve(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error) {
	var out Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = p.approveTx(ctx, tx, s, id)
		return err
	})
	return out, err
}

// approveTx is the author's approval in the app: the class is assessed again with what the session
// read since (only ever raised); a plan whose quorum asks other members' approvals waits for them
// (author_approved_at), anything else is approved and its execution enqueued in the same
// transaction, so an approval without a job (or a job without an approval) cannot exist.
func (p *Proposals) approveTx(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID) (Proposal, error) {
	if err := lockDecision(ctx, tx, id); err != nil {
		return Proposal{}, err
	}
	if err := p.expirePlans(ctx, tx); err != nil {
		return Proposal{}, err
	}
	pr, err := lockOwn(ctx, tx, id)
	if err != nil {
		return Proposal{}, err
	}
	if pr.Status != StatusProposed || pr.AuthorApprovedAt != nil {
		return Proposal{}, ErrConflict
	}
	if pr, err = p.reassess(ctx, tx, pr); err != nil {
		return Proposal{}, err
	}
	q, err := quorumOfProposal(ctx, tx, pr)
	if err != nil {
		return Proposal{}, err
	}
	if q.needed > 0 {
		pr, err = scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET author_approved_at = now(), decided_by = $2, consent = 'app'
			WHERE id = $1 RETURNING `+columns, id, s.UserID))
		if err != nil {
			return Proposal{}, err
		}
		rs, err := reactionsOf(ctx, tx, id)
		if err != nil {
			return Proposal{}, err
		}
		if !q.met(q.count(rs)) {
			return pr, p.publish(ctx, tx, pr, KindDecided, "user")
		}
	}
	return p.finishApproval(ctx, tx, pr, s.UserID)
}

// finishApproval moves an approved plan to approved and enqueues its execution in the author's
// scope (tx is in it).
func (p *Proposals) finishApproval(ctx context.Context, tx pgx.Tx, pr Proposal, by uuid.UUID) (Proposal, error) {
	out, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'approved', decided_at = now(),
		decided_by = COALESCE(decided_by, $2), consent = COALESCE(consent, 'app'), author_approved_at = COALESCE(author_approved_at, now())
		WHERE id = $1 AND status = 'proposed' RETURNING `+columns, pr.ID, by))
	if errors.Is(err, ErrNotFound) {
		return Proposal{}, ErrConflict
	}
	if err != nil {
		return Proposal{}, err
	}
	author := scope.Scope{UserID: pr.OwnerID, HouseholdID: pr.HouseholdID}
	if _, err := p.jobs.InsertTx(ctx, tx, ExecuteArgs{ScopedArgs: jobs.Scoped(author), ProposalID: pr.ID}, nil); err != nil {
		return Proposal{}, err
	}
	return out, p.publish(ctx, tx, out, KindDecided, "user")
}

// reassess raises pr's class and approval with what its session read since the plan was made and
// with the autonomy policy as it is now.
func (p *Proposals) reassess(ctx context.Context, tx pgx.Tx, pr Proposal) (Proposal, error) {
	pr, _, err := p.reassessPolicy(ctx, tx, pr)
	return pr, err
}

// reassessPolicy is reassess that also returns the plan's policy verdict now.
func (p *Proposals) reassessPolicy(ctx context.Context, tx pgx.Tx, pr Proposal) (Proposal, policyVerdict, error) {
	if pr.Diff == nil {
		class := pr.Risk
		if !class.Valid() {
			class = p.registry.BaseRisk(pr.Kind)
		}
		v, err := p.policyFor(ctx, tx, policyPlan{kind: pr.Kind, class: class, origin: pr.Origin, originRef: pr.OriginRef,
			others: pr.Shared})
		return pr, v, err
	}
	prov, err := sessionProvenance(ctx, tx, pr.SessionID)
	if err != nil {
		// The session is gone from the caller's view (another member's): keep what was stored.
		prov = Provenance{}
	}
	prov = pr.Provenance.merge(prov)
	a := assess(p.registry.BaseRisk(pr.Kind), p.registry.Applicable(pr.Kind), pr.Diff, prov).
		raise(pr.Risk, pr.Approval, pr.RiskReasons, pr.NeedsSecond)
	v, err := p.policyFor(ctx, tx, policyPlan{kind: pr.Kind, class: a.Class, origin: pr.Origin, originRef: pr.OriginRef,
		rows: pr.Diff, others: touchesOthers(a, pr.Diff)})
	if err != nil {
		return Proposal{}, v, err
	}
	a = a.applyPolicy(v)
	// The quorum is the one taken when the plan was made; a plan that becomes C3 on shared records
	// only now (its kind's class was raised since) takes it now.
	q := quorum{approvers: pr.Approvers, needed: pr.ApprovalsNeeded, vetoes: pr.VetoesNeeded}
	if a.Quorum && !(pr.Risk == RiskC3 && pr.Shared) && !pr.NeedsSecond {
		if a, q, err = applyQuorum(ctx, tx, a); err != nil {
			return Proposal{}, v, err
		}
	}
	if a.Class == pr.Risk && a.Approval == pr.Approval && a.NeedsSecond == pr.NeedsSecond &&
		len(a.Reasons) == len(pr.RiskReasons) && prov.MailTaint == pr.Provenance.MailTaint &&
		prov.ReadUntrusted == pr.Provenance.ReadUntrusted && q.needed == pr.ApprovalsNeeded && q.vetoes == pr.VetoesNeeded &&
		slices.Equal(q.approvers, pr.Approvers) {
		return pr, v, nil
	}
	raw, err := json.Marshal(prov)
	if err != nil {
		return Proposal{}, v, err
	}
	approvers := q.approvers
	if approvers == nil {
		approvers = []uuid.UUID{}
	}
	out, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET risk_class = $2, approval = $3, risk_reasons = $4,
		provenance = $5, approvers = $6, approvals_needed = $7, vetoes_needed = $8
		WHERE id = $1 RETURNING `+columns,
		pr.ID, string(a.Class), string(a.Approval), a.Reasons, raw, approvers, q.needed, q.vetoes))
	return out, v, err
}

// Reject marks the caller's own proposal rejected.
func (p *Proposals) Reject(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error) {
	return p.RejectNote(ctx, s, id, "")
}

// MaxNote bounds a decision note (the person's reason; it goes to the agent).
const MaxNote = 500

// RejectNote rejects the caller's own proposal with the person's reason, which the agent reads.
func (p *Proposals) RejectNote(ctx context.Context, s scope.Scope, id uuid.UUID, note string) (Proposal, error) {
	note, err := cleanNote(note)
	if err != nil {
		return Proposal{}, err
	}
	var out Proposal
	err = p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		pr, err := lockOwn(ctx, tx, id)
		if err != nil {
			return err
		}
		if pr.Status != StatusProposed {
			return ErrConflict
		}
		out, err = scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'rejected', decided_at = now(), decided_by = $2,
			consent = 'app', decision_note = NULLIF($3, '') WHERE id = $1 RETURNING `+columns, id, s.UserID, note))
		if err != nil {
			return err
		}
		return p.publish(ctx, tx, out, KindDecided, "user")
	})
	return out, err
}

// cleanNote checks a person's note: at most MaxNote characters and no links (it is shown to the
// spouse and read by the agent; AGENT-FIRST §2.2).
func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > MaxNote {
		return "", fmt.Errorf("%w: a note has at most %d characters", ErrInvalid, MaxNote)
	}
	low := strings.ToLower(note)
	for _, l := range []string{"http://", "https://", "www.", "mailto:"} {
		if strings.Contains(low, l) {
			return "", fmt.Errorf("%w: a note has no links", ErrInvalid)
		}
	}
	return note, nil
}

// RequestRevert enqueues the revert of the caller's own executed proposal (the REST API's 202).
// The job reverts through the same path as everything else (revertLocked).
func (p *Proposals) RequestRevert(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	return p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		pr, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions WHERE id = $1 AND owner_id = $2`, id, s.UserID))
		if err != nil {
			return err
		}
		if pr.Status != StatusExecuted {
			return ErrConflict
		}
		_, err = p.jobs.InsertTx(ctx, tx, RevertArgs{ScopedArgs: jobs.Scoped(s), ProposalID: id}, nil)
		return err
	})
}

// lockOwn reads the caller's own proposal FOR UPDATE: ErrNotFound when it is not theirs.
func lockOwn(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Proposal, error) {
	return scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
}

// transition moves id from one status to another. Only the owner's rows qualify: the UPDATE
// policy already enforces it, the explicit owner_id predicate makes the intent visible.
func (p *Proposals) transition(ctx context.Context, tx pgx.Tx, id uuid.UUID, from, to Status, stamp string) (Proposal, error) {
	pr, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = $3, `+stamp+` = now()
		WHERE id = $1 AND status = $2 AND owner_id = lh_user_id() RETURNING `+columns, id, string(from), string(to)))
	if !errors.Is(err, ErrNotFound) {
		return pr, err
	}
	// Distinguish "not yours / missing" from "wrong state" for the API.
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM proposed_actions WHERE id = $1 AND owner_id = lh_user_id())`, id).Scan(&exists); err != nil {
		return Proposal{}, err
	}
	if exists {
		return Proposal{}, ErrConflict
	}
	return Proposal{}, ErrNotFound
}

// Get returns one proposal visible in s.
func (p *Proposals) Get(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error) {
	var out Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions WHERE id = $1`, id))
		return err
	})
	return out, err
}

// ListFilter narrows List.
type ListFilter struct {
	Status Status // "" = any
	Limit  int    // default 50, max 200
}

// List returns proposals visible in s, newest first. The caller's plans past their expiry are
// withdrawn first, so the inbox never offers them.
func (p *Proposals) List(ctx context.Context, s scope.Scope, f ListFilter) ([]Proposal, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Proposal
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM proposed_actions
			WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC, id LIMIT $2`, string(f.Status), limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) { return scan(r) })
		return err
	})
	return out, err
}

// ScheduleRef is the origin_ref of a scheduled run's plans: its schedule.
func ScheduleRef(scheduleID string) string { return "schedule:" + scheduleID }

// SupersedeSchedule withdraws the open plans of a schedule (origin schedule, ref) made before
// before: a later run of the same scenario replaced them (AGENT-FIRST §4), so the queue does not
// grow while the household is away. As with a plan group, a plan its author approved already, or
// one the spouse gave the second approval to, stays. It returns the plans withdrawn.
func (p *Proposals) SupersedeSchedule(ctx context.Context, s scope.Scope, ref string, before time.Time) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE proposed_actions pa SET status = 'superseded', decided_at = now(), error = 'superseded'
			WHERE owner_id = lh_user_id() AND status = 'proposed' AND origin = 'schedule' AND origin_ref = $1 AND created_at < $2
			  AND author_approved_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM action_reactions r WHERE r.proposal_id = pa.id AND r.kind = 'approval')
			RETURNING `+columns, ref, before)
		if err != nil {
			return err
		}
		old, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) { return scan(r) })
		if err != nil {
			return err
		}
		for _, pr := range old {
			ids = append(ids, pr.ID)
			if err := p.publish(ctx, tx, pr, KindDecided, "system"); err != nil {
				return err
			}
		}
		return nil
	})
	return ids, err
}
