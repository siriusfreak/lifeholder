package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over scoped transactions. RLS decides visibility; owner predicates appear where the intent is
// "mine" or where the rule-visibility predicate of §9.2 needs them.

// The run count and last-run time are derived from the matched runs RLS lets the reader see, never stored
// on the rule row: a shared rule must not reveal how often it fired on its owner's private events (for
// example a mail.* trigger, §9.11). Every statement using ruleColumns targets pipeline_rules unaliased.
const ruleColumns = `id, owner_id, household_id, visibility, name, trigger_kind, condition, steps, enabled, trial,
	origin, COALESCE(system_key, ''),
	(SELECT count(*) FROM pipeline_runs pr WHERE pr.rule_id = pipeline_rules.id AND pr.status = 'matched'),
	(SELECT max(pr.created_at) FROM pipeline_runs pr WHERE pr.rule_id = pipeline_rules.id AND pr.status = 'matched'),
	created_at, updated_at`

func scanRule(row pgx.Row) (Rule, error) {
	var r Rule
	var vis, origin string
	var steps []byte
	err := row.Scan(&r.ID, &r.OwnerID, &r.HouseholdID, &vis, &r.Name, &r.TriggerKind, &r.Condition, &steps,
		&r.Enabled, &r.Trial, &origin, &r.SystemKey, &r.RunCount, &r.LastRunAt, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Rule{}, ErrNotFound
	}
	if err != nil {
		return Rule{}, err
	}
	r.Visibility, r.Origin = scope.Visibility(vis), Origin(origin)
	if err := json.Unmarshal(steps, &r.Steps); err != nil {
		return Rule{}, fmt.Errorf("pipelines: rule %s steps: %w", r.ID, err)
	}
	return r, nil
}

func getRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Rule, error) {
	return scanRule(tx.QueryRow(ctx, `SELECT `+ruleColumns+` FROM pipeline_rules WHERE id = $1`, id))
}

func listRules(ctx context.Context, tx pgx.Tx, ls ListScope) ([]Rule, error) {
	rows, err := tx.Query(ctx, `SELECT `+ruleColumns+` FROM pipeline_rules
		WHERE ($1 = 'all' OR ($1 = 'mine' AND owner_id = lh_user_id()) OR ($1 = 'household' AND visibility = 'household'))
		ORDER BY (origin = 'system'), lower(name), id`, string(ls))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type ruleTarget struct{ id, owner uuid.UUID }

// matchingRules lists enabled rules for an event, read in the event owner's scope: their own private
// rules, and household rules (of either member) when the event is household-visible (§9.2).
func matchingRules(ctx context.Context, tx pgx.Tx, kind string, eventOwner uuid.UUID, v scope.Visibility) ([]ruleTarget, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id FROM pipeline_rules
		WHERE enabled AND trigger_kind = $1
		  AND ((visibility = 'private' AND owner_id = $2) OR (visibility = 'household' AND $3 = 'household'))`,
		kind, eventOwner, string(v))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ruleTarget
	for rows.Next() {
		var t ruleTarget
		if err := rows.Scan(&t.id, &t.owner); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func stepsJSON(steps []Step) ([]byte, error) {
	if steps == nil {
		steps = []Step{}
	}
	return json.Marshal(steps)
}

type newRule struct {
	draft   Draft
	enabled bool
	trial   bool
	origin  Origin
}

func insertRule(ctx context.Context, tx pgx.Tx, s scope.Scope, n newRule) (Rule, error) {
	steps, err := stepsJSON(n.draft.Steps)
	if err != nil {
		return Rule{}, err
	}
	return scanRule(tx.QueryRow(ctx, `INSERT INTO pipeline_rules
		(owner_id, household_id, visibility, name, trigger_kind, condition, steps, enabled, trial, origin)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+ruleColumns,
		s.UserID, s.HouseholdID, string(n.draft.Visibility), n.draft.Name, n.draft.TriggerKind, n.draft.Condition,
		steps, n.enabled, n.trial, string(n.origin)))
}

// upsertSystemRule seeds a built-in rule for s, refreshing its definition but keeping the owner's
// on/off choice.
func upsertSystemRule(ctx context.Context, tx pgx.Tx, s scope.Scope, key string, d Draft) error {
	steps, err := stepsJSON(d.Steps)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pipeline_rules
		(owner_id, household_id, visibility, name, trigger_kind, condition, steps, enabled, origin, system_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, true, 'system', $8)
		ON CONFLICT (owner_id, system_key) DO UPDATE
		  SET name = EXCLUDED.name, trigger_kind = EXCLUDED.trigger_kind, condition = EXCLUDED.condition, steps = EXCLUDED.steps
		  WHERE (pipeline_rules.name, pipeline_rules.trigger_kind, pipeline_rules.condition, pipeline_rules.steps)
		        IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.trigger_kind, EXCLUDED.condition, EXCLUDED.steps)`,
		s.UserID, s.HouseholdID, string(d.Visibility), d.Name, d.TriggerKind, d.Condition, steps, key)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	return l, err
}

func updateRule(ctx context.Context, tx pgx.Tx, id uuid.UUID, d Draft, enabled, trial bool) (Rule, error) {
	steps, err := stepsJSON(d.Steps)
	if err != nil {
		return Rule{}, err
	}
	return scanRule(tx.QueryRow(ctx, `UPDATE pipeline_rules SET name = $2, trigger_kind = $3, condition = $4, steps = $5,
			visibility = $6, enabled = $7, trial = $8
		WHERE id = $1 RETURNING `+ruleColumns,
		id, d.Name, d.TriggerKind, d.Condition, steps, string(d.Visibility), enabled, trial))
}

func deleteRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM pipeline_rules WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func runExists(ctx context.Context, tx pgx.Tx, rule, event uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pipeline_runs WHERE rule_id = $1 AND event_id = $2)`, rule, event).Scan(&ok)
	return ok, err
}

