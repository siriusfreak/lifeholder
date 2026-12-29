package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Mode is what the autonomy policy lets agents do with a plan (be-Q15, ARCH-V2 §4.6).
type Mode string

const (
	// ModeAgentApply: an MCP client may apply it after the person agreed in its conversation.
	ModeAgentApply Mode = "agent_apply"
	// ModeHumanInApp: only the person applies it, in the app.
	ModeHumanInApp Mode = "human_in_app"
	// ModeForbidden: no agent may plan or apply it.
	ModeForbidden Mode = "forbidden"
)

var modeOrder = []Mode{ModeAgentApply, ModeHumanInApp, ModeForbidden}

// Valid reports a known mode.
func (m Mode) Valid() bool { return slices.Contains(modeOrder, m) }

// Stricter is the stricter of a and b (an unknown mode counts as forbidden: fail closed).
func Stricter(a, b Mode) Mode {
	ra, rb := slices.Index(modeOrder, a), slices.Index(modeOrder, b)
	if ra < 0 || rb < 0 {
		return ModeForbidden
	}
	if ra >= rb {
		return a
	}
	return b
}

// Reasons a policy adds to a plan's risk reasons.
const (
	// ReasonPolicy: the person's (or, for a shared record, the spouse's) autonomy policy sends the
	// plan to the app.
	ReasonPolicy = "autonomy_policy"
	// ReasonTokenMode: the token is autonomous or may not apply: the person approves in the app.
	ReasonTokenMode = "token_mode"
)

// ErrPolicyForbidden: an autonomy policy forbids agents this action kind (nothing was recorded).
// It is an apperr (forbidden_scope with a hint for the agent) wrapping ErrForbidden, so both the
// Agent server and the hand-written tools' code table report it. Its hint is the text key
// HintPolicyForbidden in English; a refused plan carries it in the language of its author.
var ErrPolicyForbidden = apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN_SCOPE,
	"the person's autonomy policy forbids agents this action").
	WithHint(HintText(HintPolicyForbidden, "en")).
	WithCause(ErrForbidden)

// Policy surfaces: where an agent asks (agent_policies.surface).
const (
	PolicyMCP      = SurfaceMCP
	PolicyChat     = SurfaceChat
	PolicySchedule = SurfaceSchedule
)

// policySurface is the surface whose policy a plan of origin follows; "" for a person's own edit
// and a deterministic rule, which no autonomy policy governs.
func policySurface(o Origin) string {
	switch o {
	case OriginMCP:
		return PolicyMCP
	case OriginChat, OriginAgent:
		return PolicyChat
	case OriginSchedule:
		return PolicySchedule
	}
	return ""
}

// UseDefaultModes sets the defaults of the action kinds the tool registry declares (proto method
// options: action_kind → default_mode, gen/go/lhtools.ActionDefaults); other kinds default by their
// class (DefaultMode).
func (r *Registry) UseDefaultModes(m map[string]Mode) {
	r.defaults = map[string]Mode{}
	for k, v := range m {
		if v.Valid() {
			r.defaults[k] = v
		}
	}
}

// DefaultMode is what the policy says about kind without a row of the person: the registry's
// declared default; otherwise agent_apply for an MCP-applicable C1 kind, human_in_app for the
// rest. Mail is always human_in_app.
func (r *Registry) DefaultMode(kind string) Mode {
	if isMailKind(kind) {
		return ModeHumanInApp
	}
	if m, ok := r.defaults[kind]; ok {
		return m
	}
	if r.Applicable(kind) && r.BaseRisk(kind) == RiskC1 {
		return ModeAgentApply
	}
	return ModeHumanInApp
}

// Ceiling is the most a policy can allow for a plan of kind and class on surface (AGENT-FIRST
// §1.2): agent_apply only for C1 (and below) of an MCP-applicable, non-mail kind over MCP;
// human_in_app for everything else (the assistant and schedules never apply by themselves).
func (r *Registry) Ceiling(kind string, class Risk, surface string) Mode {
	if surface != PolicyMCP || isMailKind(kind) || !r.Applicable(kind) {
		return ModeHumanInApp
	}
	if class.rank() <= RiskC1.rank() && class.Valid() {
		return ModeAgentApply
	}
	return ModeHumanInApp
}

