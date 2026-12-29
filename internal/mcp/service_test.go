package mcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

type nopInserter struct{}

func (nopInserter) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

type fixture struct {
	db  *dbtest.DB
	hh  dbtest.Household
	clk *clock.Fake
	svc *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	cat, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(t0)
	return &fixture{db: d, hh: d.SeedHousehold(t), clk: clk,
		svc: NewService(d, events.NewOutbox(cat, nopInserter{}, clk), clk)}
}

func (f *fixture) toolCalls(t *testing.T, s scope.Scope, token uuid.UUID) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT payload->>'tool' || '|' || visibility || '|' || origin
			FROM events WHERE kind = $1 AND subject_id = $2 ORDER BY created_at, id`, KindToolCalled, token)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTokensIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, visibility, name, token_hash, hint)
				VALUES ($1, $2, $3, 'n', $4, 'abcd') RETURNING id`, s.UserID, s.HouseholdID, string(v),
				hashToken(uuid.NewString())).Scan(&id)
			return id, err
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}, dbtest.PrivateOnly())
}

func TestTokenLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "  Claude   Code ", Access{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, TokenPrefix) || len(secret) != len(TokenPrefix)+43 || tok.Name != "Claude Code" ||
		tok.Hint != secret[len(secret)-4:] || tok.AllowMail {
		t.Fatalf("token = %+v, secret %q", tok, secret)
	}
	// Only the hash is stored.
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE position($1::bytea in token_hash) > 0 OR name = $2`,
			[]byte(secret), secret).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Error("the secret is stored")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	p, err := f.svc.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	if p.Scope != f.hh.A || p.TokenID != tok.ID || p.AllowMail {
		t.Fatalf("principal = %+v", p)
	}
	for _, bad := range []string{"", "nope", secret + "x", TokenPrefix, strings.ToUpper(secret)} {
		if _, err := f.svc.Authenticate(ctx, bad); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("Authenticate(%q) = %v", bad, err)
		}
	}

	ts, err := f.svc.List(ctx, f.hh.A)
	if err != nil || len(ts) != 1 || ts[0].LastUsedAt == nil || !ts[0].LastUsedAt.Equal(t0) {
		t.Fatalf("list = %+v, %v", ts, err)
	}
	// B sees none of A's tokens and cannot revoke them.
	if ts, err := f.svc.List(ctx, f.hh.B); err != nil || len(ts) != 0 {
		t.Fatalf("B lists %+v, %v", ts, err)
	}
	if err := f.svc.Revoke(ctx, f.hh.B, tok.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B revokes A's token: %v", err)
	}
	if err := f.svc.Revoke(ctx, f.hh.A, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown: %v", err)
	}

	f.clk.Advance(time.Hour)
	if err := f.svc.Revoke(ctx, f.hh.A, tok.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Revoke(ctx, f.hh.A, tok.ID); err != nil {
		t.Fatalf("revoking twice: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, secret); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token authenticates: %v", err)
	}
	ts, _ = f.svc.List(ctx, f.hh.A)
	if len(ts) != 1 || ts[0].RevokedAt == nil || !ts[0].RevokedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("after revoke = %+v", ts)
	}
}

func TestCreateValidatesAndCaps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, name := range []string{"", "   ", strings.Repeat("я", 81)} {
		if _, _, err := f.svc.Create(ctx, f.hh.A, name, Access{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("Create(%q) = %v", name, err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, MaxActiveTokens+3)
	for range MaxActiveTokens + 3 {
		wg.Go(func() {
			_, _, err := f.svc.Create(ctx, f.hh.A, "t", Access{Mail: true})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	var ok, capped int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrTooMany):
			capped++
		default:
			t.Fatal(err)
		}
	}
	if ok != MaxActiveTokens || capped != 3 {
		t.Fatalf("created %d, capped %d", ok, capped)
	}
	// The cap is per person, and revoking frees a slot.
	if _, _, err := f.svc.Create(ctx, f.hh.B, "t", Access{}); err != nil {
		t.Fatal(err)
	}
	ts, _ := f.svc.List(ctx, f.hh.A)
	if err := f.svc.Revoke(ctx, f.hh.A, ts[0].ID); err != nil {
		t.Fatal(err)
	}
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "t", Access{Mail: true})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.Authenticate(ctx, secret)
	if err != nil || !p.AllowMail || p.TokenID != tok.ID {
		t.Fatalf("principal = %+v, %v", p, err)
	}
}

func TestRecordCall(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "t", Access{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"list_tasks", "query_transactions"} {
		if err := f.svc.RecordCall(ctx, p, CallRecord{Tool: name}); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.toolCalls(t, f.hh.A, tok.ID); strings.Join(got, ",") != "list_tasks|private|user,query_transactions|private|user" {
		t.Fatalf("audit = %v", got)
	}
	if got := f.toolCalls(t, f.hh.B, tok.ID); len(got) != 0 {
		t.Fatalf("B sees A's audit: %v", got)
	}
	// The payload is the tool name and nothing else.
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var keys []string
		if err := tx.QueryRow(ctx, `SELECT array_agg(DISTINCT k) FROM events, jsonb_object_keys(payload) k WHERE kind = $1`,
			KindToolCalled).Scan(&keys); err != nil {
			return err
		}
		if strings.Join(keys, ",") != "tool" {
			t.Errorf("payload keys = %v", keys)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAllowWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Existing and new tokens are read-only unless asked for.
	ro, roSecret, err := f.svc.Create(ctx, f.hh.A, "ro", Access{})
	if err != nil || ro.AllowWrite {
		t.Fatalf("ro = %+v, %v", ro, err)
	}
	rw, rwSecret, err := f.svc.Create(ctx, f.hh.A, "rw", Access{Write: true})
	if err != nil || !rw.AllowWrite || rw.AllowMail {
		t.Fatalf("rw = %+v, %v", rw, err)
	}
	if p, err := f.svc.Authenticate(ctx, roSecret); err != nil || p.AllowWrite {
		t.Fatalf("ro principal = %+v, %v", p, err)
	}
	if p, err := f.svc.Authenticate(ctx, rwSecret); err != nil || !p.AllowWrite {
		t.Fatalf("rw principal = %+v, %v", p, err)
	}
	// The owner turns it on and off; the next request sees it.
	if tok, err := f.svc.SetAllowWrite(ctx, f.hh.A, ro.ID, true); err != nil || !tok.AllowWrite {
		t.Fatalf("set = %+v, %v", tok, err)
	}
	if p, _ := f.svc.Authenticate(ctx, roSecret); !p.AllowWrite {
		t.Fatal("allow_write not read per request")
	}
	if _, err := f.svc.SetAllowWrite(ctx, f.hh.A, ro.ID, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.svc.Authenticate(ctx, roSecret); p.AllowWrite {
		t.Fatal("revoked allow_write still served")
	}
	// The spouse cannot change it; a revoked token cannot be changed.
	if _, err := f.svc.SetAllowWrite(ctx, f.hh.B, rw.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B changes A's token: %v", err)
	}
	if err := f.svc.Revoke(ctx, f.hh.A, rw.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetAllowWrite(ctx, f.hh.A, rw.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("changed a revoked token: %v", err)
	}
	ts, _ := f.svc.List(ctx, f.hh.A)
	for _, tk := range ts {
		if tk.ID == ro.ID && tk.AllowWrite {
			t.Fatalf("list = %+v", ts)
		}
	}
	// The default of the column keeps rows inserted without it read-only (existing tokens).
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var allow bool
		return tx.QueryRow(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint)
			VALUES ($1, $2, 'old', $3, 'abcd') RETURNING allow_write`, f.hh.A.UserID, f.hh.A.HouseholdID,
			hashToken(uuid.NewString())).Scan(&allow)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRecordCallKeepsIDsOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "t", Access{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := f.svc.Authenticate(ctx, secret)
	pid := uuid.NewString()
	if err := f.svc.RecordCall(ctx, p, CallRecord{Tool: "apply_changes", ProposalIDs: []string{pid}, JobIDs: []int64{7},
		Trigger: "finance.upkeep"}); err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var keys []string
		if err := tx.QueryRow(ctx, `SELECT array_agg(k ORDER BY k) FROM events, jsonb_object_keys(payload) k
			WHERE kind = $1 AND subject_id = $2`, KindToolCalled, tok.ID).Scan(&keys); err != nil {
			return err
		}
		if strings.Join(keys, ",") != "job_ids,proposal_ids,tool,trigger" {
			t.Errorf("payload keys = %v", keys)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestOAuthRows: a member's row per OAuth client (§9.70) is created read-only on the first call,
// reused afterwards, separate for the spouse, changed and blocked by its owner only, outside the
// personal token cap, and never resolvable as a personal token.
func TestOAuthRows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const client = "lifeholder-mcp"
	p, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, client)
	if err != nil || p.AllowWrite || p.AllowMail || p.Scope != f.hh.A || p.TokenID == uuid.Nil {
		t.Fatalf("first use = %+v, %v", p, err)
	}
	again, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, client)
	if err != nil || again.TokenID != p.TokenID {
		t.Fatalf("second use = %+v, %v (want the same row %s)", again, err, p.TokenID)
	}
	pb, err := f.svc.AuthenticateOAuth(ctx, f.hh.B, client)
	if err != nil || pb.TokenID == p.TokenID || pb.Scope != f.hh.B {
		t.Fatalf("spouse = %+v, %v", pb, err)
	}
	ts, err := f.svc.List(ctx, f.hh.A)
	if err != nil || len(ts) != 1 || ts[0].Kind != KindOAuth || ts[0].ClientID != client || ts[0].Hint != "" ||
		ts[0].LastUsedAt == nil || ts[0].ID != p.TokenID {
		t.Fatalf("A's list = %+v, %v", ts, err)
	}
	var created int
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM events WHERE kind = $1 AND subject_id = $2 AND payload->>'kind' = 'oauth'`,
			KindTokenCreated, p.TokenID).Scan(&created)
	}); err != nil || created != 1 {
		t.Fatalf("created events = %d, %v", created, err)
	}

	// The owner allows writes and mail; the next call sees them. The spouse cannot change A's row.
	yes, no := true, false
	if _, err := f.svc.Update(ctx, f.hh.B, p.TokenID, Patch{AllowWrite: &yes}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B changes A's row: %v", err)
	}
	if tok, err := f.svc.Update(ctx, f.hh.A, p.TokenID, Patch{AllowWrite: &yes, AllowMail: &yes}); err != nil ||
		!tok.AllowWrite || !tok.AllowMail {
		t.Fatalf("update = %+v, %v", tok, err)
	}
	if p, _ := f.svc.AuthenticateOAuth(ctx, f.hh.A, client); !p.AllowWrite || !p.AllowMail {
		t.Fatalf("allow_write not read per request: %+v", p)
	}
	if pb, _ := f.svc.AuthenticateOAuth(ctx, f.hh.B, client); pb.AllowWrite || pb.AllowMail {
		t.Fatalf("A's access leaked to B's row: %+v", pb)
	}
	if _, err := f.svc.Update(ctx, f.hh.A, p.TokenID, Patch{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty patch: %v", err)
	}

	// Revoke blocks the client for A (B unaffected) until A enables it again; access stays.
	if err := f.svc.Revoke(ctx, f.hh.A, p.TokenID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, client); !errors.Is(err, ErrBlocked) {
		t.Fatalf("blocked: %v", err)
	}
	if _, err := f.svc.AuthenticateOAuth(ctx, f.hh.B, client); err != nil {
		t.Fatalf("B blocked by A's revoke: %v", err)
	}
	if _, err := f.svc.Update(ctx, f.hh.A, p.TokenID, Patch{AllowWrite: &no}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("changed a blocked row without enabling it: %v", err)
	}
	if tok, err := f.svc.Update(ctx, f.hh.A, p.TokenID, Patch{Enabled: &yes}); err != nil || tok.RevokedAt != nil || !tok.AllowWrite {
		t.Fatalf("enable = %+v, %v", tok, err)
	}
	if again, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, client); err != nil || again.TokenID != p.TokenID {
		t.Fatalf("after enable = %+v, %v", again, err)
	}
	if tok, err := f.svc.Update(ctx, f.hh.A, p.TokenID, Patch{Enabled: &no}); err != nil || tok.RevokedAt == nil {
		t.Fatalf("disable = %+v, %v", tok, err)
	}
	if _, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, client); !errors.Is(err, ErrBlocked) {
		t.Fatalf("disabled: %v", err)
	}

	// A revoked personal token cannot be enabled again; the cap counts personal tokens only.
	for i := range MaxActiveTokens {
		if _, _, err := f.svc.Create(ctx, f.hh.B, "t"+strconv.Itoa(i), Access{}); err != nil {
			t.Fatalf("token %d next to an OAuth row: %v", i, err)
		}
	}
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "laptop", Access{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, f.hh.A, tok.ID, Patch{AllowMail: &yes}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mail access of a personal token changed after creation: %v", err)
	}
	if err := f.svc.Revoke(ctx, f.hh.A, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, f.hh.A, tok.ID, Patch{Enabled: &yes}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("re-enabled a revoked personal token: %v", err)
	}
	if _, err := f.svc.Authenticate(ctx, secret); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked personal token: %v", err)
	}

	// The table refuses an OAuth row with a secret or a personal one without.
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, kind, client_id, name, token_hash, hint)
			VALUES ($1, $2, 'oauth', 'other', 'other', $3, '')`, f.hh.A.UserID, f.hh.A.HouseholdID, hashToken("x"))
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "mcp_tokens_kind_shape_check") {
		t.Fatalf("OAuth row with a secret: %v", err)
	}
	if _, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("empty client: %v", err)
	}
}

