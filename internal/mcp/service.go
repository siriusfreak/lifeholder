package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is what the module needs from db.DB: scoped transactions, plus the system path that resolves
// a bearer token to its owner before a scope exists.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Errors the HTTP layer maps to problems.
var (
	ErrInvalid      = errors.New("mcp: invalid input")
	ErrNotFound     = errors.New("mcp: token not found")
	ErrTooMany      = errors.New("mcp: too many active tokens")
	ErrUnauthorized = errors.New("mcp: invalid or revoked token")
	// ErrBlocked: a valid OAuth token of a client the owner turned off for themselves (§9.70).
	ErrBlocked = errors.New("mcp: this client is turned off for the member")
)

// Token kinds (mcp_tokens.kind).
const (
	// KindPersonal is a personal bearer token (lhmcp_…), shown once, stored as a hash.
	KindPersonal = "personal"
	// KindOAuth is one member's permissions for one OAuth client (azp): no secret, created on the
	// first OAuth call (§9.70).
	KindOAuth = "oauth"
)

const (
	// TokenPrefix marks lifeholder MCP tokens, so a leaked one is recognisable (secret scanners).
	TokenPrefix = "lhmcp_"
	// MaxActiveTokens per person.
	MaxActiveTokens = 10
	maxNameRunes    = 80
	hintLen         = 4
	// lastUsedEvery bounds the writes of last_used_at to one per token and minute.
	lastUsedEvery = time.Minute
)

