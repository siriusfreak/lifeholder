package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Invites (ADR 0008 §8; owner decisions 17 and 22; migrations/20270204140000_identity_household_invites.sql).
// A member with the owner role invites an address into the household; the first login of that verified
// address binds its OIDC subject to a new login of the household (AcceptInvite, from ResolveUser), as
// HOUSEHOLD_MEMBERS seeding binds a seeded member.
//
// An invite changes who decides: every plan made after a member joins asks that member (the approval quorum,
// ADR 0008 §2), so an adult who could add a login alone could outvote the others. In a household with other
// members an invite is therefore a C3 plan on shared records (KindInvite) under the household's approval
// policy, approved by its author with the call and decided by the other members' approvals and vetoes; the
// invite exists once the plan is executed. In a household of one the owner invites directly. The owner role
// does not bypass this; the database's insert guard holds the same rule. Seeding through HOUSEHOLD_MEMBERS
// stays the operator's, and so does `lifeholder household create`.

// KindInvite is the action kind of an invite in a household with other members.
const KindInvite = "identity.invite"

// Invite lifetimes in days.
const (
	DefaultInviteDays = 7
	MaxInviteDays     = 30
)

// MaxEmail bounds an invited address (the column's CHECK).
const MaxEmail = 254

// PayloadInvites is the key of identity.household_updated when the household's invites changed
// ({"invites": "changed"}).
const PayloadInvites = "invites"

// Statuses of an invite.
const (
	InviteOpen     = "open"
	InviteAccepted = "accepted"
	InviteRevoked  = "revoked"
	InviteExpired  = "expired"
)

// ErrPlannerMissing means an invite needs the other members' approval and the decision engine is not
// connected (UsePlanner): the invite is refused rather than written alone.
var ErrPlannerMissing = errors.New("identity: an invite needs the other members' approval, and the decision engine is not connected")

// ErrInviteClosed means the invite was accepted or revoked already.
var ErrInviteClosed = errors.New("identity: the invite is closed")

// Planner makes a plan and records its author's approval: *actions.Proposals. The composition root connects
// it (UsePlanner), because the decision engine is built after the modules whose actions it runs.
type Planner interface {
	Plan(ctx context.Context, s scope.Scope, in actions.NewProposal) (actions.Planned, error)
	Approve(ctx context.Context, s scope.Scope, id uuid.UUID) (actions.Proposal, error)
}

// UsePlanner connects the decision engine: get answers it once it is built, nil before.
func (s *Service) UsePlanner(get func() Planner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.planner = get
}

// now is the service's clock.
func (s *Service) now() time.Time { return s.clock.Now() }

func (s *Service) plannerNow() Planner {
	s.mu.Lock()
	get := s.planner
	s.mu.Unlock()
	if get == nil {
		return nil
	}
	return get()
}

// InviteInput is what InviteMember needs.
type InviteInput struct {
	// Email is the address the invitee signs in with; the provider must report it verified.
	Email string
	// DisplayName is the invitee's name until they sign in (their provider's name wins then); optional.
	DisplayName string
	// Days the invite stays open once written: 1 to MaxInviteDays, 0 for DefaultInviteDays.
	Days int
}

// Invite is one invite of the household.
type Invite struct {
	ID          uuid.UUID
	Email       string
	DisplayName string
	Role        Role
	// InvitedBy is the member who invited.
	InvitedBy uuid.UUID
	// ProposalID is the plan the other members approved; uuid.Nil when nobody else was asked.
	ProposalID uuid.UUID
	CreatedAt  time.Time
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	AcceptedBy uuid.UUID
	RevokedAt  *time.Time
	RevokedBy  uuid.UUID
}

// Status is the invite's status at now: open, accepted, revoked or expired.
func (i Invite) Status(now time.Time) string {
	switch {
	case i.AcceptedAt != nil:
		return InviteAccepted
	case i.RevokedAt != nil:
		return InviteRevoked
	case !now.Before(i.ExpiresAt):
		return InviteExpired
	}
	return InviteOpen
}

