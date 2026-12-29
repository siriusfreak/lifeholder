package finance

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// link runs a whole Musterbank link of s with the given session and returns the new connection.
func (f *fixture) link(t *testing.T, s scope.Scope, sess Session) uuid.UUID {
	t.Helper()
	f.provider.session = sess
	id, state := f.linkState(t, s)
	ctx := context.Background()
	if _, err := f.bank.Callback(ctx, s, state, "code", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.bank.CompleteLink(ctx, s, id, false); err != nil {
		t.Fatal(err)
	}
	a, _ := f.attempt(t, s, id)
	if a.ConnectionID == nil {
		t.Fatalf("attempt not completed: %+v", a)
	}
	return *a.ConnectionID
}

// rawConnection stores a connection of s without accounts, as an earlier re-login left it.
func (f *fixture) rawConnection(t *testing.T, s scope.Scope, bank, session string, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	sealed, err := f.sealer.Seal([]byte(session), sessionAD(id, s.UserID))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return insertConnection(context.Background(), tx, s, id, bank, "DE", sealed, at.Add(180*24*time.Hour), at)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// connStatus reads a connection's status in s ("" when s cannot see it).
func (f *fixture) connStatus(t *testing.T, s scope.Scope, id uuid.UUID) ConnectionStatus {
	t.Helper()
	var st string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT status FROM bank_connections WHERE id = $1`, id).Scan(&st)
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	return ConnectionStatus(st)
}

func connIDs(cs []Connection) []uuid.UUID {
	out := make([]uuid.UUID, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out
}

var giro = SessionAccount{UID: "acc-1", IBAN: "DE89370400440532013000", Name: "Giro", Currency: "EUR"}

func TestRelinkReplacesEarlierConnection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	until := t0.Add(180 * 24 * time.Hour)
	first := f.link(t, f.hh.A, Session{ID: "sess-1", ValidUntil: until, Accounts: []SessionAccount{giro}})
	// The spouse has her own login at the same bank; A's re-login must not touch it.
	spouse := f.link(t, f.hh.B, Session{ID: "sess-b", ValidUntil: until, Accounts: []SessionAccount{
		{UID: "acc-b", IBAN: "DE02120300000000202051", Name: "Vera Giro", Currency: "EUR"}}})
	if slices.Contains(f.provider.deleted, "sess-1") {
		t.Fatal("the spouse's link replaced A's connection")
	}

	f.clock.Advance(20 * time.Minute)
	second := f.link(t, f.hh.A, Session{ID: "sess-2", ValidUntil: until.Add(time.Hour), Accounts: []SessionAccount{giro}})
	if st := f.connStatus(t, f.hh.A, first); st != ConnReplaced {
		t.Errorf("earlier connection = %q, want replaced", st)
	}
	if !slices.Equal(f.provider.deleted, []string{"sess-1"}) {
		t.Errorf("ended sessions = %v, want the earlier one only", f.provider.deleted)
	}
	if st := f.connStatus(t, f.hh.B, spouse); st != ConnActive {
		t.Errorf("spouse's connection = %q", st)
	}
	accts, err := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if err != nil || len(accts) != 1 || accts[0].ConnectionID == nil || *accts[0].ConnectionID != second {
		t.Fatalf("accounts = %+v %v", accts, err)
	}
	st, err := f.bank.Status(ctx, f.hh.A)
	if err != nil || !slices.Equal(connIDs(st.Connections), []uuid.UUID{second}) ||
		!slices.Equal(st.Connections[0].Accounts, []string{"Giro …3000"}) {
		t.Fatalf("status = %+v %v", st.Connections, err)
	}
	// Privacy: the spouse sees only her own connection, never A's (replaced or not).
	if st, _ := f.bank.Status(ctx, f.hh.B); !slices.Equal(connIDs(st.Connections), []uuid.UUID{spouse}) {
		t.Errorf("spouse status = %+v", st.Connections)
	}
	if got := f.connStatus(t, f.hh.B, first); got != "" {
		t.Errorf("spouse reads A's replaced connection: %q", got)
	}

	// Consent reminders skip the replaced connection.
	f.clock.Advance(170 * 24 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if kinds := f.eventKinds(t, f.hh.A, first); slices.Contains(kinds, KindConsentExpiring) {
		t.Errorf("replaced connection reminded: %v", kinds)
	}
	if kinds := f.eventKinds(t, f.hh.A, second); !slices.Contains(kinds, KindConsentExpiring) {
		t.Errorf("current connection not reminded: %v", kinds)
	}
	// Past the end the replaced one stays replaced (not expired, not listed).
	f.clock.Advance(20 * 24 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if st := f.connStatus(t, f.hh.A, first); st != ConnReplaced {
		t.Errorf("replaced connection after its end = %q", st)
	}
}

func TestRelinkPartialOverlapStays(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	until := t0.Add(180 * 24 * time.Hour)
	savings := SessionAccount{UID: "acc-2", IBAN: "DE02120300000000202051", Name: "Tagesgeld", Currency: "EUR"}
	first := f.link(t, f.hh.A, Session{ID: "sess-1", ValidUntil: until, Accounts: []SessionAccount{giro, savings}})
	f.clock.Advance(20 * time.Minute)
	second := f.link(t, f.hh.A, Session{ID: "sess-2", ValidUntil: until, Accounts: []SessionAccount{giro}})
	if st := f.connStatus(t, f.hh.A, first); st != ConnActive {
		t.Errorf("earlier connection still owning Tagesgeld = %q", st)
	}
	if len(f.provider.deleted) != 0 {
		t.Errorf("ended sessions = %v", f.provider.deleted)
	}
	// Even after an hour the upkeep leaves it: it still has an account.
	f.clock.Advance(2 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	st, err := f.bank.Status(ctx, f.hh.A)
	if err != nil || !slices.Equal(connIDs(st.Connections), []uuid.UUID{second, first}) || len(f.provider.deleted) != 0 {
		t.Fatalf("status = %+v %v deleted=%v", st.Connections, err, f.provider.deleted)
	}
}

// TestRenewalReplacesExpiredConnection: the consent ran out (the upkeep marked it expired) and the
// owner renewed it; the expired connection is replaced, not listed as «нет счетов», and its session
// (already ended by the bank) is not deleted again.
func TestRenewalReplacesExpiredConnection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := f.link(t, f.hh.A, Session{ID: "sess-1", ValidUntil: t0.Add(10 * 24 * time.Hour), Accounts: []SessionAccount{giro}})
	f.clock.Advance(11 * 24 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if st := f.connStatus(t, f.hh.A, first); st != ConnExpired {
		t.Fatalf("before renewal = %q, want expired", st)
	}
	second := f.link(t, f.hh.A, Session{ID: "sess-2", ValidUntil: t0.Add(200 * 24 * time.Hour), Accounts: []SessionAccount{giro}})
	if st := f.connStatus(t, f.hh.A, first); st != ConnReplaced {
		t.Errorf("expired connection after renewal = %q, want replaced", st)
	}
	if len(f.provider.deleted) != 0 {
		t.Errorf("ended sessions = %v, want none (the expired one is over already)", f.provider.deleted)
	}
	f.clock.Advance(2 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	st, err := f.bank.Status(ctx, f.hh.A)
	if err != nil || !slices.Equal(connIDs(st.Connections), []uuid.UUID{second}) {
		t.Fatalf("status = %+v %v", st.Connections, err)
	}
}

// TestOrphanCleanupExpired: an expired leftover from before the fix (no accounts, a newer active
// login) is replaced by the upkeep; a lone expired login stays so it can still be renewed.
func TestOrphanCleanupExpired(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.rawConnection(t, f.hh.A, "Musterbank", "sess-old", t0.Add(-2*time.Hour))
	lone := f.rawConnection(t, f.hh.A, "Klarna", "sess-lone", t0.Add(-2*time.Hour))
	current := f.rawConnection(t, f.hh.A, "Musterbank", "sess-new", t0)
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		for _, id := range []uuid.UUID{old, lone} {
			if err := setConnectionStatus(ctx, tx, id, ConnExpired); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if st, err := f.bank.Status(ctx, f.hh.A); err != nil || !slices.Equal(connIDs(st.Connections), []uuid.UUID{current, lone}) {
		t.Fatalf("status before upkeep = %+v %v", st.Connections, err)
	}
	for range 2 {
		if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[uuid.UUID]ConnectionStatus{old: ConnReplaced, lone: ConnExpired, current: ConnActive} {
		if got := f.connStatus(t, f.hh.A, id); got != want {
			t.Errorf("connection %s = %q, want %q", id, got, want)
		}
	}
	if len(f.provider.deleted) != 0 {
		t.Errorf("ended sessions = %v, want none for expired ones", f.provider.deleted)
	}
}

func TestOrphanCleanup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The live state before the fix: a re-login left the earlier connection active and empty.
	old := f.rawConnection(t, f.hh.A, "Musterbank", "sess-old", t0.Add(-2*time.Hour))
	young := f.rawConnection(t, f.hh.A, "Musterbank", "sess-young", t0.Add(-10*time.Minute))
	lone := f.rawConnection(t, f.hh.A, "Klarna", "sess-lone", t0.Add(-2*time.Hour))
	spouseOld := f.rawConnection(t, f.hh.B, "Musterbank", "sess-b", t0.Add(-2*time.Hour))
	// The newer login holds the account (created directly, so CompleteLink's own replacement is
	// not what this tests).
	current := f.rawConnection(t, f.hh.A, "Musterbank", "sess-new", t0)
	acct := f.account(t, f.hh.A, giro.IBAN, scope.Private)
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE accounts SET connection_id = $2 WHERE id = $1`, acct.ID, current)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Before the upkeep the status already shows one row per bank login.
	st, err := f.bank.Status(ctx, f.hh.A)
	if err != nil || !slices.Equal(connIDs(st.Connections), []uuid.UUID{current, lone}) {
		t.Fatalf("status before upkeep = %+v %v", st.Connections, err)
	}

	for range 2 { // idempotent
		if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(f.provider.deleted, []string{"sess-old"}) {
		t.Errorf("ended sessions = %v, want sess-old once", f.provider.deleted)
	}
	for id, want := range map[uuid.UUID]ConnectionStatus{old: ConnReplaced, young: ConnActive, lone: ConnActive,
		current: ConnActive} {
		if got := f.connStatus(t, f.hh.A, id); got != want {
			t.Errorf("connection %s = %q, want %q", id, got, want)
		}
	}
	// The spouse's empty login is hers: A's newer login does not make it a leftover.
	if err := f.bank.CheckConsents(ctx, f.hh.B); err != nil {
		t.Fatal(err)
	}
	if got := f.connStatus(t, f.hh.B, spouseOld); got != ConnActive {
		t.Errorf("spouse's connection = %q", got)
	}

	// An hour later the younger leftover goes too.
	f.clock.Advance(time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if got := f.connStatus(t, f.hh.A, young); got != ConnReplaced {
		t.Errorf("younger leftover = %q", got)
	}
	if !slices.Equal(f.provider.deleted, []string{"sess-old", "sess-young"}) {
		t.Errorf("ended sessions = %v", f.provider.deleted)
	}
}

// TestReplacedSessionsEndedAtProvider runs the upkeep against a plugin's provider (through the
// port adapter): DeleteSession for each leftover; a failing one is logged without its id and
// blocks nothing.
func TestReplacedSessionsEndedAtProvider(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := &portFake{deleteErr: map[string]error{"sess-fail": &ProviderError{Provider: "enablebanking", Status: 500}}}
	client := providerOf(p)
	var logs bytes.Buffer
	bank := NewBank(f.db, f.svc, client, f.sealer, f.jobs, f.clock, BankConfig{}, slog.New(slog.NewTextHandler(&logs, nil)))
	a := f.rawConnection(t, f.hh.A, "Musterbank", "sess-fail", t0.Add(-3*time.Hour))
	b := f.rawConnection(t, f.hh.A, "Musterbank", "sess-ok", t0.Add(-2*time.Hour))
	f.rawConnection(t, f.hh.A, "Musterbank", "sess-new", t0)
	if err := bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatalf("a failing revoke blocked the upkeep: %v", err)
	}
	if got := p.deletedIDs(); !slices.Equal(got, []string{"sess-fail", "sess-ok"}) {
		t.Errorf("DeleteSession = %v", got)
	}
	for _, id := range []uuid.UUID{a, b} {
		if st := f.connStatus(t, f.hh.A, id); st != ConnReplaced {
			t.Errorf("connection %s = %q", id, st)
		}
	}
	if !strings.Contains(logs.String(), "ending the session of a replaced bank connection failed") {
		t.Errorf("failure not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), "sess-") {
		t.Errorf("a session id was logged: %s", logs.String())
	}
}
