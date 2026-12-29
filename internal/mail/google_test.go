package mail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

func TestLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	res, err := f.link(t, f.hh.A, "sub-a", "Owner@Example.com", port.CapGmail)
	if err != nil {
		t.Fatal(err)
	}
	acc := res.Account
	if acc.Email != "owner@example.com" || acc.Status != AccountActive || !hasCapability(acc.Scopes, port.CapGmail) ||
		hasCapability(acc.Scopes, port.CapDrive) || len(res.Missing) != 0 {
		t.Fatalf("linked = %+v missing=%v", acc, res.Missing)
	}
	// The refresh token is sealed, bound to the row and owner.
	if strings.Contains(acc.SealedRefresh, "rt-sub-a") || !strings.HasPrefix(acc.SealedRefresh, "v1:") {
		t.Fatalf("refresh token not sealed: %q", acc.SealedRefresh)
	}
	if pt, err := testSealer(t).Open(acc.SealedRefresh, sealAD(acc.ID, f.hh.A.UserID)); err != nil || string(pt) != "rt-sub-a" {
		t.Fatalf("open sealed token: %q %v", pt, err)
	}
	if _, err := testSealer(t).Open(acc.SealedRefresh, sealAD(acc.ID, f.hh.B.UserID)); !errors.Is(err, crypto.ErrOpen) {
		t.Fatalf("sealed token opens for another owner: %v", err)
	}
	if syncs := jobsOf[SyncAccountArgs](f.jobs); len(syncs) != 1 || syncs[0].AccountID != acc.ID || syncs[0].UserID != f.hh.A.UserID {
		t.Fatalf("initial sync not queued: %+v", syncs)
	}
	if got := f.eventKinds(t, f.hh.A); !slices.Equal(got, []string{KindGoogleLinked}) {
		t.Fatalf("events = %v", got)
	}
	if got := f.eventKinds(t, f.hh.B); len(got) != 0 {
		t.Fatalf("spouse sees the owner's link events: %v", got)
	}

	// Incremental consent: drive is added, gmail kept.
	res, err = f.link(t, f.hh.A, "sub-a", "owner@example.com", port.CapDrive)
	if err != nil || res.Account.ID != acc.ID || !hasCapability(res.Account.Scopes, port.CapGmail) ||
		!hasCapability(res.Account.Scopes, port.CapDrive) {
		t.Fatalf("incremental link: %+v %v", res.Account, err)
	}

	tests := []struct {
		name string
		run  func() error
		want error
	}{
		{"the spouse links the owner's Google account", func() error {
			_, err := f.link(t, f.hh.B, "sub-a", "owner@example.com", port.CapGmail)
			return err
		}, ErrLinkedToOther},
		{"another Google account while one is linked", func() error {
			_, err := f.link(t, f.hh.A, "sub-other", "other@example.com", port.CapGmail)
			return err
		}, ErrDifferentAccount},
		{"the spouse finishes the owner's flow", func() error {
			u, _ := f.g.ConnectURL(ctx, f.hh.A, []port.Capability{port.CapGmail})
			_, err := f.g.Callback(ctx, f.hh.B, "code", stateOf(u), "")
			return err
		}, ErrStateUser},
		{"consent denied", func() error {
			u, _ := f.g.ConnectURL(ctx, f.hh.A, []port.Capability{port.CapGmail})
			_, err := f.g.Callback(ctx, f.hh.A, "", stateOf(u), "access_denied")
			return err
		}, ErrConsentDenied},
		{"tampered state", func() error {
			_, err := f.g.Callback(ctx, f.hh.A, "code", "eyJ1IjoiIn0.AAAA", "")
			return err
		}, ErrBadState},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	// The spouse got no account out of it and can link their own.
	if _, err := f.g.Status(ctx, f.hh.B); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse status: %v", err)
	}
	f.mustLink(t, f.hh.B, "sub-b", port.CapGmail)
}

func stateOf(authURL string) string {
	_, q, _ := strings.Cut(authURL, "state=")
	st, _, _ := strings.Cut(q, "&")
	return st
}

