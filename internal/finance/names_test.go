package finance

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDeriveName(t *testing.T) {
	ebDebit := []byte(`{"format":"enablebanking","credit_debit_indicator":"DBIT","remittance_information":[],
		"creditor":{"name":"VATTENFALL EUROPE SALES"},"creditor_account":{"iban":"DE89370400440532013000"},
		"bank_transaction_code":{"description":"Lastschrift"}}`)
	ebNoName := []byte(`{"format":"enablebanking","remittance_information":[],
		"creditor_account":{"iban":"DE89370400440532013000"},"bank_transaction_code":{"description":"Kartenzahlung"}}`)
	ebCredit := []byte(`{"debtor":{"name":"Arbeitgeber GmbH"},"creditor":{"name":"Ich"}}`)
	byIBAN := map[string]string{"DE89370400440532013000": "Stadtwerke Berlin"}
	cases := []struct {
		name     string
		in       nameInput
		byIBAN   map[string]string
		want     string
		wantFrom NameSource
	}{
		{"counterparty wins", nameInput{Counterparty: "REWE Markt", IBAN: "DE89370400440532013000"}, byIBAN, "REWE Markt", NameCounterparty},
		{"name other bookings to the IBAN carry", nameInput{IBAN: "DE89 3704 0044 0532 0130 00", Raw: ebDebit,
			Amount: decimal.RequireFromString("-50")}, byIBAN, "Stadtwerke Berlin", NameIBAN},
		{"creditor name of the bank payload", nameInput{IBAN: "DE89370400440532013000", Raw: ebDebit,
			Amount: decimal.RequireFromString("-50")}, nil, "VATTENFALL EUROPE SALES", NameParty},
		{"debtor name on a credit", nameInput{Raw: ebCredit, Amount: decimal.RequireFromString("3000")}, nil, "Arbeitgeber GmbH", NameParty},
		{"code text and masked IBAN", nameInput{IBAN: "DE89370400440532013000", Raw: ebNoName,
			Amount: decimal.RequireFromString("-9.99")}, nil, "Kartenzahlung …3000", NameCode},
		{"code text from the purpose", nameInput{Purpose: "Lastschrift", Amount: decimal.RequireFromString("-9.99")}, nil,
			"Lastschrift", NameCode},
		{"masked IBAN alone", nameInput{IBAN: "DE89370400440532013000", Purpose: "a very long remittance text that is not a code at all"},
			nil, "…3000", NameCode},
		{"nothing known", nameInput{}, nil, "", ""},
	}
	for _, c := range cases {
		got, from := deriveName(c.in, c.byIBAN)
		if got != c.want || from != c.wantFrom {
			t.Errorf("%s: got %q/%s, want %q/%s", c.name, got, from, c.want, c.wantFrom)
		}
	}
}