// PendingInvite is an invite whose plan waits for the other members.
type PendingInvite struct {
	PlanID    uuid.UUID
	Email     string
	InvitedBy uuid.UUID
	CreatedAt time.Time
	// ExpiresAt is when the plan expires if the others do not decide; nil when it does not.
	ExpiresAt *time.Time
}

// InviteResult is what InviteMember did: the invite written at once, or the plan that waits for the
// other members. Token is the invite link's secret: shown once, only its hash is stored.
type InviteResult struct {
	Invite *Invite
	Plan   *actions.Planned
	Token  string
}

// invitePlan is the params of an identity.invite plan: everything the invite will hold, fixed when the
// plan is made, so the others approve exactly what will be written (the token's hash, never the token).
type invitePlan struct {
	InviteID    uuid.UUID `json:"invite_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        Role      `json:"role"`
	Days        int       `json:"days"`
	TokenHash   string    `json:"token_hash"`
}

// cleanInvite checks in and returns the plan it asks for (without the token).
func cleanInvite(in InviteInput) (invitePlan, []FieldError) {
	var fields []FieldError
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) {
		fields = append(fields, FieldError{Field: "email", Message: fmt.Sprintf("must be an e-mail address of at most %d characters", MaxEmail)})
	}
	name := strings.TrimSpace(in.DisplayName)
	if utf8.RuneCountInString(name) > MaxDisplayName {
		fields = append(fields, FieldError{Field: "display_name", Message: fmt.Sprintf("must be at most %d characters", MaxDisplayName)})
	}
	days := in.Days
	if days == 0 {
		days = DefaultInviteDays
	}
	if days < 1 || days > MaxInviteDays {
		fields = append(fields, FieldError{Field: "days", Message: fmt.Sprintf("must be 1 to %d", MaxInviteDays)})
	}
	return invitePlan{Email: email, DisplayName: name, Role: RoleMember, Days: days}, fields
}

// validEmail is the column's CHECK: one @ with something on both sides, no white space, lower case.
func validEmail(e string) bool {
	if len(e) < 3 || len(e) > MaxEmail || e != strings.ToLower(e) || strings.ContainsFunc(e, isSpace) {
		return false
	}
	local, domain, ok := strings.Cut(e, "@")
	return ok && local != "" && domain != "" && !strings.Contains(domain, "@")
}

func isSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
}

// newInviteToken is a fresh link token (32 random bytes, base64url) and its SHA-256.
func newInviteToken() (string, []byte, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", nil, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b[:])
	return tok, InviteTokenHash(tok), nil
}

// InviteTokenHash is the stored form of an invite link's token.
func InviteTokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// InviteMember invites in.Email into the caller's household (ADR 0008 §8). Only a member with the owner role
// invites (ErrOwnerOnly). An address that is a login of the household already, or has an open invite of the
// household, is refused. An address that signs in to another household of the installation is not refused:
// the answer would tell this household who has a login elsewhere (users are read only within a household,
// RLS), so the invite is written as for any address and simply never binds (ResolveUser resolves that login
// by its subject, and AcceptInvite never moves a login). In a household of one the invite is written at once;
// with other members it is a C3 plan on shared records that the caller approves with this call and the others
// decide (Planner), unless the household's approval policy asks none of them, when it is executed right after.
// Agents cannot call it.
func (s *Service) InviteMember(ctx context.Context, sc scope.Scope, in InviteInput) (InviteResult, error) {
	if fromAgent(ctx) {
		return InviteResult{}, fmt.Errorf("%w: an agent does not invite members", actions.ErrForbidden)
	}
	plan, fields := cleanInvite(in)
	if len(fields) > 0 {
		return InviteResult{}, &ValidationError{Fields: fields}
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return InviteResult{}, err
	}
	plan.InviteID, plan.TokenHash = uuid.New(), hex.EncodeToString(hash)
	var out InviteResult
	others := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := lockInvites(ctx, tx, sc.HouseholdID); err != nil {
			return err
		}
		var err error
		if others, err = s.checkInviter(ctx, tx, sc, plan.Email); err != nil || others > 0 {
			return err
		}
		inv, err := s.writeInvite(ctx, tx, sc, plan, uuid.Nil)
		if err != nil {
			return err
		}
		out.Invite = &inv
		return nil
	})
	if err != nil {
		return InviteResult{}, err
	}
	if out.Invite != nil {
		out.Token = token
		s.logger.InfoContext(ctx, "identity: member invited", "household_id", sc.HouseholdID, "invite_id", out.Invite.ID,
			"plan", false)
		return out, nil
	}
	planner := s.plannerNow()
	if planner == nil {
		return InviteResult{}, ErrPlannerMissing
	}
	params, err := json.Marshal(plan)
	if err != nil {
		return InviteResult{}, err
	}
	planned, err := planner.Plan(ctx, sc, actions.NewProposal{Kind: KindInvite, Params: params, Origin: actions.OriginUser})
	if err != nil {
		return InviteResult{}, err
	}
	if planned.Risk != actions.RiskC3 || !planned.Shared {
		// The class is the action's and its rows are shared; anything else is a wiring fault, never an invite
		// the others did not see.
		return InviteResult{}, fmt.Errorf("identity: an invite plan is %s, shared=%v", planned.Risk, planned.Shared)
	}
	if planned.Proposal, err = planner.Approve(ctx, sc, planned.ID); err != nil {
		return InviteResult{}, fmt.Errorf("identity: approve the invite plan %s: %w", planned.ID, err)
	}
	s.logger.InfoContext(ctx, "identity: member invited", "household_id", sc.HouseholdID, "proposal_id", planned.ID,
		"plan", true, "approvals_needed", planned.ApprovalsNeeded)
	return InviteResult{Plan: &planned, Token: token}, nil
}

// fromAgent reports whether ctx carries an agent's call (a chat, MCP or schedule run, or an agent's RPC),
// as the actions engine tells it: household administration is a person's, in the app.
func fromAgent(ctx context.Context) bool {
	if _, ok := agenttools.CallerFrom(ctx); ok {
		return true
	}
	_, ok := rpc.CallerFrom(ctx)
	return ok
}

// addressFree refuses an address that has a login on the installation (users.email is unique, so one
// person belongs to one household). The check reads every household's logins as the system role, so only
// the operator's commands ask it (CreateHousehold); a member's invite checks the household's own logins
// (checkInviter), never the installation's.
func (s *Service) addressFree(ctx context.Context, email string) error {
	var taken bool
	err := s.db.AsSystem(ctx, "identity: is an invited address a login already", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, email).Scan(&taken)
	})
	if err != nil {
		return err
	}
	if taken {
		return &ValidationError{Fields: []FieldError{{Field: "email", Message: "already signs in to this installation"}}}
	}
	return nil
}

// inviteLock serialises one household's invites (a second invite of the same address waits for the first).
const inviteLock = "lifeholder.identity.invites:"

func lockInvites(ctx context.Context, tx pgx.Tx, household uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, inviteLock+household.String())
	return err
}

// checkInviter checks in tx that the caller has the owner role and that email is neither a login nor an
// open invite of the household (the caller's scope: users of other households are not visible); it answers
// how many other members the household has.
func (s *Service) checkInviter(ctx context.Context, tx pgx.Tx, sc scope.Scope, email string) (int, error) {
	var role string
	var others int
	var member, open bool
	err := tx.QueryRow(ctx, `SELECT u.role,
			(SELECT count(*) FROM users o WHERE o.household_id = u.household_id AND o.id <> u.id),
			EXISTS (SELECT 1 FROM users o WHERE o.email = $3),
			EXISTS (SELECT 1 FROM household_invites i WHERE i.household_id = u.household_id AND i.email = $3
				AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $4)
		FROM users u WHERE u.id = $1 AND u.household_id = $2`, sc.UserID, sc.HouseholdID, email, s.clock.Now()).
		Scan(&role, &others, &member, &open)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if Role(role) != RoleOwner {
		return 0, ErrOwnerOnly
	}
	switch {
	case member:
		return 0, &ValidationError{Fields: []FieldError{{Field: "email", Message: "is a member of the household already"}}}
	case open:
		return 0, &ValidationError{Fields: []FieldError{{Field: "email", Message: "has an open invite of the household"}}}
	}
	return others, nil
}

// writeInvite inserts the invite of plan in tx as the caller of sc (proposal: the approved plan, uuid.Nil
// when nobody else was asked) and publishes identity.household_updated {invites: changed}.
func (s *Service) writeInvite(ctx context.Context, tx pgx.Tx, sc scope.Scope, plan invitePlan, proposal uuid.UUID) (Invite, error) {
	hash, err := hex.DecodeString(plan.TokenHash)
	if err != nil || len(hash) != sha256.Size {
		return Invite{}, fmt.Errorf("%w: invite token hash", actions.ErrInvalid)
	}
	now := s.clock.Now().UTC().Truncate(time.Microsecond)
	var prop *uuid.UUID
	if proposal != uuid.Nil {
		prop = &proposal
	}
	inv, err := scanInvite(tx.QueryRow(ctx, `INSERT INTO household_invites (id, owner_id, household_id, email, display_name, role,
			token_hash, expires_at, proposal_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+inviteColumns,
		plan.InviteID, sc.UserID, sc.HouseholdID, plan.Email, plan.DisplayName, string(plan.Role), hash,
		now.AddDate(0, 0, plan.Days), prop, now))
	if err != nil {
		return Invite{}, err
	}
	return inv, s.publishHousehold(ctx, tx, sc, map[string]string{PayloadInvites: port.SettingsChanged})
}

