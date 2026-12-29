package finance

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// linkState runs StartLink and returns the attempt id and the state the bank would send back.
func (f *fixture) linkState(t *testing.T, s scope.Scope) (uuid.UUID, string) {
	t.Helper()
	start, err := f.bank.StartLink(context.Background(), s, "Musterbank", "DE", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	return start.AttemptID, u.Query().Get("state")
}

func (f *fixture) attempt(t *testing.T, s scope.Scope, id uuid.UUID) (LinkAttempt, string) {
	t.Helper()
	var a LinkAttempt
	var code string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		a, code, err = sealedCode(context.Background(), tx, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, code
}

func TestBankLinkFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.provider.session = Session{ID: "sess-1", ValidUntil: t0.Add(90 * 24 * time.Hour), Accounts: []SessionAccount{
		{UID: "acc-joint", IBAN: "DE02120300000000202051", Name: "Gemeinschaftskonto", Currency: "EUR"},
		{UID: "acc-giro", IBAN: "DE89370400440532013000", Product: "Girokonto", Currency: "EUR"},
	}}
	// An account A imported from files before linking is linked, not duplicated.
	fileAcct := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)

	id, state := f.linkState(t, f.hh.A)
	auth := f.provider.auths[0]
	if auth.RedirectURL != "https://lh.example/api/bank/callback" || auth.ASPSPName != "Musterbank" ||
		!auth.ValidUntil.Equal(t0.Add(90*24*time.Hour)) || len(state) < 40 {
		t.Fatalf("auth request = %+v (consent capped by the bank's maximum)", auth)
	}
	// The spouse cannot complete A's link: the state is unknown in her scope.
	if to, err := f.bank.Callback(ctx, f.hh.B, state, "the-code", ""); err != nil || !strings.Contains(to, "link_error=invalid_state") {
		t.Fatalf("spouse callback = %q %v", to, err)
	}
	to, err := f.bank.Callback(ctx, f.hh.A, state, "the-code", "")
	if err != nil || to != AccountsPage+"?link="+id.String() {
		t.Fatalf("callback = %q %v", to, err)
	}
	a, sealed := f.attempt(t, f.hh.A, id)
	if a.Status != LinkAuthorized || sealed == "" || strings.Contains(sealed, "the-code") {
		t.Fatalf("attempt after callback = %+v sealed=%q", a, sealed)
	}
	jobsQueued := jobsOf[CompleteLinkArgs](f.jobs)
	if len(jobsQueued) != 1 || jobsQueued[0].AttemptID != id || jobsQueued[0].Scope() != f.hh.A {
		t.Fatalf("complete jobs = %+v", jobsQueued)
	}
	// A second callback (reload) changes nothing.
	if _, err := f.bank.Callback(ctx, f.hh.A, state, "other", ""); err != nil || len(jobsOf[CompleteLinkArgs](f.jobs)) != 1 {
		t.Fatalf("repeated callback: %v", err)
	}

	// The first exchange fails transiently: retry; the second succeeds.
	f.provider.sessErr = []error{&ProviderError{Status: 503}}
	if err := f.bank.CompleteLink(ctx, f.hh.A, id, false); !errors.As(err, new(errRetry)) {
		t.Fatalf("transient exchange error = %v", err)
	}
	if err := f.bank.CompleteLink(ctx, f.hh.A, id, false); err != nil {
		t.Fatal(err)
	}
	if f.provider.codes[1] != "the-code" {
		t.Fatalf("exchanged codes = %v", f.provider.codes)
	}
	a, sealed = f.attempt(t, f.hh.A, id)
	if a.Status != LinkCompleted || sealed != "" || a.ConnectionID == nil {
		t.Fatalf("attempt after exchange = %+v %q", a, sealed)
	}
	accts, err := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if err != nil || len(accts) != 2 {
		t.Fatalf("accounts = %+v %v", accts, err)
	}
	for _, acct := range accts {
		if acct.Source != AccountEnableBanking || acct.ConnectionStatus != ConnActive || acct.ConsentUntil == nil {
			t.Errorf("linked account = %+v", acct)
		}
	}
	if !slices.ContainsFunc(accts, func(x Account) bool { return x.ID == fileAcct.ID && x.ProviderUID == "acc-giro" }) {
		t.Errorf("file account was not linked: %+v", accts)
	}
	// Every account of a fresh link, including the one that was already known (fileAcct, a
	// re-link), syncs from the household start: right after the SCA banks give the most history.
	if syncs := jobsOf[SyncAccountArgs](f.jobs); len(syncs) != 2 ||
		slices.ContainsFunc(syncs, func(a SyncAccountArgs) bool { return !a.FromStart || a.Scheduled }) {
		t.Errorf("first syncs queued = %+v", syncs)
	}
	// The session id is sealed at rest.
	var stored string
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT session_sealed FROM bank_connections WHERE id = $1`, *a.ConnectionID).Scan(&stored)
	}); err != nil || strings.Contains(stored, "sess-1") {
		t.Fatalf("stored session = %q %v", stored, err)
	}
	if kinds := f.eventKinds(t, f.hh.A, *a.ConnectionID); !slices.Equal(kinds, []string{KindBankLinked}) {
		t.Errorf("connection events = %v", kinds)
	}
	st, err := f.bank.Status(ctx, f.hh.A)
	if err != nil || !st.Configured || len(st.Connections) != 1 || len(st.Connections[0].Accounts) != 2 || len(st.Attempts) != 0 {
		t.Fatalf("status = %+v %v", st, err)
	}
	if st, _ := f.bank.Status(ctx, f.hh.B); len(st.Connections) != 0 {
		t.Errorf("spouse sees A's connections: %+v", st)
	}

	// The spouse links her own login to the same joint account after A shared it: it is skipped.
	share := scope.Household
	joint := accts[slices.IndexFunc(accts, func(x Account) bool { return x.ProviderUID == "acc-joint" })]
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, joint.ID, AccountPatch{Visibility: &share}); err != nil {
		t.Fatal(err)
	}
	f.provider.session = Session{ID: "sess-b", ValidUntil: t0.Add(90 * 24 * time.Hour), Accounts: []SessionAccount{
		{UID: "acc-joint-b", IBAN: "DE02120300000000202051", Name: "Gemeinschaftskonto"}}}
	idB, stateB := f.linkState(t, f.hh.B)
	if _, err := f.bank.Callback(ctx, f.hh.B, stateB, "code-b", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.bank.CompleteLink(ctx, f.hh.B, idB, false); err != nil {
		t.Fatal(err)
	}
	if mine, _ := f.svc.ListAccounts(ctx, f.hh.B, ListMine); len(mine) != 0 {
		t.Errorf("joint account duplicated for the spouse: %+v", mine)
	}
}

func TestBankLinkFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id, state := f.linkState(t, f.hh.A)
	if _, err := f.bank.Callback(ctx, f.hh.A, state, "", "access_denied"); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.attempt(t, f.hh.A, id); a.Status != LinkFailed || a.Error != "bank_denied" {
		t.Errorf("denied = %+v", a)
	}
	if kinds := f.eventKinds(t, f.hh.A, id); !slices.Equal(kinds, []string{KindBankLinkFailed}) {
		t.Errorf("events = %v", kinds)
	}
	// Retrying counts the tries.
	start, err := f.bank.StartLink(ctx, f.hh.A, "Musterbank", "DE", &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := f.attempt(t, f.hh.A, start.AttemptID); a.Tries != 2 {
		t.Errorf("tries = %d", a.Tries)
	}
	if _, err := f.bank.StartLink(ctx, f.hh.B, "Musterbank", "DE", &id, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse retries A's attempt: %v", err)
	}
	// A login that took too long.
	id2, state2 := f.linkState(t, f.hh.A)
	f.clock.Advance(2 * time.Hour)
	if _, err := f.bank.Callback(ctx, f.hh.A, state2, "code", ""); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.attempt(t, f.hh.A, id2); a.Error != "expired" {
		t.Errorf("late callback = %+v", a)
	}
	// A code the bank rejects: no retry, the attempt fails.
	id3, state3 := f.linkState(t, f.hh.A)
	if _, err := f.bank.Callback(ctx, f.hh.A, state3, "code", ""); err != nil {
		t.Fatal(err)
	}
	f.provider.sessErr = []error{&ProviderError{Status: 422, Code: "WRONG_AUTHORIZATION_CODE"}}
	if err := f.bank.CompleteLink(ctx, f.hh.A, id3, false); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.attempt(t, f.hh.A, id3); a.Status != LinkFailed || a.Error != "exchange_failed" {
		t.Errorf("rejected code = %+v", a)
	}
	// The last try of a transient failure gives up too.
	id4, state4 := f.linkState(t, f.hh.A)
	if _, err := f.bank.Callback(ctx, f.hh.A, state4, "code", ""); err != nil {
		t.Fatal(err)
	}
	f.provider.sessErr = []error{&ProviderError{Status: 503}}
	if err := f.bank.CompleteLink(ctx, f.hh.A, id4, true); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.attempt(t, f.hh.A, id4); a.Status != LinkFailed {
		t.Errorf("last try = %+v", a)
	}
	st, _ := f.bank.Status(ctx, f.hh.A)
	if len(st.Attempts) != 5 {
		t.Errorf("open attempts = %d", len(st.Attempts))
	}
	if _, err := f.bank.Callback(ctx, f.hh.A, "", "", ""); err != nil {
		t.Fatal(err)
	}
}

// linked returns a linked account of A after a completed flow.
func (f *fixture) linked(t *testing.T) Account {
	t.Helper()
	f.provider.session = Session{ID: "sess-1", ValidUntil: f.clock.Now().Add(180 * 24 * time.Hour), Accounts: []SessionAccount{
		{UID: "acc-1", IBAN: "DE89370400440532013000", Name: "Giro", Currency: "EUR"}}}
	id, state := f.linkState(t, f.hh.A)
	ctx := context.Background()
	if _, err := f.bank.Callback(ctx, f.hh.A, state, "code", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.bank.CompleteLink(ctx, f.hh.A, id, false); err != nil {
		t.Fatal(err)
	}
	accts, err := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if err != nil || len(accts) != 1 {
		t.Fatalf("accounts = %+v %v", accts, err)
	}
	return accts[0]
}

func TestBankSync(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	f.provider.txs = []RawTransaction{raw("2026-11-18", "-54.12", "REWE Markt GmbH", "Kartenzahlung"),
		raw("2026-11-15", "4120.00", "Arbeitgeber GmbH", "Gehalt")}
	at := day("2026-11-18")
	f.provider.balances = []Balance{{Type: "CLBD", Amount: decimal.RequireFromString("1180.44"), At: &at}}
	psu := &PSU{IP: "192.0.2.1", UserAgent: "Firefox"}
	res, err := f.bank.Sync(ctx, f.hh.A, acct.ID, psu, false)
	if err != nil || res.Imported != 2 {
		t.Fatalf("sync = %+v %v", res, err)
	}
	// The first sync asks from the household's "load data since" date (default 2025-01-01).
	if f.provider.lastPSU != psu || !f.provider.lastRange[0].Equal(day("2025-01-01")) || !f.provider.lastRange[1].Equal(day("2026-11-20")) {
		t.Errorf("first sync: psu=%v range=%v", f.provider.lastPSU, f.provider.lastRange)
	}
	got, _ := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if got[0].Balance == nil || got[0].Balance.StringFixed(2) != "1180.44" || got[0].SyncedThrough == nil || got[0].LastSyncedAt == nil {
		t.Errorf("account after sync = %+v", got[0])
	}
	// The next sync overlaps a week; known bookings are duplicates.
	res, err = f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false)
	if err != nil || res.Imported != 0 || res.Duplicates != 2 || !f.provider.lastRange[0].Equal(day("2026-11-13")) {
		t.Errorf("second sync = %+v %v range=%v", res, err, f.provider.lastRange)
	}
	// The spouse cannot sync A's account.
	if _, err := f.bank.Sync(ctx, f.hh.B, acct.ID, nil, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse sync: %v", err)
	}
	// Scheduled syncs: two a day.
	calls := f.provider.txCalls
	for i := range 3 {
		_, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, true)
		if (i < 2) != (err == nil) || (i == 2 && !errors.Is(err, errQuota)) {
			t.Errorf("scheduled sync %d: %v", i, err)
		}
	}
	if f.provider.txCalls != calls+2 {
		t.Errorf("provider calls = %d", f.provider.txCalls-calls)
	}
	f.clock.Advance(24 * time.Hour)
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, true); err != nil {
		t.Errorf("next day: %v", err)
	}
	// A rate limit is noted, not an event; the job snoozes.
	f.provider.txErr = &jobs.RateLimitError{Service: "enablebanking", RetryAfter: time.Minute}
	w := &SyncAccountWorker{bank: f.bank}
	r, err := jobstest.Run(t, f.db, w, SyncAccountArgs{ScopedArgs: jobs.Scoped(f.hh.A), AccountID: acct.ID}, nil)
	if err != nil || r.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("429 job: %+v %v", r, err)
	}
	if got, _ := f.svc.ListAccounts(ctx, f.hh.A, ListMine); got[0].LastSyncError != "rate_limited" {
		t.Errorf("sync error = %q", got[0].LastSyncError)
	}
	// A gone consent expires the connection and tells the owner.
	f.provider.txErr = errors.Join(ErrConsentExpired, &ProviderError{Status: 401, Code: "EXPIRED_SESSION"})
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); !errors.Is(err, ErrConsentExpired) {
		t.Fatalf("expired: %v", err)
	}
	got, _ = f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if got[0].ConnectionStatus != ConnExpired || got[0].LastSyncError != "consent_expired" {
		t.Errorf("after expiry = %+v", got[0])
	}
	if kinds := f.eventKinds(t, f.hh.A, acct.ID); !slices.Contains(kinds, KindSyncFailed) {
		t.Errorf("account events = %v", kinds)
	}
	calls = f.provider.txCalls
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); !errors.Is(err, ErrConsentExpired) || f.provider.txCalls != calls {
		t.Errorf("sync of an expired connection called the bank: %v", err)
	}
	r, err = jobstest.Run(t, f.db, w, SyncAccountArgs{ScopedArgs: jobs.Scoped(f.hh.A), AccountID: acct.ID}, nil)
	if err != nil || r.EventKind != river.EventKindJobCompleted {
		t.Errorf("expired job: %+v %v", r, err)
	}
	// A file account cannot sync.
	file := f.account(t, f.hh.A, "DE75512108001245126199", scope.Private)
	if _, err := f.bank.Sync(ctx, f.hh.A, file.ID, nil, false); !errors.Is(err, ErrNotLinked) {
		t.Errorf("file account sync: %v", err)
	}
}

func TestConsentUpkeepAndRevoke(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if kinds := f.eventKinds(t, f.hh.A, *acct.ConnectionID); slices.Contains(kinds, KindConsentExpiring) {
		t.Fatal("reminder half a year early")
	}
	f.clock.Advance(170 * 24 * time.Hour) // 10 days left
	for range 2 {
		if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	for _, k := range f.eventKinds(t, f.hh.A, *acct.ConnectionID) {
		if k == KindConsentExpiring {
			n++
		}
	}
	if n != 1 {
		t.Errorf("consent_expiring published %d times", n)
	}
	if kinds := f.eventKinds(t, f.hh.B, *acct.ConnectionID); len(kinds) != 0 {
		t.Errorf("spouse sees A's connection events: %v", kinds)
	}
	f.clock.Advance(11 * 24 * time.Hour)
	if err := f.bank.CheckConsents(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	got, _ := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if got[0].ConnectionStatus != ConnExpired {
		t.Errorf("after the end = %+v", got[0])
	}
	// The upkeep job also sweeps categorisation.
	w := &UpkeepUserWorker{db: f.db, bank: f.bank, ins: f.jobs}
	if _, err := jobstest.Run(t, f.db, w, UpkeepUserArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil); err != nil {
		t.Fatal(err)
	}
	if len(jobsOf[CategorizeArgs](f.jobs)) == 0 {
		t.Error("upkeep queued no categorisation")
	}

	// Revoke ends the session at the bank (with the unsealed id) and keeps the account.
	f2 := newFixture(t)
	acct2 := f2.linked(t)
	if err := f2.bank.Revoke(ctx, f2.hh.B, *acct2.ConnectionID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse revoke: %v", err)
	}
	if err := f2.bank.Revoke(ctx, f2.hh.A, *acct2.ConnectionID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f2.provider.deleted, []string{"sess-1"}) {
		t.Errorf("deleted sessions = %v", f2.provider.deleted)
	}
	got, _ = f2.svc.ListAccounts(ctx, f2.hh.A, ListMine)
	if len(got) != 1 || got[0].ConnectionStatus != ConnRevoked {
		t.Errorf("after revoke = %+v", got)
	}
	if st, _ := f2.bank.Status(ctx, f2.hh.A); len(st.Connections) != 0 {
		t.Errorf("revoked connection still listed: %+v", st.Connections)
	}
}

func TestPeriodicFanOut(t *testing.T) {
	f := newFixture(t)
	acct := f.linked(t)
	w := &PeriodicSyncWorker{db: f.db, ins: f.jobs}
	if _, err := jobstest.Run(t, f.db, w, PeriodicSyncArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	var members []scope.Scope
	for _, a := range jobsOf[SyncUserArgs](f.jobs) {
		members = append(members, a.Scope())
	}
	if !slices.Contains(members, f.hh.A) || !slices.Contains(members, f.hh.B) {
		t.Fatalf("fan-out = %v", members)
	}
	u := &SyncUserWorker{db: f.db, ins: f.jobs}
	before := len(jobsOf[SyncAccountArgs](f.jobs))
	if _, err := jobstest.Run(t, f.db, u, SyncUserArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, u, SyncUserArgs{ScopedArgs: jobs.Scoped(f.hh.B)}, nil); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[SyncAccountArgs](f.jobs)[before:]
	if len(syncs) != 1 || syncs[0].AccountID != acct.ID || !syncs[0].Scheduled || syncs[0].Scope() != f.hh.A {
		t.Fatalf("scheduled syncs = %+v", syncs)
	}
	up := &PeriodicUpkeepWorker{db: f.db, ins: f.jobs}
	if _, err := jobstest.Run(t, f.db, up, PeriodicUpkeepArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(jobsOf[UpkeepUserArgs](f.jobs)); n < 2 {
		t.Errorf("upkeep fan-out = %d", n)
	}
}

func TestDailyAt(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	s := dailyAt{loc: berlin, times: [][2]int{{6, 15}, {18, 15}}}
	tests := []struct{ now, want string }{
		{"2026-11-20T04:00:00Z", "2026-11-20T06:15:00+01:00"},
		{"2026-11-20T05:15:00Z", "2026-11-20T18:15:00+01:00"},
		{"2026-11-20T20:00:00Z", "2026-11-21T06:15:00+01:00"},
	}
	for _, tc := range tests {
		now, _ := time.Parse(time.RFC3339, tc.now)
		want, _ := time.Parse(time.RFC3339, tc.want)
		if got := s.Next(now); !got.Equal(want) {
			t.Errorf("Next(%s) = %s, want %s", tc.now, got, want)
		}
	}
	if len(periodicJobs(berlin)) != 2 {
		t.Error("periodic jobs")
	}
}

func TestCompleteLinkWorker(t *testing.T) {
	f := newFixture(t)
	f.provider.session = Session{ID: "s", ValidUntil: t0.Add(time.Hour),
		Accounts: []SessionAccount{{UID: "acc-w", IBAN: "DE02120300000000202051", Name: "Giro", Currency: "EUR"}}}
	id, state := f.linkState(t, f.hh.A)
	if _, err := f.bank.Callback(context.Background(), f.hh.A, state, "code", ""); err != nil {
		t.Fatal(err)
	}
	f.provider.sessErr = []error{&ProviderError{Status: 500}}
	w := &CompleteLinkWorker{bank: f.bank}
	r, err := jobstest.Run(t, f.db, w, CompleteLinkArgs{ScopedArgs: jobs.Scoped(f.hh.A), AttemptID: id}, nil)
	if err == nil && r.EventKind == river.EventKindJobCompleted {
		t.Fatalf("transient failure completed the job")
	}
	r, err = jobstest.Run(t, f.db, w, CompleteLinkArgs{ScopedArgs: jobs.Scoped(f.hh.A), AttemptID: id}, nil)
	if err != nil || r.EventKind != river.EventKindJobCompleted {
		t.Fatalf("retry: %+v %v", r, err)
	}
	if a, _ := f.attempt(t, f.hh.A, id); a.Status != LinkCompleted {
		t.Errorf("attempt = %+v", a)
	}
	r, err = jobstest.Run(t, f.db, w, CompleteLinkArgs{ScopedArgs: jobs.Scoped(f.hh.A), AttemptID: uuid.New()}, nil)
	if err != nil || r.EventKind != river.EventKindJobCancelled {
		t.Errorf("unknown attempt: %+v %v", r, err)
	}
}
