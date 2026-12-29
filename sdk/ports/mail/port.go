// Package mail is mail's published port: the readers of mail-derived signals, the mail signals a
// pack contributes (Signal), and the extension points of the account's identity provider and
// mailbox (AccountLink, MailboxLink).
//
// What other modules may import from mail (§9.7): access to the caller's linked
// Google account for the Drive and Calendar integrations, without depending on mail's internals.
// The mail module owns the Google connection (OAuth linking, sealed refresh token, re-auth state).
//
// Its declarations moved here from internal/mail/port (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package mail

import (
	"context"
	"errors"

	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Capability is one Google API the household member granted access to (incremental consent).
type Capability string

const (
	// CapGmail: gmail.modify (read, label, archive; never send, draft, trash or filters).
	CapGmail Capability = "gmail"
	// CapDrive: drive.readonly (the scanner folder watcher).
	CapDrive Capability = "drive"
	// CapCalendar: calendar.events.readonly + calendar.app.created (workday classification and the
	// dedicated "Lifeholder" calendar).
	CapCalendar Capability = "calendar"
)

// Errors returned by GoogleTokens.TokenSource, and by the token source's Token method once Google
// rejects the stored refresh token.
var (
	// ErrNotLinked: the user has not connected a Google account.
	ErrNotLinked = errors.New("google: no linked account")
	// ErrMissingScope: the account is linked but the capability was never granted.
	ErrMissingScope = errors.New("google: capability not granted")
	// ErrNeedsReauth: Google revoked the grant (invalid_grant); the user must reconnect in Settings.
	ErrNeedsReauth = errors.New("google: account needs re-authorisation")
)

// GoogleTokens hands out OAuth token sources for the caller's own Google account. s is the account
// owner's scope (a request or a scoped job); there is no way to obtain the spouse's tokens.
type GoogleTokens interface {
	TokenSource(ctx context.Context, s scope.Scope, need Capability) (oauth2.TokenSource, error)
}