// orNil is *id, uuid.Nil for nil.
func orNil(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

const inviteColumns = `id, email, display_name, role, owner_id, proposal_id, created_at, expires_at, accepted_at,
	accepted_by, revoked_at, revoked_by`

func scanInvite(row pgx.Row) (Invite, error) {
	var i Invite
	var role string
	var prop, acceptedBy, revokedBy *uuid.UUID
	if err := row.Scan(&i.ID, &i.Email, &i.DisplayName, &role, &i.InvitedBy, &prop, &i.CreatedAt, &i.ExpiresAt,
		&i.AcceptedAt, &acceptedBy, &i.RevokedAt, &revokedBy); err != nil {
		return Invite{}, err
	}
	i.Role = Role(role)
	i.ProposalID, i.AcceptedBy, i.RevokedBy = orNil(prop), orNil(acceptedBy), orNil(revokedBy)
	return i, nil
}

// MaxListedInvites bounds ListInvites (the newest first).
const MaxListedInvites = 100

// ListInvites is the household's invites, newest first (every member sees them), and the invites whose plans
// wait for the other members.
func (s *Service) ListInvites(ctx context.Context, sc scope.Scope) ([]Invite, []PendingInvite, error) {
	invites := []Invite{}
	pending := []PendingInvite{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+inviteColumns+` FROM household_invites WHERE household_id = $1
			ORDER BY created_at DESC, id LIMIT $2`, sc.HouseholdID, MaxListedInvites)
		if err != nil {
			return err
		}
		if invites, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invite, error) { return scanInvite(r) }); err != nil {
			return err
		}
		pending, err = pendingInvites(ctx, tx)
		return err
	})
	return invites, pending, err
}

