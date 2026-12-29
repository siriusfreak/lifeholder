package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const annaIBAN = "DE89370400440532013000"

// spotifyPool detects a Spotify subscription (18.00 monthly on the 5th, January to November) paid
// from A's account (shared: the joint account) and returns it.
func spotifyPool(t *testing.T, f *fixture, shared bool) (Subscription, uuid.UUID) {
	t.Helper()
	A := f.hh.A
	acc := uuid.New()
	f.bk.accs = append(f.bk.accs, finport.AccountRef{ID: acc, OwnerID: A.UserID, Name: "Konto", Shared: shared})
	f.bk.add(monthlyBookings(A.UserID, acc, shared, "2026-01-05", 11, "18.00",
		finport.Booking{Name: "Spotify AB", MerchantKey: "spotify", MerchantName: "Spotify", CategoryKey: "subscriptions.streaming"})...)
	f.refresh(t, A)
	sub, ok := f.list(t, A)["Spotify"]
	if !ok {
		t.Fatalf("no Spotify: %v", keys(f.list(t, A)))
	}
	return sub, acc
}

func (f *fixture) credit(owner, acc uuid.UUID, shared bool, name, iban, purpose, amount, on string) finport.Booking {
	b := credit(name, iban, purpose, amount, on)
	b.OwnerID, b.AccountID, b.Shared, b.AccountName = owner, acc, shared, "Konto"
	f.bk.add(b)
	return b
}

func memberByName(t *testing.T, v PoolView, name string) poolMemberState {
	t.Helper()
	for _, m := range v.State.Members {
		if m.Member.Name == name {
			return m
		}
	}
	t.Fatalf("no participant %s", name)
	return poolMemberState{}
}

