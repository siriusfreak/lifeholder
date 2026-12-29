package subscriptions

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// poolRows counts the non-rejected payment rows of a subscription A sees (every one of a shared
// pool on the joint account).
func poolRows(t *testing.T, f *fixture, subID uuid.UUID) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM subscription_pool_payments WHERE subscription_id = $1
			AND NOT rejected`, subID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func behindFor(t *testing.T, f *fixture, s scope.Scope, memberID uuid.UUID) *time.Time {
	t.Helper()
	var out *time.Time
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT behind_for FROM subscription_pool_members WHERE id = $1`, memberID).Scan(&out)
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Both members' runs at once (every change of a shared subscription queues both): one credit of the
// joint account pays the participant once.
func TestPoolConcurrentRunsCountACreditOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, joint := spotifyPool(t, f, true)
	joined := d("2026-06-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", IBANs: []string{annaIBAN}, JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	m := v.State.Members[0].Member
	for i := range 5 {
		on := addMonths(d("2026-06-06"), i).Format(time.DateOnly)
		f.credit(A.UserID, joint, true, "Anna", annaIBAN, "Spotify", "9.00", on)
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j, s := range []scope.Scope{A, B} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[j] = f.svc.MatchPools(ctx, s)
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		if n := poolRows(t, f, sub.ID); n != i+1 {
			t.Fatalf("round %d: %d payment rows", i, n)
		}
	}
	for _, s := range []scope.Scope{A, B, A} {
		if _, err := f.svc.MatchPools(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	va, _ := f.svc.Pool(ctx, A, sub.ID)
	vb, _ := f.svc.Pool(ctx, B, sub.ID)
	if pa, pb := memberByName(t, va, "Аня").Paid, memberByName(t, vb, "Аня").Paid; !pa.Equal(dec("45")) || !pb.Equal(dec("45")) ||
		poolRows(t, f, sub.ID) != 5 {
		t.Errorf("paid as A %v, as B %v, rows %d", pa, pb, poolRows(t, f, sub.ID))
	}
	// The database refuses a second row for the credit by the other member.
	var txID, owner uuid.UUID
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT transaction_id, owner_id FROM subscription_pool_payments WHERE subscription_id = $1
			AND NOT rejected LIMIT 1`, sub.ID).Scan(&txID, &owner)
	}); err != nil {
		t.Fatal(err)
	}
	other := B
	if owner == B.UserID {
		other = A
	}
	err = f.db.InScope(ctx, other, func(tx pgx.Tx) error {
		mid := m.ID
		_, err := insertPoolPayment(ctx, tx, other, PoolPayment{SubscriptionID: sub.ID, Visibility: scope.Household, MemberID: &mid,
			Kind: PayBank, TransactionID: &txID, PaidOn: d("2026-06-06"), Amount: dec("9"), Currency: "EUR"})
		return err
	})
	if !errors.Is(err, errPoolCreditTaken) {
		t.Errorf("a second row for the credit: %v", err)
	}
}

// The latest decision of either member stands: B assigning A's assigned credit to someone else
// moves it, and B's rejection takes it out of the pool.
func TestPoolAssignReplacesTheOtherMembersDecision(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, joint := spotifyPool(t, f, true)
	joined := d("2026-10-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", JoinedOn: &joined}, {Name: "Боря", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	anya, borya := memberByName(t, v, "Аня").Member.ID, memberByName(t, v, "Боря").Member.ID
	x := f.credit(A.UserID, joint, true, "Someone", "", "Danke", "6.00", "2026-10-07")
	if _, err := f.svc.AssignPoolCredit(ctx, A, sub.ID, x.ID, &anya); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AssignPoolCredit(ctx, B, sub.ID, x.ID, &borya); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{A, B} {
		v, err := f.svc.Pool(ctx, s, sub.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a, b := memberByName(t, v, "Аня").Paid, memberByName(t, v, "Боря").Paid; !a.IsZero() || !b.Equal(dec("6")) ||
			!v.State.Collected.Equal(dec("6")) {
			t.Errorf("after B's assignment: Аня %v Боря %v collected %v", a, b, v.State.Collected)
		}
	}
	if _, err := f.svc.AssignPoolCredit(ctx, B, sub.ID, x.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{A, B} {
		if _, err := f.svc.MatchPools(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	v, _ = f.svc.Pool(ctx, A, sub.ID)
	if !v.State.Collected.IsZero() || poolRows(t, f, sub.ID) != 0 {
		t.Errorf("after B's rejection: collected %v, rows %d", v.State.Collected, poolRows(t, f, sub.ID))
	}
}

// A changed share applies from the next charge: what was charged keeps its split, unless the
// person says the change is a correction.
func TestPoolShareChangeKeepsThePast(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, _ := spotifyPool(t, f, false)
	joined := d("2026-01-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	m := v.State.Members[0]
	if !m.Due.Equal(dec("99")) {
		t.Fatalf("due %v", m.Due)
	}
	v, err = f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{ID: &m.Member.ID, Name: "Аня", ShareKind: ShareFixed,
		ShareValue: ptrDec("3")}})
	if err != nil {
		t.Fatal(err)
	}
	if m = v.State.Members[0]; !m.Due.Equal(dec("99")) || !m.SharePerPeriod.Equal(dec("3")) || len(m.Member.ShareHistory) != 1 ||
		!m.Member.ShareHistory[0].Until.Equal(f.svc.today()) {
		t.Errorf("from now on: due %v share %v history %+v", m.Due, m.SharePerPeriod, m.Member.ShareHistory)
	}
	// Saving again without a change keeps the history.
	if v, err = f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{ID: &m.Member.ID, Name: "Аня", ShareKind: ShareFixed,
		ShareValue: ptrDec("3.00")}}); err != nil || !v.State.Members[0].Due.Equal(dec("99")) {
		t.Errorf("unchanged save: %v %v", err, v.State.Members[0].Due)
	}
	// A correction since the join rewrites every charge.
	v, err = f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{ID: &m.Member.ID, Name: "Аня", ShareKind: ShareFixed,
		ShareValue: ptrDec("4"), ShareSince: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	if m = v.State.Members[0]; !m.Due.Equal(dec("44")) || len(m.Member.ShareHistory) != 0 {
		t.Errorf("correction: due %v history %+v", m.Due, m.Member.ShareHistory)
	}
}

// Аня pays into B's private account: A (the owner) counts it from B's private total, so no
// «behind» to-do and no debt; B's card never lists A's pool (owed to A, not B).
func TestPoolOtherMembersPrivatePayments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, _ := spotifyPool(t, f, true)
	joined := d("2026-09-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", IBANs: []string{annaIBAN}, JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	m := v.State.Members[0].Member
	key := poolTaskKey(m.ID, d("2026-09-05"), 0)
	if _, ok := f.tasks.tasks[key]; !ok {
		t.Fatalf("no «behind» to-do: %v", f.tasks.tasks)
	}
	if debts, _ := f.svc.PoolDebts(ctx, B); len(debts) != 0 {
		t.Errorf("B's card lists A's pool: %+v", debts)
	}
	bAcc := uuid.New()
	f.bk.accs = append(f.bk.accs, finport.AccountRef{ID: bAcc, OwnerID: B.UserID, Name: "Bs Konto"})
	f.credit(B.UserID, bAcc, false, "Anna", annaIBAN, "Spotify Sep-Nov", "27.00", "2026-11-10")
	if _, err := f.svc.MatchPools(ctx, B); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	va, err := f.svc.Pool(ctx, A, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a := memberByName(t, va, "Аня"); !a.Paid.Equal(dec("27")) || !a.Owes.IsZero() || len(va.Payments) != 0 ||
		!va.State.HiddenPaid.Equal(dec("27")) {
		t.Errorf("A's view: paid %v owes %v, %d payments seen", a.Paid, a.Owes, len(va.Payments))
	}
	if !slices.Contains(f.tasks.closed, key) || behindFor(t, f, A, m.ID) != nil {
		t.Errorf("the to-do stayed open: %v", f.tasks.closed)
	}
	if debts, _ := f.svc.PoolDebts(ctx, A); len(debts) != 0 {
		t.Errorf("A's debts %+v", debts)
	}
	// B's payment unassigned: the total goes with it.
	vb, _ := f.svc.Pool(ctx, B, sub.ID)
	if _, err := f.svc.DeletePoolPayment(ctx, B, sub.ID, vb.Payments[0].ID); err != nil {
		t.Fatal(err)
	}
	if va, _ = f.svc.Pool(ctx, A, sub.ID); !va.State.HiddenPaid.IsZero() {
		t.Errorf("hidden after the unassignment %v", va.State.HiddenPaid)
	}
}

// Unsharing the account makes the subscription private in the detection run, and its
// participants (names, IBANs) with it at once.
func TestPoolMembersFollowTheDetectedVisibility(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, joint := spotifyPool(t, f, true)
	if _, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", IBANs: []string{annaIBAN}}}); err != nil {
		t.Fatal(err)
	}
	for i := range f.bk.accs {
		if f.bk.accs[i].ID == joint {
			f.bk.accs[i].Shared = false
		}
	}
	for i := range f.bk.all {
		if f.bk.all[i].AccountID == joint {
			f.bk.all[i].Shared = false
		}
	}
	f.refresh(t, A)
	if got := f.list(t, A)["Spotify"]; got.Visibility != scope.Private {
		t.Fatalf("visibility %s", got.Visibility)
	}
	var seen int
	if err := f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM subscription_pool_members WHERE subscription_id = $1`, sub.ID).Scan(&seen)
	}); err != nil || seen != 0 {
		t.Errorf("B still sees %d participants (%v)", seen, err)
	}
}