// TestMailTaintIsPermanent: a token that may read mail is mail-tainted for good (arch-mail-mcp):
// turning allow_mail off on the OAuth connector, or a write to the column, does not clear it.
func TestMailTaintIsPermanent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	plain, plainSecret, err := f.svc.Create(ctx, f.hh.A, "plain", Access{})
	if err != nil {
		t.Fatal(err)
	}
	_, mailSecret, err := f.svc.Create(ctx, f.hh.A, "mail", Access{Mail: true})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := f.svc.Authenticate(ctx, plainSecret); err != nil || p.MailTainted || p.Label != "plain" {
		t.Fatalf("plain principal = %+v, %v", p, err)
	}
	if p, err := f.svc.Authenticate(ctx, mailSecret); err != nil || !p.MailTainted {
		t.Fatalf("mail principal = %+v, %v", p, err)
	}
	oauth, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, "claude-code")
	if err != nil || oauth.MailTainted {
		t.Fatalf("new OAuth row = %+v, %v", oauth, err)
	}
	on, off := true, false
	if _, err := f.svc.Update(ctx, f.hh.A, oauth.TokenID, Patch{AllowMail: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, f.hh.A, oauth.TokenID, Patch{AllowMail: &off}); err != nil {
		t.Fatal(err)
	}
	if p, err := f.svc.AuthenticateOAuth(ctx, f.hh.A, "claude-code"); err != nil || p.AllowMail || !p.MailTainted {
		t.Fatalf("OAuth row after mail off = %+v, %v", p, err)
	}
	f.db.MustExec(t, f.hh.A, `UPDATE mcp_tokens SET mail_tainted_at = NULL WHERE id = $1`, oauth.TokenID)
	if p, _ := f.svc.AuthenticateOAuth(ctx, f.hh.A, "claude-code"); !p.MailTainted {
		t.Fatal("a write cleared the taint")
	}
	if p, _ := f.svc.Authenticate(ctx, plainSecret); p.MailTainted || p.TokenID != plain.ID {
		t.Fatalf("plain token tainted: %+v", p)
	}
}

