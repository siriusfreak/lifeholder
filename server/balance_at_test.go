package server

import (
	"bytes"
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/networth"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestBalanceAtEqualsNetWorth (ADR 0006 §5, T6): finance's balances on a date (BalanceAt, the
// tax engine's balances_at) equal net worth's value of every bank account on every day, on the demo
// seed of 1, 2 and 3 members, for each member: unknown for every file account before the bank gave
// a balance, then the same walk of the bookings (duplicates skipped, other members' hidden
// bookings through their daily sums) on weekly days around the balance's day.
func TestBalanceAtEqualsNetWorth(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		d := dbtest.New(t)
		env := demoEnv(t, d, "LIFEHOLDER_DEMO_MEMBERS", strconv.Itoa(n))
		getenv := func(k string) string { return env[k] }
		ctx := context.Background()
		var out bytes.Buffer
		if err := seedDemo(ctx, nil, getenv, &out); err != nil {
			t.Fatalf("seed: %v\n%s", err, out.String())
		}
		var members []scope.Scope
		if err := d.AsSystem(ctx, "test: the demo's members", func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id, household_id FROM users ORDER BY created_at`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var s scope.Scope
				if err := rows.Scan(&s.UserID, &s.HouseholdID); err != nil {
					return err
				}
				members = append(members, s)
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		// Before any bank balance: net worth leaves every file account out, BalanceAt says unknown.
		unknown := 0
		for _, sc := range members {
			got, err := finance.NewBalances(d).BalancesAt(ctx, sc, time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range got {
				if b.Amount != nil && b.Kind != "wallet" {
					t.Errorf("%s known without a balance: %s %s", b.Name, b.Amount, b.Origin)
				}
				if b.Amount == nil {
					unknown++
				}
			}
		}
		t.Logf("%d members: %d unknown before a bank balance", n, unknown)
		// A bank feed's balance on every account, as Enable Banking writes it.
		for _, sc := range members {
			d.MustExec(t, sc, `UPDATE accounts SET balance = 2500.00 + (random() * 1000)::int, balance_at = '2026-06-30'
				WHERE owner_id = lh_user_id() AND balance IS NULL`)
		}
		bal := finance.NewBalances(d)
		br := finance.NewBookingReader(d)
		checked := 0
		for _, sc := range members {
			accs, err := balanceAtAccounts(ctx, d, sc)
			if err != nil {
				t.Fatal(err)
			}
			bookings, err := br.Bookings(ctx, sc, finport.BookingFilter{})
			if err != nil {
				t.Fatal(err)
			}
			hidden, err := br.UndisclosedDays(ctx, sc, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			var days []time.Time
			for dd := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC); !dd.After(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)); dd = dd.AddDate(0, 0, 7) {
				days = append(days, dd)
			}
			res := networth.Evaluate(networth.Inputs{Viewer: sc.UserID, Members: []networth.Member{{ID: sc.UserID, Me: true}}, Days: days,
				Accounts: accs, Bookings: bookings, Undisclosed: hidden})
			for i, dd := range days {
				got, err := bal.BalancesAt(ctx, sc, dd)
				if err != nil {
					t.Fatal(err)
				}
				by := map[uuid.UUID]finport.Balance{}
				for _, b := range got {
					by[b.AccountID] = b
				}
				for _, it := range res.Items {
					if it.Key.Kind != networth.ItemBank || it.Currency != "" {
						continue
					}
					b, ok := by[it.Key.ID]
					if !ok || b.Amount == nil || !b.Amount.Equal(it.Values[i]) {
						t.Errorf("%d members, %s on %s: BalanceAt %v (%s), net worth %s", n, it.Name, dd.Format(time.DateOnly), b.Amount, b.Origin, it.Values[i])
					}
					checked++
				}
			}
		}
		t.Logf("%d members: %d account-days equal", n, checked)
		if checked == 0 {
			t.Fatal("nothing compared")
		}
	}
}

// balanceAtAccounts are the member's accounts as net worth reads them.
func balanceAtAccounts(ctx context.Context, d *dbtest.DB, sc scope.Scope) ([]finport.AccountBalance, error) {
	var out []finport.AccountBalance
	err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, name, kind, currency, visibility = 'household', balance, balance_at FROM accounts`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a finport.AccountBalance
			if err := rows.Scan(&a.ID, &a.OwnerID, &a.Name, &a.Kind, &a.Currency, &a.Shared, &a.Balance, &a.BalanceAt); err != nil {
				return err
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}