// Conditions narrow a policy row's agent_apply.
type Conditions struct {
	// MaxAmount (EUR, a decimal string): a plan with a record above it goes to the app.
	MaxAmount string `json:"max_amount,omitempty"`
	// OnlyOwn: a plan touching a record the household sees (or one the server could not check)
	// goes to the app.
	OnlyOwn bool `json:"only_own,omitempty"`
	// MinConfidence: a plan without a confidence of at least this goes to the app. Plans carry no
	// confidence yet, so a row with it always does (fail closed).
	MinConfidence *float64 `json:"min_confidence,omitempty"`
}

// met reports whether rows satisfy c (an amount the server cannot read fails it).
func (c Conditions) met(rows []DiffRow) bool {
	if c.MinConfidence != nil {
		return false
	}
	for _, r := range rows {
		if c.OnlyOwn && (r.Shared || r.Unverified) {
			return false
		}
		if c.MaxAmount == "" || r.Amount == "" {
			continue
		}
		if r.Currency != "" && r.Currency != "EUR" {
			return false
		}
		amt, ok1 := new(big.Rat).SetString(strings.TrimPrefix(r.Amount, "-"))
		limit, ok2 := new(big.Rat).SetString(c.MaxAmount)
		if !ok1 || !ok2 || amt.Cmp(limit) > 0 {
			return false
		}
	}
	return true
}

// Policy is one row of a member's autonomy policy.
type Policy struct {
	ID         uuid.UUID
	Kind       string // "" for a class row
	Class      Risk   // "" for a kind row
	Surface    string // "" for every surface
	TokenID    *uuid.UUID
	Mode       Mode
	Conditions Conditions
	UpdatedAt  time.Time
}

const policyColumns = `id, COALESCE(action_kind, ''), COALESCE(risk_class, ''), COALESCE(surface, ''), token_id, mode,
	COALESCE(max_amount::text, ''), only_own, min_confidence::float8, updated_at`

func scanPolicy(row pgx.Row) (Policy, error) {
	var p Policy
	var class, mode string
	err := row.Scan(&p.ID, &p.Kind, &class, &p.Surface, &p.TokenID, &mode, &p.Conditions.MaxAmount, &p.Conditions.OnlyOwn,
		&p.Conditions.MinConfidence, &p.UpdatedAt)
	p.Class, p.Mode = Risk(class), Mode(mode)
	return p, err
}

// effective is a row's mode for rows: agent_apply falls to human_in_app when its conditions fail.
func (p Policy) effective(rows []DiffRow) Mode {
	if p.Mode == ModeAgentApply && !p.Conditions.met(rows) {
		return ModeHumanInApp
	}
	return p.Mode
}

// memberMode is the strictest of the current member's rows for a plan of kind and class on surface
// (a token's own rows only with token), or the kind's default without any. ok is false when the
// member has no row for it.
func (r *Registry) memberMode(ctx context.Context, tx pgx.Tx, kind string, class Risk, surface string, token *uuid.UUID,
	rows []DiffRow) (Mode, bool, error) {
	q, err := tx.Query(ctx, `SELECT `+policyColumns+` FROM agent_policies
		WHERE owner_id = lh_user_id() AND (action_kind = $1 OR risk_class = $2) AND (surface IS NULL OR surface = $3)
		  AND (token_id IS NULL OR token_id = $4)`, kind, string(class), surface, token)
	if err != nil {
		return "", false, err
	}
	ps, err := pgx.CollectRows(q, func(row pgx.CollectableRow) (Policy, error) { return scanPolicy(row) })
	if err != nil {
		return "", false, err
	}
	if len(ps) == 0 {
		return r.DefaultMode(kind), false, nil
	}
	m := ModeAgentApply
	for _, p := range ps {
		m = Stricter(m, p.effective(rows))
	}
	return m, true, nil
}

