package mail

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// The providers of the module's Google connection (roadmap X6): the identity provider and the
// mailbox API are plugins (plugins/google, plugins/gmail) that contribute a port.AccountLink and
// a port.MailboxLink; the composition root hands them over in Bind, one of each at most.

// UseAccountProvider binds the identity provider; none leaves linking off (ErrNotConfigured).
func (m *Module) UseAccountProvider(links ...port.AccountLink) error {
	switch len(links) {
	case 0:
		return nil
	case 1:
		if links[0].API == nil {
			return errors.New("mail: account provider " + links[0].Provider + " without an API")
		}
		m.google.UseProvider(links[0].API)
		return nil
	}
	return fmt.Errorf("mail: account providers %s and %s; one at most", links[0].Provider, links[1].Provider)
}

// providerShape is the check emails_provider_shape (migration 20270204210000): a provider id the
// column refuses stops the start, not every sync.
var providerShape = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// UseMailbox binds the mailbox API; none leaves linked accounts' mail unread (the sync skips them).
func (m *Module) UseMailbox(links ...port.MailboxLink) error {
	switch len(links) {
	case 0:
		return nil
	case 1:
		if links[0].Open == nil || !providerShape.MatchString(links[0].Provider) {
			return fmt.Errorf("mail: mailbox %q without a provider id (%s) or an opener", links[0].Provider, providerShape)
		}
		m.boxes.set(links[0])
		return nil
	}
	return fmt.Errorf("mail: mailboxes %s and %s; one at most", links[0].Provider, links[1].Provider)
}

// LinkingConfigured reports whether a member can link an account (an identity provider is bound).
func (m *Module) LinkingConfigured() bool { return m.google.Configured() }
