package mail

import (
	"context"
	"errors"

	"golang.org/x/oauth2"
)

// ErrBadIDToken is what Exchange answers when the provider's token response carries no usable
// identity token (wrong issuer or audience, expired, no verified email).
var ErrBadIDToken = errors.New("mail: Google returned no valid id_token")

// The extension points of the mail account's provider (ADR 0001 §4, roadmap X6). The mail module
// keeps the linked accounts (google_accounts, ADR 0003 §2), the sealed refresh tokens, the signed
// OAuth state with its PKCE verifier, the re-auth flag and the redirect /api/google/callback
// (ADR 0001 §9); a plugin brings the identity provider's protocol (AccountLink) and the mailbox's
// API (MailboxLink). Without an AccountLink linking is off; without a MailboxLink a linked
// account's mail is not read.

// Grant is what a provider's code exchange answers: who the account is and what it granted.
type Grant struct {
	// Subject is the provider's stable id of the account (Google's sub).
	Subject string
	// Email is the account's verified address, lower-cased.
	Email string
	// Scopes are the OAuth scopes granted, as the provider spells them.
	Scopes []string
	// RefreshToken is empty when the provider sent none (a re-link that kept the old one).
	RefreshToken string
}

// AccountProvider is the identity provider of linked accounts: the OAuth protocol, its endpoints
// and the client credentials. It never sees the database or a member's scope.
type AccountProvider interface {
	// AuthCodeURL is the consent URL asking for scopes, with offline access, PKCE (S256 of
	// verifier) and incremental consent; redirectURL is the registered callback.
	AuthCodeURL(redirectURL, state, verifier string, scopes []string) string
	// Exchange swaps an authorisation code for a grant, checking the identity token it carries.
	Exchange(ctx context.Context, redirectURL, code, verifier string) (Grant, error)
	// TokenSource refreshes access tokens from a refresh token. A refresh the provider refuses
	// because the grant is gone (revoked, expired) answers an error wrapping ErrNeedsReauth.
	TokenSource(refreshToken string) oauth2.TokenSource
	// Revoke withdraws a grant at the provider (best effort: the caller only logs a failure).
	Revoke(ctx context.Context, token string) error
}

// AccountLink is an account provider a plugin contributes (the google plugin). Provider is its id;
// mail takes one at most.
type AccountLink struct {
	Provider string
	API      AccountProvider
}