// policyPlan is what the policy is asked about one plan.
type policyPlan struct {
	kind      string
	class     Risk
	origin    Origin
	originRef string
	rows      []DiffRow
	// others: the plan touches a record the household sees, or one the server could not check.
	others bool
}

// policyVerdict is the effective mode of a plan: mode is the strictest of the class ceiling and
// policy; policy what the people's rows and the token add on top of the plan's class (the
// assessment), with the reasons it sends the plan to the app.
type policyVerdict struct {
	mode    Mode
	policy  Mode
	reasons []string
}

// tokenOf is the MCP token of an mcp_token:<id> origin ref.
func tokenOf(ref string) *uuid.UUID {
	id, err := uuid.Parse(strings.TrimPrefix(ref, "mcp_token:"))
	if err != nil || !strings.HasPrefix(ref, "mcp_token:") {
		return nil
	}
	return &id
}

// policyFor is the effective mode of a plan in tx (the author's scope, ARCH-V2 §4.6): the strictest
// of the class ceiling, the author's policy (with the token's own rows), for a plan touching what
// the household sees also every other member's policy, and the MCP token's mode and scopes. A
// person's own edit and a rule's proposal have no policy (agent_apply: their class alone decides).
func (p *Proposals) policyFor(ctx context.Context, tx pgx.Tx, pl policyPlan) (policyVerdict, error) {
	surface := policySurface(pl.origin)
	if surface == "" {
		return policyVerdict{mode: ModeAgentApply, policy: ModeAgentApply}, nil
	}
	r := p.registry
	token := tokenOf(pl.originRef)
	var me uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&me); err != nil {
		return policyVerdict{}, err
	}
	if err := LockPolicies(ctx, tx, me, false); err != nil {
		return policyVerdict{}, err
	}
	m, _, err := r.memberMode(ctx, tx, pl.kind, pl.class, surface, token, pl.rows)
	if err != nil {
		return policyVerdict{}, err
	}
	if pl.others {
		spouses, err := p.otherMembersModes(ctx, tx, pl, surface)
		if err != nil {
			return policyVerdict{}, err
		}
		m = Stricter(m, spouses)
	}
	v := policyVerdict{policy: m}
	if m != ModeAgentApply {
		v.reasons = append(v.reasons, ReasonPolicy)
	}
	if surface == PolicyMCP {
		var mode string
		var scopes []string
		err := pgx.ErrNoRows
		if token != nil {
			err = tx.QueryRow(ctx, `SELECT mode, scopes FROM mcp_tokens WHERE id = $1 AND owner_id = lh_user_id()`, *token).Scan(&mode, &scopes)
		}
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			// No token of the author (deleted, another member's, or none named): nobody's agent
			// may apply it; it goes to the app (fail closed).
			if v.policy == ModeAgentApply {
				v.reasons = append(v.reasons, ReasonTokenMode)
			}
			v.policy = Stricter(v.policy, ModeHumanInApp)
		case err != nil:
			return policyVerdict{}, err
		case mode == agenttools.ModeAutonomous || !slices.Contains(scopes, agenttools.ScopeRecordsApply):
			if v.policy == ModeAgentApply {
				v.reasons = append(v.reasons, ReasonTokenMode)
			}
			v.policy = Stricter(v.policy, ModeHumanInApp)
		}
	}
	v.mode = Stricter(r.Ceiling(pl.kind, pl.class, surface), v.policy)
	return v, nil
}

// LockPolicies takes user's policy lock for the rest of tx: exclusive while Policies.Set changes
// their rows, shared while a plan is assessed or applied against them. A tightening therefore
// waits for an apply that already read the old rows, and an apply that starts during a
// tightening waits for it and reads the new rows (READ COMMITTED: its next statement sees them).
func LockPolicies(ctx context.Context, tx pgx.Tx, user uuid.UUID, exclusive bool) error {
	fn := "pg_advisory_xact_lock_shared"
	if exclusive {
		fn = "pg_advisory_xact_lock"
	}
	_, err := tx.Exec(ctx, `SELECT `+fn+`(hashtextextended('agent_policies:' || $1::text, 0))`, user)
	return err
}