// Removing a participant, ending the pool or deleting the subscription closes their «behind» to-do.
func TestPoolRemovedParticipantClosesTheirToDo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, _ := spotifyPool(t, f, false)
	joined := d("2026-09-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Boris Klein", JoinedOn: &joined},
		{Name: "Аня", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	boris, anya := memberByName(t, v, "Boris Klein").Member, memberByName(t, v, "Аня").Member
	bk, ak := poolTaskKey(boris.ID, d("2026-09-05"), 0), poolTaskKey(anya.ID, d("2026-09-05"), 0)
	if _, ok := f.tasks.tasks[bk]; !ok {
		t.Fatalf("no to-do for Boris: %v", f.tasks.tasks)
	}
	if _, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{ID: &anya.ID, Name: "Аня"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.tasks.closed, bk) || slices.Contains(f.tasks.closed, ak) {
		t.Errorf("after removing Boris: closed %v", f.tasks.closed)
	}
	if _, err := f.svc.SetPoolMembers(ctx, A, sub.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.tasks.closed, ak) {
		t.Errorf("after ending the pool: closed %v", f.tasks.closed)
	}
	// A manual subscription deleted with its participants.
	man, err := f.svc.Create(ctx, A, NewSubscription{Name: "Familienkonto", Amount: dec("10.00"), Cadence: Monthly})
	if err != nil {
		t.Fatal(err)
	}
	v, err = f.svc.SetPoolMembers(ctx, A, man.ID, []PoolMemberInput{{Name: "Вика"}})
	if err != nil {
		t.Fatal(err)
	}
	vika := v.State.Members[0].Member.ID
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE subscription_pool_members SET behind_for = '2026-10-01' WHERE id = $1`, vika)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, A, man.ID); err != nil {
		t.Fatal(err)
	}
	if k := poolTaskKey(vika, d("2026-10-01"), 0); !slices.Contains(f.tasks.closed, k) {
		t.Errorf("after deleting the subscription: closed %v", f.tasks.closed)
	}
}

// A to-do that could not be opened or closed is tried again by the next run: behind_for only
// moves once the tasks module took the change.
func TestPoolToDoSyncRetries(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, acc := spotifyPool(t, f, false)
	joined := d("2026-09-01")
	f.tasks.failCreate = 1
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Boris Klein", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	boris := v.State.Members[0].Member
	key := poolTaskKey(boris.ID, d("2026-09-05"), 0)
	if _, ok := f.tasks.tasks[key]; ok || behindFor(t, f, A, boris.ID) != nil {
		t.Fatalf("the failed to-do counts as open: %v", behindFor(t, f, A, boris.ID))
	}
	if res, err := f.svc.MatchPools(ctx, A); err != nil || res.Tasks != 1 {
		t.Fatalf("retry %+v %v", res, err)
	}
	if b := behindFor(t, f, A, boris.ID); b == nil || !b.Equal(d("2026-09-05")) {
		t.Fatalf("behind_for %v", b)
	}
	// Boris pays up while closing fails: the next run closes it.
	f.credit(A.UserID, acc, false, "Boris Klein", "", "Spotify", "27.00", "2026-11-12")
	f.tasks.failClose = 1
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.tasks.closed, key) || behindFor(t, f, A, boris.ID) == nil {
		t.Fatalf("closed %v behind_for %v", f.tasks.closed, behindFor(t, f, A, boris.ID))
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.tasks.closed, key) || behindFor(t, f, A, boris.ID) != nil {
		t.Errorf("after the retry: closed %v behind_for %v", f.tasks.closed, behindFor(t, f, A, boris.ID))
	}
}

// A participant who looked paid and is behind again for the same first unpaid charge (the credit
// rejected) gets a new «behind» to-do: the closed one keeps its key in the tasks module.
func TestPoolBehindAgainReopensAToDo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, acc := spotifyPool(t, f, false)
	joined := d("2026-09-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Boris Klein", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	boris := v.State.Members[0].Member
	first, second := poolTaskKey(boris.ID, d("2026-09-05"), 0), poolTaskKey(boris.ID, d("2026-09-05"), 1)
	prefix := poolTaskPrefix + boris.ID.String() + ":"
	if open := f.tasks.openWithPrefix(prefix); !slices.Equal(open, []string{first}) {
		t.Fatalf("open to-dos %v", open)
	}
	paid := f.credit(A.UserID, acc, false, "Boris Klein", "", "Spotify", "27.00", "2026-11-12")
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	if open := f.tasks.openWithPrefix(prefix); len(open) != 0 {
		t.Fatalf("paid up, open to-dos %v", open)
	}
	// The credit was not his share after all.
	if _, err := f.svc.AssignPoolCredit(ctx, A, sub.ID, paid.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	if open := f.tasks.openWithPrefix(prefix); !slices.Equal(open, []string{second}) {
		t.Errorf("behind again, open to-dos %v", open)
	}
	if b := behindFor(t, f, A, boris.ID); b == nil || !b.Equal(d("2026-09-05")) {
		t.Errorf("behind_for %v", b)
	}
}

// creditLinks counts the settles links of pool payments to booking txID, whoever's (as A and as B:
// each sees their own and the household ones).
func creditLinks(t *testing.T, f *fixture, txID uuid.UUID) int {
	t.Helper()
	ids := map[uuid.UUID]bool{}
	for _, s := range []scope.Scope{f.hh.A, f.hh.B} {
		if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
			rows, err := tx.Query(context.Background(), `SELECT id FROM evidence_links WHERE from_kind = $1 AND to_id = $2`,
				poolLinkKind, txID)
			if err != nil {
				return err
			}
			got, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			for _, id := range got {
				ids[id] = true
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return len(ids)
}

// The other member removing or reassigning a shared payment takes the recorder's settles link with
// it in the same transaction: no orphan link leaves the credit looking taken to receivables.
func TestPoolOtherMemberRemovesTheRecordersLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, joint := spotifyPool(t, f, true)
	joined := d("2026-10-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", JoinedOn: &joined}, {Name: "Боря", JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	anya, borya := memberByName(t, v, "Аня").Member.ID, memberByName(t, v, "Боря").Member.ID

	// A assigns, B deletes the payment.
	x := f.credit(A.UserID, joint, true, "Someone", "", "Danke", "6.00", "2026-10-07")
	if _, err := f.svc.AssignPoolCredit(ctx, A, sub.ID, x.ID, &anya); err != nil {
		t.Fatal(err)
	}
	if n := creditLinks(t, f, x.ID); n != 1 {
		t.Fatalf("links after A's assignment: %d", n)
	}
	vb, err := f.svc.Pool(ctx, B, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(vb.Payments, func(p PoolPayment) bool { return p.TransactionID != nil && *p.TransactionID == x.ID })
	if i < 0 {
		t.Fatalf("B does not see the payment: %+v", vb.Payments)
	}
	if _, err := f.svc.DeletePoolPayment(ctx, B, sub.ID, vb.Payments[i].ID); err != nil {
		t.Fatal(err)
	}
	if n := creditLinks(t, f, x.ID); n != 0 {
		t.Errorf("links after B deleted A's payment: %d", n)
	}

	// A assigns, B gives the credit to someone else: only B's link stays.
	y := f.credit(A.UserID, joint, true, "Someone", "", "Danke", "7.00", "2026-10-08")
	if _, err := f.svc.AssignPoolCredit(ctx, A, sub.ID, y.ID, &anya); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AssignPoolCredit(ctx, B, sub.ID, y.ID, &borya); err != nil {
		t.Fatal(err)
	}
	var owners []uuid.UUID
	if err := f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT owner_id FROM evidence_links WHERE from_kind = $1 AND to_id = $2`, poolLinkKind, y.ID)
		if err != nil {
			return err
		}
		owners, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := creditLinks(t, f, y.ID); n != 1 || len(owners) != 1 || owners[0] != B.UserID {
		t.Errorf("links after B's reassignment: %d, owners %v", n, owners)
	}
}

