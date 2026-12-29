package server

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/reports"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestReportsOverFinance runs the review over finance's real reader under RLS: transfers between
// own accounts and a loan count nowhere (in the household view only a shared loan story), a shared
// refund nets into its shared purchase, the
// spouse's private spending is absent from the household review (both members compute the same
// household review), and each member's «all» view adds only their own private bookings.
func TestReportsOverFinance(t *testing.T) {
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	ctx := context.Background()
	A, B := hh.A, hh.B
	account := func(s scope.Scope, vis scope.Visibility, name string) uuid.UUID {
		id := uuid.New()
		db.MustExec(t, s, `INSERT INTO accounts (id, owner_id, household_id, visibility, source, name)
			VALUES ($1, $2, $3, $4, 'file', $5)`, id, s.UserID, hh.ID, string(vis), name)
		return id
	}
	joint := account(A, scope.Household, "Gemeinschaftskonto")
	privA := account(A, scope.Private, "Privat A")
	privB := account(B, scope.Private, "Privat B")
	vis := map[uuid.UUID]scope.Visibility{joint: scope.Household, privA: scope.Private, privB: scope.Private}
	tx := func(s scope.Scope, acct uuid.UUID, day, amount, cat string, transfer bool) uuid.UUID {
		id := uuid.New()
		db.MustExec(t, s, `INSERT INTO transactions (id, owner_id, household_id, visibility, account_id, booking_date,
				amount, currency, counterparty, purpose, category_key, is_transfer, source, dedupe_hash)
			VALUES ($1::uuid, $2, $3, $4, $5, $6::date, $7::numeric, 'EUR', 'Gegenpartei', '', $8, $9, 'csv',
			        encode(sha256($1::uuid::text::bytea), 'hex'))`,
			id, s.UserID, hh.ID, string(vis[acct]), acct, day, amount, cat, transfer)
		return id
	}
	member := func(s scope.Scope, v scope.Visibility, txID, story, anchor uuid.UUID, net string) {
		var a any
		if anchor != uuid.Nil {
			a = anchor
		}
		db.MustExec(t, s, `INSERT INTO finance_story_members (owner_id, household_id, visibility, tx_id, story_id, anchor_tx_id, net)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, s.UserID, hh.ID, string(v), txID, story, a, net)
	}
	tx(A, joint, "2026-10-01", "3000.00", "income.salary", false)
	tx(A, joint, "2026-10-03", "-400.00", "groceries.supermarket", false)
	buy := tx(A, joint, "2026-10-04", "-100.00", "shopping.online", false)
	back := tx(A, joint, "2026-10-14", "40.00", "income.refunds", false)
	story := uuid.New()
	member(A, scope.Household, buy, story, buy, "own")
	member(A, scope.Household, back, story, buy, "purchase")
	tx(A, joint, "2026-10-05", "-500.00", "transfers.internal", true) // to A's private account
	tx(A, privA, "2026-10-06", "500.00", "transfers.internal", true)
	tx(A, privA, "2026-10-07", "-60.00", "dining.restaurant", false)
	loan, repaid := tx(A, privA, "2026-10-08", "-200.00", "transfers.people", false), tx(A, privA, "2026-10-28", "200.00", "transfers.people", false)
	loanStory := uuid.New()
	member(A, scope.Private, loan, loanStory, uuid.Nil, "none")
	member(A, scope.Private, repaid, loanStory, uuid.Nil, "none")
	tx(B, privB, "2026-10-09", "-900.00", "travel.flights", false) // B's private holiday
	// A lends 150 from the joint account and is repaid on the private one: the story has a private end,
	// so it is private and nets nothing in the household view — for A as for B, who cannot see it.
	lentJoint, backPriv := tx(A, joint, "2026-10-10", "-150.00", "transfers.people", false), tx(A, privA, "2026-10-20", "150.00", "transfers.people", false)
	privLoan := uuid.New()
	member(A, scope.Private, lentJoint, privLoan, uuid.Nil, "none")
	member(A, scope.Private, backPriv, privLoan, uuid.Nil, "none")
	// A shared loan (both ends on the joint account) counts nowhere, for both.
	lent2, back2 := tx(A, joint, "2026-10-11", "-70.00", "transfers.people", false), tx(A, joint, "2026-10-21", "70.00", "transfers.people", false)
	sharedLoan := uuid.New()
	member(A, scope.Household, lent2, sharedLoan, uuid.Nil, "none")
	member(A, scope.Household, back2, sharedLoan, uuid.Nil, "none")

	svc := reports.NewService(db, reports.Sources{Bookings: finance.NewTaxReader(db)}, nil,
		clock.NewFake(time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)), time.UTC, discardLogger())
	review := func(s scope.Scope, ls reports.ListScope) reports.Review {
		t.Helper()
		r, err := svc.Review(ctx, s, ls, reports.MonthPeriod(2026, 10))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	spend := func(r reports.Review) map[string]string {
		out := map[string]string{}
		for _, l := range r.Spending {
			out[l.Key] = l.Amount.StringFixed(2)
		}
		return out
	}
	hA, hB := review(A, reports.ListHousehold), review(B, reports.ListHousehold)
	for who, h := range map[string]reports.Review{"A": hA, "B": hB} {
		s := spend(h)
		if h.Totals.Income.StringFixed(2) != "3000.00" || h.Totals.Spending.StringFixed(2) != "610.00" ||
			s["groceries"] != "400.00" || s["shopping"] != "60.00" || s["transfers"] != "150.00" || s["travel"] != "" || s["dining"] != "" {
			t.Fatalf("%s's household review: %+v %v", who, h.Totals, s)
		}
	}
	aA := review(A, reports.ListAll)
	if s := spend(aA); aA.Totals.Income.StringFixed(2) != "3000.00" || aA.Totals.Spending.StringFixed(2) != "520.00" ||
		s["dining"] != "60.00" || s["travel"] != "" {
		t.Fatalf("A's review: %+v %v", aA.Totals, s)
	}
	aB := review(B, reports.ListAll)
	if s := spend(aB); aB.Totals.Spending.StringFixed(2) != "1510.00" || s["dining"] != "" || s["travel"] != "900.00" {
		t.Fatalf("B's review: %+v %v", aB.Totals, s)
	}
	mB := review(B, reports.ListMine)
	if mB.Totals.Income.Sign() != 0 || mB.Totals.Spending.StringFixed(2) != "900.00" {
		t.Fatalf("B's own review: %+v", mB.Totals)
	}
	// The Sankey of A's view balances: categories + kept − money back = income.
	right := decimal.Zero
	for _, n := range aA.Sankey.Nodes {
		switch n.Kind {
		case reports.NodeCategory, reports.NodeInvested, reports.NodeKept:
			right = right.Add(n.Value)
		case reports.NodeReserves, reports.NodeRefunds:
			right = right.Sub(n.Value)
		}
	}
	if !right.Equal(aA.Totals.Income) {
		t.Fatalf("Sankey %s ≠ income %s", right, aA.Totals.Income)
	}
}