// pendingInvites reads the open identity.invite plans the caller sees: their own and the other members'
// (action_shared, every member's copy of a shared plan).
func pendingInvites(ctx context.Context, tx pgx.Tx) ([]PendingInvite, error) {
	rows, err := tx.Query(ctx, `SELECT id, owner_id, diff, created_at, expires_at FROM action_shared
		WHERE action_kind = $1 AND status IN ('proposed', 'approved') AND (expires_at IS NULL OR expires_at > now())
		ORDER BY created_at DESC, id`, KindInvite)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PendingInvite, error) {
		var p PendingInvite
		var diff []actions.DiffRow
		if err := r.Scan(&p.PlanID, &p.InvitedBy, &diff, &p.CreatedAt, &p.ExpiresAt); err != nil {
			return p, err
		}
		for _, d := range diff {
			if d.Field == inviteField {
				p.Email = d.After
			}
		}
		return p, nil
	})
}

// RevokeInvite closes an open invite of the household. Any member revokes (it only takes access away); an
// accepted or revoked invite answers ErrInviteClosed.
func (s *Service) RevokeInvite(ctx context.Context, sc scope.Scope, id uuid.UUID) (Invite, error) {
	var inv Invite
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := scanInvite(tx.QueryRow(ctx, `SELECT `+inviteColumns+` FROM household_invites
			WHERE id = $1 AND household_id = $2 FOR UPDATE`, id, sc.HouseholdID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.AcceptedAt != nil || cur.RevokedAt != nil {
			return ErrInviteClosed
		}
		if inv, err = scanInvite(tx.QueryRow(ctx, `UPDATE household_invites SET revoked_at = $2, revoked_by = $3
			WHERE id = $1 RETURNING `+inviteColumns, id, s.clock.Now(), sc.UserID)); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "identity: invite revoked", "household_id", sc.HouseholdID, "invite_id", id)
		return s.publishHousehold(ctx, tx, sc, map[string]string{PayloadInvites: port.SettingsChanged})
	})
	return inv, err
}