// Token is one personal access token as its owner sees it; the secret is never kept.
type Token struct {
	ID         uuid.UUID
	Kind       string // KindPersonal or KindOAuth
	ClientID   string // the OAuth client (azp) of a KindOAuth row
	Name       string
	Hint       string
	AllowMail  bool
	AllowWrite bool
	// Scopes are the token's rights (AGENT-FIRST §3.5), canonical order; AllowMail and AllowWrite
	// are their REST view (mail:read:self; any of records:plan, records:apply, jobs:run).
	Scopes []string
	// Mode is agenttools.ModeInteractive or ModeAutonomous.
	Mode string
	// Mask is what the server hides in the token's tool results (agenttools.MaskClasses).
	Mask       []string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// Principal is who a valid bearer token acts for.
type Principal struct {
	Scope     scope.Scope
	TokenID   uuid.UUID
	AllowMail bool
	// AllowWrite serves the correction (plan_*) and operator tools (§9.67).
	AllowWrite bool
	// MailTainted: the token may read mail now or could once (mcp_tokens.mail_tainted_at): its
	// agent sessions are mail-tainted for good.
	MailTainted bool
	// Label is the token's name, the client label of its sessions.
	Label string
	// Scopes are the token's scopes (mcp_tokens.scopes); Mode its mode.
	Scopes []string
	Mode   string
	// Mask is what the server hides in the token's tool results (mcp_tokens.mask).
	Mask []string
}

// Has reports whether the principal's token holds scope sc. A principal without scopes (built
// before tokens had them) holds what AllowWrite and AllowMail stand for.
func (p Principal) Has(sc string) bool {
	if p.Scopes == nil {
		return slices.Contains(fromFlags(p.AllowMail, p.AllowWrite), sc)
	}
	return slices.Contains(p.Scopes, sc)
}

// Access is what a token may do beyond reading the owner's non-mail records.
type Access struct {
	Mail  bool // the owner's own mail (§9.11)
	Write bool // plan and apply corrections, retry and run jobs (§9.67)
	// Scopes, when set, are the token's scopes instead of what Mail and Write stand for
	// (records:read is always added; mail:read:self only through Mail).
	Scopes []string
	// Mode is agenttools.ModeInteractive (default) or ModeAutonomous.
	Mode string
	// Mask is what to hide in the token's results; nil: agenttools.DefaultMask.
	Mask *[]string
}

// Service manages tokens, resolves bearer tokens and audits tool calls.
type Service struct {
	db    DB
	pub   events.Publisher
	clock clock.Clock
}

// NewService builds the use cases.
func NewService(d DB, pub events.Publisher, c clock.Clock) *Service {
	if c == nil {
		c = clock.System{}
	}
	return &Service{db: d, pub: pub, clock: c}
}

// hashToken is the stored form of a token. A plain SHA-256 is enough: the token carries 256 random
// bits, so there is nothing to brute-force that a slow hash would protect.
func hashToken(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func newSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Create makes a token for the caller and returns it with its secret, the only time the secret is
// available.
func (s *Service) Create(ctx context.Context, sc scope.Scope, name string, access Access) (Token, string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return Token{}, "", fmt.Errorf("%w: name must be 1..%d characters", ErrInvalid, maxNameRunes)
	}
	secret, err := newSecret()
	if err != nil {
		return Token{}, "", err
	}
	scopes, err := accessScopes(access)
	if err != nil {
		return Token{}, "", err
	}
	mode, err := checkMode(access.Mode)
	if err != nil {
		return Token{}, "", err
	}
	mask := agenttools.DefaultMask
	if access.Mask != nil {
		var ok bool
		if mask, ok = agenttools.CanonicalMask(*access.Mask); !ok {
			return Token{}, "", fmt.Errorf("%w: unknown masking class", ErrInvalid)
		}
	}
	t := Token{Kind: KindPersonal, Name: name, Hint: secret[len(secret)-hintLen:], Scopes: scopes, Mode: mode, Mask: mask}
	t.AllowMail, t.AllowWrite = flags(scopes)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// Serialises concurrent creates of one person, so the cap holds.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('mcp_tokens:' || $1::text, 0))`, sc.UserID); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE owner_id = $1 AND kind = 'personal' AND revoked_at IS NULL`,
			sc.UserID).Scan(&active); err != nil {
			return err
		}
		if active >= MaxActiveTokens {
			return ErrTooMany
		}
		if err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint, allow_mail, allow_write,
				scopes, mode, mask, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id, created_at`,
			sc.UserID, sc.HouseholdID, t.Name, hashToken(secret), t.Hint, t.AllowMail, t.AllowWrite, t.Scopes, t.Mode,
			t.Mask, s.clock.Now()).Scan(&t.ID, &t.CreatedAt); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, t.ID, KindTokenCreated, writePayload(t.AllowWrite))
	})
	if err != nil {
		return Token{}, "", err
	}
	return t, secret, nil
}

// List returns the caller's tokens, newest first, revoked ones included.
func (s *Service) List(ctx context.Context, sc scope.Scope) ([]Token, error) {
	out := []Token{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+tokenColumns+`
			FROM mcp_tokens WHERE owner_id = $1 ORDER BY created_at DESC, id`, sc.UserID)
		if err != nil {
			return err
		}
		ts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Token, error) { return scanToken(r) })
		out = append(out, ts...)
		return err
	})
	return out, err
}

const tokenColumns = `id, kind, COALESCE(client_id, ''), name, hint, allow_mail, allow_write, scopes, mode, mask, created_at,
	last_used_at, revoked_at`

func scanToken(r pgx.Row) (Token, error) {
	var t Token
	err := r.Scan(&t.ID, &t.Kind, &t.ClientID, &t.Name, &t.Hint, &t.AllowMail, &t.AllowWrite, &t.Scopes, &t.Mode, &t.Mask, &t.CreatedAt,
		&t.LastUsedAt, &t.RevokedAt)
	t.Scopes = canonicalScopes(t.Scopes)
	t.Mask, _ = agenttools.CanonicalMask(t.Mask)
	return t, err
}

func writePayload(allowWrite bool) map[string]string {
	if !allowWrite {
		return nil
	}
	return map[string]string{"allow_write": "true"}
}

// Patch is what the owner changes on a token; nil fields stay.
type Patch struct {
	// AllowWrite true adds records:plan, records:apply and jobs:run; false removes them.
	AllowWrite *bool
	// AllowMail adds or removes mail:read:self (an OAuth row only).
	AllowMail *bool
	// Scopes replace the token's scopes (records:read is kept; mail:read:self only through
	// AllowMail, so a personal token's mail access stays what it was created with).
	Scopes *[]string
	// Mode is agenttools.ModeInteractive or ModeAutonomous.
	Mode *string
	// Mask replaces what is hidden in the token's results (an empty list hides nothing).
	Mask *[]string
	// Enabled true lets a blocked OAuth client in again (§9.70); false is the same as Revoke. A
	// revoked personal token cannot be enabled again (its secret may have leaked).
	Enabled *bool
}

// SetAllowWrite turns the write tools of the caller's own token on or off (§9.67).
func (s *Service) SetAllowWrite(ctx context.Context, sc scope.Scope, id uuid.UUID, allow bool) (Token, error) {
	return s.Update(ctx, sc, id, Patch{AllowWrite: &allow})
}

// Update changes the caller's own token (§9.67, §9.70). Only the owner, through the app's session,
// changes it; a revoked personal token is not found, a blocked OAuth row only accepts Enabled. The
// next MCP request already sees the new values (they are read per request).
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Token, error) {
	if p.AllowWrite == nil && p.AllowMail == nil && p.Enabled == nil && p.Scopes == nil && p.Mode == nil && p.Mask == nil {
		return Token{}, fmt.Errorf("%w: nothing to change", ErrInvalid)
	}
	if p.Mode != nil {
		if _, err := checkMode(*p.Mode); err != nil || *p.Mode == "" {
			return Token{}, fmt.Errorf("%w: mode is interactive or autonomous", ErrInvalid)
		}
	}
	var t Token
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := scanToken(tx.QueryRow(ctx, `SELECT `+tokenColumns+` FROM mcp_tokens WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
			id, sc.UserID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		revoked := cur.RevokedAt != nil
		enable := p.Enabled != nil && *p.Enabled
		if revoked && (cur.Kind != KindOAuth || !enable) {
			return ErrNotFound
		}
		// A personal token's mail access is chosen when it is created (§9.26) and stays; an OAuth
		// row, created read-only, gets it here (§9.70).
		if p.AllowMail != nil && cur.Kind != KindOAuth && *p.AllowMail != cur.AllowMail {
			return fmt.Errorf("%w: a personal token's mail access is fixed at creation", ErrInvalid)
		}
		scopes, err := patchScopes(cur, p)
		if err != nil {
			return err
		}
		mode := cur.Mode
		if p.Mode != nil {
			mode = *p.Mode
		}
		mask := cur.Mask
		if p.Mask != nil {
			var ok bool
			if mask, ok = agenttools.CanonicalMask(*p.Mask); !ok {
				return fmt.Errorf("%w: unknown masking class", ErrInvalid)
			}
		}
		mail, write := flags(scopes)
		var revokedAt *time.Time
		if p.Enabled != nil && !*p.Enabled {
			now := s.clock.Now()
			revokedAt = &now
		}
		t, err = scanToken(tx.QueryRow(ctx, `UPDATE mcp_tokens SET allow_write = $3, allow_mail = $4, revoked_at = $5, scopes = $6,
			mode = $7, mask = $8 WHERE id = $1 AND owner_id = $2 RETURNING `+tokenColumns, id, sc.UserID, write, mail, revokedAt, scopes, mode,
			mask))
		if err != nil {
			return err
		}
		if revokedAt != nil {
			return s.publish(ctx, tx, sc, id, KindTokenRevoked, nil)
		}
		payload := map[string]string{}
		if p.AllowWrite != nil {
			payload["allow_write"] = strconv.FormatBool(write)
		}
		if p.AllowMail != nil {
			payload["allow_mail"] = strconv.FormatBool(mail)
		}
		if p.Scopes != nil {
			payload["scopes"] = strings.Join(scopes, " ")
		}
		if p.Mode != nil {
			payload["mode"] = mode
		}
		if p.Mask != nil {
			payload["mask"] = strings.Join(mask, " ")
		}
		if revoked {
			payload["enabled"] = "true"
		}
		return s.publish(ctx, tx, sc, id, KindTokenUpdated, payload)
	})
	return t, err
}

