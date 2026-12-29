package mail

import (
	"context"
	"errors"
	"sync"

	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// The mailbox API is a plugin's since R2 wave 6 (plugins/gmail, roadmap X6): it contributes a
// port.MailboxLink, which the composition root hands to the module in Bind (Module.UseMailbox).
// The names below keep the module's own spelling of the port's types.

// Gmail is the module's whole view of the mailbox API (port.Mailbox).
type Gmail = port.Mailbox

// RawMessage is one message in format=RAW.
type RawMessage = port.RawMessage

// Label is a mailbox label.
type Label = port.Label

// GmailFactory opens a mailbox client authorised by ts.
type GmailFactory = port.MailboxFactory

// Gmail errors the sync distinguishes.
var (
	ErrHistoryGone = port.ErrHistoryGone
	ErrMessageGone = port.ErrMessageGone
)

// ErrNoMailbox answers a mailbox read while no mailbox plugin is built (LIFEHOLDER_DISABLE=gmail):
// a sync skips the account as it skips one that needs re-auth (no job failure), an inbox action
// fails; linking and the stored mail are untouched.
var ErrNoMailbox = errors.New("mail: no mailbox provider is enabled")

// mailboxes holds the mailbox the composition root hands over in Bind; until then, and without
// one, opening a mailbox answers ErrNoMailbox.
type mailboxes struct {
	mu   sync.RWMutex
	link port.MailboxLink
}

func (b *mailboxes) set(l port.MailboxLink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.link = l
}

func (b *mailboxes) get() port.MailboxLink {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.link
}

// open implements GmailFactory over the bound mailbox.
func (b *mailboxes) open(ctx context.Context, ts oauth2.TokenSource) (Gmail, error) {
	l := b.get()
	if l.Open == nil {
		return nil, ErrNoMailbox
	}
	return l.Open(ctx, ts)
}

// provider is the emails.provider value of the bound mailbox ("gmail" while none is bound: the
// column's default, the only provider there is).
func (b *mailboxes) provider() string {
	if p := b.get().Provider; p != "" {
		return p
	}
	return DefaultMailProvider
}

// DefaultMailProvider is emails.provider of every mail read before providers were plugins.
const DefaultMailProvider = "gmail"