// acceptInviteLock serialises the acceptance of one address (two requests of one first page load).
const acceptInviteLock = "lifeholder.identity.accept:"

// AcceptInvite binds the subject of c, whose verified address is email and which has no login yet, to the
// newest open invite of that address (ADR 0008 §8), in tx (the system role, before a scope exists): it creates
// the household's login (or binds the unbound login `lifeholder household create` made for the address),
// records the acceptance and answers the new member's scope. ok is false when no open invite names the
// address, or when it cannot be accepted (the address signs in elsewhere already, or open invites of two
// households name it): the caller answers httpx.ErrUnknownUser then. The person of the new login is written
// by the caller after tx commits (joined).
func (s *Service) AcceptInvite(ctx context.Context, tx pgx.Tx, c httpx.Claims, email string) (scope.Scope, Invite, bool, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, acceptInviteLock+email); err != nil {
		return scope.Scope{}, Invite{}, false, err
	}
	var sc scope.Scope
	// The first request of the same page load may have accepted it a moment ago.
	err := tx.QueryRow(ctx, `SELECT id, household_id FROM users WHERE oidc_sub = $1`, c.Subject).Scan(&sc.UserID, &sc.HouseholdID)
	if err == nil {
		return sc, Invite{}, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return scope.Scope{}, Invite{}, false, err
	}
	rows, err := tx.Query(ctx, `SELECT id, household_id, role, display_name, expires_at FROM household_invites
		WHERE email = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > $2
		ORDER BY created_at DESC, id`, email, s.clock.Now())
	if err != nil {
		return scope.Scope{}, Invite{}, false, err
	}
	type open struct {
		id, household uuid.UUID
		role, name    string
		expires       time.Time
	}
	invites, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
		var o open
		err := r.Scan(&o.id, &o.household, &o.role, &o.name, &o.expires)
		return o, err
	})
	if err != nil || len(invites) == 0 {
		return scope.Scope{}, Invite{}, false, err
	}
	inv := invites[0]
	for _, o := range invites[1:] {
		if o.household != inv.household {
			s.logger.WarnContext(ctx, "identity: invites of two households name one address; none is accepted",
				"invite_id", inv.id, "other_invite_id", o.id)
			return scope.Scope{}, Invite{}, false, nil
		}
	}
	name := truncateRunes(strings.TrimSpace(c.Name), MaxDisplayName)
	if name == "" {
		name = inv.name
	}
	var existing struct {
		id, household uuid.UUID
		sub           *string
	}
	err = tx.QueryRow(ctx, `SELECT id, household_id, oidc_sub FROM users WHERE email = $1 FOR UPDATE`, email).
		Scan(&existing.id, &existing.household, &existing.sub)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		locale, lerr := s.householdLocale(ctx, tx, inv.household)
		if lerr != nil {
			return scope.Scope{}, Invite{}, false, lerr
		}
		sc.HouseholdID = inv.household
		if err := tx.QueryRow(ctx, `INSERT INTO users (household_id, email, role, locale, oidc_sub, display_name)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, inv.household, email, inv.role, locale, c.Subject, name).
			Scan(&sc.UserID); err != nil {
			return scope.Scope{}, Invite{}, false, err
		}
	case err != nil:
		return scope.Scope{}, Invite{}, false, err
	case existing.household != inv.household || existing.sub != nil:
		// The address signs in to another household, or with another subject: never moved or rebound.
		s.logger.WarnContext(ctx, "identity: an invited address has a login already; the invite is not accepted", "invite_id", inv.id)
		return scope.Scope{}, Invite{}, false, nil
	default:
		// The login `lifeholder household create` made for the household's first owner.
		sc = scope.Scope{UserID: existing.id, HouseholdID: existing.household}
		if _, err := tx.Exec(ctx, `UPDATE users SET oidc_sub = $2,
			display_name = CASE WHEN display_name = '' THEN $3 ELSE display_name END WHERE id = $1`,
			existing.id, c.Subject, name); err != nil {
			return scope.Scope{}, Invite{}, false, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE household_invites SET accepted_at = $2, accepted_by = $3
		WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL`, inv.id, s.clock.Now(), sc.UserID)
	if err != nil {
		return scope.Scope{}, Invite{}, false, err
	}
	if tag.RowsAffected() != 1 {
		return scope.Scope{}, Invite{}, false, ErrInviteClosed
	}
	return sc, Invite{ID: inv.id, Email: email, DisplayName: name, Role: Role(inv.role), ExpiresAt: inv.expires}, true, nil
}

