package drive

import (
	"context"
	"errors"
	"testing"

	"golang.org/x/oauth2"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeGoogle struct {
	err      error
	tokenErr error
	asked    mailport.Capability
}

func (f *fakeGoogle) TokenSource(_ context.Context, _ scope.Scope, need mailport.Capability) (oauth2.TokenSource, error) {
	f.asked = need
	if f.err != nil {
		return nil, f.err
	}
	return failingSource{f.tokenErr}, nil
}

type failingSource struct{ err error }

func (f failingSource) Token() (*oauth2.Token, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &oauth2.Token{AccessToken: "test-token"}, nil
}

func TestMailTokens(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		tokenErr error
		want     error
	}{
		{"ok", nil, nil, nil},
		{"not linked", mailport.ErrNotLinked, nil, ErrNotConnected},
		{"scope missing", mailport.ErrMissingScope, nil, ErrNotConnected},
		{"revoked", mailport.ErrNeedsReauth, nil, ErrNeedsReauth},
		{"revoked on refresh", nil, mailport.ErrNeedsReauth, ErrNeedsReauth},
		{"other", errors.New("db down"), nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := &fakeGoogle{err: tc.err, tokenErr: tc.tokenErr}
			ts, err := MailTokens(g).TokenSource(context.Background(), scope.Scope{})
			if g.asked != mailport.CapDrive {
				t.Errorf("asked for %q", g.asked)
			}
			if err == nil {
				_, err = ts.Token()
			}
			switch {
			case tc.want != nil && !errors.Is(err, tc.want):
				t.Fatalf("err = %v, want %v", err, tc.want)
			case tc.want == nil && tc.name == "ok" && err != nil:
				t.Fatalf("err = %v", err)
			case tc.name == "other" && (errors.Is(err, ErrNotConnected) || errors.Is(err, ErrNeedsReauth)):
				t.Fatalf("unrelated error mapped: %v", err)
			}
		})
	}
}

// A grant revoked between handing out the token source and the first API call ends the sync with
// needs_reauth, not a retried error.
func TestSyncRevokedOnRefresh(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.svc.tokens = MailTokens(&fakeGoogle{tokenErr: mailport.ErrNeedsReauth})
	res, err := f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Status != StatusNeedsReauth {
		t.Fatalf("sync = %+v %v", res, err)
	}
}