// Revoke ends a token of the caller; revoking it again is a no-op. Another person's token is not
// found (RLS).
func (s *Service) Revoke(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = $2 WHERE id = $1 AND owner_id = $3 AND revoked_at IS NULL`,
			id, s.clock.Now(), sc.UserID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mcp_tokens WHERE id = $1 AND owner_id = $2)`,
				id, sc.UserID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrNotFound
			}
			return nil
		}
		return s.publish(ctx, tx, sc, id, KindTokenRevoked, nil)
	})
}

// Authenticate resolves a bearer token. The system role finds the row by the token's hash and
// reads only its ids (§9.1); whether it may read mail is read in the owner's own scope, where the
// token is checked again (a revoke racing this request wins).
func (s *Service) Authenticate(ctx context.Context, secret string) (Principal, error) {
	if !strings.HasPrefix(secret, TokenPrefix) || len(secret) > 128 {
		return Principal{}, ErrUnauthorized
	}
	hash := hashToken(secret)
	var p Principal
	err := s.db.AsSystem(ctx, "mcp: resolve bearer token", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, owner_id, household_id FROM mcp_tokens WHERE token_hash = $1 AND revoked_at IS NULL`,
			hash).Scan(&p.TokenID, &p.Scope.UserID, &p.Scope.HouseholdID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	if err != nil {
		return Principal{}, err
	}
	now := s.clock.Now()
	err = s.db.InScope(ctx, p.Scope, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT allow_mail, allow_write, mail_tainted_at IS NOT NULL, name, scopes, mode, mask FROM mcp_tokens
			WHERE id = $1 AND owner_id = $2 AND revoked_at IS NULL`,
			p.TokenID, p.Scope.UserID).Scan(&p.AllowMail, &p.AllowWrite, &p.MailTainted, &p.Label, &p.Scopes, &p.Mode, &p.Mask); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = $2
			WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`, p.TokenID, now, now.Add(-lastUsedEvery))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	if err != nil {
		return Principal{}, err
	}
	return p, nil
}

// AuthenticateOAuth resolves a verified OAuth access token of clientID (its azp) for the member sc
// (bound by sub, §9.70) to the member's row for that client, creating it read-only on the first
// call (named after the client; the app shows it as «Claude Code (OAuth)»). A row the owner blocked
// is ErrBlocked. Everything runs in the member's own scope.
func (s *Service) AuthenticateOAuth(ctx context.Context, sc scope.Scope, clientID string) (Principal, error) {
	if !sc.Valid() || clientID == "" || utf8.RuneCountInString(clientID) > maxNameRunes {
		return Principal{}, ErrUnauthorized
	}
	now := s.clock.Now()
	p := Principal{Scope: sc}
	var revokedAt *time.Time
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var created uuid.UUID
		// Masked like a new personal token (agenttools.DefaultMask) until the owner chooses.
		err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, kind, client_id, name, hint, created_at, mask)
			VALUES ($1, $2, 'oauth', $3, $4, '', $5, $6)
			ON CONFLICT (owner_id, client_id) WHERE kind = 'oauth' DO NOTHING RETURNING id`,
			sc.UserID, sc.HouseholdID, clientID, clientID, now, agenttools.DefaultMask).Scan(&created)
		switch {
		case err == nil:
			if err := s.publish(ctx, tx, sc, created, KindTokenCreated, map[string]string{"kind": KindOAuth}); err != nil {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id, allow_mail, allow_write, revoked_at, mail_tainted_at IS NOT NULL, name, scopes, mode, mask
			FROM mcp_tokens WHERE owner_id = $1 AND kind = 'oauth' AND client_id = $2`, sc.UserID, clientID).
			Scan(&p.TokenID, &p.AllowMail, &p.AllowWrite, &revokedAt, &p.MailTainted, &p.Label, &p.Scopes, &p.Mode, &p.Mask); err != nil {
			return err
		}
		if revokedAt != nil {
			return ErrBlocked
		}
		_, err = tx.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = $2
			WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`, p.TokenID, now, now.Add(-lastUsedEvery))
		return err
	})
	if err != nil {
		return Principal{}, err
	}
	return p, nil
}

