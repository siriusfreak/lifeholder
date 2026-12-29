package mail

import (
	"context"
	"testing"

	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// A mailbox whose provider id emails_provider_shape refuses stops the start, not every sync.
func TestUseMailboxProviderShape(t *testing.T) {
	open := func(context.Context, oauth2.TokenSource) (port.Mailbox, error) { return nil, nil }
	for _, p := range []string{"", "Gmail", "g-mail", "1mail"} {
		m := &Module{boxes: &mailboxes{}}
		if err := m.UseMailbox(port.MailboxLink{Provider: p, Open: open}); err == nil {
			t.Errorf("provider %q accepted", p)
		}
	}
	m := &Module{boxes: &mailboxes{}}
	if err := m.UseMailbox(port.MailboxLink{Provider: "gmail", Open: open}); err != nil {
		t.Fatal(err)
	}
}