func TestTokenSource(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.g.TokenSource(ctx, f.hh.A, port.CapGmail); !errors.Is(err, port.ErrNotLinked) {
		t.Fatalf("unlinked: %v", err)
	}
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	if _, err := f.g.TokenSource(ctx, f.hh.A, port.CapCalendar); !errors.Is(err, port.ErrMissingScope) {
		t.Fatalf("missing scope: %v", err)
	}
	ts, err := f.g.TokenSource(ctx, f.hh.A, port.CapGmail)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token()
	if err != nil || tok.AccessToken != "at-refreshed" {
		t.Fatalf("token: %+v %v", tok, err)
	}
	// The source is cached: a second caller reuses the access token.
	ts2, _ := f.g.TokenSource(ctx, f.hh.A, port.CapGmail)
	if _, err := ts2.Token(); err != nil || f.google.refreshes != 1 {
		t.Fatalf("refreshes = %d err=%v", f.google.refreshes, err)
	}
	// The spouse cannot get the owner's tokens: their scope has no account.
	if _, err := f.g.TokenSource(ctx, f.hh.B, port.CapGmail); !errors.Is(err, port.ErrNotLinked) {
		t.Fatalf("spouse: %v", err)
	}

	// Google revokes the grant: invalid_grant flags the account and tells the UI once.
	f.google.revoked["rt-sub-a"] = true
	f.g.forget(acc.ID)
	ts, err = f.g.TokenSource(ctx, f.hh.A, port.CapGmail)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Token(); !errors.Is(err, port.ErrNeedsReauth) {
		t.Fatalf("revoked: %v", err)
	}
	if st, _ := f.g.Status(ctx, f.hh.A); st.Status != AccountNeedsReauth || st.LastError != "invalid_grant" {
		t.Fatalf("status = %+v", st)
	}
	if _, err := f.g.TokenSource(ctx, f.hh.A, port.CapGmail); !errors.Is(err, port.ErrNeedsReauth) {
		t.Fatalf("after revocation: %v", err)
	}
	if got := f.eventKinds(t, f.hh.A); !slices.Contains(got, KindGoogleNeedsReauth) {
		t.Fatalf("events = %v", got)
	}
	// Reconnecting clears the flag.
	delete(f.google.revoked, "rt-sub-a")
	if acc = f.mustLink(t, f.hh.A, "sub-a", port.CapGmail); acc.Status != AccountActive {
		t.Fatalf("relinked status %s", acc.Status)
	}
}

func TestDisconnectPurgesMail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	email := f.ingest(t, f.hh.A, acc, "18a1", rawMail("shop@zalando.de", "Bestellung", "Danke"))
	var x Extraction
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		id, _, err := upsertExtraction(ctx, tx, f.hh.A, email, newExtraction{kind: ExtractOrder, merchant: "Zalando"})
		if err != nil {
			return err
		}
		x, err = getExtraction(ctx, tx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := f.blobs.Len(); n != 1 {
		t.Fatalf("blobs before = %d", n)
	}
	derived := &recordingDerived{}
	f.g.derived = []Derived{derived}

	if err := f.g.Disconnect(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if _, err := f.g.Status(ctx, f.hh.A); !errors.Is(err, ErrNotFound) {
		t.Fatalf("account still there: %v", err)
	}
	if _, err := f.svc.GetEmail(ctx, f.hh.A, email); !errors.Is(err, ErrNotFound) {
		t.Fatalf("email not purged: %v", err)
	}
	if n := f.blobs.Len(); n != 0 {
		t.Fatalf("blobs after = %d", n)
	}
	if !slices.Equal(derived.deleted, []string{"email:" + email.String()}) {
		t.Fatalf("derived rows not purged: %v", derived.deleted)
	}
	if !f.google.revoked["rt-sub-a"] {
		t.Error("grant not revoked at Google")
	}
	// The extracted order stays, detached from the purged email.
	got, err := f.svc.GetExtraction(ctx, f.hh.A, x.ID)
	if err != nil || got.EmailID != nil || got.Source != nil {
		t.Fatalf("extraction after purge: %+v %v", got, err)
	}
}

type recordingDerived struct{ deleted []string }

func (r *recordingDerived) DeleteSubject(_ context.Context, _ pgx.Tx, kind string, id uuid.UUID) error {
	r.deleted = append(r.deleted, kind+":"+id.String())
	return nil
}
