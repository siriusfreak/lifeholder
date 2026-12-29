package server

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestEInvoicePayments: an e-invoice's document lists the bank transactions that paid it — the
// amount due together with the payee IBAN or the invoice number in the purpose, or the SEPA mandate
// of a direct debit, never without the amount — and only those the caller may see.
func TestEInvoicePayments(t *testing.T) {
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	ctx := context.Background()
	acct := uuid.New()
	db.MustExec(t, hh.A, `INSERT INTO accounts (id, owner_id, household_id, source, name) VALUES ($1, $2, $3, 'file', 'Giro')`,
		acct, hh.A.UserID, hh.ID)
	tx := func(vis scope.Visibility, day string, amount, iban, purpose, mandate string) uuid.UUID {
		id := uuid.New()
		db.MustExec(t, hh.A, `INSERT INTO transactions (id, owner_id, household_id, visibility, account_id, booking_date,
				amount, currency, counterparty_iban, purpose, mandate_ref, source, dedupe_hash)
			VALUES ($1::uuid, $2, $3, $4, $5, $6::date, $7::numeric, 'EUR', NULLIF($8, ''), $9, NULLIF($10, ''), 'csv',
			        encode(sha256($1::uuid::text::bytea), 'hex'))`,
			id, hh.A.UserID, hh.ID, string(vis), acct, day, amount, iban, purpose, mandate)
		return id
	}
	const iban = "DE02120300000000202051"
	paid := tx(scope.Household, "2026-12-01", "-322.49", iban, "SAN-2026-0815 Mustermann", "")
	byRef := tx(scope.Household, "2026-12-03", "-322.49", "", "Rechnung SAN 2026 0815", "") // no IBAN, ref without dashes differs
	byNumber := tx(scope.Household, "2026-12-04", "-322.49", "", "RE SAN-2026-0815", "")
	private := tx(scope.Private, "2026-12-02", "-322.49", iban, "SAN-2026-0815", "")
	tx(scope.Household, "2026-12-01", "-322.49", "DE89370400440532013000", "Miete", "") // same amount, other payee
	tx(scope.Household, "2026-12-01", "-100.00", iban, "Abschlag", "")                  // same payee, other amount, no ref
	tx(scope.Household, "2025-01-01", "-322.49", iban, "SAN-2026-0815", "")             // far outside the window
	// A utility's constant contract number in every month's purpose, same payee, other months' amounts.
	tx(scope.Household, "2026-12-05", "-95.00", iban, "Vertragskonto SAN-2026-0815", "")
	tx(scope.Household, "2027-01-05", "-95.00", iban, "SAN-2026-0815", "")
	debit := tx(scope.Household, "2026-11-16", "-11.74", "DE98000000000000000001", "Strom", "MANDAT-700123")

	invoice := &documents.InvoiceSignals{Number: "SAN-2026-0815", Reference: "SAN-2026-0815", IBAN: iban, Currency: "EUR",
		Payable: decimal.RequireFromString("322.49"), IssueDate: time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)}
	related := func(s scope.Scope, inv *documents.InvoiceSignals) []uuid.UUID {
		t.Helper()
		var out []uuid.UUID
		if err := db.InScope(ctx, s, func(tx pgx.Tx) error {
			keys, err := einvoicePayments{}.RelatedTo(ctx, tx, documents.RelatedDoc{ID: uuid.New(), Invoice: inv})
			for _, k := range keys {
				if k.Kind != "transaction" || k.Role != "payment" {
					t.Errorf("key = %+v", k)
				}
				out = append(out, k.ID)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := related(hh.A, invoice)
	if len(got) != 3 || got[0] != paid || !slices.Contains(got, private) || !slices.Contains(got, byNumber) {
		t.Errorf("owner: %v, want paid %v first, then private %v and by-number %v", got, paid, private, byNumber)
	}
	if slices.Contains(got, byRef) {
		t.Errorf("a purpose without the invoice number matched")
	}
	if got := related(hh.B, invoice); slices.Contains(got, private) || len(got) != 2 || got[0] != paid {
		t.Errorf("spouse: %v (must not see the private booking)", got)
	}

	dd := &documents.InvoiceSignals{Number: "STR-4711-2026-11", Currency: "EUR", Payable: decimal.RequireFromString("11.74"),
		IssueDate: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), DirectDebit: true, MandateRef: "MANDAT-700123"}
	if got := related(hh.A, dd); len(got) != 1 || got[0] != debit {
		t.Errorf("direct debit: %v, want %v", got, debit)
	}
	if got := related(hh.A, nil); got != nil {
		t.Errorf("not an e-invoice: %v", got)
	}
}