// otherMembersModes is the strictest policy of the household's other members for the plan (no
// token rows: their tokens do not make this plan). Their rows are read in their own scope and only
// the mode leaves: the author never sees them.
func (p *Proposals) otherMembersModes(ctx context.Context, tx pgx.Tx, pl policyPlan, surface string) (Mode, error) {
	var me, hh uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id(), lh_household_id()`).Scan(&me, &hh); err != nil {
		return "", err
	}
	q, err := tx.Query(ctx, `SELECT id FROM users WHERE household_id = $1 AND id <> $2`, hh, me)
	if err != nil {
		return "", err
	}
	others, err := pgx.CollectRows(q, pgx.RowTo[uuid.UUID])
	if err != nil {
		return "", err
	}
	m := ModeAgentApply
	for _, o := range others {
		if err := LockPolicies(ctx, tx, o, false); err != nil {
			return "", err
		}
		if err := asMember(ctx, tx, scope.Scope{UserID: o, HouseholdID: hh}); err != nil {
			return "", err
		}
		om, _, err := p.registry.memberMode(ctx, tx, pl.kind, pl.class, surface, nil, pl.rows)
		if err != nil {
			return "", err
		}
		m = Stricter(m, om)
	}
	if len(others) > 0 {
		if err := asMember(ctx, tx, scope.Scope{UserID: me, HouseholdID: hh}); err != nil {
			return "", err
		}
	}
	return m, nil
}

func touchesOthers(a Assessment, rows []DiffRow) bool {
	if a.Shared {
		return true
	}
	return slices.ContainsFunc(rows, func(r DiffRow) bool { return r.Unverified })
}

// applyPolicy raises a's approval with the verdict's mode: the stricter of the class and surface
// ceiling and the policy (the class itself is the assessment's). human_in_app or forbidden sends
// the plan to the app, with the policy's reasons when the policy is what decided.
func (a Assessment) applyPolicy(v policyVerdict) Assessment {
	if v.mode == ModeAgentApply || v.mode == "" || a.Approval == ApprovalApp {
		return a
	}
	a.Approval = ApprovalApp
	for _, r := range v.reasons {
		if !slices.Contains(a.Reasons, r) {
			a.Reasons = append(a.Reasons, r)
		}
	}
	return a
}

// fromAgent reports whether ctx carries an agent's call (an MCP token, the assistant, a schedule):
// policies are the person's, set in the app, never by an agent.
func fromAgent(ctx context.Context) bool {
	if _, ok := agenttools.CallerFrom(ctx); ok {
		return true
	}
	_, ok := rpc.CallerFrom(ctx)
	return ok
}

// Policies is the autonomy policy use cases («Система → Агенты → Автономия»): the person's rows,
// what they let agents do, and the change log. Everything runs in the caller's scope; the
// tables are private to their owner.
type Policies struct {
	db       ScopedDB
	registry *Registry
	now      func() time.Time
}

// NewPolicies builds the service.
func NewPolicies(db ScopedDB, registry *Registry) *Policies {
	return &Policies{db: db, registry: registry, now: time.Now}
}

// PolicyInput is one row the person sets: a kind or a class, a surface ("" every surface) and an
// optional MCP token; Mode "" removes the row (back to the default).
type PolicyInput struct {
	Kind       string
	Class      Risk
	Surface    string
	TokenID    *uuid.UUID
	Mode       Mode
	Conditions Conditions
}

func (in *PolicyInput) validate(r *Registry) error {
	if (in.Kind == "") == (in.Class == "") {
		return fmt.Errorf("%w: a policy is for an action kind or a risk class", ErrInvalid)
	}
	if in.Kind != "" {
		if _, ok := r.Get(in.Kind); !ok {
			return fmt.Errorf("%w: %s", ErrUnknownKind, in.Kind)
		}
	}
	if in.Class != "" && !slices.Contains([]Risk{RiskC1, RiskC2, RiskC3, RiskX}, in.Class) {
		return fmt.Errorf("%w: a class policy is for C1, C2, C3 or X", ErrInvalid)
	}
	switch in.Surface {
	case "", PolicyMCP, PolicyChat, PolicySchedule:
	default:
		return fmt.Errorf("%w: surface", ErrInvalid)
	}
	if in.TokenID != nil && in.Surface != PolicyMCP {
		return fmt.Errorf("%w: a token's policy is for the MCP surface", ErrInvalid)
	}
	if in.Mode != "" && !in.Mode.Valid() {
		return fmt.Errorf("%w: mode", ErrInvalid)
	}
	if in.Mode == ModeAgentApply {
		// agent_apply where the class never allows it would only show a level that does not hold.
		class := in.Class
		if in.Kind != "" {
			class = r.BaseRisk(in.Kind)
		}
		kind := in.Kind
		if kind == "" {
			kind = r.anyApplicable()
		}
		if in.Surface != PolicyMCP || r.Ceiling(kind, class, PolicyMCP) != ModeAgentApply {
			return fmt.Errorf("%w: agents never apply this themselves; choose human_in_app or forbidden", ErrInvalid)
		}
	}
	c := in.Conditions
	if c.MaxAmount != "" {
		v, ok := new(big.Rat).SetString(c.MaxAmount)
		if !ok || v.Sign() < 0 || len(c.MaxAmount) > 16 {
			return fmt.Errorf("%w: max_amount is a decimal in EUR", ErrInvalid)
		}
		in.Conditions.MaxAmount = v.FloatString(2)
	}
	if c.MinConfidence != nil && (*c.MinConfidence < 0 || *c.MinConfidence > 1) {
		return fmt.Errorf("%w: min_confidence is between 0 and 1", ErrInvalid)
	}
	return nil
}

// anyApplicable is an MCP-applicable kind (for a class row's ceiling); "" when there is none.
func (r *Registry) anyApplicable() string {
	for _, k := range r.Kinds() {
		if r.Applicable(k) {
			return k
		}
	}
	return ""
}

// List returns the caller's policy rows, kinds first.
func (ps *Policies) List(ctx context.Context, s scope.Scope) ([]Policy, error) {
	var out []Policy
	err := ps.db.InScope(ctx, s, func(tx pgx.Tx) error {
		q, err := tx.Query(ctx, `SELECT `+policyColumns+` FROM agent_policies WHERE owner_id = lh_user_id()
			ORDER BY action_kind NULLS LAST, risk_class, surface NULLS FIRST, token_id NULLS FIRST`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(q, func(row pgx.CollectableRow) (Policy, error) { return scanPolicy(row) })
		return err
	})
	if out == nil {
		out = []Policy{}
	}
	return out, err
}

// Set stores or removes one row of the caller's policy and logs the change. Only the person sets
// their policy, in the app: a call carrying an agent's caller is refused, so nothing an agent read
// can lower it.
func (ps *Policies) Set(ctx context.Context, s scope.Scope, in PolicyInput) (*Policy, error) {
	if fromAgent(ctx) {
		return nil, fmt.Errorf("%w: an agent cannot change the autonomy policy", ErrForbidden)
	}
	if err := in.validate(ps.registry); err != nil {
		return nil, err
	}
	var out *Policy
	err := ps.db.InScope(ctx, s, func(tx pgx.Tx) error {
		// An apply running against the old rows finishes first; one that starts now waits.
		if err := LockPolicies(ctx, tx, s.UserID, true); err != nil {
			return err
		}
		if in.TokenID != nil {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mcp_tokens WHERE id = $1 AND owner_id = lh_user_id())`,
				*in.TokenID).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return ErrNotFound
			}
		}
		where := `owner_id = lh_user_id() AND COALESCE(action_kind, '') = $1 AND COALESCE(risk_class, '') = $2
			AND COALESCE(surface, '') = $3 AND token_id IS NOT DISTINCT FROM $4`
		args := []any{in.Kind, string(in.Class), in.Surface, in.TokenID}
		before, err := scanPolicy(tx.QueryRow(ctx, `SELECT `+policyColumns+` FROM agent_policies WHERE `+where+` FOR UPDATE`, args...))
		had := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var maxAmount *string
		if in.Conditions.MaxAmount != "" {
			maxAmount = &in.Conditions.MaxAmount
		}
		switch {
		case in.Mode == "" && !had:
			return nil
		case in.Mode == "":
			if _, err := tx.Exec(ctx, `DELETE FROM agent_policies WHERE id = $1`, before.ID); err != nil {
				return err
			}
		case had:
			p, err := scanPolicy(tx.QueryRow(ctx, `UPDATE agent_policies SET mode = $2, max_amount = $3::numeric, only_own = $4,
				min_confidence = $5 WHERE id = $1 RETURNING `+policyColumns, before.ID, string(in.Mode), maxAmount,
				in.Conditions.OnlyOwn, in.Conditions.MinConfidence))
			if err != nil {
				return err
			}
			out = &p
		default:
			p, err := scanPolicy(tx.QueryRow(ctx, `INSERT INTO agent_policies (owner_id, household_id, action_kind, risk_class,
				surface, token_id, mode, max_amount, only_own, min_confidence)
				VALUES (lh_user_id(), lh_household_id(), NULLIF($1, ''), NULLIF($2, ''), NULLIF($3, ''), $4, $5, $6::numeric, $7, $8)
				RETURNING `+policyColumns, in.Kind, string(in.Class), in.Surface, in.TokenID, string(in.Mode), maxAmount,
				in.Conditions.OnlyOwn, in.Conditions.MinConfidence))
			if err != nil {
				return err
			}
			out = &p
		}
		var beforeMode, afterMode *string
		beforeCond, afterCond := Conditions{}, Conditions{}
		if had {
			m := string(before.Mode)
			beforeMode, beforeCond = &m, before.Conditions
		}
		if out != nil {
			m := string(out.Mode)
			afterMode, afterCond = &m, out.Conditions
		}
		if had && out != nil && *beforeMode == *afterMode && beforeCond.equal(afterCond) {
			return nil
		}
		bc, err := json.Marshal(beforeCond)
		if err != nil {
			return err
		}
		ac, err := json.Marshal(afterCond)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO agent_policy_changes (owner_id, household_id, action_kind, risk_class, surface, token_id,
			before_mode, after_mode, before_conditions, after_conditions)
			VALUES (lh_user_id(), lh_household_id(), NULLIF($1, ''), NULLIF($2, ''), NULLIF($3, ''), $4, $5, $6, $7, $8)`,
			in.Kind, string(in.Class), in.Surface, in.TokenID, beforeMode, afterMode, bc, ac)
		return err
	})
	// The member's policy lock serializes saves; should two still collide on the row (unique
	// index, serialization, deadlock), the person gets conflict to reload, not an internal error.
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && (pgErr.Code == "23505" || pgErr.Code == "40001" || pgErr.Code == "40P01") {
		return nil, fmt.Errorf("%w: the policy changed at the same time; reload it", ErrConflict)
	}
	return out, err
}

// equal compares conditions by value (MinConfidence is a pointer).
func (c Conditions) equal(o Conditions) bool {
	if c.MaxAmount != o.MaxAmount || c.OnlyOwn != o.OnlyOwn || (c.MinConfidence == nil) != (o.MinConfidence == nil) {
		return false
	}
	return c.MinConfidence == nil || *c.MinConfidence == *o.MinConfidence
}

// PolicyChange is one logged change of the caller's policy.
type PolicyChange struct {
	ID               uuid.UUID
	Kind             string
	Class            Risk
	Surface          string
	TokenID          *uuid.UUID
	Before, After    Mode // "" = the default
	BeforeConditions Conditions
	AfterConditions  Conditions
	At               time.Time
}

// Changes returns the caller's latest policy changes, newest first.
func (ps *Policies) Changes(ctx context.Context, s scope.Scope, limit int) ([]PolicyChange, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []PolicyChange{}
	err := ps.db.InScope(ctx, s, func(tx pgx.Tx) error {
		q, err := tx.Query(ctx, `SELECT id, COALESCE(action_kind, ''), COALESCE(risk_class, ''), COALESCE(surface, ''), token_id,
			COALESCE(before_mode, ''), COALESCE(after_mode, ''), before_conditions, after_conditions, changed_at
			FROM agent_policy_changes WHERE owner_id = lh_user_id() ORDER BY changed_at DESC, id LIMIT $1`, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(q, func(row pgx.CollectableRow) (PolicyChange, error) {
			var c PolicyChange
			var class, before, after string
			var bc, ac []byte
			if err := row.Scan(&c.ID, &c.Kind, &class, &c.Surface, &c.TokenID, &before, &after, &bc, &ac, &c.At); err != nil {
				return c, err
			}
			c.Class, c.Before, c.After = Risk(class), Mode(before), Mode(after)
			if err := json.Unmarshal(bc, &c.BeforeConditions); err != nil {
				return c, err
			}
			return c, json.Unmarshal(ac, &c.AfterConditions)
		})
		return err
	})
	return out, err
}

// KindAutonomy is what agents may do with one action kind for the caller (and a token).
type KindAutonomy struct {
	Kind    string
	Class   Risk
	Default Mode
	Mail    bool
	// Applicable: an MCP client may apply it at all (MCPApplicable, not mail).
	Applicable bool
	// Per surface (PolicyMCP, PolicyChat): the class ceiling and the effective mode for a plan of
	// the kind's class on the caller's own records in a clean session.
	Ceiling   map[string]Mode
	Effective map[string]Mode
}

// Autonomy lists every action kind with its ceiling and effective mode per surface for the caller,
// with token's own rows and mode when token is set (the «Для» filter of the matrix).
func (ps *Policies) Autonomy(ctx context.Context, s scope.Scope, token *uuid.UUID) ([]KindAutonomy, error) {
	r := ps.registry
	out := []KindAutonomy{}
	err := ps.db.InScope(ctx, s, func(tx pgx.Tx) error {
		tokenApplies := true
		if token != nil {
			var mode string
			var scopes []string
			err := tx.QueryRow(ctx, `SELECT mode, scopes FROM mcp_tokens WHERE id = $1 AND owner_id = lh_user_id()`, *token).
				Scan(&mode, &scopes)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			tokenApplies = mode != agenttools.ModeAutonomous && slices.Contains(scopes, agenttools.ScopeRecordsApply)
		}
		for _, k := range r.Kinds() {
			class := r.BaseRisk(k)
			ka := KindAutonomy{Kind: k, Class: class, Default: r.DefaultMode(k), Mail: isMailKind(k), Applicable: r.Applicable(k),
				Ceiling: map[string]Mode{}, Effective: map[string]Mode{}}
			for _, surface := range []string{PolicyMCP, PolicyChat} {
				ceiling := r.Ceiling(k, class, surface)
				var tok *uuid.UUID
				if surface == PolicyMCP {
					tok = token
				}
				own, _, err := r.memberMode(ctx, tx, k, class, surface, tok, nil)
				if err != nil {
					return err
				}
				eff := Stricter(ceiling, own)
				if surface == PolicyMCP && !tokenApplies {
					eff = Stricter(eff, ModeHumanInApp)
				}
				ka.Ceiling[surface], ka.Effective[surface] = ceiling, eff
			}
			out = append(out, ka)
		}
		return nil
	})
	return out, err
}
