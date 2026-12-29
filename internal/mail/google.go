package mail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Sealer is the part of crypto.Sealer the module needs.
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// BlobDeleter removes purged .eml objects.
type BlobDeleter interface {
	Delete(ctx context.Context, key uuid.UUID) error
}

// Derived is implemented (and wired in main) by modules holding rows derived from emails, such as
// search chunks: disconnecting a Google account purges them in the same transaction (§9.5).
type Derived interface {
	DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error
}

// Google owns the Google connection: OAuth linking with incremental scopes, the sealed refresh
// token, re-auth state, and token sources for Gmail, Drive and Calendar (port.GoogleTokens). The
// identity provider's protocol (consent URL, code exchange, refresh, revocation) is a plugin's
// since R2 wave 6 (plugins/google, port.AccountLink, bound in Bind with UseAccountProvider):
// without one, linking is off (ErrNotConfigured) and no token source is handed out.
type Google struct {
	db        DB
	sealer    Sealer
	redirect  string
	states    stateSigner
	publisher events.Publisher
	jobs      Inserter
	blobs     BlobDeleter
	derived   []Derived
	now       func() time.Time
	logger    *slog.Logger

	pmu      sync.RWMutex
	provider port.AccountProvider

	mu    sync.Mutex
	cache map[uuid.UUID]cachedSource
}

var _ port.GoogleTokens = (*Google)(nil)

type cachedSource struct {
	sealed string
	ts     oauth2.TokenSource
}

// GoogleDeps are the Google service's ports.
type GoogleDeps struct {
	DB        DB
	Sealer    Sealer
	Publisher events.Publisher
	Jobs      Inserter
	Blobs     BlobDeleter
	Derived   []Derived
	// Provider is the identity provider; nil until UseProvider binds the plugin's.
	Provider port.AccountProvider
	Now      func() time.Time
	Logger   *slog.Logger
}

// NewGoogle builds the service.
func NewGoogle(cfg Config, d GoogleDeps) *Google {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Google{db: d.DB, sealer: d.Sealer, redirect: cfg.RedirectURL, states: stateSigner{key: cfg.StateKey, now: d.Now},
		publisher: d.Publisher, jobs: d.Jobs, blobs: d.Blobs, derived: d.Derived, provider: d.Provider, now: d.Now,
		logger: d.Logger, cache: map[uuid.UUID]cachedSource{}}
}

// UseProvider binds the identity provider (the composition root, in Bind). Token sources handed
// out before keep their provider; none is handed out without one.
func (g *Google) UseProvider(p port.AccountProvider) {
	g.pmu.Lock()
	defer g.pmu.Unlock()
	g.provider = p
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.cache)
}

func (g *Google) accountProvider() port.AccountProvider {
	g.pmu.RLock()
	defer g.pmu.RUnlock()
	return g.provider
}

func sealAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "google_accounts", RowID: id.String(), OwnerID: owner, Purpose: "refresh_token"}
}

// ConnectURL returns Google's consent URL for caps, with a state bound to s.
func (g *Google) ConnectURL(_ context.Context, s scope.Scope, caps []port.Capability) (string, error) {
	p := g.accountProvider()
	if p == nil {
		return "", ErrNotConfigured
	}
	if len(caps) == 0 {
		return "", fmt.Errorf("%w: no capability requested", ErrInvalid)
	}
	state, st, err := g.states.Sign(s, caps)
	if err != nil {
		return "", err
	}
	return p.AuthCodeURL(g.redirect, state, g.states.Verifier(st), scopesFor(caps)), nil
}

// LinkResult is the outcome of a callback.
type LinkResult struct {
	Account Account
	// Missing lists requested capabilities the user unticked on the consent screen.
	Missing []port.Capability
}