// MemberNames are the display names of the household's other members, which a token masking
// member_name hides in its results. Read in the member's own scope.
func (s *Service) MemberNames(ctx context.Context, sc scope.Scope) ([]string, error) {
	var out []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT display_name FROM users WHERE household_id = $1 AND id <> $2 AND display_name <> ''`,
			sc.HouseholdID, sc.UserID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out, err
}

// CallRecord is the audit payload of one tool call: the tool's name and, for the write tools, the
// ids it acts on (proposals, River jobs, a trigger name). Never arguments' content or results.
type CallRecord struct {
	Tool        string   `json:"tool"`
	ProposalIDs []string `json:"proposal_ids,omitempty"`
	JobIDs      []int64  `json:"job_ids,omitempty"`
	Trigger     string   `json:"trigger,omitempty"`
}

// RecordCall audits one tool call: event mcp.tool_called on the token, private to its owner.
func (s *Service) RecordCall(ctx context.Context, p Principal, rec CallRecord) error {
	return s.db.InScope(ctx, p.Scope, func(tx pgx.Tx) error {
		return s.publish(ctx, tx, p.Scope, p.TokenID, KindToolCalled, rec)
	})
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, token uuid.UUID, kind string, payload any) error {
	var raw json.RawMessage
	if m, ok := payload.(map[string]string); ok && m == nil {
		payload = nil
	}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.pub.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SubjectToken, SubjectID: token,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: raw, Origin: "user"})
}