func poolLinks(t *testing.T, f *fixture, s scope.Scope) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT to_id FROM evidence_links WHERE from_kind = 'subscription_pool'
			AND to_kind = 'transaction' AND role = 'settles' ORDER BY to_id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPoolMatchingAndSummary(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, acc := spotifyPool(t, f, false)
	joined := d("2026-09-01")
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{
		{Name: "Аня", MatchWords: "Anna Schäfer", IBANs: []string{"de89 3704 0044 0532 0130 00"}, JoinedOn: &joined},
		{Name: "Boris Klein", JoinedOn: &joined},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.State.Members) != 2 || len(v.State.Charges) != 3 || !v.State.OwnerShare.Equal(dec("6")) {
		t.Fatalf("pool: %d members, %d charges, owner %v", len(v.State.Members), len(v.State.Charges), v.State.OwnerShare)
	}
	if got := memberByName(t, v, "Аня").Member.IBANs; !slices.Equal(got, []string{annaIBAN}) {
		t.Errorf("IBAN %v", got)
	}

	anna := f.credit(A.UserID, acc, false, "A. Schaefer", annaIBAN, "Spotify bis Nov", "18.00", "2026-09-10")
	boris := f.credit(A.UserID, acc, false, "BORIS KLEIN", "", "Spotify Sept", "6.00", "2026-09-08")
	pizza := f.credit(A.UserID, acc, false, "Boris Klein", "", "Pizza", "20.00", "2026-10-02")
	own := f.credit(A.UserID, acc, false, "Anna Schäfer", annaIBAN, "Spotify", "6.00", "2026-10-03")
	own.IsTransfer = true
	f.bk.all[len(f.bk.all)-1] = own
	recv := f.credit(A.UserID, acc, false, "Anna Schäfer", annaIBAN, "Spotify Okt", "6.00", "2026-10-10")
	// A receivable already settles this one (receivables' link): never a pool payment.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id, role)
			VALUES ($1, $2, 'receivable', gen_random_uuid(), 'transaction', $3, 'settles')`, A.UserID, A.HouseholdID, recv.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	res, err := f.svc.MatchPools(ctx, A)
	if err != nil || res.Matched != 2 || res.Tasks != 1 {
		t.Fatalf("run %+v %v", res, err)
	}
	again, err := f.svc.MatchPools(ctx, A)
	if err != nil || again.Matched != 0 || again.Released != 0 || again.Tasks != 0 {
		t.Fatalf("second run is not idempotent: %+v %v", again, err)
	}
	v, err = f.svc.Pool(ctx, A, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, b := memberByName(t, v, "Аня"), memberByName(t, v, "Boris Klein")
	if !a.Paid.Equal(dec("18")) || !a.Owes.IsZero() || !a.PaidUntil.Equal(d("2026-12-04")) || !a.LastPaidOn.Equal(d("2026-09-10")) {
		t.Errorf("Аня: paid %v owes %v until %v", a.Paid, a.Owes, a.PaidUntil)
	}
	if !b.Paid.Equal(dec("6")) || !b.Owes.Equal(dec("12")) || b.PeriodsBehind != 2 || !b.PaidUntil.Equal(d("2026-10-04")) {
		t.Errorf("Борис: paid %v owes %v behind %d until %v", b.Paid, b.Owes, b.PeriodsBehind, b.PaidUntil)
	}
	if !v.State.OwedToMe.Equal(dec("12")) || !v.State.Collected.Equal(dec("24")) || len(v.Payments) != 2 || v.Payments[0].BookingName == "" {
		t.Errorf("totals: owed %v collected %v payments %+v", v.State.OwedToMe, v.State.Collected, v.Payments)
	}
	if links := poolLinks(t, f, A); len(links) != 2 {
		t.Errorf("links %v", links)
	}
	// The to-dos opened when the participants were set (nothing paid yet) closed with the credits;
	// Борис's moved to his first unpaid charge.
	var tasks []tasksport.NewTask
	for _, x := range f.tasks.withPrefix(poolTaskPrefix) {
		if !slices.Contains(f.tasks.closed, x.DedupeKey) {
			tasks = append(tasks, x)
		}
	}
	if len(tasks) != 1 || !strings.Contains(tasks[0].Title, "Boris Klein") || !strings.Contains(tasks[0].Title, "12,00") {
		t.Fatalf("to-dos %+v", tasks)
	}
	debts, err := f.svc.PoolDebts(ctx, A)
	if err != nil || len(debts) != 1 || debts[0].Name != "Boris Klein" || !debts[0].Owes.Equal(dec("12")) {
		t.Fatalf("debts %+v %v", debts, err)
	}

	// Candidates: the pizza (a name without the subscription's word), not the transfer or the receivable's.
	cs, err := f.svc.PoolCandidates(ctx, A, sub.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, c := range cs {
		ids[c.Booking.ID] = true
	}
	if !ids[pizza.ID] || ids[own.ID] || ids[recv.ID] || ids[anna.ID] || ids[boris.ID] {
		t.Errorf("candidates %v", cs)
	}
	if _, err := f.svc.AssignPoolCredit(ctx, A, sub.ID, recv.ID, &b.Member.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("a receivable's credit assigned: %v", err)
	}

	// Cash pays Борис up: the to-do (the second episode: the one for 05.09 closed when it moved on) closes.
	v, err = f.svc.AddPoolPayment(ctx, A, sub.ID, NewPoolPayment{MemberID: b.Member.ID, Kind: PayCash, Amount: dec("12"), PaidOn: d("2026-11-15"),
		Note: "наличными"})
	if err != nil {
		t.Fatal(err)
	}
	if b = memberByName(t, v, "Boris Klein"); !b.Owes.IsZero() || !slices.Contains(f.tasks.closed, poolTaskKey(b.Member.ID, d("2026-10-05"), 1)) {
		t.Errorf("after cash: owes %v closed %v", b.Owes, f.tasks.closed)
	}
	// The pizza was his share after all: a person's assignment the run keeps.
	v, err = f.svc.AssignPoolCredit(ctx, A, sub.ID, pizza.ID, &b.Member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	v, _ = f.svc.Pool(ctx, A, sub.ID)
	if b = memberByName(t, v, "Boris Klein"); !b.Paid.Equal(dec("38")) || b.PeriodsAhead != 3 || !b.PaidUntil.Equal(d("2027-03-04")) {
		t.Errorf("after the assignment: paid %v ahead %d until %v", b.Paid, b.PeriodsAhead, b.PaidUntil)
	}

	// Unassigning Аня's credit rejects it for this pool: the run never gives it back.
	var annaPay uuid.UUID
	for _, p := range v.Payments {
		if p.TransactionID != nil && *p.TransactionID == anna.ID {
			annaPay = p.ID
		}
	}
	v, err = f.svc.DeletePoolPayment(ctx, A, sub.ID, annaPay)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	v, _ = f.svc.Pool(ctx, A, sub.ID)
	if a = memberByName(t, v, "Аня"); !a.Paid.IsZero() || !a.Owes.Equal(dec("18")) {
		t.Errorf("after the rejection: paid %v owes %v", a.Paid, a.Owes)
	}
	if links := poolLinks(t, f, A); slices.Contains(links, anna.ID) || !slices.Contains(links, pizza.ID) {
		t.Errorf("links after the rejection %v", links)
	}
	cs, _ = f.svc.PoolCandidates(ctx, A, sub.ID, false)
	if i := slices.IndexFunc(cs, func(c PoolCandidate) bool { return c.Booking.ID == anna.ID }); i < 0 || !cs[i].Rejected {
		t.Errorf("the rejected credit is no candidate: %+v", cs)
	}

	// A participant leaves the pool: their payments and links go with them.
	v, err = f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{ID: &a.Member.ID, Name: "Аня", IBANs: a.Member.IBANs}})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.State.Members) != 1 || !v.State.Members[0].Member.JoinedOn.Equal(joined) || len(v.Payments) != 0 {
		t.Errorf("after removing Борис: %+v %+v", v.State.Members, v.Payments)
	}
	if links := poolLinks(t, f, A); len(links) != 0 {
		t.Errorf("links left %v", links)
	}
	if list := f.list(t, A); list["Spotify"].PoolMembers != 1 {
		t.Errorf("list pool members %d", list["Spotify"].PoolMembers)
	}
}

func TestPoolValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, _ := spotifyPool(t, f, false)
	bad := [][]PoolMemberInput{
		{{Name: " "}},
		{{Name: "Аня", IBANs: []string{"no iban"}}},
		{{Name: "Аня", ShareKind: SharePercent}},
		{{Name: "Аня", ShareKind: SharePercent, ShareValue: ptrDec("60")}, {Name: "Боря", ShareKind: SharePercent, ShareValue: ptrDec("50")}},
		{{Name: "Аня", ShareKind: ShareFixed, ShareValue: ptrDec("-1")}},
		{{Name: "Аня", ShareKind: "weird"}},
		{{Name: "Аня", JoinedOn: ptrDay("2026-05-01"), LeftOn: ptrDay("2026-04-01")}},
	}
	for i, in := range bad {
		if _, err := f.svc.SetPoolMembers(ctx, A, sub.ID, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d: %v", i, err)
		}
	}
	v, err := f.svc.SetPoolMembers(ctx, A, sub.ID, []PoolMemberInput{{Name: "Аня", ShareKind: ShareFixed, ShareValue: ptrDec("5")}})
	if err != nil {
		t.Fatal(err)
	}
	// The default join is the last charge: the current period is shared.
	m := v.State.Members[0]
	if !m.Member.JoinedOn.Equal(d("2026-11-05")) || !m.Due.Equal(dec("5")) || !v.State.OwnerShare.Equal(dec("13")) {
		t.Errorf("default join %v due %v owner %v", m.Member.JoinedOn, m.Due, v.State.OwnerShare)
	}
	if _, err := f.svc.AddPoolPayment(ctx, A, sub.ID, NewPoolPayment{MemberID: m.Member.ID, Kind: PayProvider, Direction: DirOut,
		Amount: dec("5"), PaidOn: d("2026-11-01")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("provider out: %v", err)
	}
	if _, err := f.svc.AddPoolPayment(ctx, A, sub.ID, NewPoolPayment{MemberID: uuid.New(), Kind: PayCash, Amount: dec("5"),
		PaidOn: d("2026-11-01")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown participant: %v", err)
	}
	// Аня paid December to the provider herself: a charge of the pool, and her payment.
	v, err = f.svc.AddPoolPayment(ctx, A, sub.ID, NewPoolPayment{MemberID: m.Member.ID, Kind: PayProvider, Amount: dec("18"),
		PaidOn: d("2026-11-19")})
	if err != nil {
		t.Fatal(err)
	}
	if m = v.State.Members[0]; len(v.State.Charges) != 2 || !m.Due.Equal(dec("10")) || !m.Paid.Equal(dec("18")) || !m.Owes.Equal(dec("-8")) {
		t.Errorf("provider: %d due %v paid %v", len(v.State.Charges), m.Due, m.Paid)
	}
	// An empty list ends the pool.
	if v, err = f.svc.SetPoolMembers(ctx, A, sub.ID, nil); err != nil || len(v.State.Members) != 0 {
		t.Errorf("end: %v %+v", err, v.State.Members)
	}
}

func TestPoolSpouseVisibility(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	shared, joint := spotifyPool(t, f, true)
	if shared.Visibility != scope.Household {
		t.Fatalf("visibility %s", shared.Visibility)
	}
	priv := uuid.New()
	f.bk.accs = append(f.bk.accs, finport.AccountRef{ID: priv, OwnerID: A.UserID, Name: "Girokonto"})
	f.bk.add(monthlyBookings(A.UserID, priv, false, "2026-01-07", 11, "12.99",
		finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix", CategoryKey: "subscriptions.streaming"})...)
	f.refresh(t, A)
	netflix := f.list(t, A)["Netflix"]

	// B manages the shared pool: the participant row stays A's (co-owned).
	joined := d("2026-10-01")
	v, err := f.svc.SetPoolMembers(ctx, B, shared.ID, []PoolMemberInput{{Name: "Аня", IBANs: []string{annaIBAN}, JoinedOn: &joined}})
	if err != nil {
		t.Fatal(err)
	}
	m := v.State.Members[0]
	if m.Member.OwnerID != A.UserID || m.Member.Visibility != scope.Household || !v.Editable {
		t.Fatalf("co-owned member %+v", m.Member)
	}
	// Each member's run matches the credits they see: the joint account's credit is shared, A's
	// private account's stays A's.
	jointCredit := f.credit(A.UserID, joint, true, "Anna", annaIBAN, "Spotify", "9.00", "2026-10-06")
	privCredit := f.credit(A.UserID, priv, false, "Anna", annaIBAN, "Spotify", "9.00", "2026-11-06")
	if _, err := f.svc.MatchPools(ctx, B); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	va, err := f.svc.Pool(ctx, A, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	vb, err := f.svc.Pool(ctx, B, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	// B counts A's private credit as an amount only (subscription_pool_private_totals): no booking, no day.
	if pa, pb := va.State.Members[0].Paid, vb.State.Members[0].Paid; !pa.Equal(dec("18")) || !pb.Equal(dec("18")) ||
		!vb.State.HiddenPaid.Equal(dec("9")) || !va.State.HiddenPaid.IsZero() {
		t.Errorf("paid as A %v, as B %v (hidden %v)", pa, pb, vb.State.HiddenPaid)
	}
	for _, p := range vb.Payments {
		if p.TransactionID != nil && *p.TransactionID == privCredit.ID {
			t.Error("B sees A's private credit")
		}
	}
	if i := slices.IndexFunc(va.Payments, func(p PoolPayment) bool { return *p.TransactionID == jointCredit.ID }); i < 0 ||
		va.Payments[i].OwnerID != B.UserID || va.Payments[i].Visibility != scope.Household {
		t.Errorf("the joint credit's payment %+v", va.Payments)
	}
	// B's cash entry on the shared pool is shared.
	if v, err = f.svc.AddPoolPayment(ctx, B, shared.ID, NewPoolPayment{MemberID: m.Member.ID, Kind: PayCash, Amount: dec("1"),
		PaidOn: d("2026-11-10")}); err != nil {
		t.Fatal(err)
	}
	if va, _ = f.svc.Pool(ctx, A, shared.ID); !va.State.Members[0].Paid.Equal(dec("19")) {
		t.Errorf("A after B's cash: %v", va.State.Members[0].Paid)
	}

	// A's private pool is not B's to see or change.
	if _, err := f.svc.SetPoolMembers(ctx, A, netflix.ID, []PoolMemberInput{{Name: "Боря"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Pool(ctx, B, netflix.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B reads A's private pool: %v", err)
	}
	if _, err := f.svc.SetPoolMembers(ctx, B, netflix.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("B changes A's private pool: %v", err)
	}
	var seen int
	if err := f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM subscription_pool_members WHERE subscription_id = $1`, netflix.ID).Scan(&seen)
	}); err != nil || seen != 0 {
		t.Errorf("B sees %d private participants (%v)", seen, err)
	}
	debts, err := f.svc.PoolDebts(ctx, B)
	if err != nil || slices.ContainsFunc(debts, func(x PoolDebt) bool { return x.SubscriptionID == netflix.ID }) {
		t.Errorf("B's debts %+v %v", debts, err)
	}
	// B may not insert a participant that is B's own on A's private subscription (RLS).
	err = f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO subscription_pool_members (owner_id, household_id, visibility, subscription_id, name,
			joined_on) VALUES ($1, $2, 'household', $3, 'x', '2026-01-01')`, A.UserID, B.HouseholdID, netflix.ID)
		return err
	})
	if err == nil {
		t.Error("B inserted into A's private pool")
	}
}

func TestPoolHTTP(t *testing.T) {
	f := newFixture(t)
	sub, acc := spotifyPool(t, f, false)
	f.credit(f.hh.A.UserID, acc, false, "Anna Schäfer", annaIBAN, "Spotify", "6.00", "2026-11-06")
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), f.hh.A)))
		})
	}}, NewServer(f.svc), discard)
	do := func(method, path, body string, out any) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		mux.ServeHTTP(rec, req)
		if out != nil && rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code
	}
	base := "/api/subscriptions/" + sub.ID.String() + "/pool"
	var pool struct {
		Members []struct {
			ID      *string `json:"id"`
			IsOwner bool    `json:"is_owner"`
			Name    string  `json:"name"`
			Owes    string  `json:"owes"`
			Paid    string  `json:"paid"`
		} `json:"members"`
		History []struct {
			Kind  string `json:"kind"`
			Parts []struct {
				Amount string `json:"amount"`
			} `json:"parts"`
		} `json:"history"`
		MyMonthly string `json:"my_monthly"`
	}
	if code := do("GET", base, "", &pool); code != 200 || len(pool.Members) != 0 || pool.MyMonthly != "18.00" {
		t.Fatalf("empty pool %d %+v", code, pool)
	}
	if code := do("PUT", base+"/members", `{"members":[{"name":"Аня","ibans":["`+annaIBAN+`"],"share_kind":"percent","share_value":"50"}]}`,
		&pool); code != 200 {
		t.Fatalf("put %d", code)
	}
	if len(pool.Members) != 2 || !pool.Members[0].IsOwner || pool.Members[1].Name != "Аня" || pool.Members[1].Paid != "6.00" ||
		pool.Members[1].Owes != "3.00" || pool.MyMonthly != "9.00" {
		t.Fatalf("pool %+v", pool)
	}
	if len(pool.History) != 2 || len(pool.History[1].Parts) != 2 {
		t.Errorf("history %+v", pool.History)
	}
	if code := do("PUT", base+"/members", `{"members":[{"name":"Аня","share_kind":"percent"}]}`, nil); code != 400 {
		t.Errorf("bad share %d", code)
	}
	id := *pool.Members[1].ID
	if code := do("POST", base+"/payments", `{"member_id":"`+id+`","kind":"cash","amount":"3.00","paid_on":"2026-11-19"}`, &pool); code != 200 ||
		pool.Members[1].Owes != "0.00" {
		t.Errorf("cash %d %+v", code, pool.Members)
	}
	var debts struct {
		Items  []map[string]any `json:"items"`
		Totals []map[string]any `json:"totals"`
	}
	if code := do("GET", "/api/subscriptions/pools", "", &debts); code != 200 || len(debts.Items) != 0 || len(debts.Totals) != 0 {
		t.Errorf("debts %d %+v", code, debts)
	}
	var cands struct {
		Items []map[string]any `json:"items"`
	}
	if code := do("GET", base+"/candidates?all=true", "", &cands); code != 200 {
		t.Errorf("candidates %d", code)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	do("GET", "/api/subscriptions", "", &list)
	for _, it := range list.Items {
		if it["id"] == sub.ID.String() && it["pool_members"] != float64(1) {
			t.Errorf("pool_members %v", it["pool_members"])
		}
	}
	if code := do("GET", "/api/subscriptions/"+uuid.NewString()+"/pool", "", nil); code != 404 {
		t.Errorf("unknown %d", code)
	}
}

// TestPoolJobs: a person's change of a shared subscription queues every member's matching (a
// private one only the owner's), the detection's own changes none (its worker queues the run once
// the charges are up to date), and the pool jobs pass River's uniqueness check.
func TestPoolJobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	c := jobs.NewCollector()
	if err := jobs.AddWorker(c, &PoolWorker{svc: f.svc, logger: discard}); err != nil {
		t.Fatal(err)
	}
	client, err := jobs.NewClient(f.db.App(), c, jobs.ClientConfig{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	h := &EventHandler{db: f.db, ins: client, now: f.clock.Now}
	count := func() map[string]int {
		out := map[string]int{}
		err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT args->>'user_id' FROM river_job WHERE kind = 'subscriptions.pool'`)
			if err != nil {
				return err
			}
			users, err := pgx.CollectRows(rows, pgx.RowTo[string])
			for _, u := range users {
				out[u]++
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	ev := events.Event{Kind: KindUpdated, OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private, Origin: "ingest"}
	if err := h.HandleEvent(ctx, ev); err != nil || len(count()) != 0 {
		t.Fatalf("the detection's change queued %v (%v)", count(), err)
	}
	if err := h.HandleEvent(ctx, events.Event{Kind: KindPoolUpdated, OwnerID: A.UserID, HouseholdID: A.HouseholdID,
		Visibility: scope.Private, Origin: "ingest"}); err != nil || len(count()) != 0 {
		t.Fatalf("the run's own change queued %v (%v)", count(), err)
	}
	ev.Origin = "user"
	for range 2 {
		if err := h.HandleEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(); len(n) != 1 || n[A.UserID.String()] != 1 {
		t.Fatalf("private change: %v", n)
	}
	ev.Visibility = scope.Household
	if err := h.HandleEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if n := count(); len(n) != 2 || n[f.hh.B.UserID.String()] != 1 {
		t.Fatalf("shared change: %v", n)
	}
	// The detection worker queues the owner's run after its own.
	rec := &recordingInserter{}
	f.svc.jobs = rec
	if err := (&DetectWorker{svc: f.svc, logger: discard}).Work(ctx, &river.Job[DetectArgs]{Args: DetectArgs{ScopedArgs: jobs.Scoped(A)}}); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rec.args, func(a river.JobArgs) bool { _, ok := a.(PoolArgs); return ok }) {
		t.Errorf("no pool run after the detection: %v", rec.args)
	}
}