// Callback finishes a link: the state must be valid, unexpired and the caller's own; the code is
// exchanged with the PKCE verifier; the id_token names the Google account, which must not be
// linked to the other household member.
func (g *Google) Callback(ctx context.Context, s scope.Scope, code, state, oauthError string) (LinkResult, error) {
	p := g.accountProvider()
	if p == nil {
		return LinkResult{}, ErrNotConfigured
	}
	st, err := g.states.Verify(state, s)
	if err != nil {
		return LinkResult{}, err
	}
	if oauthError != "" {
		return LinkResult{}, ErrConsentDenied
	}
	if code == "" {
		return LinkResult{}, fmt.Errorf("%w: missing code", ErrInvalid)
	}
	grant, err := p.Exchange(ctx, g.redirect, code, g.states.Verifier(st))
	if err != nil {
		return LinkResult{}, err
	}
	granted := slices.Clone(grant.Scopes)

	var res LinkResult
	err = g.db.InScope(ctx, s, func(tx pgx.Tx) error {
		existing, err := ownAccount(ctx, tx, true)
		switch {
		case errors.Is(err, ErrNotFound):
			if grant.RefreshToken == "" {
				return fmt.Errorf("%w: Google returned no refresh token", ErrInvalid)
			}
			id := uuid.New()
			sealed, err := g.sealer.Seal([]byte(grant.RefreshToken), sealAD(id, s.UserID))
			if err != nil {
				return err
			}
			if err := insertAccount(ctx, tx, s, id, grant.Subject, grant.Email, granted, sealed); err != nil {
				return err
			}
		case err != nil:
			return err
		case existing.GoogleSub != grant.Subject:
			return ErrDifferentAccount
		default:
			sealed := existing.SealedRefresh
			if grant.RefreshToken != "" {
				if sealed, err = g.sealer.Seal([]byte(grant.RefreshToken), sealAD(existing.ID, s.UserID)); err != nil {
					return err
				}
			}
			// include_granted_scopes: the answer lists everything granted so far; keep old ones
			// if a provider ever answers with the new scopes only.
			merged := slices.Clone(existing.Scopes)
			for _, sc := range granted {
				if !slices.Contains(merged, sc) {
					merged = append(merged, sc)
				}
			}
			granted = merged
			if err := relinkAccount(ctx, tx, existing.ID, grant.Email, granted, sealed); err != nil {
				return err
			}
		}
		acc, err := ownAccount(ctx, tx, false)
		if err != nil {
			return err
		}
		res.Account = acc
		if err := publish(ctx, g.publisher, tx, KindGoogleLinked, SubjectGoogleAccount, acc.ID, s, scope.Private, "user", nil); err != nil {
			return err
		}
		if hasCapability(acc.Scopes, port.CapGmail) && acc.Status == AccountActive {
			_, err = g.jobs.InsertTx(ctx, tx, SyncAccountArgs{ScopedArgs: jobs.Scoped(s), AccountID: acc.ID}, nil)
		}
		return err
	})
	if err != nil {
		return LinkResult{}, err
	}
	g.forget(res.Account.ID)
	for _, c := range st.Caps {
		if !hasCapability(res.Account.Scopes, c) {
			res.Missing = append(res.Missing, c)
		}
	}
	return res, nil
}

// Status returns the caller's account (ErrNotFound when none is linked).
func (g *Google) Status(ctx context.Context, s scope.Scope) (Account, error) {
	var acc Account
	err := g.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		acc, err = ownAccount(ctx, tx, false)
		return err
	})
	return acc, err
}

// Configured reports whether linking is possible at all (an identity provider is bound).
func (g *Google) Configured() bool { return g.accountProvider() != nil }

// Disconnect unlinks the caller's account and purges its mail, attachments' rows, derived rows
// (search chunks) and .eml blobs (§9.5). Extracted entities stay, detached from their email.
// The grant is revoked at Google on a best-effort basis.
func (g *Google) Disconnect(ctx context.Context, s scope.Scope) error {
	var blobs []uuid.UUID
	var refresh string
	var accountID uuid.UUID
	err := g.db.InScope(ctx, s, func(tx pgx.Tx) error {
		acc, err := ownAccount(ctx, tx, true)
		if err != nil {
			return err
		}
		accountID = acc.ID
		if pt, err := g.sealer.Open(acc.SealedRefresh, sealAD(acc.ID, acc.OwnerID)); err == nil {
			refresh = string(pt)
		}
		var emails []uuid.UUID
		blobs, emails, err = deleteAccount(ctx, tx, acc.ID)
		if err != nil {
			return err
		}
		for _, d := range g.derived {
			for _, id := range emails {
				if err := d.DeleteSubject(ctx, tx, SubjectEmail, id); err != nil {
					return err
				}
			}
		}
		return publish(ctx, g.publisher, tx, KindGoogleUnlinked, SubjectGoogleAccount, acc.ID, s, scope.Private, "user", nil)
	})
	if err != nil {
		return err
	}
	g.forget(accountID)
	purge := context.WithoutCancel(ctx)
	for _, key := range blobs {
		if err := g.blobs.Delete(purge, key); err != nil {
			g.logger.WarnContext(ctx, "mail: purged email blob not deleted", "blob_key", key, "error", err)
		}
	}
	if p := g.accountProvider(); refresh != "" && p != nil {
		g.revoke(purge, p, refresh)
	}
	return nil
}