// TestRefreshNamesBackfill: nameless bookings get a derived name at ingest and by the backfill,
// idempotently; a later booking naming the IBAN renames the earlier ones; the raw counterparty
// stays as the bank sent it.
func TestRefreshNamesBackfill(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Private)
	nameless := raw("2026-03-02", "-42.00", "", "")
	nameless.CounterpartyIBAN = "DE89370400440532013000"
	nameless.Raw = map[string]any{"bank_transaction_code": map[string]any{"description": "Lastschrift"}}
	f.ingest(t, f.hh.A, a, nameless)

	txs := f.txs(t, f.hh.A, TxFilter{})
	if len(txs) != 1 || txs[0].Counterparty != "" || txs[0].DisplayName != "Lastschrift …3000" || txs[0].NameSource != NameCode {
		t.Fatalf("after ingest: %+v", txs)
	}

	// A named booking to the same IBAN arrives: the nameless one takes its name.
	named := raw("2026-04-02", "-42.00", "Stadtwerke Berlin", "Abschlag April")
	named.CounterpartyIBAN = "DE89370400440532013000"
	f.ingest(t, f.hh.A, a, named)
	txs = f.txs(t, f.hh.A, TxFilter{Query: "Stadtwerke"})
	if len(txs) != 2 {
		t.Fatalf("search by derived name: %d rows", len(txs))
	}
	for _, x := range txs {
		if x.DisplayName != "Stadtwerke Berlin" {
			t.Errorf("display name %q (source %s)", x.DisplayName, x.NameSource)
		}
	}
	if old, _ := byCounterparty(txs, ""); old.NameSource != NameIBAN || old.MerchantName == "" {
		t.Errorf("renamed booking: source %s merchant %q", old.NameSource, old.MerchantName)
	}
	if kinds := f.eventKinds(t, f.hh.A, txs[1].ID); !contains(kinds, KindTxRenamed) {
		t.Errorf("events of the renamed booking: %v", kinds)
	}

	// Backfill of rows stored before the column existed: wipe the names, then run the upkeep step.
	f.db.MustExec(t, f.hh.A, `UPDATE transactions SET display_name = '', display_name_source = NULL`)
	var n int
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		n, err = refreshNames(ctx, tx, f.outbox, f.hh.A)
		return err
	})
	if err != nil || n != 1 {
		t.Fatalf("backfill: %d changed, %v", n, err)
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		n, err = refreshNames(ctx, tx, f.outbox, f.hh.A)
		return err
	})
	if err != nil || n != 0 {
		t.Fatalf("second backfill should change nothing: %d, %v", n, err)
	}
	for _, x := range f.txs(t, f.hh.A, TxFilter{}) {
		if x.DisplayName != "Stadtwerke Berlin" {
			t.Errorf("after backfill: %q", x.DisplayName)
		}
	}
}

// TestSharedBookingNotNamedFromPrivate: a payee name seen only on the owner's private account never
// names a booking the household sees (nor its merchant); once that account is shared, it may.
func TestSharedBookingNotNamedFromPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const iban = "DE89370400440532013000"
	priv := f.account(t, f.hh.A, "DE02120300000000202051", scope.Private)
	joint := f.account(t, f.hh.A, "DE02370400440054540402", scope.Household)
	named := raw("2026-03-01", "-90.00", "Dr. Muster Psychotherapie", "Sitzung März")
	named.CounterpartyIBAN = iban
	f.ingest(t, f.hh.A, priv, named)
	nameless := raw("2026-03-02", "-90.00", "", "")
	nameless.CounterpartyIBAN = iban
	nameless.Raw = map[string]any{"bank_transaction_code": map[string]any{"description": "Lastschrift"}}
	f.ingest(t, f.hh.A, joint, nameless)

	check := func(s scope.Scope, want string) {
		t.Helper()
		x, ok := byCounterparty(f.txs(t, s, TxFilter{AccountID: &joint.ID}), "")
		if !ok || x.DisplayName != want || (!strings.Contains(want, "Muster") && strings.Contains(x.MerchantName, "Muster")) {
			t.Fatalf("joint booking as seen by %s: %q (merchant %q)", s.UserID, x.DisplayName, x.MerchantName)
		}
	}
	check(f.hh.B, "Lastschrift …3000")
	check(f.hh.A, "Lastschrift …3000")

	// A shares the account the name came from: now it is the household's to see.
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, priv.ID, AccountPatch{Visibility: new(scope.Household)}); err != nil {
		t.Fatal(err)
	}
	check(f.hh.B, "Dr. Muster Psychotherapie")
	// And unsharing it takes the name (and the merchant derived from it) off the joint booking.
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, priv.ID, AccountPatch{Visibility: new(scope.Private)}); err != nil {
		t.Fatal(err)
	}
	check(f.hh.B, "Lastschrift …3000")
}

// TestSpouseCannotRename: the derived name is owner-only like the other bank fields.
func TestSpouseCannotRename(t *testing.T) {
	f := newFixture(t)
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	f.ingest(t, f.hh.A, a, raw("2026-03-02", "-42.00", "", "Kartenzahlung"))
	err := f.db.InScope(context.Background(), f.hh.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE transactions SET display_name = 'x'`)
		return err
	})
	if err == nil {
		t.Fatal("the spouse renamed a shared booking")
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