type newRun struct {
	id     uuid.UUID
	rule   Rule
	event  eventRef
	status RunStatus
	err    string
	steps  []RunStep
}

type eventRef struct {
	id          uuid.UUID
	kind        string
	subjectKind string
	subjectID   uuid.UUID
}

// insertRun records a run unless one exists for (rule, event); ok is false then.
func insertRun(ctx context.Context, tx pgx.Tx, s scope.Scope, n newRun) (bool, error) {
	steps := n.steps
	if steps == nil {
		steps = []RunStep{}
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		return false, err
	}
	var errText any
	if n.err != "" {
		errText = truncate(n.err, 1000)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO pipeline_runs
		(id, owner_id, household_id, visibility, rule_id, event_id, event_kind, subject_kind, subject_id, status, error, steps)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (rule_id, event_id) DO NOTHING`,
		n.id, s.UserID, s.HouseholdID, string(n.rule.Visibility), n.rule.ID, n.event.id, n.event.kind,
		n.event.subjectKind, n.event.subjectID, string(n.status), errText, raw)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// originRef ties a proposal to the run that made it; CauseOf reads it back.
func originRef(run uuid.UUID) string { return "pipeline_run:" + run.String() }

// insertProposal records a proposal made by a rule run (status proposed) or auto-approved
// (approved; the caller enqueues the actions job in the same transaction).
func insertProposal(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID, v scope.Visibility, r Rendered, origin actions.Origin, ref string, approved bool) error {
	status := actions.StatusProposed
	if approved {
		status = actions.StatusApproved
	}
	var refArg any
	if ref != "" {
		refArg = ref
	}
	_, err := tx.Exec(ctx, `INSERT INTO proposed_actions
		(id, owner_id, household_id, visibility, action_kind, params, origin, origin_ref, status, decided_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, CASE WHEN $10 THEN now() END)`,
		id, s.UserID, s.HouseholdID, string(v), r.Action, r.Params, string(origin), refArg, string(status), approved)
	return err
}

const runColumns = `r.id, r.owner_id, r.visibility, r.rule_id, COALESCE(ru.name, ''), r.event_id, r.event_kind,
	r.subject_kind, r.subject_id, r.status, COALESCE(r.error, ''), r.steps, r.created_at`

// listRuns returns the newest runs visible in the tx, optionally of one rule, with the current
// status of each proposal they made.
func listRuns(ctx context.Context, tx pgx.Tx, rule *uuid.UUID, limit int) ([]Run, error) {
	rows, err := tx.Query(ctx, `SELECT `+runColumns+` FROM pipeline_runs r LEFT JOIN pipeline_rules ru ON ru.id = r.rule_id
		WHERE ($1::uuid IS NULL OR r.rule_id = $1) ORDER BY r.created_at DESC, r.id DESC LIMIT $2`, rule, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	var ids []uuid.UUID
	for rows.Next() {
		var r Run
		var vis, status string
		var steps []byte
		if err := rows.Scan(&r.ID, &r.OwnerID, &vis, &r.RuleID, &r.RuleName, &r.EventID, &r.EventKind, &r.SubjectKind,
			&r.SubjectID, &status, &r.Error, &steps, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Visibility, r.Status = scope.Visibility(vis), RunStatus(status)
		if err := json.Unmarshal(steps, &r.Steps); err != nil {
			return nil, err
		}
		for _, st := range r.Steps {
			ids = append(ids, st.ProposalID)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	statuses, err := proposalStatuses(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		for j := range out[i].Steps {
			out[i].Steps[j].Status = statuses[out[i].Steps[j].ProposalID]
		}
	}
	return out, nil
}

func proposalStatuses(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, status FROM proposed_actions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// recentEventIDs lists the newest events of kind a rule of owner/visibility would have seen,
// readable in the tx's scope.
func recentEventIDs(ctx context.Context, tx pgx.Tx, kind string, owner uuid.UUID, v scope.Visibility, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM events
		WHERE kind = $1 AND (($3 = 'private' AND owner_id = $2) OR ($3 = 'household' AND visibility = 'household'))
		ORDER BY id DESC LIMIT $4`, kind, owner, string(v), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// causeOf finds the event behind a rule-made proposal.
func causeOf(ctx context.Context, tx pgx.Tx, proposal uuid.UUID) (uuid.UUID, uuid.UUID, int, error) {
	var id, corr uuid.UUID
	var depth int
	err := tx.QueryRow(ctx, `SELECT e.id, e.correlation_id, e.depth
		FROM proposed_actions p
		JOIN pipeline_runs r ON p.origin = 'rule' AND p.origin_ref = 'pipeline_run:' || r.id::text
		JOIN events e ON e.id = r.event_id
		WHERE p.id = $1`, proposal).Scan(&id, &corr, &depth)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, 0, ErrNotFound
	}
	return id, corr, depth, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