// Scopes and mode are stored and come back on authentication; the flags follow the scopes; a
// personal token's mail access stays what it was created with even when its scopes are replaced.
func TestTokenScopesAndMode(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "Claude Code · сервер", Access{Scopes: []string{"records:plan"}, Mode: "autonomous"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tok.Scopes, []string{"records:read", "records:plan"}) || tok.Mode != "autonomous" || !tok.AllowWrite || tok.AllowMail {
		t.Fatalf("created = %+v", tok)
	}
	p, err := f.svc.Authenticate(ctx, secret)
	if err != nil || !p.Has("records:plan") || p.Has("records:apply") || p.Mode != "autonomous" {
		t.Fatalf("principal = %+v %v", p, err)
	}
	if _, _, err := f.svc.Create(ctx, f.hh.A, "bad", Access{Scopes: []string{"records:apply"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("apply without plan = %v", err)
	}
	if _, _, err := f.svc.Create(ctx, f.hh.A, "bad", Access{Mode: "sometimes"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown mode = %v", err)
	}
	mode := "interactive"
	up, err := f.svc.Update(ctx, f.hh.A, tok.ID, Patch{Scopes: &[]string{"records:plan", "records:apply", "mail:read:self"}, Mode: &mode})
	if err != nil || !slices.Equal(up.Scopes, []string{"records:read", "records:plan", "records:apply"}) || up.Mode != "interactive" || up.AllowMail {
		t.Fatalf("updated = %+v %v", up, err)
	}
	if _, err := f.svc.Update(ctx, f.hh.B, tok.ID, Patch{Mode: &mode}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Boris updates Anna's token = %v", err)
	}
	// The legacy flag still works and maps to the write scopes.
	off := false
	up, err = f.svc.Update(ctx, f.hh.A, tok.ID, Patch{AllowWrite: &off})
	if err != nil || !slices.Equal(up.Scopes, []string{"records:read"}) || up.AllowWrite {
		t.Fatalf("allow_write off = %+v %v", up, err)
	}
}

// A new token masks the identifiers unless its owner chose otherwise; the owner changes it, the
// principal carries it, and the other member's names are what member_name hides.
// A token an OAuth sign-in creates masks what a new personal token masks.
func TestOAuthTokenGetsDefaultMask(t *testing.T) {
	f := newFixture(t)
	p, err := f.svc.AuthenticateOAuth(context.Background(), f.hh.A, "claude-code-test")
	if err != nil || !slices.Equal(p.Mask, agenttools.DefaultMask) {
		t.Fatalf("oauth mask = %v %v", p.Mask, err)
	}
}

func TestTokenMasking(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tok, secret, err := f.svc.Create(ctx, f.hh.A, "Ноутбук Анны", Access{})
	if err != nil || !slices.Equal(tok.Mask, []string{"iban", "card", "social_security", "tax_id", "id_document"}) {
		t.Fatalf("default mask = %v %v", tok.Mask, err)
	}
	none, _, err := f.svc.Create(ctx, f.hh.A, "plain", Access{Mask: &[]string{}})
	if err != nil || len(none.Mask) != 0 {
		t.Fatalf("no mask = %v %v", none.Mask, err)
	}
	if _, _, err := f.svc.Create(ctx, f.hh.A, "bad", Access{Mask: &[]string{"secrets"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown class = %v", err)
	}
	up, err := f.svc.Update(ctx, f.hh.A, tok.ID, Patch{Mask: &[]string{"member_name", "amount", "iban"}})
	if err != nil || !slices.Equal(up.Mask, []string{"iban", "amount", "member_name"}) {
		t.Fatalf("updated = %v %v", up.Mask, err)
	}
	p, err := f.svc.Authenticate(ctx, secret)
	if err != nil || !slices.Equal(p.Mask, up.Mask) {
		t.Fatalf("principal mask = %v %v", p.Mask, err)
	}
	names, err := f.svc.MemberNames(ctx, f.hh.A)
	if err != nil || len(names) != 1 {
		t.Fatalf("member names = %v %v", names, err)
	}
	if mine, _ := f.svc.MemberNames(ctx, f.hh.B); len(mine) != 1 || mine[0] == names[0] {
		t.Fatalf("Boris sees %v, Anna %v", mine, names)
	}
}
