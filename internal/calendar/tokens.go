package calendar

import (
	"context"
	"errors"

	"golang.org/x/oauth2"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MailTokens adapts the mail module's Google connection to TokenProvider: it asks for the
// CapCalendar capability and maps mail's errors onto this package's, both when the token source is
// handed out and when a later refresh fails (Google revoked the grant).
func MailTokens(g mailport.GoogleTokens) TokenProvider { return mailTokens{g: g} }

type mailTokens struct{ g mailport.GoogleTokens }

func (m mailTokens) TokenSource(ctx context.Context, s scope.Scope) (oauth2.TokenSource, error) {
	ts, err := m.g.TokenSource(ctx, s, mailport.CapCalendar)
	if err != nil {
		return nil, mapTokenError(err)
	}
	return mappedSource{ts}, nil
}

type mappedSource struct{ ts oauth2.TokenSource }

func (m mappedSource) Token() (*oauth2.Token, error) {
	t, err := m.ts.Token()
	if err != nil {
		return nil, mapTokenError(err)
	}
	return t, nil
}

func mapTokenError(err error) error {
	switch {
	case errors.Is(err, mailport.ErrNeedsReauth):
		return errors.Join(ErrNeedsReauth, err)
	case errors.Is(err, mailport.ErrNotLinked), errors.Is(err, mailport.ErrMissingScope):
		return errors.Join(ErrNotConnected, err)
	}
	return err
}