// householdLocale is the language a new member of household starts in (as Seed's): the household's
// default language, else the installation's, as the locale registry offers it.
func (s *Service) householdLocale(ctx context.Context, tx pgx.Tx, household uuid.UUID) (string, error) {
	var stored *string
	if err := tx.QueryRow(ctx, `SELECT locale_default FROM households WHERE id = $1`, household).Scan(&stored); err != nil {
		return "", err
	}
	def := s.cfg.Defaults.Locale
	if stored != nil {
		def = *stored
	}
	return string(s.cfg.Locales.Resolve(i18n.Locale(def))), nil
}

// joined writes the person of a login that joined by invite, in its own scope (the person is its row, as the
// fill writes each login's person), and tells the household's UI: identity.household_updated {persons,
// invites}. A failure is logged: the next start's FillPersons gives the login its person.
func (s *Service) joined(ctx context.Context, sc scope.Scope, inv Invite, email string) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
			VALUES ($1, $2, $1, 'adult', $3) ON CONFLICT (user_id) DO NOTHING`,
			sc.UserID, sc.HouseholdID, personName(inv.DisplayName, email, 1)); err != nil {
			return err
		}
		return s.publishHousehold(ctx, tx, sc, map[string]string{port.PayloadPersons: port.SettingsChanged,
			PayloadInvites: port.SettingsChanged})
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "identity: the person of a member who joined by invite is not written; the next start fills it",
			"user_id", sc.UserID, "error", err)
	}
	s.forgetSettings(sc.HouseholdID)
}