func (g *Google) revoke(ctx context.Context, p port.AccountProvider, token string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.Revoke(ctx, token); err != nil {
		g.logger.WarnContext(ctx, "mail: Google token revocation failed", "error_class", fmt.Sprintf("%T", err))
	}
}

// TokenSource implements port.GoogleTokens for the caller's own account.
func (g *Google) TokenSource(ctx context.Context, s scope.Scope, need port.Capability) (oauth2.TokenSource, error) {
	if _, ok := capabilityScopes[need]; !ok {
		return nil, fmt.Errorf("%w: unknown capability %q", ErrInvalid, need)
	}
	acc, err := g.Status(ctx, s)
	if errors.Is(err, ErrNotFound) {
		return nil, port.ErrNotLinked
	}
	if err != nil {
		return nil, err
	}
	return g.sourceFor(s, acc, need)
}

// sourceFor checks the account's state and returns a cached refreshing token source for it.
func (g *Google) sourceFor(s scope.Scope, acc Account, need port.Capability) (oauth2.TokenSource, error) {
	if acc.Status == AccountNeedsReauth {
		return nil, port.ErrNeedsReauth
	}
	if !hasCapability(acc.Scopes, need) {
		return nil, port.ErrMissingScope
	}
	p := g.accountProvider()
	if p == nil {
		return nil, jobs.Safe("google: no identity provider is enabled", ErrNotConfigured)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.cache[acc.ID]; ok && c.sealed == acc.SealedRefresh {
		return c.ts, nil
	}
	pt, err := g.sealer.Open(acc.SealedRefresh, sealAD(acc.ID, acc.OwnerID))
	if err != nil {
		return nil, jobs.Safe("google: refresh token cannot be opened", err)
	}
	gs := &guardedSource{g: g, s: s, accountID: acc.ID, refresh: string(pt)}
	gs.src = p.TokenSource(gs.refresh)
	ts := oauth2.ReuseTokenSourceWithExpiry(nil, gs, time.Minute)
	g.cache[acc.ID] = cachedSource{sealed: acc.SealedRefresh, ts: ts}
	return ts, nil
}

func (g *Google) forget(id uuid.UUID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.cache, id)
}

// guardedSource turns Google's invalid_grant into needs_reauth (flag, event, banner) and keeps a
// rotated refresh token, sealed, if Google ever sends one.
type guardedSource struct {
	g         *Google
	s         scope.Scope
	accountID uuid.UUID
	src       oauth2.TokenSource

	mu      sync.Mutex
	refresh string
}

func (t *guardedSource) Token() (*oauth2.Token, error) {
	tok, err := t.src.Token()
	if err != nil {
		if errors.Is(err, port.ErrNeedsReauth) {
			t.g.forget(t.accountID)
			if merr := t.g.markReauth(t.s, t.accountID); merr != nil {
				t.g.logger.Warn("mail: could not flag google account for re-auth", "account_id", t.accountID, "error", merr)
			}
			return nil, port.ErrNeedsReauth
		}
		return nil, jobs.Safe("google: token refresh failed", err)
	}
	t.mu.Lock()
	rotated := tok.RefreshToken != "" && tok.RefreshToken != t.refresh
	if rotated {
		t.refresh = tok.RefreshToken
	}
	t.mu.Unlock()
	if rotated {
		if err := t.g.storeRotated(t.s, t.accountID, tok.RefreshToken); err != nil {
			t.g.logger.Warn("mail: rotated refresh token not stored", "account_id", t.accountID, "error", err)
		}
	}
	return tok, nil
}

// markReauth flags the account and publishes google.needs_reauth once per revocation.
func (g *Google) markReauth(s scope.Scope, id uuid.UUID) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return g.db.InScope(ctx, s, func(tx pgx.Tx) error {
		changed, err := markNeedsReauth(ctx, tx, id)
		if err != nil || !changed {
			return err
		}
		return publish(ctx, g.publisher, tx, KindGoogleNeedsReauth, SubjectGoogleAccount, id, s, scope.Private, "system", nil)
	})
}

func (g *Google) storeRotated(s scope.Scope, id uuid.UUID, refresh string) error {
	sealed, err := g.sealer.Seal([]byte(refresh), sealAD(id, s.UserID))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := g.db.InScope(ctx, s, func(tx pgx.Tx) error { return setRefreshToken(ctx, tx, id, sealed) }); err != nil {
		return err
	}
	// The cached source already uses the new token; keep it under the new sealed value.
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.cache[id]; ok {
		g.cache[id] = cachedSource{sealed: sealed, ts: c.ts}
	}
	return nil
}