// poolJobs lists the members whose pool run was queued since the recorder was last reset.
func poolJobs(f *fixture) map[uuid.UUID]bool {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	out := map[uuid.UUID]bool{}
	for _, a := range f.jobs.args {
		if p, ok := a.(PoolArgs); ok {
			out[p.UserID] = true
		}
	}
	return out
}

// privateTotals counts the private-total rows of a subscription as s sees them.
func privateTotals(t *testing.T, f *fixture, s scope.Scope, subID uuid.UUID) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM subscription_pool_private_totals WHERE subscription_id = $1`,
			subID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Unsharing a subscription queues the pool run of both members: the other member's private totals
// go at once (their private bank payments no longer count), not on their next daily run. Sharing it
// again queues both too.
func TestPoolVisibilityChangeQueuesEveryMember(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, joint := spotifyPool(t, f, true)
	joined := d("2026-09-01")
	if _, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", IBANs: []string{annaIBAN}, JoinedOn: &joined}}); err != nil {
		t.Fatal(err)
	}
	bAcc := uuid.New()
	f.bk.accs = append(f.bk.accs, finport.AccountRef{ID: bAcc, OwnerID: B.UserID, Name: "Bs Konto"})
	f.credit(B.UserID, bAcc, false, "Anna", annaIBAN, "Spotify Sep-Nov", "27.00", "2026-11-10")
	if _, err := f.svc.MatchPools(ctx, B); err != nil {
		t.Fatal(err)
	}
	if n := privateTotals(t, f, A, sub.ID); n != 1 {
		t.Fatalf("private totals before: %d", n)
	}
	setShared := func(shared bool) {
		for i := range f.bk.accs {
			if f.bk.accs[i].ID == joint {
				f.bk.accs[i].Shared = shared
			}
		}
		for i := range f.bk.all {
			if f.bk.all[i].AccountID == joint {
				f.bk.all[i].Shared = shared
			}
		}
	}
	f.jobs.mu.Lock()
	f.jobs.args = nil
	f.jobs.mu.Unlock()
	setShared(false)
	f.refresh(t, A)
	if got := f.list(t, A)["Spotify"]; got.Visibility != scope.Private {
		t.Fatalf("visibility %s", got.Visibility)
	}
	if q := poolJobs(f); !q[A.UserID] || !q[B.UserID] {
		t.Fatalf("pool runs queued after unsharing: %v", q)
	}
	for _, s := range []scope.Scope{A, B} {
		if _, err := f.svc.MatchPools(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if n := privateTotals(t, f, B, sub.ID); n != 0 {
		t.Errorf("B's private totals linger: %d", n)
	}
	va, err := f.svc.Pool(ctx, A, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !va.State.HiddenPaid.IsZero() || !memberByName(t, va, "Аня").Paid.IsZero() {
		t.Errorf("A still counts B's private payment: hidden %v", va.State.HiddenPaid)
	}

	f.jobs.mu.Lock()
	f.jobs.args = nil
	f.jobs.mu.Unlock()
	setShared(true)
	f.refresh(t, A)
	if q := poolJobs(f); !q[A.UserID] || !q[B.UserID] {
		t.Errorf("pool runs queued after sharing again: %v", q)
	}
}
