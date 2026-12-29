package finance

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
)

const payrollIBAN = "DE68500105178297336485"

// employer adds a credit (or a debit) from the employer: Employer as storyTxColumns would set it
// (the owner's salary comes from this IBAN), Salary when a payslip is linked to it.
func (w *storyWorld) employer(label, date, amount, purpose string, salary bool) {
	w.sepa(label, date, amount, "Example Tech Ltd", payrollIBAN, purpose, "income.salary")
	t := &w.txs[len(w.txs)-1]
	t.Salary = salary
	t.Employer = t.credit() && !salary
}

func TestEmployerReimbursements(t *testing.T) {
	w := newStoryWorld()
	w.card("conference", "2026-10-20", "-2571.18", "EXAMPLE OPEN FOUNDATION", "work.training")
	w.employer("payout-oct", "2026-10-30", "3120.44", "LOHN/GEHALT 10/2026", true)
	w.employer("back", "2026-11-10", "2571.18", "", false)
	w.card("taxi", "2026-11-05", "-45.90", "Taxi Example Fahrdienst", "mobility")
	w.employer("expenses", "2026-11-28", "45.90", "Expenses Nov 25", false)
	// The payout equals a purchase: it is the salary, never a reimbursement.
	w.card("sofa", "2026-11-02", "-3120.45", "Example Moebel", "shopping.home")
	w.employer("payout-nov", "2026-11-27", "3120.45", "LOHN/GEHALT 11/2026", true)
	// Two equal purchases and no wording: only offered.
	w.card("lunch-1", "2026-11-12", "-12.50", "Kantine Example", "dining")
	w.card("lunch-2", "2026-11-19", "-12.50", "Kantine Example", "dining")
	w.employer("small", "2026-11-25", "12.50", "", false)
	// One «Expenses …» credit for a hotel and a train: offered as a set.
	w.card("hotel", "2026-09-08", "-180.00", "Hotel Example Mitte", "travel.accommodation")
	w.card("train", "2026-09-07", "-79.90", "Example Rail Online", "mobility")
	w.employer("expenses-sep", "2026-09-30", "259.90", "Expenses Sep 25", false)
	// Payroll's own bookings: the equity tax sent back, a salary correction.
	w.employer("rsu", "2026-11-15", "-412.00", "RSU vesting 11/2026 tax reimbursement", false)
	w.card("gadget", "2026-11-01", "-88.00", "Example Electronics", "shopping.electronics")
	w.employer("correction", "2026-11-14", "88.00", "Gehalt Korrektur 10/2026", false)

	auto, sugg := w.links()
	want := map[string]string{"conference→back": RoleReimbursedBy, "taxi→expenses": RoleReimbursedBy}
	if len(auto) != len(want) {
		t.Fatalf("auto = %v", auto)
	}
	for k, role := range want {
		if auto[k] != role {
			t.Fatalf("auto = %v, missing %s", auto, k)
		}
	}
	for _, k := range []string{"lunch-1→small", "lunch-2→small", "hotel→expenses-sep", "train→expenses-sep"} {
		if sugg[k] != RoleReimbursedBy {
			t.Fatalf("suggestions = %v, missing %s", sugg, k)
		}
	}
	for k := range sugg {
		switch k {
		case "lunch-1→small", "lunch-2→small", "hotel→expenses-sep", "train→expenses-sep":
		default:
			t.Fatalf("unexpected suggestion %s (all %v)", k, sugg)
		}
	}

	// Linked by hand, the first of a set leaves the rest offered.
	first := storyLink{From: w.byName["hotel"], To: w.byName["expenses-sep"], Role: RoleReimbursedBy, Manual: true}
	_, sugg = w.links(first)
	if sugg["train→expenses-sep"] != RoleReimbursedBy || sugg["hotel→expenses-sep"] != "" {
		t.Fatalf("after the first = %v", sugg)
	}

	// The reimbursement nets against the purchase.
	links := []storyLink{{From: w.byName["conference"], To: w.byName["back"], Role: RoleReimbursedBy, Confidence: 0.9}}
	st := w.story("back", links, nil, "2026-11-20")
	money(t, st.Net, "0")
	for _, m := range st.Members {
		if m.ID == w.byName["back"] && (m.net != netPurchase || m.netTo != w.byName["conference"] || m.Person != "") {
			t.Fatalf("employer member = %+v", m)
		}
	}
}

// The employer's credit is no person's: never a P2P reversal or a person's share.
func TestEmployerCreditIsNoPerson(t *testing.T) {
	w := newStoryWorld()
	w.employer("back", "2026-11-10", "40.00", "", false)
	tx := w.txs[0]
	tx.Category = catReimbursement // after the run categorised it
	if tx.isP2P() {
		t.Fatal("an employer's credit is P2P")
	}
	if !tx.employerReimbursable() {
		t.Fatal("not reimbursable")
	}
	tx.Purpose = "Bonus 2026"
	if tx.employerReimbursable() {
		t.Fatal("a bonus is reimbursable")
	}
}

func TestEmployerExpenseWording(t *testing.T) {
	for purpose, want := range map[string]bool{
		"Expenses Nov 25":                          true,
		"EXPENSE 10/2026":                          true,
		"Reisekostenerstattung Oktober":            true,
		"Auslagen Konferenz":                       true,
		"Spesen 09/2026":                           true,
		"Expense reimbursement":                    true,
		"RSU vesting 11/2026 tax reimbursement":    false,
		"Lohnsteuererstattung":                     false,
		"LOHN/GEHALT 10/2026":                      false,
		"":                                         false,
		"Abschlag Strom":                           false,
		"Expenses Nov 25 / Gehalt Nachzahlung":     false,
		"SVWZ+Expenses claim Oct EREF+NOTPROVIDED": true,
	} {
		if got := port.EmployerExpenseWorded(purpose); got != want {
			t.Errorf("%q = %v", purpose, got)
		}
	}
}

func TestUniqueSubset(t *testing.T) {
	w := newStoryWorld()
	for _, a := range []string{"-10.00", "-20.00", "-30.00", "-45.50"} {
		w.card(a, "2026-11-01", a, "Shop "+a, "shopping")
	}
	d := decimal.RequireFromString
	if set, ok := uniqueSubset(w.txs, d("65.50"), 2, 4); !ok || len(set) != 2 {
		t.Fatalf("65.50 = %v %v", set, ok)
	}
	// 30 = 10 + 20 = 30 alone: with sets of two or more, only 10 + 20.
	if set, ok := uniqueSubset(w.txs, d("30.00"), 2, 4); !ok || len(set) != 2 {
		t.Fatalf("30 = %v %v", set, ok)
	}
	if set, ok := uniqueSubset(w.txs, d("105.50"), 2, 4); !ok || len(set) != 4 {
		t.Fatalf("105.50 = %v %v", set, ok)
	}
	// 75.50 = 45.50 + 30 = 45.50 + 20 + 10: two sets.
	if _, ok := uniqueSubset(w.txs, d("75.50"), 2, 4); ok {
		t.Fatal("75.50 is ambiguous")
	}
	// A single booking is a set only when one is already linked (lo = 1).
	if set, ok := uniqueSubset(w.txs, d("45.50"), 1, 3); !ok || len(set) != 1 {
		t.Fatalf("45.50 = %v %v", set, ok)
	}
	if _, ok := uniqueSubset(w.txs, d("1.00"), 2, 4); ok {
		t.Fatal("1.00 found")
	}
}
